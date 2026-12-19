//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIResponsesBufferedReasoningWithVisibleCompletionFlushesInOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)

	emptyReasoningCompletedSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_empty_reason","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_only","summary":[]}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_empty_reason","status":"completed","output":[{"id":"rs_1","type":"reasoning","encrypted_content":"enc_only","summary":[]},{"type":"message","content":[{"type":"output_text","text":"visible"}]}],"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}`,
		``,
		``,
	}, "\n")

	for _, passthrough := range []bool{false, true} {
		mode := "native"
		if passthrough {
			mode = "passthrough"
		}
		t.Run(mode, func(t *testing.T) {
			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(emptyReasoningCompletedSSE)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			account := &Account{
				ID:          71,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"access_token": "tok"},
			}
			if passthrough {
				account.Extra = map[string]any{"openai_passthrough": true}
			}

			res, err := svc.Forward(context.Background(), c, account, reqBody)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, 7, res.Usage.InputTokens)
			require.Equal(t, 3, res.Usage.OutputTokens)

			body := rec.Body.String()
			p1 := strings.Index(body, `"type":"response.created"`)
			p2 := strings.Index(body, `"type":"response.output_item.added"`)
			p3 := strings.Index(body, `"type":"response.output_item.done"`)
			p4 := strings.Index(body, `"type":"response.completed"`)
			require.GreaterOrEqual(t, p1, 0)
			require.Greater(t, p2, p1)
			require.Greater(t, p3, p2)
			require.Greater(t, p4, p3)
			require.Contains(t, body, `"enc_only"`)
		})
	}
}

func TestOpenAICompactStageBuffer_MemoryBudgetAndSingleEventProtection(t *testing.T) {
	t.Run("compact_stage_buffer_caps_allocation_within_budget", func(t *testing.T) {
		buf := openAICompactStageBuffer{maxBytes: openAIFirstOutputStageMaxBytes}
		line := `data: {"type":"response.metadata","pad":"` + strings.Repeat("x", 1000) + `"}`
		for !buf.wouldOverflow(len(line) + 2) {
			buf.appendLine(line)
			buf.appendLine("")
			buf.markEventComplete()
		}
		require.Greater(t, buf.len(), 7*1024*1024)
		require.LessOrEqual(t, cap(buf.data), openAIFirstOutputStageMaxBytes)
		buf.release()
		require.Equal(t, 0, cap(buf.data))
		require.Equal(t, 0, buf.len())
	})

	t.Run("passthrough_single_event_exceeding_8mib_still_rejects_and_fails_over", func(t *testing.T) {
		// A single pre-output event exceeding the 8 MiB safety cap with no prior
		// completed event must still fail over cleanly without leaking bytes.
		chunk := strings.Repeat("a", 512*1024)
		var singleOversizedEvent strings.Builder
		singleOversizedEvent.WriteString("event: response.metadata\n")
		for i := 0; i < 18; i++ {
			singleOversizedEvent.WriteString(fmt.Sprintf("data: {\"type\":\"response.metadata\",\"chunk\":%d,\"pad\":\"%s\"}\n", i, chunk))
		}
		singleOversizedEvent.WriteString("\n")

		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(singleOversizedEvent.String())),
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 0)
		svc.cfg.Gateway.MaxLineSize = 1024 * 1024
		rec := httptest.NewRecorder()
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
		c := newOverloadFixResponsesContext(t, rec, reqBody)
		account := &Account{
			ID:          72,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		_, err := svc.Forward(context.Background(), c, account, reqBody)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.Empty(t, rec.Body.String())
	})

	t.Run("passthrough_single_event_exceeding_explicit_transport_cap_fails_over", func(t *testing.T) {
		line := `data: {"type":"response.metadata","pad":"` + strings.Repeat("y", 700) + `"}`
		body := strings.Repeat(line+"\n", 4)
		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 0)
		svc.cfg.Gateway.MaxLineSize = 2048
		svc.cfg.Gateway.SSEEventMaxBytes = 1024
		rec := httptest.NewRecorder()
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
		c := newOverloadFixResponsesContext(t, rec, reqBody)
		account := &Account{
			ID:          73,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		_, err := svc.Forward(context.Background(), c, account, reqBody)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.Empty(t, rec.Body.String())
	})
}

