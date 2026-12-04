package handler

import (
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
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type e2eRefusalLockCache struct {
	mu     sync.Mutex
	hashes map[string]struct{}
	locks  map[string]e2eLockEntry
	bursts map[string]e2eBurstEntry
}

type e2eLockEntry struct {
	val       string
	expiresAt time.Time
}

type e2eBurstEntry struct {
	count     int64
	expiresAt time.Time
}

func newE2ERefusalLockCache() *e2eRefusalLockCache {
	return &e2eRefusalLockCache{
		hashes: make(map[string]struct{}),
		locks:  make(map[string]e2eLockEntry),
		bursts: make(map[string]e2eBurstEntry),
	}
}

func (m *e2eRefusalLockCache) RecordFlaggedInputHash(ctx context.Context, h string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hashes[h] = struct{}{}
	return nil
}
func (m *e2eRefusalLockCache) HasFlaggedInputHash(ctx context.Context, h string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.hashes[h]
	return ok, nil
}
func (m *e2eRefusalLockCache) DeleteFlaggedInputHash(ctx context.Context, h string) (bool, error) {
	return false, nil
}
func (m *e2eRefusalLockCache) ClearFlaggedInputHashes(ctx context.Context) (int64, error) {
	return 0, nil
}
func (m *e2eRefusalLockCache) CountFlaggedInputHashes(ctx context.Context) (int64, error) {
	return 0, nil
}
func (m *e2eRefusalLockCache) SetRefusalLock(ctx context.Context, key, val string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.locks[key] = e2eLockEntry{val: val, expiresAt: time.Now().Add(ttl)}
	return nil
}
func (m *e2eRefusalLockCache) GetRefusalLock(ctx context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.locks[key]
	if !ok || time.Now().After(e.expiresAt) {
		delete(m.locks, key)
		return "", false, nil
	}
	return e.val, true, nil
}
func (m *e2eRefusalLockCache) IncrRefusalBurstWindow(ctx context.Context, key string, window time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	e, ok := m.bursts[key]
	if !ok || now.After(e.expiresAt) {
		m.bursts[key] = e2eBurstEntry{count: 1, expiresAt: now.Add(window)}
		return 1, nil
	}
	e.count++
	m.bursts[key] = e
	return e.count, nil
}

type e2eSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *e2eSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *e2eSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string)
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type e2eHTTPUpstream struct {
	calls atomic.Int32
}

func (u *e2eHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, concurrency int) (*http.Response, error) {
	return u.DoWithTLS(req, proxyURL, accountID, concurrency, nil)
}

func (u *e2eHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls.Add(1)
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_ref","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-5","stop_reason":null,"usage":{"input_tokens":55449,"output_tokens":1}}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"reasoning_extraction","explanation":"Request refused for reasoning extraction"}},"usage":{"output_tokens":4}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n") + "\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse)),
	}, nil
}

type e2eSchedulerCache struct {
	service.SchedulerCache
	accounts []*service.Account
}

func (c *e2eSchedulerCache) GetSnapshot(ctx context.Context, bucket service.SchedulerBucket) ([]*service.Account, bool, error) {
	out := make([]*service.Account, len(c.accounts))
	for i, a := range c.accounts {
		clone := *a
		out[i] = &clone
	}
	return out, true, nil
}

func (c *e2eSchedulerCache) SetSnapshot(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken, accounts []service.Account) error {
	return nil
}

func (c *e2eSchedulerCache) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	for _, a := range c.accounts {
		if a.ID == id {
			clone := *a
			return &clone, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

type e2eGroupRepo struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r *e2eGroupRepo) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *e2eGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

type e2eConcurrencyCache struct {
	service.ConcurrencyCache
}

func (c *e2eConcurrencyCache) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	return true, nil
}
func (c *e2eConcurrencyCache) ReleaseAccountSlot(ctx context.Context, accountID int64, requestID string) error {
	return nil
}
func (c *e2eConcurrencyCache) AcquireUserSlot(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
	return true, nil
}
func (c *e2eConcurrencyCache) ReleaseUserSlot(ctx context.Context, userID int64, requestID string) error {
	return nil
}
func (c *e2eConcurrencyCache) GetAccountsLoadBatch(ctx context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	out := make(map[int64]*service.AccountLoadInfo, len(accounts))
	for _, a := range accounts {
		out[a.ID] = &service.AccountLoadInfo{AccountID: a.ID}
	}
	return out, nil
}
func (c *e2eConcurrencyCache) CleanupExpiredAccountSlots(ctx context.Context, accountID int64) error {
	return nil
}

