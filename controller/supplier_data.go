package controller

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type supplierDataRange struct {
	Start int64 `form:"start_timestamp" binding:"required,gt=0"`
	End   int64 `form:"end_timestamp" binding:"required,gt=0"`
}

func (r supplierDataRange) valid() bool {
	// Keep both timestamps representable as settlement date labels.
	const endOfYear9999 = 253402300800
	return r.End > r.Start && r.End <= endOfYear9999 && r.End-r.Start <= 31*86400
}

func GetSupplierLogs(c *gin.Context) {
	identity, ok := middleware.CurrentSupplier(c)
	if !ok {
		supplierError(c, model.ErrSupplierForbidden)
		return
	}
	var input struct {
		supplierDataRange
		ModelName      string `form:"model_name"`
		ChannelID      int    `form:"channel_id" binding:"omitempty,gt=0"`
		UserID         int    `form:"user_id" binding:"omitempty,gt=0"`
		RequestID      string `form:"request_id" binding:"max=64"`
		IncludeRefunds bool   `form:"include_refunds"`
	}
	page := common.GetPageQuery(c)
	if err := c.ShouldBindQuery(&input); err != nil || !input.supplierDataRange.valid() ||
		page.GetPage() < 1 || page.GetPageSize() < 1 || page.GetPage() > math.MaxInt/page.GetPageSize() {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	items, total, err := model.GetSupplierRequestLogs(c.Request.Context(), identity.ID, identity.GroupName, model.SupplierLogFilter{
		Start: input.Start, End: input.End, ModelName: input.ModelName, ChannelID: input.ChannelID,
		UserID: input.UserID, RequestID: input.RequestID, IncludeRefunds: input.IncludeRefunds,
	}, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		supplierError(c, err)
		return
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

func GetSupplierStats(c *gin.Context) {
	identity, ok := middleware.CurrentSupplier(c)
	if !ok {
		supplierError(c, model.ErrSupplierForbidden)
		return
	}
	var input supplierDataRange
	if err := c.ShouldBindQuery(&input); err != nil || !input.valid() {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	items, err := model.GetSupplierUsageStats(c.Request.Context(), identity.ID, identity.GroupName, input.Start, input.End)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items})
}
