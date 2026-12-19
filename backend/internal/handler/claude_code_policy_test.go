//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type claudeCodeVersionSettings struct{ service.SettingRepository }

func (claudeCodeVersionSettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, nil
}

type claudeCodeStickyKey struct {
	groupID int64
	session string
}

type claudeCodeStickyCache struct {
	service.GatewayCache
	bindings map[claudeCodeStickyKey]int64
	lookups  int
	writes   int
}

func (c *claudeCodeStickyCache) GetSessionAccountID(_ context.Context, groupID int64, session string) (int64, error) {
	c.lookups++
	id, ok := c.bindings[claudeCodeStickyKey{groupID, session}]
	if !ok {
		return 0, service.ErrStickySessionNotFound
	}
	return id, nil
}

func (c *claudeCodeStickyCache) SetSessionAccountID(_ context.Context, groupID int64, session string, accountID int64, _ time.Duration) error {
	c.writes++
	c.bindings[claudeCodeStickyKey{groupID, session}] = accountID
	return nil
}

func (c *claudeCodeStickyCache) DeleteSessionAccountID(_ context.Context, groupID int64, session string) error {
	c.writes++
	delete(c.bindings, claudeCodeStickyKey{groupID, session})
	return nil
}

func (c *claudeCodeStickyCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	c.writes++
	return nil
}

