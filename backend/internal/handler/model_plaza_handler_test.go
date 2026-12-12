//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelPlazaResponseCache_HitExpiryAndImmutableBytes(t *testing.T) {
	cache := newModelPlazaResponseCache()
	var loads atomic.Int32
	load := func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("fresh"), true, nil
	}

	first, err := cache.get(context.Background(), "public", load)
	require.NoError(t, err)
	first[0] = 'X'
	second, err := cache.get(context.Background(), "public", load)
	require.NoError(t, err)
	require.Equal(t, "fresh", string(second), "callers receive copies of immutable cached data")
	require.EqualValues(t, 1, loads.Load(), "second request is a cache hit")

	cache.mu.Lock()
	entry := cache.entries["public"]
	entry.expiresAt = time.Now().Add(-time.Second)
	cache.entries["public"] = entry
	cache.mu.Unlock()

	_, err = cache.get(context.Background(), "public", load)
	require.NoError(t, err)
	require.EqualValues(t, 2, loads.Load(), "expired entries load fresh data")
}

func TestModelPlazaResponseCache_SingleflightAndInvalidation(t *testing.T) {
	cache := newModelPlazaResponseCache()
	started := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int32
	load := func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		close(started)
		<-release
		return []byte("value"), true, nil
	}

	const callers = 24
	var wait sync.WaitGroup
	wait.Add(callers)
	ready := make(chan struct{}, callers)
	errors := make(chan error, callers)
	for range callers {
		go func() {
			defer wait.Done()
			ready <- struct{}{}
			_, err := cache.get(context.Background(), "shared", load)
			errors <- err
		}()
	}
	for range callers {
		<-ready
	}
	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wait.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, loads.Load(), "concurrent requests share one loader")

	cache.invalidate()
	_, err := cache.get(context.Background(), "shared", func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("updated"), true, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, loads.Load(), "invalidation makes the next request reload")
}

type observedDoneContext struct {
	context.Context
	doneObserved chan struct{}
	doneOnce     sync.Once
}

func (c *observedDoneContext) Done() <-chan struct{} {
	c.doneOnce.Do(func() { close(c.doneObserved) })
	return c.Context.Done()
}

func waitForModelPlazaFlightJoin(t *testing.T, ctx *observedDoneContext) {
	t.Helper()
	select {
	case <-ctx.doneObserved:
	case <-time.After(time.Second):
		t.Fatal("request did not reach the singleflight wait")
	}
}

func TestModelPlazaResponseCache_LeaderCancelDoesNotCancelSharedLoad(t *testing.T) {
	cache := newModelPlazaResponseCache()
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	loadStarted := make(chan struct{})
	loadContext := make(chan context.Context, 1)
	release := make(chan struct{})
	leaderResult := make(chan error, 1)
	var loads atomic.Int32
	load := func(ctx context.Context) ([]byte, bool, error) {
		loads.Add(1)
		loadContext <- ctx
		close(loadStarted)
		select {
		case <-release:
			return []byte("shared"), true, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	go func() {
		_, err := cache.get(leaderCtx, "leader-cancel", load)
		leaderResult <- err
	}()
	<-loadStarted
	leaderLoadCtx := <-loadContext

	followerCtx := &observedDoneContext{Context: context.Background(), doneObserved: make(chan struct{})}
	followerResult := make(chan struct {
		value []byte
		err   error
	}, 1)
	go func() {
		value, err := cache.get(followerCtx, "leader-cancel", load)
		followerResult <- struct {
			value []byte
			err   error
		}{value, err}
	}()
	waitForModelPlazaFlightJoin(t, followerCtx)

	cancelLeader()
	require.ErrorIs(t, <-leaderResult, context.Canceled)
	select {
	case <-leaderLoadCtx.Done():
		t.Fatal("the load context inherited the leader cancellation")
	default:
	}
	close(release)
	follower := <-followerResult
	require.NoError(t, follower.err)
	require.Equal(t, "shared", string(follower.value))
	value, err := cache.get(context.Background(), "leader-cancel", func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("unexpected"), true, nil
	})
	require.NoError(t, err)
	require.Equal(t, "shared", string(value))
	require.EqualValues(t, 1, loads.Load(), "the result loaded for the follower is cached")
}

func TestModelPlazaResponseCache_CanceledFollowerDoesNotCancelOtherWaiters(t *testing.T) {
	cache := newModelPlazaResponseCache()
	loadStarted := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int32
	load := func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		close(loadStarted)
		<-release
		return []byte("shared"), true, nil
	}
	leaderResult := make(chan error, 1)
	go func() {
		_, err := cache.get(context.Background(), "follower-cancel", load)
		leaderResult <- err
	}()
	<-loadStarted

	baseFollowerCtx, cancelFollower := context.WithCancel(context.Background())
	followerCtx := &observedDoneContext{Context: baseFollowerCtx, doneObserved: make(chan struct{})}
	followerResult := make(chan error, 1)
	go func() {
		_, err := cache.get(followerCtx, "follower-cancel", load)
		followerResult <- err
	}()
	waitForModelPlazaFlightJoin(t, followerCtx)
	cancelFollower()
	require.ErrorIs(t, <-followerResult, context.Canceled)

	otherResult := make(chan struct {
		value []byte
		err   error
	}, 1)
	otherCtx := &observedDoneContext{Context: context.Background(), doneObserved: make(chan struct{})}
	go func() {
		value, err := cache.get(otherCtx, "follower-cancel", load)
		otherResult <- struct {
			value []byte
			err   error
		}{value, err}
	}()
	waitForModelPlazaFlightJoin(t, otherCtx)
	close(release)
	require.NoError(t, <-leaderResult)
	other := <-otherResult
	require.NoError(t, other.err)
	require.Equal(t, "shared", string(other.value))
	require.EqualValues(t, 1, loads.Load())
}

