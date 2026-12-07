/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

package model

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SupplierPriceChange struct {
	ID         int64     `json:"id" gorm:"primaryKey"`
	SupplierID int       `json:"supplier_id" gorm:"not null;index"`
	GroupName  string    `json:"group_name" gorm:"size:64;not null"`
	Model      string    `json:"model"`
	OldRatio   *float64  `json:"old_ratio"`
	NewRatio   *float64  `json:"new_ratio"`
	ActorID    int       `json:"actor_id" gorm:"not null"`
	ActorType  string    `json:"actor_type" gorm:"size:16;not null"`
	CreatedAt  time.Time `json:"created_at"`
	IP         string    `json:"ip" gorm:"size:45"`
}

type SupplierPricingError struct {
	Model   string
	Reason  string
	Minimum float64
	Maximum float64
}

func (e *SupplierPricingError) Error() string {
	return fmt.Sprintf("supplier pricing: %s: %s", e.Model, e.Reason)
}

// EnabledSupplierPricingModels checks both ability and channel status. A stale
// ability for a disabled or deleted channel cannot grant permission to set prices.
func EnabledSupplierPricingModels(db *gorm.DB, group string) ([]string, error) {
	var names []string
	err := db.Model(&Ability{}).
		Joins("JOIN channels ON channels.id = abilities.channel_id").
		Where(clause.Eq{Column: clause.Column{Table: "abilities", Name: "group"}, Value: group}).
		Where("abilities.enabled = ? AND channels.status = ?", true, common.ChannelStatusEnabled).
		Distinct("abilities.model").Order("abilities.model").Pluck("abilities.model", &names).Error
	return names, err
}

// UpdateSupplierModelRatios merges this supplier's patch into the authoritative
// option under a row lock. The local writer lock also orders snapshot publication
// against other writes and the database reload.
func UpdateSupplierModelRatios(id, userID int, ip string, patch map[string]*float64, resolve func(string) (string, bool)) error {
	supplierProfilesOptionMutex.Lock()
	defer supplierProfilesOptionMutex.Unlock()
	key := ratio_setting.GroupModelRatioOption
	var value string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var supplier Supplier
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", id, userID).Take(&supplier).Error; err != nil {
			return err
		}
		if supplier.Status != SupplierActive || supplier.GroupName == nil {
			return ErrSupplierForbidden
		}
		group := *supplier.GroupName
		current, err := lockSupplierOptions(tx, []string{key})
		if err != nil {
			return err
		}
		settings, err := lockSupplierOnboarding(tx)
		if err != nil {
			return err
		}
		minimum, maximum := supplier.EffectiveRatioBounds(settings)
		names, err := EnabledSupplierPricingModels(tx, group)
		if err != nil {
			return err
		}
		editable := make(map[string]string)
		for _, name := range names {
			if canonical, priced := resolve(name); priced {
				editable[name] = canonical
				if _, exists := editable[canonical]; !exists {
					editable[canonical] = canonical
				}
			}
		}
		ratios, err := supplierOptionMap[map[string]float64](current, key)
		if err != nil {
			return err
		}
		before := ratios[group]
		after := make(map[string]float64, len(before))
		maps.Copy(after, before)
		seen := make(map[string]bool, len(patch))
		for _, name := range slices.Sorted(maps.Keys(patch)) {
			ratio := patch[name]
			canonical, ok := editable[name]
			if ratio == nil {
				// Old overrides can be removed after their channel or base price disappears.
				if _, stored := before[name]; stored {
					canonical, ok = name, true
				}
			}
			if !ok {
				return &SupplierPricingError{Model: name, Reason: "model_not_available"}
			}
			if seen[canonical] {
				return &SupplierPricingError{Model: name, Reason: "duplicate_billing_model"}
			}
			seen[canonical] = true
			if ratio == nil {
				delete(after, canonical)
				continue
			}
			if math.IsNaN(*ratio) || *ratio < minimum || *ratio > maximum {
				return &SupplierPricingError{Model: name, Reason: "ratio_out_of_bounds", Minimum: minimum, Maximum: maximum}
			}
			after[canonical] = *ratio
		}
		if maps.Equal(before, after) {
			return nil
		}
		if len(after) == 0 {
			delete(ratios, group)
		} else {
			ratios[group] = after
		}
		values := make(map[string]string, 1)
		if err := setSupplierOption(values, key, ratios); err != nil {
			return err
		}
		value = values[key]
		if err := saveSupplierOptions(tx, values); err != nil {
			return err
		}
		return recordSupplierPriceChanges(tx, supplier, before, after, userID, "supplier", ip)
	})
	if err != nil || value == "" {
		return err
	}
	if err := updateOptionMap(key, value); err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicOptions)
	return nil
}

