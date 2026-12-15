//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Match the upstream Retry-After field or its standalone fixture value.
// Random response IDs and timestamps can also contain the digits 357.
const upstreamRetryAfterPattern = `(?i)retry-after|\b357\b`

type overloadFixHTTPUpstream struct {
	HTTPUpstream
	mu  sync.Mutex
	fn  func(req *http.Request, accountID int64) (*http.Response, error)
	ids []int64
}

func (u *overloadFixHTTPUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.ids = append(u.ids, accountID)
	fn := u.fn
	u.mu.Unlock()
	return fn(req, accountID)
}

type overloadFixFlushRecorder struct {
	*httptest.ResponseRecorder
	mu      sync.Mutex
	flushes []int
	notify  chan int
}

func newOverloadFixFlushRecorder() *overloadFixFlushRecorder {
	return &overloadFixFlushRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		notify:           make(chan int, 32),
	}
}

func (r *overloadFixFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.mu.Lock()
	n := r.Body.Len()
	r.flushes = append(r.flushes, n)
	r.mu.Unlock()
	select {
	case r.notify <- n:
	default:
	}
}

func newOverloadFixTestService(upstream HTTPUpstream, keepaliveSec int) *OpenAIGatewayService {
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{
			MaxLineSize:             defaultMaxLineSize,
			StreamKeepaliveInterval: keepaliveSec,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{Enabled: false},
		},
	}
	return &OpenAIGatewayService{
		cfg:           cfg,
		httpUpstream:  upstream,
		toolCorrector: NewCodexToolCorrector(),
	}
}

func newOverloadFixResponsesContext(t *testing.T, rec http.ResponseWriter, body []byte) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.1")
	return c
}

func TestSanitizeOpenAIResponseFailedEventForClient_StripsHeadersAndPreservesNonCapacityCodes(t *testing.T) {
	t.Run("capacity_shed_response_failed_strips_nested_and_top_level_headers", func(t *testing.T) {
		payload := []byte(`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later.","headers":{"retry-after":"357","x-upstream":"secret"}}},"error":{"code":"server_is_overloaded","headers":{"retry-after":"357"}}}`)
		sanitized, changed := sanitizeOpenAIResponseFailedEventForClient(payload, "response.failed", true)
		require.True(t, changed)
		require.Equal(t, "server_error", gjson.GetBytes(sanitized, "response.error.code").String())
		require.Equal(t, "server_error", gjson.GetBytes(sanitized, "error.code").String())
		require.False(t, gjson.GetBytes(sanitized, "response.error.headers").Exists())
		require.False(t, gjson.GetBytes(sanitized, "error.headers").Exists())
		require.NotRegexp(t, upstreamRetryAfterPattern, string(sanitized))
		require.NotContains(t, string(sanitized), "retry-after")
	})

	t.Run("slow_down_error_event_strips_headers", func(t *testing.T) {
		payload := []byte(`{"type":"error","error":{"type":"server_error","code":"slow_down","message":"Slow down","headers":{"retry-after":"180"}}}`)
		sanitized, changed := sanitizeOpenAIResponseFailedEventForClient(payload, "error", true)
		require.True(t, changed)
		require.Equal(t, "server_error", gjson.GetBytes(sanitized, "error.code").String())
		require.False(t, gjson.GetBytes(sanitized, "error.headers").Exists())
		require.NotContains(t, string(sanitized), "180")
	})

	t.Run("rate_limit_exceeded_preserves_code_but_strips_headers", func(t *testing.T) {
		payload := []byte(`{"type":"response.failed","response":{"id":"resp_rl","status":"failed","error":{"code":"rate_limit_exceeded","message":"Rate limit reached","headers":{"retry-after":"357"}}},"error":{"headers":{"retry-after":"357"}}}`)
		sanitized, changed := sanitizeOpenAIResponseFailedEventForClient(payload, "response.failed", true)
		require.True(t, changed)
		require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(sanitized, "response.error.code").String())
		require.False(t, gjson.GetBytes(sanitized, "response.error.headers").Exists())
		require.False(t, gjson.GetBytes(sanitized, "error.headers").Exists())
		require.NotRegexp(t, upstreamRetryAfterPattern, string(sanitized))
	})
}