func TestModelPlazaResponseCache_NonCacheableLoadRetriesImmediately(t *testing.T) {
	cache := newModelPlazaResponseCache()
	var loads atomic.Int32
	value, err := cache.get(context.Background(), "user-rate", func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("fallback"), false, nil
	})
	require.NoError(t, err)
	require.Equal(t, "fallback", string(value))
	value, err = cache.get(context.Background(), "user-rate", func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("recovered"), true, nil
	})
	require.NoError(t, err)
	require.Equal(t, "recovered", string(value))
	require.EqualValues(t, 2, loads.Load())
}

func TestModelPlazaResponseCache_DoesNotStoreLoadFinishedAfterInvalidation(t *testing.T) {
	cache := newModelPlazaResponseCache()
	started := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cache.get(context.Background(), "public", func(context.Context) ([]byte, bool, error) {
			loads.Add(1)
			close(started)
			<-release
			return []byte("old"), true, nil
		})
	}()
	<-started
	cache.invalidate()
	close(release)
	<-done

	value, err := cache.get(context.Background(), "public", func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("new"), true, nil
	})
	require.NoError(t, err)
	require.Equal(t, "new", string(value))
	require.EqualValues(t, 2, loads.Load(), "in-flight pre-invalidation data cannot repopulate cache")
}

func TestModelPlazaResponseCache_BoundedLRUEviction(t *testing.T) {
	cache := newModelPlazaResponseCache()
	for i := range modelPlazaCacheMaxEntries + 1 {
		key := strconv.Itoa(i)
		_, err := cache.get(context.Background(), key, func(context.Context) ([]byte, bool, error) { return []byte(key), true, nil })
		require.NoError(t, err)
	}
	cache.mu.Lock()
	count := len(cache.entries)
	_, firstRetained := cache.entries["0"]
	_, lastRetained := cache.entries[strconv.Itoa(modelPlazaCacheMaxEntries)]
	cache.mu.Unlock()
	require.Equal(t, modelPlazaCacheMaxEntries, count)
	require.False(t, firstRetained, "least recently used entry is evicted")
	require.True(t, lastRetained)
}

func TestModelPlazaCacheKey_IsolatesIdentityLanguageAndHiddenGroups(t *testing.T) {
	hiddenA := map[int64]struct{}{3: {}, 1: {}}
	hiddenB := map[int64]struct{}{1: {}, 4: {}}
	publicKey := modelPlazaCacheKey(false, 10, "zh-CN", "description", hiddenA)
	require.Equal(t, publicKey, modelPlazaCacheKey(false, 99, "zh-CN", "description", hiddenA), "anonymous requests share a public identity")
	require.NotEqual(t, publicKey, modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenA))
	require.NotEqual(t, modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenA), modelPlazaCacheKey(true, 11, "zh-CN", "description", hiddenA))
	require.NotEqual(t, modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenA), modelPlazaCacheKey(true, 10, "en", "description", hiddenA))
	require.NotEqual(t, modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenA), modelPlazaCacheKey(true, 10, "zh-CN", "other description", hiddenA))
	require.NotEqual(t, modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenA), modelPlazaCacheKey(true, 10, "zh-CN", "description", hiddenB))
}

