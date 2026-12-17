package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type scopedAssistantReader struct {
	assistant.Store
	read int64
}

func (s *scopedAssistantReader) Balance(_ context.Context, a assistant.AuthSubject) (assistant.Balance, error) {
	s.read = a.UserID
	return assistant.Balance{Amount: "18.50000000", Frozen: "10"}, nil
}
func TestAssistantScope(t *testing.T) {
	for _, a := range []assistant.AuthSubject{{}, {UserID: 1, SessionID: "s"}, {UserID: 1, Role: service.RoleUser}, {UserID: 1, SessionID: "s", Role: service.RoleAdmin}, {UserID: 42, SessionID: "s", Role: service.RoleUser}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: a.UserID})
		c.Set(string(middleware.ContextKeyUserRole), a.Role)
		c.Set(middleware.ContextKeySessionID, a.SessionID)
		sub, ok := assistantSubject(c)
		require.Equal(t, a.UserID == 42, ok)
		reader := &scopedAssistantReader{}
		h := &AssistantHandler{store: reader}
		var frames []string
		emit := func(kind string, data any) error { frames = append(frames, kind); return nil }
		result, e := h.lookup(t.Context(), sub, assistant.Config{}, assistant.Turn{}, assistant.BalanceTool, func() bool { return true }, emit)
		if !ok {
			require.Error(t, e)
			require.Zero(t, reader.read)
			require.Empty(t, frames)
			continue
		}
		require.NoError(t, e)
		require.Equal(t, a.UserID, reader.read)
		require.Equal(t, []string{"status", "status", "fact"}, frames)
		raw, e := json.Marshal(result)
		require.NoError(t, e)
		require.Contains(t, string(raw), "positive")
		require.NotContains(t, string(raw), "18.5")
		frames = nil
		_, e = h.lookup(t.Context(), sub, assistant.Config{}, assistant.Turn{}, assistant.BalanceTool, func() bool { return false }, emit)
		require.ErrorIs(t, e, assistant.ErrDisabled)
		require.NotContains(t, frames, "fact")
	}
}
func TestAssistantGuardAndFrame(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/keys", nil)
	h := &AssistantHandler{}
	h.ConfirmKey(c)
	require.False(t, c.IsAborted())
	c.Request.Header.Set("X-Assistant-Action", "")
	h.ConfirmKey(c)
	require.True(t, c.IsAborted())
	require.Equal(t, 403, w.Code)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/", nil)
	s := assistantStream{c: c, id: "turn"}
	require.NoError(t, s.send("status", gin.H{"state": "run"}))
	require.NoError(t, s.send("error", gin.H{"code": "invalid"}))
	require.Error(t, s.send("done", nil))
	require.NotContains(t, w.Body.String(), "done")
	require.Contains(t, w.Body.String(), `"seq":2`)
}
func TestAssistantPricing(t *testing.T) {
	price, rate := .000002, .5
	g := modelPlazaGroup{RateMultiplier: 3, UserRateMultiplier: &rate}
	m := modelPlazaModel{Name: "gpt-5", Pricing: &userSupportedModelPricing{InputPrice: &price, OutputPrice: &price}}
	require.Equal(t, 1., *quoteOffer(g, m, "GPT").Input)
	g.PeakRateEnabled = true
	require.True(t, quoteOffer(g, m, "GPT").Conditional)
	g.PeakRateEnabled = false
	m.Pricing.BillingMode = "image"
	g.ImageRateIndependent = true
	g.ImageRateMultiplier = 2
	m.Pricing.PerRequestPrice = &rate
	require.Equal(t, 1., *quoteOffer(g, m, "image").UnitPrice)
	single := .12
	m.Pricing.Intervals = []userPricingIntervalDTO{{PerRequestPrice: &single}}
	require.Equal(t, .24, *quoteOffer(g, m, "image").UnitPrice)
	require.Equal(t, 45*time.Second, modelPlazaCacheTTL)
}

type quoteRefs struct{ assistant.Store }

