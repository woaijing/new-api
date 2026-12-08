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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSupplierChannelTypesPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	require.NotEmpty(t, schema)
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)

	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { assert.NoError(t, tx.Rollback().Error) })
	require.NoError(t, tx.AutoMigrate(&model.Option{}, &model.SystemTask{}))

	oldDB, oldOptions := model.DB, common.OptionMap
	oldPolicy, err := common.Marshal(model.GetSupplierChannelPolicy())
	require.NoError(t, err)
	model.DB = tx
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() {
		assert.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, string(oldPolicy)))
		model.DB = oldDB
		common.OptionMap = oldOptions
	})

	const supplierPath = "/api/supplier/channels/types"
	const adminPath = "/api/admin/suppliers/channel-types"
	r := gin.New()
	r.GET(supplierPath, SupplierChannelTypes)
	r.GET(adminPath, SupplierChannelTypes)

	for _, policy := range []struct {
		name      string
		raw       string
		maxKeys   int
		allowHTTP bool
	}{
		{"restricted", `{"max_keys":3,"allow_http":false,"types":[1],"exempt_hosts":["example.com"]}`, 3, false},
		{"permitted", `{"max_keys":50,"allow_http":true,"types":[1],"exempt_hosts":["example.com"]}`, 50, true},
	} {
		t.Run(policy.name, func(t *testing.T) {
			require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, policy.raw))

			supplier := httptest.NewRecorder()
			r.ServeHTTP(supplier, httptest.NewRequest(http.MethodGet, supplierPath, nil))
			require.Equal(t, http.StatusOK, supplier.Code)
			var response struct {
				Success bool                         `json:"success"`
				Data    map[string]common.RawMessage `json:"data"`
			}
			require.NoError(t, common.Unmarshal(supplier.Body.Bytes(), &response))
			require.True(t, response.Success)
			assert.Len(t, response.Data, 3)
			assert.JSONEq(t, `[{"type":1,"name":"OpenAI","base_url":"https://api.openai.com"}]`, string(response.Data["supplier_channel_types"]))
			var maxKeys int
			require.NoError(t, common.Unmarshal(response.Data["max_keys"], &maxKeys))
			assert.Equal(t, policy.maxKeys, maxKeys)
			var allowHTTP bool
			require.NoError(t, common.Unmarshal(response.Data["allow_http"], &allowHTTP))
			assert.Equal(t, policy.allowHTTP, allowHTTP)
			assert.NotContains(t, response.Data, "exempt_hosts")

			admin := httptest.NewRecorder()
			r.ServeHTTP(admin, httptest.NewRequest(http.MethodGet, adminPath, nil))
			require.Equal(t, http.StatusOK, admin.Code)
			response.Data = nil
			require.NoError(t, common.Unmarshal(admin.Body.Bytes(), &response))
			require.True(t, response.Success)
			assert.Len(t, response.Data, 1)
			assert.Contains(t, response.Data, "supplier_channel_candidate_types")
			assert.NotContains(t, response.Data, "max_keys")
			assert.NotContains(t, response.Data, "allow_http")
			assert.NotContains(t, response.Data, "exempt_hosts")
		})
	}

	t.Run("closed type rejects create and edit with a specific message", func(t *testing.T) {
		require.NoError(t, tx.AutoMigrate(&model.Supplier{}, &model.Channel{}))
		group := "t57-closed-type"
		supplier := model.Supplier{UserID: 57001, Status: model.SupplierActive, GroupName: &group}
		require.NoError(t, tx.Create(&supplier).Error)
		baseURL := "https://api.openai.com"
		channel := model.Channel{
			SupplierID: &supplier.ID, Type: 1, Name: "Existing OpenAI", BaseURL: &baseURL,
			Key: "fixture-key", Models: "test-model", Group: group, Status: common.ChannelStatusEnabled,
		}
		require.NoError(t, tx.Create(&channel).Error)
		require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, `{"types":[14]}`))
		require.Equal(t, []int{14}, model.GetSupplierChannelPolicy().Types)

		save := func(c *gin.Context) {
			c.Set("supplier_identity", middleware.SupplierIdentity{ID: supplier.ID})
			SaveSupplierChannel(c)
		}
		r.POST("/api/supplier/channels", save)
		r.PUT("/api/supplier/channels/:id", save)
		for _, request := range []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPost, "/api/supplier/channels", `{"type":1,"name":"New","base_url":"https://api.openai.com","key":"fixture-key","models":"test-model"}`},
			{http.MethodPut, fmt.Sprintf("/api/supplier/channels/%d", channel.Id), `{"name":"Edited"}`},
		} {
			response := httptest.NewRecorder()
			r.ServeHTTP(response, httptest.NewRequest(request.method, request.path, strings.NewReader(request.body)))
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			assert.JSONEq(t, `{"success":false,"code":"SUPPLIER_INVALID","message":"Supplier channel type is not enabled by the site","message_key":"Supplier channel type is not enabled by the site"}`, response.Body.String(), "%s %s", request.method, request.path)
		}
		var saved model.Channel
		require.NoError(t, tx.First(&saved, channel.Id).Error)
		assert.Equal(t, channel.Name, saved.Name)
		assert.Equal(t, channel.Status, saved.Status)
	})

}