func TestModelPlazaCacheKey_NormalizesSupportedLanguagesAndBoundsAnonymousCardinality(t *testing.T) {
	cache := newModelPlazaResponseCache()
	firstKey := modelPlazaCacheKey(false, 0, domain.NormalizeAcceptLanguage("zh-CN,zh;q=0.9"), "plaza", nil)
	secondKey := modelPlazaCacheKey(false, 0, domain.NormalizeAcceptLanguage("zh-CN,zh;q=0.9,en;q=0.8"), "plaza", nil)
	thirdKey := modelPlazaCacheKey(false, 0, domain.NormalizeAcceptLanguage("zh-CN,en;q=0.5"), "plaza", nil)
	require.Equal(t, firstKey, secondKey)
	require.Equal(t, firstKey, thirdKey)

	var loads atomic.Int32
	load := func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("localized"), true, nil
	}
	for _, key := range []string{firstKey, secondKey, thirdKey} {
		_, err := cache.get(context.Background(), key, load)
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, loads.Load(), "equivalent headers share the same response cache entry")

	defaultLanguageKey := modelPlazaCacheKey(false, 0, domain.NormalizeAcceptLanguage("en"), "plaza", nil)
	_, err := cache.get(context.Background(), defaultLanguageKey, load)
	require.NoError(t, err)
	for i := 1; i <= 300; i++ {
		language := domain.NormalizeAcceptLanguage("xx-rand-" + strconv.Itoa(i))
		maliciousKey := modelPlazaCacheKey(false, 0, language, "plaza", nil)
		require.Equal(t, modelPlazaCacheKey(false, 0, "", "plaza", nil), maliciousKey)
		_, err := cache.get(context.Background(), maliciousKey, load)
		require.NoError(t, err)
	}
	cache.mu.Lock()
	_, keptRealEntry := cache.entries[defaultLanguageKey]
	entryCount := len(cache.entries)
	cache.mu.Unlock()
	require.True(t, keptRealEntry, "unknown Accept-Language values cannot evict the supported English entry")
	require.Equal(t, 3, entryCount, "300 invalid language headers collapse to the single default-language entry")
}

func TestModelPlazaCacheHandle_ImmediatelyInvalidatesResponseCache(t *testing.T) {
	cache := newModelPlazaResponseCache()
	handle := service.NewModelPlazaCache()
	handle.SetOnInvalidate(cache.invalidate)
	var loads atomic.Int32
	load := func(context.Context) ([]byte, bool, error) {
		loads.Add(1)
		return []byte("value"), true, nil
	}
	_, err := cache.get(context.Background(), "user:7", load)
	require.NoError(t, err)
	handle.Invalidate()
	_, err = cache.get(context.Background(), "user:7", load)
	require.NoError(t, err)
	require.EqualValues(t, 2, loads.Load())
}

func plazaGroups() []service.PlazaGroup {
	return []service.PlazaGroup{
		{ID: 1, Name: "public-standard", Platform: "anthropic", SubscriptionType: "standard", RateMultiplier: 1},
		{ID: 2, Name: "exclusive-a", Platform: "anthropic", IsExclusive: true, RateMultiplier: 0.5},
		{ID: 3, Name: "public-subscription", Platform: "openai", SubscriptionType: "subscription", RateMultiplier: 1},
		{ID: 4, Name: "exclusive-b", Platform: "openai", IsExclusive: true, RateMultiplier: 0.8},
	}
}

func TestFilterPlazaVisibleGroups_AnonymousSeesOnlyNonExclusive(t *testing.T) {
	// 匿名(allowedExclusive == nil):仅非专属分组;订阅型公开分组照常可见(橱窗语义)。
	visible := filterPlazaVisibleGroups(plazaGroups(), nil, false)
	require.Len(t, visible, 2)
	ids := []int64{visible[0].ID, visible[1].ID}
	require.ElementsMatch(t, []int64{1, 3}, ids)
}

func TestFilterPlazaVisibleGroups_AuthedSeesGrantedExclusive(t *testing.T) {
	// 登录:非专属 + 授权的专属;未授权的专属仍不可见。
	allowed := map[int64]struct{}{2: {}}
	visible := filterPlazaVisibleGroups(plazaGroups(), allowed, false)
	require.Len(t, visible, 3)
	ids := make([]int64, 0, len(visible))
	for _, g := range visible {
		ids = append(ids, g.ID)
	}
	require.ElementsMatch(t, []int64{1, 2, 3}, ids)
}

