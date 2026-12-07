package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SupplierSettlement struct {
	ID              int64     `json:"id" gorm:"primaryKey"`
	SupplierID      int       `json:"supplier_id" gorm:"not null;uniqueIndex:idx_supplier_settlement_week"`
	Week            string    `json:"week" gorm:"size:10;not null;uniqueIndex:idx_supplier_settlement_week"`
	UsageQuota      int64     `json:"usage_quota"`
	AdjustmentQuota int64     `json:"adjustment_quota"`
	TotalQuota      int64     `json:"total_quota"`
	CreatedAt       time.Time `json:"created_at"`
}

type SupplierWithdrawal struct {
	ID             int64     `json:"id" gorm:"primaryKey"`
	SupplierID     int       `json:"supplier_id" gorm:"not null;uniqueIndex:idx_supplier_withdrawal_request"`
	RequestKey     string    `json:"idempotency_key" gorm:"size:64;not null;uniqueIndex:idx_supplier_withdrawal_request"`
	Quota          int64     `json:"quota"`
	Status         string    `json:"status" gorm:"size:16;not null"`
	PayoutInfo     string    `json:"payout_info" gorm:"type:text;not null"`
	TransferNumber string    `json:"transfer_number" gorm:"size:128"`
	Note           string    `json:"note" gorm:"type:text"`
	ReviewedBy     int       `json:"reviewed_by"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type SupplierLedger struct {
	ID             int64     `json:"id" gorm:"primaryKey"`
	SupplierID     int       `json:"supplier_id" gorm:"not null;index"`
	Operation      string    `json:"operation" gorm:"size:160;not null;uniqueIndex"`
	Kind           string    `json:"kind" gorm:"size:32;not null"`
	AvailableDelta int64     `json:"available_delta"`
	FrozenDelta    int64     `json:"frozen_delta"`
	WithdrawalID   int64     `json:"withdrawal_id"`
	SettlementID   int64     `json:"settlement_id" gorm:"index"`
	ActorID        int       `json:"actor_id"`
	Reason         string    `json:"reason" gorm:"type:text"`
	CreatedAt      time.Time `json:"created_at"`
}

func (SupplierLedger) TableName() string { return "supplier_ledger" }

type SupplierPayout struct {
	SupplierID int    `json:"supplier_id" gorm:"primaryKey;autoIncrement:false"`
	Info       string `json:"info" gorm:"type:text;not null"`
}

type SupplierBalance struct {
	Available int64 `json:"available_quota"`
	Frozen    int64 `json:"frozen_quota"`
	Debt      int64 `json:"debt_quota"`
}

func supplierBalance(tx *gorm.DB, supplierID int) (SupplierBalance, error) {
	var balance SupplierBalance
	err := tx.Model(&SupplierLedger{}).Where("supplier_id = ?", supplierID).
		Select("COALESCE(SUM(available_delta), 0) AS available, COALESCE(SUM(frozen_delta), 0) AS frozen").Scan(&balance).Error
	return balance, err
}

func GetSupplierBalance(tx *gorm.DB, supplierID int) (SupplierBalance, error) {
	balance, err := supplierBalance(tx, supplierID)
	if balance.Available < 0 {
		balance.Debt = -balance.Available
		balance.Available = 0
	}
	return balance, err
}

func lockSupplierFinance(tx *gorm.DB, id int) error {
	var supplier Supplier
	if err := lockForUpdate(tx).First(&supplier, id).Error; err != nil {
		return err
	}
	if supplier.GroupName == nil || supplier.Status != SupplierActive && supplier.Status != SupplierSuspended {
		return ErrSupplierForbidden
	}
	return nil
}

func postSupplierLedger(tx *gorm.DB, entry SupplierLedger) error {
	balance, err := supplierBalance(tx, entry.SupplierID)
	if err != nil {
		return err
	}
	available := balance.Available + entry.AvailableDelta
	frozen := balance.Frozen + entry.FrozenDelta
	if available < -common.MaxWalletQuota || available > common.MaxWalletQuota || frozen < 0 || frozen > common.MaxWalletQuota {
		return ErrSupplierConflict
	}
	return tx.Create(&entry).Error
}

func CreateSupplierWithdrawal(db *gorm.DB, supplierID int, quota int64, key string) (SupplierWithdrawal, error) {
	var withdrawal SupplierWithdrawal
	if quota <= 0 || quota > common.MaxWalletQuota || !validSupplierOperationKey(key) {
		return withdrawal, ErrSupplierTerms
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplierFinance(tx, supplierID); err != nil {
			return err
		}
		err := tx.Where("supplier_id = ? AND request_key = ?", supplierID, key).Take(&withdrawal).Error
		if err == nil {
			if withdrawal.Quota != quota {
				return ErrSupplierConflict
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		balance, err := supplierBalance(tx, supplierID)
		if err != nil {
			return err
		}
		if quota > balance.Available {
			return ErrSupplierConflict
		}
		var payout SupplierPayout
		if err := tx.First(&payout, supplierID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSupplierConflict
			}
			return err
		}
		if payout.Info == "" {
			return ErrSupplierConflict
		}
		withdrawal = SupplierWithdrawal{SupplierID: supplierID, Quota: quota, RequestKey: key, PayoutInfo: payout.Info, Status: "pending"}
		if err := tx.Create(&withdrawal).Error; err != nil {
			return err
		}
		return postSupplierLedger(tx, SupplierLedger{
			SupplierID: supplierID, WithdrawalID: withdrawal.ID, Operation: fmt.Sprintf("withdrawal:%d:freeze", withdrawal.ID),
			Kind: "withdrawal_freeze", AvailableDelta: -quota, FrozenDelta: quota,
		})
	})
	return withdrawal, err
}

func ReviewSupplierWithdrawal(db *gorm.DB, id int64, actorID int, paid bool, transfer, note string) (SupplierWithdrawal, error) {
	var withdrawal SupplierWithdrawal
	transfer, note = strings.TrimSpace(transfer), strings.TrimSpace(note)
	if len(transfer) > 128 || len(note) > 2000 || (!paid && note == "") || paid != (transfer != "") {
		return withdrawal, ErrSupplierTerms
	}
	status, kind := "rejected", "withdrawal_release"
	if paid {
		status, kind = "paid", "withdrawal_paid"
	}
	if err := db.Select("id", "supplier_id").First(&withdrawal, id).Error; err != nil {
		return withdrawal, err
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplierFinance(tx, withdrawal.SupplierID); err != nil {
			return err
		}
		if err := tx.First(&withdrawal, id).Error; err != nil {
			return err
		}
		if withdrawal.Status == status && withdrawal.TransferNumber == transfer && withdrawal.Note == note {
			return nil
		}
		if withdrawal.Status != "pending" {
			return ErrSupplierConflict
		}
		entry := SupplierLedger{
			SupplierID: withdrawal.SupplierID, WithdrawalID: id, Operation: fmt.Sprintf("withdrawal:%d:review", id),
			Kind: kind, FrozenDelta: -withdrawal.Quota, ActorID: actorID, Reason: note,
		}
		if !paid {
			entry.AvailableDelta = withdrawal.Quota
		}
		if err := postSupplierLedger(tx, entry); err != nil {
			return err
		}
		withdrawal.Status, withdrawal.TransferNumber, withdrawal.Note, withdrawal.ReviewedBy = status, transfer, note, actorID
		return tx.Save(&withdrawal).Error
	})
	return withdrawal, err
}

func validSupplierOperationKey(key string) bool {
	if len(key) == 0 || len(key) > 64 {
		return false
	}
	for _, char := range key {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func AdjustSupplierBalance(db *gorm.DB, id, actorID int, quota int64, key, reason string) (SupplierLedger, error) {
	var entry SupplierLedger
	reason = strings.TrimSpace(reason)
	if quota == 0 || quota < -common.MaxWalletQuota || quota > common.MaxWalletQuota || !validSupplierOperationKey(key) || reason == "" || len(reason) > 2000 {
		return entry, ErrSupplierTerms
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplierFinance(tx, id); err != nil {
			return err
		}
		operation := fmt.Sprintf("adjustment:%d:%s", id, key)
		err := tx.Where("operation = ?", operation).Take(&entry).Error
		if err == nil {
			if entry.AvailableDelta != quota || entry.Reason != reason {
				return ErrSupplierConflict
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		entry = SupplierLedger{SupplierID: id, Operation: operation, Kind: "manual_adjustment", AvailableDelta: quota, Reason: reason, ActorID: actorID}
		return postSupplierLedger(tx, entry)
	})
	return entry, err
}

func SaveSupplierPayout(db *gorm.DB, supplierID int, info string) (SupplierPayout, error) {
	payout := SupplierPayout{SupplierID: supplierID, Info: strings.TrimSpace(info)}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplierFinance(tx, supplierID); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "supplier_id"}}, DoUpdates: clause.AssignmentColumns([]string{"info"}),
		}).Create(&payout).Error
	})
	return payout, err
}
