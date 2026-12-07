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
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SupplierChannelOwner preserves ownership after a channel is hard-deleted.
// A NULL supplier ID records a site-owned channel and prevents group fallback.
type SupplierChannelOwner struct {
	ChannelID  int  `gorm:"primaryKey;autoIncrement:false"`
	SupplierID *int `gorm:"index"`
}

func recordSupplierChannelOwners(tx *gorm.DB, channels []Channel) error {
	owners := make([]SupplierChannelOwner, 0, len(channels))
	for _, channel := range channels {
		owners = append(owners, SupplierChannelOwner{ChannelID: channel.Id, SupplierID: channel.SupplierID})
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&owners).Error
}

// MigrateSupplierAccounting installs the accounting metadata and snapshots
// ownership of channels created before the append-only table existed.
func MigrateSupplierAccounting(db *gorm.DB) error {
	if err := db.AutoMigrate(&SupplierChannelOwner{}, &supplierCalendarEpoch{}, &supplierSettlementClock{}, &supplierUsageReceipt{}); err != nil {
		return err
	}
	if err := backfillSupplierChannelOwners(db); err != nil {
		return err
	}
	return migrateLegacySupplierCalendar(db)
}

func backfillSupplierChannelOwners(db *gorm.DB) error {
	var channels []Channel
	return db.Select("id", "supplier_id").Where("id NOT IN (?)", db.Model(&SupplierChannelOwner{}).Select("channel_id")).FindInBatches(&channels, 500, func(tx *gorm.DB, _ int) error {
		return recordSupplierChannelOwners(tx, channels)
	}).Error
}

// The map distinguishes a known site channel (present with ID zero) from an
// unknown channel. A live channel takes precedence over its historical entry.
func supplierChannelOwners(tx *gorm.DB, ids []int) (map[int]int, error) {
	owners := make(map[int]int, len(ids))
	if len(ids) == 0 {
		return owners, nil
	}
	var history []SupplierChannelOwner
	if err := tx.Where("channel_id IN ?", ids).Find(&history).Error; err != nil {
		return nil, err
	}
	for _, row := range history {
		owners[row.ChannelID] = 0
		if row.SupplierID != nil {
			owners[row.ChannelID] = *row.SupplierID
		}
	}
	var channels []Channel
	if err := tx.Select("id", "supplier_id").Where("id IN ?", ids).Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, row := range channels {
		owners[row.Id] = 0
		if row.SupplierID != nil {
			owners[row.Id] = *row.SupplierID
		}
	}
	return owners, nil
}
