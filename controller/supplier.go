package controller

import (
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var supplierGroupPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func supplierError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrSupplierConsumeLogsRequired):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Supplier operation is forbidden"), gin.H{"code": "SUPPLIER_CONSUME_LOGS_REQUIRED"})
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Supplier record not found"), gin.H{"code": "SUPPLIER_NOT_FOUND"})
	case errors.Is(err, model.ErrSupplierConflict):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Supplier status or group name conflicts with existing data"), gin.H{"code": "SUPPLIER_CONFLICT"})
	case errors.Is(err, model.ErrSupplierForbidden):
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Supplier operation is forbidden"), gin.H{"code": "SUPPLIER_FORBIDDEN"})
	case errors.Is(err, model.ErrSupplierTerms), errors.Is(err, model.ErrSupplierProfile):
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid supplier parameters"), gin.H{"code": "SUPPLIER_INVALID"})
	default:
		common.SysError(common.LogText("supplier request failed: %s", err.Error()))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"), gin.H{"code": "SUPPLIER_INTERNAL_ERROR"})
	}
}

func decodeSupplierBody(c *gin.Context, target any, optional bool, fields ...string) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10))
	if err == nil && optional && len(body) == 0 {
		return true
	}
	var values map[string]common.RawMessage
	if err == nil && common.Unmarshal(body, &values) == nil && values != nil {
		for key := range values {
			if !slices.Contains(fields, key) {
				supplierError(c, model.ErrSupplierTerms)
				return false
			}
		}
		if common.Unmarshal(body, target) == nil {
			return true
		}
	}
	supplierError(c, model.ErrSupplierTerms)
	return false
}

func ApplySupplier(c *gin.Context) {
	if c.GetInt("role") != common.RoleCommonUser {
		supplierError(c, model.ErrSupplierForbidden)
		return
	}
	var input struct {
		DisplayName     string `json:"display_name"`
		Contact         string `json:"contact"`
		ApplicationNote string `json:"application_note"`
	}
	if !decodeSupplierBody(c, &input, false, "display_name", "contact", "application_note") {
		return
	}
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	input.Contact = strings.TrimSpace(input.Contact)
	if input.DisplayName == "" || utf8.RuneCountInString(input.DisplayName) > 128 ||
		input.Contact == "" || len(input.Contact) > 1024 || len(input.ApplicationNote) > 4096 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	supplier, err := model.ApplyForSupplier(c.GetInt("id"), input.DisplayName, input.Contact, input.ApplicationNote)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, supplier)
}

func GetSupplierApplication(c *gin.Context) {
	supplier, err := model.FindSupplierByUser(c.GetInt("id"))
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, supplier)
}

func GetSupplierSelf(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	var supplier model.Supplier
	if err := model.DB.Where("id = ? AND user_id = ?", identity.ID, c.GetInt("id")).Take(&supplier).Error; err != nil {
		supplierError(c, err)
		return
	}
	if supplier.GroupName == nil || (supplier.Status != model.SupplierActive && supplier.Status != model.SupplierSuspended) {
		supplierError(c, model.ErrSupplierForbidden)
		return
	}
	minimum, maximum := supplier.EffectiveRatioBounds(model.GetSupplierOnboarding())
	common.ApiSuccess(c, struct {
		*model.Supplier
		EffectiveRatioMin    float64                  `json:"effective_ratio_min"`
		EffectiveRatioMax    float64                  `json:"effective_ratio_max"`
		Profile              supplier_setting.Profile `json:"profile"`
		SupplierChannelTypes []int                    `json:"supplier_channel_types"`
	}{
		Supplier:             &supplier,
		EffectiveRatioMin:    minimum,
		EffectiveRatioMax:    maximum,
		Profile:              supplier_setting.GetProfile(*supplier.GroupName),
		SupplierChannelTypes: append([]int{}, model.GetSupplierChannelPolicy().Types...),
	})
}

func PutSupplierProfile(c *gin.Context) {
	var input struct {
		LongDescription *string   `json:"long_description"`
		Website         *string   `json:"website"`
		DisplayName     *string   `json:"display_name"`
		Description     *string   `json:"description"`
		Icon            *string   `json:"icon"`
		Tags            *[]string `json:"tags"`
	}
	if !decodeSupplierBody(c, &input, false, "display_name", "description", "icon", "tags", "long_description", "website") {
		return
	}
	if input.Icon != nil {
		*input.Icon = strings.TrimSpace(*input.Icon)
	}
	identity, _ := middleware.CurrentSupplier(c)
	profile, err := model.UpdateSupplierProfile(identity.ID, c.GetInt("id"), func(profile *supplier_setting.Profile) {
		if input.DisplayName != nil {
			profile.DisplayName = *input.DisplayName
		}
		if input.Description != nil {
			profile.Description = *input.Description
		}
		if input.LongDescription != nil {
			profile.LongDescription = *input.LongDescription
		}
		if input.Website != nil {
			profile.Website = *input.Website
		}
		if input.Icon != nil {
			profile.Icon = *input.Icon
		}
		if input.Tags != nil {
			profile.Tags = *input.Tags
		}
	})
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, profile)
}