func (quoteRefs) Ref(_ context.Context, _ assistant.AuthSubject, id int64, _ string) (string, error) {
	return fmt.Sprint("ref-", id), nil
}
func TestAssistantDisplayAndQuoteIdentity(t *testing.T) {
	one := service.Group{ID: 11, Name: "Claude 官网", I18n: service.GroupI18n{"en": {Name: "Standard"}}, RateMultiplier: 1.5, ModelFamilies: []string{"claude"}}
	two := one
	two.ID = 22
	two.Name = "Claude 优惠"
	two.RateMultiplier = 0.85
	rates := map[int64]float64{11: 0.7}
	a, b := displayGroup(one, rates, "en"), displayGroup(two, rates, "en")
	require.Equal(t, a.Label, b.Label)
	require.Equal(t, .7, a.Rate)
	require.Equal(t, .85, b.Rate)
	require.Equal(t, two.Name, displayGroup(two, rates, "zh").Label)
	one.SortOrder = 999
	require.Equal(t, a.snapshot, displayGroup(one, rates, "en").snapshot)
	a.Ref = "a"
	b.Ref = "b"
	items := []assistantGroup{a, b}
	markConflicts(items)
	require.Equal(t, []string{"b"}, items[0].Conflicts)
	require.Equal(t, []string{"a"}, items[1].Conflicts)
	price := .000002
	custom := .7
	models := []modelPlazaModel{{Name: "o3-mini", Pricing: &userSupportedModelPricing{InputPrice: &price, OutputPrice: &price}}, {Name: "other-1"}}
	catalog := []modelPlazaGroup{{ID: 22, Models: models, Name: b.Label, RateMultiplier: .85}, {ID: 11, Models: models, Name: a.Label, UserRateMultiplier: &custom}, {ID: 33, Models: models, Name: "hidden"}}
	h := &AssistantHandler{store: quoteRefs{}}
	turn := assistant.Turn{Text: "o3-mini 价格"}
	f, summary, e := h.projectOffers(t.Context(), assistant.AuthSubject{}, turn, catalog, items, time.Now())
	require.NoError(t, e)
	raw, _ := json.Marshal(summary)
	require.NotContains(t, string(raw), "Standard")
	offers, ok := f["offers"].([]assistantOffer)
	require.True(t, ok)
	require.Len(t, offers, 2)
	require.Equal(t, "ref-11", offers[0].Ref)
	require.Equal(t, "ref-22", offers[1].Ref)
	require.Equal(t, .7, offers[0].Rate)
	require.Equal(t, "o3-mini", offers[1].Model)
	turn = assistant.Turn{Quick: assistant.Quote, Models: []string{"unlisted-9"}}
	f, _, e = h.projectOffers(t.Context(), assistant.AuthSubject{}, turn, catalog, items, time.Now())
	require.NoError(t, e)
	require.Empty(t, f["offers"])
	require.Equal(t, turn.Models, f["missing"])
	fallback := displayGroup(service.Group{ModelFamilies: []string{"claude"}, RateMultiplier: 1.2}, nil, "zh")
	require.Contains(t, fallback.Label, "余额")
	require.Contains(t, fallback.Label, "1.2×")
}
func TestAssistantRealFamilyConflicts(t *testing.T) {
	var items []assistantGroup
	for i, families := range [][]string{{"grok"}, {"deepseek"}, {"grok"}, {"deepseek", "claude"}, {"claude"}} {
		item := displayGroup(service.Group{ModelFamilies: families}, nil, "zh")
		item.Ref = fmt.Sprint(i)
		items = append(items, item)
	}
	markConflicts(items)
	require.Equal(t, items[0].Families, items[1].Families)
	require.Equal(t, []string{"2"}, items[0].Conflicts)
	require.ElementsMatch(t, []string{"1", "4"}, items[3].Conflicts)
}
func TestAssistantWriteErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{service.ErrAPIKeyCountExceeded, "key_limit"}, {service.ErrAPIKeyCreateLimited, "limited"}, {service.ErrGroupNotAllowed, "stale"},
		{service.ErrRedeemCodeExpired, "code_expired"}, {service.ErrRedeemCodeUsed, "code_used"}, {assistant.ErrCommitUnknown, "check_records"}, {assistant.ErrUnavailable, "not_committed"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		actionError(c, tc.err)
		require.Contains(t, w.Body.String(), tc.want)
	}
}

func TestAssistantActionHeaders(t *testing.T) {
	const id = "f1ecd274-a567-4315-a112-f9cbdc82f764"
	for _, tc := range []struct {
		actions, ids []string
		valid        bool
	}{
		{[]string{"ticket"}, []string{id}, true},
		{[]string{"ticket", "ticket"}, []string{id}, false},
		{[]string{"ticket"}, []string{id, id}, false},
		{[]string{"ticket"}, nil, false},
		{[]string{"ticket"}, []string{"invalid"}, false},
		{[]string{""}, []string{id}, false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		c.Request.Header["X-Assistant-Action"] = tc.actions
		c.Request.Header["Idempotency-Key"] = tc.ids
		require.Equal(t, tc.valid, validAssistantActionHeaders(c))
	}
}