func recordSupplierPriceChanges(tx *gorm.DB, supplier Supplier, before, after map[string]float64, actorID int, actorType, ip string) error {
	names := make(map[string]struct{}, len(before)+len(after))
	for name := range before {
		names[name] = struct{}{}
	}
	for name := range after {
		names[name] = struct{}{}
	}
	var changes []SupplierPriceChange
	for _, name := range slices.Sorted(maps.Keys(names)) {
		old, hadOld := before[name]
		next, hasNext := after[name]
		if hadOld == hasNext && old == next {
			continue
		}
		change := SupplierPriceChange{SupplierID: supplier.ID, GroupName: *supplier.GroupName, Model: name,
			ActorID: actorID, ActorType: actorType, IP: ip}
		if hadOld {
			change.OldRatio = &old
		}
		if hasNext {
			change.NewRatio = &next
		}
		changes = append(changes, change)
	}
	if len(changes) == 0 {
		return nil
	}
	return tx.CreateInBatches(changes, 100).Error
}

// mergeAdminSupplierModelRatios applies only the administrator's changes to
// the current version. A concurrent edit to the same entry must be reviewed.
func mergeAdminSupplierModelRatios(baseline, current, proposed string) (string, error) {
	var before, after, latest map[string]map[string]float64
	if err := common.UnmarshalJsonStr(baseline, &before); err != nil || before == nil {
		return "", ErrSupplierOptionChanged
	}
	if err := common.UnmarshalJsonStr(proposed, &after); err != nil {
		return "", err
	}
	if err := common.UnmarshalJsonStr(current, &latest); err != nil {
		return "", err
	}
	if latest == nil {
		latest = make(map[string]map[string]float64)
	}
	groups := make(map[string]struct{}, len(before)+len(after))
	for group := range before {
		groups[group] = struct{}{}
	}
	for group := range after {
		groups[group] = struct{}{}
	}
	for group := range groups {
		for name, old := range before[group] {
			if _, retained := after[group][name]; retained {
				continue
			}
			if live, exists := latest[group][name]; exists && live != old {
				return "", ErrSupplierOptionChanged
			}
			delete(latest[group], name)
		}
		for name, next := range after[group] {
			old, hadOld := before[group][name]
			if hadOld && old == next {
				continue
			}
			live, hasLive := latest[group][name]
			if (hasLive != hadOld || live != old) && (!hasLive || live != next) {
				return "", ErrSupplierOptionChanged
			}
			if latest[group] == nil {
				latest[group] = make(map[string]float64)
			}
			latest[group][name] = next
		}
		if len(latest[group]) == 0 {
			delete(latest, group)
		}
	}
	encoded, err := common.Marshal(latest)
	return string(encoded), err
}

func auditAdminSupplierPriceChanges(tx *gorm.DB, previous, next string, actorID int, ip string) error {
	key := ratio_setting.GroupModelRatioOption
	before, err := supplierOptionMap[map[string]float64](map[string]string{key: previous}, key)
	if err != nil {
		return err
	}
	after, err := supplierOptionMap[map[string]float64](map[string]string{key: next}, key)
	if err != nil {
		return err
	}
	var suppliers []Supplier
	if err := tx.Select("id", "group_name").Where("group_name IS NOT NULL").Order("id").Find(&suppliers).Error; err != nil {
		return err
	}
	for _, supplier := range suppliers {
		group := *supplier.GroupName
		if err := recordSupplierPriceChanges(tx, supplier, before[group], after[group], actorID, "admin", ip); err != nil {
			return err
		}
	}
	return nil
}
