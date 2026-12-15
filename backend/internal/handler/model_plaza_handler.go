package handler

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	modelPlazaCacheTTL        = 45 * time.Second
	modelPlazaCacheMaxEntries = 256
	modelPlazaLoadTimeout     = 15 * time.Second
)

type modelPlazaCacheEntry struct {
	response  []byte
	expiresAt time.Time
	lastUsed  uint64
}

// modelPlazaResponseCache stores serialized response bytes. Keeping the JSON
// bytes immutable prevents callers and concurrent encoders from sharing mutable
// slices, maps, or pricing pointers.
type modelPlazaResponseCache struct {
	mu         sync.Mutex
	entries    map[string]modelPlazaCacheEntry
	sequence   uint64
	generation uint64
	flight     singleflight.Group
}

func newModelPlazaResponseCache() *modelPlazaResponseCache {
	return &modelPlazaResponseCache{entries: make(map[string]modelPlazaCacheEntry)}
}

func (c *modelPlazaResponseCache) invalidate() {
	c.mu.Lock()
	c.entries = make(map[string]modelPlazaCacheEntry)
	c.generation++
	c.mu.Unlock()
}

func (c *modelPlazaResponseCache) get(
	ctx context.Context,
	key string,
	load func(context.Context) ([]byte, bool, error),
) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now()
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok && now.Before(entry.expiresAt) {
		c.sequence++
		entry.lastUsed = c.sequence
		c.entries[key] = entry
		out := append([]byte(nil), entry.response...)
		c.mu.Unlock()
		return out, nil
	}
	delete(c.entries, key)
	generation := c.generation
	c.mu.Unlock()

	flightKey := key + ":generation:" + strconv.FormatUint(generation, 10)
	resultCh := c.flight.DoChan(flightKey, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelPlazaLoadTimeout)
		defer cancel()

		// Recheck after joining singleflight. Another caller may have populated it.
		c.mu.Lock()
		if entry, ok := c.entries[key]; ok && time.Now().Before(entry.expiresAt) {
			out := append([]byte(nil), entry.response...)
			c.mu.Unlock()
			return out, nil
		}
		c.mu.Unlock()

		response, cacheable, err := load(loadCtx)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		if cacheable && c.generation == generation {
			c.sequence++
			c.entries[key] = modelPlazaCacheEntry{
				response:  append([]byte(nil), response...),
				expiresAt: time.Now().Add(modelPlazaCacheTTL),
				lastUsed:  c.sequence,
			}
			if len(c.entries) > modelPlazaCacheMaxEntries {
				c.evictOldestLocked()
			}
		}
		c.mu.Unlock()
		return response, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		loaded, ok := result.Val.([]byte)
		if !ok {
			return nil, errors.New("model plaza cache returned unexpected value")
		}
		return append([]byte(nil), loaded...), nil
	}
}

