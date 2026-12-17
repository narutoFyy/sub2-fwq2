package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Send func(context.Context, []byte) (*http.Response, error)
type modelFrame struct {
	Error        json.RawMessage
	Response     json.RawMessage
	ModelVersion string
	Candidates   []struct {
		Content      struct{ Parts []json.RawMessage }
		FinishReason string
	}
	UsageMetadata *struct{ PromptTokenCount, CandidatesTokenCount, ThoughtsTokenCount, TotalTokenCount int }
}
type modelPart struct {
	Text         string
	Thought      bool
	FunctionCall json.RawMessage
}
type result struct {
	parts   []json.RawMessage
	text    strings.Builder
	stop    bool
	calls   []ToolCall
	ids     []string
	cost    int64
	backoff time.Duration
}

func (r *result) frame(data []byte, allowed []string, model string, limit int) (bool, error) {
	var f modelFrame
	if json.Unmarshal(data, &f) != nil || f.Error != nil {
		return false, ErrUnavailable
	}
	if f.Response != nil {
		body := f.Response
		f = modelFrame{}
		if json.Unmarshal(body, &f) != nil || f.Error != nil {
			return false, ErrUnavailable
		}
	}
	if len(f.Candidates) > 1 || f.ModelVersion != "" && f.ModelVersion != model {
		return false, ErrUnavailable
	}
	if u := f.UsageMetadata; u != nil {
		r.cost = 0
		out := max(u.CandidatesTokenCount+u.ThoughtsTokenCount, u.TotalTokenCount-u.PromptTokenCount)
		if u.PromptTokenCount > 0 && out > 0 && out <= limit && u.PromptTokenCount <= Limits(true).Input {
			r.cost = int64(3*u.PromptTokenCount+15*out+1) / 2
		}
	}
	meaningful := false
	for _, c := range f.Candidates {
		if r.stop || c.FinishReason != "" && c.FinishReason != "STOP" {
			return false, ErrUnavailable
		}
		for _, raw := range c.Content.Parts {
			var p modelPart
			if json.Unmarshal(raw, &p) != nil {
				return false, ErrUnavailable
			}
			r.parts = append(r.parts, raw)
			if p.FunctionCall != nil {
				var call struct {
					Name string          `json:"name"`
					ID   string          `json:"id"`
					Args json.RawMessage `json:"args"`
				}
				if Strict(p.FunctionCall, &call) != nil || p.Text != "" {
					return false, ErrInvalid
				}
				if len(call.Args) == 0 {
					call.Args = json.RawMessage("{}")
				}
				if p.Thought || !slices.Contains(allowed, call.Name) || len(call.ID) > 128 || len(r.calls) >= 2 {
					return false, ErrInvalid
				}
				for _, prior := range r.calls {
					if prior.Name == call.Name || prior.Name == PrepareKey || prior.Name == PrepareRedeem || call.Name == PrepareKey || call.Name == PrepareRedeem {
						return false, ErrInvalid
					}
				}
				parsed, err := parseCall(call.Name, call.Args)
				if err != nil {
					return false, err
				}
				r.calls = append(r.calls, parsed)
				r.ids = append(r.ids, call.ID)
				meaningful = true
			} else if !p.Thought && p.Text != "" {
				_, _ = r.text.WriteString(p.Text)
				meaningful = meaningful || strings.TrimSpace(p.Text) != ""
				if r.text.Len() > limit*8 {
					return false, ErrUnavailable
				}
			}
		}
		r.stop = c.FinishReason == "STOP"
	}
	return meaningful, nil
}

// Backoff is consumed by the shared circuit. Positive durations are explicit
// provider cooldowns. Zero is reserved for a completed upstream response.
const (
	Neutral       = -2 * time.Second
	UpstreamFault = -time.Second
)

var errProviderTimeout = errors.New("upstream timeout")

