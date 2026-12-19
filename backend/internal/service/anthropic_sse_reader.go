package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
)

// anthropicEventReader releases complete events and canonicalizes multiline JSON.
// The scanner enforces both per-line and per-event limits before accumulation.
type anthropicEventReader struct {
	scanner  *bufio.Scanner
	pending  *bytes.Reader
	observe  func(string)
	terminal bool
	// The passthrough keepalive timer runs outside the scanner goroutine.
	partial atomic.Bool
	// Passthrough providers may close immediately after a complete error JSON.
	// Never infer successful completion or release truncated content on EOF.
	allowEOFError bool
}

func newAnthropicEventReader(body io.Reader, cfg *config.Config) *anthropicEventReader {
	size := defaultMaxLineSize
	if cfg != nil && cfg.Gateway.MaxLineSize > 0 {
		size = cfg.Gateway.MaxLineSize
	}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, min(4096, size)), size)
	scanner.Split(newBoundedSSESplit(cfg, size, nil))
	return &anthropicEventReader{scanner: scanner}
}
func (r *anthropicEventReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if r.pending != nil && r.pending.Len() > 0 {
		return r.pending.Read(dst)
	}
	if r.terminal {
		return 0, io.EOF
	}
	var lines, data []string
	for r.scanner.Scan() {
		line := r.scanner.Text()
		if line != "" {
			if len(lines) == 0 {
				r.partial.Store(true)
			}
			lines = append(lines, line)
			if value, ok := extractAnthropicSSEDataLine(line); ok {
				data = append(data, value)
			}
			continue
		}
		return r.emitEvent(dst, lines, data)
	}
	err := r.scanner.Err()
	if r.allowEOFError && len(data) > 0 && (err == nil || errors.Is(err, io.ErrUnexpectedEOF)) {
		var event struct {
			Type  string                     `json:"type"`
			Error map[string]json.RawMessage `json:"error"`
		}
		if json.Unmarshal([]byte(strings.Join(data, "\n")), &event) == nil && event.Type == "error" && len(event.Error) != 0 {
			return r.emitEvent(dst, lines, data)
		}
	}
	if err != nil {
		return 0, err
	}
	if len(lines) > 0 {
		return 0, io.ErrUnexpectedEOF
	}
	return 0, io.EOF
}

func (r *anthropicEventReader) emitEvent(dst []byte, lines, data []string) (int, error) {
	var out strings.Builder
	if len(data) <= 1 {
		for _, v := range lines {
			_, _ = out.WriteString(v)
			_ = out.WriteByte('\n')
		}
	} else {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(strings.Join(data, "\n"))); err != nil {
			return 0, errors.New("invalid multiline Anthropic SSE event")
		}
		wrote := false
		for _, v := range lines {
			if _, ok := extractAnthropicSSEDataLine(v); ok {
				if wrote {
					continue
				}
				v = "data: " + compact.String()
				wrote = true
			}
			_, _ = out.WriteString(v)
			_ = out.WriteByte('\n')
		}
	}
	_ = out.WriteByte('\n')
	if r.observe != nil && len(data) > 0 {
		r.observe(strings.Join(data, "\n"))
	}
	r.pending = bytes.NewReader([]byte(out.String()))
	r.partial.Store(false)
	return r.pending.Read(dst)
}

type refusalObservedBody struct {
	io.Reader
	io.Closer
}

func newRefusalObservedReader(body io.Reader, cfg *config.Config, rc *AnthropicRefusalContext, ctx context.Context, accountID int64) io.Reader {
	r := newAnthropicEventReader(body, cfg)
	r.observe = func(data string) {
		if info, ok := DetectAnthropicRefusalFromSSEData(data); ok {
			if rc != nil && rc.Service != nil {
				rc.Service.HandleUpstreamAnthropicRefusal(ctx, rc, info, accountID)
			}
			r.terminal = true
		}
	}
	return r
}

// Some compatible providers return one JSON message even with stream=true.
// Normalize it to the existing converter's event sequence, preserving usage.
func (s *GatewayService) prepareClaudeCompatSuccess(ctx context.Context, c *gin.Context, resp *http.Response, accountID int64) error {
	original := resp.Body
	if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		resp.Body = &refusalObservedBody{Reader: newRefusalObservedReader(original, s.cfg, AnthropicRefusalContextFromGin(c), ctx, accountID), Closer: original}
		return nil
	}
	raw, err := ReadUpstreamResponseBody(original, s.cfg, c, nil)
	if err != nil {
		return err
	}
	_ = original.Close()
	NotifyAnthropicRefusalOnJSON(ctx, c, raw, accountID)
	var msg apicompat.AnthropicResponse
	if err = json.Unmarshal(raw, &msg); err != nil {
		return err
	}
	if msg.Type != "message" && msg.StopReason == nil {
		return errors.New("invalid Claude JSON response")
	}
	parts, stop := msg.Content, apicompat.AnthropicStopReasonString(msg.StopReason)
	msg.Content = nil
	msg.StopReason = nil
	var out bytes.Buffer
	emit := func(e apicompat.AnthropicStreamEvent) {
		p, _ := json.Marshal(e)
		fmt.Fprintf(&out, "event: %s\ndata: %s\n\n", e.Type, p)
	}
	emit(apicompat.AnthropicStreamEvent{Type: "message_start", Message: &msg})
	for i, block := range parts {
		var delta *apicompat.AnthropicDelta
		switch {
		case block.Type == "text" && block.Text != "":
			delta = &apicompat.AnthropicDelta{Type: "text_delta", Text: block.Text}
			block.Text = ""
		case block.Type == "thinking" && block.Thinking != "":
			delta = &apicompat.AnthropicDelta{Type: "thinking_delta", Thinking: block.Thinking}
			block.Thinking = ""
		}
		emit(apicompat.AnthropicStreamEvent{Type: "content_block_start", Index: &i, ContentBlock: &block})
		if delta != nil {
			emit(apicompat.AnthropicStreamEvent{Type: "content_block_delta", Index: &i, Delta: delta})
		}
		emit(apicompat.AnthropicStreamEvent{Type: "content_block_stop", Index: &i})
	}
	emit(apicompat.AnthropicStreamEvent{Type: "message_delta", Delta: &apicompat.AnthropicDelta{StopReason: stop}, Usage: &msg.Usage})
	emit(apicompat.AnthropicStreamEvent{Type: "message_stop"})
	resp.Body = io.NopCloser(&out)
	return nil
}
