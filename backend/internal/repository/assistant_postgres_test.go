package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// For machines without Docker use a new assistant_test database and Redis
// listening on private Unix sockets in a disposable directory.
func TestAssistantLocalPostgres(t *testing.T) {
	dir := os.Getenv("ASSISTANT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("set ASSISTANT_TEST_SOCKET_DIR to an isolated local test directory")
	}
	require.True(t, filepath.IsAbs(dir) && !strings.ContainsAny(dir, " \n\t'"))
	db, e := sql.Open("postgres", "host="+dir+" port=55429 dbname=assistant_test sslmode=disable")
	require.NoError(t, e)
	defer func() { _ = db.Close() }()
	require.NoError(t, ApplyMigrations(t.Context(), db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	r := redis.NewClient(&redis.Options{Network: "unix", Addr: filepath.Join(dir, "redis.sock")})
	defer func() { _ = r.Close() }()
	testAssistantDB(t, db, client, r)
}

func testAssistantDB(t *testing.T, db *sql.DB, client *dbent.Client, r *redis.Client) {
	ctx := t.Context()
	suffix := uuid.NewString()
	store := &assistantStore{db: db, client: client, redis: r, secret: []byte(suffix)}
	exec := func(q string, args ...any) { _, e := db.ExecContext(ctx, q, args...); require.NoError(t, e) }
	scalar := func(q string, args ...any) string {
		var value string
		require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&value))
		return value
	}
	user := func(prefix string) assistant.AuthSubject {
		u, e := client.User.Create().SetEmail(prefix + suffix + "@example.invalid").SetPasswordHash("test").SetBalance(0).Save(ctx)
		require.NoError(t, e)
		return assistant.AuthSubject{UserID: u.ID, Role: service.RoleUser, SessionID: uuid.NewString()}
	}
	a, b := user("a"), user("b")
	id := a.UserID
	read := func() assistant.Balance { v, e := store.Balance(ctx, a); require.NoError(t, e); return v }
	require.Equal(t, "none", read().Trial.State)
	require.Equal(t, "0", scalar("SELECT count(*) FROM user_affiliates WHERE user_id=$1", id))
	paid, e := store.Paid(ctx, a)
	require.NoError(t, e)
	require.False(t, paid)
	exec(`INSERT INTO payment_orders(user_id,amount,pay_amount,bonus_amount,refund_amount,status,order_type,paid_at,completed_at,expires_at,recharge_code,out_trade_no)
 VALUES($1,10,5,2,6,'PARTIALLY_REFUNDED','balance',NOW(),NOW(),NOW(),$2,$2)`, id, suffix)
	paid, e = store.Paid(ctx, a)
	require.NoError(t, e)
	require.True(t, paid)
	require.Equal(t, 2.0, service.AssistantNetPaid(10, 5, 6, "CNY", nil))
	exec("UPDATE payment_orders SET refund_amount=9.99,pay_amount=10,provider_snapshot=jsonb_build_object('currency','CNY') WHERE user_id=$1", id)
	paid, e = store.Paid(ctx, a)
	require.NoError(t, e)
	require.False(t, paid)
	require.Zero(t, service.AssistantNetPaid(10, 10, 9.99, "CNY", nil))
	exec(`INSERT INTO payment_audit_logs(order_id,action,detail) SELECT id::text,'REFUND_SUCCESS','{"gatewayAmount":9.98}' FROM payment_orders WHERE user_id=$1`, id)
	paid, e = store.Paid(ctx, a)
	require.NoError(t, e)
	require.True(t, paid)
	exec("UPDATE payment_orders SET refund_amount=10 WHERE user_id=$1", id)
	paid, e = store.Paid(ctx, a)
	require.NoError(t, e)
	require.False(t, paid)
	_, e = (&affiliateRepository{client: client}).EnsureUserAffiliate(ctx, id)
	require.NoError(t, e)
	exec("UPDATE users SET frozen_balance=0.2,balance=0.5 WHERE id=$1", id)
	exec("UPDATE user_affiliates SET trial_bonus_status='active',trial_bonus_amount=1,trial_consumed_amount=0.3,trial_expires_at=NOW()+INTERVAL '1 day' WHERE user_id=$1", id)
	exec("INSERT INTO usage_billing_batch_image_holds(batch_id,user_id,api_key_id,hold_amount,trial_reserved_amount,status) VALUES($1,$2,1,.2,.2,'reserved')", suffix, id)
	before := scalar("SELECT row_to_json(ua)::text FROM user_affiliates ua WHERE user_id=$1", id)
	v := read()
	require.Equal(t, "0.50000000", v.Amount)
	require.Equal(t, v.Amount, v.Trial.Remaining)
	require.Equal(t, "0.20000000", v.Frozen)
	require.Equal(t, before, scalar("SELECT row_to_json(ua)::text FROM user_affiliates ua WHERE user_id=$1", id))
	other, e := store.Balance(ctx, b)
	require.NoError(t, e)
	require.Equal(t, "0.00000000", other.Amount)
	exec("UPDATE user_affiliates SET trial_expired_amount=0.4 WHERE user_id=$1", id)
	require.Equal(t, "0.10000000", read().Trial.Remaining)
	exec("UPDATE user_affiliates SET trial_expires_at=NOW()-INTERVAL '1 second' WHERE user_id=$1", id)
	require.True(t, read().Pending)
	require.Equal(t, "0.00000000", read().Trial.Remaining)
	require.Equal(t, "active", scalar("SELECT trial_bonus_status FROM user_affiliates WHERE user_id=$1", id))
	now := time.Now()
	_, e = store.Usage(ctx, a, now.Add(-time.Hour), now, 5)
	require.NoError(t, e)
	exec(`INSERT INTO ops_error_logs(user_id,error_phase,error_type,severity,status_code,error_message,created_at)
 VALUES ($1,'request','rate_limit_error','error',429,'private',NOW()),($2,'auth','auth','error',401,'hidden',NOW())`, id, b.UserID)
	f, e := store.Failures(ctx, a, now.Add(-time.Hour), time.Now().Add(time.Second), 5)
	require.NoError(t, e)
	require.Len(t, f, 1)
	require.Equal(t, "rate_limit", f[0].Category)
	group := func(platform string) int64 {
		g, e := client.Group.Create().SetName(platform + suffix).SetPlatform(platform).Save(ctx)
		require.NoError(t, e)
		return g.ID
	}
	g1, g2 := group(service.PlatformAnthropic), group(service.PlatformGemini)
	repo := NewAPIKeyRepository(client, db)
	users := NewUserRepository(client, db)
	cfg := &config.Config{}
	cfg.APIKeyCreate.MaxActivePerUser = 2
	keys := service.NewAPIKeyService(repo, users, NewGroupRepository(client, db), NewUserSubscriptionRepository(client), nil, nil, cfg)
	db.SetMaxOpenConns(1)
	defer db.SetMaxOpenConns(0)
	waited := db.Stats().WaitCount
	createBound := func(action string, p assistant.KeyPayload) error {
		single, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		_, _, err := keys.CreateAssistantKey(single, a, store, action, p)
		return err
	}
	p := assistant.KeyPayload{Name: "development", GroupIDs: []int64{g1, g2}}
	action := uuid.NewString()
	create := func(tx context.Context) (int64, string, error) {
		k, e := keys.Create(tx, id, service.CreateAPIKeyRequest{Name: p.Name, GroupIDs: p.GroupIDs})
		if e != nil {
			return 0, "", e
		}
		return k.ID, k.Key, nil
	}
	// A deliberately failing JSONB UPDATE must roll back the main INSERT.
	defer func() {
		_, _ = db.ExecContext(ctx, "ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS assistant_inject_failure")
	}()
	exec(fmt.Sprintf("ALTER TABLE api_keys ADD CONSTRAINT assistant_inject_failure CHECK(user_id<>%d OR extra_group_ids IS NULL)", id))
	_, _, e = create(ctx)
	require.Error(t, e)
	e = createBound(action, p)
	require.Error(t, e)
	exec("ALTER TABLE api_keys DROP CONSTRAINT assistant_inject_failure")
	require.Equal(t, "0", scalar("SELECT count(*) FROM api_keys WHERE user_id=$1", id))
	require.Equal(t, "0", scalar("SELECT count(*) FROM idempotency_records WHERE idempotency_key_hash=$1", store.mac("create_key", action)))
	concurrent := func(fn func() error) {
		var successes atomic.Int32
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				if fn() == nil {
					successes.Add(1)
				}
			})
		}
		wg.Wait()
		require.Equal(t, int32(1), successes.Load())
	}
	ticket, e := store.Issue(ctx, a, "v1", "create_key", p)
	require.NoError(t, e)
	concurrent(func() error {
		first, e := store.Claim(ctx, a, "v1", "create_key", ticket.ID, ticket.Token, p)
		if e != nil || !first {
			return assistant.ErrStale
		}
		return createBound(ticket.ID, p)
	})
	require.Equal(t, waited, db.Stats().WaitCount, "MaxOpenConns=1 cannot borrow a second connection")
	t.Log("MaxOpenConns=1, connection waits=0")
	db.SetMaxOpenConns(4)
	require.Equal(t, "1", scalar("SELECT count(*) FROM api_keys WHERE user_id=$1", id))
	require.Equal(t, fmt.Sprint(g2), scalar("SELECT extra_group_ids->>0 FROM api_keys WHERE user_id=$1", id))
	secret := scalar("SELECT key FROM api_keys WHERE user_id=$1", id)
	raw := scalar("SELECT response_body FROM idempotency_records WHERE idempotency_key_hash=$1", store.mac("create_key", ticket.ID))
	require.NotContains(t, raw, secret)
	require.NotContains(t, raw, `"key":`)
	receipt, e := store.Replay(ctx, a, ticket.ID, p)
	require.NoError(t, e)
	require.Equal(t, secret[len(secret)-4:], receipt.Suffix)
	accountID := scalar("INSERT INTO accounts(name,platform,type) VALUES($1,'gemini','apikey') RETURNING id", suffix)
	exec(`INSERT INTO usage_logs(user_id,api_key_id,account_id,model,requested_model,billing_type,input_tokens,output_tokens,actual_cost,created_at)
 SELECT $1,$2,$3,'internal-only','gpt-5',n%2,10,2,.01,NOW()-n*INTERVAL '1 minute' FROM generate_series(1,7)n`, id, receipt.ID, accountID)
	u, e := store.Usage(ctx, a, now.Add(-time.Hour), time.Now(), 5)
	require.NoError(t, e)
	require.Len(t, u.Recent, 5)
	require.EqualValues(t, 7, u.Requests)
	require.Equal(t, "0.07000000", u.Actual)
	require.Equal(t, "subscription", u.Recent[0].Billing)
	require.Equal(t, "balance", u.Recent[1].Billing)
	require.Equal(t, "gpt-5", *u.Recent[0].Model)
	u, e = store.Usage(ctx, b, now.Add(-time.Hour), time.Now(), 5)
	require.NoError(t, e)
	require.Empty(t, u.Recent)
	require.Zero(t, u.Requests)
	_, e = store.Replay(ctx, b, ticket.ID, p)
	require.Error(t, e)
	e = createBound(ticket.ID, p)
	require.Error(t, e)
	red := service.NewRedeemService(NewRedeemCodeRepository(client), users, nil, nil, nil, client, nil, nil)
	for _, v := range []struct {
		kind    string
		value   float64
		expired bool
	}{{"balance", -2, false}, {"balance", 0, false}, {"subscription", 1, false}, {"concurrency", 2, false}, {"balance", 1, true}, {"balance", 5, false}} {
		code := strings.ReplaceAll(uuid.NewString(), "-", "")
		q := client.RedeemCode.Create().SetCode(code).SetValue(v.value).SetType(v.kind).SetStatus(service.StatusUnused)
		if v.expired {
			q.SetExpiresAt(time.Now().Add(-time.Hour))
		}
		rec, e := q.Save(ctx)
		require.NoError(t, e)
		snapshot, e := red.AssistantPreview(ctx, b, code)
		if v.value != 5 {
			require.Error(t, e)
			require.Error(t, red.AssistantRedeem(ctx, b, code, assistant.Preview{Value: 1, ID: rec.ID}))
			require.Equal(t, "unused", scalar("SELECT status FROM redeem_codes WHERE id=$1", rec.ID))
			continue
		}
		require.NoError(t, e)
		exec("UPDATE redeem_codes SET value=4 WHERE id=$1", rec.ID)
		require.Error(t, red.AssistantRedeem(ctx, b, code, snapshot))
		exec("UPDATE redeem_codes SET value=5 WHERE id=$1", rec.ID)
		concurrent(func() error { return red.AssistantRedeem(ctx, b, code, snapshot) })
	}
	other, e = store.Balance(ctx, b)
	require.NoError(t, e)
	require.Equal(t, "5.00000000", other.Amount)
	paid, e = store.Paid(ctx, b)
	require.NoError(t, e)
	require.False(t, paid)
	rawB, _ := json.Marshal(other)
	require.NotContains(t, string(rawB), suffix)
}
