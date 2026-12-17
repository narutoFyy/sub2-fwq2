package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type feedSettings struct{ service.SettingRepository }

func (feedSettings) GetValue(context.Context, string) (string, error) {
	cfg := service.DefaultGachaConfig()
	cfg.Enabled = true
	b, err := json.Marshal(cfg)
	return string(b), err
}

type feedRepo struct {
	service.GachaRepository
	err error
}

func (r *feedRepo) RecentWins(context.Context) ([]service.GachaWin, error) {
	return []service.GachaWin{{CardID: 49, Rarity: "SSR", Reward: 1.25}}, r.err
}

func TestGachaFeed(t *testing.T) {
	repo := &feedRepo{}
	settings := service.NewSettingService(feedSettings{}, &config.Config{})
	h := NewGachaHandler(service.NewGachaService(repo, settings, nil, nil))
	get := func(id int64) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/gacha/recent-wins?limit=10000", nil)
		if id > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: id})
		}
		h.RecentWins(c)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		return w
	}
	require.Equal(t, 401, get(0).Code)
	for _, id := range []int64{1, 2} {
		w := get(id)
		require.Equal(t, 200, w.Code)
		var body struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.JSONEq(t, `[{"card_id":49,"rarity":"SSR","reward":1.25,"ur_converted":false}]`, string(body.Data))
	}
	repo.err = errors.New("sensitive failure")
	w := get(2)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"data":[]`)
	require.NotContains(t, w.Body.String(), "sensitive")
}

func (feedSettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{service.SettingKeyGachaConfig: `{"enabled":true}`, service.SettingKeyAffiliateEnabled: "true", service.SettingKeyRegistrationEnabled: "true"}, nil
}
func (r *feedRepo) GetGachaActivity(_ context.Context, _ int64, _, _ time.Time, code string) (*service.GachaActivity, error) {
	return &service.GachaActivity{TicketsAvailable: 6, InviteMatches: code == "SELF"}, r.err
}
func (r *feedRepo) GetUserStatus(context.Context, int64, time.Time, time.Time) (*service.GachaUserStatusData, error) {
	return &service.GachaUserStatusData{}, nil
}
func (r *feedRepo) ShareableDraws(_ context.Context, uid int64, batch string, ids []int64) (bool, error) {
	return uid == 7 && batch == "fake" && len(ids) == 1 && ids[0] == 9, r.err
}
func TestGachaShareStatus(t *testing.T) {
	repo := &feedRepo{}
	h := NewGachaHandler(service.NewGachaService(repo, service.NewSettingService(feedSettings{}, &config.Config{}), nil, nil))
	check := func(uid int64, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/gacha/share-check", strings.NewReader(body))
		if uid > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: uid})
		}
		h.ShareStatus(c)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		return w
	}
	const valid = `{"batch_id":"fake","draw_ids":[9],"user_id":7}`
	require.Equal(t, 401, check(0, valid).Code)
	require.Equal(t, 400, check(7, strings.Repeat(" ", 1025)+valid).Code)
	for _, bad := range []string{`{"batch_id":"fake"}`, `{"draw_ids":[9]}`, `{"batch_id":"fake","draw_ids":[0]}`, `{"batch_id":"fake","draw_ids":[1,2]}`, `{"batch_id":"fake","draw_ids":[1,2,3,4,5,6,7,8,9,10,11]}`} {
		require.Equal(t, 400, check(7, bad).Code)
	}
	require.Equal(t, 200, check(7, `{}`).Code)
	require.Contains(t, check(7, valid).Body.String(), `"share_valid":true`)
	require.NotContains(t, check(8, valid).Body.String(), `"share_valid":true`)
	const compact = `{"batch_id":"fake","draw_ids":[9],"compact":true,"preview_code":"SELF"}`
	live := check(7, compact).Body.String()
	for _, key := range []string{`"tickets_available":6`, `"share_valid":true`, `"invite_matches":true`} {
		require.Contains(t, live, key)
	}
	for _, key := range []string{"SELF", "user_id", "recharge_30d", "pools", "today_free", "aff_code", "email"} {
		require.NotContains(t, live, key)
	}
	require.NotContains(t, check(8, compact).Body.String(), "invite_matches")
	require.NotContains(t, check(7, `{"compact":true,"preview_code":"SELF"}`).Body.String(), "invite_matches")
	repo.err = errors.New("db unavailable")
	require.Equal(t, 500, check(7, valid).Code)
}