func TestBuildOpenAIResponseFailedSSE_SanitizesCapacityCodeAndOmitsHeaders(t *testing.T) {
	t.Run("capacity_shed_rewritten_to_server_error_without_headers", func(t *testing.T) {
		source := []byte(`{"error":{"code":"server_is_overloaded","type":"server_error","message":"Please try again later.","headers":{"retry-after":"357"}}}`)
		sse := buildOpenAIResponseFailedSSE("resp_eof", "gpt-5.1", 1700000000, source, "")
		dataLine := strings.TrimPrefix(strings.Split(strings.TrimSpace(sse), "\n")[1], "data: ")
		require.Equal(t, "server_error", gjson.Get(dataLine, "response.error.code").String())
		require.False(t, gjson.Get(dataLine, "response.error.headers").Exists())
		require.NotRegexp(t, upstreamRetryAfterPattern, sse)
		require.NotContains(t, sse, "retry-after")
	})

	t.Run("overload_message_without_code_rewritten_to_server_error", func(t *testing.T) {
		source := []byte(`{"error":{"type":"overloaded_error","message":"Our servers are currently overloaded","headers":{"retry-after":"99"}}}`)
		sse := buildOpenAIResponseFailedSSE("resp_msg", "gpt-5.1", 1700000000, source, "")
		dataLine := strings.TrimPrefix(strings.Split(strings.TrimSpace(sse), "\n")[1], "data: ")
		require.Equal(t, "server_error", gjson.Get(dataLine, "response.error.code").String())
		require.False(t, gjson.Get(dataLine, "response.error.headers").Exists())
	})

	t.Run("rate_limit_exceeded_preserved_without_headers", func(t *testing.T) {
		source := []byte(`{"error":{"code":"rate_limit_exceeded","type":"rate_limit_error","message":"limit hit","headers":{"retry-after":"357"}}}`)
		sse := buildOpenAIResponseFailedSSE("resp_rl", "gpt-5.1", 1700000000, source, "")
		dataLine := strings.TrimPrefix(strings.Split(strings.TrimSpace(sse), "\n")[1], "data: ")
		require.Equal(t, "rate_limit_exceeded", gjson.Get(dataLine, "response.error.code").String())
		require.False(t, gjson.Get(dataLine, "response.error.headers").Exists())
		require.NotRegexp(t, upstreamRetryAfterPattern, sse)
	})

	t.Run("empty_source_defaults_to_upstream_error", func(t *testing.T) {
		sse := buildOpenAIResponseFailedSSE("resp_empty", "gpt-5.1", 1700000000, nil, "stream closed early")
		dataLine := strings.TrimPrefix(strings.Split(strings.TrimSpace(sse), "\n")[1], "data: ")
		require.Equal(t, "upstream_error", gjson.Get(dataLine, "response.error.code").String())
		require.Equal(t, "stream closed early", gjson.Get(dataLine, "response.error.message").String())
	})
}

func TestSanitizeOpenAIErrorOrFailedEventForWSClient_StripsHeadersAndRewritesCapacity(t *testing.T) {
	failedFrame := buildOpenAIWSHTTPBridgeFailedEvent(
		"resp_ws", "gpt-5.1", 1700000000,
		[]byte(`{"error":{"code":"server_is_overloaded","message":"overloaded","headers":{"retry-after":"357"}}}`),
		"",
	)
	require.Equal(t, "server_error", gjson.GetBytes(failedFrame, "response.error.code").String())
	require.False(t, gjson.GetBytes(failedFrame, "response.error.headers").Exists())
	require.NotRegexp(t, upstreamRetryAfterPattern, string(failedFrame))

	rawErrFrame := []byte(`{"type":"error","error":{"code":"server_is_overloaded","message":"overloaded","headers":{"retry-after":"357"}}}`)
	cleanedErr := sanitizeOpenAIErrorOrFailedEventForWSClient(rawErrFrame, "error")
	require.Equal(t, "server_error", gjson.GetBytes(cleanedErr, "error.code").String())
	require.False(t, gjson.GetBytes(cleanedErr, "error.headers").Exists())
	require.NotRegexp(t, upstreamRetryAfterPattern, string(cleanedErr))

	rlFrame := []byte(`{"type":"response.failed","response":{"id":"resp_rl","status":"failed","error":{"code":"rate_limit_exceeded","headers":{"retry-after":"357"}}}}`)
	cleanedRL := sanitizeOpenAIErrorOrFailedEventForWSClient(rlFrame, "response.failed")
	require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(cleanedRL, "response.error.code").String())
	require.False(t, gjson.GetBytes(cleanedRL, "response.error.headers").Exists())
	require.NotRegexp(t, upstreamRetryAfterPattern, string(cleanedRL))
}

