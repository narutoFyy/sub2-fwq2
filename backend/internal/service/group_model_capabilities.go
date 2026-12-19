package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

const groupModelCapabilitiesTTL = 45 * time.Second

// GroupModelCapabilities describes the routable models and conflict families
// derived from the current group model catalog.
type GroupModelCapabilities struct {
	Models   []string
	Families []string
}

// GroupModelCapabilitiesLoader loads model data for all groups in one catalog
// pass. Implementations should batch account-derived model lookups.
type GroupModelCapabilitiesLoader func(context.Context) (map[int64]GroupModelCapabilities, error)

type groupModelCapabilitiesSnapshot struct {
	groups     map[int64]GroupModelCapabilities
	expiresAt  time.Time
	generation uint64
}

type groupModelCapabilitiesCache struct {
	mu         sync.Mutex
	loader     GroupModelCapabilitiesLoader
	snapshot   *groupModelCapabilitiesSnapshot
	generation uint64
	flight     singleflight.Group
}

var activeGroupModelCapabilitiesCache atomic.Pointer[groupModelCapabilitiesCache]

func newGroupModelCapabilitiesCache(loader GroupModelCapabilitiesLoader) *groupModelCapabilitiesCache {
	return &groupModelCapabilitiesCache{loader: loader}
}

func (c *groupModelCapabilitiesCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.generation++
	c.snapshot = nil
	c.mu.Unlock()
}

func (c *groupModelCapabilitiesCache) get(ctx context.Context) (map[int64]GroupModelCapabilities, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.loader == nil {
		return nil, nil
	}
	c.mu.Lock()
	if c.snapshot != nil && time.Now().Before(c.snapshot.expiresAt) {
		groups := cloneGroupModelCapabilities(c.snapshot.groups)
		c.mu.Unlock()
		return groups, nil
	}
	generation := c.generation
	c.mu.Unlock()

	flightKey := fmt.Sprint(generation)
	resultCh := c.flight.DoChan(flightKey, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()

		c.mu.Lock()
		if c.snapshot != nil && time.Now().Before(c.snapshot.expiresAt) {
			groups := cloneGroupModelCapabilities(c.snapshot.groups)
			c.mu.Unlock()
			return groups, nil
		}
		c.mu.Unlock()

		groups, err := c.loader(loadCtx)
		if err != nil {
			return nil, err
		}
		groups = normalizeGroupModelCapabilities(groups)
		c.mu.Lock()
		if c.generation == generation {
			c.snapshot = &groupModelCapabilitiesSnapshot{
				groups:     cloneGroupModelCapabilities(groups),
				expiresAt:  time.Now().Add(groupModelCapabilitiesTTL),
				generation: generation,
			}
		}
		c.mu.Unlock()
		return groups, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		groups, ok := result.Val.(map[int64]GroupModelCapabilities)
		if !ok {
			return nil, fmt.Errorf("group model capabilities cache returned %T", result.Val)
		}
		return cloneGroupModelCapabilities(groups), nil
	}
}

// SetGroupModelCapabilitiesLoader installs the batched model catalog used by
// the available-groups endpoint and API-key auth snapshots.
func (s *APIKeyService) SetGroupModelCapabilitiesLoader(loader GroupModelCapabilitiesLoader) {
	if s == nil || loader == nil {
		return
	}
	cache := newGroupModelCapabilitiesCache(loader)
	s.groupModelCapabilities.Store(cache)
	activeGroupModelCapabilitiesCache.Store(cache)
}

