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
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

const supplierLegacyZone = "Asia/Shanghai"
const supplierFirstDate = "0001-01-01"

type supplierCalendarEpoch struct {
	FirstDay string `gorm:"primaryKey;size:10"`
	Zone     string `gorm:"size:128;not null"`
	Start    int64
	location *time.Location
}

func supplierLocation(zone string) *time.Location {
	if zone != "" && zone != "Local" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation(supplierLegacyZone); err == nil {
		return loc
	}
	return time.FixedZone(supplierLegacyZone, 8*60*60)
}

func SupplierSettlementLocation() *time.Location {
	common.OptionMapRWMutex.RLock()
	zone := operation_setting.GetGeneralSetting().SiteTimezone
	common.OptionMapRWMutex.RUnlock()
	return supplierLocation(zone)
}

type supplierCalendar []supplierCalendarEpoch

// Dates are labels. Iterate them in UTC and resolve their boundaries separately
// so even a skipped civil date or a short/long day has adjacent cutoffs.
func (calendar supplierCalendar) start(day time.Time) int64 {
	date := day.Format(time.DateOnly)
	for i := len(calendar) - 1; i >= 0; i-- {
		epoch := calendar[i]
		if date >= epoch.FirstDay {
			if date == epoch.FirstDay && i > 0 {
				return epoch.Start
			}
			midnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, epoch.location).Unix()
			if i > 0 {
				return max(midnight, epoch.Start)
			}
			return midnight
		}
	}
	return day.Unix()
}

// A new zone starts at the end of the last processed day. The transition day
// absorbs the offset difference, keeping daily windows disjoint and contiguous.
func loadSupplierCalendar(tx *gorm.DB, clock supplierSettlementClock, loc *time.Location) (supplierCalendar, []supplierCalendarEpoch, error) {
	var calendar supplierCalendar
	if err := tx.Order("first_day").Find(&calendar).Error; err != nil {
		return nil, nil, err
	}
	for i := range calendar {
		calendar[i].location = supplierLocation(calendar[i].Zone)
	}
	saved := len(calendar)
	if saved == 0 {
		zone := loc.String()
		if clock.LastRunDay != "" {
			zone = supplierLegacyZone
		}
		calendar = append(calendar, supplierCalendarEpoch{FirstDay: supplierFirstDate, Zone: zone, location: supplierLocation(zone)})
	}
	next := max(clock.LastRunDay, clock.CalendarThrough)
	if next != "" && calendar[len(calendar)-1].Zone != loc.String() && next > calendar[len(calendar)-1].FirstDay {
		day, err := time.Parse(time.DateOnly, next)
		if err != nil {
			return nil, nil, err
		}
		calendar = append(calendar, supplierCalendarEpoch{FirstDay: next, Zone: loc.String(), Start: calendar.start(day), location: loc})
	}
	return calendar, calendar[saved:], nil
}

// The old manual recalculation endpoint could summarize a date ahead of the
// scheduled run. Preserve that cutoff when upgrading an existing clock.
func migrateLegacySupplierCalendar(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var clock supplierSettlementClock
		if err := lockForUpdate(tx).Limit(1).Find(&clock, 1).Error; err != nil || clock.ID == 0 {
			return err
		}
		var count int64
		if err := tx.Model(&supplierCalendarEpoch{}).Count(&count).Error; err != nil || count != 0 {
			return err
		}
		var latest struct{ Day *string }
		if err := tx.Model(&supplierUsageReceipt{}).Select("MAX(day) AS day").Scan(&latest).Error; err != nil {
			return err
		}
		if latest.Day != nil {
			day, err := time.Parse(time.DateOnly, *latest.Day)
			if err != nil {
				return err
			}
			clock.CalendarThrough = max(clock.CalendarThrough, day.AddDate(0, 0, 1).Format(time.DateOnly))
		}
		if clock.LastRunDay == "" && clock.CalendarThrough == "" {
			return nil
		}
		if err := tx.Create(&supplierCalendarEpoch{FirstDay: supplierFirstDate, Zone: supplierLegacyZone}).Error; err != nil {
			return err
		}
		return tx.Save(&clock).Error
	})
}

func readSupplierCalendar(tx *gorm.DB) (supplierCalendar, error) {
	var clock supplierSettlementClock
	if err := tx.Limit(1).Find(&clock, 1).Error; err != nil {
		return nil, err
	}
	calendar, _, err := loadSupplierCalendar(tx, clock, SupplierSettlementLocation())
	return calendar, err
}