func TestOpenAINonStreamingFailedSanitization(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeFailedJSON := func(code string) string {
		return fmt.Sprintf(`{
			"id":"resp_ns_failed",
			"object":"response",
			"created_at":1700000000,
			"model":"gpt-5.1",
			"status":"failed",
			"output":[],
			"error":{
				"type":"server_error",
				"code":%q,
				"message":"Upstream failure message",
				"headers":{"retry-after":"357","x-internal":"secret"},
				"misalignment":{"score":1}
			},
			"usage":{"input_tokens":15,"output_tokens":2,"total_tokens":17}
		}`, code)
	}

	t.Run("native_non_streaming_with_usage", func(t *testing.T) {
		for _, tc := range []struct {
			inCode   string
			wantCode string
		}{
			{inCode: "server_is_overloaded", wantCode: "server_error"},
			{inCode: "slow_down", wantCode: "server_error"},
			{inCode: "rate_limit_exceeded", wantCode: "rate_limit_exceeded"},
		} {
			t.Run(tc.inCode, func(t *testing.T) {
				raw := makeFailedJSON(tc.inCode)
				upstream := &overloadFixHTTPUpstream{
					fn: func(_ *http.Request, _ int64) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(raw)),
						}, nil
					},
				}
				svc := newOverloadFixTestService(upstream, 0)
				rec := httptest.NewRecorder()
				reqBody := []byte(`{"model":"gpt-5.1","stream":false,"input":"hi"}`)
				c := newOverloadFixResponsesContext(t, rec, reqBody)
				account := &Account{ID: 81, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "tok"}}

				res, err := svc.Forward(context.Background(), c, account, reqBody)
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, 15, res.Usage.InputTokens)
				require.Equal(t, 2, res.Usage.OutputTokens)

				out := rec.Body.String()
				require.Equal(t, tc.wantCode, gjson.Get(out, "error.code").String())
				require.False(t, gjson.Get(out, "error.headers").Exists())
				require.False(t, gjson.Get(out, "error.misalignment").Exists())
				require.NotRegexp(t, upstreamRetryAfterPattern, out)
				require.Equal(t, int64(15), gjson.Get(out, "usage.input_tokens").Int())
				require.Equal(t, int64(2), gjson.Get(out, "usage.output_tokens").Int())
			})
		}
	})

	t.Run("passthrough_non_streaming_json_and_compact_bridge", func(t *testing.T) {
		for _, tc := range []struct {
			inCode        string
			wantCode      string
			wantOpsStatus int
			compactBridge bool
		}{
			{inCode: "server_is_overloaded", wantCode: "server_error", compactBridge: false},
			{inCode: "slow_down", wantCode: "server_error", wantOpsStatus: http.StatusServiceUnavailable, compactBridge: true},
			{inCode: "rate_limit_exceeded", wantCode: "rate_limit_exceeded", compactBridge: false},
			{inCode: "rate_limit_exceeded", wantCode: "rate_limit_exceeded", wantOpsStatus: http.StatusTooManyRequests, compactBridge: true},
		} {
			t.Run(fmt.Sprintf("%s/compact_%t", tc.inCode, tc.compactBridge), func(t *testing.T) {
				raw := makeFailedJSON(tc.inCode)
				upstream := &overloadFixHTTPUpstream{
					fn: func(_ *http.Request, _ int64) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(raw)),
						}, nil
					},
				}
				svc := newOverloadFixTestService(upstream, 0)
				rec := httptest.NewRecorder()
				reqBody := []byte(`{"model":"gpt-5.1","stream":false,"input":"hi"}`)
				c := newOverloadFixResponsesContext(t, rec, reqBody)
				if tc.compactBridge {
					MarkOpenAICompactClientStream(c)
				}
				account := &Account{
					ID:          82,
					Platform:    PlatformOpenAI,
					Type:        AccountTypeOAuth,
					Status:      StatusActive,
					Schedulable: true,
					Credentials: map[string]any{"access_token": "tok"},
					Extra:       map[string]any{"openai_passthrough": true},
				}

				res, err := svc.Forward(context.Background(), c, account, reqBody)
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, 15, res.Usage.InputTokens)

				out := rec.Body.String()
				require.NotRegexp(t, upstreamRetryAfterPattern, out)
				require.NotContains(t, out, "headers")
				require.NotContains(t, out, "misalignment")
				if tc.compactBridge {
					require.Equal(t, http.StatusOK, rec.Code)
					require.Contains(t, strings.ToLower(rec.Header().Get("Content-Type")), "text/event-stream")
					require.NotContains(t, out, "response.completed", "failed compact response must never emit response.completed")
					require.Contains(t, out, "event: response.failed\n")
					events := parseCompactBridgeSSE(t, out)
					require.NotEmpty(t, events)
					last := events[len(events)-1]
					require.Equal(t, "response.failed", last[0])
					require.Equal(t, "failed", gjson.Get(last[1], "response.status").String())
					require.Equal(t, "resp_ns_failed", gjson.Get(last[1], "response.id").String())
					require.Equal(t, tc.wantCode, gjson.Get(last[1], "response.error.code").String())
					require.Equal(t, int64(15), gjson.Get(last[1], "response.usage.input_tokens").Int())
					require.Equal(t, int64(2), gjson.Get(last[1], "response.usage.output_tokens").Int())
					require.Equal(t, int64(17), gjson.Get(last[1], "response.usage.total_tokens").Int())
					require.True(t, IsOpenAISSETerminalErrorDelivered(c))

					opsRaw, exists := c.Get(OpsStreamErrorKey)
					require.True(t, exists, "compact failed bridge must record OpsStreamError")
					opsErr, ok := opsRaw.(OpsStreamError)
					require.True(t, ok)
					require.True(t, opsErr.CountTowardsSLA)
					require.Equal(t, tc.wantCode, opsErr.Code)
					require.Equal(t, tc.wantOpsStatus, opsErr.IntendedStatus)
				} else {
					require.Equal(t, tc.wantCode, gjson.Get(out, "error.code").String())
					require.False(t, gjson.Get(out, "error.headers").Exists())
					require.Equal(t, int64(15), gjson.Get(out, "usage.input_tokens").Int())
				}
			})
		}

		t.Run("explicit_503_status_code_preserved_in_ops_monitoring", func(t *testing.T) {
			raw503 := `{
				"id":"resp_ns_failed_503",
				"object":"response",
				"created_at":1700000000,
				"model":"gpt-5.1",
				"status":"failed",
				"output":[],
				"error":{
					"type":"server_error",
					"code":"upstream_unavailable",
					"status_code":503,
					"message":"Service temporarily unavailable"
				},
				"usage":{"input_tokens":9,"output_tokens":1,"total_tokens":10}
			}`
			require.Equal(t, http.StatusServiceUnavailable, openAIStreamFailureStatus([]byte(raw503), "Service temporarily unavailable"))
			require.Equal(t, http.StatusBadGateway, openAIStreamFailureStatus(
				[]byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","code":"server_error","status":500,"message":"internal error"}}}`),
				"internal error",
			), "generic 500 must stay 502")

			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(raw503)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":false,"input":"hi"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			MarkOpenAICompactClientStream(c)
			account := &Account{
				ID:          83,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"access_token": "tok"},
				Extra:       map[string]any{"openai_passthrough": true},
			}

			_, err := svc.Forward(context.Background(), c, account, reqBody)
			require.NoError(t, err)
			require.Contains(t, rec.Body.String(), "event: response.failed\n")
			opsRaw, exists := c.Get(OpsStreamErrorKey)
			require.True(t, exists)
			opsErr := opsRaw.(OpsStreamError)
			require.Equal(t, http.StatusServiceUnavailable, opsErr.IntendedStatus)
			require.Equal(t, "upstream_unavailable", opsErr.Code)
		})
	})

	t.Run("ws_to_http_non_streaming_with_usage", func(t *testing.T) {
		for _, tc := range []struct {
			inCode   string
			wantCode string
		}{
			{inCode: "server_is_overloaded", wantCode: "server_error"},
			{inCode: "slow_down", wantCode: "server_error"},
			{inCode: "rate_limit_exceeded", wantCode: "rate_limit_exceeded"},
		} {
			t.Run(tc.inCode, func(t *testing.T) {
				rawEvent := fmt.Sprintf(`{"type":"response.failed","response":%s}`, makeFailedJSON(tc.inCode))
				if tc.inCode == "slow_down" {
					require.Equal(t, http.StatusServiceUnavailable, openAIWSPayloadTransientStatus([]byte(rawEvent)), "internal cooldown classification must see original slow_down code")
				}

				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Request.Header.Set("User-Agent", "unit-test-agent/1.0")

				cfg := &config.Config{}
				cfg.Security.URLAllowlist.Enabled = false
				cfg.Security.URLAllowlist.AllowInsecureHTTP = true
				cfg.Gateway.OpenAIWS.Enabled = true
				cfg.Gateway.OpenAIWS.APIKeyEnabled = true
				cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
				cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
				cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
				cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
				cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
				cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

				captureConn := &openAIWSCaptureConn{events: [][]byte{[]byte(rawEvent)}}
				pool := newOpenAIWSConnPool(cfg)
				pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: captureConn})

				svc := &OpenAIGatewayService{
					cfg:              cfg,
					httpUpstream:     &httpUpstreamRecorder{},
					cache:            &stubGatewayCache{},
					openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
					toolCorrector:    NewCodexToolCorrector(),
					openaiWSPool:     pool,
				}
				account := &Account{
					ID:          83,
					Name:        "ws-v2-failed-nonstream",
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Credentials: map[string]any{"api_key": "sk-test"},
					Extra:       map[string]any{"responses_websockets_v2_enabled": true},
				}

				reqBody := []byte(`{"model":"gpt-5.5","stream":false,"input":[{"type":"input_text","text":"hi"}]}`)
				res, err := svc.Forward(context.Background(), c, account, reqBody)
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, 15, res.Usage.InputTokens)

				out := rec.Body.String()
				require.Equal(t, tc.wantCode, gjson.Get(out, "error.code").String())
				require.False(t, gjson.Get(out, "error.headers").Exists())
				require.False(t, gjson.Get(out, "error.misalignment").Exists())
				require.NotRegexp(t, upstreamRetryAfterPattern, out)
				require.Equal(t, int64(15), gjson.Get(out, "usage.input_tokens").Int())
			})
		}
	})
}

