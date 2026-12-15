//go:build unit

package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type sseE2EUpstream struct {
	service.HTTPUpstream
	mu    sync.Mutex
	calls []int64
	fn    func(req *http.Request, accountID int64) (*http.Response, error)
}

func (u *sseE2EUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.calls = append(u.calls, accountID)
	fn := u.fn
	u.mu.Unlock()
	return fn(req, accountID)
}

func (u *sseE2EUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *sseE2EUpstream) callIDs() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.calls...)
}

type sseFrame struct {
	Event string
	Data  []string
}

// parseStrictSSEStream parses a raw wire SSE body into frames, failing the test
// immediately if any bare JSON or non-SSE line appears outside SSE syntax
// (`:`, `event:`, `data:`, `id:`, `retry:`, or blank frame separators).
func parseStrictSSEStream(t *testing.T, raw string) []sseFrame {
	t.Helper()
	var frames []sseFrame
	var cur sseFrame
	inFrame := false

	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if inFrame {
				frames = append(frames, cur)
				cur = sseFrame{}
				inFrame = false
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE heartbeat/comment line; valid SSE syntax, does not open a data frame.
			continue
		}
		switch {
		case strings.HasPrefix(line, "event:"):
			cur.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			inFrame = true
		case strings.HasPrefix(line, "data:"):
			cur.Data = append(cur.Data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			inFrame = true
		case strings.HasPrefix(line, "id:"), strings.HasPrefix(line, "retry:"):
			inFrame = true
		default:
			t.Fatalf("invalid raw/non-SSE line in SSE response stream: %q\nfull body:\n%s", line, raw)
		}
	}
	require.NoError(t, scanner.Err())
	if inFrame {
		t.Fatalf("dangling incomplete SSE frame without terminating blank line:\nevent=%q data=%v\nfull body:\n%s", cur.Event, cur.Data, raw)
	}
	return frames
}

func newSSEE2EFixture(
	t *testing.T,
	accounts []service.Account,
	keepaliveSec int,
	upstream service.HTTPUpstream,
	protoMajor int,
) (*httptest.Server, *http.Client) {
	t.Helper()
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

	core, _ := observer.New(zap.WarnLevel)
	router := gin.New()
	attachAuth := func(c *gin.Context) {
		c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), zap.New(core)))
		groupID := int64(3136)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 101, GroupID: &groupID,
			Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
			User:  &service.User{ID: 100},
		})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100})
		c.Next()
	}
	router.POST("/v1/chat/completions", attachAuth, h.ChatCompletions)
	router.POST("/v1/responses", attachAuth, h.Responses)

	srv := httptest.NewUnstartedServer(router)
	if protoMajor == 2 {
		srv.EnableHTTP2 = true
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)

	client := srv.Client()
	client.Timeout = 15 * time.Second
	return srv, client
}

func makeSSEE2EAccounts(passthrough, acc2CodexCLIOnly bool) []service.Account {
	newAccount := func(id int64, priority int, codexOnly bool) service.Account {
		extra := map[string]any{}
		creds := map[string]any{"access_token": "test-token"}
		accType := service.AccountTypeOAuth
		if passthrough && !codexOnly {
			extra["openai_passthrough"] = true
			// Use API-key pool_mode with pool_mode_retry_count=-1 for deterministic
			// cross-account failover without sleeping 8s on same-account retries.
			accType = service.AccountTypeAPIKey
			creds = map[string]any{
				"api_key":               "test-api-key",
				"base_url":              "https://api.example.test/v1",
				"pool_mode":             true,
				"pool_mode_retry_count": -1,
			}
		} else if passthrough && codexOnly {
			extra["openai_passthrough"] = true
		}
		if codexOnly {
			extra["codex_cli_only"] = true
		}
		return service.Account{
			ID: id, Name: "e2e-acc", Platform: service.PlatformOpenAI,
			Type: accType, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, Priority: priority,
			Credentials: creds,
			Extra:       extra,
		}
	}
	return []service.Account{
		newAccount(1, 0, false),
		newAccount(2, 1, acc2CodexCLIOnly),
	}
}

