package model

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const SyncTopicSupplierUserBlocks = "supplier_user_blocks"

type SupplierUserBlock struct {
	SupplierID int       `json:"supplier_id" gorm:"primaryKey;autoIncrement:false"`
	UserID     int       `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Reason     string    `json:"reason" gorm:"type:text;not null"`
	CreatedAt  time.Time `json:"created_at"`
}

var ErrSupplierUserBlockLimit = errors.New("supplier user block limit reached")

// Only refresh and management writes take this lock. Published slices and maps
// are immutable, so routing reads never wait for database operations.
var supplierUserBlocksMu sync.Mutex
var supplierUserBlocks atomic.Pointer[map[string][]int]

func RefreshSupplierUserBlocks() error {
	supplierUserBlocksMu.Lock()
	defer supplierUserBlocksMu.Unlock()

	rows, err := DB.Model(&SupplierUserBlock{}).
		Select("suppliers.group_name, supplier_user_blocks.user_id").
		Joins("JOIN suppliers ON suppliers.id = supplier_user_blocks.supplier_id").
		Where("suppliers.group_name IS NOT NULL").
		Order("supplier_user_blocks.supplier_id, supplier_user_blocks.user_id").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()

	next := make(map[string][]int)
	for rows.Next() {
		var group string
		var userID int
		if err := rows.Scan(&group, &userID); err != nil {
			return err
		}
		next[group] = append(next[group], userID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	supplierUserBlocks.Store(&next)
	return nil
}

func SupplierGroupBlocksUser(group string, userID int) bool {
	snapshot := supplierUserBlocks.Load()
	if snapshot == nil || userID <= 0 {
		return false
	}
	_, found := slices.BinarySearch((*snapshot)[group], userID)
	return found
}

// SupplierChannelBlocksUser covers explicit or preselected channels.
func SupplierChannelBlocksUser(channel *Channel, userID int) bool {
	for group := range strings.SplitSeq(channel.Group, ",") {
		if SupplierGroupBlocksUser(strings.TrimSpace(group), userID) {
			return true
		}
	}
	return false
}

// SetSupplierUserBlock serializes cap checks with writes to the same supplier
// across nodes. A positive target ID is accepted without querying the users table.
func SetSupplierUserBlock(supplierID, ownerID, userID int, reason string, blocked bool) error {
	supplierUserBlocksMu.Lock()
	defer supplierUserBlocksMu.Unlock()

	var supplier Supplier
	var users []int
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := lockForUpdate(tx)
		if ownerID != 0 {
			query = query.Where("user_id = ?", ownerID)
		}
		if err := query.First(&supplier, supplierID).Error; err != nil {
			return err
		}
		if ownerID != 0 && (supplier.Status != SupplierActive || supplier.GroupName == nil) {
			return ErrSupplierForbidden
		}
		scope := tx.Model(&SupplierUserBlock{}).Where("supplier_id = ?", supplierID)
		if blocked {
			if err := scope.Order("user_id").Pluck("user_id", &users).Error; err != nil {
				return err
			}
			index, exists := slices.BinarySearch(users, userID)
			if exists {
				return nil
			}
			var option Option
			if err := tx.Where("key = ?", SupplierOnboardingOption).Limit(1).Find(&option).Error; err != nil {
				return err
			}
			settings, err := parseSupplierOnboarding(option.Value)
			if err != nil {
				return err
			}
			if len(users) >= settings.MaxBlockedUsers {
				return ErrSupplierUserBlockLimit
			}
			users = slices.Insert(users, index, userID)
			return tx.Create(&SupplierUserBlock{SupplierID: supplierID, UserID: userID, Reason: reason}).Error
		}
		if err := tx.Where("supplier_id = ? AND user_id = ?", supplierID, userID).Delete(&SupplierUserBlock{}).Error; err != nil {
			return err
		}
		return scope.Order("user_id").Pluck("user_id", &users).Error
	})
	if err != nil || supplier.GroupName == nil {
		return err
	}

	next := make(map[string][]int)
	if current := supplierUserBlocks.Load(); current != nil {
		maps.Copy(next, *current)
	}
	if len(users) == 0 {
		delete(next, *supplier.GroupName)
	} else {
		next[*supplier.GroupName] = users
	}
	supplierUserBlocks.Store(&next)
	BumpSyncTopic(SyncTopicSupplierUserBlocks)
	return nil
}

func ListSupplierUserBlocks(supplierID int, page *common.PageInfo) error {
	query := DB.Model(&SupplierUserBlock{}).Where("supplier_id = ?", supplierID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return err
	}
	items := make([]SupplierUserBlock, 0)
	if err := query.Order("user_id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&items).Error; err != nil {
		return err
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	return nil
}
