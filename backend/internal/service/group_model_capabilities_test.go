//go:build unit

package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestGroupModelCapabilitiesCacheHitExpiryAndInvalidation(t *testing.T) {
	var loads atomic.Int32
	cache := newGroupModelCapabilitiesCache(func(context.Context) (map[int64]GroupModelCapabilities, error) {
		load := loads.Add(1)
		return map[int64]GroupModelCapabilities{1: {
			Models: []string{"gpt-" + string(rune('0'+load))},
		}}, nil
	})
	first, err := cache.get(context.Background())
	require.NoError(t, err)
	second, err := cache.get(context.Background())
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.EqualValues(t, 1, loads.Load())

	cache.mu.Lock()
	cache.snapshot.expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	third, err := cache.get(context.Background())
	require.NoError(t, err)
	require.NotEqual(t, first, third)
	require.EqualValues(t, 2, loads.Load())

	cache.invalidate()
	_, err = cache.get(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 3, loads.Load())
}

type capabilityGroupModelLister struct{ modelsByGroup map[int64][]string }

func (l capabilityGroupModelLister) ListGroupModelIDs(_ context.Context, group *Group) []string {
	return l.modelsByGroup[group.ID]
}
func (l capabilityGroupModelLister) PrepareGroupModelIDs(context.Context, []Group) {}

func TestListGroupModelCapabilitiesIncludesUnpricedAndDerivedModels(t *testing.T) {
	groups := []Group{
		{ID: 15, Platform: PlatformOpenAI},
		{ID: 16, Platform: PlatformOpenAI},
		{ID: 45, Platform: PlatformOpenAI},
		{ID: 61, Platform: PlatformOpenAI},
	}
	channels := []Channel{
		{ID: 1, Name: "chat", Status: StatusActive, GroupIDs: []int64{15}, ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-6.3-astra"}}}},
		{ID: 2, Name: "image", Status: StatusActive, GroupIDs: []int64{15, 45}, ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-image-2.6"}}}},
		{ID: 3, Name: "gemini", Status: StatusActive, GroupIDs: []int64{61}, ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gemini-4-carbon"}}}},
	}
	service := newPlazaService(channels, groups, nil)
	capabilities, err := service.ListGroupModelCapabilities(context.Background(), capabilityGroupModelLister{modelsByGroup: map[int64][]string{16: {"gpt-6.3-astra"}}})
	require.NoError(t, err)
	require.Equal(t, []string{"openai-chat", "openai-image"}, capabilities[15].Families)
	require.Equal(t, []string{"openai-chat"}, capabilities[16].Families)
	require.Equal(t, []string{"openai-image"}, capabilities[45].Families)
	require.Equal(t, []string{"gemini"}, capabilities[61].Families)
	require.Equal(t, []string{"gpt-6.3-astra"}, capabilities[16].Models)
}

func TestListGroupModelCapabilitiesRespectsGroupModelAllowlist(t *testing.T) {
	groups := []Group{{
		ID: 15, Platform: PlatformOpenAI,
		ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"gpt-6.3-astra"}},
	}}
	channels := []Channel{{
		ID: 1, Name: "catalog", Status: StatusActive, GroupIDs: []int64{15},
		ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-6.3-astra", "gpt-image-2.6"}}},
	}}
	service := newPlazaService(channels, groups, nil)
	capabilities, err := service.ListGroupModelCapabilities(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-6.3-astra"}, capabilities[15].Models)
	require.Equal(t, []string{"openai-chat"}, capabilities[15].Families)
}

func capabilityGroup(id int64, platform, name string, models ...string) *Group {
	return &Group{
		ID: id, Name: name, Platform: platform, Status: StatusActive,
		RoutableModels: models,
		ModelFamilies:  ModelFamiliesForModels(models, platform),
	}
}

func TestModelFamiliesForModels(t *testing.T) {
	tests := []struct {
		model  string
		family string
	}{
		{model: "gpt-6.3-astra", family: "openai-chat"},
		{model: "o3-mini", family: "openai-chat"},
		{model: "codex-mini", family: "openai-chat"},
		{model: "gpt-image-2.6-flare", family: "openai-image"},
		{model: "dall-e-3", family: "openai-image"},
		{model: "gemini-4-carbon", family: "gemini"},
		{model: "claude-opus-5-5", family: "claude"},
		{model: "grok-4.6", family: "grok"},
		{model: "MiniMax-M3", family: "minimax"},
		{model: "deepseek-v4", family: "deepseek"},
		{model: "glm-5", family: "glm"},
		{model: "qwen3-max", family: "qwen"},
		{model: "kimi-k2", family: "kimi"},
	}
	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			require.Equal(t, []string{tc.family}, ModelFamiliesForModels([]string{tc.model}, PlatformOpenAI))
		})
	}
	for _, platform := range []string{PlatformOpenAI} {
		t.Run("empty_"+platform, func(t *testing.T) {
			require.Equal(t, []string{"platform:" + platform}, ModelFamiliesForModels(nil, platform))
		})
	}
	require.Equal(t, []string{"claude"}, ModelFamiliesForModels(nil, PlatformAnthropic))
	require.Equal(t, []string{"gemini"}, ModelFamiliesForModels(nil, PlatformAntigravity))
	require.Equal(t, []string{"grok"}, ModelFamiliesForModels(nil, PlatformGrok))
	require.Equal(t, []string{"minimax"}, ModelFamiliesForModels(nil, PlatformMiniMax))
}

