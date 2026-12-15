package repository

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAssistantGates(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	defer func() { _ = client.Close() }()
	s := assistantStore{redis: client, secret: []byte("test")}
	a := assistant.AuthSubject{UserID: 13, Role: "user", SessionID: "first"}
	b := a
	b.SessionID = "second"
	ref, e := s.Ref(ctx, a, 9, "snapshot")
	require.NoError(t, e)
	_, _, e = s.Resolve(ctx, b, ref)
	require.Error(t, e)
	id, hash, e := s.Resolve(ctx, a, ref)
	require.NoError(t, e)
	require.Equal(t, int64(9), id)
	require.Equal(t, "snapshot", hash)
	const code = "opaque-local-test-code"
	ticket, e := s.Issue(ctx, a, "v1", "redeem_balance", code)
	require.NoError(t, e)
	for _, key := range server.Keys() {
		v, _ := server.Get(key)
		require.NotContains(t, key+v, code)
		require.NotContains(t, key+v, ticket.Token)
	}
	_, e = s.Claim(ctx, b, "v1", "redeem_balance", ticket.ID, ticket.Token, code)
	require.Error(t, e)
	_, e = s.Claim(ctx, a, "v2", "redeem_balance", ticket.ID, ticket.Token, code)
	require.Error(t, e)
	_, e = s.Claim(ctx, a, "v1", "redeem_balance", ticket.ID, ticket.Token, code+"x")
	require.Error(t, e)
	for i := range 2 {
		first, e := s.Claim(ctx, a, "v1", "redeem_balance", ticket.ID, ticket.Token, code)
		require.NoError(t, e)
		require.Equal(t, i == 0, first)
	}
	server.FastForward(121 * time.Second)
	_, e = s.Claim(ctx, a, "v1", "redeem_balance", ticket.ID, ticket.Token, code)
	require.Error(t, e)
	for range 3 {
		require.NoError(t, s.Allow(ctx, a, "::1", "preview", 3, 10))
	}
	require.ErrorIs(t, s.Allow(ctx, a, "::1", "preview", 3, 10), assistant.ErrLimited)
	c := assistant.Defaults()
	c.Enabled = true
	c.Inference = true
	c.GroupID = 5
	const ip = "192.0.2.1"
	turn := uuid.NewString()
	l, e := s.Reserve(ctx, a, ip, turn, false, c)
	require.NoError(t, e)
	require.Equal(t, int64(13500), l.Reserved)
	_, e = s.Reserve(ctx, a, ip, uuid.NewString(), false, c)
	require.ErrorIs(t, e, assistant.ErrLimited)
	require.NoError(t, s.Settle(ctx, l, 3000, 0))
	require.NoError(t, s.Settle(ctx, l, 1000, 0))
	_, e = s.Reserve(ctx, a, ip, turn, false, c)
	require.ErrorIs(t, e, assistant.ErrLimited)
	amount, e := server.Get(assistantPrefix + l.Day + ":cost")
	require.NoError(t, e)
	require.Equal(t, "3000", amount)
	remaining, e := s.Remaining(ctx, a, false)
	require.NoError(t, e)
	require.Equal(t, 7, remaining)
	c.DailyUSD = .004
	_, e = s.Reserve(ctx, a, ip, uuid.NewString(), false, c)
	require.ErrorIs(t, e, assistant.ErrLimited)
	c.DailyUSD = 10
	c.DailyTurns = 1
	_, e = s.Reserve(ctx, a, ip, uuid.NewString(), false, c)
	require.ErrorIs(t, e, assistant.ErrLimited)
	c.DailyTurns = 1000
	for i := range 6 {
		a.UserID = int64(65 + i)
		neutral, e := s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
		require.NoError(t, e)
		require.NoError(t, s.Settle(ctx, neutral, 1, assistant.Neutral))
	}
	require.False(t, server.Exists(assistantPrefix+"open"))
	for i := range 5 {
		a.UserID = int64(30 + i)
		lease, e := s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
		require.NoError(t, e)
		require.NoError(t, s.Settle(ctx, lease, 0, -time.Second))
	}
	amount, e = server.Get(assistantPrefix + l.Day + ":cost")
	require.NoError(t, e)
	require.Equal(t, strconv.Itoa(3006+22500*5), amount)
	_, e = s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
	require.ErrorIs(t, e, assistant.ErrUnavailable)
	server.FastForward(time.Minute)
	half, e := s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
	require.NoError(t, e)
	_, e = s.Reserve(ctx, b, ip, uuid.NewString(), true, c)
	require.ErrorIs(t, e, assistant.ErrUnavailable)
	require.NoError(t, s.Settle(ctx, half, 0, assistant.Neutral))
	require.True(t, server.Exists(assistantPrefix+"probe"))
	half, e = s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
	require.NoError(t, e)
	require.NoError(t, s.Settle(ctx, half, 42, 0))
	require.False(t, server.Exists(assistantPrefix+"probe"))
	_, e = s.Reserve(ctx, b, ip, uuid.NewString(), true, c)
	require.NoError(t, e)
	require.False(t, strings.Contains(strings.Join(server.Keys(), ","), ip))
	server.Close()
	_, e = s.Reserve(ctx, a, ip, uuid.NewString(), true, c)
	require.Error(t, e)
}
