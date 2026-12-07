package model

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	supplierAutoGroups   = "AutoGroups"
	supplierGroupRatio   = "GroupRatio"
	supplierUsableGroups = "UserUsableGroups"
)

func isSupplierGroupOption(key string) bool {
	switch key {
	case supplierAutoGroups, supplierGroupRatio, supplierUsableGroups, supplier_setting.ProfilesOption:
		return true
	}
	return false
}

func lockSupplierOptions(tx *gorm.DB, keys []string) (map[string]string, error) {
	slices.Sort(keys)
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		var initial string
		switch key {
		case SupplierOnboardingOption, ratio_setting.GroupModelRatioOption:
			initial = "{}"
		case supplierAutoGroups:
			initial = setting.AutoGroups2JsonString()
		case supplierGroupRatio:
			initial = ratio_setting.GroupRatio2JSONString()
		case supplierUsableGroups:
			initial = setting.UserUsableGroups2JSONString()
		case supplier_setting.ProfilesOption:
			initial = "{}"
		}
		row := Option{Key: key, Value: initial}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).Create(&row).Error; err != nil {
			return nil, err
		}
		if err := lockForUpdate(tx).Where(&Option{Key: key}).Take(&row).Error; err != nil {
			return nil, err
		}
		values[key] = row.Value
	}
	return values, nil
}

func supplierOptionMap[T any](options map[string]string, key string) (map[string]T, error) {
	result := make(map[string]T)
	if err := common.UnmarshalJsonStr(options[key], &result); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", key, err)
	}
	if result == nil {
		result = make(map[string]T)
	}
	return result, nil
}

func setSupplierOption(options map[string]string, key string, value any) error {
	raw, err := common.Marshal(value)
	if err == nil {
		options[key] = string(raw)
	}
	return err
}

func saveSupplierOptions(tx *gorm.DB, options map[string]string) error {
	for key, value := range options {
		if err := tx.Model(&Option{}).Where(&Option{Key: key}).Update("value", value).Error; err != nil {
			return err
		}
	}
	return nil
}

func publishSupplierOptions(options map[string]string) error {
	for _, key := range []string{supplierGroupRatio, supplierUsableGroups, supplierAutoGroups, supplier_setting.ProfilesOption} {
		if value, ok := options[key]; ok {
			if err := updateOptionMap(key, value); err != nil {
				return err
			}
		}
	}
	BumpSyncTopic(SyncTopicOptions)
	return nil
}

func ApproveSupplier(id, reviewer int, group, note string, edit func(*Supplier)) (*Supplier, error) {
	supplierProfilesOptionMutex.Lock()
	defer supplierProfilesOptionMutex.Unlock()
	supplierRoutingMu.Lock()
	defer supplierRoutingMu.Unlock()
	var supplier Supplier
	var options map[string]string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&supplier, id).Error; err != nil {
			return err
		}
		if supplier.Status != SupplierPending {
			return ErrSupplierConflict
		}
		if err := requireSupplierConsumeLogs(tx); err != nil {
			return err
		}
		if group == "" {
			group = fmt.Sprintf("sup-%d", id)
		}
		var err error
		options, err = lockSupplierOptions(tx, []string{
			supplierAutoGroups, supplierGroupRatio, supplierUsableGroups, supplier_setting.ProfilesOption,
		})
		if err != nil {
			return err
		}
		ratios, err := supplierOptionMap[float64](options, supplierGroupRatio)
		if err != nil {
			return err
		}
		groups, err := supplierOptionMap[string](options, supplierUsableGroups)
		if err != nil {
			return err
		}
		profiles, err := supplierOptionMap[common.RawMessage](options, supplier_setting.ProfilesOption)
		if err != nil {
			return err
		}
		var autoGroups []string
		if err := common.UnmarshalJsonStr(options[supplierAutoGroups], &autoGroups); err != nil {
			return err
		}
		_, ratioExists := ratios[group]
		_, groupExists := groups[group]
		_, profileExists := profiles[group]
		if ratioExists || groupExists || profileExists || slices.Contains(autoGroups, group) {
			return ErrSupplierConflict
		}
		var existing Supplier
		err = tx.Where("group_name = ?", group).Take(&existing).Error
		if err == nil {
			return ErrSupplierConflict
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		ratios[group] = 1
		groups[group] = supplier.DisplayName
		now := time.Now()
		profile, err := common.Marshal(supplier_setting.Profile{DisplayName: supplier.DisplayName, JoinedAt: new(now.Unix())})
		if err != nil {
			return err
		}
		profiles[group] = profile
		for key, value := range map[string]any{
			supplierAutoGroups: append(autoGroups, group), supplierGroupRatio: ratios,
			supplierUsableGroups: groups, supplier_setting.ProfilesOption: profiles,
		} {
			if err := setSupplierOption(options, key, value); err != nil {
				return err
			}
		}
		settings, err := lockSupplierOnboarding(tx)
		if err != nil {
			return err
		}
		supplier.CommissionBPS = settings.DefaultCommissionBPS
		supplier.ReviewNote = note
		if edit != nil {
			edit(&supplier)
		}
		if err := supplier.validateTerms(settings); err != nil {
			return err
		}
		supplier.GroupName, supplier.Status = &group, SupplierActive
		supplier.ReviewedBy, supplier.ReviewedAt = &reviewer, &now
		if err := tx.Save(&supplier).Error; err != nil {
			return err
		}
		return saveSupplierOptions(tx, options)
	})
	if err == nil {
		publishSupplierRouting(*supplier.GroupName, SupplierActive)
		err = publishSupplierOptions(options)
	}
	return &supplier, err
}