func TestOpenAITopLevelErrorSlowDownNormalization(t *testing.T) {
	gin.SetMode(gin.TestMode)

	topLevelSlowDown := []byte(`{"type":"error","code":"slow_down","message":"Please retry","headers":{"retry-after":"357"}}`)
	topLevelRateLimit := []byte(`{"type":"error","code":"rate_limit_exceeded","message":"Rate limit reached","headers":{"retry-after":"60"}}`)

	t.Run("failover_and_transient_classification", func(t *testing.T) {
		require.Equal(t, "slow_down", openAIStreamFailedEventErrorCode(topLevelSlowDown))
		require.True(t, isOpenAIUpstreamCapacityShedEvent(topLevelSlowDown))
		require.True(t, openAIStreamErrorEventShouldFailover(topLevelSlowDown, "Please retry"))
		require.True(t, openAIStreamFailedEventShouldFailover(topLevelSlowDown, "Please retry"))
		require.True(t, isOpenAITransientProcessingError(http.StatusBadRequest, "Please retry", topLevelSlowDown))
		require.Equal(t, "slow_down", extractUpstreamErrorCode(topLevelSlowDown))

		require.False(t, isOpenAIUpstreamCapacityShedEvent(topLevelRateLimit))
		require.Equal(t, "rate_limit_exceeded", extractUpstreamErrorCode(topLevelRateLimit))
	})

	t.Run("ws_classification_and_sanitization", func(t *testing.T) {
		code, errType, msg := parseOpenAIWSErrorEventFields(topLevelSlowDown)
		require.Equal(t, "slow_down", code)
		require.Empty(t, errType)
		require.Equal(t, "Please retry", msg)
		require.Equal(t, http.StatusServiceUnavailable, openAIWSPayloadTransientStatus(topLevelSlowDown))

		cleaned := sanitizeOpenAIErrorOrFailedEventForWSClient(topLevelSlowDown, "error")
		require.Equal(t, "server_error", gjson.GetBytes(cleaned, "code").String())
		require.False(t, gjson.GetBytes(cleaned, "headers").Exists())
		require.Equal(t, "Please retry", gjson.GetBytes(cleaned, "message").String())

		cleanedRL := sanitizeOpenAIErrorOrFailedEventForWSClient(topLevelRateLimit, "error")
		require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(cleanedRL, "code").String())
		require.False(t, gjson.GetBytes(cleanedRL, "headers").Exists())
	})

	t.Run("eof_response_failed_synthesis", func(t *testing.T) {
		sse := buildOpenAIResponseFailedSSE("resp_top", "gpt-5.1", 1700000001, topLevelSlowDown, "")
		require.True(t, strings.HasPrefix(sse, "event: response.failed\ndata: "))
		data := strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(sse, "\n\n"), "event: response.failed\ndata: "))
		require.Equal(t, "server_error", gjson.Get(data, "response.error.code").String())
		require.Equal(t, "Please retry", gjson.Get(data, "response.error.message").String())
		require.NotRegexp(t, upstreamRetryAfterPattern, sse)
		require.NotContains(t, sse, `"headers"`)

		rlSSE := buildOpenAIResponseFailedSSE("resp_rl", "gpt-5.1", 1700000001, topLevelRateLimit, "")
		rlData := strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(rlSSE, "\n\n"), "event: response.failed\ndata: "))
		require.Equal(t, "rate_limit_exceeded", gjson.Get(rlData, "response.error.code").String())
	})

	t.Run("chat_bridge_error_extraction_and_stream_delivery", func(t *testing.T) {
		require.Equal(t, "server_error", extractCleanedChatStreamErrorCode(topLevelSlowDown, "error", true, "Please retry", "upstream_error"))
		require.Equal(t, "rate_limit_exceeded", extractCleanedChatStreamErrorCode(topLevelRateLimit, "error", true, "Rate limit reached", "upstream_error"))

		sse := strings.Join([]string{
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"hello"}`,
			``,
			`event: error`,
			`data: ` + string(topLevelSlowDown),
			``,
			``,
		}, "\n")
		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 0)
		rec := httptest.NewRecorder()
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")
		account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "tok"}}

		_, err := svc.ForwardAsChatCompletions(context.Background(), c, account, reqBody, "", "gpt-5.1")
		require.Error(t, err)
		out := rec.Body.String()
		require.Contains(t, out, `"code":"server_error"`)
		require.NotContains(t, out, "slow_down")
		require.NotRegexp(t, upstreamRetryAfterPattern, out)
		require.Equal(t, 1, strings.Count(out, "data: [DONE]"))
	})

	t.Run("post_keepalive_passthrough_rule_emits_response_failed_sse_not_raw_json", func(t *testing.T) {
		for _, passthrough := range []bool{false, true} {
			mode := "native"
			if passthrough {
				mode = "passthrough"
			}
			t.Run(mode, func(t *testing.T) {
				rec := httptest.NewRecorder()
				reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hi"}`)
				c := newOverloadFixResponsesContext(t, rec, reqBody)
				// Simulate committed HTTP 200 SSE header & keepalive ping.
				c.Writer.Header().Set("Content-Type", "text/event-stream")
				c.Writer.WriteHeader(http.StatusOK)
				n, _ := c.Writer.Write([]byte(":\n\n"))
				recordOpenAIStreamKeepaliveBytes(c, n)

				// Call the post-keepalive passthrough rule writer directly (simulating
				// error passthrough rule hit after keepalive commit).
				wroteSSE := writeOpenAIStreamPassthroughRuleError(
					c,
					c.Writer,
					c.Writer.(http.Flusher),
					http.StatusBadRequest,
					"invalid_request_error",
					"Please retry",
					"resp_pt",
					"gpt-5.1",
					1700000002,
					topLevelSlowDown,
				)
				require.True(t, wroteSSE)
				out := rec.Body.String()
				require.Contains(t, out, "event: response.failed\ndata: ")
				require.NotContains(t, out, "slow_down")
				require.NotRegexp(t, upstreamRetryAfterPattern, out)
				require.NotContains(t, out, `"headers"`)
				// Extract JSON from SSE data: line to ensure valid single response.failed JSON.
				lines := strings.Split(strings.TrimSpace(out), "\n")
				var dataJSON string
				for _, ln := range lines {
					if strings.HasPrefix(ln, "data: ") {
						dataJSON = strings.TrimPrefix(ln, "data: ")
					}
				}
				var decoded map[string]any
				require.NoError(t, json.Unmarshal([]byte(dataJSON), &decoded))
				require.Equal(t, "response.failed", decoded["type"])
				require.Equal(t, "server_error", gjson.Get(dataJSON, "response.error.code").String())
			})
		}
	})
}

