package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestValidateOptionValueRejectsInvalidMaxTokenAutoGroups(t *testing.T) {
	for _, value := range []string{"", "0", "-1", "1.5", "invalid"} {
		t.Run(value, func(t *testing.T) {
			assert.Error(t, validateOptionValue("MaxTokenAutoGroups", value))
		})
	}
	require.NoError(t, validateOptionValue("MaxTokenAutoGroups", "999999"))
}

func TestValidateOptionValueRejectsSystemTaskRetentionBelowOneDay(t *testing.T) {
	for _, value := range []string{"", "0", "-1", "1.5", "invalid"} {
		t.Run(value, func(t *testing.T) {
			assert.Error(t, validateOptionValue("system_task_setting.retention_days", value))
		})
	}
	require.NoError(t, validateOptionValue("system_task_setting.retention_days", "1"))
	require.NoError(t, validateOptionValue("system_task_setting.retention_days", "30"))
}

func TestGroupGroupRatioOptionPersistence(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to verify GroupGroupRatio persistence")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })
	require.NoError(t, tx.AutoMigrate(&Option{}, &SystemTask{}))

	var version, schema string
	require.NoError(t, tx.Raw("SHOW server_version").Scan(&version).Error)
	require.NoError(t, tx.Raw("SELECT current_schema()").Scan(&schema).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)

	savedDB, savedOptions := DB, common.OptionMap
	savedRatios := ratio_setting.GroupGroupRatio2JSONString()
	DB, common.OptionMap = tx, map[string]string{}
	t.Cleanup(func() {
		DB, common.OptionMap = savedDB, savedOptions
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(savedRatios))
	})

	const companion = "T18TestCompanionOption"
	for _, key := range []string{"GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
		t.Run(key, func(t *testing.T) {
			const original = `{"vip":{"supplier":1.25}}`
			require.NoError(t, UpdateOptionsBulk(map[string]string{key: original, companion: "original"}))
			for _, path := range []struct {
				name string
				save func(string) error
			}{
				{"single", func(value string) error { return UpdateOption(key, value) }},
				{"bulk", func(value string) error {
					return UpdateOptionsBulk(map[string]string{key: value, companion: "changed"})
				}},
			} {
				t.Run(path.name, func(t *testing.T) {
					for _, invalid := range []string{"-1", "NaN", "1e999", "null"} {
						t.Run(invalid, func(t *testing.T) {
							err := path.save(`{"vip":{"supplier":` + invalid + `}}`)
							require.ErrorContains(t, err, key)
							var option Option
							require.NoError(t, tx.First(&option, "key = ?", key).Error)
							assert.Equal(t, original, option.Value)
							option = Option{}

							require.NoError(t, tx.First(&option, "key = ?", companion).Error)
							assert.Equal(t, "original", option.Value)
							ratio, ok := ratio_setting.GetGroupGroupRatio("vip", "supplier")
							assert.True(t, ok)
							assert.Equal(t, 1.25, ratio)
						})
					}
					const zero = `{"vip":{"supplier":0}}`
					require.NoError(t, path.save(zero))
					var option Option
					require.NoError(t, tx.First(&option, "key = ?", key).Error)
					assert.Equal(t, zero, option.Value)
					ratio, ok := ratio_setting.GetGroupGroupRatio("vip", "supplier")
					assert.True(t, ok)
					assert.Zero(t, ratio)
					require.NoError(t, UpdateOptionsBulk(map[string]string{key: original, companion: "original"}))
				})
			}
		})
	}
}