func TestOpenAISSEE2E_KeepaliveCommittedFailoverWireProtocols(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	endpoints := []struct {
		name        string
		path        string
		passthrough bool
		isChat      bool
		reqBody     string
	}{
		{
			name:        "ChatCompletions",
			path:        "/v1/chat/completions",
			passthrough: false,
			isChat:      true,
			reqBody:     `{"model":"gpt-5.1","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:        "ResponsesNative",
			path:        "/v1/responses",
			passthrough: false,
			isChat:      false,
			reqBody:     `{"model":"gpt-5.1","stream":true,"input":"hello"}`,
		},
		{
			name:        "ResponsesPassthrough",
			path:        "/v1/responses",
			passthrough: true,
			isChat:      false,
			reqBody:     `{"model":"gpt-5.1","stream":true,"input":"hello"}`,
		},
	}

	for _, proto := range protocols {
		for _, ep := range endpoints {
			for _, branch := range []string{
				"account2_non_retryable_400",
				"account2_local_policy_block",
				"account2_normal_200_sse",
				"all_accounts_exhausted",
			} {
				name := proto.name + "/" + ep.name + "/" + branch
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					pipeR, pipeW := io.Pipe()
					keepaliveObserved := make(chan struct{})
					var keepaliveOnce sync.Once

					upstream := &sseE2EUpstream{
						fn: func(_ *http.Request, accountID int64) (*http.Response, error) {
							if accountID == 1 {
								go func() {
									_, _ = io.WriteString(pipeW, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_acc1\",\"status\":\"in_progress\"}}\n\n")
									select {
									case <-keepaliveObserved:
									case <-time.After(8 * time.Second):
									}
									// Emit top-level type=="error", code=="slow_down" after keepalive
									// committed HTTP 200 SSE to trigger 0-token failover to account 2.
									_, _ = io.WriteString(pipeW, "event: error\ndata: {\"type\":\"error\",\"code\":\"slow_down\",\"message\":\"Please retry\",\"headers\":{\"retry-after\":\"357\"}}\n\n")
									_ = pipeW.Close()
								}()
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
									Body:       pipeR,
								}, nil
							}
							// Account 2 response depends on branch:
							switch branch {
							case "account2_non_retryable_400":
								body400 := `{"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"bad prompt input from acc2"}}`
								return &http.Response{
									StatusCode: http.StatusBadRequest,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(body400)),
								}, nil
							case "account2_normal_200_sse":
								successSSE := strings.Join([]string{
									`event: response.created`,
									`data: {"type":"response.created","response":{"id":"resp_acc2_ok","status":"in_progress"}}`,
									``,
									`event: response.output_item.added`,
									`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_2","type":"message","role":"assistant","content":[]}}`,
									``,
									`event: response.output_text.delta`,
									`data: {"type":"response.output_text.delta","delta":"hello from acc2"}`,
									``,
									`event: response.completed`,
									`data: {"type":"response.completed","response":{"id":"resp_acc2_ok","status":"completed","usage":{"input_tokens":5,"output_tokens":3}}}`,
									``,
									``,
								}, "\n")
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
									Body:       io.NopCloser(strings.NewReader(successSSE)),
								}, nil
							case "all_accounts_exhausted":
								overloadSSE := strings.Join([]string{
									`event: response.created`,
									`data: {"type":"response.created","response":{"id":"resp_acc2_fail","status":"in_progress"}}`,
									``,
									`event: error`,
									`data: {"type":"error","code":"slow_down","message":"Please retry","headers":{"retry-after":"357"}}`,
									``,
									``,
								}, "\n")
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
									Body:       io.NopCloser(strings.NewReader(overloadSSE)),
								}, nil
							default:
								return nil, io.ErrUnexpectedEOF
							}
						},
					}

					acc2CodexOnly := branch == "account2_local_policy_block"
					srv, client := newSSEE2EFixture(t, makeSSEE2EAccounts(ep.passthrough, acc2CodexOnly), 1, upstream, proto.major)

					req, err := http.NewRequest(http.MethodPost, srv.URL+ep.path, bytes.NewReader([]byte(ep.reqBody)))
					require.NoError(t, err)
					req.Header.Set("Content-Type", "application/json")
					if branch == "account2_local_policy_block" {
						req.Header.Set("User-Agent", "non-codex-client/1.0")
					} else {
						req.Header.Set("User-Agent", "codex_cli_rs/0.1")
					}

					resp, err := client.Do(req)
					require.NoError(t, err)
					defer resp.Body.Close()

					require.Equal(t, proto.major, resp.ProtoMajor, "unexpected HTTP wire protocol version")
					require.Equal(t, http.StatusOK, resp.StatusCode)
					require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

					// Stream body line by line so keepaliveObserved unblocks as soon as
					// the client genuinely receives the keepalive ping over TCP/TLS.
					var rawBuf strings.Builder
					reader := bufio.NewReader(resp.Body)
					for {
						line, readErr := reader.ReadString('\n')
						if line != "" {
							rawBuf.WriteString(line)
							if strings.HasPrefix(line, ":") {
								keepaliveOnce.Do(func() { close(keepaliveObserved) })
							}
						}
						if readErr == io.EOF {
							break
						}
						require.NoError(t, readErr)
					}
					select {
					case <-keepaliveObserved:
					default:
						t.Fatalf("expected live keepalive ping on %s %s before failover; body=%q", proto.name, ep.path, rawBuf.String())
					}

					rawBody := rawBuf.String()
					frames := parseStrictSSEStream(t, rawBody)
					require.NotEmpty(t, frames)

					if branch == "account2_local_policy_block" {
						require.Equal(t, []int64{1}, upstream.callIDs(), "account 2 must be rejected locally without upstream call")
					} else {
						require.Equal(t, []int64{1, 2}, upstream.callIDs())
					}

					switch branch {
					case "account2_normal_200_sse":
						require.Contains(t, rawBody, "hello from acc2")
						require.NotContains(t, rawBody, "slow_down")
						require.NotContains(t, rawBody, "server_is_overloaded")
						require.NotRegexp(t, upstreamRetryAfterPattern, rawBody)
						require.NotContains(t, rawBody, "response.failed")
						if ep.isChat {
							doneCount := 0
							for _, fr := range frames {
								for _, d := range fr.Data {
									if d == "[DONE]" {
										doneCount++
									}
								}
							}
							require.Equal(t, 1, doneCount, "chat success stream must contain exactly one [DONE]; body=%q", rawBody)
							last := frames[len(frames)-1]
							require.Equal(t, []string{"[DONE]"}, last.Data)
						} else {
							completedCount := 0
							for _, fr := range frames {
								if fr.Event == "response.completed" {
									completedCount++
								}
							}
							require.Equal(t, 1, completedCount)
						}

					default:
						// account2_non_retryable_400, account2_local_policy_block, all_accounts_exhausted
						require.NotContains(t, rawBody, "slow_down")
						require.NotContains(t, rawBody, "server_is_overloaded")
						require.NotRegexp(t, upstreamRetryAfterPattern, rawBody)
						if ep.isChat {
							doneCount := 0
							errFrames := 0
							for _, fr := range frames {
								for _, d := range fr.Data {
									if d == "[DONE]" {
										doneCount++
										continue
									}
									if gjson.Valid(d) && gjson.Get(d, "error").Exists() {
										errFrames++
									}
								}
							}
							require.Equal(t, 1, errFrames, "expected exactly 1 Chat SSE error frame; body=%q", rawBody)
							require.Equal(t, 1, doneCount, "expected exactly 1 [DONE] frame (never double [DONE]); body=%q", rawBody)
							last := frames[len(frames)-1]
							require.Equal(t, []string{"[DONE]"}, last.Data)
						} else {
							failedCount := 0
							for _, fr := range frames {
								if fr.Event == "response.failed" {
									failedCount++
									require.Len(t, fr.Data, 1)
									var obj map[string]any
									require.NoError(t, json.Unmarshal([]byte(fr.Data[0]), &obj))
									require.Equal(t, "response.failed", obj["type"])
									require.Equal(t, "failed", gjson.Get(fr.Data[0], "response.status").String())
								}
							}
							require.Equal(t, 1, failedCount, "expected exactly 1 response.failed terminal event; body=%q", rawBody)
							require.Equal(t, "response.failed", frames[len(frames)-1].Event)
						}
					}
				})
			}
		}
	}

	// Control test: before SSE commit (no keepalive sent), account 2 returning
	// HTTP 400 still preserves original HTTP 400 + application/json status/body.
	t.Run("before_sse_commit_keeps_http_400_json", func(t *testing.T) {
		for _, ep := range endpoints[:2] {
			t.Run(ep.name, func(t *testing.T) {
				upstream := &sseE2EUpstream{
					fn: func(_ *http.Request, accountID int64) (*http.Response, error) {
						if accountID == 1 {
							overloadSSE := "event: error\ndata: {\"type\":\"error\",\"code\":\"slow_down\",\"message\":\"Please retry\"}\n\n"
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       io.NopCloser(strings.NewReader(overloadSSE)),
							}, nil
						}
						return &http.Response{
							StatusCode: http.StatusBadRequest,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"pre-commit 400 error"}}`)),
						}, nil
					},
				}
				srv, client := newSSEE2EFixture(t, makeSSEE2EAccounts(ep.passthrough, false), 0, upstream, 1)
				req, err := http.NewRequest(http.MethodPost, srv.URL+ep.path, bytes.NewReader([]byte(ep.reqBody)))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "codex_cli_rs/0.1")

				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, http.StatusBadRequest, resp.StatusCode)
				require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "application/json")
				raw, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				var decoded map[string]any
				require.NoError(t, json.Unmarshal(raw, &decoded))
				require.True(t, gjson.GetBytes(raw, "error").Exists())
			})
		}
	})
}

type crossProtocolFailoverAccountRepo struct {
	overloadFixAccountRepo
}

func (r crossProtocolFailoverAccountRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, _ []string, _ bool) ([]service.Account, error) {
	return append([]service.Account(nil), r.accounts...), nil
}

func newCrossProtocolSSEE2EFixture(
	t *testing.T,
	groupPlatform string,
	accounts []service.Account,
	keepaliveSec int,
	upstream service.HTTPUpstream,
	protoMajor int,
	preCommitKeepalive bool,
) (*httptest.Server, *http.Client) {
	return newCrossProtocolSSEE2EFixtureWithPassthrough(
		t, groupPlatform, accounts, keepaliveSec, upstream, protoMajor, preCommitKeepalive, nil,
	)
}

func newCrossProtocolSSEE2EFixtureWithPassthrough(
	t *testing.T,
	groupPlatform string,
	accounts []service.Account,
	keepaliveSec int,
	upstream service.HTTPUpstream,
	protoMajor int,
	preCommitKeepalive bool,
	errorPassthrough *service.ErrorPassthroughService,
) (*httptest.Server, *http.Client) {
	t.Helper()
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
	repo := crossProtocolFailoverAccountRepo{
		overloadFixAccountRepo: overloadFixAccountRepo{openAIImagesFailoverAccountRepo{accounts: accounts}},
	}
	gatewayService := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	h := NewOpenAIGatewayHandler(
		gatewayService,
		service.NewConcurrencyService(nil),
		billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, errorPassthrough, nil, nil, cfg,
	)
	h.maxAccountSwitches = 2

	core, logs := observer.New(zap.DebugLevel)
	t.Cleanup(func() {
		if t.Failed() {
			for _, entry := range logs.All() {
				t.Logf("LOG [%s] %s %v", entry.Level, entry.Message, entry.ContextMap())
			}
		}
	})
	router := gin.New()
	attachAuth := func(c *gin.Context) {
		c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), zap.New(core)))
		groupID := int64(3136)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 101, GroupID: &groupID,
			Group: &service.Group{ID: groupID, Platform: groupPlatform},
			User:  &service.User{ID: 100},
		})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100})
		if preCommitKeepalive {
			// Drain request body before flushing early HTTP 200 SSE headers so HTTP/1.1
			// and HTTP/2 request body reads stay intact (mirroring concurrency ping
			// which always runs after h.Responses reads the request body).
			rawReqBody, _ := io.ReadAll(c.Request.Body)
			_ = c.Request.Body.Close()
			c.Request.Body = io.NopCloser(bytes.NewReader(rawReqBody))
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			c.Writer.Header().Set("Cache-Control", "no-cache")
			c.Writer.Header().Set("Connection", "keep-alive")
			c.Writer.WriteHeader(http.StatusOK)
			_, _ = c.Writer.Write([]byte(": keepalive\n\n"))
			if fl, ok := c.Writer.(http.Flusher); ok {
				fl.Flush()
			}
			service.MarkOpenAISSECommitted(c)
		}
		c.Next()
	}
	router.POST("/v1/chat/completions", attachAuth, h.ChatCompletions)
	router.POST("/v1/responses", attachAuth, h.Responses)

	srv := httptest.NewUnstartedServer(router)
	if protoMajor == 2 {
		srv.EnableHTTP2 = true
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)

	client := srv.Client()
	client.Timeout = 15 * time.Second
	return srv, client
}

func TestOpenAISSEE2E_CrossProtocolKeepaliveFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	type crossCase struct {
		name               string
		groupPlatform      string
		path               string
		isChat             bool
		preCommitKeepalive bool
		accounts           []service.Account
		reqBody            string
		expectCalls        []int64
		acc2UpstreamBody   string
		acc2UpstreamCode   int
		wantWireSubstr     string
	}

	cases := []crossCase{
		{
			name:          "AnthropicNative_Account2_HTTP400",
			groupPlatform: service.PlatformMiniMax,
			path:          "/v1/responses",
			isChat:        false,
			accounts: []service.Account{
				{
					ID: 1, Name: "e2e-minimax-responses-acc1", Platform: service.PlatformMiniMax,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{
						"api_key":               "cn-key-1",
						"api_protocol":          service.APIProtocolResponses,
						"pool_mode":             true,
						"pool_mode_retry_count": -1,
					},
				},
				{
					ID: 2, Name: "e2e-minimax-anthropic-acc2", Platform: service.PlatformMiniMax,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 1,
					Credentials: map[string]any{
						"api_key":       "cn-key-2",
						"api_protocol":  service.APIProtocolAnthropic,
						"model_mapping": map[string]any{"gpt-5.1": "MiniMax-Text-01"},
					},
				},
			},
			reqBody:          `{"model":"gpt-5.1","stream":true,"input":"hello"}`,
			expectCalls:      []int64{1, 2},
			acc2UpstreamCode: http.StatusBadRequest,
			acc2UpstreamBody: `{"type":"error","error":{"type":"invalid_request_error","message":"anthropic native rejected prompt"}}`,
			wantWireSubstr:   "anthropic native rejected prompt",
		},
		{
			name:          "AnthropicNative_LocalPolicyBlock_Claude55",
			groupPlatform: service.PlatformMiniMax,
			path:          "/v1/responses",
			isChat:        false,
			accounts: []service.Account{
				{
					ID: 1, Name: "e2e-minimax-responses-acc1", Platform: service.PlatformMiniMax,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{
						"api_key":               "cn-key-1",
						"api_protocol":          service.APIProtocolResponses,
						"pool_mode":             true,
						"pool_mode_retry_count": -1,
					},
				},
				{
					ID: 2, Name: "e2e-minimax-anthropic-policy-acc2", Platform: service.PlatformMiniMax,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 1,
					Credentials: map[string]any{
						"api_key":       "cn-key-2",
						"api_protocol":  service.APIProtocolAnthropic,
						"model_mapping": map[string]any{"gpt-5.1": "claude-sonnet-5-5"},
					},
				},
			},
			reqBody:        `{"model":"gpt-5.1","stream":true,"input":"hello","thinking":{"type":"enabled"}}`,
			expectCalls:    []int64{1},
			wantWireSubstr: "claude-sonnet-5-5 requires adaptive thinking",
		},
		{
			name:          "OpenCodeGo_UnsupportedModel_Responses",
			groupPlatform: service.PlatformOpenCodeGo,
			path:          "/v1/responses",
			isChat:        false,
			accounts: []service.Account{
				{
					ID: 1, Name: "e2e-opencode-go-acc1", Platform: service.PlatformOpenCodeGo,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{"api_key": "ocg-key-1", "pool_mode": true, "pool_mode_retry_count": -1},
				},
				{
					ID: 2, Name: "e2e-opencode-go-acc2", Platform: service.PlatformOpenCodeGo,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 1,
					Credentials: map[string]any{
						"api_key":       "ocg-key-2",
						"model_mapping": map[string]any{"gpt-5.6-luna": "gemini-2.5-pro"},
					},
				},
			},
			reqBody:        `{"model":"gpt-5.6-luna","stream":true,"input":"hello"}`,
			expectCalls:    []int64{1},
			wantWireSubstr: "not supported on OpenCode standard gateway",
		},
		{
			name:          "OpenCodeGo_UnsupportedModel_Chat",
			groupPlatform: service.PlatformOpenCodeGo,
			path:          "/v1/chat/completions",
			isChat:        true,
			accounts: []service.Account{
				{
					ID: 1, Name: "e2e-opencode-go-chat-acc1", Platform: service.PlatformOpenCodeGo,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{"api_key": "ocg-key-1", "pool_mode": true, "pool_mode_retry_count": -1},
				},
				{
					ID: 2, Name: "e2e-opencode-go-chat-acc2", Platform: service.PlatformOpenCodeGo,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 1,
					Credentials: map[string]any{
						"api_key":       "ocg-key-2",
						"model_mapping": map[string]any{"gpt-5.6-luna": "gemini-2.5-pro"},
					},
				},
			},
			reqBody:        `{"model":"gpt-5.6-luna","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
			expectCalls:    []int64{1},
			wantWireSubstr: "not supported on OpenCode standard gateway",
		},
		{
			name:               "Grok_InvalidClientTools_PostKeepalive",
			groupPlatform:      service.PlatformGrok,
			path:               "/v1/responses",
			isChat:             false,
			preCommitKeepalive: true,
			accounts: []service.Account{
				{
					ID: 1, Name: "e2e-grok-acc1", Platform: service.PlatformGrok,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{"api_key": "xai-key-1", "access_token": "xai-key-1"},
				},
			},
			reqBody:        `{"model":"grok-4.6","stream":true,"input":"hello","tools":[{"type":"function","name":"dup"},{"type":"custom","name":"dup","format":{"type":"text"}}]}`,
			expectCalls:    nil,
			wantWireSubstr: "conflicts with a function tool",
		},
	}

	for _, proto := range protocols {
		for _, tc := range cases {
			t.Run(proto.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				pipeR, pipeW := io.Pipe()
				keepaliveObserved := make(chan struct{})
				var keepaliveOnce sync.Once

				upstream := &sseE2EUpstream{
					fn: func(_ *http.Request, accountID int64) (*http.Response, error) {
						if accountID == 1 {
							go func() {
								// Wait until keepalive commits HTTP 200 SSE before emitting
								// the pre-output overload error so 0-token failover stays legal
								// across all adapters (even those that don't stage response.created).
								select {
								case <-keepaliveObserved:
								case <-time.After(8 * time.Second):
								}
								_, _ = io.WriteString(pipeW, "event: error\ndata: {\"code\":\"slow_down\",\"message\":\"Please try again later\"}\n\n")
								_ = pipeW.Close()
							}()
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       pipeR,
							}, nil
						}
						if tc.acc2UpstreamCode > 0 {
							return &http.Response{
								StatusCode: tc.acc2UpstreamCode,
								Header:     http.Header{"Content-Type": []string{"application/json"}},
								Body:       io.NopCloser(strings.NewReader(tc.acc2UpstreamBody)),
							}, nil
						}
						return nil, io.ErrUnexpectedEOF
					},
				}

				srv, client := newCrossProtocolSSEE2EFixture(t, tc.groupPlatform, tc.accounts, 1, upstream, proto.major, tc.preCommitKeepalive)
				req, err := http.NewRequest(http.MethodPost, srv.URL+tc.path, bytes.NewReader([]byte(tc.reqBody)))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "codex_cli_rs/0.1")

				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, proto.major, resp.ProtoMajor)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

				var rawBuf strings.Builder
				reader := bufio.NewReader(resp.Body)
				for {
					line, readErr := reader.ReadString('\n')
					if line != "" {
						rawBuf.WriteString(line)
						if strings.HasPrefix(line, ":") {
							keepaliveOnce.Do(func() { close(keepaliveObserved) })
						}
					}
					if readErr == io.EOF {
						break
					}
					require.NoError(t, readErr)
				}
				select {
				case <-keepaliveObserved:
				default:
					t.Fatalf("expected live keepalive ping before cross-protocol error; body=%q", rawBuf.String())
				}

				rawBody := rawBuf.String()
				frames := parseStrictSSEStream(t, rawBody)
				require.NotEmpty(t, frames)
				require.Contains(t, rawBody, tc.wantWireSubstr, "expected Account 2 cross-protocol error message in wire SSE; body=%q", rawBody)
				require.Equal(t, tc.expectCalls, upstream.callIDs())

				if tc.isChat {
					errFrames := 0
					doneCount := 0
					for _, fr := range frames {
						for _, d := range fr.Data {
							if d == "[DONE]" {
								doneCount++
								continue
							}
							if gjson.Valid(d) && gjson.Get(d, "error").Exists() {
								errFrames++
							}
						}
					}
					require.Equal(t, 1, errFrames, "expected single Chat SSE error frame; body=%q", rawBody)
					require.Equal(t, 1, doneCount, "expected single [DONE]; body=%q", rawBody)
					require.Equal(t, []string{"[DONE]"}, frames[len(frames)-1].Data)
				} else {
					failedCount := 0
					for _, fr := range frames {
						if fr.Event == "response.failed" {
							failedCount++
							require.Len(t, fr.Data, 1)
							var obj map[string]any
							require.NoError(t, json.Unmarshal([]byte(fr.Data[0]), &obj))
							require.Equal(t, "response.failed", obj["type"])
							require.Equal(t, "failed", gjson.Get(fr.Data[0], "response.status").String())
						}
					}
					require.Equal(t, 1, failedCount, "expected single response.failed frame; body=%q", rawBody)
					require.Equal(t, "response.failed", frames[len(frames)-1].Event)
				}
			})
		}
	}
}