func TestOpenAIEventErrorOmittedTypeClassificationAndSanitization(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Non-hint message: classification must rely strictly on event: error + root code.
	slowDownOmittedType := []byte(`{"code":"slow_down","message":"Please try again later","headers":{"retry-after":"357"},"misalignment":{"score":9}}`)
	overloadedOmittedType := []byte(`{"code":"server_is_overloaded","message":"Please try again later","headers":{"retry-after":"400"}}`)
	rateLimitOmittedType := []byte(`{"code":"rate_limit_exceeded","message":"Quota exhausted","headers":{"retry-after":"60"}}`)

	t.Run("event_type_aware_helpers", func(t *testing.T) {
		require.True(t, isOpenAITopLevelErrorPayloadWithType(slowDownOmittedType, "error"))
		require.False(t, isOpenAITopLevelErrorPayload(slowDownOmittedType))
		require.Equal(t, "slow_down", openAIStreamFailedEventErrorCodeWithType(slowDownOmittedType, "error"))
		require.Equal(t, "server_is_overloaded", openAIStreamFailedEventErrorCodeWithType(overloadedOmittedType, "error"))
		require.True(t, isOpenAIUpstreamCapacityShedEventWithType(slowDownOmittedType, "error"))
		require.True(t, isOpenAIUpstreamCapacityShedEventWithType(overloadedOmittedType, "error"))
		require.False(t, isOpenAIUpstreamCapacityShedEventWithType(rateLimitOmittedType, "error"))
		require.True(t, openAIStreamErrorEventShouldFailoverWithType(slowDownOmittedType, "error", "Please try again later"))
		require.True(t, openAIStreamErrorEventShouldFailoverWithType(overloadedOmittedType, "error", "Please try again later"))

		require.Equal(t, "server_error", extractCleanedChatStreamErrorCode(slowDownOmittedType, "error", true, "Please try again later", "upstream_error"))
		require.Equal(t, "rate_limit_exceeded", extractCleanedChatStreamErrorCode(rateLimitOmittedType, "error", true, "Quota exhausted", "upstream_error"))

		cleanedWS := sanitizeOpenAIErrorOrFailedEventForWSClient(slowDownOmittedType, "error")
		require.Equal(t, "server_error", gjson.GetBytes(cleanedWS, "code").String())
		require.False(t, gjson.GetBytes(cleanedWS, "headers").Exists())
		require.False(t, gjson.GetBytes(cleanedWS, "misalignment").Exists())

		sseSlow := buildOpenAIResponseFailedSSEWithType("resp_slow", "gpt-5.1", 1700000001, slowDownOmittedType, "error", "")
		slowData := strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(sseSlow, "\n\n"), "event: response.failed\ndata: "))
		require.Equal(t, "server_error", gjson.Get(slowData, "response.error.code").String())
		require.NotRegexp(t, upstreamRetryAfterPattern, sseSlow)

		sseRL := buildOpenAIResponseFailedSSEWithType("resp_rl", "gpt-5.1", 1700000001, rateLimitOmittedType, "error", "")
		rlData := strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(sseRL, "\n\n"), "event: response.failed\ndata: "))
		require.Equal(t, "rate_limit_exceeded", gjson.Get(rlData, "response.error.code").String())
	})

	for _, passthrough := range []bool{false, true} {
		mode := "native"
		if passthrough {
			mode = "passthrough"
		}
		t.Run(mode+"_pre_output_failover_and_post_output_rewrite", func(t *testing.T) {
			// 1. Pre-output event: error omitting "type" must trigger failover with 503.
			preOutputSSE := strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","response":{"id":"resp_pre","status":"in_progress"}}`,
				``,
				`event: error`,
				`data: ` + string(slowDownOmittedType),
				``,
				``,
			}, "\n")
			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(preOutputSSE)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hi"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			acc := &Account{ID: 95, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "tok"}}
			if passthrough {
				acc.Extra = map[string]any{"openai_passthrough": true}
			}
			_, err := svc.Forward(context.Background(), c, acc, reqBody)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
			require.False(t, failoverErr.RetryableOnSameAccount, "357s exceeds the same-account budget")
			require.Equal(t, 357*time.Second, failoverErr.UpstreamRetryAfter)
			require.True(t, failoverErr.ShouldRetryNextAccount())

			// 2. Post-output Codex bare error + EOF rate_limit_exceeded synthesis preserves code; slow_down rewrites to server_error.
			for _, tc := range []struct {
				name     string
				rawError []byte
				wantCode string
			}{
				{name: "slow_down_rewritten", rawError: slowDownOmittedType, wantCode: "server_error"},
				{name: "rate_limit_preserved", rawError: rateLimitOmittedType, wantCode: "rate_limit_exceeded"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					postOutputSSE := strings.Join([]string{
						`event: response.created`,
						`data: {"type":"response.created","response":{"id":"resp_post","status":"in_progress"}}`,
						``,
						`event: response.output_text.delta`,
						`data: {"type":"response.output_text.delta","delta":"partial"}`,
						``,
						`event: error`,
						`data: ` + string(tc.rawError),
						``,
						``,
					}, "\n")
					upstream2 := &overloadFixHTTPUpstream{
						fn: func(_ *http.Request, _ int64) (*http.Response, error) {
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       io.NopCloser(strings.NewReader(postOutputSSE)),
							}, nil
						},
					}
					svc2 := newOverloadFixTestService(upstream2, 0)
					rec2 := httptest.NewRecorder()
					c2 := newOverloadFixResponsesContext(t, rec2, reqBody)
					_, err2 := svc2.Forward(context.Background(), c2, acc, reqBody)
					require.Error(t, err2)
					wire := rec2.Body.String()
					require.Contains(t, wire, "event: response.failed\ndata: ")
					require.NotContains(t, wire, "slow_down")
					require.NotRegexp(t, upstreamRetryAfterPattern, wire)
					require.NotContains(t, wire, "misalignment")
					var failedData string
					for _, ln := range strings.Split(strings.TrimSpace(wire), "\n") {
						if strings.HasPrefix(ln, "data: ") && strings.Contains(ln, "response.failed") {
							failedData = strings.TrimPrefix(ln, "data: ")
						}
					}
					require.NotEmpty(t, failedData)
					require.Equal(t, tc.wantCode, gjson.Get(failedData, "response.error.code").String())
				})
			}
		})
	}
}