func TestFilterPlazaVisibleGroups_AuthedEmptySetSeesNoExclusive(t *testing.T) {
	// 登录但无任何专属授权(空集合,非 nil):与匿名同样只见非专属,
	// 但语义区分要保持——空集合不能被当作 nil 匿名分支。
	visible := filterPlazaVisibleGroups(plazaGroups(), map[int64]struct{}{}, false)
	require.Len(t, visible, 2)
}

func TestFilterPlazaVisibleGroups_RestrictedUserSeesOnlyGrantedPublic(t *testing.T) {
	// 开启公开分组限制后，公开分组也必须落在授权集合内，否则用户会在广场
	// 看到自己实际绑定不了的分组。
	allowed := map[int64]struct{}{1: {}, 2: {}}
	visible := filterPlazaVisibleGroups(plazaGroups(), allowed, true)
	ids := make([]int64, 0, len(visible))
	for _, g := range visible {
		ids = append(ids, g.ID)
	}
	// 3 是未授权的公开分组，受限后不可见；4 是未授权的专属分组，一贯不可见。
	require.ElementsMatch(t, []int64{1, 2}, ids)
}

func TestFilterPlazaVisibleGroups_RestrictionDoesNotAffectAnonymous(t *testing.T) {
	// 匿名没有用户记录，限制标志无从谈起，可见性必须与未受限时一致。
	visible := filterPlazaVisibleGroups(plazaGroups(), nil, true)
	ids := make([]int64, 0, len(visible))
	for _, g := range visible {
		ids = append(ids, g.ID)
	}
	require.ElementsMatch(t, []int64{1, 3}, ids)
}

func TestModelPlazaHandler_NilSettingServiceFailsClosed404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &ModelPlazaHandler{} // settingService == nil → fail-closed
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)

	h.Get(c)

	require.Equal(t, http.StatusNotFound, w.Code)
}

type modelPlazaRuntimeSettingsRepoStub struct {
	service.SettingRepository
	values map[string]string
}

func (r *modelPlazaRuntimeSettingsRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		values[key] = r.values[key]
	}
	return values, nil
}

type modelPlazaHandlerChannelRepoStub struct {
	service.ChannelRepository
	channels []service.Channel
	calls    atomic.Int32
}

func (r *modelPlazaHandlerChannelRepoStub) ListAll(context.Context) ([]service.Channel, error) {
	r.calls.Add(1)
	channels := make([]service.Channel, len(r.channels))
	copy(channels, r.channels)
	for i := range channels {
		channels[i].GroupIDs = append([]int64(nil), channels[i].GroupIDs...)
		channels[i].ModelPricing = append([]service.ChannelModelPricing(nil), channels[i].ModelPricing...)
	}
	return channels, nil
}

type modelPlazaHandlerGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
}

func (r *modelPlazaHandlerGroupRepoStub) ListActive(context.Context) ([]service.Group, error) {
	return r.groups, nil
}

type modelPlazaHandlerUserRepoStub struct{ service.UserRepository }

func (modelPlazaHandlerUserRepoStub) GetByID(context.Context, int64) (*service.User, error) {
	return &service.User{ID: 42}, nil
}

type modelPlazaHandlerUserSubRepoStub struct {
	service.UserSubscriptionRepository
}

func (modelPlazaHandlerUserSubRepoStub) ListActiveByUserID(context.Context, int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type modelPlazaHandlerRateRepoStub struct {
	service.UserGroupRateRepository
	calls atomic.Int32
}

type modelPlazaSchedulableAccountsRepo struct {
	service.AccountRepository
	mu       sync.Mutex
	calls    int
	failNext int
	err      error
	accounts []service.Account
}

func (r *modelPlazaSchedulableAccountsRepo) ListSchedulable(context.Context) ([]service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.failNext > 0 {
		r.failNext--
		return nil, r.err
	}
	return append([]service.Account(nil), r.accounts...), nil
}

func (r *modelPlazaSchedulableAccountsRepo) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func modelPlazaGatewayService(repo service.AccountRepository) *service.GatewayService {
	return service.NewGatewayService(
		repo,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
}

func (r *modelPlazaHandlerRateRepoStub) GetByUserID(context.Context, int64) (map[int64]float64, error) {
	if r.calls.Add(1) == 1 {
		return nil, errors.New("temporary database error")
	}
	return map[int64]float64{10: 0.4}, nil
}

func modelPlazaHandlerContext(authenticated bool) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
	if authenticated {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	}
	return w, c
}

func TestModelPlazaHandler_DescriptionChangeUsesFreshCacheEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingsRepo := &modelPlazaRuntimeSettingsRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled:     "true",
		service.SettingKeyModelPlazaDescription: "old description",
	}}
	channels := &modelPlazaHandlerChannelRepoStub{}
	groups := &modelPlazaHandlerGroupRepoStub{}
	h := NewModelPlazaHandler(
		service.NewModelPlazaService(channels, groups, nil, nil, nil),
		nil,
		service.NewSettingService(settingsRepo, &config.Config{}),
		nil,
	)

	firstWriter, firstContext := modelPlazaHandlerContext(false)
	h.Get(firstContext)
	require.Equal(t, http.StatusOK, firstWriter.Code)
	require.Contains(t, firstWriter.Body.String(), "old description")

	settingsRepo.values[service.SettingKeyModelPlazaDescription] = "new description"
	secondWriter, secondContext := modelPlazaHandlerContext(false)
	h.Get(secondContext)
	require.Equal(t, http.StatusOK, secondWriter.Code)
	require.Contains(t, secondWriter.Body.String(), "new description")
	require.EqualValues(t, 2, channels.calls.Load(), "a changed description must use a distinct cache key")
}

