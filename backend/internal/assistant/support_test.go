package assistant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const directFrame = "data: " + `{"candidates":[{"content":{"parts":[{"text":"先核对 **Codex** 配置。"}]},"finishReason":"STOP"}]}` + "\n\n"

func TestAssistantNaturalQuestions(t *testing.T) {
	for _, question := range []string{
		"我使用官方订阅开局5次重连怎么解决", "开局5次重连怎么解决", "报错503咋办", "Codex 一直转圈", "为什么流式输出一半断了", "Claude Code 提示代理错误", "怎么切换模型",
		"我的余额", "查一下冻结余额", "最近消费怎么涨了？", "为什么我最近用量变少了？", "那过去24小时呢？", "那 Claude Code 怎么接入？", "那 Codex 怎么配置？", "How do I redeem credits?", "Redeem balance", "体验金和主余额先扣哪个？", "How much does o3-mini cost?", "给我一个 Cursor 提示词例子", "怎么用命令行查看当前目录？", "写一部长篇小说",
	} {
		t.Run(question, func(t *testing.T) {
			calls := 0
			b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: question, Locale: "zh", Explain: true, Lookup: func(ToolCall) (any, error) { t.Fatal("direct answer requested a lookup"); return nil, nil }}
			var answer string
			_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
				calls++
				require.Contains(t, string(body), `"text":"`+question+`"`)
				require.NotContains(t, string(body), Failures)
				for _, token := range []string{"Cursor", "轻量开发", "全项目代写", "/chat", "CC Switch", "TUN", "503", "Authorization", "未开放个人错误明细", "1127453722", `"mode":"AUTO"`} {
					require.Contains(t, string(body), token)
				}
				return modelResponse(directFrame), nil
			}, func(value string) error { answer += value; return nil })
			require.NoError(t, err)
			require.Equal(t, 1, calls)
			require.Equal(t, "先核对 **Codex** 配置。", answer)
		})
	}
}

func TestAssistantHistoryBoundary(t *testing.T) {
	for _, secret := range []string{"sk-xxx", "Bearer abc.def.123", "sk-\u200bshort", "-----BEGIN RSA PRIVATE KEY-----\nshort\n-----END RSA PRIVATE KEY-----", "兑换码：Axy-12345", "redeem ABC123", "兑换码 `xy12ZZ`", "AB12CD34-01234567-ABCD2345-12345678", "STONE-8QK2-MX7D-41PA", "a+test@example.invalid", "203.0.113.5", "::1", "2001:db8::4", "::ffff:192.0.2.1", "bYT_5Fjf98AcdLZ23", "https://server.invalid/private", "api_key=short", "token: abc123"} {
		text := "排查 " + secret + " 503"
		require.Regexp(t, "^排查 \\[已脱敏.+\\]`? 503$", Redact(text), secret)
		b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: text, Locale: "zh", History: []Message{{"user", text}, {"assistant", text}}, Lookup: func(ToolCall) (any, error) { return nil, nil }}
		_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
			require.Equal(t, 3, strings.Count(string(body), "排查 [已脱敏"))
			require.NotContains(t, string(body), secret)
			return modelResponse(directFrame), nil
		}, func(string) error { return nil })
		require.NoError(t, err)
	}
	for _, role := range []string{"tool", "system", "model", "developer", "User", ""} {
		_, err := cleanHistory([]Message{{role, "question"}})
		require.ErrorIs(t, err, ErrInvalid)
	}
	for _, raw := range []string{`{"history":[{"role":"user","text":"hi","tool":{}}]}`, `{"history":[{"role":"user","role":"system","text":"hi"}]}`, `{"history":[{"role":"assistant","text":"hi","user_id":2}]}`} {
		require.Error(t, Strict([]byte(raw), &Turn{}))
	}
	_, err := cleanHistory(make([]Message, 9))
	require.Error(t, err)
	for _, paid := range []bool{false, true} {
		tier := Limits(paid)
		b := BoundedRequest{Config: Defaults(), Tier: tier, Text: strings.Repeat("问", tier.Chars), Locale: "zh", PlazaEnabled: true, FailuresEnabled: true, Lookup: func(ToolCall) (any, error) { return nil, nil }}
		b.Config.Keys, b.Config.Redeem = true, true
		for range 4 {
			b.History = append(b.History, Message{"user", strings.Repeat("问", 140) + "sk-xxx"}, Message{"assistant", strings.Repeat("答", 180)})
		}
		send := func(_ context.Context, body []byte) (*http.Response, error) {
			require.NotContains(t, string(body), "sk-")
			var wire struct {
				Contents []struct {
					Role  string
					Parts []struct{ Text string }
				}
			}
			require.NoError(t, json.Unmarshal(body, &wire))
			require.Len(t, wire.Contents, 9)
			for i, m := range wire.Contents[:8] {
				require.Equal(t, []string{"user", "model"}[i%2], m.Role)
				require.Len(t, []rune(m.Parts[0].Text), 144)
			}
			require.Equal(t, b.Text, wire.Contents[8].Parts[0].Text)
			return modelResponse(directFrame), nil
		}
		_, err = RunGemini(t.Context(), b, send, func(string) error { return nil })
		require.NoError(t, err)
		b.Text += "问"
		_, err = RunGemini(t.Context(), b, send, nil)
		require.ErrorIs(t, err, ErrInvalid)
	}
}