func TestOpenAISSEE2E_KeepaliveFirstBeatRaceHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, isChat := range []bool{false, true} {
		mode := "responses"
		if isChat {
			mode = "chat"
		}
		t.Run(mode, func(t *testing.T) {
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
				c.Request.Header.Set("User-Agent", "codex_cli_rs/0.1")

				service.MarkOpenAICompactClientStream(c)
				h := &OpenAIGatewayHandler{cfg: &config.Config{}}
				stop := service.StartOpenAICompactSSEKeepalive(c, time.Millisecond)

				var wg sync.WaitGroup
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					switch i % 4 {
					case 0:
						time.Sleep(100 * time.Microsecond)
					case 1, 2:
						time.Sleep(time.Duration(850+(i%5)*75) * time.Microsecond)
					case 3:
						time.Sleep(3 * time.Millisecond)
					}
					h.errorResponse(c, http.StatusBadGateway, "upstream_error", "race test failure")
				}(iter)
				wg.Wait()
				stop()

				rawBody := rec.Body.String()
				if strings.HasPrefix(rawBody, ":") {
					sawKeepaliveCommitted++
					require.Equal(t, http.StatusOK, rec.Code)
					require.Contains(t, strings.ToLower(rec.Header().Get("Content-Type")), "text/event-stream")
					frames := parseStrictSSEStream(t, rawBody)
					require.NotEmpty(t, frames)
					if isChat {
						doneCount := 0
						for _, fr := range frames {
							for _, d := range fr.Data {
								if d == "[DONE]" {
									doneCount++
								}
							}
						}
						require.Equal(t, 1, doneCount, "body=%q", rawBody)
					} else {
						require.Equal(t, "response.failed", frames[len(frames)-1].Event, "body=%q", rawBody)
					}
				} else {
					sawJSONFallback++
					require.Equal(t, http.StatusBadGateway, rec.Code)
					var decoded map[string]any
					require.NoError(t, json.Unmarshal([]byte(rawBody), &decoded), "body=%q", rawBody)
					require.True(t, gjson.Get(rawBody, "error").Exists())
				}
			}
			require.Greater(t, sawKeepaliveCommitted, 0, "expected keepalive-committed branch in handler race test")
			require.Greater(t, sawJSONFallback, 0, "expected pre-commit JSON branch in handler race test")
		})
	}
}