func ListSuppliers(c *gin.Context) {
	query := model.DB.Model(&model.Supplier{})
	switch status := c.Query("status"); status {
	case model.SupplierPending, model.SupplierActive, model.SupplierSuspended, model.SupplierRejected:
		query = query.Where("status = ?", status)
	case "":
	default:
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	page := common.GetPageQuery(c)
	if page.GetPage() < 1 || page.GetPageSize() < 1 || page.GetPage() > math.MaxInt/page.GetPageSize() {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		supplierError(c, err)
		return
	}
	items := make([]model.Supplier, 0)
	if err := query.Order("id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&items).Error; err != nil {
		supplierError(c, err)
		return
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

func supplierRouteID(c *gin.Context) int {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		supplierError(c, model.ErrSupplierTerms)
		return 0
	}
	return id
}

func GetSupplier(c *gin.Context) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	var supplier model.Supplier
	if err := model.DB.First(&supplier, id).Error; err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, &supplier)
}

type supplierRatioOverride struct {
	present bool
	value   *float64
}

func (o *supplierRatioOverride) UnmarshalJSON(raw []byte) error {
	o.present = true
	return common.Unmarshal(raw, &o.value)
}

type supplierTermsInput struct {
	CommissionBPS *int                  `json:"commission_bps"`
	RatioMin      supplierRatioOverride `json:"ratio_min"`
	RatioMax      supplierRatioOverride `json:"ratio_max"`
	ReviewNote    *string               `json:"review_note"`
}

func (input supplierTermsInput) apply(supplier *model.Supplier) {
	if input.CommissionBPS != nil {
		supplier.CommissionBPS = *input.CommissionBPS
	}
	if input.RatioMin.present {
		supplier.RatioMin = input.RatioMin.value
	}
	if input.RatioMax.present {
		supplier.RatioMax = input.RatioMax.value
	}
	if input.ReviewNote != nil {
		supplier.ReviewNote = *input.ReviewNote
	}
}

func ApproveSupplier(c *gin.Context) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	var input struct {
		supplierTermsInput
		GroupName string `json:"group_name"`
	}
	if !decodeSupplierBody(c, &input, true, "group_name", "commission_bps", "ratio_min", "ratio_max", "review_note") {
		return
	}
	if input.GroupName != "" && (!supplierGroupPattern.MatchString(input.GroupName) || strings.EqualFold(input.GroupName, "auto")) ||
		input.ReviewNote != nil && len(*input.ReviewNote) > 4096 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	supplier, err := model.ApproveSupplier(id, c.GetInt("id"), input.GroupName, "", input.apply)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, supplier)
}

func RejectSupplier(c *gin.Context) {
	var input struct {
		ReviewNote string `json:"review_note"`
	}
	if !decodeSupplierBody(c, &input, false, "review_note") {
		return
	}
	input.ReviewNote = strings.TrimSpace(input.ReviewNote)
	if input.ReviewNote == "" || len(input.ReviewNote) > 4096 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	changeSupplierState(c, model.SupplierPending, model.SupplierRejected, input.ReviewNote)
}

func SuspendSupplier(c *gin.Context) {
	changeSupplierState(c, model.SupplierActive, model.SupplierSuspended, "")
}

func ResumeSupplier(c *gin.Context) {
	changeSupplierState(c, model.SupplierSuspended, model.SupplierActive, "")
}

func changeSupplierState(c *gin.Context, from, to, note string) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	supplier, err := model.UpdateSupplier(id, from, to, c.GetInt("id"), note, nil)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, supplier)
}

func PutSupplier(c *gin.Context) {
	id := supplierRouteID(c)
	if id == 0 {
		return
	}
	var input supplierTermsInput
	if !decodeSupplierBody(c, &input, false, "commission_bps", "ratio_min", "ratio_max", "review_note") {
		return
	}
	if input.ReviewNote != nil && len(*input.ReviewNote) > 4096 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	supplier, err := model.UpdateSupplier(id, "", "", c.GetInt("id"), "", input.apply)
	if err != nil {
		supplierError(c, err)
		return
	}
	common.ApiSuccess(c, supplier)
}
