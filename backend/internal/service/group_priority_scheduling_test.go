package service

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type groupPriorityTestRepo struct {
	openAIAdvancedSchedulerSettingRepoStub
}

func (r *groupPriorityTestRepo) Set(_ context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *groupPriorityTestRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestGroupPrioritySchedulingLifecycle(t *testing.T) {
	ctx := context.Background()
	groupID, other := int64(16), int64(23)
	repo := &groupPriorityTestRepo{openAIAdvancedSchedulerSettingRepoStub{values: map[string]string{}}}
	settings := NewSettingService(repo, nil)
	peer := NewSettingService(repo, nil)
	require.False(t, settings.groupPrioritySchedulingEnabled(ctx, &groupID))
	_, err := settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "timed", Hours: 0})
	require.Error(t, err)
	_, err = settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "permanent", Hours: 1})
	require.Error(t, err)
	timed, err := settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "timed", Hours: 2})
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(2*time.Hour), *timed.ExpiresAt, time.Second)
	require.False(t, timed.at(*timed.ExpiresAt).Enabled)
	require.True(t, peer.groupPrioritySchedulingEnabled(ctx, &groupID))
	require.False(t, settings.groupPrioritySchedulingEnabled(ctx, &other))
	entry := settings.groupPriorityEntry(groupID)
	expired := time.Now().Add(-time.Second)
	entry.value.ExpiresAt = &expired
	require.False(t, settings.groupPrioritySchedulingEnabled(ctx, &groupID), "expires even while the cache is still fresh")
	permanent, err := settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "permanent"})
	require.NoError(t, err)
	require.Equal(t, GroupPriorityScheduling{Enabled: true}, permanent)
	_, err = settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "off"})
	require.NoError(t, err)
	require.False(t, settings.groupPrioritySchedulingEnabled(ctx, &groupID))
	peer.groupPriorityEntry(groupID).refreshAt = time.Time{}
	require.False(t, peer.groupPrioritySchedulingEnabled(ctx, &groupID), "peer refresh sees the persisted disable")
}

func TestGroupPrioritySchedulingOpenAI(t *testing.T) {
	testGroupPrioritySchedulingOpenAI(t, 16, []Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 2, Concurrency: 1},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 1},
	}, 2, 1, "gpt-6.2-sol")
}

// Optional read-only replay. The export contains no credentials or request content.
func TestGroupPrioritySchedulingSnapshotReplay(t *testing.T) {
	path := os.Getenv("SUB2_PRIORITY_REPLAY_SNAPSHOT")
	if path == "" {
		t.Skip("requires a sanitized scheduling snapshot")
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var snapshot struct {
		GroupID int64 `json:"group_id"`
		Rows    []struct {
			Account
			ModelMatch    bool `json:"model_match"`
			UnderCooldown bool `json:"under_cooldown"`
		} `json:"accounts"`
	}
	require.NoError(t, json.Unmarshal(raw, &snapshot))
	const model = "gpt-6.2-sol"
	accounts := make([]Account, 0, len(snapshot.Rows))
	var recovering, available int64
	for _, row := range snapshot.Rows {
		a := row.Account
		if !row.ModelMatch {
			a.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-4o": "gpt-4o"}}
		}
		if row.UnderCooldown {
			until := time.Now().Add(time.Hour)
			a.TempUnschedulableUntil = &until
			if a.Priority == 1 && row.ModelMatch && recovering == 0 {
				recovering = a.ID
			}
		}
		if a.Priority == 2 && row.ModelMatch && a.IsSchedulable() {
			available = a.ID
		}
		accounts = append(accounts, a)
	}
	require.Positive(t, recovering)
	require.Positive(t, available)
	t.Logf("replaying %d accounts from group %d", len(accounts), snapshot.GroupID)
	t.Run("snapshot_as_observed", func(t *testing.T) {
		for _, advanced := range []bool{false, true} {
			svc, _ := priorityTestGateway(t, snapshot.GroupID, accounts, advanced)
			assertPrioritySelection(t, svc, snapshot.GroupID, "new", model, available)
		}
	})
	for i := range accounts {
		if accounts[i].ID == recovering {
			accounts[i].TempUnschedulableUntil = nil
		}
	}
	t.Run("one_priority_1_account_recovers", func(t *testing.T) {
		testGroupPrioritySchedulingOpenAI(t, snapshot.GroupID, accounts, recovering, available, model)
	})
}

func priorityTestGateway(t *testing.T, groupID int64, accounts []Account, advanced bool) (*OpenAIGatewayService, map[int64]*AccountLoadInfo) {
	t.Helper()
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
	ctx := context.Background()
	rows := append([]Account(nil), accounts...)
	for i := range rows {
		rows[i].GroupIDs = []int64{groupID}
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	values := map[string]string{SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled: "true"}
	if advanced {
		values[openAIAdvancedSchedulerSettingKey] = "true"
	}
	settings := NewSettingService(&groupPriorityTestRepo{openAIAdvancedSchedulerSettingRepoStub{values}}, cfg)
	_, err := settings.UpdateGroupPriorityScheduling(ctx, groupID, GroupPrioritySchedulingUpdate{Mode: "permanent"})
	require.NoError(t, err)
	cache := &schedulerTestGatewayCache{}
	load := make(map[int64]*AccountLoadInfo)
	svc := &OpenAIGatewayService{
		cfg: cfg, settingService: settings, cache: cache,
		rateLimitService:   &RateLimitService{settingService: settings},
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: rows}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{loadMap: load}),
	}
	require.Equal(t, advanced, svc.isOpenAIAdvancedSchedulerEnabled(ctx))
	return svc, load
}

func assertPrioritySelection(t *testing.T, svc *OpenAIGatewayService, groupID int64, session, model string, expected int64) {
	t.Helper()
	selected, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", session, model, nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selected)
	require.True(t, selected.Acquired)
	defer selected.ReleaseFunc()
	require.Equal(t, expected, selected.Account.ID)
}

func testGroupPrioritySchedulingOpenAI(t *testing.T, groupID int64, accounts []Account, preferred, fallback int64, model string) {
	t.Helper()
	for _, scheduler := range []string{"legacy", "advanced"} {
		t.Run(scheduler, func(t *testing.T) {
			svc, load := priorityTestGateway(t, groupID, accounts, scheduler == "advanced")
			require.NoError(t, svc.BindStickySession(context.Background(), &groupID, "existing", fallback))
			assertPrioritySelection(t, svc, groupID, "existing", model, fallback)
			// Load factor may report saturation before the real account slots are used.
			load[preferred] = &AccountLoadInfo{AccountID: preferred, LoadRate: 120}
			assertPrioritySelection(t, svc, groupID, "new", model, preferred)
			for _, a := range accounts {
				if a.ID == preferred {
					load[preferred].CurrentConcurrency = a.EffectiveConcurrency()
				}
			}
			assertPrioritySelection(t, svc, groupID, "another-new", model, fallback)
			id, err := svc.getStickySessionAccountID(context.Background(), &groupID, "existing")
			require.NoError(t, err)
			require.Equal(t, fallback, id)
		})
	}
}
