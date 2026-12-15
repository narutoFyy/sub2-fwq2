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

func planQuestion(t *testing.T, question, locale string, history ...Intent) Turn {
	t.Helper()
	turn := Turn{ID: uuid.NewString(), Timezone: "Asia/Shanghai", Locale: locale, Text: question, Context: history}
	require.NoError(t, turn.Normalize())
	turn.Plan()
	return turn
}

func TestAssistantBalanceScope(t *testing.T) {
	for _, q := range []string{"现在余额还有多少钱？", "查一下冻结余额", "我被冻结的金额", "我的试用额还有多少钱", "How much is my frozen balance?", "Show frozen funds"} {
		turn := planQuestion(t, q, "zh")
		require.Equal(t, BalanceTool, turn.Intent.Topic, q)
		require.False(t, turn.Intent.Explain(), q)
	}
	for _, q := range []string{"为什么冻结", "冻结规则", "Why are my credits frozen?"} {
		turn := planQuestion(t, q, "zh")
		require.Equal(t, BalanceTool, turn.Intent.Topic)
		require.True(t, turn.Intent.Explain(), q)
	}
	for _, q := range []string{"余额分组的单价多少钱？", "o3-mini 这个模型多少钱？", "gpt-6.2 哪个分组便宜？"} {
		require.Equal(t, Quote, planQuestion(t, q, "zh").Intent.Topic, q)
	}
}
func TestAssistantTrendAndTopicSwitch(t *testing.T) {
	prior := Intent{Client: "codex", Topic: UsageTool, Purpose: "trend", Direction: "up", Window: "7d"}
	for _, tc := range []struct{ q, d, word string }{
		{"我最近用量怎么下降了？", "down", "decreased"}, {"为什么我最近用量变少了？", "down", "decreased"},
		{"Why did my usage drop?", "down", "decreased"}, {"最近消费怎么涨了？", "up", "increased"},
		{"最近账单怎么变化了？", "change", "changed"}, {"那过去24小时呢？", "change", "changed"},
	} {
		turn := planQuestion(t, tc.q, "zh", prior)
		require.Equal(t, UsageTool, turn.Intent.Topic)
		require.Equal(t, tc.d, turn.Intent.Direction)
		if strings.Contains(tc.q, "24") {
			require.Equal(t, "24h", turn.Window)
		}
		b := BoundedRequest{Topic: UsageTool, Locale: turn.Locale, Intent: turn.Intent, Context: turn.Context}
		prompt, question, err := b.instructions()
		require.NoError(t, err)
		require.Contains(t, question, tc.word)
		require.Contains(t, prompt, "measured spend")
		if tc.d != "up" {
			require.NotContains(t, question, "increased")
		}
	}
	for _, tc := range []struct{ q, client string }{{"那 Claude Code 怎么接入？", "claude-code"}, {"那 Codex 怎么配置？", "codex"}, {"Then how do I set up Codex?", "codex"}} {
		turn := planQuestion(t, tc.q, "zh", prior)
		require.Equal(t, Guide, turn.Intent.Topic)
		require.Equal(t, tc.client, turn.Client)
		require.Empty(t, turn.Window)
	}
	prior = Intent{Client: "codex", Topic: Failures, Purpose: "diagnose", Code: "401"}
	follow := planQuestion(t, "那怎么处理？", "zh", prior)
	require.Equal(t, Failures, follow.Intent.Topic)
	require.Equal(t, "401", follow.Intent.Code)
}
func TestAssistantCalendarWindow(t *testing.T) {
	for _, q := range []string{"昨天的消费", "昨天为什么消费变高了？", "昨日消费", "昨天为什么请求失败", "yesterday's spending", "last week usage", "上周用量"} {
		turn := planQuestion(t, q, "zh")
		require.NotEmpty(t, turn.Window, q)
		_, _, err := turn.Period(turn.Intent.Topic, time.Now())
		require.ErrorIs(t, err, ErrInvalid, q)
	}
	plain := planQuestion(t, "查一下消费", "zh")
	require.Empty(t, plain.Window)
	now := time.Now()
	from, _, err := plain.Period(UsageTool, now)
	require.NoError(t, err)
	require.Equal(t, 7*24*time.Hour, now.Sub(from))
}
func TestAssistantGuideResponseObject(t *testing.T) {
	for _, tc := range []struct{ locale, q, step string }{{"zh", "怎么接入 Codex？", ""}, {"en", "How do I connect Claude Code?", ""}, {"zh", "怎么导入 Codex？", "import"}, {"en", "How do I import Codex?", "import"}} {
		turn := planQuestion(t, tc.q, tc.locale)
		require.Equal(t, Guide, turn.Intent.Topic)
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
			b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Topic: Guide, Intent: turn.Intent, Locale: turn.Locale, Explain: two, Lookup: turn.GuideSummary}
			_, err = RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
				calls++
				if two && calls == 1 {
					return modelResponse(functionFrame), nil
				}
				require.NotContains(t, string(body), `"response":null`)
				if two {
					require.Contains(t, string(body), `"functionResponse"`)
					require.Contains(t, string(body), `"response":`+string(encoded))
				} else {
					require.Contains(t, string(body), "Reviewed lookup:")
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