func (c *modelPlazaResponseCache) evictOldestLocked() {
	var oldestKey string
	var oldest uint64
	for key, entry := range c.entries {
		if oldestKey == "" || entry.lastUsed < oldest {
			oldestKey, oldest = key, entry.lastUsed
		}
	}
	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

// ModelPlazaHandler 处理「模型广场」查询。
//
// 广场路由挂 OptionalJWT 中间件：匿名可访问（除非 require_auth 开启），带 token 则
// 识别用户。可见性规则（橱窗语义，与「可用渠道」的可绑定语义不同）：
//   - 匿名：仅非专属分组（订阅型照常展示）；
//   - 登录：非专属分组 + user_allowed_groups 授权或持有有效订阅的专属分组；
//     若该用户开启了公开分组限制，则公开分组同样需要落在授权集合内。
type ModelPlazaHandler struct {
	plazaService   *service.ModelPlazaService
	apiKeyService  *service.APIKeyService
	settingService *service.SettingService
	modelLister    service.PlazaGroupModelLister
	cache          *modelPlazaResponseCache
}

// NewModelPlazaHandler 创建模型广场 handler。
func NewModelPlazaHandler(
	plazaService *service.ModelPlazaService,
	apiKeyService *service.APIKeyService,
	settingService *service.SettingService,
	gatewayService *service.GatewayService,
	cacheHandles ...*service.ModelPlazaCache,
) *ModelPlazaHandler {
	cache := newModelPlazaResponseCache()
	cacheHandle := service.NewModelPlazaCache()
	if len(cacheHandles) > 0 && cacheHandles[0] != nil {
		cacheHandle = cacheHandles[0]
	}
	cacheHandle.SetOnInvalidate(cache.invalidate)
	service.RegisterModelPlazaCache(cacheHandle)
	if apiKeyService != nil && plazaService != nil {
		apiKeyService.SetGroupModelCapabilitiesLoader(func(ctx context.Context) (map[int64]service.GroupModelCapabilities, error) {
			groups, err := plazaService.ListGroupModelCapabilities(ctx, &plazaGatewayModelLister{gatewayService: gatewayService})
			if err != nil {
				return nil, err
			}
			return groups, nil
		})
	}
	h := &ModelPlazaHandler{
		plazaService:   plazaService,
		apiKeyService:  apiKeyService,
		settingService: settingService,
		cache:          cache,
	}
	if gatewayService != nil {
		h.modelLister = &plazaGatewayModelLister{gatewayService: gatewayService}
	}
	return h
}

// plazaGatewayModelLister 按 /v1/models 的口径为未挂渠道的分组枚举模型：
// 账号映射键 → 平台默认列表（Anthropic 取并集）→ 分组模型白名单。
// 分组平台没有可调度账号时返回 nil，广场不展示该分组。
type plazaGatewayModelLister struct {
	gatewayService *service.GatewayService
}

func (*plazaGatewayModelLister) ListGroupModelIDs(context.Context, *service.Group) []string {
	return nil
}

func (l *plazaGatewayModelLister) PrepareGroupModelIDs(ctx context.Context, groups []service.Group) (service.PlazaGroupModelLister, error) {
	if l == nil || l.gatewayService == nil {
		return nil, nil
	}
	models, err := l.gatewayService.ListSchedulableModelsByGroup(ctx, groups)
	if err != nil {
		return nil, err
	}
	return plazaGatewayModelSnapshot{modelsByGroup: models}, nil
}

type plazaGatewayModelSnapshot struct {
	modelsByGroup map[int64][]string
}

func (l plazaGatewayModelSnapshot) ListGroupModelIDs(_ context.Context, g *service.Group) []string {
	if g == nil {
		return nil
	}
	available, schedulable := l.modelsByGroup[g.ID]
	if !schedulable {
		return nil
	}
	models := modelListingSource(g.Platform, available, defaultModelIDsForPlatform(g.Platform))
	if g.ModelAllowlistEnabled() {
		models = g.ModelAllowlist.FilterForListing(models)
	}
	return models
}

// modelPlazaOfficialPricing 官方参考价（USD per token，与计费目录同源）。
type modelPlazaOfficialPricing struct {
	InputPrice         *float64 `json:"input_price"`
	OutputPrice        *float64 `json:"output_price"`
	CacheWritePrice    *float64 `json:"cache_write_price"`
	CacheWrite1hPrice  *float64 `json:"cache_write_1h_price,omitempty"`
	CacheWrite12hPrice *float64 `json:"cache_write_12h_price,omitempty"`
	CacheReadPrice     *float64 `json:"cache_read_price"`
	// Intervals 官方长上下文阶梯，仅多档模型给出。
	Intervals []userPricingIntervalDTO `json:"intervals,omitempty"`
}

// modelPlazaTimePricingPeriod 分时倍率时段（配置时区当天 [start, end)）。
type modelPlazaTimePricingPeriod struct {
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Multiplier float64 `json:"multiplier"`
}

// modelPlazaTimePricing 计费会生效的分时倍率（仅倍率 ≠ 1 的时段）。
// WeekdaysOnly 为 true 时时段仅周一至周五生效，周末整天按标准价计费。
type modelPlazaTimePricing struct {
	Timezone     string                        `json:"timezone"`
	WeekdaysOnly bool                          `json:"weekdays_only,omitempty"`
	Periods      []modelPlazaTimePricingPeriod `json:"periods"`
}

// modelPlazaModel 广场模型条目：实收口径展示定价（白名单形态）+ 官方参考价。
type modelPlazaModel struct {
	Name            string                     `json:"name"`
	Platform        string                     `json:"platform"`
	Pricing         *userSupportedModelPricing `json:"pricing"`
	OfficialPricing *modelPlazaOfficialPricing `json:"official_pricing"`
	// LongContextBasis 多档时的计价基准："whole_request"（整单按档）| "marginal"（仅超出部分）。
	LongContextBasis string `json:"long_context_basis,omitempty"`
	// TimePricing 分时倍率时段，落在时段内的请求整单乘倍率；无分时省略。
	TimePricing *modelPlazaTimePricing `json:"time_pricing,omitempty"`
}

// modelPlazaGroup 广场分组条目（白名单字段）。
type modelPlazaGroup struct {
	ID                 int64    `json:"id"`
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	Platform           string   `json:"platform"`
	SubscriptionType   string   `json:"subscription_type"`
	RateMultiplier     float64  `json:"rate_multiplier"`
	UserRateMultiplier *float64 `json:"user_rate_multiplier,omitempty"`
	PeakRateEnabled    bool     `json:"peak_rate_enabled"`
	PeakStart          string   `json:"peak_start"`
	PeakEnd            string   `json:"peak_end"`
	PeakRateMultiplier float64  `json:"peak_rate_multiplier"`
	IsExclusive        bool     `json:"is_exclusive"`
	// 生图独立倍率：为 true 时图片计费模型的实付倍率取 ImageRateMultiplier，
	// 不取分组/用户专属倍率。
	ImageRateIndependent bool    `json:"image_rate_independent"`
	ImageRateMultiplier  float64 `json:"image_rate_multiplier"`
	VideoRateIndependent bool    `json:"video_rate_independent"`
	VideoRateMultiplier  float64 `json:"video_rate_multiplier"`
	// 分组是否启用长上下文阶梯计费；关闭时模型实付列只展示最低档/基础价。
	LongContextPricingEnabled bool              `json:"long_context_pricing_enabled"`
	Models                    []modelPlazaModel `json:"models"`
}

// modelPlazaResponse 广场页响应。
type modelPlazaResponse struct {
	Description string            `json:"description"`
	Groups      []modelPlazaGroup `json:"groups"`
}

// Get 返回模型广场数据。
// GET /api/v1/model-plaza
func (h *ModelPlazaHandler) Get(c *gin.Context) {
	if h.settingService == nil {
		response.NotFound(c, "Model plaza is not enabled")
		return
	}
	rt := h.settingService.GetModelPlazaRuntime(c.Request.Context())
	if !rt.Enabled {
		response.NotFound(c, "Model plaza is not enabled")
		return
	}

	subject, authed := middleware.GetAuthSubjectFromContext(c)
	if rt.RequireAuth && !authed {
		response.Unauthorized(c, "Authentication required")
		return
	}

	language := domain.NormalizeAcceptLanguage(c.GetHeader("Accept-Language"))
	data, err := h.plazaData(c.Request.Context(), rt, authed, subject.UserID, language)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// 广场可匿名访问，分组文案随请求语言变化，提示中间缓存按语言区分。
	// 追加而非覆盖：CORS 中间件已为具体来源写入 Vary: Origin。
	c.Writer.Header().Add("Vary", "Accept-Language")
	c.Data(http.StatusOK, "application/json; charset=utf-8", data)
}

func (h *ModelPlazaHandler) plazaData(ctx context.Context, rt service.ModelPlazaRuntime, authed bool, uid int64, language string) ([]byte, error) {
	key := modelPlazaCacheKey(authed, uid, language, rt.Description, rt.HiddenGroupIDs)
	load := func(ctx context.Context) ([]byte, bool, error) {
		groups, err := h.plazaService.ListGroupsFiltered(ctx, h.modelLister, rt.HiddenGroupIDs)
		if err != nil {
			return nil, false, err
		}
		// allowedGroups == nil 表示匿名；登录用户恒为非 nil（可能为空集合）。
		var allowedGroups map[int64]struct{}
		var restrictPublicGroups bool
		var userRates map[int64]float64
		cacheable := true
		if authed {
			allowedGroups, restrictPublicGroups, err = h.apiKeyService.GetUserGroupVisibility(ctx, uid)
			if err != nil {
				return nil, false, err
			}
			userRates, err = h.apiKeyService.GetUserGroupRates(ctx, uid)
			if err != nil {
				slog.Warn("model_plaza_user_rates_failed", "error", err, "user_id", uid)
				userRates = nil
				cacheable = false
			}
		}
		visible := filterPlazaVisibleGroups(groups, allowedGroups, restrictPublicGroups)
		out := toLocalizedModelPlazaGroups(visible, userRates, language)
		data, err := json.Marshal(response.Response{Code: 0, Message: "success", Data: modelPlazaResponse{
			Description: rt.Description,
			Groups:      out,
		}})
		return data, cacheable, err
	}
	var data []byte
	var err error
	if h.cache == nil {
		data, _, err = load(ctx)
	} else {
		data, err = h.cache.get(ctx, key, load)
	}
	return data, err
}

func modelPlazaCacheKey(authed bool, userID int64, language, description string, hidden map[int64]struct{}) string {
	ids := make([]int64, 0, len(hidden))
	for id := range hidden {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	h := sha256.New()
	writeString := func(value string) {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		_, _ = h.Write(length[:])
		_, _ = h.Write([]byte(value))
	}
	writeString(language)
	writeString(description)
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(ids)))
	_, _ = h.Write(count[:])
	for _, id := range ids {
		var encodedID [8]byte
		binary.BigEndian.PutUint64(encodedID[:], uint64(id))
		_, _ = h.Write(encodedID[:])
	}
	identity := "anonymous"
	if authed {
		identity = "user:" + strconv.FormatInt(userID, 10)
	}
	return identity + ":" + hex.EncodeToString(h.Sum(nil))
}

