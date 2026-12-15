//go:build unit

package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// Match the upstream Retry-After field or its standalone fixture value.
// Random response IDs and timestamps can also contain the digits 357.
const upstreamRetryAfterPattern = `(?i)retry-after|\b357\b`

type overloadFixAccountRepo struct {
	openAIImagesFailoverAccountRepo
}

func (r overloadFixAccountRepo) SetError(context.Context, int64, string) error { return nil }
func (r overloadFixAccountRepo) ClearError(context.Context, int64) error       { return nil }
func (r overloadFixAccountRepo) SetRateLimited(context.Context, int64, time.Time) error {
	return nil
}
func (r overloadFixAccountRepo) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	return nil
}
func (r overloadFixAccountRepo) SetOverloaded(context.Context, int64, time.Time) error { return nil }
func (r overloadFixAccountRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	return nil
}
func (r overloadFixAccountRepo) ClearTempUnschedulable(context.Context, int64) error { return nil }
func (r overloadFixAccountRepo) ClearRateLimit(context.Context, int64) error         { return nil }
func (r overloadFixAccountRepo) ClearModelRateLimits(context.Context, int64) error   { return nil }
func (r overloadFixAccountRepo) ClearModelRateLimit(context.Context, int64, string) error {
	return nil
}
func (r overloadFixAccountRepo) UpdateExtra(context.Context, int64, map[string]any) error {
	return nil
}
func (r overloadFixAccountRepo) UpdateLastUsed(context.Context, int64) error { return nil }

func newOpenAIOverloadHandlerFixture(t *testing.T, passthrough bool, keepaliveSec int, upstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	newAccount := func(id int64, priority int) service.Account {
		extra := map[string]any{}
		creds := map[string]any{"access_token": "test-token"}
		accType := service.AccountTypeOAuth
		if passthrough {
			extra["openai_passthrough"] = true
			// Use API-key pool_mode with pool_mode_retry_count=-1 so passthrough tests
			// deterministic cross-account failover without sleeping on 8s same-account retries.
			accType = service.AccountTypeAPIKey
			creds = map[string]any{
				"api_key":               "test-api-key",
				"base_url":              "https://api.example.test/v1",
				"pool_mode":             true,
				"pool_mode_retry_count": -1,
			}
		}
		return service.Account{
			ID: id, Name: "overload-fix-acc", Platform: service.PlatformOpenAI,
			Type: accType, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, Priority: priority,
			Credentials: creds,
			Extra:       extra,
		}
	}
	accounts := []service.Account{newAccount(1, 0), newAccount(2, 1)}
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{
			MaxLineSize:             10 * 1024 * 1024,
			StreamKeepaliveInterval: keepaliveSec,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{Enabled: false},
		},
	}
	gatewayService := service.NewOpenAIGatewayService(
		overloadFixAccountRepo{openAIImagesFailoverAccountRepo{accounts: accounts}}, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	h := NewOpenAIGatewayHandler(
		gatewayService,
		service.NewConcurrencyService(nil),
		billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 2
	return h
}

func newOpenAIOverloadHandlerContext(t *testing.T, path string, body []byte) (*gin.Context, *httptest.ResponseRecorder, *observer.ObservedLogs) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	core, logs := observer.New(zap.DebugLevel)
	reqCtx := logger.IntoContext(t.Context(), zap.New(core))
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)).WithContext(reqCtx)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.1")
	groupID := int64(3136)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID: 101, GroupID: &groupID,
		Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
		User:  &service.User{ID: 100},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100})
	return c, rec, logs
}

type overloadHandlerKeepaliveOrDataWriter struct {
	gin.ResponseWriter
	once   sync.Once
	notify chan struct{}
}

func (w *overloadHandlerKeepaliveOrDataWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if bytes.Contains(p, []byte(":\n\n")) || bytes.Contains(p, []byte(": keepalive\n\n")) {
		w.once.Do(func() { close(w.notify) })
	}
	return n, err
}

