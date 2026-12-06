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
package channel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// DoWithChannelTimeouts uses the existing HTTP client and stops the header
// timer as soon as Do returns. The response body owns the remaining deadline.
func DoWithChannelTimeouts(c *gin.Context, client *http.Client, req *http.Request, settings dto.ChannelSettings, channelID int) (*http.Response, error) {
	clientConfig := ChannelHTTPClient{Client: client, Settings: settings, ChannelID: channelID}
	if c != nil && (settings.ResponseHeaderTimeout > 0 || settings.AttemptTimeout > 0) {
		req = req.WithContext(c.Request.Context())
		clientConfig.Language = i18n.StatedLang(c)
	}
	return clientConfig.Do(req)
}

// ChannelHTTPClient also implements the HTTP client interface used by Bedrock.
type ChannelHTTPClient struct {
	Client    *http.Client
	Settings  dto.ChannelSettings
	ChannelID int
	Language  string
}

func (client ChannelHTTPClient) Do(req *http.Request) (*http.Response, error) {
	header := min(int64(client.Settings.ResponseHeaderTimeout), dto.MaxChannelTimeoutSeconds)
	total := min(int64(client.Settings.AttemptTimeout), dto.MaxChannelTimeoutSeconds)
	if header <= 0 && total <= 0 {
		return client.Client.Do(req)
	}

	ctx, cancel := context.WithCancelCause(req.Context())
	var totalTimer *time.Timer
	if total > 0 {
		totalTimer = time.AfterFunc(time.Duration(total)*time.Second, func() {
			cancel(channelTimeout{setting: "attempt_timeout", seconds: total})
		})
	}
	release := func() {
		if totalTimer != nil {
			totalTimer.Stop()
		}
		cancel(nil)
	}
	var headerTimer *time.Timer
	headerExpired := make(chan struct{})
	if header > 0 {
		headerTimer = time.AfterFunc(time.Duration(header)*time.Second, func() {
			cancel(channelTimeout{setting: "response_header_timeout", seconds: header})
			close(headerExpired)
		})
	}

	resp, err := client.Client.Do(req.WithContext(ctx))
	if headerTimer != nil && !headerTimer.Stop() {
		<-headerExpired
	}
	if client.Language == "" {
		client.Language = i18n.ParseAcceptLanguage(req.Header.Get("Accept-Language"))
	}
	body := &channelTimeoutBody{ctx: ctx, release: release, client: client}
	result := body.timeoutError()
	if err != nil || result != nil {
		if err == nil {
			_ = resp.Body.Close()
		}
		release()
		if result != nil {
			return nil, result
		}
		return nil, err
	}
	body.ReadCloser = resp.Body
	resp.Body = body
	return resp, nil
}

// DialWithChannelHeaderTimeout applies the channel limit only to the upgrade.
func DialWithChannelHeaderTimeout(c *gin.Context, dialer *websocket.Dialer, target string, headers http.Header, settings dto.ChannelSettings, channelID int) (*websocket.Conn, *http.Response, error) {
	ctx := c.Request.Context()
	seconds := min(int64(settings.ResponseHeaderTimeout), dto.MaxChannelTimeoutSeconds)
	if seconds <= 0 {
		return dialer.DialContext(ctx, target, headers)
	}
	cause := channelTimeout{setting: "response_header_timeout", seconds: seconds}
	ctx, cancel := context.WithTimeoutCause(ctx, time.Duration(seconds)*time.Second, cause)
	defer cancel()
	conn, resp, err := dialer.DialContext(ctx, target, headers)
	if err == nil || context.Cause(ctx) != cause {
		return conn, resp, err
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return nil, nil, cause.apiError(ctx, channelID, i18n.StatedLang(c))
}

type channelTimeout struct {
	setting string
	seconds int64
	message string
}

func (cause channelTimeout) Error() string {
	if cause.message != "" {
		return cause.message
	}
	return "Upstream request timed out"
}
func (channelTimeout) Unwrap() error { return context.DeadlineExceeded }

type channelTimeoutBody struct {
	io.ReadCloser
	ctx     context.Context
	release func()
	client  ChannelHTTPClient
}

func (b *channelTimeoutBody) timeoutError() error {
	var cause channelTimeout
	if !errors.As(context.Cause(b.ctx), &cause) {
		return nil
	}
	return cause.apiError(b.ctx, b.client.ChannelID, b.client.Language)
}

func (cause channelTimeout) apiError(ctx context.Context, channelID int, lang string) *types.NewAPIError {
	if channelID > 0 {
		logger.LogError(ctx, common.LogText("channel #%d timed out after %d seconds (%s)", channelID, cause.seconds, cause.setting))
	}
	if i18n.Init() == nil {
		cause.message = i18n.Translate(lang, i18n.MsgRelayChannelTimeout)
	}
	return types.NewErrorWithStatusCode(cause, types.ErrorCodeChannelTimeout, http.StatusGatewayTimeout)
}

func (b *channelTimeoutBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		if timeoutErr := b.timeoutError(); timeoutErr != nil {
			err = timeoutErr
		}
		b.release()
	}
	return n, err
}

func (b *channelTimeoutBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}
