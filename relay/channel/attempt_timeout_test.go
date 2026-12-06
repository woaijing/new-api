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
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type timeoutTestTransport func(*http.Request) (*http.Response, error)

func (transport timeoutTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

type blockedTimeoutBody struct{ ctx context.Context }

func (body blockedTimeoutBody) Read([]byte) (int, error) {
	<-body.ctx.Done()
	return 0, body.ctx.Err()
}

func (blockedTimeoutBody) Close() error { return nil }

func TestChannelHTTPDeadline(t *testing.T) {
	t.Run("headers and body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/body" {
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		for _, tc := range []struct {
			name     string
			settings dto.ChannelSettings
			stage    string
		}{
			{"headers", dto.ChannelSettings{ResponseHeaderTimeout: 1}, "response_header_timeout"},
			{"body", dto.ChannelSettings{ResponseHeaderTimeout: 1, AttemptTimeout: 2}, "attempt_timeout"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/"+tc.name, nil)
				require.NoError(t, err)
				resp, err := DoWithChannelTimeouts(nil, server.Client(), req, tc.settings, 1)
				if tc.name == "body" {
					require.NoError(t, err)
					defer resp.Body.Close()
					_, err = io.ReadAll(resp.Body)
				}
				assert.True(t, types.IsChannelTimeout(err))
				assert.ErrorIs(t, err, context.DeadlineExceeded)
				assert.NotErrorIs(t, err, context.Canceled)
				var cause channelTimeout
				require.ErrorAs(t, err, &cause)
				assert.Equal(t, tc.stage, cause.setting)
			})
		}
	})

	t.Run("unset and client cancellation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := &http.Client{Transport: timeoutTestTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: blockedTimeoutBody{req.Context()}}, nil
			})}
			for _, settings := range []dto.ChannelSettings{{}, {ResponseHeaderTimeout: 1, AttemptTimeout: 10}} {
				ctx, cancel := context.WithCancel(t.Context())
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://upstream.test", nil)
				require.NoError(t, err)
				resp, err := DoWithChannelTimeouts(nil, client, req, settings, 1)
				require.NoError(t, err)
				time.Sleep(2 * time.Second) // Fake clock: the stopped header timer cannot fire.
				require.NoError(t, ctx.Err())
				cancel()
				_, err = io.ReadAll(resp.Body)
				assert.ErrorIs(t, err, context.Canceled)
				assert.False(t, types.IsChannelTimeout(err))
				require.NoError(t, resp.Body.Close())
			}
		})
	})

	t.Run("completed requests release deadlines", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := &http.Client{Transport: timeoutTestTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			})}
			baseline := runtime.NumGoroutine()
			type requestPayloadKey struct{}
			var payload weak.Pointer[[64]byte]
			for range 1000 {
				value := new([64]byte)
				payload = weak.Make(value)
				ctx := context.WithValue(t.Context(), requestPayloadKey{}, value)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://upstream.test", nil)
				require.NoError(t, err)
				resp, err := DoWithChannelTimeouts(nil, client, req, dto.ChannelSettings{ResponseHeaderTimeout: 1, AttemptTimeout: 2}, 1)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
			}
			synctest.Wait()
			assert.LessOrEqual(t, runtime.NumGoroutine(), baseline+2)
			// Allow stopped timers to be removed without reaching the deadline.
			// A queued AfterFunc can retain the request even with no goroutine.
			time.Sleep(time.Nanosecond)
			runtime.GC()
			assert.Nil(t, payload.Value(), "a pending deadline retained the closed request")
		})
	})
}
