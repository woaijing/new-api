package controller

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/supplierstats"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"

	"github.com/gin-gonic/gin"
)

type pricingSupplier struct {
	DisplayName     string   `json:"display_name"`
	Description     string   `json:"description"`
	LongDescription string   `json:"long_description,omitempty"`
	Website         string   `json:"website,omitempty"`
	JoinedAt        *int64   `json:"joined_at,omitempty"`
	Icon            string   `json:"icon"`
	Tags            []string `json:"tags"`
	Sort            int      `json:"sort"`
}

func publicSupplierProfile(group string, profile supplier_setting.Profile) pricingSupplier {
	if profile.DisplayName == "" {
		profile.DisplayName = group
	}
	if profile.Tags == nil {
		profile.Tags = []string{}
	}
	return pricingSupplier{
		DisplayName: profile.DisplayName, Description: profile.Description,
		LongDescription: profile.LongDescription, Website: profile.Website, JoinedAt: profile.JoinedAt,
		Icon: profile.Icon, Tags: profile.Tags, Sort: profile.Sort,
	}
}

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroup := service.GetUserUsableGroups(userGroup)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	profiles := supplier_setting.GetProfiles()
	suppliers := make(map[string]pricingSupplier, len(usableGroup))
	for group := range usableGroup {
		profile := profiles[group]
		if group == "auto" || profile.Hidden {
			continue
		}
		suppliers[group] = publicSupplierProfile(group, profile)
	}

	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
			continue
		}
		groupRatio[group] = service.GetUserGroupRatio(userGroup, group)
	}

	groupModelRatio := make(map[string]map[string]float64)
	snapshot := ratio_setting.GetGroupRatioSetting().GroupModelRatio.Snapshot()
	for i, item := range pricing {
		billingModelName := service.ResolveBillingModelName(item.ModelName)
		pricing[i] = publicPricingModel(item, billingModelName)
		for _, group := range item.EnableGroup {
			if _, visible := suppliers[group]; !visible {
				continue
			}
			resolved := service.ResolveGroupRatioWithSnapshot(userGroup, group, billingModelName, snapshot)
			if resolved.Source != "group_model" {
				continue
			}
			if groupModelRatio[group] == nil {
				groupModelRatio[group] = make(map[string]float64)
			}
			groupModelRatio[group][item.ModelName] = resolved.GroupRatio
		}
	}

	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"group_model_ratio":  groupModelRatio,
		"suppliers":          suppliers,
		"usable_group":       usableGroup,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(userGroup),
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

type pricingSupplierStats struct {
	RequestCount int64    `json:"request_count"`
	SuccessRate  float64  `json:"success_rate"`
	AvgTtftMs    int64    `json:"avg_ttft_ms"`
	AvgLatencyMs int64    `json:"avg_latency_ms"`
	AvgTps       float64  `json:"avg_tps"`
	WindowSec    int64    `json:"window_sec"`
	CacheHitRate *float64 `json:"cache_hit_rate,omitempty"`
}

func GetPricingSupplierStats(c *gin.Context) {
	getPricingSupplierStats(c, supplierstats.Get)
}

func getPricingSupplierStats(c *gin.Context, lookup func(string, string) (supplierstats.Stats, bool)) {
	const maxModelNameLength = 128
	modelName := c.Query("model")
	if strings.TrimSpace(modelName) == "" || !utf8.ValidString(modelName) || utf8.RuneCountInString(modelName) > maxModelNameLength {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}

	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroups := service.GetUserUsableGroups(userGroup)
	stats := make(map[string]pricingSupplierStats)
	visible := false
	enabledGroups := model.GetCachedModelEnableGroups(modelName)
	for _, group := range enabledGroups {
		_, usable := usableGroups[group]
		visible = visible || usable || group == "all"
		if !usable || group == "auto" || supplier_setting.GetProfile(group).Hidden {
			continue
		}
		if value, ok := lookup(modelName, group); ok {
			stats[group] = pricingSupplierStats(value)
		}
	}
	if !visible {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Model not found"))
		return
	}

	preferred, basis := service.PreferredSupplierGroups(c, modelName, enabledGroups, lookup)
	age := supplierstats.SnapshotAge()
	ageSeconds := age / time.Second
	if age == time.Duration(1<<63-1) {
		ageSeconds = -1
	}
	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"data":             stats,
		"preferred":        preferred,
		"basis":            basis,
		"snapshot_age_sec": ageSeconds,
	})
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
