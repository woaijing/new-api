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
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type supplierChannelInput struct {
	MultiKeyMode   *constant.MultiKeyMode `json:"multi_key_mode"`
	TestModel      *string                `json:"test_model"`
	Remark         *string                `json:"remark"`
	Name           *string                `json:"name"`
	Type           *int                   `json:"type"`
	BaseURL        *string                `json:"base_url"`
	Key            *string                `json:"key"`
	Models         *string                `json:"models"`
	ModelMapping   *string                `json:"model_mapping"`
	HeaderTimeout  *int                   `json:"response_header_timeout"`
	AttemptTimeout *int                   `json:"attempt_timeout"`
	Priority       *int64                 `json:"priority"`
	Weight         *uint                  `json:"weight"`
}

type supplierChannelView struct {
	KeyCount       int                   `json:"key_count"`
	MultiKeyMode   constant.MultiKeyMode `json:"multi_key_mode"`
	TestModel      string                `json:"test_model"`
	Remark         string                `json:"remark"`
	ID             int                   `json:"id"`
	Name           string                `json:"name"`
	Type           int                   `json:"type"`
	Status         int                   `json:"status"`
	AdminDisabled  bool                  `json:"supplier_admin_disabled"`
	BaseURL        string                `json:"base_url"`
	Models         string                `json:"models"`
	ModelMapping   string                `json:"model_mapping"`
	HeaderTimeout  int                   `json:"response_header_timeout"`
	AttemptTimeout int                   `json:"attempt_timeout"`
	Priority       int64                 `json:"priority"`
	Weight         int                   `json:"weight"`
}