// filterPlazaVisibleGroups 按登录态裁剪分组可见性。
// allowedGroups == nil 表示匿名（仅非专属）；非 nil 包含普通授权及有效订阅分组。
// restrictPublicGroups 为 true 时，公开分组也必须落在 allowedGroups 内，否则用户会
// 在广场看到自己实际绑定不了的分组。
func filterPlazaVisibleGroups(
	groups []service.PlazaGroup,
	allowedGroups map[int64]struct{},
	restrictPublicGroups bool,
) []service.PlazaGroup {
	visible := make([]service.PlazaGroup, 0, len(groups))
	for _, g := range groups {
		if g.IsExclusive || (restrictPublicGroups && allowedGroups != nil) {
			if allowedGroups == nil {
				continue
			}
			if _, ok := allowedGroups[g.ID]; !ok {
				continue
			}
		}
		visible = append(visible, g)
	}
	return visible
}

// toLocalizedModelPlazaGroups 转换可见分组，并把名称与描述换成请求首选语言的版本。
func toLocalizedModelPlazaGroups(visible []service.PlazaGroup, userRates map[int64]float64, language string) []modelPlazaGroup {
	out := make([]modelPlazaGroup, 0, len(visible))
	for i := range visible {
		group := toModelPlazaGroupDTO(&visible[i], userRates)
		group.Name, group.Description = visible[i].I18n.LocalizeLanguage(language, group.Name, group.Description)
		out = append(out, group)
	}
	return out
}