func TestGroupModelConflictUsesEffectiveModelFamilies(t *testing.T) {
	gptWelfare := capabilityGroup(15, PlatformOpenAI, "G15", "gpt-5.6-mini", "gpt-6.2-astra")
	gptPro := capabilityGroup(16, PlatformOpenAI, "G16", "gpt-5.6-mini", "gpt-6.3-astra")
	gptClean := capabilityGroup(55, PlatformOpenAI, "G55", "gpt-4o", "gpt-6.3-astra")
	imageStandard := capabilityGroup(45, PlatformOpenAI, "G45", "gpt-image-2.6")
	image4K := capabilityGroup(59, PlatformOpenAI, "G59", "gpt-image-2.6")
	gemini := capabilityGroup(61, PlatformOpenAI, "G61", "gemini-4-carbon")
	claude := capabilityGroup(20, PlatformAnthropic, "G20", "claude-opus-5-5")
	grok := capabilityGroup(29, PlatformGrok, "G29", "grok-4.6")
	minimax := capabilityGroup(74, PlatformMiniMax, "G74", "MiniMax-M3")
	domestic := capabilityGroup(70, PlatformComposite, "G70", "MiniMax-M3", "deepseek-v4", "glm-5", "gemini-3.8-flash")

	for _, pair := range [][2]*Group{
		{gptWelfare, gptPro}, {gptWelfare, gptClean}, {gptPro, gptClean}, {imageStandard, image4K},
		{domestic, minimax}, {domestic, gemini},
	} {
		family, conflict := GroupModelConflict(pair[0], pair[1])
		require.True(t, conflict, "%s and %s must conflict", pair[0].Name, pair[1].Name)
		require.NotEmpty(t, family)
	}

	compatible := []*Group{gptPro, imageStandard, gemini, claude, grok, minimax}
	for i := range compatible {
		for j := i + 1; j < len(compatible); j++ {
			_, conflict := GroupModelConflict(compatible[i], compatible[j])
			require.False(t, conflict, "%s and %s can share one key", compatible[i].Name, compatible[j].Name)
		}
	}

	firstEmpty := &Group{ID: 100, Platform: PlatformOpenAI}
	secondEmpty := &Group{ID: 101, Platform: PlatformOpenAI}
	_, conflict := GroupModelConflict(firstEmpty, secondEmpty)
	require.True(t, conflict, "empty same-platform groups use a platform fallback family")
}

type modelCapabilityGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r modelCapabilityGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	group := r.groups[id]
	if group == nil {
		return nil, ErrGroupNotFound
	}
	copy := *group
	return &copy, nil
}

type modelCapabilityKeyRepo struct {
	APIKeyRepository
	key       *APIKey
	created   *APIKey
	updated   *APIKey
	updateErr error
}

func (r *modelCapabilityKeyRepo) GetByID(context.Context, int64) (*APIKey, error) {
	copy := *r.key
	copy.ExtraGroupIDs = append([]int64(nil), r.key.ExtraGroupIDs...)
	return &copy, nil
}

