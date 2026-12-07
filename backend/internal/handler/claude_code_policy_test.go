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
	cache := &stickyWritebackCache{finished: true}
	upstreamBody := ""
	upstream := &stickyWritebackUpstream{responses: map[int64]func() *http.Response{
		accountID: func() *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(upstreamBody)),
			}
		},
	}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{account}}, nil, nil, nil, nil)
	gateway := service.NewGatewayService(
		nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, cache, cfg,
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
	ctx := logger.IntoContext(context.WithValue(context.Background(), ctxkey.Group, group), zap.New(core))
	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
	})
	router.POST("/v1/messages", handler.Messages)
	router.POST("/v1/messages/count_tokens", handler.CountTokens)
	router.POST("/messages/count_tokens", handler.CountTokens)
	router.POST("/antigravity/v1/messages", middleware.ForcePlatform(service.PlatformAntigravity), handler.Messages)

	const cliUA = "claude-cli/2.1.156 (Claude Code)"
	const metadata = `"metadata":{"user_id":"user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}`
	const probe = `{"model":"claude-sonnet-4-5","max_tokens":1,"messages":[{"role":"user","content":"private request body"}],` + metadata + `}`
	const inference = `{"model":"claude-sonnet-4-5","max_tokens":64,"system":[{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude."}],"messages":[{"role":"user","content":"hi"}],` + metadata + `}`
	const messageResponse = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
	call := func(path, ua, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", ua)
		req.Header.Set("X-App", "cli")
		req.Header.Set("Anthropic-Beta", "claude-code-20250219")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	upstreamBody = messageResponse
	require.Equal(t, http.StatusOK, call("/v1/messages", cliUA, probe).Code)
	require.Empty(t, cache.calls)
	require.Empty(t, cache.lookups)
	require.Equal(t, http.StatusOK, call("/v1/messages", cliUA, inference).Code)
	require.NotEmpty(t, cache.calls)
	require.NotEqual(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", cache.calls[0].session)

	writes, lookups := len(cache.calls), len(cache.lookups)
	upstreamBody = `{"input_tokens":123}`
	for _, path := range []string{"/v1/messages/count_tokens", "/messages/count_tokens"} {
		resp := call(path, cliUA, probe)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		require.JSONEq(t, upstreamBody, resp.Body.String())
	}
	require.Len(t, cache.calls, writes)
	require.Len(t, cache.lookups, lookups)
	upstreamCalls := len(upstream.seen)
	require.Equal(t, http.StatusForbidden, call("/v1/messages", "curl/8.0", inference).Code)
	require.Equal(t, http.StatusForbidden, call("/antigravity/v1/messages", "curl/8.0", inference).Code)
	require.Len(t, upstream.seen, upstreamCalls)
	require.Len(t, cache.calls, writes)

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