func TestOpenAIPreOutputPriorFramesPlusOversizedAndCumulativeOverflow(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, passthrough := range []bool{false, true} {
		mode := "native"
		if passthrough {
			mode = "passthrough"
		}
		t.Run(mode+"/prior_complete_frame_plus_9mib_single_event_rejects_with_zero_leaked_bytes", func(t *testing.T) {
			chunk := strings.Repeat("a", 512*1024)
			var stream strings.Builder
			stream.WriteString("event: response.metadata\n")
			stream.WriteString("data: {\"type\":\"response.metadata\",\"ok\":true}\n\n")
			stream.WriteString("event: response.metadata\n")
			for i := 0; i < 18; i++ {
				stream.WriteString(fmt.Sprintf("data: {\"type\":\"response.metadata\",\"chunk\":%d,\"pad\":\"%s\"}\n", i, chunk))
			}
			stream.WriteString("\n")
			payload := stream.String()

			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(payload)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			// Default MaxLineSize (10 MiB) + SSEEventMaxBytes=0 exceeds 8 MiB stage budget;
			// single-event cap MUST still reject without flushing prior frame or event fragment.
			svc.cfg.Gateway.MaxLineSize = 10 * 1024 * 1024
			svc.cfg.Gateway.SSEEventMaxBytes = 0

			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			acc := &Account{ID: 74, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "tok"}}
			if passthrough {
				acc.Extra = map[string]any{"openai_passthrough": true}
			}

			_, err := svc.Forward(context.Background(), c, acc, reqBody)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.True(t, failoverErr.SafeToFailoverAfterWrite)
			require.Empty(t, rec.Body.String(), "zero bytes may be flushed to wire when second event exceeds 8 MiB single-event limit")
		})

		t.Run(mode+"/prior_7_5mib_plus_valid_1mib_overflows_stage_safely_in_order", func(t *testing.T) {
			pad75 := strings.Repeat("m", 7*1024*1024+512*1024)
			pad10 := strings.Repeat("n", 1024*1024)
			var stream strings.Builder
			stream.WriteString("event: response.metadata\n")
			stream.WriteString(fmt.Sprintf("data: {\"type\":\"response.metadata\",\"tag\":\"first\",\"pad\":\"%s\"}\n\n", pad75))
			stream.WriteString("event: response.metadata\n")
			stream.WriteString(fmt.Sprintf("data: {\"type\":\"response.metadata\",\"tag\":\"second\",\"pad\":\"%s\"}\n\n", pad10))
			stream.WriteString("event: response.output_text.delta\n")
			stream.WriteString("data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok-after-stage\"}\n\n")
			stream.WriteString("event: response.completed\n")
			stream.WriteString("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_order\",\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
			rawStream := stream.String()

			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(rawStream)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			svc.cfg.Gateway.MaxLineSize = 10 * 1024 * 1024
			svc.cfg.Gateway.SSEEventMaxBytes = 0

			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			acc := &Account{ID: 75, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "tok"}}
			if passthrough {
				acc.Extra = map[string]any{"openai_passthrough": true}
			}

			res, err := svc.Forward(context.Background(), c, acc, reqBody)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, 5, res.Usage.InputTokens)

			wire := rec.Body.String()
			p1 := strings.Index(wire, `"tag":"first"`)
			p2 := strings.Index(wire, `"tag":"second"`)
			p3 := strings.Index(wire, `"delta":"ok-after-stage"`)
			p4 := strings.Index(wire, `"type":"response.completed"`)
			require.GreaterOrEqual(t, p1, 0)
			require.Greater(t, p2, p1)
			require.Greater(t, p3, p2)
			require.Greater(t, p4, p3)
			require.Equal(t, 1, strings.Count(wire, `"tag":"first"`))
			require.Equal(t, 1, strings.Count(wire, `"tag":"second"`))
		})
	}

	t.Run("compact_stage_buffer_in_place_shift_avoids_copy_doubling", func(t *testing.T) {
		buf := openAICompactStageBuffer{maxBytes: openAIFirstOutputStageMaxBytes}
		buf.appendLine("event: response.metadata")
		buf.appendLine(`data: {"type":"response.metadata","tag":"completed"}`)
		buf.appendLine("")
		buf.markEventComplete()
		buf.appendLine("event: response.metadata")
		buf.appendLine(`data: {"type":"response.metadata","tag":"tail"}`)
		capBefore := cap(buf.data)
		wantTail := string(buf.currentEventBytes())
		buf.shiftCurrentEventToFront()
		require.Equal(t, wantTail, string(buf.currentEventBytes()))
		require.Empty(t, buf.completedBytes())
		require.Equal(t, capBefore, cap(buf.data))
		buf.release()
	})
}

