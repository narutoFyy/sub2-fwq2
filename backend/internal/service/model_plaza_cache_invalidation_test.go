//go:build unit

package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func trackModelPlazaInvalidations(t *testing.T) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	handle := NewModelPlazaCache()
	handle.SetOnInvalidate(func() { calls.Add(1) })
	RegisterModelPlazaCache(handle)
	t.Cleanup(func() { RegisterModelPlazaCache(nil) })
	return &calls
}

func TestAdminGroupRateMultiplierWritesInvalidateModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	repo := &userGroupRateRepoStubForGroupRate{}
	svc := &adminServiceImpl{userGroupRateRepo: repo}

	require.NoError(t, svc.ClearGroupRateMultipliers(context.Background(), 42))
	require.EqualValues(t, 1, calls.Load())

	require.NoError(t, svc.BatchSetGroupRateMultipliers(context.Background(), 42, []GroupRateMultiplierInput{
		{UserID: 7, RateMultiplier: 0.5},
	}))
	require.EqualValues(t, 2, calls.Load())
}

func TestAdminGroupRateMultiplierFailedWriteKeepsModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	repo := &userGroupRateRepoStubForGroupRate{
		deleteByGroupErr: errors.New("delete failed"),
		syncGroupErr:     errors.New("sync failed"),
	}
	svc := &adminServiceImpl{userGroupRateRepo: repo}

	require.Error(t, svc.ClearGroupRateMultipliers(context.Background(), 42))
	require.Error(t, svc.BatchSetGroupRateMultipliers(context.Background(), 42, []GroupRateMultiplierInput{
		{UserID: 7, RateMultiplier: 0.5},
	}))
	require.Zero(t, calls.Load())
}

func TestAdminGroupAPIKeyExclusiveGroupGrantInvalidatesModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: &APIKey{ID: 1, UserID: 8, Key: "sk-test"}}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "VIP", Status: StatusActive, IsExclusive: true}}
	userRepo := &userRepoStubForGroupUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo}

	result, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10))
	require.NoError(t, err)
	require.True(t, result.AutoGrantedGroupAccess)
	require.True(t, userRepo.addGroupCalled)
	require.EqualValues(t, 1, calls.Load())
}

type plazaGroupReplacementUserRepo struct {
	UserRepository
	beforeCommit func(context.Context)
}

func (r plazaGroupReplacementUserRepo) AddGroupToAllowedGroups(ctx context.Context, _, _ int64) error {
	r.beforeCommit(ctx)
	return nil
}

func (r plazaGroupReplacementUserRepo) RemoveGroupFromUserAllowedGroups(ctx context.Context, _, _ int64) error {
	r.beforeCommit(ctx)
	return nil
}

type plazaGroupReplacementAPIKeyRepo struct {
	APIKeyRepository
}

func (plazaGroupReplacementAPIKeyRepo) UpdateGroupIDByUserAndGroup(context.Context, int64, int64, int64) (int64, error) {
	return 2, nil
}

func TestAdminGroupReplacementInvalidatesModelPlazaCacheAfterCommit(t *testing.T) {
	commitFailure := errors.New("commit failed")
	for _, tc := range []struct {
		name string
		err  error
		want int32
	}{
		{name: "committed", want: 1},
		{name: "commit failed", err: commitFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := trackModelPlazaInvalidations(t)
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectCommit().WillReturnError(tc.err)
			svc := &adminServiceImpl{
				entClient: dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db))),
				groupRepo: &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Status: StatusActive, IsExclusive: true}},
				userRepo: plazaGroupReplacementUserRepo{beforeCommit: func(ctx context.Context) {
					require.NotNil(t, dbent.TxFromContext(ctx))
					require.Zero(t, calls.Load())
				}},
				apiKeyRepo: plazaGroupReplacementAPIKeyRepo{},
			}

			result, err := svc.ReplaceUserGroup(context.Background(), 7, 9, 10)
			require.ErrorIs(t, err, tc.err)
			if tc.err == nil {
				require.EqualValues(t, 2, result.MigratedKeys)
			}
			require.Equal(t, tc.want, calls.Load())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAdminAccountClearAccountErrorInvalidatesModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	repo := &accountRepoStubForClearAccountError{
		account:              &Account{ID: 31, GroupIDs: []int64{42}},
		groupIDsOnSecondRead: []int64{43},
	}
	invalidator := &authCacheInvalidatorStub{}
	updated, err := (&adminServiceImpl{accountRepo: repo, authCacheInvalidator: invalidator}).ClearAccountError(context.Background(), 31)
	require.NoError(t, err)
	require.Equal(t, StatusActive, updated.Status)
	require.Empty(t, updated.ErrorMessage)
	require.EqualValues(t, 1, calls.Load())
	require.ElementsMatch(t, []int64{42, 43}, invalidator.groupIDs)
}

