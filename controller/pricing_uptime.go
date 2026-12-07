package controller

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
)

func GetPricingUptime(c *gin.Context) {
	name := c.Query("model")
	days, err := strconv.Atoi(c.DefaultQuery("days", "30"))
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 || err != nil || days < 1 || days > 30 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}

	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usable := service.GetUserUsableGroups(userGroup)
	profiles := supplier_setting.GetProfiles()
	visible := false
	groups := make([]string, 0)
	for _, group := range model.GetCachedModelEnableGroups(name) {
		_, available := usable[group]
		visible = visible || available || group == "all"
		if available && group != "auto" && !profiles[group].Hidden {
			groups = append(groups, group)
		}
	}
	if !visible {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Model not found"))
		return
	}
	result, err := perfmetrics.QueryUptime(c.Request.Context(), name, days, groups)
	if err != nil {
		common.SysError("failed to query daily performance metrics: " + err.Error())
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Failed to fetch usage. Please try again later."))
		return
	}
	common.ApiSuccess(c, result)
}
