package ratio_setting

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
)

var defaultGroupRatio = map[string]float64{
	"default": 1,
	"vip":     1,
	"svip":    1,
}

var groupRatioMap = types.NewRWMap[string, float64]()

var defaultGroupGroupRatio = map[string]map[string]float64{
	"vip": {
		"edit_this": 0.9,
	},
}

var groupGroupRatioMap = types.NewRWMap[string, map[string]float64]()

var defaultGroupSpecialUsableGroup = map[string]map[string]string{}

const GroupModelRatioOption = "group_ratio_setting.group_model_ratio"

// GroupModelRatios publishes complete, immutable snapshots to billing readers.
type GroupModelRatios struct {
	ratios *atomic.Pointer[map[string]map[string]float64]
}

func (m GroupModelRatios) Get(group, model string) (float64, bool) {
	if m.ratios == nil {
		return 0, false
	}
	snapshot := m.ratios.Load()
	if snapshot == nil {
		return 0, false
	}
	ratio, ok := (*snapshot)[group][model]
	return ratio, ok
}

func (m GroupModelRatios) MarshalJSON() ([]byte, error) {
	if m.ratios != nil {
		if snapshot := m.ratios.Load(); snapshot != nil {
			return common.Marshal(*snapshot)
		}
	}
	return []byte("{}"), nil
}

func (m *GroupModelRatios) UnmarshalJSON(data []byte) error {
	ratios, err := parseGroupModelRatios(data)
	if err != nil {
		return err
	}
	if m.ratios == nil {
		m.ratios = new(atomic.Pointer[map[string]map[string]float64])
	}
	m.ratios.Store(&ratios)
	return nil
}

func parseGroupModelRatios(data []byte) (map[string]map[string]float64, error) {
	var input map[string]map[string]*float64
	if err := common.Unmarshal(data, &input); err != nil {
		return nil, fmt.Errorf("invalid supplier model ratios: %w", err)
	}
	if input == nil {
		return nil, errors.New("supplier model ratios must be a JSON object")
	}
	ratios := make(map[string]map[string]float64, len(input))
	for group, models := range input {
		if models == nil {
			return nil, fmt.Errorf("model ratios for supplier %q must be a JSON object", group)
		}
		ratios[group] = make(map[string]float64, len(models))
		for model, ratio := range models {
			if ratio == nil || *ratio < 0 || math.IsNaN(*ratio) || math.IsInf(*ratio, 0) {
				return nil, fmt.Errorf("ratio for supplier %q and model %q must be a finite non-negative number", group, model)
			}
			ratios[group][model] = *ratio
		}
	}
	return ratios, nil
}

func CheckGroupModelRatio(value string) error {
	ratios, err := parseGroupModelRatios([]byte(value))
	if err != nil {
		return err
	}
	for group := range ratios {
		if !ContainsGroupRatio(group) {
			return fmt.Errorf("unknown supplier group %q", group)
		}
	}
	return nil
}

type GroupRatioSetting struct {
	GroupModelRatio         GroupModelRatios                         `json:"group_model_ratio"`
	GroupRatio              *types.RWMap[string, float64]            `json:"group_ratio"`
	GroupGroupRatio         *types.RWMap[string, map[string]float64] `json:"group_group_ratio"`
	GroupSpecialUsableGroup *types.RWMap[string, map[string]string]  `json:"group_special_usable_group"`
}

var groupRatioSetting GroupRatioSetting

func init() {
	groupSpecialUsableGroup := types.NewRWMap[string, map[string]string]()
	groupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)

	groupRatioMap.AddAll(defaultGroupRatio)
	groupGroupRatioMap.AddAll(defaultGroupGroupRatio)

	groupRatioSetting = GroupRatioSetting{
		GroupSpecialUsableGroup: groupSpecialUsableGroup,
		GroupModelRatio:         GroupModelRatios{ratios: new(atomic.Pointer[map[string]map[string]float64])},
		GroupRatio:              groupRatioMap,
		GroupGroupRatio:         groupGroupRatioMap,
	}

	config.GlobalConfig.Register("group_ratio_setting", &groupRatioSetting)
}

func GetGroupRatioSetting() *GroupRatioSetting {
	if groupRatioSetting.GroupSpecialUsableGroup == nil {
		groupRatioSetting.GroupSpecialUsableGroup = types.NewRWMap[string, map[string]string]()
		groupRatioSetting.GroupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)
	}
	return &groupRatioSetting
}

func GetGroupRatioCopy() map[string]float64 {
	return groupRatioMap.ReadAll()
}

func ContainsGroupRatio(name string) bool {
	_, ok := groupRatioMap.Get(name)
	return ok
}

func GroupRatio2JSONString() string {
	return groupRatioMap.MarshalJSONString()
}

func UpdateGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupRatioMap, jsonStr)
}

func GetGroupRatio(name string) float64 {
	ratio, ok := groupRatioMap.Get(name)
	if !ok {
		common.SysLog(common.LogText("group ratio not found: %s", name))
		return 1
	}
	return ratio
}

func GetGroupGroupRatio(userGroup, usingGroup string) (float64, bool) {
	gp, ok := groupGroupRatioMap.Get(userGroup)
	if !ok {
		return -1, false
	}
	ratio, ok := gp[usingGroup]
	if !ok {
		return -1, false
	}
	return ratio, true
}

func GroupGroupRatio2JSONString() string {
	return groupGroupRatioMap.MarshalJSONString()
}

func UpdateGroupGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupGroupRatioMap, jsonStr)
}

func CheckGroupRatio(jsonStr string) error {
	checkGroupRatio := make(map[string]float64)
	err := common.UnmarshalJsonStr(jsonStr, &checkGroupRatio)
	if err != nil {
		return err
	}
	for name, ratio := range checkGroupRatio {
		if ratio < 0 {
			return errors.New("group ratio must be not less than 0: " + name)
		}
	}
	return nil
}