type delayedSlotConcurrencyCache struct {
	*fakeConcurrencyCache
	calls atomic.Int64
}

func (c *delayedSlotConcurrencyCache) AcquireUserSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	// First check fails so ConcurrencyHelper enters waitForSlotWithPingTimeout and
	// emits real SSE ping bytes (:\n\n) before acquiring the user slot.
	return c.calls.Add(1) > 1, nil
}

type profitVetoRefreshSchedulerCache struct {
	*fakeSchedulerCache
	staleTime   time.Time
	refreshTime time.Time
}

func (c *profitVetoRefreshSchedulerCache) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	for _, acc := range c.accounts {
		if acc != nil && acc.ID == id {
			cloned := *acc
			cloned.RateMultiplier = float64Ptr(5.0)
			cloned.UpdatedAt = c.refreshTime
			return &cloned, nil
		}
	}
	return nil, nil
}

func float64Ptr(v float64) *float64 { return &v }

func TestGatewayHandlerResponses_PostKeepaliveErrorsEmitSingleResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	type testCase struct {
		name           string
		rateLimit5h    float64
		enableRateCfg  bool
		profitControl  bool
		accountCount   int
		wantCodeSubstr string
	}
	cases := []testCase{
		{
			name:           "billing_check_failed_after_slot_wait",
			rateLimit5h:    10,
			enableRateCfg:  true,
			accountCount:   1,
			wantCodeSubstr: "billing_service_error",
		},
		{
			name:           "account_select_failed_after_slot_wait",
			accountCount:   0,
			wantCodeSubstr: "server_error",
		},
		{
			name:           "profit_veto_exhausted_after_slot_wait",
			profitControl:  true,
			accountCount:   6,
			wantCodeSubstr: "server_error",
		},
	}

	t0 := time.Now().Add(-time.Minute)
	for _, proto := range protocols {
		for _, tc := range cases {
			t.Run(proto.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				groupID := int64(9410)
				group := &service.Group{
					ID:                   groupID,
					Hydrated:             true,
					Platform:             service.PlatformAnthropic,
					Status:               service.StatusActive,
					RateMultiplier:       1.0,
					ProfitControlEnabled: tc.profitControl,
					ProfitMinMargin:      0.2,
				}
				var accounts []*service.Account
				for i := 1; i <= tc.accountCount; i++ {
					id := int64(9400 + i)
					accounts = append(accounts, &service.Account{
						ID:             id,
						Name:           "e2e-gw-resp-acc",
						Platform:       service.PlatformAnthropic,
						Type:           service.AccountTypeAPIKey,
						Status:         service.StatusActive,
						Schedulable:    true,
						Concurrency:    5,
						RateMultiplier: float64Ptr(0.5),
						UpdatedAt:      t0,
						AccountGroups:  []service.AccountGroup{{AccountID: id, GroupID: groupID}},
					})
				}

				baseCache := &fakeSchedulerCache{accounts: accounts}
				var schedCache service.SchedulerCache = baseCache
				if tc.profitControl {
					schedCache = &profitVetoRefreshSchedulerCache{
						fakeSchedulerCache: baseCache,
						staleTime:          t0,
						refreshTime:        t0.Add(10 * time.Second),
					}
				}
				schedulerSnapshot := service.NewSchedulerSnapshotService(schedCache, nil, nil, nil, nil)
				gatewayService := service.NewGatewayService(
					nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, nil, nil,
					schedulerSnapshot, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				)
				cfg := &config.Config{
					RunMode:                       config.RunModeSimple,
					SimpleModeKeyRateLimitEnabled: tc.enableRateCfg,
				}
				billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
				t.Cleanup(billingCacheService.Stop)

				slotCache := &delayedSlotConcurrencyCache{fakeConcurrencyCache: &fakeConcurrencyCache{}}
				h := &GatewayHandler{
					gatewayService:      gatewayService,
					billingCacheService: billingCacheService,
					concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(slotCache), SSEPingFormatComment, 5*time.Millisecond),
					maxAccountSwitches:  2,
					cfg:                 cfg,
				}

				router := gin.New()
				router.POST("/v1/responses", func(c *gin.Context) {
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
						ID:          9450,
						UserID:      9460,
						GroupID:     &groupID,
						Group:       group,
						RateLimit5h: tc.rateLimit5h,
						Status:      service.StatusActive,
						User:        &service.User{ID: 9460, Concurrency: 10, Balance: 100},
					})
					c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 9460, Concurrency: 10})
					h.Responses(c)
				})

				srv := httptest.NewUnstartedServer(router)
				if proto.major == 2 {
					srv.EnableHTTP2 = true
					srv.StartTLS()
				} else {
					srv.Start()
				}
				t.Cleanup(srv.Close)

				client := srv.Client()
				client.Timeout = 10 * time.Second
				req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/responses", strings.NewReader(`{"model":"claude-sonnet-4-5","stream":true,"input":"hello"}`))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, proto.major, resp.ProtoMajor)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

				rawBytes, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				rawBody := string(rawBytes)
				require.True(t, strings.HasPrefix(rawBody, ":"), "expected real slot-wait SSE ping prefix; body=%q", rawBody)
				require.NotContains(t, rawBody, "\n{", "raw JSON must never be written after SSE 200 commit; body=%q", rawBody)

				frames := parseStrictSSEStream(t, rawBody)
				require.Equal(t, 1, len(frames), "expected exactly one response.failed terminal frame; body=%q", rawBody)
				require.Equal(t, "response.failed", frames[0].Event)
				require.Equal(t, "failed", gjson.Get(frames[0].Data[0], "response.status").String())
				require.Equal(t, tc.wantCodeSubstr, gjson.Get(frames[0].Data[0], "response.error.code").String())
			})
		}
	}
}