const claudeCodeTestUA = "claude-cli/2.1.156 (Claude Code)"
const claudeCodeTestSession = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
const claudeCodeTestMetadata = `"metadata":{"user_id":"user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_` + claudeCodeTestSession + `"}`
const claudeCodeTestProbe = `{"model":"claude-sonnet-4-5","max_tokens":1,"messages":[{"role":"user","content":"private request body"}],` + claudeCodeTestMetadata + `}`
const claudeCodeTestInference = `{"model":"claude-sonnet-4-5","max_tokens":64,"system":[{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude."}],"messages":[{"role":"user","content":"hi"}],` + claudeCodeTestMetadata + `}`
const claudeCodeTestResponse = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`

func claudeCodeTestRequest(path, ua, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("X-App", "cli")
	req.Header.Set("Anthropic-Beta", "claude-code-20250219")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	return req
}

func TestClaudeCodePolicyGateway(t *testing.T) {
	const groupID, accountID, keyID, userID = int64(20), int64(21), int64(22), int64(23)
	fallbackID := int64(24)
	group := &service.Group{
		ID: groupID, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true,
		ClaudeCodeOnly: true, FallbackGroupID: &fallbackID, RateMultiplier: 1,
	}
	account := &service.Account{
		ID: accountID, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 1,
		Credentials:   map[string]any{"api_key": "test-upstream-key"},
		Extra:         map[string]any{"anthropic_passthrough": true},
		AccountGroups: []service.AccountGroup{{AccountID: accountID, GroupID: groupID}},
	}
	fallback := &service.Group{ID: fallbackID, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	fallbackAccount := *account
	fallbackAccount.ID = 25
	fallbackAccount.AccountGroups = []service.AccountGroup{{AccountID: fallbackAccount.ID, GroupID: fallbackID}}
	cache := &claudeCodeStickyCache{bindings: make(map[claudeCodeStickyKey]int64)}
	upstreamBody := ""
	respond := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(upstreamBody)),
		}
	}
	upstream := &stickyWritebackUpstream{responses: map[int64]func() *http.Response{accountID: respond, fallbackAccount.ID: respond}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	snapshot := service.NewSchedulerSnapshotService(&groupScopedSchedulerCache{
		fakeSchedulerCache: &fakeSchedulerCache{accounts: []*service.Account{account, &fallbackAccount}},
	}, nil, nil, nil, nil)
	groups := &groupMapRepo{groups: map[int64]*service.Group{groupID: group, fallbackID: fallback}}
	gateway := service.NewGatewayService(
		nil, groups, nil, nil, nil, nil, nil, cache, cfg,
		snapshot, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	handler := &GatewayHandler{
		gatewayService: gateway, billingCacheService: billing, cfg: cfg, maxAccountSwitches: 1,
		concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0),
		settingService:    service.NewSettingService(claudeCodeVersionSettings{}, cfg),
	}
	groupIDRef := groupID
	apiKey := &service.APIKey{ID: keyID, GroupID: &groupIDRef, Group: group, User: &service.User{ID: userID, Balance: 100}}
	core, logs := observer.New(zap.InfoLevel)
	ctx := logger.IntoContext(context.Background(), zap.New(core))
	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, apiKey.Group))
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
	})
	router.POST("/v1/messages", handler.Messages)
	router.POST("/v1/messages/count_tokens", handler.CountTokens)
	router.POST("/messages/count_tokens", handler.CountTokens)
	router.POST("/antigravity/v1/messages", middleware.ForcePlatform(service.PlatformAntigravity), handler.Messages)
	router.POST("/antigravity/v1beta/models/*modelAction", middleware.ForcePlatform(service.PlatformAntigravity), handler.GeminiV1BetaModels)

	const cliUA, probe, inference = claudeCodeTestUA, claudeCodeTestProbe, claudeCodeTestInference
	call := func(path, ua, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, claudeCodeTestRequest(path, ua, body).WithContext(ctx))
		return rec
	}

	upstreamBody = claudeCodeTestResponse
	require.Equal(t, http.StatusOK, call("/v1/messages", cliUA, probe).Code)
	require.Zero(t, cache.writes)
	require.Zero(t, cache.lookups)
	require.Equal(t, http.StatusOK, call("/v1/messages", cliUA, inference).Code)
	firstKey := claudeCodePolicySessionKey(keyID, claudeCodeTestSession)
	require.Equal(t, accountID, cache.bindings[claudeCodeStickyKey{groupID, firstKey}])
	require.NotEqual(t, claudeCodeTestSession, firstKey)

	writes, lookups := cache.writes, cache.lookups
	upstreamBody = `{"input_tokens":123}`
	for _, path := range []string{"/v1/messages/count_tokens", "/messages/count_tokens"} {
		resp := call(path, cliUA, probe)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		require.JSONEq(t, upstreamBody, resp.Body.String())
	}
	require.Equal(t, writes, cache.writes)
	require.Equal(t, lookups, cache.lookups)
	upstreamCalls := len(upstream.seen)
	require.Equal(t, http.StatusForbidden, call("/v1/messages", "curl/8.0", inference).Code)
	require.Equal(t, http.StatusForbidden, call("/antigravity/v1/messages", "curl/8.0", inference).Code)
	require.Equal(t, http.StatusForbidden, call("/antigravity/v1beta/models/gemini-2.5-flash:generateContent", cliUA, probe).Code)
	require.Len(t, upstream.seen, upstreamCalls)
	require.Equal(t, writes, cache.writes)

	for i := 0; i < 11; i++ {
		allowed, _ := handler.claudeCodeProbeLimiter.allow(keyID, userID, false)
		require.True(t, allowed)
	}
	limited := call("/v1/messages", cliUA, probe)
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	require.NotEmpty(t, limited.Header().Get("Retry-After"))
	require.Len(t, upstream.seen, upstreamCalls)

	audit := logs.FilterMessage("gateway.claude_code_policy_bypass").All()
	require.Len(t, audit, 4)
	require.Subset(t, audit[0].ContextMap(), map[string]any{
		"user_id": userID, "api_key_id": keyID, "group_id": groupID,
		"client_ip": "192.0.2.1", "path": "/v1/messages", "bypass_reason": "max_tokens_one", "allowed": true,
	})
	require.Len(t, audit[0].ContextMap()["ua_sha256"], 64)
	require.NotContains(t, audit[0].ContextMap(), "body")
	require.NotContains(t, audit[0].ContextMap(), "user_agent")
	require.Equal(t, false, audit[3].ContextMap()["allowed"])

	upstreamBody = claudeCodeTestResponse
	for _, body := range []string{strings.Replace(inference, ","+claudeCodeTestMetadata, "", 1),
		strings.Replace(inference, claudeCodeTestSession, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", 1)} {
		resp := call("/v1/messages", "curl/8.0", body)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		require.Equal(t, fallbackAccount.ID, upstream.seen[len(upstream.seen)-1])
	}

	apiKey.ID++
	secondKey := claudeCodePolicySessionKey(apiKey.ID, claudeCodeTestSession)
	require.NotEqual(t, firstKey, secondKey)
	resp := call("/v1/messages", "curl/8.0", inference)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.Equal(t, fallbackAccount.ID, upstream.seen[len(upstream.seen)-1])
	require.Zero(t, cache.bindings[claudeCodeStickyKey{groupID, secondKey}])
	require.Equal(t, http.StatusOK, call("/v1/messages", cliUA, inference).Code)
	require.Equal(t, accountID, cache.bindings[claudeCodeStickyKey{groupID, firstKey}])
	require.Equal(t, accountID, cache.bindings[claudeCodeStickyKey{groupID, secondKey}])
	require.Equal(t, http.StatusForbidden, call("/v1/messages", "curl/8.0", inference).Code)

	apiKey.ID = keyID
	apiKey.Group = fallback
	apiKey.GroupID = &fallbackID
	writes = cache.writes
	for i := 0; i < 13; i++ {
		resp := call("/v1/messages", cliUA, probe)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	}
	require.Greater(t, cache.writes, writes)
	require.Equal(t, fallbackAccount.ID, cache.bindings[claudeCodeStickyKey{fallbackID, claudeCodeTestSession}])
	require.Len(t, logs.FilterMessage("gateway.claude_code_policy_bypass").All(), 4)
}

func TestClaudeCodeProbeLimiterConcurrentUserAcrossKeys(t *testing.T) {
	var limiter claudeCodeProbeLimiter
	var admitted atomic.Int32
	var group sync.WaitGroup
	for key := int64(1); key <= 100; key++ {
		group.Go(func() {
			if ok, _ := limiter.allow(key, 123, false); ok {
				admitted.Add(1)
			}
		})
	}
	group.Wait()
	require.EqualValues(t, 30, admitted.Load())
	for i := 0; i < 60; i++ {
		allowed, _ := limiter.allow(1, 123, true)
		require.True(t, allowed)
	}
	allowed, retryAfter := limiter.allow(1, 123, true)
	require.False(t, allowed)
	require.Positive(t, retryAfter)
}

func TestClaudeCodePolicyPromptTooLongFallback(t *testing.T) {
	for _, tc := range []struct {
		name, ua, body string
		primaryOnly    bool
		exhaustProbe   bool
		wantStatus     int
	}{
		{name: "rebind full admission to destination", ua: claudeCodeTestUA, body: claudeCodeTestInference, primaryOnly: true, wantStatus: http.StatusOK},
		{name: "reject invalid destination admission", ua: "curl/8.0", body: claudeCodeTestInference, wantStatus: http.StatusForbidden},
		{name: "enforce probe limit at destination", ua: claudeCodeTestUA, body: claudeCodeTestProbe, exhaustProbe: true, wantStatus: http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primaryID, fallbackID := int64(40), int64(41)
			const primaryAccountID, fallbackAccountID = int64(42), int64(43)
			const keyID, userID = int64(44), int64(45)
			primary := &service.Group{ID: primaryID, Platform: service.PlatformAnthropic, Status: service.StatusActive,
				Hydrated: true, ClaudeCodeOnly: tc.primaryOnly, FallbackGroupIDOnInvalidRequest: &fallbackID}
			fallback := &service.Group{ID: fallbackID, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, ClaudeCodeOnly: true}
			accounts := []*service.Account{
				{ID: primaryAccountID, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1,
					Credentials:   map[string]any{"access_token": "test-token", "project_id": "test-project"},
					AccountGroups: []service.AccountGroup{{AccountID: primaryAccountID, GroupID: primaryID}}},
				{ID: fallbackAccountID, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1,
					Credentials: map[string]any{"api_key": "test-key"}, Extra: map[string]any{"anthropic_passthrough": true},
					AccountGroups: []service.AccountGroup{{AccountID: fallbackAccountID, GroupID: fallbackID}}},
			}
			response := func(status int, body string) func() *http.Response {
				return func() *http.Response {
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}},
						Body: io.NopCloser(strings.NewReader(body))}
				}
			}
			responses := map[int64]func() *http.Response{
				primaryAccountID:  response(http.StatusBadRequest, `{"error":{"message":"Prompt is too long"}}`),
				fallbackAccountID: response(http.StatusOK, claudeCodeTestResponse),
			}
			upstream := &sseE2EUpstream{fn: func(_ *http.Request, id int64) (*http.Response, error) {
				require.Contains(t, responses, id)
				return responses[id](), nil
			}}
			stickyKey := claudeCodePolicySessionKey(keyID, claudeCodeTestSession)
			cache := &claudeCodeStickyCache{bindings: map[claudeCodeStickyKey]int64{
				{fallbackID, stickyKey}: fallbackAccountID,
			}}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			groups := &groupMapRepo{groups: map[int64]*service.Group{primaryID: primary, fallbackID: fallback}}
			snapshot := service.NewSchedulerSnapshotService(&groupScopedSchedulerCache{
				fakeSchedulerCache: &fakeSchedulerCache{accounts: accounts},
			}, nil, nil, nil, nil)
			gateway := service.NewGatewayService(
				nil, groups, nil, nil, nil, nil, nil, cache, cfg,
				snapshot, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream,
				&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			)
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			agTokens := service.NewAntigravityTokenProvider(nil, &agTokenCacheStub{token: "test-token"}, nil)
			agSettings := service.NewSettingService(&agE2ESettingRepoStub{}, cfg)
			h := &GatewayHandler{
				gatewayService: gateway, billingCacheService: billing, cfg: cfg, maxAccountSwitches: 1,
				concurrencyHelper:         NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0),
				settingService:            service.NewSettingService(claudeCodeVersionSettings{}, cfg),
				antigravityGatewayService: service.NewAntigravityGatewayService(nil, nil, snapshot, agTokens, nil, upstream, agSettings, nil),
			}
			if tc.exhaustProbe {
				for i := 0; i < 12; i++ {
					ok, _ := h.claudeCodeProbeLimiter.allow(keyID, userID, false)
					require.True(t, ok)
				}
			}
			setupOpsErrorLogTestQueue(t, 2)
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)))
			path := "/antigravity/v1/messages"
			router.POST(path, middleware.ForcePlatform(service.PlatformAntigravity), func(c *gin.Context) {
				c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, primary))
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
					ID: keyID, GroupID: &primaryID, Group: primary, User: &service.User{ID: userID, Balance: 100},
				})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
				h.Messages(c)
				require.Same(t, fallback, c.Request.Context().Value(ctxkey.Group))
				require.False(t, middleware.HasForcePlatform(c))
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, claudeCodeTestRequest(path, tc.ua, tc.body))
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			if tc.wantStatus == http.StatusOK {
				require.Equal(t, []int64{primaryAccountID, fallbackAccountID}, upstream.callIDs())
				require.Equal(t, fallbackAccountID, cache.bindings[claudeCodeStickyKey{fallbackID, stickyKey}])
				require.Positive(t, cache.writes)
				return
			}
			require.Equal(t, []int64{primaryAccountID}, upstream.callIDs())
			require.EqualValues(t, 1, OpsErrorLogQueueLength())
			entry := (<-opsErrorLogQueue).entry
			require.True(t, entry.IsBusinessLimited)
			require.Equal(t, "request", entry.ErrorPhase)
			require.Equal(t, "P3", entry.Severity)
			require.Nil(t, entry.UpstreamStatusCode)
			require.Empty(t, entry.UpstreamErrors)
			require.Equal(t, &fallbackID, entry.GroupID)
		})
	}
}

func TestClaudeCodePolicyInvalidFullIdentity(t *testing.T) {
	h := &GatewayHandler{}
	fallback := int64(46)
	key := &service.APIKey{Group: &service.Group{ClaudeCodeOnly: true, FallbackGroupID: &fallback}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = claudeCodeTestRequest("/v1/messages", claudeCodeTestUA, "")
	session, allowed := h.applyClaudeCodePolicy(c, key, 1, service.ClaudeCodeFull, "invalid")
	require.False(t, allowed)
	require.Empty(t, session)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, service.OpsClientBusinessLimitedReasonLocalPolicyDenied, service.OpsClientBusinessLimitedReason(c))
}

func TestOpsErrorLoggerMiddleware_ClaudeCodePolicy(t *testing.T) {
	const keyID, userID = int64(50), int64(51)
	h := &GatewayHandler{}
	key := &service.APIKey{ID: keyID, Group: &service.Group{ID: 52, ClaudeCodeOnly: true}}
	for i := 0; i < 12; i++ {
		ok, _ := h.claudeCodeProbeLimiter.allow(keyID, userID, false)
		require.True(t, ok)
	}
	setupOpsErrorLogTestQueue(t, 6)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)))
	router.POST("/v1/messages", func(c *gin.Context) {
		validation := SetClaudeCodeClientContext(c, []byte(claudeCodeTestProbe), nil)
		if c.Query("heartbeat") != "" {
			c.Header("Content-Type", "text/event-stream")
			n, err := io.WriteString(c.Writer, ":\n\n")
			require.NoError(t, err)
			recordGatewayStreamHeartbeat(c, n)
			c.Writer.Flush()
		}
		_, allowed := h.applyClaudeCodePolicy(c, key, userID, validation, "")
		require.False(t, allowed)
		require.Equal(t, service.OpsClientBusinessLimitedReasonLocalPolicyDenied, service.OpsClientBusinessLimitedReason(c))
	})
	router.POST("/antigravity/v1beta/models/*modelAction", middleware.ForcePlatform(service.PlatformAntigravity), func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), key)
		h.GeminiV1BetaModels(c)
		require.Equal(t, service.OpsClientBusinessLimitedReasonLocalPolicyDenied, service.OpsClientBusinessLimitedReason(c))
	})
	for _, tc := range []struct {
		path, ua, message string
		status            int
		wireStatus        int
	}{
		{"/v1/messages", "curl/8.0", service.ErrClaudeCodeOnly.Error(), http.StatusForbidden, http.StatusForbidden},
		{"/v1/messages", claudeCodeTestUA, claudeCodeProbeLimitMessage, http.StatusTooManyRequests, http.StatusTooManyRequests},
		{"/v1/messages?heartbeat=1", claudeCodeTestUA, claudeCodeProbeLimitMessage, http.StatusTooManyRequests, http.StatusOK},
		{"/antigravity/v1beta/models/gemini-2.5-flash:generateContent", claudeCodeTestUA, service.ErrClaudeCodeOnly.Error(), http.StatusForbidden, http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, claudeCodeTestRequest(tc.path, tc.ua, claudeCodeTestProbe))
		require.Equal(t, tc.wireStatus, rec.Code)
		require.Contains(t, rec.Body.String(), tc.message)
		require.Len(t, opsErrorLogQueue, 1)
		entry := (<-opsErrorLogQueue).entry
		require.Equal(t, tc.status, entry.StatusCode)
		require.Equal(t, tc.message, entry.ErrorMessage)
		require.True(t, entry.IsBusinessLimited)
		require.Equal(t, "request", entry.ErrorPhase)
		require.Equal(t, "P3", entry.Severity)
		require.Nil(t, entry.UpstreamStatusCode)
	}
}
