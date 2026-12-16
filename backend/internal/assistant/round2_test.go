package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func planQuestion(t *testing.T, question, locale string, call ToolCall) Turn {
	t.Helper()
	turn := Turn{ID: uuid.NewString(), Timezone: "Asia/Shanghai", Locale: locale, Text: question}
	require.NoError(t, turn.Normalize())
	return turn.WithCall(call)
}

func TestAssistantCalendarWindow(t *testing.T) {
	for _, q := range []string{"昨天的消费", "昨天为什么消费变高了？", "昨日消费", "昨天为什么请求失败", "yesterday's spending", "last week usage", "上周用量"} {
		turn := planQuestion(t, q, "zh", ToolCall{Name: UsageTool, Window: "7d"})
		require.NotEmpty(t, turn.Window, q)
		_, _, err := turn.Period(UsageTool, time.Now())
		require.ErrorIs(t, err, ErrInvalid, q)
	}
	plain := planQuestion(t, "查一下消费", "zh", ToolCall{Name: UsageTool})
	require.Empty(t, plain.Window)
	now := time.Now()
	from, _, err := plain.Period(UsageTool, now)
	require.NoError(t, err)
	require.Equal(t, 7*24*time.Hour, now.Sub(from))
}
func TestAssistantGuideResponseObject(t *testing.T) {
	for _, tc := range []struct{ locale, q, step string }{{"zh", "怎么接入 Codex？", ""}, {"en", "How do I connect Claude Code?", ""}, {"zh", "怎么导入 Codex？", "import"}, {"en", "How do I import Codex?", "import"}} {
		turn := planQuestion(t, tc.q, tc.locale, ToolCall{Name: Guide, Step: tc.step})
		require.Equal(t, tc.step, turn.Step)
		summary, err := turn.GuideSummary()
		require.NoError(t, err)
		encoded, err := lookupJSON(summary)
		require.NoError(t, err)
		require.LessOrEqual(t, len(encoded), 1024)
		if tc.step == "" {
			var overview struct{ Titles []string }
			require.NoError(t, json.Unmarshal(encoded, &overview))
			require.Len(t, overview.Titles, 7)
			for i, s := range turn.Guide() {
				require.Equal(t, s.Title, overview.Titles[i])
			}
		} else {
			require.Contains(t, string(encoded), turn.Guide()[4].Title)
			require.NotContains(t, string(encoded), turn.Guide()[0].Title)
		}
		for _, two := range []bool{true, false} {
			calls := 0
			b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: tc.q, Locale: turn.Locale, Explain: two, Lookup: func(call ToolCall) (any, error) { require.Equal(t, Guide, call.Name); return turn.GuideSummary() }}
			_, err = RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
				calls++
				if calls == 1 {
					require.Contains(t, string(body), tc.q)
					return modelResponse(functionFrame), nil
				}
				require.NotContains(t, string(body), `"response":null`)
				if two {
					require.Contains(t, string(body), `"functionResponse"`)
					require.Contains(t, string(body), `"response":`+string(encoded))
				}
				return modelResponse(`data: {"candidates":[{"content":{"parts":[{"text":"OK."}]},"finishReason":"STOP"}]}` + "\n\n"), nil
			}, func(string) error { return nil })
			require.NoError(t, err)
			if two {
				require.Equal(t, 2, calls)
			} else {
				require.Equal(t, 1, calls)
			}
		}
	}
	_, err := lookupJSON(nil)
	require.Error(t, err)
}
func TestAssistantKeyNameContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"development", true}, {"development server", true}, {"developmentserver", false}, {"production_backend", false},
		{strings.Repeat("a", 15), true}, {strings.Repeat("b", 16), false}, {strings.Repeat("9", 19), false}, {strings.Repeat("_", 20), false},
		{"A12345678901234_ B", false}, {"中文 项目-02", true}, {"sk-example", false},
	} {
		require.Equal(t, tc.ok, ValidName(tc.name), tc.name)
		turn := Turn{ID: uuid.NewString(), Locale: "en", Timezone: "UTC", Quick: PrepareKey, Name: tc.name}
		require.Equal(t, tc.ok, turn.Normalize() == nil, tc.name)
	}
}