func TestOpenAIStreamPreOutput_EmptyEncryptedReasoningDoneAndWebSearch(t *testing.T) {
	emptyReasoningThenOverloadSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_rs","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"gAAAAABopaque","summary":[]}}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"gAAAAABopaque","summary":[]}}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded.","headers":{"retry-after":"357"}}}`,
		``,
		``,
	}, "\n")

	for _, passthrough := range []bool{false, true} {
		mode := "native"
		if passthrough {
			mode = "passthrough"
		}
		t.Run(mode+"_empty_encrypted_reasoning_and_done_allows_failover", func(t *testing.T) {
			upstream := &overloadFixHTTPUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(emptyReasoningThenOverloadSSE)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			account := &Account{
				ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"access_token": "tok"},
				Extra:       map[string]any{"openai_passthrough": passthrough},
			}

			result, err := svc.Forward(context.Background(), c, account, reqBody)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Nil(t, result)
			require.Empty(t, rec.Body.String(), "empty encrypted reasoning must stay staged and write nothing before failover")
		})
	}

	t.Run("web_search_call_flushes_immediately_without_blocking", func(t *testing.T) {
		pipeR, pipeW := io.Pipe()
		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       pipeR,
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 0)
		rec := newOverloadFixFlushRecorder()
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"search weather"}`)
		c := newOverloadFixResponsesContext(t, rec, reqBody)
		account := &Account{
			ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		doneCh := make(chan error, 1)
		go func() {
			_, err := svc.Forward(context.Background(), c, account, reqBody)
			doneCh <- err
		}()

		_, err := io.WriteString(pipeW, strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_ws","status":"in_progress","output":[]}}`,
			``,
			`event: response.output_item.added`,
			`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"ws_1","type":"web_search_call","status":"in_progress"}}`,
			``,
			``,
		}, "\n"))
		require.NoError(t, err)

		select {
		case <-rec.notify:
		case <-time.After(3 * time.Second):
			t.Fatal("web_search_call was not flushed immediately")
		}
		rec.mu.Lock()
		flushedSoFar := rec.Body.String()
		rec.mu.Unlock()
		require.Contains(t, flushedSoFar, `"web_search_call"`)

		_, err = io.WriteString(pipeW, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ws\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
		require.NoError(t, err)
		require.NoError(t, pipeW.Close())
		require.NoError(t, <-doneCh)
	})

	t.Run("passthrough_pre_output_stage_flushes_at_boundary_and_locks_output", func(t *testing.T) {
		chunk := strings.Repeat("a", 512*1024)
		var largePreOutput strings.Builder
		for i := 0; i < 18; i++ {
			largePreOutput.WriteString(fmt.Sprintf("event: response.metadata\ndata: {\"type\":\"response.metadata\",\"seq\":%d,\"pad\":\"%s\"}\n\n", i, chunk))
		}
		// Once the 8 MiB stage budget is reached at a complete SSE boundary, output
		// is locked so even a late overload error does not trigger pre-output failover.
		largePreOutput.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"final_text\"}\n\n")
		largePreOutput.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_large\",\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")

		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(largePreOutput.String())),
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 0)
		svc.cfg.Gateway.MaxLineSize = 1024 * 1024
		rec := httptest.NewRecorder()
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
		c := newOverloadFixResponsesContext(t, rec, reqBody)
		account := &Account{
			ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		res, err := svc.Forward(context.Background(), c, account, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		body := rec.Body.String()
		lastPos := -1
		for i := 0; i < 18; i++ {
			marker := fmt.Sprintf(`"seq":%d`, i)
			pos := strings.Index(body, marker)
			require.Greater(t, pos, lastPos, "staged event %d missing or out of order", i)
			lastPos = pos
		}
		require.Contains(t, body, `"final_text"`)
		require.Contains(t, body, `"type":"response.completed"`)
	})
}

