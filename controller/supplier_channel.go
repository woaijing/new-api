package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type supplierChannelInput struct {
	Name           *string `json:"name"`
	Type           *int    `json:"type"`
	BaseURL        *string `json:"base_url"`
	Key            *string `json:"key"`
	Models         *string `json:"models"`
	ModelMapping   *string `json:"model_mapping"`
	HeaderTimeout  *int    `json:"response_header_timeout"`
	AttemptTimeout *int    `json:"attempt_timeout"`
	Priority       *int64  `json:"priority"`
	Weight         *uint   `json:"weight"`
}

type supplierChannelView struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	Type           int    `json:"type"`
	Status         int    `json:"status"`
	AdminDisabled  bool   `json:"supplier_admin_disabled"`
	BaseURL        string `json:"base_url"`
	Models         string `json:"models"`
	ModelMapping   string `json:"model_mapping"`
	HeaderTimeout  int    `json:"response_header_timeout"`
	AttemptTimeout int    `json:"attempt_timeout"`
	Priority       int64  `json:"priority"`
	Weight         int    `json:"weight"`
}

func supplierChannelData(ch *model.Channel) supplierChannelView {
	settings := ch.GetSetting()
	return supplierChannelView{ID: ch.Id, Name: ch.Name, Type: ch.Type, Status: ch.Status,
		AdminDisabled: ch.SupplierAdminDisabled, BaseURL: ch.GetBaseURL(), Models: ch.Models,
		ModelMapping: ch.GetModelMapping(), HeaderTimeout: settings.ResponseHeaderTimeout,
		AttemptTimeout: settings.AttemptTimeout, Priority: ch.GetPriority(), Weight: ch.GetWeight()}
}

func supplierChannels(c *gin.Context) *gorm.DB {
	identity, _ := middleware.CurrentSupplier(c)
	return model.DB.Where("supplier_id = ?", identity.ID)
}

func findSupplierChannel(c *gin.Context) (*model.Channel, bool) {
	id := supplierRouteID(c)
	if id <= 0 {
		return nil, false
	}
	var ch model.Channel
	if err := supplierChannels(c).First(&ch, id).Error; err != nil {
		supplierChannelError(c, err)
		return nil, false
	}
	return &ch, true
}

func supplierChannelError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, model.ErrSupplierTerms) ||
		errors.Is(err, model.ErrSupplierConflict) || errors.Is(err, model.ErrSupplierForbidden) {
		supplierError(c, err)
		return
	}
	// Database errors and upstream responses may contain credential values.
	common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"), gin.H{"code": "SUPPLIER_INTERNAL_ERROR"})
}

