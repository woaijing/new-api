package openai

import (
	"bytes"
	"io"
	"math"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// OpenAI PCM output has no container header.
const openAIBytesPerPCMSecond = 24000 * 2

func OpenaiTTSHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	usage := &dto.Usage{}
	usage.PromptTokens = info.GetEstimatePromptTokens()
	usage.TotalTokens = info.GetEstimatePromptTokens()
	deferHeaders := info.IsStream && info.ChannelMeta != nil && info.ChannelSetting.AttemptTimeout > 0
	copyUpstreamHeaders := func() {
		for k, v := range resp.Header {
			if len(v) == 0 || !service.ShouldCopyUpstreamHeader(c, k, v) {
				continue
			}
			// The scanner has already set its transport headers when copying
			// is deferred to the first data frame.
			if deferHeaders && c.Writer.Header().Get(k) != "" {
				continue
			}
			c.Writer.Header().Set(k, v[0])
		}
		c.Writer.WriteHeader(resp.StatusCode)
	}
	if !deferHeaders {
		copyUpstreamHeaders()
	}

	audioFormat := "mp3"
	if audioReq, ok := info.Request.(*dto.AudioRequest); ok && audioReq.ResponseFormat != "" {
		audioFormat = audioReq.ResponseFormat
	}

	if info.IsStream {
		var audioBytes int64
		helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
			if deferHeaders && !c.Writer.Written() {
				copyUpstreamHeaders()
			}
			if err := helper.StringData(c, data); err != nil {
				sr.Error(err)
				return
			}
			if service.SundaySearch(data, "usage") || deferHeaders && service.SundaySearch(data, "speech.audio.delta") {
				var event struct {
					Type  string    `json:"type"`
					Audio []byte    `json:"audio"`
					Usage dto.Usage `json:"usage"`
				}
				if err := common.UnmarshalJsonStr(data, &event); err != nil {
					logger.LogError(c, err.Error())
					sr.Error(err)
					return
				}
				if event.Type == "speech.audio.delta" {
					audioBytes += int64(len(event.Audio))
				}
				normalizeOpenAIUsage(&event.Usage)
				if event.Usage.PromptTokens > 0 {
					usage.PromptTokens = event.Usage.PromptTokens
				}
				if event.Usage.CompletionTokens > 0 {
					usage.CompletionTokens = event.Usage.CompletionTokens
				}
				usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			}
		})
		if timeoutErr := helper.StreamAttemptTimeout(info); timeoutErr != nil {
			if !c.Writer.Written() {
				return nil, timeoutErr
			}
			if usage.CompletionTokens == 0 && audioBytes > 0 {
				// Usage normally arrives in speech.audio.done. The interrupted
				// stream only has the audio sent so far. Reuse the binary TTS
				// size fallback when container duration is unavailable.
				tokens := math.Ceil(float64(audioBytes) / 1000)
				if audioFormat == "pcm" {
					tokens = math.Ceil(float64(audioBytes)/openAIBytesPerPCMSecond) / 60 * 1000
				}
				usage.CompletionTokens = common.QuotaRound(tokens)
				usage.CompletionTokenDetails.AudioTokens = usage.CompletionTokens
				usage.PromptTokensDetails.TextTokens = usage.PromptTokens
				usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
				common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
			}
			helper.WriteStreamAttemptTimeout(c, info, timeoutErr)
		}
	} else {
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
		// 读取响应体到缓冲区
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			logger.LogError(c, common.LogText("failed to read TTS response body: %v", err))
			c.Writer.WriteHeaderNow()
			return usage, nil
		}

		// 写入响应到客户端
		c.Writer.WriteHeaderNow()
		_, err = c.Writer.Write(bodyBytes)
		if err != nil {
			logger.LogError(c, common.LogText("failed to write TTS response: %v", err))
		}

		// 计算音频时长并更新 usage
		var duration float64
		var durationErr error

		if audioFormat == "pcm" {
			duration = float64(len(bodyBytes)) / openAIBytesPerPCMSecond
		} else {
			ext := "." + audioFormat
			reader := bytes.NewReader(bodyBytes)
			duration, durationErr = common.GetAudioDuration(c.Request.Context(), reader, ext)
		}

		usage.PromptTokensDetails.TextTokens = usage.PromptTokens

		if durationErr != nil {
			logger.LogWarn(c, common.LogText("failed to get audio duration: %v", durationErr))
			// 如果无法获取时长，则设置保底的 CompletionTokens，根据body大小计算
			sizeInKB := float64(len(bodyBytes)) / 1000.0
			estimatedTokens := int(math.Ceil(sizeInKB)) // 粗略估算每KB约等于1 token
			usage.CompletionTokens = estimatedTokens
			usage.CompletionTokenDetails.AudioTokens = estimatedTokens
		} else if duration > 0 {
			// 计算 token: ceil(duration) / 60.0 * 1000，即每分钟 1000 tokens。
			// duration 解析自上游返回的音频元数据，饱和转换防止 int 回绕。
			completionTokens := common.QuotaRound(math.Ceil(duration) / 60.0 * 1000)
			usage.CompletionTokens = completionTokens
			usage.CompletionTokenDetails.AudioTokens = completionTokens
		}
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}

	return usage, nil
}

func OpenaiSTTHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, responseFormat string) (*types.NewAPIError, *dto.Usage) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError), nil
	}
	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	var responseData struct {
		Usage *dto.Usage `json:"usage"`
	}
	if err := common.Unmarshal(responseBody, &responseData); err == nil && responseData.Usage != nil {
		if responseData.Usage.TotalTokens > 0 {
			usage := responseData.Usage
			if usage.PromptTokens == 0 {
				usage.PromptTokens = usage.InputTokens
			}
			if usage.CompletionTokens == 0 {
				usage.CompletionTokens = usage.OutputTokens
			}
			return nil, usage
		}
	}

	usage := &dto.Usage{}
	usage.PromptTokens = info.GetEstimatePromptTokens()
	usage.CompletionTokens = 0
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	return nil, usage
}