func TestModelPlazaHandler_NilResponseCacheLoadsDirectly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingsRepo := &modelPlazaRuntimeSettingsRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled: "true",
	}}
	h := NewModelPlazaHandler(
		service.NewModelPlazaService(&modelPlazaHandlerChannelRepoStub{}, &modelPlazaHandlerGroupRepoStub{}, nil, nil, nil),
		nil,
		service.NewSettingService(settingsRepo, &config.Config{}),
		nil,
	)
	h.cache = nil
	writer, context := modelPlazaHandlerContext(false)

	h.Get(context)

	require.Equal(t, http.StatusOK, writer.Code)
	require.Contains(t, writer.Body.String(), `"groups":[]`)
}

func TestModelPlazaHandler_RateLookupFailureDoesNotCacheFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingsRepo := &modelPlazaRuntimeSettingsRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled: "true",
	}}
	inputPrice, outputPrice := 3e-6, 15e-6
	channels := &modelPlazaHandlerChannelRepoStub{channels: []service.Channel{{
		ID: 1, Name: "main", Status: service.StatusActive, GroupIDs: []int64{10},
		ModelPricing: []service.ChannelModelPricing{{
			Platform: service.PlatformAnthropic, Models: []string{"claude-sonnet"},
			InputPrice: &inputPrice, OutputPrice: &outputPrice,
		}},
	}}}
	groups := &modelPlazaHandlerGroupRepoStub{groups: []service.Group{{
		ID: 10, Name: "public", Platform: service.PlatformAnthropic, RateMultiplier: 1,
	}}}
	rates := &modelPlazaHandlerRateRepoStub{}
	apiKeys := service.NewAPIKeyService(
		nil, modelPlazaHandlerUserRepoStub{}, nil, modelPlazaHandlerUserSubRepoStub{}, rates, nil, &config.Config{},
	)
	h := NewModelPlazaHandler(
		service.NewModelPlazaService(channels, groups, nil, nil, nil),
		apiKeys,
		service.NewSettingService(settingsRepo, &config.Config{}),
		nil,
	)

	firstWriter, firstContext := modelPlazaHandlerContext(true)
	h.Get(firstContext)
	require.Equal(t, http.StatusOK, firstWriter.Code)
	require.NotContains(t, firstWriter.Body.String(), "user_rate_multiplier")

	secondWriter, secondContext := modelPlazaHandlerContext(true)
	h.Get(secondContext)
	require.Equal(t, http.StatusOK, secondWriter.Code)
	require.Contains(t, secondWriter.Body.String(), `"user_rate_multiplier":0.4`)
	require.EqualValues(t, 2, rates.calls.Load())
	require.EqualValues(t, 2, channels.calls.Load(), "the degraded response must not be cached")
}