func ListSupplierChannels(c *gin.Context) {
	page := common.GetPageQuery(c)
	if page.GetPage() < 1 || page.GetPageSize() < 1 || page.GetPage() > math.MaxInt/page.GetPageSize() {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	var total int64
	query := supplierChannels(c).Model(&model.Channel{})
	if err := query.Count(&total).Error; err != nil {
		supplierChannelError(c, err)
		return
	}
	var channels []model.Channel
	if err := query.Omit("key").Order("id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&channels).Error; err != nil {
		supplierChannelError(c, err)
		return
	}
	items := make([]supplierChannelView, 0, len(channels))
	for i := range channels {
		items = append(items, supplierChannelData(&channels[i]))
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

func GetSupplierChannel(c *gin.Context) {
	if ch, ok := findSupplierChannel(c); ok {
		common.ApiSuccess(c, supplierChannelData(ch))
	}
}

func LimitSupplierChannelWrites(c *gin.Context) {
	identity, _ := middleware.CurrentSupplier(c)
	allowed, err := model.AllowSupplierChannelWrite(identity.ID, time.Now())
	if err != nil {
		supplierChannelError(c, err)
		c.Abort()
		return
	}
	if !allowed {
		common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many requests"), gin.H{"code": "SUPPLIER_RATE_LIMITED"})
		c.Abort()
	}
}

func (input supplierChannelInput) apply(ctx context.Context, ch *model.Channel) error {
	oldType, oldBaseURL, oldKey := ch.Type, ch.GetBaseURL(), ch.Key
	if input.Name != nil {
		ch.Name = strings.TrimSpace(*input.Name)
	}
	if input.Type != nil {
		ch.Type = *input.Type
	}
	if input.BaseURL != nil {
		base := strings.TrimRight(strings.TrimSpace(*input.BaseURL), "/")
		ch.BaseURL = &base
	}
	if input.Key != nil {
		ch.Key = strings.TrimSpace(*input.Key)
	}
	if input.Models != nil {
		ch.Models = strings.Join(normalizeModelNames(strings.Split(*input.Models, ",")), ",")
	}
	if input.ModelMapping != nil {
		if *input.ModelMapping != "" {
			var mapping map[string]string
			if common.UnmarshalJsonStr(*input.ModelMapping, &mapping) != nil || mapping == nil {
				return model.ErrSupplierTerms
			}
		}
		ch.ModelMapping = input.ModelMapping
	}
	if input.Priority != nil {
		ch.Priority = input.Priority
	}
	if input.Weight != nil {
		if *input.Weight > 1000 {
			return model.ErrSupplierTerms
		}
		ch.Weight = input.Weight
	}
	settings := ch.GetSetting()
	if input.HeaderTimeout != nil {
		settings.ResponseHeaderTimeout = *input.HeaderTimeout
	}
	if input.AttemptTimeout != nil {
		settings.AttemptTimeout = *input.AttemptTimeout
	}
	ch.SetSetting(settings)
	if ch.Name == "" || len(ch.Name) > 255 || ch.Models == "" ||
		ch.BaseURL == nil || *ch.BaseURL == "" ||
		ch.Key == "" || len(ch.Key) > 4096 || strings.ContainsAny(ch.Key, "\r\n") || strings.HasPrefix(ch.Key, "[") ||
		!slices.Contains(model.GetSupplierChannelPolicy().Types, ch.Type) ||
		settings.ValidateTimeouts(common.RelayResponseHeaderTimeout) != nil {
		return model.ErrSupplierTerms
	}
	if input.BaseURL != nil || ch.Id == 0 {
		if err := service.ValidateSupplierUpstream(ctx, ch.GetBaseURL()); err != nil {
			return model.ErrSupplierTerms
		}
	}
	if ch.Type != oldType || ch.GetBaseURL() != oldBaseURL || ch.Key != oldKey {
		ch.Status = common.ChannelStatusManuallyDisabled
	}
	return nil
}

func SaveSupplierChannel(c *gin.Context) {
	id := 0
	if c.Param("id") != "" {
		id = supplierRouteID(c)
		if id <= 0 {
			return
		}
	}
	var input supplierChannelInput
	if !decodeSupplierBody(c, &input, false, "name", "type", "base_url", "key", "models",
		"model_mapping", "response_header_timeout", "attempt_timeout", "priority", "weight") {
		return
	}
	identity, _ := middleware.CurrentSupplier(c)
	ch, err := model.MutateSupplierChannel(identity.ID, id, false, func(ch *model.Channel) error {
		return input.apply(c.Request.Context(), ch)
	})
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	common.ApiSuccess(c, supplierChannelData(ch))
}

func DeleteSupplierChannel(c *gin.Context) {
	id := supplierRouteID(c)
	if id <= 0 {
		return
	}
	identity, _ := middleware.CurrentSupplier(c)
	if _, err := model.MutateSupplierChannel(identity.ID, id, false, nil); err != nil {
		supplierChannelError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func SetSupplierChannelStatus(c *gin.Context) {
	ch, ok := findSupplierChannel(c)
	if !ok {
		return
	}
	enable := strings.HasSuffix(c.FullPath(), "/enable")
	if enable && ch.SupplierAdminDisabled {
		supplierChannelError(c, model.ErrSupplierConflict)
		return
	}
	var input struct {
		Model string `json:"model"`
	}
	if !decodeSupplierBody(c, &input, true, "model") {
		return
	}
	if enable && !probeSupplierChannelResponse(c, ch, input.Model) {
		return
	}
	identity, _ := middleware.CurrentSupplier(c)
	updated, err := model.MutateSupplierChannel(identity.ID, ch.Id, false, func(current *model.Channel) error {
		current.Status = common.ChannelStatusManuallyDisabled
		if enable {
			if current.SupplierAdminDisabled || current.SupplierRevision != ch.SupplierRevision {
				return model.ErrSupplierConflict
			}
			current.Status = common.ChannelStatusEnabled
		}
		return nil
	})
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	common.ApiSuccess(c, supplierChannelData(updated))
}

func TestSupplierChannel(c *gin.Context) {
	ch, ok := findSupplierChannel(c)
	if !ok {
		return
	}
	var input struct {
		Model string `json:"model"`
	}
	if decodeSupplierBody(c, &input, true, "model") && probeSupplierChannelResponse(c, ch, input.Model) {
		common.ApiSuccess(c, nil)
	}
}

func probeSupplierChannelResponse(c *gin.Context, ch *model.Channel, name string) bool {
	if name == "" {
		name, _, _ = strings.Cut(ch.Models, ",")
	}
	if !slices.Contains(ch.GetModels(), name) {
		supplierChannelError(c, model.ErrSupplierTerms)
		return false
	}
	err := probeSupplierChannel(c.Request.Context(), ch, name)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadGateway, common.NewMessage("Test failed"), gin.H{
			"code": "SUPPLIER_UPSTREAM_FAILED", "detail": err.Error(),
		})
		return false
	}
	return true
}

func probeSupplierChannel(ctx context.Context, ch *model.Channel, name string) error {
	if !slices.Contains(model.GetSupplierChannelPolicy().Types, ch.Type) {
		return errors.New("channel type disabled by supplier policy")
	}
	if service.ValidateSupplierUpstream(ctx, ch.GetBaseURL()) != nil {
		return errors.New("upstream address rejected")
	}
	var mapping map[string]string
	if ch.GetModelMapping() != "" {
		if err := common.UnmarshalJsonStr(ch.GetModelMapping(), &mapping); err != nil {
			return errors.New("invalid model mapping")
		}
	}
	if mapped := mapping[name]; mapped != "" {
		name = mapped
	}
	requestPath, successField := "/v1/chat/completions", "choices"
	var payload dto.Request
	switch ch.Type {
	case constant.ChannelTypeAnthropic:
		requestPath, successField = "/v1/messages", "content"
		payload = buildTestRequest(name, string(constant.EndpointTypeAnthropic), ch, false)
	case constant.ChannelTypeGemini:
		modelName := strings.TrimPrefix(name, "models/")
		requestPath = "/v1beta/models/" + url.PathEscape(modelName)
		if strings.Contains(strings.ToLower(modelName), "embed") {
			requestPath += ":embedContent"
			successField = "embedding"
			payload = &dto.GeminiEmbeddingRequest{
				Model:   "models/" + modelName,
				Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: "hi"}}},
			}
		} else {
			requestPath += ":generateContent"
			successField = "candidates"
			payload = buildTestRequest(name, string(constant.EndpointTypeGemini), ch, false)
		}
	default:
		payload = buildTestRequest(name, "", ch, false)
		switch payload.(type) {
		case *dto.EmbeddingRequest:
			requestPath, successField = "/v1/embeddings", "data"
		case *dto.RerankRequest:
			requestPath, successField = "/v1/rerank", "results"
		case *dto.OpenAIResponsesRequest:
			requestPath, successField = "/v1/responses", "output"
		}
	}
	target := ch.GetBaseURL() + requestPath
	body, err := common.Marshal(payload)
	if err != nil {
		return errors.New("could not encode test")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid test request")
	}
	headers, err := buildFetchModelsHeaders(ch, ch.Key)
	if err != nil {
		return errors.New("invalid test headers")
	}
	if ch.Type == constant.ChannelTypeGemini {
		headers.Del("Authorization")
		headers.Set("x-goog-api-key", ch.Key)
	}
	req.Header = headers
	req.Header.Set("Content-Type", "application/json")
	settings := ch.GetSetting()
	client, err := service.GetChannelHTTPClient(true, settings)
	if err != nil {
		return errors.New("failed to configure supplier transport")
	}
	resp, err := relaychannel.DoWithChannelTimeouts(nil, client, req, settings, ch.Id)
	if err != nil {
		return errors.New("upstream connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var result map[string]common.RawMessage
	if err != nil || validateTestResponseBody(raw, false) != nil || common.Unmarshal(raw, &result) != nil {
		return errors.New("invalid upstream test response")
	}
	if successField == "embedding" {
		var embedding dto.ContentEmbedding
		if common.Unmarshal(result[successField], &embedding) != nil || len(embedding.Values) == 0 {
			return errors.New("upstream returned no test result")
		}
		return nil
	}
	var entries []common.RawMessage
	if common.Unmarshal(result[successField], &entries) != nil || len(entries) == 0 {
		return errors.New("upstream returned no test result")
	}
	return nil
}

func FetchSupplierChannelModels(c *gin.Context) {
	ch, ok := findSupplierChannel(c)
	if !ok {
		return
	}
	writeSupplierUpstreamModels(c, ch)
}

func writeSupplierUpstreamModels(c *gin.Context, ch *model.Channel) {
	if !slices.Contains(model.GetSupplierChannelPolicy().Types, ch.Type) ||
		service.ValidateSupplierUpstream(c.Request.Context(), ch.GetBaseURL()) != nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	models, err := fetchChannelUpstreamModelIDs(ch)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadGateway, common.NewMessage("Failed to fetch models"), gin.H{"code": "SUPPLIER_UPSTREAM_FAILED"})
		return
	}
	common.ApiSuccess(c, models)
}

