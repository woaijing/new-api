package ratio_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupRatioLoadsKeepValidSiblings(t *testing.T) {
	oldBase, oldSpecial := GroupRatio2JSONString(), GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateGroupRatioByJSONString(oldBase))
		require.NoError(t, UpdateGroupGroupRatioByJSONString(oldSpecial))
	})

	const base = `{"negative":-1,"overflow":1e999,"negative_overflow":-1e999,"nan":"NaN","infinity":"Inf","free":0,"paid":1.25}`
	const special = `{"vip":{"negative":-1,"overflow":1e999,"nan":"NaN","free":0,"paid":0.5},"svip":{"paid":0.25}}`
	for _, source := range []string{"legacy", "dotted"} {
		t.Run(source, func(t *testing.T) {
			require.NoError(t, UpdateGroupRatioByJSONString(`{"stale":1}`))
			require.NoError(t, UpdateGroupGroupRatioByJSONString(`{"vip":{"stale":1}}`))
			if source == "legacy" {
				require.NoError(t, UpdateGroupRatioByJSONString(base))
				require.NoError(t, UpdateGroupGroupRatioByJSONString(special))
			} else {
				require.NoError(t, config.UpdateConfigFromMap(GetGroupRatioSetting(), map[string]string{
					"group_ratio":       base,
					"group_group_ratio": special,
				}))
			}
			assert.Equal(t, map[string]float64{"free": 0, "paid": 1.25}, GetGroupRatioCopy())
			assert.JSONEq(t, `{"vip":{"free":0,"paid":0.5},"svip":{"paid":0.25}}`, GroupGroupRatio2JSONString())
			for _, supplier := range []string{"negative", "overflow", "nan", "stale"} {
				_, ok := GetGroupGroupRatio("vip", supplier)
				assert.False(t, ok, supplier)
			}
			ratio, ok := GetGroupGroupRatio("vip", "free")
			assert.True(t, ok)
			assert.Zero(t, ratio)
		})
	}
}

func TestCheckGroupRatioRequiresFiniteNonNegativeNumber(t *testing.T) {
	for _, invalid := range []string{"-1", "1e999", "-1e999", `"NaN"`, `"Inf"`} {
		assert.ErrorContains(t, CheckGroupRatio(`{"supplier":`+invalid+`}`), `GroupRatio for group "supplier" must be a finite non-negative number`)
	}
	require.NoError(t, CheckGroupRatio(`{"free":0,"paid":1.25}`))
}
