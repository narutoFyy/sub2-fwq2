package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAssistantInput(t *testing.T) {
	for _, data := range []string{`{"text":"a","text":"b"}`, `{"Text":"a"}`, `{"user_id":1}`, `{"messages":[]}`, `{"text":"x"} {}`, `{"text":null}`, `{"role":"admin"}`, `{"group_ids":[1]}`, `{"confirmed":true}`} {
		require.Error(t, Strict([]byte(data), &Turn{}))
	}
	for _, s := range []string{"a@b.com", "Bearer fake", "https://example.invalid", "sk-ABCDEFGHIJKLMN", "ABCDEFGH-12345678-12345678-12345678", "127.0.0.1", "-----BEGIN PRIVATE KEY"} {
		require.True(t, Sensitive(s), s)
	}
	for _, lang := range []string{"zh", "en"} {
		for _, client := range []string{"claude-code", "codex"} {
			turn := Turn{ID: uuid.NewString(), Locale: lang, Client: client, Timezone: "Asia/Shanghai", Quick: Guide}
			require.NoError(t, turn.Normalize())
			for i, step := range turn.Guide() {
				require.Equal(t, steps[i], step.Step)
				require.Equal(t, "/tutorials/"+client+"#"+step.Step, step.Anchor)
				require.NotEmpty(t, step.Actions)
			}
		}
	}
	for input, tool := range map[string]string{"创建 API 密钥": PrepareKey, "报价模型": Quote, "how to redeem": Guide, "余额": BalanceTool, "check usage": UsageTool, "recent 429": Failures, "show groups": Groups, "兑换额度码": PrepareRedeem, "write a song": ""} {
		turn := Turn{Text: input}
		require.Equal(t, tool, turn.Plan())
	}
}

const functionFrame = `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"internal"},{"thoughtSignature":"opaque","functionCall":{"name":"guide_step","id":"call1","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":150,"candidatesTokenCount":10}}` + "\r\n\r\n"

func modelResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestAssistantProtocol(t *testing.T) {
	calls, lookups := 0, 0
	b := BoundedRequest{Tier: Limits(false), Config: Defaults(), Topic: Guide, Client: "codex", Locale: "zh", Step: "import", Explain: true, Lookup: func() (any, error) { lookups++; return map[string]string{"step": "import"}, nil }}
	send := func(ctx context.Context, body []byte) (*http.Response, error) {
		calls++
		require.True(t, json.Valid(body))
		if calls == 1 {
			require.Contains(t, string(body), "functionDeclarations")
			return modelResponse(functionFrame), nil
		}
		require.Contains(t, string(body), `"thoughtSignature":"opaque"`)
		require.Contains(t, string(body), "functionResponse")
		require.Contains(t, string(body), "call1")
		require.NotContains(t, string(body), "functionDeclarations")
		return modelResponse(": pulse\n\n" + `data: {"response":{"candidates":[{"content":{"parts":[{"text":"导入。"}]}}]}}` + "\n\n" + `data: {"candidates":[{"content":{"parts":[{"text":"然后启用。"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":200,"candidatesTokenCount":20}}` + "\n\n"), nil
	}
	var answer string
	cost, e := RunGemini(t.Context(), b, send, func(text string) error { answer += text; return nil })
	require.NoError(t, e)
	require.Equal(t, 1, lookups)
	require.Equal(t, 2, calls)
	require.Equal(t, int64(750), cost.MicroUSD)
	require.Equal(t, "导入。然后启用。", answer)
	for _, body := range []string{"", ": pulse\n\n", functionFrame[:len(functionFrame)-10], functionFrame + `data: {"error":{"message":"private"}}` + "\n\n", strings.Replace(functionFrame, "STOP", "MALFORMED_FUNCTION_CALL", 1), strings.Replace(functionFrame, "guide_step", "admin", 1), strings.Replace(functionFrame, `"args":{}`, `"args":{"user_id":5}`, 1), strings.Replace(functionFrame, "guide_step", "prepare_key", 1), `data: {"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"private"}]}}]}` + "\n\n"} {
		_, e = RunGemini(t.Context(), b, func(context.Context, []byte) (*http.Response, error) { return modelResponse(body), nil }, func(string) error { t.Fatal("unexpected text"); return nil })
		require.Error(t, e)
		require.Equal(t, 1, lookups)
	}
	_, e = RunGemini(t.Context(), b, func(context.Context, []byte) (*http.Response, error) { return nil, context.Canceled }, nil)
	require.Error(t, e)
	cost, e = RunGemini(t.Context(), b, func(context.Context, []byte) (*http.Response, error) {
		r := modelResponse("")
		r.StatusCode = 429
		r.Header.Set("Retry-After", "75")
		return r, nil
	}, nil)
	require.Error(t, e)
	require.Equal(t, 75*time.Second, cost.Backoff)
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, e = RunGemini(ctx, b, func(ctx context.Context, _ []byte) (*http.Response, error) { <-ctx.Done(); return nil, ctx.Err() }, nil)
	require.Error(t, e)
	require.True(t, errors.Is(ctx.Err(), context.DeadlineExceeded))
}

