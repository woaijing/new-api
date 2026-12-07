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

package controller

import (
	"errors"
	"math"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type supplierModelPrice struct {
	ModelName        string        `json:"model_name"`
	BillingModelName string        `json:"billing_model_name"`
	BasePrice        model.Pricing `json:"base_price"`
	ModelRatio       *float64      `json:"model_ratio"`
	CurrentRatio     float64       `json:"current_ratio"`
	RatioMin         float64       `json:"ratio_min"`
	RatioMax         float64       `json:"ratio_max"`
	UserPrice        supplierQuote `json:"user_price"`
}

// The public pricing API represents a quote as a base pricing row and the
// effective multiplier. This also represents request-dependent expressions.
type supplierQuote struct {
	Base  model.Pricing `json:"base"`
	Ratio float64       `json:"ratio"`
}

func GetSupplierPricing(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	supplier, err := model.FindSupplierByUser(c.GetInt("id"))
	if err != nil {
		supplierError(c, err)
		return
	}
	group := identity.GroupName
	minimum, maximum := supplier.EffectiveRatioBounds(model.GetSupplierOnboarding())
	names, err := model.EnabledSupplierPricingModels(model.DB, group)
	if err != nil {
		supplierError(c, err)
		return
	}
	catalog := make(map[string]model.Pricing)
	for _, price := range model.GetPricing() {
		catalog[price.ModelName] = price
	}
	snapshot := ratio_setting.GetGroupRatioSetting().GroupModelRatio.Snapshot()
	prices := make([]supplierModelPrice, 0, len(names))
	for _, name := range names {
		price, ok := catalog[name]
		if !ok {
			continue
		}
		canonical, priced := resolveConfiguredBillingModel(name)
		if !priced {
			continue
		}
		if canonical != name {
			price.SetBaseModelPricing(canonical)
		}
		price.EnableGroup = []string{group}
		ratio := service.ResolveSupplierGroupRatioWithSnapshot(group, canonical, snapshot)
		row := supplierModelPrice{
			ModelName: name, BillingModelName: canonical, BasePrice: price, CurrentRatio: ratio.GroupRatio,
			RatioMin: minimum, RatioMax: maximum, UserPrice: supplierQuote{Base: price, Ratio: ratio.GroupRatio},
		}
		if ratio.Source == "group_model" {
			row.ModelRatio = &ratio.GroupRatio
		}
		prices = append(prices, row)
	}
	common.ApiSuccess(c, prices)
}

func PutSupplierPricing(c *gin.Context) {
	var input struct {
		Ratios map[string]*float64 `json:"ratios"`
	}
	if !decodeSupplierBody(c, &input, false, "ratios") {
		return
	}
	if len(input.Ratios) == 0 {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	identity, _ := middleware.CurrentSupplier(c)
	err := model.UpdateSupplierModelRatios(identity.ID, c.GetInt("id"), c.ClientIP(), input.Ratios, resolveConfiguredBillingModel)
	var invalid *model.SupplierPricingError
	switch {
	case errors.As(err, &invalid):
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid supplier parameters"), gin.H{
			"code": "SUPPLIER_INVALID", "model": invalid.Model, "reason": invalid.Reason,
			"ratio_min": invalid.Minimum, "ratio_max": invalid.Maximum,
		})
	case err != nil:
		supplierError(c, err)
	default:
		common.ApiSuccess(c, nil)
	}
}

func resolveConfiguredBillingModel(name string) (string, bool) {
	canonical := service.ResolveBillingModelName(name)
	if _, ok := ratio_setting.GetModelPrice(canonical, false); ok || ratio_setting.HasConfiguredModelRatio(canonical) {
		return canonical, true
	}
	if billing_setting.GetBillingMode(canonical) == billing_setting.BillingModeTieredExpr {
		expr, ok := billing_setting.GetBillingExpr(canonical)
		return canonical, ok && expr != ""
	}
	return canonical, false
}

func ListSupplierPriceChanges(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	listSupplierPriceChanges(c, identity.ID)
}

func ListAdminSupplierPriceChanges(c *gin.Context) {
	listSupplierPriceChanges(c, 0)
}

func listSupplierPriceChanges(c *gin.Context, supplierID int) {
	page := common.GetPageQuery(c)
	if page.GetPage() < 1 || page.GetPageSize() < 1 || page.GetPage() > math.MaxInt/page.GetPageSize() {
		supplierError(c, model.ErrSupplierTerms)
		return
	}
	query := model.DB.Model(&model.SupplierPriceChange{})
	if supplierID != 0 {
		query = query.Where("supplier_id = ?", supplierID)
	}
	var total int64
	var rows []model.SupplierPriceChange
	if err := query.Count(&total).Error; err != nil {
		supplierError(c, err)
		return
	}
	if err := query.Order("id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&rows).Error; err != nil {
		supplierError(c, err)
		return
	}
	page.SetTotal(int(total))
	page.SetItems(rows)
	common.ApiSuccess(c, page)
}