func TestAdminAccountErrorAndSchedulableWritesInvalidateModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	repo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{31: {ID: 31}}}
	svc := &adminServiceImpl{accountRepo: repo}

	require.NoError(t, svc.SetAccountError(context.Background(), 31, "upstream error"))
	require.EqualValues(t, 1, calls.Load())
	updated, err := svc.SetAccountSchedulable(context.Background(), 31, false)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.EqualValues(t, 2, calls.Load())
}

type modelPlazaInvalidationPubSubStub struct {
	handler func()
}

func (s *modelPlazaInvalidationPubSubStub) NotifyUpdate(context.Context) error { return nil }
func (s *modelPlazaInvalidationPubSubStub) SubscribeUpdates(_ context.Context, handler func()) {
	s.handler = handler
}

func TestChannelServiceSubscriberInvalidatesModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	pubSub := &modelPlazaInvalidationPubSubStub{}
	channelService := &ChannelService{cachePubSub: pubSub}
	channelService.subscribeCacheUpdates(context.Background())
	require.NotNil(t, pubSub.handler)

	pubSub.handler()
	require.EqualValues(t, 1, calls.Load())
}

type modelPlazaPricingRemoteStub struct {
	body []byte
	err  error
}

func (s modelPlazaPricingRemoteStub) FetchPricingJSON(context.Context, string) ([]byte, error) {
	return s.body, s.err
}

func (modelPlazaPricingRemoteStub) FetchHashText(context.Context, string) (string, error) {
	return "", nil
}

func TestPricingForceUpdateInvalidatesModelPlazaCacheAfterSuccess(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	pricing := NewPricingService(&config.Config{Pricing: config.PricingConfig{
		RemoteURL: "https://example.test/model-pricing.json",
		DataDir:   t.TempDir(),
	}}, modelPlazaPricingRemoteStub{body: []byte(`{"gpt-test":{"input_cost_per_token":0.000001,"output_cost_per_token":0.000002,"litellm_provider":"openai"}}`)})

	require.NoError(t, pricing.ForceUpdate())
	require.EqualValues(t, 1, calls.Load())
}

type modelPlazaCreateSubscriptionRepoStub struct {
	userSubRepoNoop
	sub *UserSubscription
}

func (s *modelPlazaCreateSubscriptionRepoStub) GetByUserIDAndGroupID(context.Context, int64, int64) (*UserSubscription, error) {
	return nil, ErrSubscriptionNotFound
}

func (s *modelPlazaCreateSubscriptionRepoStub) ExistsByUserIDAndGroupID(context.Context, int64, int64) (bool, error) {
	return false, nil
}

func (s *modelPlazaCreateSubscriptionRepoStub) Create(_ context.Context, sub *UserSubscription) error {
	sub.ID = 1
	copy := *sub
	s.sub = &copy
	return nil
}

func (s *modelPlazaCreateSubscriptionRepoStub) GetByID(context.Context, int64) (*UserSubscription, error) {
	copy := *s.sub
	return &copy, nil
}

func TestSubscriptionDeferredAssignmentInvalidatesAfterOuterCommit(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	repo := &modelPlazaCreateSubscriptionRepoStub{}
	svc := &SubscriptionService{
		groupRepo:   &subscriptionGroupRepoStub{group: &Group{ID: 9, SubscriptionType: SubscriptionTypeSubscription}},
		userSubRepo: repo,
	}
	input := &AssignSubscriptionInput{UserID: 7, GroupID: 9, ValidityDays: 30}

	_, _, err := svc.assignOrExtendSubscription(context.Background(), input, true)
	require.NoError(t, err)
	require.Zero(t, calls.Load(), "deferred assignments leave the cache alone while the outer transaction is open")

	require.NoError(t, svc.invalidateSubscriptionCaches(input.UserID, input.GroupID))
	require.EqualValues(t, 1, calls.Load(), "the outer owner invalidates after its successful commit")
}

func TestSubscriptionRegularCreationInvalidatesModelPlazaCache(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	svc := &SubscriptionService{
		groupRepo:   &subscriptionGroupRepoStub{group: &Group{ID: 9, SubscriptionType: SubscriptionTypeSubscription}},
		userSubRepo: &modelPlazaCreateSubscriptionRepoStub{},
	}

	_, reused, err := svc.assignSubscriptionWithReuse(context.Background(), &AssignSubscriptionInput{
		UserID: 7, GroupID: 9, ValidityDays: 30,
	})
	require.NoError(t, err)
	require.False(t, reused)
	require.EqualValues(t, 1, calls.Load())
}

func TestRedeemSubscriptionInvalidatesModelPlazaCacheAfterCommitHook(t *testing.T) {
	calls := trackModelPlazaInvalidations(t)
	service := &RedeemService{}
	service.invalidateRedeemCaches(context.Background(), 7, &RedeemCode{
		Type:    RedeemTypeSubscription,
		GroupID: int64Ptr(9),
	})
	require.EqualValues(t, 1, calls.Load())
}