func TestGatewayHandlerMessages_Dec04PiRefusalRetryBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(66)
	group := &service.Group{
		ID:       groupID,
		Name:     "g66",
		Hydrated: true,
		Platform: service.PlatformAnthropic,
		Status:   service.StatusActive,
	}
	acc1 := &service.Account{
		ID:          3,
		Name:        "C003",
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 10,
		Credentials: map[string]any{
			"api_key":  "sk-ant-upstream-test",
			"base_url": "https://api.anthropic.com",
		},
	}
	acc2 := &service.Account{
		ID:          4,
		Name:        "C004",
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 10,
		Credentials: map[string]any{
			"api_key":  "sk-ant-upstream-test-2",
			"base_url": "https://api.anthropic.com",
		},
	}

	schedulerCache := &e2eSchedulerCache{accounts: []*service.Account{acc1, acc2}}
	upstream := &e2eHTTPUpstream{}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	gatewayService := service.NewGatewayService(
		nil,
		&e2eGroupRepo{groups: map[int64]*service.Group{groupID: group}},
		nil, nil, nil, nil, nil, nil, cfg,
		service.NewSchedulerSnapshotService(schedulerCache, nil, nil, nil, nil),
		nil, nil, nil, nil, nil,
		upstream,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)

	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheService.Stop)

	modCfg := map[string]any{
		"enabled": true,
		"mode":    "pre_block",
	}
	modCfgRaw, _ := json.Marshal(modCfg)
	lockCache := newE2ERefusalLockCache()
	modSvc := service.NewContentModerationService(
		&e2eSettingRepo{values: map[string]string{
			service.SettingKeyRiskControlEnabled:      "true",
			service.SettingKeyContentModerationConfig: string(modCfgRaw),
		}},
		nil, lockCache, nil, nil, nil, nil, nil,
	)
	t.Cleanup(modSvc.Stop)

	h := &GatewayHandler{
		gatewayService:           gatewayService,
		billingCacheService:      billingCacheService,
		contentModerationService: modSvc,
		concurrencyHelper:        NewConcurrencyHelper(service.NewConcurrencyService(&e2eConcurrencyCache{}), SSEPingFormatClaude, 0),
		maxAccountSwitches:       3,
		cfg:                      cfg,
	}

	// Build ~126KB Anthropic request without metadata.user_id (reproducing pi/1.5.2)
	longHistory := strings.Repeat("func helper() int { return 42 }\n", 3900) // ~125KB
	buildBody := func(messages []map[string]any) []byte {
		b, _ := json.Marshal(map[string]any{
			"model":      "claude-sonnet-4-5",
			"max_tokens": 1024,
			"stream":     true,
			"system":     "You are a coding assistant.",
			"messages":   messages,
		})
		return b
	}

	send := func(userID int64, body []byte) (*httptest.ResponseRecorder, time.Duration) {
		apiKey := &service.APIKey{
			ID: 1930, UserID: userID, GroupID: &groupID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: userID, Concurrency: 10, Balance: 100},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx := context.WithValue(context.Background(), ctxkey.Group, group)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "pi/1.5.2")
		c.Request = req
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID, Concurrency: 10})
		start := time.Now()
		h.Messages(c)
		return rec, time.Since(start)
	}

	baseMsgs := []map[string]any{
		{"role": "user", "content": longHistory},
		{"role": "assistant", "content": "Understood."},
		{"role": "user", "content": "请继续分析这个流程好吗"},
	}

	require.Len(t, []rune(baseMsgs[2]["content"].(string)), 11)
	// 1. First request (11-char last user) -> reaches upstream once, receives SSE refusal.
	rec1, _ := send(193, buildBody(baseMsgs))
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Contains(t, rec1.Body.String(), `"stop_reason":"refusal"`)
	require.Equal(t, int32(1), upstream.calls.Load(), "must hit upstream exactly once (no failover)")

	// 2a. Exact retry -> blocked locally with 403.
	recExact, dExact := send(193, buildBody(baseMsgs))
	require.Equal(t, http.StatusForbidden, recExact.Code)
	require.Contains(t, recExact.Body.String(), service.AnthropicRefusalBlockedErrorCode)
	require.Equal(t, int32(1), upstream.calls.Load())
	require.Less(t, dExact, 200*time.Millisecond)

	// 2b. Replace the eleven-rune user turn with a single rune.
	editedMsgs := []map[string]any{
		{"role": "user", "content": longHistory},
		{"role": "assistant", "content": "Understood."},
		{"role": "user", "content": "1"},
	}
	require.Len(t, []rune(editedMsgs[2]["content"].(string)), 1)
	recEdit, dEdit := send(193, buildBody(editedMsgs))
	require.Equal(t, http.StatusForbidden, recEdit.Code)
	require.Equal(t, int32(1), upstream.calls.Load())
	require.Less(t, dEdit, 200*time.Millisecond)

	// 2c. Append single 1-char user turn -> blocked locally with 403.
	appendUserMsgs := append(append([]map[string]any(nil), baseMsgs...), map[string]any{"role": "user", "content": "1"})
	require.Len(t, []rune(appendUserMsgs[len(appendUserMsgs)-1]["content"].(string)), 1)
	recAppendUser, dAppendUser := send(193, buildBody(appendUserMsgs))
	require.Less(t, dAppendUser, 200*time.Millisecond)
	require.Equal(t, http.StatusForbidden, recAppendUser.Code)
	require.Equal(t, int32(1), upstream.calls.Load())

	// 2d. Append assistant + 1-char user turn -> blocked locally with 403.
	appendTurnMsgs := append(append([]map[string]any(nil), baseMsgs...),
		map[string]any{"role": "assistant", "content": "I cannot help with that."},
		map[string]any{"role": "user", "content": "1"},
	)
	require.Len(t, []rune(appendTurnMsgs[len(appendTurnMsgs)-1]["content"].(string)), 1)
	recAppendTurn, dAppendTurn := send(193, buildBody(appendTurnMsgs))
	require.Less(t, dAppendTurn, 200*time.Millisecond)
	require.Equal(t, http.StatusForbidden, recAppendTurn.Code)
	require.Equal(t, int32(1), upstream.calls.Load())

	// 2e. Same user + same system starting a brand-new benign session -> ALLOWED!
	newSessionMsgs := []map[string]any{
		{"role": "user", "content": "Hello, help me write a Go HTTP server."},
	}
	recNewSession, dNew := send(193, buildBody(newSessionMsgs))
	require.Less(t, dNew, 200*time.Millisecond)
	require.Equal(t, http.StatusOK, recNewSession.Code)
	require.Equal(t, int32(2), upstream.calls.Load(), "brand-new benign session with same system must be allowed")

	// 3. Tenant isolation: user 194 with identical payload is NOT blocked by user 193's lock.
	rec3, _ := send(194, buildBody(editedMsgs))
	require.Equal(t, http.StatusOK, rec3.Code)
	require.Equal(t, int32(3), upstream.calls.Load())
	// Two independent upstream refusals for this key activate cooldown. A fresh
	// user gets one upstream call on a single-turn request, then local replay protection.
	cooldown, _ := send(193, buildBody([]map[string]any{{"role": "user", "content": "A new question"}}))
	require.Equal(t, http.StatusForbidden, cooldown.Code)
	require.Equal(t, int32(3), upstream.calls.Load())
	oneTurn := buildBody([]map[string]any{{"role": "user", "content": "Initial question"}})
	first, _ := send(195, oneTurn)
	require.Equal(t, http.StatusOK, first.Code)
	require.Equal(t, int32(4), upstream.calls.Load())
	retry, d := send(195, oneTurn)
	require.Equal(t, http.StatusForbidden, retry.Code)
	require.Less(t, d, 200*time.Millisecond)
	require.Equal(t, int32(4), upstream.calls.Load())

}