func TestOpenAISSEE2E_ChatKeepaliveFailoverExhaustedPreservesRateLimitExceeded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	modes := []struct {
		name        string
		acc1SSE     bool
		acc2SSE     bool
		reqPayload  string
	}{
		{
			name:       "http_429_rate_limit_exceeded",
			reqPayload: `{"model":"gpt-5.4","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:       "stream_error_rate_limit_exceeded",
			acc1SSE:    true,
			acc2SSE:    true,
			reqPayload: `{"model":"gpt-5.4","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
		},
	}

	for _, proto := range protocols {
		for _, mode := range modes {
			t.Run(proto.name+"/"+mode.name, func(t *testing.T) {
				t.Parallel()

				accounts := []service.Account{
					{
						ID: 1, Name: "e2e-chat-rl-acc1", Platform: service.PlatformOpenAI,
						Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
						Concurrency: 1, Priority: 0,
						Credentials: map[string]any{
							"api_key":               "sk-chat-1",
							"base_url":              "https://api.example.test/v1",
							"pool_mode":             true,
							"pool_mode_retry_count": -1,
						},
					},
					{
						ID: 2, Name: "e2e-chat-rl-acc2", Platform: service.PlatformOpenAI,
						Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
						Concurrency: 1, Priority: 1,
						Credentials: map[string]any{
							"api_key":               "sk-chat-2",
							"base_url":              "https://api.example.test/v1",
							"pool_mode":             true,
							"pool_mode_retry_count": -1,
						},
					},
				}

				upstream := &sseE2EUpstream{
					fn: func(_ *http.Request, accountID int64) (*http.Response, error) {
						if accountID == 1 && mode.acc1SSE {
							pipeR1, pipeW1 := io.Pipe()
							go func() {
								defer func() { _ = pipeW1.Close() }()
								time.Sleep(1100 * time.Millisecond)
								_, _ = io.WriteString(pipeW1, strings.Join([]string{
									`event: error`,
									`data: {"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Rate limit exceeded on account 1"}}`,
									``,
									``,
								}, "\n"))
							}()
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       pipeR1,
							}, nil
						}
						if accountID == 1 {
							time.Sleep(1100 * time.Millisecond)
						}
						if accountID == 2 && mode.acc2SSE {
							sseBody := strings.Join([]string{
								`event: error`,
								`data: {"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Rate limit exceeded on account 2"}}`,
								``,
								``,
							}, "\n")
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       io.NopCloser(strings.NewReader(sseBody)),
							}, nil
						}
						return &http.Response{
							StatusCode: http.StatusTooManyRequests,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Rate limit exceeded on account"}}`)),
						}, nil
					},
				}

				srv, client := newCrossProtocolSSEE2EFixture(t, service.PlatformOpenAI, accounts, 1, upstream, proto.major, true)
				req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(mode.reqPayload))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "codex_cli_rs/0.1")

				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, proto.major, resp.ProtoMajor)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

				rawBytes, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				rawBody := string(rawBytes)
				require.True(t, strings.HasPrefix(rawBody, ":"), "expected keepalive prefix; body=%q", rawBody)
				require.Equal(t, []int64{1, 2}, upstream.callIDs())

				frames := parseStrictSSEStream(t, rawBody)
				errFrames := 0
				doneCount := 0
				sawRateLimitCode := false
				for _, fr := range frames {
					for _, d := range fr.Data {
						if d == "[DONE]" {
							doneCount++
							continue
						}
						if gjson.Valid(d) && gjson.Get(d, "error").Exists() {
							errFrames++
							if gjson.Get(d, "error.code").String() == "rate_limit_exceeded" {
								sawRateLimitCode = true
							}
						}
					}
				}
				require.Equal(t, 1, errFrames, "expected single Chat SSE error frame; body=%q", rawBody)
				require.True(t, sawRateLimitCode, "expected preserved error.code=rate_limit_exceeded; body=%q", rawBody)
				require.Equal(t, 1, doneCount, "expected exactly one [DONE]; body=%q", rawBody)
				require.Equal(t, []string{"[DONE]"}, frames[len(frames)-1].Data)
			})
		}
	}
}