func TestModelPlazaHandler_ConcurrentGetsUseIndependentModelSnapshots(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingsRepo := &modelPlazaRuntimeSettingsRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled: "true",
	}}
	channels := &modelPlazaHandlerChannelRepoStub{channels: []service.Channel{{
		ID: 1, Name: "catalog", Status: service.StatusActive, GroupIDs: []int64{45},
		ModelPricing: []service.ChannelModelPricing{{
			Platform: service.PlatformOpenAI, Models: []string{"gpt-image-2.6"},
		}},
	}}}
	groups := &modelPlazaHandlerGroupRepoStub{groups: []service.Group{{
		ID: 45, Name: "Image", Platform: service.PlatformOpenAI, RateMultiplier: 1,
	}}}
	accounts := &modelPlazaSchedulableAccountsRepo{accounts: []service.Account{{
		ID: 1, Platform: service.PlatformOpenAI, GroupIDs: []int64{45},
	}}}
	h := NewModelPlazaHandler(
		service.NewModelPlazaService(channels, groups, nil, nil, nil), nil,
		service.NewSettingService(settingsRepo, &config.Config{}),
		modelPlazaGatewayService(accounts),
	)
	// Disable the response cache so each request independently prepares its own
	// account model snapshot while sharing only the immutable gateway service.
	h.cache = nil

	const requests = 12
	var wait sync.WaitGroup
	errCh := make(chan error, requests)
	for i := range requests {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			writer, ctx := modelPlazaHandlerContext(false)
			ctx.Request.Header.Set("Accept-Language", fmt.Sprintf("en-US,en;q=0.%d", i+1))
			h.Get(ctx)
			if writer.Code != http.StatusOK || !strings.Contains(writer.Body.String(), "gpt-image-2.6") {
				errCh <- fmt.Errorf("request %d returned status %d or omitted channel model: %s", i, writer.Code, writer.Body.String())
			}
		}(i)
	}
	wait.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
	require.Equal(t, requests, accounts.callCount())
}

func TestModelPlazaHandler_AccountLookupFailureIsNotCachedAsCapabilities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	failure := errors.New("temporary account database error")
	settingsRepo := &modelPlazaRuntimeSettingsRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled: "true",
	}}
	groups := &modelPlazaHandlerGroupRepoStub{groups: []service.Group{{
		ID: 45, Name: "GPT", Platform: service.PlatformOpenAI, RateMultiplier: 1,
	}}}
	accounts := &modelPlazaSchedulableAccountsRepo{
		failNext: 1,
		err:      failure,
		accounts: []service.Account{{ID: 1, Platform: service.PlatformOpenAI, GroupIDs: []int64{45}}},
	}
	apiKeys := service.NewAPIKeyService(
		nil, modelPlazaHandlerUserRepoStub{}, groups, modelPlazaHandlerUserSubRepoStub{}, nil, nil, &config.Config{},
	)
	NewModelPlazaHandler(
		service.NewModelPlazaService(&modelPlazaHandlerChannelRepoStub{}, groups, nil, nil, nil),
		apiKeys,
		service.NewSettingService(settingsRepo, &config.Config{}),
		modelPlazaGatewayService(accounts),
	)
	t.Cleanup(func() { service.InvalidateGroupModelCapabilitiesCache() })

	_, err := apiKeys.GetAvailableGroups(context.Background(), 42)
	require.ErrorIs(t, err, failure)
	available, err := apiKeys.GetAvailableGroups(context.Background(), 42)
	require.NoError(t, err)
	require.Len(t, available, 1)
	require.NotEmpty(t, available[0].RoutableModels)
	require.Contains(t, available[0].ModelFamilies, "openai-chat")
	require.Equal(t, 2, accounts.callCount(), "failed account reads must not cache an empty capability catalog")
}