func TestOpenAIGatewayHandlerResponses_EmptyEncryptedReasoningAndDoneKeepaliveFailover(t *testing.T) {
	successSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ok_2","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_2","type":"message","role":"assistant","content":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"recovered from account 2"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_ok_2","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"recovered from account 2"}]}],"usage":{"input_tokens":5,"output_tokens":3}}}`,
		``,
		``,
	}, "\n")

	for _, passthrough := range []bool{false, true} {
		name := "native"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			pipeR, pipeW := io.Pipe()
			sseHeader := func() http.Header { return http.Header{"Content-Type": []string{"text/event-stream"}} }
			upstream := &openAIPassthroughKeepaliveUpstream{responses: []*http.Response{
				{StatusCode: http.StatusOK, Header: sseHeader(), Body: pipeR},
				{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(successSSE))},
			}}
			h := newOpenAIOverloadHandlerFixture(t, passthrough, 1, upstream)
			reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
			c, rec, logs := newOpenAIOverloadHandlerContext(t, "/v1/responses", reqBody)
			writer := &overloadHandlerKeepaliveOrDataWriter{ResponseWriter: c.Writer, notify: make(chan struct{})}
			c.Writer = writer
			t.Cleanup(func() {
				if t.Failed() {
					for _, e := range logs.All() {
						t.Logf("LOG %s %v", e.Message, e.ContextMap())
					}
					t.Logf("BODY: %q", rec.Body.String())
				}
			})

			done := make(chan struct{})
			go func() { h.Responses(c); close(done) }()

			_, err := io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\"}}\n\n")
			require.NoError(t, err)

			select {
			case <-writer.notify:
			case <-done:
				t.Fatalf("handler returned before keepalive: calls=%v body=%q", upstream.callIDs(), rec.Body.String())
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for pre-output keepalive")
			}

			_, err = io.WriteString(pipeW, strings.Join([]string{
				`event: response.output_item.added`,
				`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"ciphertext","summary":[]}}`,
				``,
				`event: response.output_item.done`,
				`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"ciphertext","summary":[]}}`,
				``,
				`event: error`,
				`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}`,
				``,
				``,
			}, "\n"))
			require.NoError(t, err)
			require.NoError(t, pipeW.Close())

			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("handler timed out waiting for failover account 2")
			}

			body := rec.Body.String()
			require.Equal(t, []int64{1, 2}, upstream.callIDs())
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, body, "recovered from account 2")
			require.Contains(t, body, "response.completed")
			require.NotContains(t, body, "server_is_overloaded")
			require.NotRegexp(t, upstreamRetryAfterPattern, body)
			require.NotContains(t, body, "response.failed")
		})
	}
}

func TestOpenAIGatewayHandlerResponses_AfterVisibleDeltaStripsRetryAfterHeaders(t *testing.T) {
	postOutputSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_post","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"partial text"}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}`,
		``,
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_post","status":"failed","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}}`,
		``,
		``,
	}, "\n")

	sseHeader := func() http.Header { return http.Header{"Content-Type": []string{"text/event-stream"}} }
	upstream := &openAIPassthroughKeepaliveUpstream{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(postOutputSSE))},
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(""))},
	}}
	h := newOpenAIOverloadHandlerFixture(t, false, 0, upstream)
	reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`)
	c, rec, logs := newOpenAIOverloadHandlerContext(t, "/v1/responses", reqBody)
	t.Cleanup(func() {
		if t.Failed() {
			for _, e := range logs.All() {
				t.Logf("LOG %s %v", e.Message, e.ContextMap())
			}
			t.Logf("BODY: %q", rec.Body.String())
		}
	})
	h.Responses(c)

	body := rec.Body.String()
	require.Equal(t, []int64{1}, upstream.callIDs(), "post-output overload must not switch accounts")
	require.Contains(t, body, "partial text")
	require.Contains(t, body, `"code":"server_error"`)
	require.NotRegexp(t, upstreamRetryAfterPattern, body)
	require.NotContains(t, body, `"headers"`)
}

func TestOpenAIGatewayHandlerChatCompletions_SmallBodyZeroTokenKeepaliveFailover(t *testing.T) {
	pipeR, pipeW := io.Pipe()
	sseHeader := func() http.Header { return http.Header{"Content-Type": []string{"text/event-stream"}} }
	successSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_chat_2","status":"in_progress"}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_2","type":"message","role":"assistant","content":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"chat ok from account 2"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_chat_2","status":"completed","usage":{"input_tokens":4,"output_tokens":3}}}`,
		``,
		``,
	}, "\n")
	upstream := &openAIPassthroughKeepaliveUpstream{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: pipeR},
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(successSSE))},
	}}

	h := newOpenAIOverloadHandlerFixture(t, false, 1, upstream)
	reqBody := []byte(`{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	require.Less(t, len(reqBody), 64*1024)
	c, rec, logs := newOpenAIOverloadHandlerContext(t, "/v1/chat/completions", reqBody)
	writer := &overloadHandlerKeepaliveOrDataWriter{ResponseWriter: c.Writer, notify: make(chan struct{})}
	c.Writer = writer
	t.Cleanup(func() {
		if t.Failed() {
			for _, e := range logs.All() {
				t.Logf("LOG %s %v", e.Message, e.ContextMap())
			}
			t.Logf("BODY: %q", rec.Body.String())
		}
	})

	done := make(chan struct{})
	go func() { h.ChatCompletions(c); close(done) }()

	_, err := io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_chat_1\",\"status\":\"in_progress\"}}\n\n")
	require.NoError(t, err)

	select {
	case <-writer.notify:
	case <-done:
		t.Fatalf("handler returned before keepalive: calls=%v body=%q", upstream.callIDs(), rec.Body.String())
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for chat completions keepalive")
	}

	_, err = io.WriteString(pipeW, strings.Join([]string{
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
	}, "\n"))
	require.NoError(t, err)
	require.NoError(t, pipeW.Close())

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler timed out waiting for account 2 chat completion")
	}

	body := rec.Body.String()
	require.Equal(t, []int64{1, 2}, upstream.callIDs())
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, body, "chat ok from account 2")
	require.Equal(t, 1, strings.Count(body, `"role":"assistant"`))
	require.Contains(t, body, "data: [DONE]\n\n")
	require.NotContains(t, body, "server_is_overloaded")
	require.NotRegexp(t, upstreamRetryAfterPattern, body)
}

func TestOpenAIGatewayHandlerChatCompletions_MidStreamOverloadSanitizesCodeAndEndsDone(t *testing.T) {
	midStreamFailedSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_mid","status":"in_progress"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"partial chat"}`,
		``,
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_mid","status":"failed","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}}`,
		``,
		``,
	}, "\n")
	sseHeader := func() http.Header { return http.Header{"Content-Type": []string{"text/event-stream"}} }
	upstream := &openAIPassthroughKeepaliveUpstream{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(midStreamFailedSSE))},
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(""))},
	}}

	h := newOpenAIOverloadHandlerFixture(t, false, 0, upstream)
	reqBody := []byte(`{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	c, rec, logs := newOpenAIOverloadHandlerContext(t, "/v1/chat/completions", reqBody)
	t.Cleanup(func() {
		if t.Failed() {
			for _, e := range logs.All() {
				t.Logf("LOG %s %v", e.Message, e.ContextMap())
			}
			t.Logf("BODY: %q", rec.Body.String())
		}
	})
	h.ChatCompletions(c)

	body := rec.Body.String()
	require.Equal(t, []int64{1}, upstream.callIDs())
	require.Contains(t, body, "partial chat")
	require.Contains(t, body, `"code":"server_error"`)
	require.Contains(t, body, "data: [DONE]\n\n")
	require.NotRegexp(t, upstreamRetryAfterPattern, body)
	require.NotContains(t, body, `"headers"`)
}

