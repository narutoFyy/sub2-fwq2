//go:build unit

package handler

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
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
						require.NotContains(t, rawBody, "357")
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
						require.NotContains(t, rawBody, "357")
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