func TestToModelPlazaGroupDTO_UserRateAndFieldWhitelist(t *testing.T) {
	g := service.PlazaGroup{
		ID: 2, Name: "vip", Description: "d", Platform: "anthropic",
		SubscriptionType: "standard", RateMultiplier: 1, IsExclusive: true,
		VideoRateIndependent: true, VideoRateMultiplier: 0.7,
		Models: []service.PlazaModel{{
			Name:     "claude-sonnet",
			Platform: "anthropic",
			Pricing: &service.ChannelModelPricing{
				BillingMode: service.BillingModeToken,
				InputPrice:  testPtr(3e-6),
			},
			OfficialPricing: &service.PlazaOfficialPricing{
				InputPrice:     testPtr(3e-6),
				CacheReadPrice: testPtr(3e-7),
			},
		}},
	}

	// 有专属倍率:user_rate_multiplier 序列化输出
	dto := toModelPlazaGroupDTO(&g, map[int64]float64{2: 0.5})
	raw, err := json.Marshal(dto)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))

	for _, key := range []string{
		"id", "name", "description", "platform", "subscription_type",
		"rate_multiplier", "user_rate_multiplier", "is_exclusive", "models",
		"peak_rate_enabled", "peak_start", "peak_end", "peak_rate_multiplier",
		"image_rate_independent", "image_rate_multiplier", "long_context_pricing_enabled",
		"video_rate_independent", "video_rate_multiplier",
	} {
		_, exists := decoded[key]
		require.Truef(t, exists, "plaza group DTO must expose %q", key)
	}
	require.InDelta(t, 0.5, decoded["user_rate_multiplier"].(float64), 1e-9)
	require.Equal(t, true, decoded["video_rate_independent"])
	require.Equal(t, 0.7, decoded["video_rate_multiplier"])

	// 模型条目:pricing + official_pricing 并存;official 缺失字段输出 null 而非省略
	models := decoded["models"].([]any)
	require.Len(t, models, 1)
	model := models[0].(map[string]any)
	require.Contains(t, model, "pricing")
	require.Contains(t, model, "official_pricing")
	official := model["official_pricing"].(map[string]any)
	require.Contains(t, official, "input_price")
	require.Contains(t, official, "cache_read_price")
	_, has1h := official["cache_write_1h_price"]
	require.False(t, has1h, "1h 缓存写价为 nil 时应 omitempty")
	_, hasOfficialIntervals := official["intervals"]
	require.False(t, hasOfficialIntervals, "官方无阶梯时 intervals 应 omitempty")
	_, hasBasis := model["long_context_basis"]
	require.False(t, hasBasis, "单档模型不输出 long_context_basis")
	_, hasTimePricing := model["time_pricing"]
	require.False(t, hasTimePricing, "无分时时不输出 time_pricing")

	// 无专属倍率:user_rate_multiplier 整个字段省略
	dtoNoRate := toModelPlazaGroupDTO(&g, nil)
	rawNoRate, err := json.Marshal(dtoNoRate)
	require.NoError(t, err)
	var decodedNoRate map[string]any
	require.NoError(t, json.Unmarshal(rawNoRate, &decodedNoRate))
	_, hasRate := decodedNoRate["user_rate_multiplier"]
	require.False(t, hasRate, "无专属倍率时 user_rate_multiplier 应 omitempty")
}

func TestToModelPlazaOfficialPricing_NilPassthrough(t *testing.T) {
	require.Nil(t, toModelPlazaOfficialPricing(nil))
}

func TestToModelPlazaGroupDTO_LongContextTiersAndBasis(t *testing.T) {
	maxTokens := 272000
	g := service.PlazaGroup{
		ID: 3, Name: "ladder", Platform: "openai", SubscriptionType: "standard", RateMultiplier: 1,
		LongContextPricingEnabled: true,
		Models: []service.PlazaModel{{
			Name:     "gpt-5.4",
			Platform: "openai",
			Pricing: &service.ChannelModelPricing{
				BillingMode: service.BillingModeToken,
				InputPrice:  testPtr(2.5e-6),
				Intervals: []service.PricingInterval{
					{MinTokens: 0, MaxTokens: &maxTokens, TierLabel: "≤272K", InputPrice: testPtr(2.5e-6)},
					{MinTokens: 272000, TierLabel: ">272K", InputPrice: testPtr(5e-6)},
				},
			},
			OfficialPricing: &service.PlazaOfficialPricing{
				InputPrice: testPtr(2.5e-6),
				Intervals: []service.PricingInterval{
					{MinTokens: 0, MaxTokens: &maxTokens, TierLabel: "≤272K", InputPrice: testPtr(2.5e-6)},
					{MinTokens: 272000, TierLabel: ">272K", InputPrice: testPtr(5e-6)},
				},
			},
			LongContextBasis: service.ContextPricingBasisWholeRequest,
		}},
	}

	raw, err := json.Marshal(toModelPlazaGroupDTO(&g, nil))
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, true, decoded["long_context_pricing_enabled"])

	model := decoded["models"].([]any)[0].(map[string]any)
	require.Equal(t, "whole_request", model["long_context_basis"])

	pricing := model["pricing"].(map[string]any)
	paidTiers := pricing["intervals"].([]any)
	require.Len(t, paidTiers, 2)
	require.Equal(t, ">272K", paidTiers[1].(map[string]any)["tier_label"])

	official := model["official_pricing"].(map[string]any)
	officialTiers := official["intervals"].([]any)
	require.Len(t, officialTiers, 2)
	first := officialTiers[0].(map[string]any)
	require.Equal(t, "≤272K", first["tier_label"])
	require.InDelta(t, 272000, first["max_tokens"].(float64), 0)
	require.Contains(t, first, "cache_write_price", "区间 DTO 字段齐全（nil 输出 null）")
}