func supplierOptionalText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func supplierChannelData(ch *model.Channel) supplierChannelView {
	settings := ch.GetSetting()
	keyCount := 1
	if ch.ChannelInfo.IsMultiKey {
		keyCount = ch.ChannelInfo.MultiKeySize
	}
	mode := ch.ChannelInfo.MultiKeyMode
	if mode == "" {
		mode = constant.MultiKeyModeRandom
	}
	return supplierChannelView{KeyCount: keyCount, MultiKeyMode: mode,
		TestModel: supplierOptionalText(ch.TestModel), Remark: supplierOptionalText(ch.Remark), ID: ch.Id, Name: ch.Name, Type: ch.Type, Status: ch.Status,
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

var errSupplierChannelTypeDisabled = errors.New("Supplier channel type is not enabled by the site")

func supplierChannelError(c *gin.Context, err error) {
	if errors.Is(err, errSupplierChannelTypeDisabled) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(errSupplierChannelTypeDisabled.Error()), gin.H{"code": "SUPPLIER_INVALID"})
		return
	}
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

func normalizeSupplierKeys(raw string, limit int) ([]string, error) {
	keys := make([]string, 0)
	seen := make(map[string]struct{})
	for line := range strings.SplitSeq(raw, "\n") {
		key := strings.TrimSpace(line)
		if key == "" {
			continue
		}
		if strings.HasPrefix(key, "[") || utf8.RuneCountInString(key) > 4096 || strings.ContainsFunc(key, unicode.IsControl) {
			return nil, model.ErrSupplierTerms
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		if len(keys) == limit {
			return nil, model.ErrSupplierTerms
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, model.ErrSupplierTerms
	}
	return keys, nil
}

func supplierUnpricedModels(models string) []string {
	unpriced := make([]string, 0)
	for _, name := range normalizeModelNames(strings.Split(models, ",")) {
		if !helper.HasModelBillingConfig(name) {
			unpriced = append(unpriced, name)
		}
	}
	return unpriced
}

func CheckSupplierChannelModels(c *gin.Context) {
	var input struct {
		Models string `json:"models"`
	}
	if decodeSupplierBody(c, &input, false, "models") {
		common.ApiSuccess(c, gin.H{"unpriced_models": supplierUnpricedModels(input.Models)})
	}
}

func SupplierChannelTypes(c *gin.Context) {
	policy := model.GetSupplierChannelPolicy()
	types := policy.Types
	field := "supplier_channel_types"
	data := gin.H{"max_keys": policy.MaxKeys, "allow_http": policy.AllowHTTP}
	if strings.HasPrefix(c.FullPath(), "/api/admin/") {
		types = model.SupplierChannelCandidateTypes()
		field = "supplier_channel_candidate_types"
		data = gin.H{}
	}
	type channelType struct {
		Type    int    `json:"type"`
		Name    string `json:"name"`
		BaseURL string `json:"base_url"`
	}
	items := make([]channelType, 0, len(types))
	for _, id := range types {
		items = append(items, channelType{id, constant.GetChannelTypeName(id), constant.GetChannelBaseURL(id)})
	}
	data[field] = items
	common.ApiSuccess(c, data)
}

var supplierChannelWritableFields = []string{
	"name", "type", "base_url", "key", "models", "model_mapping",
	"response_header_timeout", "attempt_timeout", "priority", "weight",
	"multi_key_mode", "test_model", "remark",
}

// A key can occupy up to 24 KiB when all its characters are escaped in JSON.
const supplierChannelMaxBody = 3 << 20

func (input supplierChannelInput) apply(ctx context.Context, ch *model.Channel) error {
	oldType, oldBaseURL := ch.Type, ch.GetBaseURL()
	policy := model.GetSupplierChannelPolicy()
	if input.Name != nil {
		ch.Name = strings.TrimSpace(*input.Name)
	}
	if input.Type != nil {
		ch.Type = *input.Type
	}
	if !slices.Contains(policy.Types, ch.Type) {
		return errSupplierChannelTypeDisabled
	}
	if input.BaseURL != nil {
		base := strings.TrimRight(strings.TrimSpace(*input.BaseURL), "/")
		ch.BaseURL = &base
	}
	if input.Key != nil {
		keys, err := normalizeSupplierKeys(*input.Key, policy.MaxKeys)
		if err != nil {
			return err
		}
		mode := ch.ChannelInfo.MultiKeyMode
		ch.Key = strings.Join(keys, "\n")
		ch.Keys = nil
		ch.ChannelInfo = model.ChannelInfo{}
		if len(keys) > 1 {
			ch.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: len(keys), MultiKeyMode: mode}
		}
		otherInfo := ch.GetOtherInfo()
		if otherInfo["status_reason"] == model.ChannelStatusReasonAllKeysDisabled {
			delete(otherInfo, "status_reason")
			delete(otherInfo, "status_time")
			ch.SetOtherInfo(otherInfo)
		}
	}
	if input.Models != nil {
		ch.Models = strings.Join(normalizeModelNames(strings.Split(*input.Models, ",")), ",")
	}
	if input.MultiKeyMode != nil && *input.MultiKeyMode != constant.MultiKeyModeRandom && *input.MultiKeyMode != constant.MultiKeyModePolling {
		return model.ErrSupplierTerms
	}
	if ch.ChannelInfo.IsMultiKey {
		if input.MultiKeyMode != nil {
			ch.ChannelInfo.MultiKeyMode = *input.MultiKeyMode
		}
		if ch.ChannelInfo.MultiKeyMode == "" {
			ch.ChannelInfo.MultiKeyMode = constant.MultiKeyModeRandom
		}
	}
	if input.TestModel != nil {
		testModel := strings.TrimSpace(*input.TestModel)
		ch.TestModel = &testModel
	}
	if testModel := supplierOptionalText(ch.TestModel); testModel != "" && !slices.Contains(ch.GetModels(), testModel) {
		return model.ErrSupplierTerms
	}
	if input.Remark != nil {
		if utf8.RuneCountInString(*input.Remark) > 255 || strings.ContainsRune(*input.Remark, 0) {
			return model.ErrSupplierTerms
		}
		ch.Remark = input.Remark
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
		ch.Key == "" ||
		settings.ValidateTimeouts(common.RelayResponseHeaderTimeout) != nil {
		return model.ErrSupplierTerms
	}
	if input.BaseURL != nil || ch.Id == 0 {
		if err := service.ValidateSupplierUpstream(ctx, ch.GetBaseURL()); err != nil {
			return model.ErrSupplierTerms
		}
	}
	if ch.Type != oldType || ch.GetBaseURL() != oldBaseURL || input.Key != nil {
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
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, supplierChannelMaxBody))
	var fields map[string]common.RawMessage
	if err != nil || common.Unmarshal(body, &fields) != nil || fields == nil || common.Unmarshal(body, &input) != nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	for field := range fields {
		if !slices.Contains(supplierChannelWritableFields, field) || field == "key" && input.Key == nil {
			supplierChannelError(c, model.ErrSupplierTerms)
			return
		}
	}
	identity, _ := middleware.CurrentSupplier(c)
	ch, err := model.MutateSupplierChannel(identity.ID, id, false, func(ch *model.Channel) error {
		return input.apply(c.Request.Context(), ch)
	})
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	common.ApiSuccess(c, struct {
		supplierChannelView
		UnpricedModels []string `json:"unpriced_models"`
	}{supplierChannelData(ch), supplierUnpricedModels(ch.Models)})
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
	if enable && (ch.SupplierAdminDisabled || ch.GetOtherInfo()["status_reason"] == model.ChannelStatusReasonAllKeysDisabled) {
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
	name = supplierProbeModel(ch, name)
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

func supplierProbeModel(ch *model.Channel, name string) string {
	if name == "" {
		name = supplierOptionalText(ch.TestModel)
	}
	if name == "" {
		name, _, _ = strings.Cut(ch.Models, ",")
	}
	return name
}

func probeSupplierChannel(ctx context.Context, ch *model.Channel, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !slices.Contains(model.GetSupplierChannelPolicy().Types, ch.Type) {
		return errors.New("channel type disabled by supplier policy")
	}
	if service.ValidateSupplierUpstream(ctx, ch.GetBaseURL()) != nil {
		return errors.New("upstream address rejected")
	}
	var firstError error
	for i, key := range ch.GetKeys() {
		if err := probeSupplierChannelKey(ctx, ch, name, key); err != nil && firstError == nil {
			firstError = fmt.Errorf("key %d: %w", i+1, err)
		}
	}
	return firstError
}

func probeSupplierChannelKey(ctx context.Context, ch *model.Channel, name, key string) error {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid test request")
	}
	headers, err := buildFetchModelsHeaders(ch, key)
	if err != nil {
		return errors.New("invalid test headers")
	}
	if ch.Type == constant.ChannelTypeGemini {
		headers.Del("Authorization")
		headers.Set("x-goog-api-key", key)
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

func PreviewSupplierChannelModels(c *gin.Context) {
	var input struct {
		Type    int    `json:"type"`
		BaseURL string `json:"base_url"`
		Key     string `json:"key"`
	}
	if !decodeSupplierBody(c, &input, false, "type", "base_url", "key") {
		return
	}
	keys, err := normalizeSupplierKeys(input.Key, model.GetSupplierChannelPolicy().MaxKeys)
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
	identity, _ := middleware.CurrentSupplier(c)
	writeSupplierUpstreamModels(c, &model.Channel{Type: input.Type, BaseURL: &baseURL, Key: strings.Join(keys, "\n"), SupplierID: &identity.ID})
}

func writeSupplierUpstreamModels(c *gin.Context, ch *model.Channel) {
	if !slices.Contains(model.GetSupplierChannelPolicy().Types, ch.Type) ||
		service.ValidateSupplierUpstream(c.Request.Context(), ch.GetBaseURL()) != nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	keys := ch.GetKeys()
	var selected string
	for i, key := range keys {
		status, disabled := ch.ChannelInfo.MultiKeyStatusList[i]
		if !disabled || status == common.ChannelStatusEnabled {
			selected = key
			break
		}
	}
	models, err := supplierUpstreamModelIDs(c.Request.Context(), ch, selected)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadGateway, common.NewMessage("Failed to fetch models"), gin.H{"code": "SUPPLIER_UPSTREAM_FAILED"})
		return
	}
	models = slices.DeleteFunc(models, func(name string) bool {
		return strings.Contains(name, "[REDACTED]") || slices.ContainsFunc(keys, func(key string) bool { return strings.Contains(name, key) })
	})
	common.ApiSuccess(c, models)
}

func supplierUpstreamModelIDs(ctx context.Context, ch *model.Channel, key string) ([]string, error) {
	if key == "" {
		return nil, model.ErrSupplierTerms
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	settings := ch.GetSetting()
	client, err := service.GetChannelHTTPClient(true, settings)
	if err != nil {
		return nil, err
	}
	headers, err := buildFetchModelsHeaders(ch, key)
	if err != nil {
		return nil, err
	}
	target := ch.GetBaseURL() + "/v1/models"
	isGemini := ch.Type == constant.ChannelTypeGemini
	if isGemini {
		target = ch.GetBaseURL() + "/v1beta/models"
		headers.Del("Authorization")
		headers.Set("x-goog-api-key", key)
	}
	const maxBody = 2 << 20
	remaining := int64(maxBody)
	models := make([]string, 0)
	var nextPage string
	for range 100 {
		pageURL := target
		if nextPage != "" {
			pageURL += "?pageToken=" + url.QueryEscape(nextPage)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		if err != nil {
			return nil, err
		}
		request.Header = headers
		response, err := relaychannel.DoWithChannelTimeouts(nil, client, request, settings, ch.Id)
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return nil, errors.New("upstream model list returned an unsuccessful status")
		}
		raw, err := io.ReadAll(io.LimitReader(response.Body, remaining+1))
		response.Body.Close()
		remaining -= int64(len(raw))
		if err != nil || remaining < 0 {
			return nil, errors.New("could not read upstream model list")
		}
		if !isGemini {
			var result OpenAIModelsResponse
			if err = common.Unmarshal(raw, &result); err != nil || result.Data == nil {
				return nil, errors.New("invalid upstream model list")
			}
			for _, entry := range result.Data {
				models = append(models, entry.ID)
			}
			return normalizeModelNames(models), nil
		}
		var result gemini.GeminiModelsResponse
		if err = common.Unmarshal(raw, &result); err != nil || result.Models == nil {
			return nil, errors.New("invalid upstream model list")
		}
		for _, entry := range result.Models {
			if name, ok := entry.Name.(string); ok {
				models = append(models, strings.TrimPrefix(name, "models/"))
			}
		}
		nextPage = result.NextPageToken
		if nextPage == "" {
			return normalizeModelNames(models), nil
		}
	}
	return nil, errors.New("upstream model list page limit exceeded")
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
	if len(body) > supplierChannelMaxBody || common.Unmarshal(body, &input) != nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	if _, supplied := fields["key"]; supplied && input.Key == nil {
		supplierChannelError(c, model.ErrSupplierTerms)
		return
	}
	if _, supplied := fields["supplier_display_name"]; supplied {
		populateChannelSupplierNames([]*model.Channel{original})
	}
	var invalidField *string
	ch, err := model.MutateSupplierChannel(*original.SupplierID, original.Id, true, func(ch *model.Channel) error {
		// Compare against the public representation from the locked row. The
		// administrative form can echo read-only fields from a channel response.
		public := *ch
		clearChannelInfo(&public)
		public.SupplierDisplayName = original.SupplierDisplayName
		data, err := common.Marshal(public)
		if err != nil {
			return err
		}
		var current map[string]any
		if err := common.Unmarshal(data, &current); err != nil {
			return err
		}
		view := supplierChannelData(ch)
		current["key_count"] = float64(view.KeyCount)
		current["unpriced_models"] = supplierUnpricedModels(ch.Models)
		for field, value := range fields {
			if slices.Contains(supplierChannelWritableFields, field) || field == "tag" {
				continue
			}
			saved, known := current[field]
			if field == "supplier_admin_disabled" && !known {
				saved, known = false, true
			}
			if known && supplierChannelFieldEqual(field, value, saved) {
				continue
			}
			invalidField = &field
			return model.ErrSupplierTerms
		}
		settings := ch.GetSetting()
		sensitive := (input.Type != nil && *input.Type != ch.Type) || input.Key != nil ||
			(input.BaseURL != nil && strings.TrimRight(strings.TrimSpace(*input.BaseURL), "/") != ch.GetBaseURL()) ||
			(input.HeaderTimeout != nil && *input.HeaderTimeout != settings.ResponseHeaderTimeout) ||
			(input.AttemptTimeout != nil && *input.AttemptTimeout != settings.AttemptTimeout)
		if sensitive && !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
			return model.ErrSupplierForbidden
		}
		if tag, supplied := fields["tag"]; supplied {
			var tagValue *string
			if tag != nil {
				value, ok := tag.(string)
				if !ok || utf8.RuneCountInString(value) > 255 || strings.ContainsRune(value, 0) {
					return model.ErrSupplierTerms
				}
				tagValue = &value
			}
			ch.Tag = tagValue
		}
		return input.apply(c.Request.Context(), ch)
	})
	if invalidField != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Supplier channel field cannot be changed: {{field}}", map[string]any{"field": *invalidField}), gin.H{"code": "SUPPLIER_INVALID"})
		return
	}
	if err != nil {
		supplierChannelError(c, err)
		return
	}
	recordManageAudit(c, "channel.update", map[string]any{"id": ch.Id})
	clearChannelInfo(ch)
	common.ApiSuccess(c, supplierAdminChannelData(ch, true))
}

func supplierChannelFieldEqual(field string, submitted, saved any) bool {
	if reflect.DeepEqual(submitted, saved) {
		return true
	}
	switch field {
	case "openai_organization", "status_code_mapping", "param_override", "header_override", "other":
		return (submitted == nil || submitted == "") && (saved == nil || saved == "")
	case "setting", "settings":
		a, aok := submitted.(string)
		b, bok := saved.(string)
		if !aok && submitted != nil || !bok && saved != nil {
			return false
		}
		submittedSettings, submittedOK := supplierAdminSettings(field, a)
		savedSettings, savedOK := supplierAdminSettings(field, b)
		return submittedOK && savedOK && reflect.DeepEqual(submittedSettings, savedSettings)
	case "unpriced_models":
		raw, err := common.Marshal(submitted)
		var values []string
		return err == nil && common.Unmarshal(raw, &values) == nil && slices.Equal(values, saved.([]string))
	}
	return false
}

// The channel drawer serializes several unset settings with an explicit
// default value. Compare those defaults semantically and retain unknown fields.
func supplierAdminSettings(field, raw string) (map[string]any, bool) {
	settings := make(map[string]any)
	if raw != "" && (common.UnmarshalJsonStr(raw, &settings) != nil || settings == nil) {
		return nil, false
	}
	var defaults map[string]any
	if field == "setting" {
		defaults = map[string]any{
			"force_format": false, "thinking_to_content": false, "proxy": "",
			"pass_through_body_enabled": false, "responses_websocket_enabled": false,
			"system_prompt": "", "system_prompt_override": false,
			"response_header_timeout": float64(0), "attempt_timeout": float64(0),
		}
	} else {
		defaults = map[string]any{
			"openrouter_enterprise": false, "allow_service_tier": false, "disable_store": false,
			"allow_safety_identifier": false, "allow_include_obfuscation": false,
			"allow_inference_geo": false, "allow_speed": false, "claude_beta_query": false,
			"disable_task_polling_sleep": false, "upstream_model_update_check_enabled": false,
			"upstream_model_update_auto_sync_enabled": false,
			"upstream_model_update_ignored_models":    []any{}, "upstream_model_update_last_detected_models": []any{},
			"upstream_model_update_last_check_time": float64(0),
		}
	}
	for name, defaultValue := range defaults {
		if reflect.DeepEqual(settings[name], defaultValue) {
			delete(settings, name)
		}
	}
	return settings, true
}

func supplierAdminChannelData(ch *model.Channel, includePricing bool) common.RawMessage {
	data, err := common.Marshal(ch)
	if err != nil {
		return nil
	}
	var fields map[string]common.RawMessage
	if common.Unmarshal(data, &fields) != nil {
		return nil
	}
	view := supplierChannelData(ch)
	fields["key_count"], _ = common.Marshal(view.KeyCount)
	fields["multi_key_mode"], _ = common.Marshal(view.MultiKeyMode)
	if includePricing {
		fields["unpriced_models"], _ = common.Marshal(supplierUnpricedModels(ch.Models))
	}
	data, _ = common.Marshal(fields)
	return data
}