func TestOpenAIStreamPostOutput_OverloadSuppressesFailoverAndStripsHeaders(t *testing.T) {
	postOutputFailedSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_post","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"visible partial"}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}`,
		``,
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_post","status":"failed","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}}`,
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
						Body:       io.NopCloser(strings.NewReader(postOutputFailedSSE)),
					}, nil
				},
			}
			svc := newOverloadFixTestService(upstream, 0)
			rec := httptest.NewRecorder()
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c := newOverloadFixResponsesContext(t, rec, reqBody)
			account := &Account{
				ID: 4, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"access_token": "tok"},
				Extra:       map[string]any{"openai_passthrough": passthrough},
			}

			result, err := svc.Forward(context.Background(), c, account, reqBody)
			require.Error(t, err)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err, &failoverErr), "post-output error must not fail over")
			require.Nil(t, result)

			out := rec.Body.String()
			require.Contains(t, out, "visible partial")
			require.Contains(t, out, `"code":"server_error"`)
			require.NotContains(t, out, `"headers"`)
			require.NotContains(t, out, "retry-after")
			require.NotRegexp(t, upstreamRetryAfterPattern, out)
		})
	}
}

func TestForwardAsChatCompletions_SmallBodyZeroTokenKeepaliveOverloadFailoverAndPostOutputSanitization(t *testing.T) {
	smallChatReq := []byte(`{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	require.Less(t, len(smallChatReq), openAISilentRefusalMinRequestBodyBytes)

	t.Run("zero_token_empty_reasoning_before_overload_fails_over_without_role_chunk", func(t *testing.T) {
		sse := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_c1","status":"in_progress"}}`,
			``,
			`event: response.output_item.added`,
			`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"opaque","summary":[]}}`,
			``,
			`event: response.output_item.done`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"opaque","summary":[]}}`,
			``,
			`event: error`,
			`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}`,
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
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(smallChatReq))
		c.Request.Header.Set("Content-Type", "application/json")
		account := &Account{
			ID: 10, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
		}

		result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, smallChatReq, "", "gpt-5.1")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		if result != nil {
			require.Nil(t, result.FirstTokenMs)
		}
		require.Empty(t, rec.Body.String())
	})

	t.Run("keepalive_before_zero_token_overload_keeps_failover_eligible", func(t *testing.T) {
		pipeR, pipeW := io.Pipe()
		upstream := &overloadFixHTTPUpstream{
			fn: func(_ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       pipeR,
				}, nil
			},
		}
		svc := newOverloadFixTestService(upstream, 1)
		rec := newOverloadFixFlushRecorder()
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(smallChatReq))
		c.Request.Header.Set("Content-Type", "application/json")
		account := &Account{
			ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
		}

		baseline := OpenAICompactKeepaliveAdjustedWrittenSize(c)
		type outRes struct {
			res *OpenAIForwardResult
			err error
		}
		ch := make(chan outRes, 1)
		go func() {
			r, err := svc.ForwardAsChatCompletions(context.Background(), c, account, smallChatReq, "", "gpt-5.1")
			ch <- outRes{res: r, err: err}
		}()

		_, err := io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ka\",\"status\":\"in_progress\"}}\n\n")
		require.NoError(t, err)

		// Wait until the 1s keepalive ticker writes ":\n\n" and flushes.
		select {
		case <-rec.notify:
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for chat completions pre-output keepalive flush")
		}

		_, err = io.WriteString(pipeW, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"Overloaded\",\"headers\":{\"retry-after\":\"357\"}}}\n\n")
		require.NoError(t, err)
		require.NoError(t, pipeW.Close())

		out := <-ch
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, out.err, &failoverErr)
		require.Nil(t, out.res)
		require.Equal(t, baseline, OpenAICompactKeepaliveAdjustedWrittenSize(c), "keepalive bytes must be excluded from adjusted writer size")
		require.Equal(t, ":\n\n", rec.Body.String())
	})

	t.Run("mid_stream_overload_after_visible_delta_sanitizes_code_and_ends_done", func(t *testing.T) {
		sse := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_c2","status":"in_progress"}}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"partial text"}`,
			``,
			`event: response.failed`,
			`data: {"type":"response.failed","response":{"id":"resp_c2","status":"failed","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}}`,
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
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(smallChatReq))
		c.Request.Header.Set("Content-Type", "application/json")
		account := &Account{
			ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "tok"},
		}

		result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, smallChatReq, "", "gpt-5.1")
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.NotNil(t, result)
		require.NotNil(t, result.FirstTokenMs)

		body := rec.Body.String()
		require.Contains(t, body, "partial text")
		require.Contains(t, body, `"code":"server_error"`)
		require.Contains(t, body, "data: [DONE]\n\n")
		require.NotRegexp(t, upstreamRetryAfterPattern, body)
		require.NotContains(t, body, `"headers"`)
	})
}