// toModelPlazaGroupDTO 将 service 层广场分组映射为白名单 DTO,并合并用户专属倍率。
func toModelPlazaGroupDTO(g *service.PlazaGroup, userRates map[int64]float64) modelPlazaGroup {
	models := make([]modelPlazaModel, 0, len(g.Models))
	for i := range g.Models {
		m := &g.Models[i]
		models = append(models, modelPlazaModel{
			Name:             m.Name,
			Platform:         m.Platform,
			Pricing:          toUserPricing(m.Pricing),
			OfficialPricing:  toModelPlazaOfficialPricing(m.OfficialPricing),
			LongContextBasis: string(m.LongContextBasis),
			TimePricing:      toModelPlazaTimePricing(m.TimePricing),
		})
	}
	dto := modelPlazaGroup{
		ID:                        g.ID,
		Name:                      g.Name,
		Description:               g.Description,
		Platform:                  g.Platform,
		SubscriptionType:          g.SubscriptionType,
		RateMultiplier:            g.RateMultiplier,
		PeakRateEnabled:           g.PeakRateEnabled,
		PeakStart:                 g.PeakStart,
		PeakEnd:                   g.PeakEnd,
		PeakRateMultiplier:        g.PeakRateMultiplier,
		IsExclusive:               g.IsExclusive,
		ImageRateIndependent:      g.ImageRateIndependent,
		ImageRateMultiplier:       g.ImageRateMultiplier,
		VideoRateIndependent:      g.VideoRateIndependent,
		VideoRateMultiplier:       g.VideoRateMultiplier,
		LongContextPricingEnabled: g.LongContextPricingEnabled,
		Models:                    models,
	}
	if rate, ok := userRates[g.ID]; ok {
		dto.UserRateMultiplier = &rate
	}
	return dto
}

// toModelPlazaTimePricing 转换分时倍率；nil 透传（JSON 省略）。
func toModelPlazaTimePricing(p *service.TimePricingSchedule) *modelPlazaTimePricing {
	if p == nil || len(p.Periods) == 0 {
		return nil
	}
	periods := make([]modelPlazaTimePricingPeriod, 0, len(p.Periods))
	for _, period := range p.Periods {
		periods = append(periods, modelPlazaTimePricingPeriod{
			StartTime:  period.StartTime,
			EndTime:    period.EndTime,
			Multiplier: period.Multiplier,
		})
	}
	return &modelPlazaTimePricing{Timezone: p.Timezone, WeekdaysOnly: p.WeekdaysOnly, Periods: periods}
}

// toModelPlazaOfficialPricing 转换官方参考价；nil 透传（前端显示 "-"）。
func toModelPlazaOfficialPricing(p *service.PlazaOfficialPricing) *modelPlazaOfficialPricing {
	if p == nil {
		return nil
	}
	return &modelPlazaOfficialPricing{
		InputPrice:         p.InputPrice,
		OutputPrice:        p.OutputPrice,
		CacheWritePrice:    p.CacheWritePrice,
		CacheWrite1hPrice:  p.CacheWrite1hPrice,
		CacheWrite12hPrice: p.CacheWrite12hPrice,
		CacheReadPrice:     p.CacheReadPrice,
		Intervals:          toUserPricingIntervals(p.Intervals),
	}
}
