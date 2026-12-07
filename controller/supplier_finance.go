package controller

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func supplierFinanceOwner(c *gin.Context) int {
	identity, _ := middleware.CurrentSupplier(c)
	return identity.ID
}

func SupplierBalance(c *gin.Context) {
	balance, err := model.GetSupplierBalance(model.DB.WithContext(c.Request.Context()), supplierFinanceOwner(c))
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, balance)
}

func supplierFinancePage[T any](c *gin.Context, query *gorm.DB, order string) {
	page := common.GetPageQuery(c)
	var total int64
	if err := query.Model(new(T)).Count(&total).Error; err != nil {
		supplierError(c, err)
		return
	}
	items := make([]T, 0)
	if err := query.Order(order).Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Find(&items).Error; err != nil {
		supplierError(c, err)
		return
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

func SupplierDailyUsage(c *gin.Context) {
	query := model.DB.WithContext(c.Request.Context()).Where("supplier_id = ?", supplierFinanceOwner(c))
	start, end := c.Query("start_date"), c.Query("end_date")
	for _, date := range []string{start, end} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				supplierError(c, model.ErrSupplierTerms)
				return
			}
		}
	}
	if start != "" {
		query = query.Where("day >= ?", start)
	}
	if end != "" {
		query = query.Where("day <= ?", end)
	}
	if start != "" && end != "" && start > end {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	if raw := c.Query("channel_id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			supplierError(c, model.ErrSupplierTerms)
			return
		}
		query = query.Where("channel_id = ?", id)
	}
	if name := c.Query("model"); name != "" {
		query = query.Where("model_name = ?", name)
	}
	supplierFinancePage[model.SupplierUsageDaily](c, query, "day DESC, id DESC")
}

func supplierFinanceQuery(c *gin.Context, admin bool) *gorm.DB {
	query := model.DB.WithContext(c.Request.Context())
	if !admin {
		return query.Where("supplier_id = ?", supplierFinanceOwner(c))
	}
	if raw := c.Query("supplier_id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			supplierError(c, model.ErrSupplierTerms)
			return nil
		}
		return query.Where("supplier_id = ?", id)
	}
	return query
}

func ListSupplierSettlements(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if query := supplierFinanceQuery(c, admin); query != nil {
			supplierFinancePage[model.SupplierSettlement](c, query, "week DESC, id DESC")
		}
	}
}

func GetSupplierSettlement(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := supplierRouteID(c)
		if id == 0 {
			return
		}
		query := supplierFinanceQuery(c, admin)
		if query == nil {
			return
		}
		var statement model.SupplierSettlement
		if err := query.First(&statement, id).Error; err != nil {
			supplierError(c, err)
			return
		}
		week, err := time.Parse(time.DateOnly, statement.Week)
		if err != nil {
			supplierError(c, err)
			return
		}
		db := model.DB.WithContext(c.Request.Context())
		daily := make([]model.SupplierUsageDaily, 0)
		if err := db.Where("supplier_id = ? AND day >= ? AND day < ?", statement.SupplierID, statement.Week, week.AddDate(0, 0, 7).Format(time.DateOnly)).
			Order("day, id").Find(&daily).Error; err != nil {
			supplierError(c, err)
			return
		}
		adjustments := make([]model.SupplierUsageAdjustment, 0)
		if err := db.Where("supplier_id = ? AND settlement_id = ?", statement.SupplierID, statement.ID).Order("id").Find(&adjustments).Error; err != nil {
			supplierError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"settlement": statement, "daily": daily, "adjustments": adjustments})
	}
}

func ListSupplierWithdrawals(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if query := supplierFinanceQuery(c, admin); query != nil {
			supplierFinancePage[model.SupplierWithdrawal](c, query, "id DESC")
		}
	}
}

func CreateSupplierWithdrawal(c *gin.Context) {
	var input struct {
		Quota int64 `json:"quota"`
	}
	if !decodeSupplierBody(c, &input, false, "quota") {
		return
	}
	withdrawal, err := model.CreateSupplierWithdrawal(model.DB.WithContext(c.Request.Context()), supplierFinanceOwner(c), input.Quota, c.GetHeader("Idempotency-Key"))
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, withdrawal)
}

func ReviewSupplierWithdrawal(paid bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := supplierRouteID(c)
		if id == 0 {
			return
		}
		var input struct {
			TransferNumber string `json:"transfer_number"`
			Note           string `json:"note"`
		}
		if !decodeSupplierBody(c, &input, false, "transfer_number", "note") {
			return
		}
		withdrawal, err := model.ReviewSupplierWithdrawal(model.DB.WithContext(c.Request.Context()), int64(id), c.GetInt("id"), paid, input.TransferNumber, input.Note)
		if err != nil {
			supplierError(c, err)
			return
		}
		common.ApiSuccess(c, withdrawal)
	}
}

func AdjustSupplierBalance(c *gin.Context) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	var input struct {
		Quota  int64  `json:"quota"`
		Reason string `json:"reason"`
	}
	if !decodeSupplierBody(c, &input, false, "quota", "reason") {
		return
	}
	entry, err := model.AdjustSupplierBalance(model.DB.WithContext(c.Request.Context()), id, c.GetInt("id"), input.Quota, c.GetHeader("Idempotency-Key"), input.Reason)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, entry)
}

func GetSupplierPayout(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := supplierFinanceOwner(c)
		if admin {
			id = supplierRouteID(c)
			if id == 0 {
				return
			}
			var supplier model.Supplier
			if err := model.DB.WithContext(c.Request.Context()).Select("id").First(&supplier, id).Error; err != nil {
				supplierError(c, err)
				return
			}
		}
		payout := model.SupplierPayout{SupplierID: id}
		if err := model.DB.WithContext(c.Request.Context()).First(&payout, id).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			supplierError(c, err)
			return
		}
		common.ApiSuccess(c, payout)
	}
}

func PutSupplierPayout(c *gin.Context) {
	var input struct {
		Info *string `json:"info"`
	}
	if !decodeSupplierBody(c, &input, false, "info") {
		return
	}
	if input.Info == nil || len(*input.Info) > 4000 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	payout, err := model.SaveSupplierPayout(model.DB.WithContext(c.Request.Context()), supplierFinanceOwner(c), *input.Info)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, payout)
}

func RecalculateSupplierDay(c *gin.Context) {
	var input struct {
		Date string `json:"date"`
	}
	if !decodeSupplierBody(c, &input, false, "date") {
		return
	}
	if err := model.RecalculateSupplierDay(c.Request.Context(), input.Date, time.Now()); err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"date": input.Date})
}