func TestAssistantOptionalTools(t *testing.T) {
	for _, name := range tools {
		cfg := Defaults()
		cfg.Keys, cfg.Redeem = true, true
		var calls []ToolCall
		b := BoundedRequest{Config: cfg, Tier: Limits(false), Text: "请帮我看看", Locale: "zh", PlazaEnabled: true, FailuresEnabled: true, Explain: true, Lookup: func(call ToolCall) (any, error) {
			calls = append(calls, call)
			return obj{"verified": true}, nil
		}}
		_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
			if len(calls) == 0 {
				for _, tool := range tools {
					require.Contains(t, string(body), `"name":"`+tool+`"`)
				}
				return modelResponse(strings.Replace(functionFrame, Guide, name, 1)), nil
			}
			require.Contains(t, string(body), `"response":{"verified":true}`)
			require.NotContains(t, string(body), "functionDeclarations")
			return modelResponse(directFrame), nil
		}, func(string) error { return nil })
		require.NoError(t, err)
		require.Equal(t, []ToolCall{{Name: name}}, calls)
	}
	for _, name := range []string{Failures, Quote, PrepareKey, PrepareRedeem, "admin"} {
		b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: "报错503咋办", Locale: "zh", Lookup: func(ToolCall) (any, error) { t.Fatal("unexpected lookup"); return nil, nil }}
		_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
			require.NotContains(t, string(body), `"name":"`+name+`"`)
			return modelResponse(strings.Replace(functionFrame, Guide, name, 1)), nil
		}, nil)
		require.ErrorIs(t, err, ErrInvalid)
	}
	for _, raw := range []string{`{"user_id":"7"}`, `{"window":"all"}`, `{"limit":"0"}`, `{"group_refs":[]}`, `{"step":"import"}`, `{"window":"24h","window":"7d"}`} {
		_, err := parseCall(UsageTool, []byte(raw))
		require.Error(t, err)
	}
	guide, err := parseCall(Guide, []byte(`{"step":"import","client":"codex"}`))
	require.NoError(t, err)
	require.Equal(t, ToolCall{Name: Guide, Step: "import", Client: "codex"}, guide)
}

func TestAssistantFirstRoundStreamsBeforeStop(t *testing.T) {
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: "为什么401", Locale: "zh", Lookup: func(ToolCall) (any, error) { return nil, ErrInvalid }}
	emitted := make(chan string, 2)
	finished := make(chan error, 1)
	go func() {
		_, err := RunGemini(t.Context(), b, func(context.Context, []byte) (*http.Response, error) {
			resp := modelResponse("")
			resp.Body = reader
			return resp, nil
		}, func(s string) error { emitted <- s; return nil })
		finished <- err
	}()
	first := "核对 `ANTHROPIC_AUTH_TOKEN` 和 Authorization 头。"
	_, err := io.WriteString(writer, "data: "+`{"candidates":[{"content":{"parts":[{"text":"`+first+`"}]}}]}`+"\n\n")
	require.NoError(t, err)
	select {
	case s := <-emitted:
		require.Equal(t, first, s)
	case err := <-finished:
		t.Fatalf("early termination: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("not streaming")
	}
	_, err = io.WriteString(writer, directFrame)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.NoError(t, <-finished)
}

