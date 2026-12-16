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
	for _, tool := range tools {
		turn := Turn{ID: uuid.NewString(), Quick: tool, Locale: "zh", Timezone: "UTC"}
		require.NoError(t, turn.Normalize())
	}
}

const functionFrame = `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"internal"},{"thoughtSignature":"opaque","functionCall":{"name":"guide_step","id":"call1","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":150,"candidatesTokenCount":10}}` + "\r\n\r\n"

func modelResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestAssistantProtocol(t *testing.T) {
	calls, lookups := 0, 0
	b := BoundedRequest{Tier: Limits(false), Config: Defaults(), Text: "怎么导入 Codex？", Locale: "zh", Explain: true, Lookup: func(call ToolCall) (any, error) {
		require.Equal(t, Guide, call.Name)
		lookups++
		return map[string]string{"step": "import"}, nil
	}}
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
		}, nil, nil, "", 400, nil)
		require.Error(t, err)
		require.Equal(t, tc.want, r.backoff)
	}
	frame := func(text string) string {
		return `data: {"candidates":[{"content":{"parts":[{"text":"` + text + `"}]}}]}` + "\n\n"
	}
	body := frame("Dr. Lee used 3.") + frame("14 units. Check proxy!") + frame("再试？已好！还没完") + frame(" A tail") + `data: {"candidates":[{"finishReason":"STOP"}]}` + "\n\n"
	send := func(context.Context, []byte) (*http.Response, error) { return modelResponse(body), nil }
	var parts []string
	_, err := readModel(t.Context(), send, nil, nil, "", 400, func(text string) error { parts = append(parts, text); return nil })
	require.NoError(t, err)
	require.Equal(t, []string{"Dr. Lee used 3.14 units.", " Check proxy!", "再试？", "已好！", "还没完 A tail"}, parts)
	r, err := readModel(t.Context(), send, nil, nil, "", 400, func(string) error { return io.ErrClosedPipe })
	require.Error(t, err)
	require.Equal(t, Neutral, r.backoff)
}

func TestAssistantPeriodPreflight(t *testing.T) {
	for _, text := range []string{"今天为什么失败了？", "近1h消费", "近30天用量", "近17小时消费"} {
		turn := Turn{Text: text, Timezone: "UTC"}
		topic := UsageTool
		if strings.Contains(text, "失败") {
			topic = Failures
		}
		turn = turn.WithCall(ToolCall{Name: topic})
		_, _, err := turn.Period(topic, time.Now())
		require.ErrorIs(t, err, ErrInvalid, text)
	}
}
