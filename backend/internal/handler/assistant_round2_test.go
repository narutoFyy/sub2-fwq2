package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAssistantQuoteTargetResolution(t *testing.T) {
	price := .000002
	var models []modelPlazaModel
	for _, id := range []string{"o3-mini", "gpt-6.2", "foo", "gpt-image-1"} {
		models = append(models, modelPlazaModel{Name: id, Pricing: &userSupportedModelPricing{InputPrice: &price, OutputPrice: &price}})
	}
	catalog := []modelPlazaGroup{{ID: 1, Models: models}, {ID: 2, Models: []modelPlazaModel{{Name: "foobar"}}}}
	groups := []assistantGroup{displayGroup(service.Group{ID: 1, Name: "Standard"}, nil, "en")}
	h := &AssistantHandler{store: quoteRefs{}}
	all := []string{"o3-mini", "gpt-6.2", "foo", "gpt-image-1"}
	for _, tc := range []struct {
		q                    string
		ids, offers, missing []string
	}{
		{"Which model is cheapest?", nil, all, nil},
		{"What's the cheapest model?", nil, all, nil},
		{"What’s the cheapest model?", nil, all, nil},
		{"Compare prices across groups", nil, all, nil},
		{"Can you compare the prices of different models?", nil, all, nil},
		{"What's the price of o3-mini?", []string{"o3-mini"}, []string{"o3-mini"}, nil},
		{"What’s the price of o3-mini?", []string{"o3-mini"}, []string{"o3-mini"}, nil},
		{"Could you quickly compare current model prices across available groups?", nil, all, nil},
		{"Compare prices of foo and foobar", []string{"foo", "foobar"}, []string{"foo"}, []string{"foobar"}},
		{"foobar 哪个分组便宜？", []string{"foobar"}, nil, []string{"foobar"}},
		{"foobar 这个模型多少钱？", []string{"foobar"}, nil, []string{"foobar"}},
		{"What is the price for foobar?", []string{"foobar"}, nil, []string{"foobar"}},
		{"foo 和 gpt-6.2 比价", []string{"foo", "gpt-6.2"}, []string{"foo", "gpt-6.2"}, nil},
		{"o3-mini 和 foobar 比价", []string{"o3-mini", "foobar"}, []string{"o3-mini"}, []string{"foobar"}},
		{"o3-mini 和 gpt-6.2 比价", []string{"o3-mini", "gpt-6.2"}, []string{"o3-mini", "gpt-6.2"}, nil},
		{"Compare FOO and o3-mini with foobar", []string{"foo", "o3-mini", "foobar"}, []string{"foo", "o3-mini"}, []string{"foobar"}},
		{"哪个分组最便宜？", nil, all, nil}, {"Compare model prices", nil, all, nil},
	} {
		t.Run(tc.q, func(t *testing.T) {
			turn := assistant.Turn{Text: tc.q, Locale: "zh", Timezone: "UTC", ID: uuid.NewString()}
			for round := 0; round < 2; round++ {
				require.NoError(t, turn.Normalize())
				turn = turn.WithCall(assistant.ToolCall{Name: assistant.Quote})
				fact, _, e := h.projectOffers(t.Context(), assistant.AuthSubject{}, turn, catalog, groups, time.Now())
				require.NoError(t, e)
				raw, e := json.Marshal(fact)
				require.NoError(t, e)
				var data struct {
					Query struct {
						Models []string `json:"quote_models"`
						Coding bool     `json:"coding"`
					}
					Offers  []assistantOffer
					Missing []string
				}
				require.NoError(t, json.Unmarshal(raw, &data))
				require.Equal(t, append([]string{}, tc.ids...), data.Query.Models)
				require.ElementsMatch(t, tc.missing, data.Missing)
				var offered []string
				for _, o := range data.Offers {
					offered = append(offered, o.Model)
					require.Equal(t, "ref-1", o.Ref)
					require.False(t, o.Conditional)
					require.NotNil(t, o.Input)
				}
				require.ElementsMatch(t, tc.offers, offered)
				turn = assistant.Turn{ID: uuid.NewString(), Locale: "zh", Timezone: "UTC", Quick: assistant.Quote, Models: data.Query.Models, Coding: data.Query.Coding}
			}
		})
	}
}