func TestAssistantIntentRoundTrips(t *testing.T) {
	prior := Intent{Topic: UsageTool, Client: "codex", Purpose: "trend"}
	for _, tc := range []struct{ query, topic, semantic, knowledge, answer string }{
		{"我用 Codex 配置代理老报 401 怎么办？", Failures, "HTTP 401 failures in Codex through a proxy", "proxy forwarding", "Codex 遇到 401 时，先检查代理是否转发了认证信息。"},
		{"我最近消费怎么变高了？", UsageTool, "bill or usage increased", "equal periods", "缺少上期消费对照，无法判断费用上升的原因。"},
		{"体验金和主余额先扣哪个？", BalanceTool, "Which is consumed first", "held trial portion", "普通消费先用有效体验金，批量任务按冻结份额结算。"},
		{"最近账单怎么涨了？", UsageTool, "bill or usage increased", "without", "账单缺少对照数据，无法确认涨幅。"},
		{"怎么导入 Codex？", Guide, "import for Codex", "CC Switch", "在密钥页打开 CC Switch 导入，选择 Codex 再启用。"},
		{"Why did my bill go up?", UsageTool, "bill or usage increased", "equal periods", "Without a comparable period I cannot attribute increased spending."},
		{"How do I redeem credits?", Guide, "redeem", "redeem", "Open the redemption page and enter the code there."},
	} {
		t.Run(tc.query, func(t *testing.T) {
			turn := Turn{ID: uuid.NewString(), Text: tc.query, Locale: "zh", Timezone: "UTC", Context: []Intent{prior, prior}}
			require.NoError(t, turn.Normalize())
			require.Equal(t, tc.topic, turn.Plan())
			require.True(t, turn.Intent.Explain())
			b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Topic: turn.Intent.Topic, Intent: turn.Intent, Context: turn.Context, Client: turn.Client, Locale: turn.Locale, Explain: true, Lookup: func() (any, error) { return map[string]string{"comparison": "unavailable"}, nil }}
			calls := 0
			var text string
			_, e := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
				calls++
				require.Contains(t, string(body), tc.semantic)
				require.Contains(t, strings.ToLower(string(body)), strings.ToLower(tc.knowledge))
				require.Contains(t, string(body), "Previous intents")
				require.NotContains(t, string(body), tc.query)
				if calls == 1 {
					return modelResponse(strings.ReplaceAll(functionFrame, "guide_step", tc.topic)), nil
				}
				require.Contains(t, string(body), "unavailable")
				return modelResponse(`data: {"candidates":[{"content":{"parts":[{"text":"` + tc.answer + `"}]},"finishReason":"STOP"}]}` + "\n\n"), nil
			}, func(s string) error { text += s; return nil })
			require.NoError(t, e)
			require.Equal(t, tc.answer, text)
			require.Equal(t, 2, calls)
		})
	}
	for _, q := range []string{"我的余额", "最近消费", "24h报错", "我的账单", "o3-mini 价格", "How much did I spend?", "What is my balance?", "How many failures today?", "体验金什么时候到期"} {
		turn := Turn{Text: q}
		turn.Plan()
		require.False(t, turn.Intent.Explain(), q)
	}
	for _, q := range []string{"那怎么处理？", "What about that proxy?"} {
		turn := Turn{Text: q, ID: uuid.NewString(), Locale: "en", Timezone: "UTC", Context: []Intent{prior, {Topic: Failures, Client: "codex", Purpose: "diagnose", Proxy: true, Code: "401"}}}
		require.NoError(t, turn.Normalize())
		require.Equal(t, Failures, turn.Plan())
		require.Equal(t, "401", turn.Intent.Code)
		require.True(t, turn.Intent.Proxy)
	}
	for _, q := range []string{"How do I redeem credits?", "怎么兑换余额？", "Redeem balance"} {
		turn := Turn{Text: q}
		require.Equal(t, Guide, turn.Plan())
	}
	for _, q := range []string{"gpt-6.2 哪个分组便宜？", "o3-mini 价格", "madeup-77 价格", "foobar 价格", "How much does o3-mini cost?", "o3-mini 和 gpt-6.2 比价"} {
		turn := Turn{Text: q}
		require.Equal(t, Quote, turn.Plan())
		require.NotEmpty(t, turn.Models)
	}
	turn := Turn{Text: "账单", Locale: "zh", ID: uuid.NewString(), Timezone: "UTC", Context: []Intent{{Topic: UsageTool, Purpose: "sk-test", Client: "codex"}}}
	require.Error(t, turn.Normalize())
}