type agTokenCacheStub struct {
	token string
}

func (c *agTokenCacheStub) GetAccessToken(context.Context, string) (string, error) {
	return c.token, nil
}
func (c *agTokenCacheStub) SetAccessToken(context.Context, string, string, time.Duration) error {
	return nil
}
func (c *agTokenCacheStub) DeleteAccessToken(context.Context, string) error { return nil }
func (c *agTokenCacheStub) AcquireRefreshLock(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}
func (c *agTokenCacheStub) ReleaseRefreshLock(context.Context, string) error { return nil }

type agE2ESettingRepoStub struct{ service.SettingRepository }

func (agE2ESettingRepoStub) GetValue(context.Context, string) (string, error) {
	return "", service.ErrSettingNotFound
}

func TestGatewayHandlerResponses_AntigravityPostKeepaliveErrorsEmitSingleResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	type testCase struct {
		name           string
		upstreamStatus int
		upstreamBody   string
		localRefusal   bool
		wantCode       string
		wantSubstr     string
	}
	cases := []testCase{
		{
			name:           "upstream_refusal_post_keepalive",
			upstreamStatus: http.StatusBadRequest,
			upstreamBody:   `{"type":"error","error":{"type":"refusal","code":"refusal","stop_reason":"refusal","message":"Claude refusal (cyber)"}}`,
			wantCode:       service.AnthropicRefusalBlockedErrorCode,
			wantSubstr:     "Claude refusal",
		},
		{
			name:           "upstream_http_400_post_keepalive",
			upstreamStatus: http.StatusBadRequest,
			upstreamBody:   `{"error":{"type":"invalid_request_error","message":"Antigravity rejected malformed schema"}}`,
			wantCode:       "upstream_error",
			wantSubstr:     "Upstream request failed",
		},
		{
			name:         "local_refusal_preflight_post_keepalive",
			localRefusal: true,
			wantCode:     service.AnthropicRefusalBlockedErrorCode,
			wantSubstr:   "Local refusal policy blocked",
		},
	}

	for _, proto := range protocols {
		for _, tc := range cases {
			t.Run(proto.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				groupID := int64(9510)
				group := &service.Group{
					ID:       groupID,
					Hydrated: true,
					Platform: service.PlatformAntigravity,
					Status:   service.StatusActive,
				}
				accounts := []*service.Account{
					{
						ID:          9501,
						Name:        "e2e-ag-acc1",
						Platform:    service.PlatformAntigravity,
						Type:        service.AccountTypeOAuth,
						Status:      service.StatusActive,
						Schedulable: true,
						Concurrency: 5,
						Credentials: map[string]any{
							"access_token": "ag-tok-1",
							"project_id":   "proj-9501",
						},
						AccountGroups: []service.AccountGroup{{AccountID: 9501, GroupID: groupID}},
					},
					{
						ID:          9502,
						Name:        "e2e-ag-acc2",
						Platform:    service.PlatformAntigravity,
						Type:        service.AccountTypeOAuth,
						Status:      service.StatusActive,
						Schedulable: true,
						Concurrency: 5,
						Priority:    1,
						Credentials: map[string]any{
							"access_token": "ag-tok-2",
							"project_id":   "proj-9502",
						},
						AccountGroups: []service.AccountGroup{{AccountID: 9502, GroupID: groupID}},
					},
				}

				upstream := &sseE2EUpstream{
					fn: func(_ *http.Request, _ int64) (*http.Response, error) {
						return &http.Response{
							StatusCode: tc.upstreamStatus,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(tc.upstreamBody)),
						}, nil
					},
				}

				schedSnapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: accounts}, nil, nil, nil, nil)
				gatewayService := service.NewGatewayService(
					nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, nil, nil,
					schedSnapshot, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				)
				agTokenProvider := service.NewAntigravityTokenProvider(nil, &agTokenCacheStub{token: "fresh-ag-tok"}, nil)
				cfg := &config.Config{
					RunMode: config.RunModeSimple,
					Security: config.SecurityConfig{
						URLAllowlist: config.URLAllowlistConfig{Enabled: false},
					},
				}
				settingSvc := service.NewSettingService(&agE2ESettingRepoStub{}, cfg)
				agService := service.NewAntigravityGatewayService(
					nil, nil, schedSnapshot, agTokenProvider, nil, upstream, settingSvc, nil,
				)
				billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
				t.Cleanup(billing.Stop)

				slotCache := &delayedSlotConcurrencyCache{fakeConcurrencyCache: &fakeConcurrencyCache{}}
				h := &GatewayHandler{
					gatewayService:            gatewayService,
					antigravityGatewayService: agService,
					billingCacheService:       billing,
					concurrencyHelper:         NewConcurrencyHelper(service.NewConcurrencyService(slotCache), SSEPingFormatComment, 5*time.Millisecond),
					maxAccountSwitches:        2,
					cfg:                       cfg,
				}

				router := gin.New()
				router.POST("/v1/responses", func(c *gin.Context) {
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
						ID:      9550,
						UserID:  9560,
						GroupID: &groupID,
						Group:   group,
						Status:  service.StatusActive,
						User:    &service.User{ID: 9560, Concurrency: 10, Balance: 100},
					})
					c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 9560, Concurrency: 10})
					if tc.localRefusal {
						// Mirror post-wait SSE heartbeat committed before local refusal check in ForwardAsResponses.
						rawBody, _ := io.ReadAll(c.Request.Body)
						_ = c.Request.Body.Close()
						c.Request.Body = io.NopCloser(bytes.NewReader(rawBody))
						c.Writer.Header().Set("Content-Type", "text/event-stream")
						c.Writer.WriteHeader(http.StatusOK)
						_, _ = c.Writer.Write([]byte(":\n\n"))
						if fl, ok := c.Writer.(http.Flusher); ok {
							fl.Flush()
						}
						service.MarkOpenAISSECommitted(c)
						service.BindCompatRefusalPreflight(c, func(_ []byte) *service.AnthropicRefusalDecision {
							return &service.AnthropicRefusalDecision{
								Blocked:    true,
								StatusCode: http.StatusBadRequest,
								ErrorCode:  service.AnthropicRefusalBlockedErrorCode,
								Message:    "Local refusal policy blocked request",
								Category:   "cyber",
							}
						})
						_, err := h.antigravityGatewayService.ForwardAsResponses(c.Request.Context(), c, accounts[0], rawBody, nil)
						var refusal *service.AnthropicRefusalForwardedError
						require.ErrorAs(t, err, &refusal)
						return
					}
					h.Responses(c)
				})

				srv := httptest.NewUnstartedServer(router)
				if proto.major == 2 {
					srv.EnableHTTP2 = true
					srv.StartTLS()
				} else {
					srv.Start()
				}
				t.Cleanup(srv.Close)

				client := srv.Client()
				client.Timeout = 10 * time.Second
				req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/responses", strings.NewReader(`{"model":"claude-sonnet-4-5","stream":true,"input":"hello"}`))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, proto.major, resp.ProtoMajor)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

				rawBytes, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				rawBody := string(rawBytes)
				require.True(t, strings.HasPrefix(rawBody, ":"), "expected SSE heartbeat prefix; body=%q", rawBody)
				require.NotContains(t, rawBody, "\n{", "raw JSON must never leak onto committed SSE stream; body=%q", rawBody)
				if tc.localRefusal {
					require.Empty(t, upstream.callIDs(), "local refusal must not call upstream")
				} else {
					require.Equal(t, []int64{9501}, upstream.callIDs(), "refusal and non-retryable 400 must not fail over to account 2")
				}

				frames := parseStrictSSEStream(t, rawBody)
				require.Equal(t, 1, len(frames), "expected exactly one response.failed terminal frame; body=%q", rawBody)
				require.Equal(t, "response.failed", frames[0].Event)
				require.Equal(t, "failed", gjson.Get(frames[0].Data[0], "response.status").String())
				require.Equal(t, tc.wantCode, gjson.Get(frames[0].Data[0], "response.error.code").String())
				require.Contains(t, gjson.Get(frames[0].Data[0], "response.error.message").String(), tc.wantSubstr)
			})
		}
	}
}