func TestAssistantRedactedQuoteOffers(t *testing.T) {
	price := .000002
	var models []modelPlazaModel
	for _, id := range []string{"claude-sonnet-4-6", "claude-fable-5-2", "gemini-4-hydrogen", "other-1"} {
		models = append(models, modelPlazaModel{Name: id, Pricing: &userSupportedModelPricing{InputPrice: &price, OutputPrice: &price}})
	}
	groups := []assistantGroup{displayGroup(service.Group{ID: 1, Name: "Standard", RateMultiplier: 1}, nil, "zh")}
	h := &AssistantHandler{store: quoteRefs{}}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"claude-sonnet-4-6 价格多少？", []string{"claude-sonnet-4-6"}},
		{"claude-fable-5-2 和 gemini-4-hydrogen 哪个分组便宜？", []string{"claude-fable-5-2", "gemini-4-hydrogen"}},
	} {
		turn := assistant.Turn{Text: assistant.Redact(tc.q)}
		fact, _, err := h.projectOffers(t.Context(), assistant.AuthSubject{}, turn, []modelPlazaGroup{{ID: 1, RateMultiplier: 1, Models: models}}, groups, time.Now())
		require.NoError(t, err)
		var got []string
		offers, ok := fact["offers"].([]assistantOffer)
		require.True(t, ok)
		for _, offer := range offers {
			got = append(got, offer.Model)
			require.Equal(t, 2., *offer.Input)
		}
		require.ElementsMatch(t, tc.want, got)
	}
}

type assistantUsagePeriods struct {
	assistant.Store
	previous, current assistant.Usage
	windows           [][2]time.Time
}

func (p *assistantUsagePeriods) Usage(_ context.Context, _ assistant.AuthSubject, from, to time.Time, _ int) (assistant.Usage, error) {
	p.windows = append(p.windows, [2]time.Time{from, to})
	if len(p.windows) == 1 {
		return p.current, nil
	}
	return p.previous, nil
}
func TestAssistantMeasuredDirections(t *testing.T) {
	for _, tc := range []struct {
		previous          assistant.Usage
		comparison, spend string
	}{
		{assistant.Usage{Requests: 1, Actual: "1.50"}, "preceding_equal_period", "up"},
		{assistant.Usage{Requests: 1, Actual: "3.00"}, "preceding_equal_period", "down"},
		{assistant.Usage{Requests: 1, Actual: "2.00"}, "preceding_equal_period", "unchanged"},
		{assistant.Usage{}, "unavailable", ""},
	} {
		periods := &assistantUsagePeriods{current: assistant.Usage{Requests: 2, Actual: "2.00"}, previous: tc.previous}
		h := &AssistantHandler{store: periods}
		turn := assistant.Turn{Text: "为什么我最近用量变少了？", Locale: "zh", Client: "codex"}
		topic := assistant.UsageTool
		summary, e := h.lookup(t.Context(), assistant.AuthSubject{UserID: 1, Role: service.RoleUser, SessionID: "local"}, assistant.Config{}, turn, topic, func() bool { return true }, func(string, any) error { return nil })
		require.NoError(t, e)
		require.Len(t, periods.windows, 2)
		require.Equal(t, periods.windows[0][0], periods.windows[1][1])
		require.Equal(t, periods.windows[0][1].Sub(periods.windows[0][0]), periods.windows[1][1].Sub(periods.windows[1][0]))
		info, ok := summary.(gin.H)
		require.True(t, ok)
		require.Equal(t, tc.comparison, info["comparison"])
		if tc.spend == "" {
			require.NotContains(t, info, "spend")
		} else {
			require.Equal(t, tc.spend, info["spend"])
		}
	}
}
func TestAssistantGuideLookup(t *testing.T) {
	h := &AssistantHandler{}
	for _, locale := range []string{"zh", "en"} {
		for _, step := range []string{"", "import"} {
			tr := assistant.Turn{Locale: locale, Step: step, Client: "codex"}
			summary, e := h.lookup(t.Context(), assistant.AuthSubject{UserID: 1, Role: service.RoleUser, SessionID: "local"}, assistant.Config{}, tr, assistant.Guide, func() bool { return true }, func(string, any) error { return nil })
			require.NoError(t, e)
			require.NotNil(t, summary)
			raw, e := json.Marshal(summary)
			require.NoError(t, e)
			require.LessOrEqual(t, len(raw), 1024)
			if step == "" {
				require.Contains(t, string(raw), "titles")
			} else {
				require.Contains(t, string(raw), "actions")
			}
		}
	}
}
func TestAssistantNativeWriteOutcomes(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		message string
	}{
		{errors.New("failure before commit"), 503, "not_committed"}, {assistant.ErrCommitUnknown, 503, "check_records"}, {assistant.ErrUnavailable, 503, "not_committed"},
		{service.ErrRedeemCodeUsed, 409, "code_used"}, {service.ErrAPIKeyCountExceeded, 409, "key_limit"}, {assistant.ErrLimited, 429, "limited"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		actionError(c, tc.err)
		require.Equal(t, tc.status, w.Code)
		var response struct{ Message string }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.Equal(t, tc.message, response.Message)
	}
}
