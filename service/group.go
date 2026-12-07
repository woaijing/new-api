package service

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func GetUserUsableGroups(userGroup string) map[string]string {
	groupsCopy := setting.GetUserUsableGroupsCopy()
	if userGroup != "" {
		specialSettings, b := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.Get(userGroup)
		if b {
			// 处理特殊可用分组
			for specialGroup, desc := range specialSettings {
				if after, ok := strings.CutPrefix(specialGroup, "-:"); ok {
					// 移除分组
					groupToRemove := after
					delete(groupsCopy, groupToRemove)
				} else if after, ok := strings.CutPrefix(specialGroup, "+:"); ok {
					// 添加分组
					groupToAdd := after
					groupsCopy[groupToAdd] = desc
				} else {
					// 直接添加分组
					groupsCopy[specialGroup] = desc
				}
			}
		}
		// 如果userGroup不在UserUsableGroups中，返回UserUsableGroups + userGroup。
		// 描述是英文源文本，由 web 控制台翻译；管理员配置的描述原样显示。
		if _, ok := groupsCopy[userGroup]; !ok {
			groupsCopy[userGroup] = "User group"
		}
	}
	return groupsCopy
}

func GroupInUserUsableGroups(userGroup, groupName string) bool {
	_, ok := GetUserUsableGroups(userGroup)[groupName]
	return ok
}

func IsUserSelectableGroup(userGroup, groupName string) bool {
	if groupName == "" || groupName == "auto" {
		return false
	}
	return GroupInUserUsableGroups(userGroup, groupName) && ratio_setting.ContainsGroupRatio(groupName)
}

// GetUserAutoGroup 根据用户分组获取自动分组设置
func GetUserAutoGroup(userGroup string) []string {
	autoGroups := make([]string, 0)
	seen := make(map[string]struct{})
	for _, group := range setting.GetAutoGroups() {
		if !IsUserSelectableGroup(userGroup, group) {
			continue
		}
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		autoGroups = append(autoGroups, group)
	}
	return autoGroups
}

// FilterUserTokenAutoGroups applies current permissions before the current
// per-token limit. It intentionally does not fall back to the global Auto list.
func FilterUserTokenAutoGroups(userGroup string, groups []string) []string {
	maxCount := setting.GetMaxTokenAutoGroups()
	filtered := make([]string, 0, min(len(groups), maxCount))
	seen := make(map[string]struct{})
	for _, group := range groups {
		if !IsUserSelectableGroup(userGroup, group) {
			continue
		}
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		filtered = append(filtered, group)
		if len(filtered) == maxCount {
			break
		}
	}
	return filtered
}

// GetRequestAutoGroups resolves the ordered Auto groups for the current token.
// The absence of the context value means that the token inherits the complete
// global Auto list; a present (even empty) value is an explicit token snapshot.
func GetRequestAutoGroups(c *gin.Context, userGroup string) []string {
	value, ok := common.GetContextKey(c, constant.ContextKeyTokenAutoGroups)
	if !ok {
		return GetUserAutoGroup(userGroup)
	}
	groups, ok := value.([]string)
	if !ok {
		return []string{}
	}
	return FilterUserTokenAutoGroups(userGroup, groups)
}

const suppliersDisabledMessage = "Your settings disable all candidate suppliers for this model. Re-enable a supplier in the Model Marketplace."

var ErrSuppliersDisabled = errors.New(suppliersDisabledMessage)

type supplierGroupOrder struct {
	model    string
	allowed  []string
	disabled []string
}

// supplierDisabled also checks the routing alias so suffixes cannot bypass a
// preference saved for the model advertised in the marketplace.
func supplierDisabled(c *gin.Context, modelName, group string) bool {
	if model.SupplierGroupSuspended(group) || model.SupplierGroupBlocksUser(group, c.GetInt("id")) {
		return true
	}
	settings, _ := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting)
	if len(settings.DisabledSuppliers) == 0 {
		return false
	}
	if slices.Contains(settings.DisabledSuppliers[modelName], group) {
		return true
	}
	normalized := ratio_setting.RoutingMatchModelName(modelName)
	return normalized != modelName && slices.Contains(settings.DisabledSuppliers[normalized], group)
}