func TestOpenAISSEE2E_ChatKeepaliveFailoverExhaustedWithPassthroughRulePreservesRateLimitExceeded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	protocols := []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	}

	respCode := http.StatusTooManyRequests
	ptRule := &model.ErrorPassthroughRule{
		ID:              91,
		Name:            "openai-429-passthrough",
		Enabled:         true,
		Priority:        1,
		ErrorCodes:      []int{http.StatusTooManyRequests},
		MatchMode:       model.MatchModeAny,
		Platforms:       []string{model.PlatformOpenAI},
		PassthroughCode: false,
		ResponseCode:    &respCode,
		PassthroughBody: true,
	}

	for _, proto := range protocols {
		t.Run(proto.name, func(t *testing.T) {
			t.Parallel()

			accounts := []service.Account{
				{
					ID: 1, Name: "e2e-chat-pt-acc1", Platform: service.PlatformOpenAI,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 0,
					Credentials: map[string]any{
						"api_key":               "sk-pt-1",
						"base_url":              "https://api.example.test/v1",
						"pool_mode":             true,
						"pool_mode_retry_count": -1,
					},
				},
				{
					ID: 2, Name: "e2e-chat-pt-acc2", Platform: service.PlatformOpenAI,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 1, Priority: 1,
					Credentials: map[string]any{
						"api_key":               "sk-pt-2",
						"base_url":              "https://api.example.test/v1",
						"pool_mode":             true,
						"pool_mode_retry_count": -1,
					},
				},
			}

			upstream := &sseE2EUpstream{
				fn: func(_ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body: io.NopCloser(strings.NewReader(
							`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Passthrough rule 429 rate limit exceeded"}}`,
						)),
					}, nil
				},
			}

			ptService := service.NewErrorPassthroughService(&errorPassthroughRepoStub{
				rules: []*model.ErrorPassthroughRule{ptRule},
			}, nil)
			srv, client := newCrossProtocolSSEE2EFixtureWithPassthrough(
				t, service.PlatformOpenAI, accounts, 1, upstream, proto.major, true, ptService,
			)
			req, err := http.NewRequest(
				http.MethodPost,
				srv.URL+"/v1/chat/completions",
				strings.NewReader(`{"model":"gpt-5.4","stream":true,"messages":[{"role":"user","content":"hello"}]}`),
			)
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "codex_cli_rs/0.1")

			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, proto.major, resp.ProtoMajor)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Contains(t, strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

			rawBytes, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			rawBody := string(rawBytes)
			require.True(t, strings.HasPrefix(rawBody, ":"), "expected keepalive prefix; body=%q", rawBody)
			require.Equal(t, []int64{1, 2}, upstream.callIDs())

			frames := parseStrictSSEStream(t, rawBody)
			errFrames := 0
			doneCount := 0
			sawRateLimitCode := false
			for _, fr := range frames {
				for _, d := range fr.Data {
					if d == "[DONE]" {
						doneCount++
						continue
					}
					if gjson.Valid(d) && gjson.Get(d, "error").Exists() {
						errFrames++
						if gjson.Get(d, "error.code").String() == "rate_limit_exceeded" {
							sawRateLimitCode = true
						}
					}
				}
			}
			require.Equal(t, 1, errFrames, "expected single Chat SSE error frame; body=%q", rawBody)
			require.True(t, sawRateLimitCode, "expected preserved error.code=rate_limit_exceeded through passthrough rule; body=%q", rawBody)
			require.Contains(t, rawBody, "Passthrough rule 429 rate limit exceeded")
			require.Equal(t, 1, doneCount, "expected exactly one [DONE]; body=%q", rawBody)
			require.Equal(t, []string{"[DONE]"}, frames[len(frames)-1].Data)
		})
	}
}
