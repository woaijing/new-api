package controller

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func BlockSupplierUser(c *gin.Context) {
	var input struct {
		UserID int    `json:"user_id"`
		Reason string `json:"reason"`
	}
	if !decodeSupplierBody(c, &input, false, "user_id", "reason") {
		return
	}
	if input.UserID <= 0 || len(input.Reason) > 4096 || strings.ContainsRune(input.Reason, 0) {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	identity, _ := middleware.CurrentSupplier(c)
	err := model.SetSupplierUserBlock(identity.ID, c.GetInt("id"), input.UserID, input.Reason, true)
	if errors.Is(err, model.ErrSupplierUserBlockLimit) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Invalid supplier parameters"), gin.H{"code": "SUPPLIER_USER_BLOCK_LIMIT"})
		return
	}
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func UnblockSupplierUser(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	unblockSupplierUser(c, identity.ID, c.GetInt("id"))
}

func AdminUnblockSupplierUser(c *gin.Context) {
	if id := supplierRouteID(c); id != 0 {
		unblockSupplierUser(c, id, 0)
	}
}

func unblockSupplierUser(c *gin.Context, supplierID, ownerID int) {
	userID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || userID <= 0 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	if err := model.SetSupplierUserBlock(supplierID, ownerID, userID, "", false); err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func ListOwnSupplierUserBlocks(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	listSupplierUserBlocks(c, identity.ID)
}

func AdminListSupplierUserBlocks(c *gin.Context) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	var supplier model.Supplier
	if err := model.DB.Select("id").First(&supplier, id).Error; err != nil {
		supplierError(c, err)
		return
	}
	listSupplierUserBlocks(c, id)
}

func listSupplierUserBlocks(c *gin.Context, supplierID int) {
	page := common.GetPageQuery(c)
	if page.GetPage() < 1 || page.GetPageSize() < 1 || page.GetPage() > math.MaxInt/page.GetPageSize() {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	if err := model.ListSupplierUserBlocks(supplierID, page); err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, page)
}
