package model

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	SupplierPending   = "pending"
	SupplierActive    = "active"
	SupplierSuspended = "suspended"
	SupplierRejected  = "rejected"
)

var (
	ErrSupplierConflict  = errors.New("supplier state or group conflicts with existing data")
	ErrSupplierForbidden = errors.New("supplier operation is forbidden")
	ErrSupplierTerms     = errors.New("invalid supplier commission or ratio bounds")
)

type Supplier struct {
	ID              int        `json:"id" gorm:"primaryKey"`
	UserID          int        `json:"user_id" gorm:"not null;uniqueIndex"`
	GroupName       *string    `json:"group_name" gorm:"size:64;uniqueIndex"`
	Status          string     `json:"status" gorm:"size:16;not null;index"`
	DisplayName     string     `json:"display_name" gorm:"size:128;not null"`
	Contact         string     `json:"contact" gorm:"type:text;not null"`
	ApplicationNote string     `json:"application_note" gorm:"type:text;not null"`
	ReviewNote      string     `json:"review_note" gorm:"type:text;not null"`
	ReviewedBy      *int       `json:"reviewed_by"`
	ReviewedAt      *time.Time `json:"reviewed_at"`
	CommissionBPS   int        `json:"commission_bps" gorm:"not null"`
	RatioMin        *float64   `json:"ratio_min"`
	RatioMax        *float64   `json:"ratio_max"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	ChannelWriteMinute int64 `json:"-" gorm:"default:0"`
	ChannelWriteCount  int   `json:"-" gorm:"default:0"`
}

func FindSupplierByUser(userID int) (*Supplier, error) {
	var supplier Supplier
	err := DB.Where("user_id = ?", userID).Take(&supplier).Error
	return &supplier, err
}

func ApplyForSupplier(userID int, name, contact, note string) (*Supplier, error) {
	settings := GetSupplierOnboarding()
	if !settings.ApplicationsEnabled {
		return nil, ErrSupplierForbidden
	}
	supplier := Supplier{
		UserID: userID, Status: SupplierPending, DisplayName: name,
		Contact: contact, ApplicationNote: note, CommissionBPS: settings.DefaultCommissionBPS,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// The account row exists even before the first supplier application.
		// Lock it to serialize two applications from the same account.
		var user User
		if err := lockForUpdate(tx).Select("id", "role", "status").First(&user, userID).Error; err != nil {
			return err
		}
		if user.Role != common.RoleCommonUser || user.Status != common.UserStatusEnabled {
			return ErrSupplierForbidden
		}
		var existing Supplier
		err := lockForUpdate(tx).Where("user_id = ?", userID).Take(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&supplier).Error
		}
		if err != nil {
			return err
		}
		if existing.Status != SupplierRejected {
			return ErrSupplierConflict
		}
		existing.Status = SupplierPending
		existing.DisplayName, existing.Contact, existing.ApplicationNote = name, contact, note
		existing.ReviewNote, existing.ReviewedBy, existing.ReviewedAt = "", nil, nil
		existing.CommissionBPS = settings.DefaultCommissionBPS
		existing.RatioMin, existing.RatioMax = nil, nil
		supplier = existing
		return tx.Save(&supplier).Error
	})
	return &supplier, err
}

func (s Supplier) EffectiveRatioBounds(settings SupplierOnboarding) (float64, float64) {
	minimum, maximum := settings.RatioMin, settings.RatioMax
	if s.RatioMin != nil {
		minimum = *s.RatioMin
	}
	if s.RatioMax != nil {
		maximum = *s.RatioMax
	}
	return minimum, maximum
}

func (s Supplier) validateTerms(settings SupplierOnboarding) error {
	minimum, maximum := s.EffectiveRatioBounds(settings)
	if s.CommissionBPS < 0 || s.CommissionBPS > 10000 ||
		minimum <= 0 || maximum < minimum || math.IsNaN(minimum) || math.IsNaN(maximum) ||
		math.IsInf(minimum, 0) || math.IsInf(maximum, 0) {
		return ErrSupplierTerms
	}
	return nil
}

func UpdateSupplier(id int, from, to string, reviewer int, note string, edit func(*Supplier)) (*Supplier, error) {
	routingChange := to == SupplierSuspended || to == SupplierActive
	if routingChange {
		supplierRoutingMu.Lock()
		defer supplierRoutingMu.Unlock()
	}
	var supplier Supplier
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&supplier, id).Error; err != nil {
			return err
		}
		if (from != "" && supplier.Status != from) || (routingChange && supplier.GroupName == nil) {
			return ErrSupplierConflict
		}
		if to == SupplierActive {
			if err := requireSupplierConsumeLogs(tx); err != nil {
				return err
			}
		}
		if to != "" {
			supplier.Status = to
		}
		if to == SupplierRejected {
			now := time.Now()
			supplier.ReviewNote, supplier.ReviewedBy, supplier.ReviewedAt = note, &reviewer, &now
		}
		if edit != nil {
			edit(&supplier)
			settings, err := lockSupplierOnboarding(tx)
			if err != nil {
				return err
			}
			if err := supplier.validateTerms(settings); err != nil {
				return err
			}
		}
		return tx.Save(&supplier).Error
	})
	if err == nil && routingChange {
		publishSupplierRouting(*supplier.GroupName, to)
		BumpSyncTopic(SyncTopicOptions)
	}
	return &supplier, err
}

var supplierRoutingMu sync.Mutex

// The snapshot contains both active and suspended suppliers. In-flight
// requests can still finish after a supplier is suspended.
var supplierRoutingGroups atomic.Pointer[map[string]string]

// Caller holds supplierRoutingMu.
func publishSupplierRouting(group, status string) {
	next := make(map[string]string)
	if previous := supplierRoutingGroups.Load(); previous != nil {
		maps.Copy(next, *previous)
	}
	next[group] = status
	supplierRoutingGroups.Store(&next)
}

func RefreshSupplierRouting() error {
	supplierRoutingMu.Lock()
	defer supplierRoutingMu.Unlock()
	var suppliers []Supplier
	if err := DB.Select("group_name", "status").
		Where("group_name IS NOT NULL AND status IN ?", []string{SupplierActive, SupplierSuspended}).
		Find(&suppliers).Error; err != nil {
		return fmt.Errorf("load supplier routing groups: %w", err)
	}
	next := make(map[string]string, len(suppliers))
	for _, supplier := range suppliers {
		next[*supplier.GroupName] = supplier.Status
	}
	supplierRoutingGroups.Store(&next)
	return nil
}

func supplierGroupStatus(group string) string {
	if groups := supplierRoutingGroups.Load(); groups != nil {
		return (*groups)[group]
	}
	return ""
}

func SupplierGroupSuspended(group string) bool {
	return supplierGroupStatus(group) == SupplierSuspended
}

// SupplierChannelSuspended also covers explicit pins, which can bypass group selection.
func SupplierChannelSuspended(channel *Channel) bool {
	groups := supplierRoutingGroups.Load()
	if groups == nil || len(*groups) == 0 {
		return false
	}
	for group := range strings.SplitSeq(channel.Group, ",") {
		if (*groups)[strings.TrimSpace(group)] == SupplierSuspended {
			return true
		}
	}
	return false
}

type SupplierOnboarding struct {
	MaxBlockedUsers      int     `json:"max_blocked_users"`
	ApplicationsEnabled  bool    `json:"applications_enabled"`
	DefaultCommissionBPS int     `json:"default_commission_bps"`
	RatioMin             float64 `json:"ratio_min"`
	RatioMax             float64 `json:"ratio_max"`
}

const SupplierOnboardingOption = "supplier_setting.onboarding"

func GetSupplierOnboarding() SupplierOnboarding {
	common.OptionMapRWMutex.RLock()
	value := common.OptionMap[SupplierOnboardingOption]
	common.OptionMapRWMutex.RUnlock()
	settings, _ := parseSupplierOnboarding(value)
	return settings
}

func supplierOnboardingDefaults() SupplierOnboarding {
	return SupplierOnboarding{MaxBlockedUsers: 10000, ApplicationsEnabled: true, DefaultCommissionBPS: 2000, RatioMin: 0.001, RatioMax: 3}
}

func parseSupplierOnboarding(value string) (SupplierOnboarding, error) {
	defaults := supplierOnboardingDefaults()
	if value == "" {
		return defaults, nil
	}
	if common.GetJsonType(common.RawMessage(value)) != "object" {
		return defaults, ErrSupplierTerms
	}
	settings := defaults
	if err := common.UnmarshalJsonStr(value, &settings); err != nil {
		return defaults, err
	}
	if settings.MaxBlockedUsers <= 0 {
		return defaults, ErrSupplierTerms
	}
	if err := (Supplier{CommissionBPS: settings.DefaultCommissionBPS}).validateTerms(settings); err != nil {
		return defaults, err
	}
	return settings, nil
}

// Serialize global changes with changes to per-supplier overrides.
func lockSupplierOnboarding(tx *gorm.DB) (SupplierOnboarding, error) {
	options, err := lockSupplierOptions(tx, []string{SupplierOnboardingOption})
	if err != nil {
		return SupplierOnboarding{}, err
	}
	return parseSupplierOnboarding(options[SupplierOnboardingOption])
}

func updateSupplierOnboarding(value string) error {
	settings, err := parseSupplierOnboarding(value)
	if err != nil {
		return err
	}
	supplierProfilesOptionMutex.Lock()
	defer supplierProfilesOptionMutex.Unlock()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSupplierOnboarding(tx); err != nil {
			return err
		}
		var suppliers []Supplier
		if err := tx.Select("commission_bps", "ratio_min", "ratio_max").
			Where("ratio_min IS NOT NULL OR ratio_max IS NOT NULL").Find(&suppliers).Error; err != nil {
			return err
		}
		for _, supplier := range suppliers {
			if err := supplier.validateTerms(settings); err != nil {
				return err
			}
		}
		return saveSupplierOptions(tx, map[string]string{SupplierOnboardingOption: value})
	})
	if err != nil {
		return err
	}
	if err := updateOptionMap(SupplierOnboardingOption, value); err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicOptions)
	return nil
}
