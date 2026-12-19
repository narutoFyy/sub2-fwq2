//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type visibilityUserRepo struct {
	UserRepository
	user *User
	err  error
}

func TestGetAvailableGroupsEnrichesEveryExpandedSliceElement(t *testing.T) {
	groups := make([]Group, 12)
	capabilities := make(map[int64]GroupModelCapabilities, len(groups))
	for i := range groups {
		id := int64(i + 1)
		groups[i] = Group{ID: id, Platform: PlatformOpenAI, Status: StatusActive}
		capabilities[id] = GroupModelCapabilities{
			Models:   []string{fmt.Sprintf("gpt-%d", id)},
			Families: []string{"openai-chat"},
		}
	}
	svc := &APIKeyService{
		userRepo:    &visibilityUserRepo{user: &User{ID: 7}},
		userSubRepo: &visibilitySubRepo{},
		groupRepo:   &visibilityGroupRepo{groups: groups},
	}
	svc.SetGroupModelCapabilitiesLoader(func(context.Context) (map[int64]GroupModelCapabilities, error) {
		return capabilities, nil
	})
	t.Cleanup(func() { activeGroupModelCapabilitiesCache.Store(nil) })

	available, err := svc.GetAvailableGroups(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, available, len(groups))
	for _, group := range available {
		require.Equal(t, []string{fmt.Sprintf("gpt-%d", group.ID)}, group.RoutableModels, "group %d lost its models after slice growth", group.ID)
		require.Equal(t, []string{"openai-chat"}, group.ModelFamilies, "group %d lost its model family after slice growth", group.ID)
	}
}

func (r *visibilityUserRepo) GetByID(context.Context, int64) (*User, error) { return r.user, r.err }

type visibilitySubRepo struct {
	UserSubscriptionRepository
	subscriptions []UserSubscription
	err           error
	calls         int
}

func (r *visibilitySubRepo) ListActiveByUserID(_ context.Context, userID int64) ([]UserSubscription, error) {
	r.calls++
	// Match the repository's active-status and expiry predicates.
	active := make([]UserSubscription, 0)
	for _, sub := range r.subscriptions {
		if sub.UserID == userID && sub.IsActive() {
			active = append(active, sub)
		}
	}
	return active, r.err
}

type visibilityGroupRepo struct {
	GroupRepository
	groups []Group
}

func (r *visibilityGroupRepo) ListActive(context.Context) ([]Group, error) { return r.groups, nil }

func TestGetUserGroupVisibilityIncludesActiveSubscriptions(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		t.Run(map[bool]string{false: "unrestricted", true: "restricted"}[restricted], func(t *testing.T) {
			now := time.Now()
			subs := &visibilitySubRepo{subscriptions: []UserSubscription{
				{UserID: 1, GroupID: 42, Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)},
				{UserID: 1, GroupID: 43, Status: SubscriptionStatusActive, ExpiresAt: now.Add(-time.Hour)},
				{UserID: 1, GroupID: 44, Status: "expired", ExpiresAt: now.Add(time.Hour)},
				{UserID: 2, GroupID: 45, Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)},
			}}
			svc := &APIKeyService{
				userRepo:    &visibilityUserRepo{user: &User{ID: 1, AllowedGroups: []int64{7}, RestrictPublicGroups: restricted}},
				userSubRepo: subs,
				groupRepo:   &visibilityGroupRepo{groups: []Group{{ID: 42, IsExclusive: true, SubscriptionType: "subscription"}}},
			}
			available, err := svc.GetAvailableGroups(context.Background(), 1)
			require.NoError(t, err)
			require.Len(t, available, 1)
			visible, restrict, err := svc.GetUserGroupVisibility(context.Background(), 1)
			require.NoError(t, err)
			require.Equal(t, restricted, restrict)
			require.Equal(t, map[int64]struct{}{7: {}, 42: {}}, visible)
			require.Contains(t, visible, available[0].ID, "a subscribed group that can be bound must be visible")
		})
	}
}

func TestGetUserGroupVisibilityEmptyAndErrors(t *testing.T) {
	failure := errors.New("repository unavailable")
	for _, tc := range []struct {
		name            string
		userErr, subErr error
	}{
		{name: "empty"}, {name: "user failure", userErr: failure}, {name: "subscription failure", subErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subs := &visibilitySubRepo{err: tc.subErr}
			svc := &APIKeyService{userRepo: &visibilityUserRepo{user: &User{ID: 1}, err: tc.userErr}, userSubRepo: subs}
			got, _, err := svc.GetUserGroupVisibility(context.Background(), 1)
			if tc.userErr != nil || tc.subErr != nil {
				require.ErrorIs(t, err, failure)
				require.Nil(t, got, "repository failures must not become anonymous visibility")
			} else {
				require.NoError(t, err)
				require.NotNil(t, got, "an empty logged-in user must not become anonymous")
				require.Empty(t, got)
			}
			if tc.userErr != nil {
				require.Zero(t, subs.calls)
			}
		})
	}
}

func TestKeySummaryReadsOnlyWarmGroupCapabilities(t *testing.T) {
	svc := &APIKeyService{}
	calls := 0
	cache := newGroupModelCapabilitiesCache(func(context.Context) (map[int64]GroupModelCapabilities, error) {
		calls++
		return map[int64]GroupModelCapabilities{78: {Models: []string{"gemini-helium"}}}, nil
	})
	svc.groupModelCapabilities.Store(cache)
	require.Empty(t, svc.CachedGroupModelCapabilities(78))
	require.Zero(t, calls)
	_, err := cache.get(context.Background())
	require.NoError(t, err)
	caps := svc.CachedGroupModelCapabilities(78)
	require.Equal(t, []string{"gemini"}, caps.Families)
	caps.Models[0] = "changed"
	require.Equal(t, []string{"gemini-helium"}, svc.CachedGroupModelCapabilities(78).Models)
	cache.invalidate()
	require.Empty(t, svc.CachedGroupModelCapabilities(78))
	require.Equal(t, 1, calls)
}
