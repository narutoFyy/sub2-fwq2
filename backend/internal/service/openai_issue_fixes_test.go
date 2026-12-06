//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIResponsesEmptyShellReasoningCompletedFlushesInOrder(t *testing.T) {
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
		`data: {"type":"response.completed","response":{"id":"resp_empty_reason","status":"completed","output":[{"id":"rs_1","type":"reasoning","encrypted_content":"enc_only","summary":[]}],"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}`,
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
		require.LessOrEqual(t, buf.cap(), openAIFirstOutputStageMaxBytes)
		buf.release()
		require.Equal(t, 0, buf.cap())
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
				require.NotContains(t, out, "357")
				require.Equal(t, int64(15), gjson.Get(out, "usage.input_tokens").Int())
				require.Equal(t, int64(2), gjson.Get(out, "usage.output_tokens").Int())
			})
		}
	})

	t.Run("passthrough_non_streaming_json_and_compact_bridge", func(t *testing.T) {
		for _, tc := range []struct {
			inCode        string
			wantCode      string
			compactBridge bool
		}{
			{inCode: "server_is_overloaded", wantCode: "server_error", compactBridge: false},
			{inCode: "slow_down", wantCode: "server_error", compactBridge: true},
			{inCode: "rate_limit_exceeded", wantCode: "rate_limit_exceeded", compactBridge: false},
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
				require.NotContains(t, out, "357")
				require.NotContains(t, out, "headers")
				require.NotContains(t, out, "misalignment")
				if tc.compactBridge {
					require.Contains(t, out, `"code":"`+tc.wantCode+`"`)
					require.Contains(t, out, `"input_tokens":15`)
				} else {
					require.Equal(t, tc.wantCode, gjson.Get(out, "error.code").String())
					require.False(t, gjson.Get(out, "error.headers").Exists())
					require.Equal(t, int64(15), gjson.Get(out, "usage.input_tokens").Int())
				}
			})
		}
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
				require.NotContains(t, out, "357")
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
		require.NotContains(t, sse, "357")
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
		require.NotContains(t, out, "357")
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
				require.NotContains(t, out, "357")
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