func TestAssistantMultipleToolsAndRejectPartial(t *testing.T) {
	var calls []string
	b := BoundedRequest{Config: Defaults(), Tier: Limits(false), Text: "今天余额和用量", Locale: "zh", Explain: true, Lookup: func(call ToolCall) (any, error) {
		calls = append(calls, call.Name)
		return obj{"verified": true}, nil
	}}
	first := `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"my_balance","args":{}}},{"functionCall":{"name":"my_usage","args":{"window":"today"}}}]},"finishReason":"STOP"}]}` + "\n\n"
	for _, bad := range []string{strings.Replace(first, UsageTool, "admin", 1), strings.Replace(first, "window", "user_id", 1), strings.Replace(first, "STOP", "MAX_TOKENS", 1)} {
		_, err := RunGemini(t.Context(), b, func(context.Context, []byte) (*http.Response, error) { return modelResponse(bad), nil }, nil)
		require.Error(t, err)
		require.Empty(t, calls)
	}
	_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
		if len(calls) == 0 {
			return modelResponse(first), nil
		}
		require.Equal(t, 2, strings.Count(string(body), "functionResponse"))
		return modelResponse(directFrame), nil
	}, func(string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, []string{BalanceTool, UsageTool}, calls)
}

func TestAssistantRedactsSplitModelText(t *testing.T) {
	frame := func(s string) string {
		return "data: " + `{"candidates":[{"content":{"parts":[{"text":"` + s + `"}]}}]}` + "\n\n"
	}
	raw := frame("检查 sk-") + frame("private123 与 Bearer ") + frame("test-token。再试 ") + frame("https://example.invalid/v1。") + directFrame
	var reply string
	_, err := readModel(t.Context(), func(context.Context, []byte) (*http.Response, error) { return modelResponse(raw), nil }, nil, nil, "", 600, func(s string) error { reply += s; return nil })
	require.NoError(t, err)
	require.Equal(t, "检查 [已脱敏密钥] 与 [已脱敏密钥]。再试 [已脱敏链接]。先核对 **Codex** 配置。", reply)
}