// CachedGroupModelCapabilities is a read-only lookup for user key summaries.
// A cold or expired catalog must never trigger a model scan on the keys page.
func (s *APIKeyService) CachedGroupModelCapabilities(id int64) GroupModelCapabilities {
	cache := s.groupModelCapabilities.Load()
	if cache == nil {
		return GroupModelCapabilities{}
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.snapshot == nil || !time.Now().Before(cache.snapshot.expiresAt) {
		return GroupModelCapabilities{}
	}
	cap := cache.snapshot.groups[id]
	return GroupModelCapabilities{
		Models:   append([]string(nil), cap.Models...),
		Families: append([]string(nil), cap.Families...),
	}
}

// InvalidateGroupModelCapabilitiesCache clears the process-local model catalog
// after group, account, channel, or pricing mutations.
func InvalidateGroupModelCapabilitiesCache() {
	if cache := activeGroupModelCapabilitiesCache.Load(); cache != nil {
		cache.invalidate()
	}
}

func (s *APIKeyService) enrichGroupsWithModelCapabilities(ctx context.Context, groups []*Group) error {
	var capabilities map[int64]GroupModelCapabilities
	if s != nil {
		if cache := s.groupModelCapabilities.Load(); cache != nil {
			loaded, err := cache.get(ctx)
			if err != nil {
				return err
			}
			capabilities = loaded
		}
	}
	for _, group := range groups {
		if group == nil {
			continue
		}
		if capability, ok := capabilities[group.ID]; ok {
			applyGroupModelCapabilities(group, capability)
		} else {
			applyGroupModelCapabilities(group, localGroupModelCapabilities(group))
		}
	}
	return nil
}

func (s *APIKeyService) enrichAPIKeyGroups(ctx context.Context, apiKey *APIKey) error {
	if apiKey == nil {
		return nil
	}
	groups := make([]*Group, 0, 1+len(apiKey.ExtraGroups))
	if apiKey.Group != nil {
		groups = append(groups, apiKey.Group)
	}
	groups = append(groups, apiKey.ExtraGroups...)
	return s.enrichGroupsWithModelCapabilities(ctx, groups)
}

func applyGroupModelCapabilities(group *Group, capabilities GroupModelCapabilities) {
	if group == nil {
		return
	}
	capabilities = normalizeGroupModelCapability(capabilities, group.Platform)
	group.RoutableModels = append([]string(nil), capabilities.Models...)
	group.ModelFamilies = append([]string(nil), capabilities.Families...)
}

func localGroupModelCapabilities(group *Group) GroupModelCapabilities {
	if group == nil {
		return GroupModelCapabilities{}
	}
	models := make([]string, 0)
	if group.ModelAllowlist.Enabled {
		models = append(models, group.ModelAllowlist.Models...)
	}
	if group.DefaultMappedModel != "" {
		models = append(models, group.DefaultMappedModel)
	}
	models = append(models, group.RoutableModels...)
	return GroupModelCapabilities{Models: models, Families: ModelFamiliesForModels(models, group.Platform)}
}

// ModelFamiliesForModels maps effective model IDs or allowlist patterns to
// the stable conflict families shared by validation, UI filtering, and routing.
func ModelFamiliesForModels(models []string, fallbackPlatform string) []string {
	families := make(map[string]struct{}, len(models))
	for _, model := range models {
		if family := modelFamily(model); family != "" {
			families[family] = struct{}{}
		}
	}
	if len(families) == 0 {
		if family := platformModelFamily(fallbackPlatform); family != "" {
			families[family] = struct{}{}
		}
	}
	out := make([]string, 0, len(families))
	for family := range families {
		out = append(out, family)
	}
	sort.Strings(out)
	return out
}

// GroupModelConflict returns the first shared family when two groups cannot
// safely share one API key. The conflict key is suitable for a validation message.
func GroupModelConflict(first, second *Group) (string, bool) {
	if first == nil || second == nil {
		return "", false
	}
	secondModels := make(map[string]struct{}, len(second.RoutableModels))
	for _, model := range second.RoutableModels {
		model = strings.ToLower(strings.TrimSpace(model))
		if model == "" || strings.ContainsAny(model, "*?") {
			continue
		}
		secondModels[model] = struct{}{}
	}
	for _, model := range first.RoutableModels {
		model = strings.ToLower(strings.TrimSpace(model))
		if model == "" || strings.ContainsAny(model, "*?") {
			continue
		}
		if _, ok := secondModels[model]; ok {
			return modelFamily(model), true
		}
	}

	firstFamilies := groupModelFamilies(first)
	secondFamilies := groupModelFamilies(second)
	secondSet := make(map[string]struct{}, len(secondFamilies))
	for _, family := range secondFamilies {
		secondSet[family] = struct{}{}
	}
	for _, family := range firstFamilies {
		if _, ok := secondSet[family]; ok {
			return family, true
		}
	}
	return "", false
}

func groupModelFamilies(group *Group) []string {
	if group == nil {
		return nil
	}
	if len(group.ModelFamilies) > 0 {
		return group.ModelFamilies
	}
	return localGroupModelCapabilities(group).Families
}

func modelFamily(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	model = strings.TrimPrefix(model, "models/")
	model = strings.TrimPrefix(model, "openai/")
	if provider, modelName, found := strings.Cut(model, "/"); found {
		switch provider {
		case "anthropic", "openai", "google", "gemini", "vertex_ai", "grok", "minimax", "deepseek", "zhipu", "qwen", "moonshot":
			model = modelName
		}
	}
	if model == "" {
		return ""
	}

	switch {
	case hasModelPrefix(model, "gpt-image", "dall-e", "dalle", "chatgpt-image", "imagegen"):
		return "openai-image"
	case hasModelPrefix(model, "gpt-", "gpt*", "o1", "o3", "o4", "codex-", "chatgpt-"):
		return "openai-chat"
	case hasModelPrefix(model, "gemini-", "gemini*", "imagen-"):
		return "gemini"
	case hasModelPrefix(model, "claude-", "claude*"):
		return "claude"
	case hasModelPrefix(model, "grok-", "grok*"):
		return "grok"
	case hasModelPrefix(model, "minimax-", "minimax*", "abab-"):
		return "minimax"
	case hasModelPrefix(model, "deepseek-", "deepseek*"):
		return "deepseek"
	case hasModelPrefix(model, "glm-", "glm*"):
		return "glm"
	case hasModelPrefix(model, "qwen-", "qwen*"):
		return "qwen"
	case hasModelPrefix(model, "kimi-", "kimi*", "moonshot-"):
		return "kimi"
	case hasModelPrefix(model, "sora-", "veo-"):
		return "video-image"
	}

	model = strings.TrimSuffix(model, "*")
	if at := strings.IndexAny(model, "-_/."); at > 0 {
		model = model[:at]
	}
	if model == "" {
		return ""
	}
	return "model:" + model
}

func hasModelPrefix(model string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		prefix = strings.TrimSuffix(prefix, "*")
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

func platformModelFamily(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case PlatformAnthropic:
		return "claude"
	case PlatformGemini, PlatformAntigravity:
		return "gemini"
	case PlatformGrok:
		return "grok"
	case PlatformMiniMax:
		return "minimax"
	case "":
		return ""
	default:
		return "platform:" + strings.ToLower(strings.TrimSpace(platform))
	}
}

func normalizeGroupModelCapabilities(groups map[int64]GroupModelCapabilities) map[int64]GroupModelCapabilities {
	if groups == nil {
		return map[int64]GroupModelCapabilities{}
	}
	out := make(map[int64]GroupModelCapabilities, len(groups))
	for id, capabilities := range groups {
		out[id] = normalizeGroupModelCapability(capabilities, "")
	}
	return out
}

func normalizeGroupModelCapability(capabilities GroupModelCapabilities, platform string) GroupModelCapabilities {
	models := make([]string, 0, len(capabilities.Models))
	seenModels := make(map[string]struct{}, len(capabilities.Models))
	for _, model := range capabilities.Models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		key := strings.ToLower(model)
		if _, ok := seenModels[key]; ok {
			continue
		}
		seenModels[key] = struct{}{}
		models = append(models, model)
	}
	sort.Strings(models)

	families := append([]string(nil), capabilities.Families...)
	if len(families) == 0 {
		families = ModelFamiliesForModels(models, platform)
	} else {
		families = normalizeModelFamilySet(families)
	}
	return GroupModelCapabilities{Models: models, Families: families}
}

func cloneGroupModelCapabilities(groups map[int64]GroupModelCapabilities) map[int64]GroupModelCapabilities {
	if groups == nil {
		return nil
	}
	out := make(map[int64]GroupModelCapabilities, len(groups))
	for id, group := range groups {
		out[id] = GroupModelCapabilities{
			Models:   append([]string(nil), group.Models...),
			Families: append([]string(nil), group.Families...),
		}
	}
	return out
}

func normalizeModelFamilySet(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
