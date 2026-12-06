package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetStatusReturnsPublicSourceCodeInfo(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	originalCommit, originalSourceURL := common.Commit, common.SourceCodeURL
	t.Cleanup(func() {
		common.Commit, common.SourceCodeURL = originalCommit, originalSourceURL
	})

	router := gin.New()
	router.GET("/api/status", GetStatus)
	for _, tt := range []struct {
		name       string
		url        string
		wantURL    string
		revision   string
		wantCommit string
	}{
		{name: "https", url: "https://example.com/source", wantURL: "https://example.com/source", revision: commit, wantCommit: commit},
		{name: "http", url: "http://example.com/source", wantURL: "http://example.com/source", revision: commit, wantCommit: commit},
		{name: "unsupported scheme", url: "ftp://example.com/source", revision: commit, wantCommit: commit},
		{name: "missing host", url: "https:///source"},
		{name: "embedded credentials", url: "https://user:password@example.com/source"},
		{name: "unset", revision: "invalid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SOURCE_CODE_URL", tt.url)
			if tt.url == "" {
				require.NoError(t, os.Unsetenv("SOURCE_CODE_URL"))
			}
			common.Commit = tt.revision
			common.InitSourceCodeInfo()

			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/status", nil))
			require.Equal(t, http.StatusOK, response.Code)
			var payload struct {
				Success bool           `json:"success"`
				Data    map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			assert.Equal(t, tt.wantURL, payload.Data["source_url"])
			assert.Equal(t, tt.wantCommit, payload.Data["commit"])
			assert.Equal(t, "https://github.com/QuantumNous/new-api", payload.Data["upstream_url"])
			assert.Equal(t, "AGPL-3.0", payload.Data["license"])
			assert.Equal(t, common.Version, payload.Data["version"])
		})
	}
}

func TestGetStatusReturnsEffectiveOIDCDisplayName(t *testing.T) {
	settings := system_setting.GetOIDCSettings()
	originalDisplayName := settings.DisplayName
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		settings.DisplayName = originalDisplayName
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}

	tests := []struct {
		name        string
		displayName string
		want        string
	}{
		{
			name:        "custom name is trimmed",
			displayName: "  Acme SSO  ",
			want:        "Acme SSO",
		},
		{
			name:        "whitespace-only name falls back",
			displayName: "   ",
			want:        "OIDC",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings.DisplayName = tt.displayName
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

			GetStatus(context)

			var payload struct {
				Success bool           `json:"success"`
				Data    map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			assert.Equal(t, tt.want, payload.Data["oidc_display_name"])
		})
	}
}