func (r *modelCapabilityKeyRepo) Create(_ context.Context, key *APIKey) error {
	copy := *key
	r.created = &copy
	return nil
}

func (r *modelCapabilityKeyRepo) Update(_ context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	copy := *key
	r.updated = &copy
	return nil
}

func (r *modelCapabilityKeyRepo) CountByUserID(context.Context, int64) (int64, error) { return 0, nil }
func (r *modelCapabilityKeyRepo) ExistsByKey(context.Context, string) (bool, error) {
	return false, nil
}
func (r *modelCapabilityKeyRepo) ListKeysByUserID(context.Context, int64) ([]string, error) {
	return nil, nil
}

func modelCapabilityService(t *testing.T, repo *modelCapabilityKeyRepo, groups map[int64]*Group) *APIKeyService {
	t.Helper()
	service := NewAPIKeyService(repo, &userRepoStub{user: &User{ID: 7}}, modelCapabilityGroupRepo{groups: groups}, nil, nil, nil, &config.Config{})
	service.SetGroupModelCapabilitiesLoader(func(context.Context) (map[int64]GroupModelCapabilities, error) {
		capabilities := make(map[int64]GroupModelCapabilities, len(groups))
		for id, group := range groups {
			capabilities[id] = GroupModelCapabilities{Models: append([]string(nil), group.RoutableModels...), Families: append([]string(nil), group.ModelFamilies...)}
		}
		return capabilities, nil
	})
	t.Cleanup(func() { activeGroupModelCapabilitiesCache.Store(nil) })
	return service
}

func TestAPIKeyCreateRejectsConflictingModelFamiliesAndAllowsDifferentFamilies(t *testing.T) {
	gpt1 := capabilityGroup(15, PlatformOpenAI, "GPT A", "gpt-5.6-mini")
	gpt2 := capabilityGroup(16, PlatformOpenAI, "GPT B", "gpt-6.3-astra")
	image := capabilityGroup(45, PlatformOpenAI, "Image", "gpt-image-2.6")
	gemini := capabilityGroup(61, PlatformOpenAI, "Gemini", "gemini-4-carbon")
	groups := map[int64]*Group{15: gpt1, 16: gpt2, 45: image, 61: gemini}

	repo := &modelCapabilityKeyRepo{}
	svc := modelCapabilityService(t, repo, groups)
	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "conflict", GroupIDs: []int64{15, 16}})
	require.Error(t, err)
	require.Equal(t, "API_KEY_GROUP_MODEL_CONFLICT", infraerrors.Reason(err))
	require.Nil(t, repo.created)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "compatible", GroupIDs: []int64{15, 45, 61}})
	require.NoError(t, err)
	require.NotNil(t, key)
	require.Equal(t, []int64{45, 61}, key.ExtraGroupIDs)
	require.NotNil(t, repo.created)
}

func TestAPIKeyUpdateRejectsOldConflictsButAllowsCleaningThem(t *testing.T) {
	gpt1 := capabilityGroup(15, PlatformOpenAI, "GPT A", "gpt-5.6-mini")
	gpt2 := capabilityGroup(16, PlatformOpenAI, "GPT B", "gpt-6.3-astra")
	image := capabilityGroup(45, PlatformOpenAI, "Image", "gpt-image-2.6")
	groups := map[int64]*Group{15: gpt1, 16: gpt2, 45: image}
	primary := int64(15)
	repo := &modelCapabilityKeyRepo{key: &APIKey{ID: 22, UserID: 7, GroupID: &primary, ExtraGroupIDs: []int64{16}}}
	svc := modelCapabilityService(t, repo, groups)

	conflictingIDs := []int64{15, 16}
	_, err := svc.Update(context.Background(), 22, 7, UpdateAPIKeyRequest{GroupIDs: &conflictingIDs})
	require.Error(t, err)
	require.Equal(t, "API_KEY_GROUP_MODEL_CONFLICT", infraerrors.Reason(err))
	require.Nil(t, repo.updated)

	cleanedIDs := []int64{15, 45}
	updated, err := svc.Update(context.Background(), 22, 7, UpdateAPIKeyRequest{GroupIDs: &cleanedIDs})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, []int64{45}, updated.ExtraGroupIDs)
	require.NotNil(t, repo.updated)
}
