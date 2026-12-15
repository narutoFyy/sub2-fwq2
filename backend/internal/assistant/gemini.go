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
	parts        []json.RawMessage
	text         strings.Builder
	called, stop bool
	id           string
	cost         int64
	backoff      time.Duration
}

func (r *result) frame(data []byte, topic, model string, limit int) (bool, error) {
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
		if u.PromptTokenCount > 0 && out > 0 && out <= limit && u.PromptTokenCount <= 5000 {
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
				if p.Thought || r.called || topic == "" || call.Name != topic || Strict(call.Args, &struct{}{}) != nil || len(call.ID) > 128 {
					return false, ErrInvalid
				}
				r.id = call.ID
				r.called = true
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

func readModel(ctx context.Context, send Send, body []byte, topic, model string, limit int, emit func(string) error) (*result, error) {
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
	emitted := 0
	// Only the public explanation streams. A complete sentence is the minimum
	// release unit, so sensitive strings split across frames are checked together.
	flushText := func(final bool) error {
		if topic != "" {
			return nil
		}
		answer := r.text.String()
		if Sensitive(answer) || forbidden.MatchString(answer) {
			return ErrUnavailable
		}
		for emitted < len(answer) {
			tail := answer[emitted:]
			end := sentenceEnd(tail, final)
			if end == 0 {
				return nil
			}
			chunk := tail[:end]
			if e := emit(chunk); e != nil {
				return e
			}
			emitted += len(chunk)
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
		ok, e := r.frame(data.Bytes(), topic, model, limit)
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
	if reader.N == 0 || data.Len() > 0 || !r.stop || r.called != (topic != "") || !r.called && strings.TrimSpace(r.text.String()) == "" {
		return r, ErrUnavailable
	}
	if e := flushText(true); e != nil {
		return r, e
	}
	r.backoff = 0
	return r, nil
}

var forbidden = regexp.MustCompile(`(?i)(?:thoughtsignature|tool.calls?|functioncall|reasoning|stack trace|upstream|authorization|api[_ -]?key\s*[:=]|(?:\w+\.)+[a-z]{2,}\b|[\x00-\x08\x0b-\x1f]|[$¥]|已创建|已兑换|\x60)`)

// RunGemini keeps the entire signed function turn in memory on a single
// account. Do not execute partial calls, and never forward raw upstream frames.
func RunGemini(ctx context.Context, b BoundedRequest, send Send, emit func(string) error) (Cost, error) {
	cost := Cost{Backoff: Neutral}
	if !slices.Contains(tools, b.Topic) || b.Topic == PrepareKey || b.Topic == PrepareRedeem || b.Lookup == nil {
		return cost, ErrInvalid
	}
	type obj = map[string]any
	prompt, question, e := b.instructions()
	if e != nil {
		return cost, e
	}
	contents := []obj{{"role": "user", "parts": []obj{{"text": question}}}}
	maxOutput := b.Tier.Output
	start := 0
	// At the high-water mark spend one provider call on the answer. Obtain
	// the same fixed, redacted lookup locally before dispatching that call.
	if !b.Explain && b.Intent.Explain() {
		summary, err := b.Lookup()
		if err != nil {
			return cost, err
		}
		encoded, err := lookupJSON(summary)
		if err != nil {
			return cost, ErrUnavailable
		}
		requestText := question + " Reviewed lookup: " + string(encoded)
		contents[0]["parts"] = []obj{{"text": requestText}}
		prompt = strings.Replace(prompt, "First use the bound lookup.", "Use the supplied lookup.", 1)
		start = 1
	}
	for i := start; i < 2; i++ {
		topic := ""
		limit := maxOutput
		request := obj{"systemInstruction": obj{"parts": []obj{{"text": prompt}}}, "contents": contents}
		if i == 0 {
			topic = b.Topic
			limit = 160
			request["tools"] = []obj{{"functionDeclarations": []obj{{"name": topic, "description": "Read the requested fact for this turn. Inputs are bound by the server.", "parameters": obj{"type": "OBJECT", "properties": obj{}}}}}}
			request["toolConfig"] = obj{"functionCallingConfig": obj{"mode": "ANY", "allowedFunctionNames": []string{topic}}}
		}
		request["generationConfig"] = obj{"maxOutputTokens": limit, "temperature": 0.2, "thinkingConfig": obj{"thinkingBudget": 0}}
		body, e := json.Marshal(request)
		// UTF-8 bytes are a conservative bound on text tokens, including schemas.
		if e != nil || len(body) > b.Tier.Input || ctx.Err() != nil {
			return Cost{Backoff: Neutral}, ErrUnavailable
		}
		r, e := readModel(ctx, send, body, topic, b.Config.Model, limit, emit)
		if e != nil {
			return Cost{Backoff: r.backoff}, e
		}
		if r.cost == 0 {
			cost.MicroUSD = b.Tier.Reserve()
		} else if cost.MicroUSD != b.Tier.Reserve() {
			cost.MicroUSD += r.cost
		}
		if i == 0 {
			summary, e := b.Lookup()
			if e != nil {
				return cost, e
			}
			if !b.Explain {
				cost.Backoff = 0
				return cost, nil
			}
			encoded, e := lookupJSON(summary)
			if e != nil {
				return cost, ErrUnavailable
			}
			fn := obj{"name": topic, "response": json.RawMessage(encoded)}
			if r.id != "" {
				fn["id"] = r.id
			}
			contents = append(contents, obj{"role": "model", "parts": r.parts}, obj{"role": "user", "parts": []obj{{"functionResponse": fn}}})
			maxOutput -= limit
		}
	}
	cost.Backoff = 0
	return cost, nil
}

// Gemini requires an object for functionResponse.response. Enforce the same
// bounded non-null contract for the single-call budget fallback.
func lookupJSON(summary any) ([]byte, error) {
	raw, err := json.Marshal(summary)
	if err != nil || len(raw) == 0 || len(raw) > 1024 || raw[0] != '{' {
		return nil, ErrUnavailable
	}
	return raw, nil
}
