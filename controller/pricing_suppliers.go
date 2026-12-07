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
	"context"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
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
	MaxContextLength *int64   `json:"max_context_length,omitempty"`
	Availability7d   *float64 `json:"availability_7d,omitempty"`
}

type supplierOverviewSnapshot struct {
	expires time.Time
	numbers map[string]supplierOverviewNumbers
}

var supplierOverviewCache = struct {
	sync.RWMutex
	refresh singleflight.Group
	byGroup map[string]supplierOverviewSnapshot
}{byGroup: make(map[string]supplierOverviewSnapshot)}

// Only group-level aggregates are cached. Authorization, profile visibility and
// account preferences are applied to each response.
func cachedSupplierOverview(ctx context.Context, userGroup string) map[string]supplierOverviewNumbers {
	supplierOverviewCache.RLock()
	snapshot := supplierOverviewCache.byGroup[userGroup]
	supplierOverviewCache.RUnlock()
	if time.Now().Before(snapshot.expires) {
		return snapshot.numbers
	}
	value, _, _ := supplierOverviewCache.refresh.Do(userGroup, func() (any, error) {
		supplierOverviewCache.RLock()
		snapshot := supplierOverviewCache.byGroup[userGroup]
		supplierOverviewCache.RUnlock()
		if time.Now().Before(snapshot.expires) {
			return snapshot.numbers, nil
		}
		numbers := buildSupplierOverview(context.WithoutCancel(ctx), userGroup)
		supplierOverviewCache.Lock()
		if len(supplierOverviewCache.byGroup) >= 128 {
			clear(supplierOverviewCache.byGroup)
		}
		supplierOverviewCache.byGroup[userGroup] = supplierOverviewSnapshot{
			expires: time.Now().Add(15 * time.Second), numbers: numbers,
		}
		supplierOverviewCache.Unlock()
		return numbers, nil
	})
	return value.(map[string]supplierOverviewNumbers)
}

func buildSupplierOverview(ctx context.Context, userGroup string) map[string]supplierOverviewNumbers {
	numbers := make(map[string]supplierOverviewNumbers)
	families := make(map[string]map[int]struct{})
	for _, item := range model.GetPricing() {
		billingModel, priced := item.SetBaseModelPricing(service.ResolveBillingModelName(item.ModelName))
		expressionPriced := item.BillingMode == billing_setting.BillingModeTieredExpr ||
			!item.OrdinaryPricing && slices.ContainsFunc(item.BillingPluginVariants, func(variant model.PricingPluginVariant) bool {
				return variant.BillingMode == billing_setting.BillingModeTieredExpr
			})
		// A legacy task ratio without an explicit per-call price does not
		// represent a public input-token price for a task-only model.
		hasBasePrice := priced && !expressionPriced && (item.QuotaType == 1 || item.BillingUsageSchema == nil || item.OrdinaryPricing)
		for _, group := range item.EnableGroup {
			row := numbers[group]
			row.ModelCount++
			if item.ContextLength != nil && (row.MaxContextLength == nil || *item.ContextLength > *row.MaxContextLength) {
				row.MaxContextLength = item.ContextLength
			}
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
	for group, row := range numbers {
		uptime, err := perfmetrics.SupplierUptime7Days(ctx, group)
		if err != nil {
			common.SysError("supplier overview uptime: " + err.Error())
			continue
		}
		row.Availability7d = uptime
		numbers[group] = row
	}
	return numbers
}

func pricingSupplierOverviews(c *gin.Context) map[string]supplierOverview {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usable := service.GetUserUsableGroups(userGroup)
	profiles := supplier_setting.GetProfiles()
	numbers := cachedSupplierOverview(c.Request.Context(), userGroup)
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