func TestOpenAIKeepaliveStopCommitAtomicityRace(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, isChat := range []bool{false, true} {
		name := "responses"
		if isChat {
			name = "chat"
		}
		t.Run(name, func(t *testing.T) {
			sawKeepaliveCommitted := 0
			sawJSONFallback := 0
			for iter := 0; iter < 80; iter++ {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				path := "/v1/responses"
				if isChat {
					path = "/v1/chat/completions"
				}
				c.Request = httptest.NewRequest(http.MethodPost, path, nil)

				stop := startOpenAISSEKeepalive(c, time.Millisecond)
				var wg sync.WaitGroup
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					switch i % 4 {
					case 0:
						// Race before/at first beat.
						time.Sleep(100 * time.Microsecond)
					case 1, 2:
						// Tightly collide with 1ms first beat timer.
						time.Sleep(time.Duration(850+(i%5)*75) * time.Microsecond)
					case 3:
						// After first beat commits SSE 200.
						time.Sleep(3 * time.Millisecond)
					}
					writeOpenAIErrorResponseAware(c, http.StatusBadRequest, "invalid_request_error", "bad_input", "", "bad input")
				}(iter)
				wg.Wait()
				stop()

				body := rec.Body.String()
				if strings.HasPrefix(body, ":") {
					sawKeepaliveCommitted++
					require.Equal(t, http.StatusOK, rec.Code)
					require.Contains(t, strings.ToLower(rec.Header().Get("Content-Type")), "text/event-stream")
					if isChat {
						require.Equal(t, 1, strings.Count(body, "data: [DONE]"), "body=%q", body)
						require.NotContains(t, body, "\n{", "raw JSON appended to committed SSE: %q", body)
					} else {
						require.Equal(t, 1, strings.Count(body, "event: response.failed"), "body=%q", body)
						require.NotContains(t, body, "\n{", "raw JSON appended to committed SSE: %q", body)
					}
					sc := bufio.NewScanner(strings.NewReader(body))
					for sc.Scan() {
						ln := sc.Text()
						if ln == "" || strings.HasPrefix(ln, ":") || strings.HasPrefix(ln, "event:") || strings.HasPrefix(ln, "data:") {
							continue
						}
						t.Fatalf("invalid non-SSE line in keepalive-committed response: %q (full=%q)", ln, body)
					}
				} else {
					sawJSONFallback++
					require.Equal(t, http.StatusBadRequest, rec.Code)
					var decoded map[string]any
					require.NoError(t, json.Unmarshal([]byte(body), &decoded), "expected clean JSON when keepalive did not commit: %q", body)
					require.NotContains(t, body, "response.failed")
					require.NotContains(t, body, "data: [DONE]")
				}
			}
			require.Greater(t, sawKeepaliveCommitted, 0, "expected keepalive-committed branch to execute under race test")
			require.Greater(t, sawJSONFallback, 0, "expected pre-commit JSON branch to execute under race test")
		})
	}
}