func TestAssistantFaultAttributionAndStreaming(t *testing.T) {
	for _, tc := range []struct {
		status int
		err    error
		want   time.Duration
	}{
		{0, context.Canceled, Neutral}, {0, context.DeadlineExceeded, UpstreamFault}, {0, ErrDisabled, Neutral}, {0, ErrUnavailable, Neutral}, {403, nil, Neutral}, {429, nil, Neutral}, {500, nil, UpstreamFault}, {503, nil, UpstreamFault},
	} {
		r, err := readModel(t.Context(), func(context.Context, []byte) (*http.Response, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			resp := modelResponse("")
			resp.StatusCode = tc.status
			return resp, nil
		}, nil, "", "", 400, nil)
		require.Error(t, err)
		require.Equal(t, tc.want, r.backoff)
	}
	frame := func(text string) string {
		return `data: {"candidates":[{"content":{"parts":[{"text":"` + text + `"}]}}]}` + "\n\n"
	}
	body := frame("Dr. Lee used 3.") + frame("14 units. Check proxy!") + frame("再试？已好！还没完") + frame(" A tail") + `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"
	send := func(context.Context, []byte) (*http.Response, error) { return modelResponse(body), nil }
	var parts []string
	_, err := readModel(t.Context(), send, nil, "", "", 400, func(text string) error { parts = append(parts, text); return nil })
	require.NoError(t, err)
	require.Equal(t, []string{"Dr. Lee used 3.14 units.", " Check proxy!", "再试？", "已好！", "还没完 A tail"}, parts)
	r, err := readModel(t.Context(), send, nil, "", "", 400, func(string) error { return io.ErrClosedPipe })
	require.Error(t, err)
	require.Equal(t, Neutral, r.backoff)
}

func TestAssistantPeriodPreflight(t *testing.T) {
	for _, text := range []string{"今天为什么失败了？", "近1h消费", "近30天用量", "近17小时消费"} {
		turn := Turn{Text: text, Timezone: "UTC"}
		topic := turn.Plan()
		_, _, err := turn.Period(topic, time.Now())
		require.ErrorIs(t, err, ErrInvalid, text)
	}
}