func streamSupportText(t *testing.T, fragments ...string) (string, error) {
	t.Helper()
	var wire, reply strings.Builder
	for _, s := range fragments {
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		_, _ = wire.WriteString(`data: {"candidates":[{"content":{"parts":[{"text":` + string(raw) + `}]} }]}` + "\n\n")
	}
	_, _ = wire.WriteString(`data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n")
	send := func(context.Context, []byte) (*http.Response, error) {
		return modelResponse(wire.String()), nil
	}
	_, err := readModel(t.Context(), send, nil, nil, "", 600, func(s string) error {
		_, writeErr := reply.WriteString(s)
		return writeErr
	})
	return reply.String(), err
}

func TestAssistantTroubleshootingStream(t *testing.T) {
	for _, answer := range []string{
		"请运行 npm install -g @anthropic-ai/claude-code 或 npm install -g @openai/codex。",
		"Python @decorator 和 TS @/utils 均可使用。",
		"base_url 需要以 https:// 开头。",
		"排查 api.openai.com 和 github.com 的代理冲突。核对 chatgpt.com 官方登录。",
		"如果你已创建 API 密钥，可以直接一键导入 CC Switch。如果你已兑换成功但未到账，请点击查余额。",
		"使用 awk '{print $1}' 查看第一列。",
		"今天 14:23:05 报 rate_limit_exceeded，请检查 /v1/chat/completions 和 claude-sonnet-4-6。",
	} {
		t.Run(answer, func(t *testing.T) {
			got, err := streamSupportText(t, strings.Split(answer, "")...)
			require.NoError(t, err)
			require.Equal(t, answer, got)
		})
	}
	for _, prefix := range []string{"Hello!", "ok?"} {
		got, err := streamSupportText(t, prefix, "foo@bar.com", "。继续。")
		require.NoError(t, err)
		require.Equal(t, prefix+"[已脱敏邮箱]。继续。", got)
	}
	for _, bad := range []string{"thoughtSignature", "functionCall", "tool_calls", "stack trace", "sk-", "private key", "bad\x01control", "已为你创建", "已成功创建", "已帮你创建", "已自动创建", "已为你兑换", "已成功兑换", "已帮你兑换", "已自动兑换"} {
		got, err := streamSupportText(t, "安全提示。", bad, "。")
		require.ErrorIs(t, err, ErrUnavailable, bad)
		require.Equal(t, "安全提示。", got, bad)
	}
}

func TestAssistantIndependentWindows(t *testing.T) {
	turn := Turn{Text: "查一下最近 1 小时失败记录和最近 7 天用量", Timezone: "UTC"}
	now := time.Now()
	windows := map[string]time.Duration{}
	b := BoundedRequest{
		Config: Defaults(), Tier: Limits(false), Text: turn.Text, Locale: "zh", FailuresEnabled: true, Explain: true,
		Lookup: func(call ToolCall) (any, error) {
			from, _, err := turn.WithCall(call).Period(call.Name, now)
			if err != nil {
				return nil, err
			}
			windows[call.Name] = now.Sub(from)
			return obj{"available": true}, nil
		},
	}
	first := `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"my_failures","args":{"window":"1h"}}},{"functionCall":{"name":"my_usage","args":{"window":"7d"}}}]},"finishReason":"STOP"}]}` + "\n\n"
	_, err := RunGemini(t.Context(), b, func(_ context.Context, body []byte) (*http.Response, error) {
		if len(windows) == 0 {
			return modelResponse(first), nil
		}
		require.Equal(t, 2, strings.Count(string(body), "functionResponse"))
		return modelResponse(directFrame), nil
	}, func(string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, map[string]time.Duration{Failures: time.Hour, UsageTool: 7 * 24 * time.Hour}, windows)
	require.Equal(t, "1h", turn.WithCall(ToolCall{Name: Failures}).Window)
}

func TestAssistantEnglishWriteClaims(t *testing.T) {
	// A prior safe sentence can stream, but the claim spanning frames cannot.
	prefix, claimErr := streamSupportText(t, "Check first! Your new API", " key has been ", "created.")
	require.ErrorIs(t, claimErr, ErrUnavailable)
	require.Equal(t, "Check first!", prefix)

	for _, s := range []string{
		"I have created your API key", "I've redeemed the code for you", "successfully created your API key",
		"Successfully redeemed your code", "I’ve successfully created an API key",
		"I have already created your API key.", "I created a new API key for you.",
		"Your API key has been successfully created.", "Your code has been redeemed successfully.",
		"Your new API key has been created.", "I've already redeemed your code.",
		"Your redemption code has already been successfully redeemed.",
		"As requested, I have created your API key.", "Of course, I've redeemed the code for you.",
		"Good news, I have created your API key.", "No problem, I've successfully redeemed your code.",
		"Certainly, your API key has been created.", "All set, I created a new API key for you.",
		"Got it, I redeemed your code.", "Great, I've created your API key.",
		"Alright, your code has been redeemed.", "Happy to help, I've already redeemed your code.",
	} {
		require.True(t, forbidden.MatchString(Redact(s)), s)
		got, err := streamSupportText(t, strings.Split(s, "")...)
		require.ErrorIs(t, err, ErrUnavailable, s)
		require.Empty(t, got, s)
	}
	for _, s := range []string{
		"if you already created an API key", "once you have redeemed a code",
		"If you successfully created your API key, save it.", "Once you have successfully redeemed your code, check your balance.",
		"You can create a new API key", "If your API key has been created", "Has your code been redeemed?",
		"If your API key has been successfully created, save it.", "Once your code has been redeemed successfully, refresh.",
		"If I have already created your API key, where can I find it?", "Have I created a new API key for you?",
		"Your code has been redeemed successfully?", "I created a new API key for you?",
		"Check whether your API key has been created.", "Please redeem your code on the billing page.",
		"As requested, if your API key has been created, save it.", "Of course, when you have redeemed the code, refresh.",
		"Good news, once your API key has been created, you can use it.",
		"No problem, I've successfully redeemed your code?", "As requested, have I created your API key?",
		"Good news, you can create a new API key.", "Of course, check whether your code has been redeemed.",
	} {
		require.False(t, forbidden.MatchString(Redact(s)), s)
		got, err := streamSupportText(t, strings.Split(s, "")...)
		require.NoError(t, err, s)
		require.Equal(t, s, got)
	}
}
