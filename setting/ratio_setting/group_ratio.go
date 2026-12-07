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

var groupRatioMap = groupRatios{types.NewRWMap[string, float64]()}

var defaultGroupGroupRatio = map[string]map[string]float64{
	"vip": {
		"edit_this": 0.9,
	},
}

var groupGroupRatioMap = groupGroupRatios{types.NewRWMap[string, map[string]float64]()}

var defaultGroupSpecialUsableGroup = map[string]map[string]string{}

const GroupModelRatioOption = "group_ratio_setting.group_model_ratio"

// GroupModelRatios publishes complete, immutable snapshots to billing readers.
type GroupModelRatios struct {
	ratios *atomic.Pointer[map[string]map[string]float64]
}

// GroupModelRatioSnapshot is an immutable view of one published option version.
type GroupModelRatioSnapshot struct {
	ratios map[string]map[string]float64
}

func (m GroupModelRatios) Snapshot() GroupModelRatioSnapshot {
	if m.ratios != nil {
		if snapshot := m.ratios.Load(); snapshot != nil {
			return GroupModelRatioSnapshot{ratios: *snapshot}
		}
	}
	return GroupModelRatioSnapshot{}
}

func (m GroupModelRatios) Get(group, model string) (float64, bool) {
	return m.Snapshot().Get(group, model)
}

func (s GroupModelRatioSnapshot) Get(group, model string) (float64, bool) {
	ratio, ok := s.ratios[group][model]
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
	GroupModelRatio         GroupModelRatios                        `json:"group_model_ratio"`
	GroupRatio              groupRatios                             `json:"group_ratio"`
	GroupGroupRatio         groupGroupRatios                        `json:"group_group_ratio"`
	GroupSpecialUsableGroup *types.RWMap[string, map[string]string] `json:"group_special_usable_group"`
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
	return groupRatioMap.UnmarshalJSON([]byte(jsonStr))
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
	return groupGroupRatioMap.UnmarshalJSON([]byte(jsonStr))
}

type groupRatios struct {
	*types.RWMap[string, float64]
}

func (m *groupRatios) UnmarshalJSON(data []byte) error {
	ratios, err := parseGroupRatios(data, false)
	if err != nil {
		return err
	}
	clean, err := common.Marshal(ratios)
	if err != nil {
		return err
	}
	if m.RWMap == nil {
		m.RWMap = types.NewRWMap[string, float64]()
	}
	return m.RWMap.UnmarshalJSON(clean)
}

type groupGroupRatios struct {
	*types.RWMap[string, map[string]float64]
}

func (m *groupGroupRatios) UnmarshalJSON(data []byte) error {
	var input map[string]map[string]common.RawMessage
	if err := common.Unmarshal(data, &input); err != nil {
		return err
	}
	ratios := make(map[string]map[string]float64, len(input))
	for userGroup, groups := range input {
		ratios[userGroup] = make(map[string]float64, len(groups))
		for group, raw := range groups {
			ratio, valid := decodeGroupRatio(raw)
			if !valid {
				common.SysError(fmt.Sprintf("Skipping invalid GroupGroupRatio for user group %q and group %q: expected a finite non-negative number", userGroup, group))
				continue
			}
			ratios[userGroup][group] = ratio
		}
	}
	clean, err := common.Marshal(ratios)
	if err != nil {
		return err
	}
	if m.RWMap == nil {
		m.RWMap = types.NewRWMap[string, map[string]float64]()
	}
	return m.RWMap.UnmarshalJSON(clean)
}

func decodeGroupRatio(raw common.RawMessage) (float64, bool) {
	var ratio *float64
	if err := common.Unmarshal(raw, &ratio); err != nil || ratio == nil {
		return 0, false
	}
	return *ratio, *ratio >= 0 && !math.IsNaN(*ratio) && !math.IsInf(*ratio, 0)
}

func parseGroupRatios(data []byte, strict bool) (map[string]float64, error) {
	var input map[string]common.RawMessage
	if err := common.Unmarshal(data, &input); err != nil {
		return nil, err
	}
	ratios := make(map[string]float64, len(input))
	for group, raw := range input {
		ratio, valid := decodeGroupRatio(raw)
		if !valid {
			err := fmt.Errorf("GroupRatio for group %q must be a finite non-negative number", group)
			if strict {
				return nil, err
			}
			common.SysError(fmt.Sprintf("Skipping invalid %s", err))
			continue
		}
		ratios[group] = ratio
	}
	return ratios, nil
}

func CheckGroupRatio(jsonStr string) error {
	_, err := parseGroupRatios([]byte(jsonStr), true)
	return err
}
