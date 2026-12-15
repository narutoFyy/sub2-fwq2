//go:build unit

package server_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type siteModel struct {
	summary []byte
	crash   bool
}
type measuredStore struct {
	assistant.Store
	reservations int
	settlements  int
	last         time.Duration
}

func (s *measuredStore) Reserve(ctx context.Context, a assistant.AuthSubject, ip, turn string, paid bool, c assistant.Config) (assistant.Lease, error) {
	s.reservations++
	return s.Store.Reserve(ctx, a, ip, turn, paid, c)
}

func (s *measuredStore) Settle(ctx context.Context, l assistant.Lease, cost int64, outcome time.Duration) error {
	s.settlements++
	s.last = outcome
	return s.Store.Settle(ctx, l, cost, outcome)
}

func (m *siteModel) Run(_ context.Context, b assistant.BoundedRequest, _ func(string) error) (assistant.Cost, error) {
	if m.crash {
		panic("test model panic")
	}
	v, e := b.Lookup()
	m.summary, _ = json.Marshal(v)
	return assistant.Cost{MicroUSD: 1200}, e
}
func TestAssistantFlow(t *testing.T) {
	dir := os.Getenv("ASSISTANT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires disposable local assistant_test database and Redis")
	}
	require.True(t, filepath.IsAbs(dir) && !strings.ContainsAny(dir, " \n\t'"))
	db, e := sql.Open("postgres", "host="+dir+" port=55429 dbname=assistant_test sslmode=disable")
	require.NoError(t, e)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	r := redis.NewClient(&redis.Options{Network: "unix", Addr: filepath.Join(dir, "redis.sock")})
	defer func() { _ = r.Close() }()
	cfg := &config.Config{}
	cfg.JWT.Secret = uuid.NewString()
	cfg.JWT.ExpireHour = 1
	repo := repository.NewUserRepository(client, db)
	sr := repository.NewSettingRepository(client)
	settings := service.NewSettingService(sr, cfg)
	red := repository.NewRedeemCodeRepository(client)
	auth := service.NewAuthService(client, repo, red, nil, cfg, settings, nil, nil, nil, nil, nil, nil, nil)
	users := service.NewUserService(repo, sr, nil, nil)
	groups := repository.NewGroupRepository(client, db)
	keys := service.NewAPIKeyService(repository.NewAPIKeyRepository(client, db), repo, groups, repository.NewUserSubscriptionRepository(client), repository.NewUserGroupRateRepository(db), nil, cfg)
	plaza := handler.ProvideModelPlazaHandler(service.NewModelPlazaService(repository.NewChannelRepository(db), groups, nil, nil, nil), keys, settings, nil)
	store := &measuredStore{Store: repository.NewAssistantStore(db, client, r, cfg)}
	model := &siteModel{}
	h := handler.NewAssistantHandler(store, model, settings, keys, service.NewRedeemService(red, repo, nil, nil, nil, client, nil, nil), plaza, auth, users)
	c := assistant.Defaults()
	c.Enabled = true
	c.Keys = true
	c.Redeem = true
	c.Inference = true
	c.GroupID = 1
	require.NoError(t, settings.SetAssistantConfig(ctx, c))
	mint := func(role string) (string, int64) {
		user, e := client.User.Create().SetEmail(uuid.NewString() + "@example.invalid").SetRole(role).SetPasswordHash("test").SetBalance(0).Save(ctx)
		require.NoError(t, e)
		u, e := users.GetByID(ctx, user.ID)
		require.NoError(t, e)
		token, e := auth.GenerateToken(ctx, u)
		require.NoError(t, e)
		return token, u.ID
	}
	token, uid := mint(service.RoleUser)
	another, _ := mint(service.RoleUser)
	admin, _ := mint(service.RoleAdmin)
	engine := gin.New()
	v := engine.Group("/api/v1", gin.HandlerFunc(middleware.NewJWTAuthMiddleware(auth, users, settings, nil)))
	v.GET("/assistant/config", h.Config)
	v.POST("/assistant/turn", h.Turn)
	v.POST("/assistant/redeem-preview", h.Preview)
	v.POST("/keys", h.ConfirmKey, func(c *gin.Context) { c.Status(204) })
	v.POST("/redeem", h.ConfirmRedeem, func(c *gin.Context) { c.Status(204) })
	request := func(bearer, path string, body any, ticket assistant.Ticket) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		method := "POST"
		if body == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if ticket.ID != "" {
			req.Header.Set("X-Assistant-Action", ticket.Token)
			req.Header.Set("Idempotency-Key", ticket.ID)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	var no assistant.Ticket
	require.Equal(t, 401, request("", "assistant/config", nil, no).Code)
	require.Equal(t, 403, request(admin, "assistant/config", nil, no).Code)
	w := request(token, "assistant/config", nil, no)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "group_id")
	require.NotContains(t, w.Body.String(), "gemini")
	require.Equal(t, 400, request(token, "assistant/turn", gin.H{"user_id": uid}, no).Code)
	require.Equal(t, 204, request(token, "keys", gin.H{}, no).Code)
	require.Equal(t, 204, request(token, "redeem", gin.H{}, no).Code)
	count := func(q string) int { var n int; require.NoError(t, db.QueryRowContext(ctx, q, uid).Scan(&n)); return n }
	snapshot := func() []int {
		return []int{count("SELECT COUNT(*) FROM usage_logs WHERE user_id=$1"), count("SELECT COUNT(*) FROM api_keys WHERE user_id=$1"), count("SELECT COUNT(*) FROM user_affiliate_ledger WHERE user_id=$1"), count("SELECT COUNT(*) FROM user_affiliates WHERE user_id=$1"), count("SELECT COUNT(*) FROM users WHERE id=$1 AND balance=0 AND frozen_balance=0")}
	}
	before := snapshot()
	send := func(body gin.H) string {
		body["turn_id"] = uuid.NewString()
		body["locale"] = "zh"
		body["timezone"] = "Asia/Shanghai"
		w := request(token, "assistant/turn", body, no)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
		require.Equal(t, "no-store, no-transform", w.Header().Get("Cache-Control"))
		require.Equal(t, "no", w.Header().Get("X-Accel-Buffering"))
		return w.Body.String()
	}
	require.NoError(t, sr.Set(ctx, service.SettingKeyAllowUserViewErrorRequests, "false"))
	require.NoError(t, sr.Set(ctx, service.SettingKeyModelPlazaEnabled, "false"))
	for _, query := range []string{"现在余额还有多少钱？", "查一下冻结余额", "我的试用额还有多少"} {
		frame := send(gin.H{"text": query})
		require.Contains(t, frame, `"tool":"my_balance"`)
		require.Contains(t, frame, `"inferred":false`)
		require.NotContains(t, frame, `"tool":"plaza_quote"`)
	}
	for _, query := range []string{"昨天的消费", "昨天为什么消费变高了？", "昨日余额和消费", "yesterday balance and usage"} {
		frame := send(gin.H{"text": query})
		require.Contains(t, frame, `"state":"options"`)
		require.Contains(t, frame, `"code":"window"`)
		require.NotContains(t, frame, `"type":"fact"`)
	}
	text := send(gin.H{"text": "我的余额"})
	require.Empty(t, model.summary)
	for _, q := range []string{"今天为什么失败了？", "近1h消费", "为什么报401", "gpt-6.2 哪个分组便宜？", "今天余额和用量", "近1h余额和消费"} {
		result := send(gin.H{"text": q})
		if q != "今天余额和用量" {
			require.Contains(t, result, `"state":"options"`, q)
		}
	}
	require.Empty(t, model.summary)
	w = request(token, "assistant/config", nil, no)
	require.Contains(t, w.Body.String(), `"remaining":8`)
	require.Zero(t, store.reservations)
	require.Zero(t, store.settlements)
	text = send(gin.H{"text": "体验金和主余额先扣哪个？"})
	require.Contains(t, text, `"type":"fact"`)
	require.Contains(t, text, `"type":"done"`)
	require.NotContains(t, text, "example.invalid")
	require.Contains(t, string(model.summary), "balance_state")
	require.NotContains(t, string(model.summary), "0.00000000")
	require.Equal(t, before, snapshot())
	require.Equal(t, 1, store.settlements)
	model.crash = true
	require.Panics(t, func() { send(gin.H{"text": "为什么最近账单上涨？"}) })
	require.Equal(t, 2, store.settlements)
	require.Equal(t, assistant.Neutral, store.last)
	model.crash = false
	hidden, e := client.Group.Create().SetName("hidden-" + uuid.NewString()).SetPlatform("anthropic").SetSortOrder(-999).Save(ctx)
	require.NoError(t, e)
	require.NoError(t, sr.Set(ctx, service.SettingKeyModelPlazaHiddenGroupIDs, fmt.Sprintf("[%d]", hidden.ID)))
	name := "private-" + uuid.NewString()
	_, e = client.Group.Create().SetName(name).SetSortOrder(-50).SetI18n(service.GroupI18n{"zh": {Name: "Claude 标准"}}).SetPlatform("anthropic").Save(ctx)
	require.NoError(t, e)
	raw := send(gin.H{"quick": "prepare_key"})
	require.NotContains(t, raw, hidden.Name)
	require.NotContains(t, raw, name)
	require.Contains(t, raw, "Claude 标准")
	var items []struct{ Ref string }
	var ticket assistant.Ticket
	var payload assistant.KeyPayload
	parse := func(raw string) {
		seq := 0
		done := false
		for _, frame := range strings.Split(strings.TrimSpace(raw), "\n\n") {
			var f struct {
				Type    string
				Seq     int
				Payload struct {
					assistant.Ticket
					Payload assistant.KeyPayload
					Data    struct{ Items []struct{ Ref string } }
				}
			}
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(frame, "data: ")), &f))
			seq++
			require.False(t, done)
			require.Equal(t, seq, f.Seq)
			if f.Type == "fact" {
				items = f.Payload.Data.Items
			}
			if f.Type == "action" {
				ticket = f.Payload.Ticket
				payload = f.Payload.Payload
			}
			done = f.Type == "done"
		}
		require.True(t, done, raw)
	}
	parse(raw)
	require.NotEmpty(t, items)
	parse(send(gin.H{"quick": "prepare_key", "name": "dev", "group_refs": []string{items[0].Ref}}))
	require.NotEmpty(t, ticket.ID)
	require.Equal(t, 409, request(another, "keys", payload, ticket).Code)
	w = request(token, "keys", payload, ticket)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"key":"sk-`)
	replay := request(token, "keys", payload, ticket)
	require.Equal(t, 200, replay.Code)
	require.NotContains(t, replay.Body.String(), `"key":`)
	require.NotContains(t, replay.Body.String(), "sk-")
	require.Contains(t, replay.Body.String(), `"status":"succeeded"`)
	cfg.APIKeyCreate.MaxActivePerUser = 1
	parse(send(gin.H{"quick": "prepare_key", "name": "dev2", "group_refs": []string{items[0].Ref}}))
	rejected := request(token, "keys", payload, ticket)
	require.Equal(t, 409, rejected.Code)
	require.Contains(t, rejected.Body.String(), "key_limit")
	require.NotContains(t, rejected.Body.String(), "check_records")
	code := strings.ReplaceAll(uuid.NewString(), "-", "")
	_, e = client.RedeemCode.Create().SetType("balance").SetValue(3).SetCode(code).SetStatus("unused").Save(ctx)
	require.NoError(t, e)
	body := gin.H{"code": code}
	w = request(token, "assistant/redeem-preview", body, no)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), code)
	var p struct{ Data assistant.Ticket }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p))
	require.True(t, p.Data.Expires.After(time.Now()))
	w = request(token, "redeem", body, p.Data)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), code)
	require.Equal(t, 1, count("SELECT COUNT(*) FROM users WHERE id=$1 AND balance=3"))
	replay = request(token, "redeem", body, p.Data)
	require.Equal(t, 409, replay.Code)
	require.Contains(t, replay.Body.String(), "code_used")
	c.Enabled = false
	require.NoError(t, settings.SetAssistantConfig(ctx, c))
	require.Equal(t, 403, request(token, "assistant/config", nil, no).Code)
	require.Equal(t, 403, request(token, "keys", payload, ticket).Code)
}