func readModel(ctx context.Context, send Send, body []byte, allowed []string, model string, limit int, emit func(string) error) (*result, error) {
	r := &result{backoff: Neutral}
	parent := ctx
	ctx, stop := context.WithCancelCause(ctx)
	cancel := func() { stop(errProviderTimeout) }
	defer stop(nil)
	classify := func(err error) {
		var network net.Error
		if errors.Is(parent.Err(), context.Canceled) {
			return
		}
		if errors.Is(context.Cause(ctx), errProviderTimeout) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
			r.backoff = UpstreamFault
		}
	}
	connect := time.AfterFunc(2*time.Second, cancel)
	defer connect.Stop()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connect.Stop() }})
	idle := time.AfterFunc(10*time.Second, cancel)
	defer idle.Stop()
	resp, e := send(ctx, body)
	connect.Stop()
	if e != nil || resp == nil {
		classify(e)
		return r, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		if parent.Err() != nil {
			return r, ErrUnavailable
		}
		switch {
		case resp.StatusCode >= 500 && resp.StatusCode <= 599:
			r.backoff = UpstreamFault
		case resp.StatusCode == 429:
			v := resp.Header.Get("Retry-After")
			sec, _ := strconv.Atoi(v)
			if at, e := http.ParseTime(v); e == nil {
				sec = int(time.Until(at).Seconds()) + 1
			}
			if sec <= 0 {
				return r, ErrUnavailable
			}
			r.backoff = time.Duration(min(sec, 86400)) * time.Second

		}
		return r, ErrUnavailable
	}
	reader := &io.LimitedReader{R: resp.Body, N: 256 << 10}
	scan := bufio.NewScanner(reader)
	var data bytes.Buffer
	finished := false
	emitted := ""
	// Only the public explanation streams. A complete sentence is the minimum
	// release unit, so sensitive strings split across frames are checked together.
	flushText := func(final bool) error {
		if len(r.calls) != 0 {
			return nil
		}
		// Redact strips invisible characters, so check the original output
		// for protocol controls before sanitizing user-visible content.
		if invalidControl.MatchString(r.text.String()) {
			return ErrUnavailable
		}
		answer := Redact(r.text.String())
		// A redaction expanding across frame boundaries may change the pending
		// suffix, never anything released to the browser.
		if !strings.HasPrefix(answer, emitted) {
			return ErrUnavailable
		}
		for len(emitted) < len(answer) {
			tail := answer[len(emitted):]
			end := sentenceEnd(tail, final)
			if end == 0 {
				return nil
			}
			if forbidden.MatchString(answer[:len(emitted)+end]) {
				return ErrUnavailable
			}
			chunk := tail[:end]
			if e := emit(chunk); e != nil {
				return e
			}
			emitted = answer[:len(emitted)+len(chunk)]
		}
		return nil
	}
	for scan.Scan() {
		line := scan.Text()
		if strings.HasPrefix(line, "data:") {
			_, _ = data.WriteString(strings.TrimPrefix(line, "data:"))
			_ = data.WriteByte('\n')
			if data.Len() > 65536 {
				return r, ErrUnavailable
			}
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		if finished {
			return r, ErrUnavailable
		}
		if strings.TrimSpace(data.String()) == "[DONE]" {
			finished = true
			data.Reset()
			continue
		}
		ok, e := r.frame(data.Bytes(), allowed, model, limit)
		data.Reset()
		if e != nil {
			return r, e
		}
		if ok {
			idle.Reset(12 * time.Second)
			if e := flushText(false); e != nil {
				return r, e
			}
		}
	}
	if scan.Err() != nil || ctx.Err() != nil {
		classify(errors.Join(scan.Err(), ctx.Err()))
		return r, ErrUnavailable
	}
	if reader.N == 0 || data.Len() > 0 || !r.stop || len(r.calls) == 0 && strings.TrimSpace(r.text.String()) == "" {
		return r, ErrUnavailable
	}
	if e := flushText(true); e != nil {
		return r, e
	}
	r.backoff = 0
	return r, nil
}

var invalidControl = regexp.MustCompile(`[\x00-\x08\x0b-\x1f]`)

