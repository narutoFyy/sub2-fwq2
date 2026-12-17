package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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