func requestSupplierGroupOrder(c *gin.Context, modelName string, rank func(strategy, model, userGroup string, groups []string) []string) supplierGroupOrder {
	const key = "request_supplier_group_order"
	if value, found := c.Get(key); found {
		if order, ok := value.(supplierGroupOrder); ok && order.model == modelName {
			return order
		}
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	groups := GetRequestAutoGroups(c, userGroup)
	order := supplierGroupOrder{model: modelName, allowed: groups[:0]}
	for _, group := range groups {
		if supplierDisabled(c, modelName, group) {
			order.disabled = append(order.disabled, group)
		} else {
			order.allowed = append(order.allowed, group)
		}
	}
	strategy := common.GetContextKeyString(c, constant.ContextKeyTokenRouteStrategy)
	order.allowed = rank(strategy, modelName, userGroup, order.allowed)
	c.Set(key, order)
	return order
}

// GetGroupsEnabledModels 按 groups 顺序获取各分组启用的模型并去重
func GetGroupsEnabledModels(groups []string) []string {
	seen := make(map[string]struct{})
	models := make([]string, 0)
	for _, group := range groups {
		for _, modelName := range model.GetGroupEnabledModels(group) {
			if _, ok := seen[modelName]; !ok {
				seen[modelName] = struct{}{}
				models = append(models, modelName)
			}
		}
	}
	return models
}

// GetUserGroupRatio 获取用户使用某个分组的倍率
// userGroup 用户分组
// group 需要获取倍率的分组
func GetUserGroupRatio(userGroup, group string) float64 {
	return ResolveGroupRatio(userGroup, group, "").GroupRatio
}

// ResolveGroupRatio selects the effective billing multiplier for a supplier and model.
func ResolveGroupRatio(userGroup, group, modelName string) types.GroupRatioInfo {
	return ResolveGroupRatioWithSnapshot(userGroup, group, modelName, ratio_setting.GetGroupRatioSetting().GroupModelRatio.Snapshot())
}

func ResolveGroupRatioWithSnapshot(userGroup, group, modelName string, snapshot ratio_setting.GroupModelRatioSnapshot) types.GroupRatioInfo {
	if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
		return types.GroupRatioInfo{
			GroupRatio: ratio, GroupSpecialRatio: ratio, HasSpecialRatio: true, Source: "user_group",
		}
	}
	return ResolveSupplierGroupRatioWithSnapshot(group, modelName, snapshot)
}

func ResolveSupplierGroupRatioWithSnapshot(group, modelName string, snapshot ratio_setting.GroupModelRatioSnapshot) types.GroupRatioInfo {
	if modelName != "" {
		if ratio, ok := snapshot.Get(group, modelName); ok && ratio_setting.ContainsGroupRatio(group) {
			return types.GroupRatioInfo{GroupRatio: ratio, GroupSpecialRatio: -1, Source: "group_model"}
		}
	}
	return types.GroupRatioInfo{GroupRatio: ratio_setting.GetGroupRatio(group), GroupSpecialRatio: -1, Source: "group"}
}

// hasPriceOrRatioEntry reports whether name has a configured price, ratio, or
// tiered billing-mode entry after a single wildcard normalization. Self-use
// fallback does not count as a configured ratio.
func hasPriceOrRatioEntry(name string) bool {
	formatted := ratio_setting.FormatMatchingModelName(name)
	if _, ok := ratio_setting.GetModelPrice(formatted, false); ok {
		return true
	}
	if ratio_setting.HasConfiguredModelRatio(formatted) {
		return true
	}
	return billing_setting.GetBillingMode(formatted) == billing_setting.BillingModeTieredExpr
}

// ResolveBillingModelName selects the model used to look up HTTP relay billing.
func ResolveBillingModelName(origin string) string {
	var candidates []string
	if !reasoning.ParseModelModifiers(origin).HasModifiers() {
		candidates = append(candidates, origin)
	}
	candidates = append(candidates, hostreasoning.CanonicalBillingModelNames(origin)...)
	base := hostreasoning.BaseModelName(origin)
	// DeepSeek thinking tails (-none/-low/-max) bill at the base model's price,
	// with or without @ modifiers after them.
	if deepSeekBase, _, _, ok := reasoning.ParseDeepSeekV4ThinkingSuffix(base); ok && !model_setting.ShouldPreserveThinkingSuffix(base) {
		candidates = append(candidates, deepSeekBase)
	}
	candidates = append(candidates, base)

	seen := make(map[string]struct{}, len(candidates))
	matched := ""
	for _, name := range candidates {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		if hasPriceOrRatioEntry(name) {
			matched = name
			break
		}
	}
	if matched == "" {
		matched = base
	}
	return matched
}
