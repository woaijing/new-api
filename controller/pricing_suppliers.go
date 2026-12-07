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
	"cmp"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
)

type supplierOverview struct {
	Name string `json:"name"`
	pricingSupplier
	supplierOverviewNumbers
	Disabled bool `json:"disabled"`
}

type supplierOverviewNumbers struct {
	ModelCount       int      `json:"model_count"`
	ModelFamilyCount int      `json:"model_family_count"`
	MinInputPrice    *float64 `json:"min_input_price_per_million,omitempty"`
	MinRequestPrice  *float64 `json:"min_price_per_request,omitempty"`
	MaxContextLength *int     `json:"max_context_length,omitempty"`
	Availability7d   *float64 `json:"availability_7d,omitempty"`
}

type supplierOverviewSnapshot struct {
	expires time.Time
	numbers map[string]supplierOverviewNumbers
}

var supplierOverviewCache = struct {
	sync.Mutex
	byGroup map[string]supplierOverviewSnapshot
}{byGroup: make(map[string]supplierOverviewSnapshot)}

// Only group-level aggregates are cached. Authorization, profile visibility and
// account preferences are applied to each response.
func cachedSupplierOverview(userGroup string) map[string]supplierOverviewNumbers {
	const ttl = 15 * time.Second
	supplierOverviewCache.Lock()
	defer supplierOverviewCache.Unlock()

	if snapshot := supplierOverviewCache.byGroup[userGroup]; time.Now().Before(snapshot.expires) {
		return snapshot.numbers
	}
	numbers := make(map[string]supplierOverviewNumbers)
	families := make(map[string]map[int]struct{})
	for _, item := range model.GetPricing() {
		billingModel := service.ResolveBillingModelName(item.ModelName)
		item = publicPricingModel(item, billingModel)
		expressionPriced := item.BillingMode == billing_setting.BillingModeTieredExpr ||
			slices.ContainsFunc(item.BillingPluginVariants, func(variant model.PricingPluginVariant) bool {
				return variant.BillingMode == billing_setting.BillingModeTieredExpr
			})
		// A legacy task ratio without an explicit per-call price does not
		// represent a public input-token price for a task-only model.
		hasBasePrice := !expressionPriced && (item.QuotaType == 1 || item.BillingUsageSchema == nil || item.OrdinaryPricing)
		for _, group := range item.EnableGroup {
			row := numbers[group]
			row.ModelCount++
			if item.VendorID > 0 {
				if families[group] == nil {
					families[group] = make(map[int]struct{})
				}
				families[group][item.VendorID] = struct{}{}
				row.ModelFamilyCount = len(families[group])
			}
			if hasBasePrice {
				ratio := service.ResolveGroupRatio(userGroup, group, billingModel).GroupRatio
				minimum := &row.MinInputPrice
				price := item.ModelRatio * 1_000_000 / common.QuotaPerUnit * ratio
				if item.QuotaType == 1 {
					minimum = &row.MinRequestPrice
					price = item.ModelPrice * ratio
				}
				if price >= 0 && !math.IsInf(price, 0) && (*minimum == nil || price < **minimum) {
					*minimum = &price
				}
			}
			numbers[group] = row
		}
	}
	if len(supplierOverviewCache.byGroup) >= 128 {
		clear(supplierOverviewCache.byGroup)
	}
	supplierOverviewCache.byGroup[userGroup] = supplierOverviewSnapshot{expires: time.Now().Add(ttl), numbers: numbers}
	return numbers
}

// Resolve legacy aliases and expression modes the same way as HTTP billing.
// Plugin models already carry their provider-specific display pricing.
func publicPricingModel(item model.Pricing, billingModel string) model.Pricing {
	if billingModel == item.ModelName || item.BillingUsageSchema != nil || len(item.BillingPluginVariants) > 0 {
		return item
	}
	item.BillingMode, item.BillingExpr = "", ""
	if billing_setting.GetBillingMode(billingModel) == billing_setting.BillingModeTieredExpr {
		item.BillingMode = billing_setting.BillingModeTieredExpr
		item.BillingExpr, _ = billing_setting.GetBillingExpr(billingModel)
	}
	item.QuotaType = 0
	item.ModelPrice = 0
	if price, ok := ratio_setting.GetModelPrice(billingModel, false); ok {
		item.QuotaType = 1
		item.ModelPrice, item.ModelRatio, item.CompletionRatio = price, 0, 0
	} else {
		item.ModelRatio, _, _ = ratio_setting.GetModelRatio(billingModel)
		item.CompletionRatio = ratio_setting.GetCompletionRatio(billingModel)
	}
	for _, entry := range []struct {
		dst    **float64
		lookup func(string) (float64, bool)
	}{
		{&item.CacheRatio, ratio_setting.GetCacheRatio},
		{&item.CreateCacheRatio, ratio_setting.GetCreateCacheRatio},
		{&item.ImageRatio, ratio_setting.GetImageRatio},
	} {
		*entry.dst = nil
		if ratio, ok := entry.lookup(billingModel); ok {
			*entry.dst = &ratio
		}
	}
	item.AudioRatio, item.AudioCompletionRatio = nil, nil
	if ratio_setting.ContainsAudioRatio(billingModel) {
		item.AudioRatio = new(ratio_setting.GetAudioRatio(billingModel))
	}
	if ratio_setting.ContainsAudioCompletionRatio(billingModel) {
		item.AudioCompletionRatio = new(ratio_setting.GetAudioCompletionRatio(billingModel))
	}
	return item
}

func pricingSupplierOverviews(c *gin.Context) map[string]supplierOverview {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usable := service.GetUserUsableGroups(userGroup)
	profiles := supplier_setting.GetProfiles()
	numbers := cachedSupplierOverview(userGroup)
	settings, _ := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting)
	disabled := make(map[string]bool)
	for name, groups := range settings.DisabledSuppliers {
		enabled := model.GetCachedModelEnableGroups(name)
		for _, group := range groups {
			if slices.Contains(enabled, group) {
				disabled[group] = true
			}
		}
	}
	result := make(map[string]supplierOverview, len(usable))
	for group := range usable {
		profile := profiles[group]
		if group == "auto" || profile.Hidden {
			continue
		}
		result[group] = supplierOverview{
			Name: group, pricingSupplier: publicSupplierProfile(group, profile),
			supplierOverviewNumbers: numbers[group], Disabled: disabled[group],
		}
	}
	return result
}

func GetPricingSuppliers(c *gin.Context) {
	suppliers := pricingSupplierOverviews(c)
	result := make([]supplierOverview, 0, len(suppliers))
	for _, supplier := range suppliers {
		result = append(result, supplier)
	}
	slices.SortFunc(result, func(a, b supplierOverview) int {
		if a.Sort != b.Sort {
			return cmp.Compare(a.Sort, b.Sort)
		}
		return cmp.Compare(a.Name, b.Name)
	})
	common.ApiSuccess(c, result)
}

func GetPricingSupplier(c *gin.Context) {
	supplier, ok := pricingSupplierOverviews(c)[c.Param("name")]
	if !ok {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Supplier not found"))
		return
	}
	common.ApiSuccess(c, supplier)
}