func TestWriteResponsesError_PostKeepaliveUsesProtocolSSE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, endpoint := range []string{"responses", "chat_completions"} {
		t.Run(endpoint, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			path := "/v1/responses"
			if endpoint == "chat_completions" {
				path = "/v1/chat/completions"
			}
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)

			c.Writer.Header().Set("Content-Type", "text/event-stream")
			c.Writer.WriteHeader(http.StatusOK)
			n, _ := c.Writer.Write([]byte(": keepalive\n\n"))
			recordOpenAIStreamKeepaliveBytes(c, n)
			MarkOpenAISSECommitted(c)

			writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "bridge rejected request")
			writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "duplicate must be suppressed")

			body := rec.Body.String()
			require.NotContains(t, body, `"error":{"code":"invalid_request_error","message":"bridge rejected request"}\n`)
			require.NotContains(t, body, "duplicate must be suppressed")
			if endpoint == "chat_completions" {
				require.Equal(t, 1, strings.Count(body, "data: [DONE]"))
				require.Contains(t, body, "bridge rejected request")
			} else {
				require.Equal(t, 1, strings.Count(body, "event: response.failed"))
				require.Contains(t, body, "bridge rejected request")
			}
		})
	}
}

type strictExclusiveResponseWriter struct {
	*httptest.ResponseRecorder
	activeWriters atomic.Int32
	overlapSeen   atomic.Bool
	nonSyncBuf    bytes.Buffer
}