// Anchor the claim to a statement so "if/once ...", instructions and
// questions about a completed action remain valid support replies.
const englishWriteClaim = `(?:^|[.!?。！？\n])\s*` +
	`(?:(?:yes|done|sure|as\s+requested|of\s+course|good\s+news|no\s+problem|certainly|all\s+set|got\s+it|great|alright|happy\s+to\s+help),\s*)?(?:` +
	`(?:I(?:\s+have|['’]ve)?\s+(?:already\s+)?(?:successfully\s+)?|successfully\s+)` +
	`(?:created\s+(?:your|an?|the)\s+(?:new\s+)?API\s+key|redeemed\s+(?:your|the|a)\s+(?:redemption\s+)?code)|` +
	`your\s+(?:(?:new\s+)?API\s+key\s+has\s+(?:already\s+)?been\s+(?:successfully\s+)?created|` +
	`(?:redemption\s+)?code\s+has\s+(?:already\s+)?been\s+(?:successfully\s+)?redeemed)` +
	`)\b[^.!?。！？\n]*(?:[.!。！\n]|$)`

var forbidden = regexp.MustCompile(`(?i)(?:thoughtsignature|tool[_. ]?calls?|functioncall|stack trace|sk-|private key|[\x00-\x08\x0b-\x1f]|` +
	englishWriteClaim + `|已(?:为[你您]|帮[你您]|成功|自动)(?:创建|兑换))`)

// RunGemini keeps signed function turns on one account. Never execute a
// partial call. The second request contains no callable tools.
func RunGemini(ctx context.Context, b BoundedRequest, send Send, emit func(string) error) (Cost, error) {
	cost := Cost{Backoff: Neutral}
	if b.Lookup == nil || !slices.Contains([]string{"zh", "en"}, b.Locale) || utf8.RuneCountInString(b.Text) > b.Tier.Chars {
		return cost, ErrInvalid
	}
	question := Redact(b.Text)
	history, err := cleanHistory(b.History)
	if question == "" || err != nil {
		return cost, ErrInvalid
	}
	prompt := supportPrompt + b.Locale
	if !b.FailuresEnabled {
		prompt += "。当前站点未开放个人错误明细，请根据症状与状态码直接排障，不编造日志，必要时引导查看使用记录。"
	}
	contents := []obj{}
	for _, msg := range history {
		role := msg.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, obj{"role": role, "parts": []obj{{"text": msg.Text}}})
	}
	contents = append(contents, obj{"role": "user", "parts": []obj{{"text": question}}})
	allowed := b.available()
	for round := 0; round < 2; round++ {
		request := obj{"systemInstruction": obj{"parts": []obj{{"text": prompt}}}, "contents": contents,
			"generationConfig": obj{"maxOutputTokens": b.Tier.Output, "temperature": 0.2, "thinkingConfig": obj{"thinkingBudget": 0}}}
		if round == 0 {
			request["tools"] = []obj{{"functionDeclarations": declarations(allowed)}}
			request["toolConfig"] = obj{"functionCallingConfig": obj{"mode": "AUTO"}}
		}
		body, e := json.Marshal(request)
		if e != nil || len(body) > b.Tier.Input || ctx.Err() != nil {
			return Cost{Backoff: Neutral}, ErrUnavailable
		}
		r, e := readModel(ctx, send, body, allowed, b.Config.Model, b.Tier.Output, emit)
		if e != nil {
			return Cost{Backoff: r.backoff}, e
		}
		if r.cost == 0 {
			cost.MicroUSD = b.Tier.Reserve()
		} else {
			cost.MicroUSD = min(cost.MicroUSD+r.cost, b.Tier.Reserve())
		}
		if len(r.calls) == 0 {
			break
		}
		responses := []obj{}
		for i, call := range r.calls {
			summary, e := b.Lookup(call)
			if e != nil {
				return cost, e
			}
			encoded, e := lookupJSON(summary)
			if e != nil {
				return cost, ErrUnavailable
			}
			fn := obj{"name": call.Name, "response": json.RawMessage(encoded)}
			if id := r.ids[i]; id != "" {
				fn["id"] = id
			}
			responses = append(responses, obj{"functionResponse": fn})
		}
		// Above the budget high-water mark, return the verified cards alone.
		if !b.Explain {
			break
		}
		allowed = nil
		contents = append(contents, obj{"role": "model", "parts": r.parts}, obj{"role": "user", "parts": responses})
	}
	cost.Backoff = 0
	return cost, nil
}

// Gemini requires an object for functionResponse.response.
func lookupJSON(summary any) ([]byte, error) {
	raw, err := json.Marshal(summary)
	if err != nil || len(raw) == 0 || len(raw) > 1024 || raw[0] != '{' {
		return nil, ErrUnavailable
	}
	return raw, nil
}