func UpdateSupplierProfile(id, userID int, edit func(*supplier_setting.Profile)) (supplier_setting.Profile, error) {
	supplierProfilesOptionMutex.Lock()
	defer supplierProfilesOptionMutex.Unlock()
	var profile supplier_setting.Profile
	var values map[string]string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var supplier Supplier
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", id, userID).Take(&supplier).Error; err != nil {
			return err
		}
		if supplier.Status != SupplierActive || supplier.GroupName == nil {
			return ErrSupplierForbidden
		}
		options, err := lockSupplierOptions(tx, []string{supplierUsableGroups, supplier_setting.ProfilesOption})
		if err != nil {
			return err
		}
		groups, err := supplierOptionMap[string](options, supplierUsableGroups)
		if err != nil {
			return err
		}
		profiles, err := supplierOptionMap[common.RawMessage](options, supplier_setting.ProfilesOption)
		if err != nil {
			return err
		}
		group := *supplier.GroupName
		if raw, exists := profiles[group]; exists {
			if err := common.Unmarshal(raw, &profile); err != nil {
				return err
			}
		}
		edit(&profile)
		raw, err := common.Marshal(profile)
		if err != nil {
			return err
		}
		profiles[group] = raw
		edited, err := common.Marshal(map[string]supplier_setting.Profile{group: profile})
		if err != nil {
			return err
		}
		if err := supplier_setting.ValidateProfiles(string(edited), groups); err != nil {
			return fmt.Errorf("%w: %s", ErrSupplierProfile, err)
		}
		values = make(map[string]string, 1)
		if err := setSupplierOption(values, supplier_setting.ProfilesOption, profiles); err != nil {
			return err
		}
		if err := saveSupplierOptions(tx, values); err != nil {
			return err
		}
		values[supplierUsableGroups] = options[supplierUsableGroups]
		return nil
	})
	if err == nil {
		err = publishSupplierOptions(values)
	}
	return profile, err
}

var ErrSupplierProfile = errors.New("invalid supplier profile")

// Preserve supplier entries omitted by a legacy whole-option writer. The locked
// values are authoritative even if this node received the write before sync.
func preserveSupplierOptionEntries(tx *gorm.DB, current, incoming map[string]string) error {
	var groups []string
	if err := tx.Model(&Supplier{}).Where("group_name IS NOT NULL").Pluck("group_name", &groups).Error; err != nil {
		return err
	}
	for key, value := range current {
		if key == supplierAutoGroups {
			var before, after []string
			if err := common.UnmarshalJsonStr(value, &before); err != nil {
				return err
			}
			if err := common.UnmarshalJsonStr(incoming[key], &after); err != nil {
				return err
			}
			for _, group := range before {
				if slices.Contains(groups, group) && !slices.Contains(after, group) {
					after = append(after, group)
				}
			}
			if err := setSupplierOption(incoming, key, after); err != nil {
				return err
			}
			continue
		}
		before, err := supplierOptionMap[common.RawMessage](current, key)
		if err != nil {
			return err
		}
		after, err := supplierOptionMap[common.RawMessage](incoming, key)
		if err != nil {
			return err
		}
		for _, group := range groups {
			old, exists := before[group]
			if !exists {
				continue
			}
			incoming, supplied := after[group]
			if !supplied {
				after[group] = old
				continue
			}
			if key != supplier_setting.ProfilesOption {
				continue
			}
			// Legacy whole-profile writes have no baseline. Apply only
			// the operator-owned fields to an onboarded supplier.
			var currentFields, incomingFields map[string]common.RawMessage
			if err := common.Unmarshal(old, &currentFields); err != nil {
				return err
			}
			if err := common.Unmarshal(incoming, &incomingFields); err != nil {
				return err
			}
			if currentFields == nil {
				currentFields = make(map[string]common.RawMessage)
			}
			for _, field := range []string{"sort", "hidden"} {
				if value, ok := incomingFields[field]; ok {
					currentFields[field] = value
				}
			}
			merged, err := common.Marshal(currentFields)
			if err != nil {
				return err
			}
			after[group] = merged
		}
		if err := setSupplierOption(incoming, key, after); err != nil {
			return err
		}
	}
	return nil
}