func (w *strictExclusiveResponseWriter) Header() http.Header {
	return w.ResponseRecorder.Header()
}

func (w *strictExclusiveResponseWriter) WriteHeader(code int) {
	if w.activeWriters.Add(1) != 1 {
		w.overlapSeen.Store(true)
	}
	defer w.activeWriters.Add(-1)
	w.ResponseRecorder.WriteHeader(code)
}

func (w *strictExclusiveResponseWriter) Write(p []byte) (int, error) {
	if w.activeWriters.Add(1) != 1 {
		w.overlapSeen.Store(true)
	}
	defer w.activeWriters.Add(-1)
	_, _ = w.nonSyncBuf.Write(p)
	return w.ResponseRecorder.Write(p)
}

func (w *strictExclusiveResponseWriter) Flush() {
	if w.activeWriters.Add(1) != 1 {
		w.overlapSeen.Store(true)
	}
	defer w.activeWriters.Add(-1)
	w.ResponseRecorder.Flush()
}

func (w *strictExclusiveResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *strictExclusiveResponseWriter) Written() bool {
	return w.ResponseRecorder.Code != 0 || w.ResponseRecorder.Body.Len() > 0
}

func (w *strictExclusiveResponseWriter) Size() int {
	return w.ResponseRecorder.Body.Len()
}

func (w *strictExclusiveResponseWriter) Status() int {
	if w.ResponseRecorder.Code == 0 {
		return http.StatusOK
	}
	return w.ResponseRecorder.Code
}

func (w *strictExclusiveResponseWriter) Hijack() (any, any, error) {
	return nil, nil, fmt.Errorf("not supported")
}

func (w *strictExclusiveResponseWriter) CloseNotify() <-chan bool {
	return nil
}

func (w *strictExclusiveResponseWriter) Pusher() http.Pusher {
	return nil
}

func TestOpenAIPassthroughEOFSynthesisStopsKeepaliveBeforeWriteRace(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pipeR, pipeW := io.Pipe()
	go func() {
		defer func() { _ = pipeW.Close() }()
		_, _ = io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_eof_ka\"}}\n\n")
		// Wait past the 1s keepalive interval so startOpenAISSEKeepalive actively beats on w.
		time.Sleep(1150 * time.Millisecond)
		// Emit non-retryable bare error then close immediately to trigger ensureResponseFailedTerminal at EOF.
		_, _ = io.WriteString(pipeW, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"invalid_prompt\",\"message\":\"Prompt violates policy\"}}\n\n")
	}()

	rec := httptest.NewRecorder()
	ew := &strictExclusiveResponseWriter{ResponseRecorder: rec}
	// Replace gin's ResponseWriter with strictExclusiveResponseWriter to verify mutual exclusion under -race.
	c, _ := gin.CreateTestContext(rec)
	c.Writer = &exclusiveGinResponseWriter{
		ResponseWriter: c.Writer,
		strict:         ew,
	}
	reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.1")

	svc := newOverloadFixTestService(nil, 1)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pipeR,
	}
	account := &Account{
		ID:          88,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Extra:       map[string]any{"openai_passthrough": true},
	}

	_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-5.1", "gpt-5.1")
	require.EqualError(t, err, "upstream response failed: Prompt violates policy")
	require.False(t, ew.overlapSeen.Load(), "keepalive goroutine overlapped with EOF synthesis writes")

	out := ew.nonSyncBuf.String()
	require.True(t, strings.HasPrefix(out, ": keepalive\n\n"), "expected keepalive before staged frames: %q", out)
	require.Contains(t, out, "event: response.failed\n")
	require.Contains(t, out, "Prompt violates policy")
	require.Equal(t, 1, strings.Count(out, "event: response.failed\n"))
}

type exclusiveGinResponseWriter struct {
	gin.ResponseWriter
	strict *strictExclusiveResponseWriter
}

func (w *exclusiveGinResponseWriter) Header() http.Header {
	return w.strict.Header()
}

func (w *exclusiveGinResponseWriter) WriteHeader(code int) {
	w.strict.WriteHeader(code)
}

func (w *exclusiveGinResponseWriter) Write(data []byte) (int, error) {
	return w.strict.Write(data)
}

func (w *exclusiveGinResponseWriter) WriteString(s string) (int, error) {
	return w.strict.Write([]byte(s))
}

func (w *exclusiveGinResponseWriter) Flush() {
	w.strict.Flush()
}

func (w *exclusiveGinResponseWriter) Written() bool {
	return w.strict.Written()
}

func (w *exclusiveGinResponseWriter) Size() int {
	return w.strict.Size()
}

func (w *exclusiveGinResponseWriter) Status() int {
	return w.strict.Status()
}