func testPtr(v float64) *float64 { return &v }

func TestToModelPlazaGroupDTO_TimePricing(t *testing.T) {
	g := service.PlazaGroup{
		ID: 4, Name: "cn", Platform: "deepseek", SubscriptionType: "standard", RateMultiplier: 1,
		Models: []service.PlazaModel{{
			Name:     "deepseek-chat",
			Platform: "deepseek",
			Pricing:  &service.ChannelModelPricing{BillingMode: service.BillingModeToken, InputPrice: testPtr(0.28e-6)},
			TimePricing: &service.TimePricingSchedule{Timezone: "Asia/Shanghai", Periods: []service.TimePricingPeriod{
				{StartTime: "00:30", EndTime: "08:30", Multiplier: 0.5},
			}},
		}, {
			Name:     "deepseek-reasoner",
			Platform: "deepseek",
			Pricing:  &service.ChannelModelPricing{BillingMode: service.BillingModeToken, InputPrice: testPtr(0.56e-6)},
			TimePricing: &service.TimePricingSchedule{Timezone: "Asia/Shanghai", WeekdaysOnly: true, Periods: []service.TimePricingPeriod{
				{StartTime: "00:30", EndTime: "08:30", Multiplier: 0.5},
			}},
		}},
	}
	raw, err := json.Marshal(toModelPlazaGroupDTO(&g, nil))
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	model := decoded["models"].([]any)[0].(map[string]any)
	tp := model["time_pricing"].(map[string]any)
	require.Equal(t, "Asia/Shanghai", tp["timezone"])
	_, hasWeekdaysOnly := tp["weekdays_only"]
	require.False(t, hasWeekdaysOnly, "未开启仅工作日时字段省略")
	periods := tp["periods"].([]any)
	require.Len(t, periods, 1)
	first := periods[0].(map[string]any)
	require.Equal(t, "00:30", first["start_time"])
	require.Equal(t, "08:30", first["end_time"])
	require.InDelta(t, 0.5, first["multiplier"].(float64), 1e-12)

	weekdaysModel := decoded["models"].([]any)[1].(map[string]any)
	weekdaysTP := weekdaysModel["time_pricing"].(map[string]any)
	require.Equal(t, true, weekdaysTP["weekdays_only"])
}

func TestFilterPlazaVisibleGroups_SubscribedExclusiveGroup(t *testing.T) {
	groups := []service.PlazaGroup{
		{ID: 42, IsExclusive: true, SubscriptionType: "subscription"},
		{ID: 43, IsExclusive: true, SubscriptionType: "subscription"},
		{ID: 44, IsExclusive: true, SubscriptionType: "standard"},
	}
	require.Empty(t, filterPlazaVisibleGroups(groups, nil, false))
	for _, restricted := range []bool{false, true} {
		visible := filterPlazaVisibleGroups(groups, map[int64]struct{}{42: {}}, restricted)
		require.Len(t, visible, 1)
		require.Equal(t, int64(42), visible[0].ID)
	}
}

type plazaVarySettingRepo struct{ service.SettingRepository }

func (plazaVarySettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{service.SettingKeyModelPlazaEnabled: "true"}, nil
}

type plazaVaryChannelRepo struct{ service.ChannelRepository }

func (plazaVaryChannelRepo) ListAll(context.Context) ([]service.Channel, error) { return nil, nil }

type plazaVaryGroupRepo struct{ service.GroupRepository }

func (plazaVaryGroupRepo) ListActive(context.Context) ([]service.Group, error) { return nil, nil }

func TestModelPlazaHandler_VaryKeepsCORSOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewModelPlazaHandler(
		service.NewModelPlazaService(plazaVaryChannelRepo{}, plazaVaryGroupRepo{}, nil, nil, nil),
		nil,
		service.NewSettingService(plazaVarySettingRepo{}, &config.Config{}),
		nil,
	)
	r := gin.New()
	r.Use(middleware.CORS(config.CORSConfig{AllowedOrigins: []string{"https://a.example", "https://b.example"}}))
	r.GET("/api/v1/model-plaza", h.Get)

	for _, origin := range []string{"https://a.example", "https://b.example"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Accept-Language", "en")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, origin, w.Header().Get("Access-Control-Allow-Origin"))
		// 共享缓存需同时按来源与语言区分，否则 A 来源的响应可能被复用给 B。
		require.Equal(t, []string{"Origin", "Accept-Language"}, w.Header().Values("Vary"))
	}
}