func TestOpenAIGatewayHandlerChatCompletions_KeepaliveExhaustedOverloadIncludesCodeAndDone(t *testing.T) {
	pipeR, pipeW := io.Pipe()
	sseHeader := func() http.Header { return http.Header{"Content-Type": []string{"text/event-stream"}} }
	overloadSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ex_2","status":"in_progress"}}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"code":"server_is_overloaded","message":"Overloaded","headers":{"retry-after":"357"}}}`,
		``,
		``,
	}, "\n")
	upstream := &openAIPassthroughKeepaliveUpstream{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: pipeR},
		{StatusCode: http.StatusOK, Header: sseHeader(), Body: io.NopCloser(strings.NewReader(overloadSSE))},
	}}

	h := newOpenAIOverloadHandlerFixture(t, false, 1, upstream)
	reqBody := []byte(`{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	c, rec, _ := newOpenAIOverloadHandlerContext(t, "/v1/chat/completions", reqBody)
	writer := &overloadHandlerKeepaliveOrDataWriter{ResponseWriter: c.Writer, notify: make(chan struct{})}
	c.Writer = writer

	done := make(chan struct{})
	go func() { h.ChatCompletions(c); close(done) }()

	_, err := io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ex_1\",\"status\":\"in_progress\"}}\n\n")
	require.NoError(t, err)

	select {
	case <-writer.notify:
	case <-done:
		t.Fatalf("handler returned before keepalive: calls=%v body=%q", upstream.callIDs(), rec.Body.String())
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for chat completions keepalive")
	}

	_, err = io.WriteString(pipeW, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"Overloaded\",\"headers\":{\"retry-after\":\"357\"}}}\n\n")
	require.NoError(t, err)
	require.NoError(t, pipeW.Close())

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler timed out waiting for exhausted failover")
	}

	body := rec.Body.String()
	require.Equal(t, []int64{1, 2}, upstream.callIDs())
	require.Contains(t, body, `"code":"server_error"`)
	require.Contains(t, body, "data: [DONE]\n\n")
	require.NotContains(t, body, "server_is_overloaded")
	require.NotRegexp(t, upstreamRetryAfterPattern, body)
}
