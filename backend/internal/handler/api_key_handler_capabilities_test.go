//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserKeyDTOModelAccess(t *testing.T) {
	group := service.Group{
		ID: 78, Name: "测试", Status: service.StatusActive, Platform: service.PlatformOpenAI,
		I18n: service.GroupI18n{"en": {Name: "Test group", Description: "Test description"}},
	}
	owner := &service.User{ID: 42}
	key := service.APIKey{UserID: owner.ID, User: owner, GroupID: &group.ID, Group: &group}
	svc := service.NewAPIKeyService(nil, modelPlazaHandlerUserRepoStub{},
		&modelPlazaHandlerGroupRepoStub{groups: []service.Group{group}},
		modelPlazaHandlerUserSubRepoStub{}, nil, nil, nil)
	loads := 0
	svc.SetGroupModelCapabilitiesLoader(func(context.Context) (map[int64]service.GroupModelCapabilities, error) {
		loads++
		return map[int64]service.GroupModelCapabilities{
			group.ID: {Models: []string{"gemini-helium", "gemini-*"}, Families: []string{"gemini"}},
		}, nil
	})
	t.Cleanup(service.InvalidateGroupModelCapabilitiesCache)
	h := NewAPIKeyHandler(svc)
	cold := h.userKeyDTO(&key, "zh")
	require.Equal(t, "测试", cold.Group.Name)
	require.Nil(t, cold.Group.AvailableModels)
	require.Nil(t, cold.Group.ModelFamilies)
	require.Zero(t, loads)

	_, err := svc.GetAvailableGroups(context.Background(), owner.ID)
	require.NoError(t, err)
	hot := h.userKeyDTO(&key, "en-US,en;q=0.9")
	require.Equal(t, "Test group", hot.Group.Name)
	require.Equal(t, "Test description", hot.Group.Description)
	require.Empty(t, hot.Group.I18n)
	require.Equal(t, []string{"gemini-helium"}, hot.Group.AvailableModels)
	require.Equal(t, []string{"gemini"}, hot.Group.ModelFamilies)
	require.Equal(t, "测试", group.Name)
	require.Nil(t, group.RoutableModels)

	for _, tc := range []struct {
		name   string
		change func(*service.APIKey)
	}{
		{"missing owner on list", func(k *service.APIKey) { k.User = nil }},
		{"different owner", func(k *service.APIKey) { k.UserID++ }},
		{"different binding", func(k *service.APIKey) { k.Group.ID++ }},
		{"inactive", func(k *service.APIKey) { k.Group.Status = service.StatusDisabled }},
		{"exclusive", func(k *service.APIKey) { k.Group.IsExclusive = true }},
		{"subscription not verified", func(k *service.APIKey) { k.Group.SubscriptionType = service.SubscriptionTypeSubscription }},
		{"restricted public", func(k *service.APIKey) {
			k.User = &service.User{ID: owner.ID, RestrictPublicGroups: true, AllowedGroups: []int64{77}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, g := key, group
			// Even a pre-enriched group must not leak its catalog on the denied path.
			g.RoutableModels, g.ModelFamilies = []string{"prior-id"}, []string{"prior-family"}
			k.Group = &g
			tc.change(&k)
			result := h.userKeyDTO(&k, "en")
			require.Equal(t, "Test group", result.Group.Name)
			raw, err := json.Marshal(result.Group)
			require.NoError(t, err)
			for _, field := range []string{"model_families", "available_models", "routable_models", "i18n"} {
				require.NotContains(t, string(raw), `"`+field+`"`)
			}
			require.Equal(t, []string{"prior-id"}, g.RoutableModels)
		})
	}
	key.User = &service.User{ID: owner.ID, RestrictPublicGroups: true, AllowedGroups: []int64{group.ID}}
	require.Equal(t, []string{"gemini-helium"}, h.userKeyDTO(&key, "en").Group.AvailableModels)
	require.Equal(t, 1, loads)
}