func populateChannelSupplierNames(channels []*model.Channel) {
	ids := make([]int, 0)
	for _, ch := range channels {
		if ch.SupplierID != nil {
			ids = append(ids, *ch.SupplierID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var suppliers []model.Supplier
	if err := model.DB.Select("id", "display_name").Where("id IN ?", ids).Find(&suppliers).Error; err != nil {
		return
	}
	names := make(map[int]string, len(suppliers))
	for _, supplier := range suppliers {
		names[supplier.ID] = supplier.DisplayName
	}
	for _, ch := range channels {
		if ch.SupplierID != nil {
			ch.SupplierDisplayName = names[*ch.SupplierID]
		}
	}
}

func updateManagedChannelStatus(id, status int, reason string) (changed, supplierEnableRequired bool) {
	changed, supplierEnableRequired, err := model.SetSupplierChannelAdminStatus(id, status)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.UpdateChannelStatus(id, "", status, reason), false
	}
	if changed {
		model.BumpSyncTopic(model.SyncTopicChannels)
	}
	return changed, supplierEnableRequired
}

func updateSupplierChannelAsAdmin(c *gin.Context, original *model.Channel, body []byte, fields map[string]any) {
	var input supplierChannelInput
	if common.Unmarshal(body, &input) != nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	if input.Key != nil && *input.Key == "" {
		input.Key = nil
	}
	if group, supplied := fields["group"]; supplied && group != original.Group {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	if _, supplied := fields["supplier_id"]; supplied {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	sensitive := input.Type != nil && *input.Type != original.Type ||
		input.Key != nil && *input.Key != original.Key ||
		input.BaseURL != nil && *input.BaseURL != original.GetBaseURL() ||
		input.HeaderTimeout != nil || input.AttemptTimeout != nil
	if sensitive && !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
		supplierError(c, model.ErrSupplierForbidden)
		return
	}
	ch, err := model.MutateSupplierChannel(*original.SupplierID, original.Id, true, func(ch *model.Channel) error {
		return input.apply(c.Request.Context(), ch)
	})
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	recordManageAudit(c, "channel.update", map[string]any{"id": ch.Id})
	ch.Key = ""
	common.ApiSuccess(c, ch)
}
