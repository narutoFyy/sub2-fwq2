package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type AssistantHandler struct {
	store    assistant.Store
	model    assistant.AssistantModel
	settings *service.SettingService
	keys     *service.APIKeyService
	redeem   *service.RedeemService
	plaza    *ModelPlazaHandler
	auth     *service.AuthService
	users    *service.UserService
}

func NewAssistantHandler(store assistant.Store, model assistant.AssistantModel, settings *service.SettingService, keys *service.APIKeyService, redeem *service.RedeemService, plaza *ModelPlazaHandler, auth *service.AuthService, users *service.UserService) *AssistantHandler {
	return &AssistantHandler{store, model, settings, keys, redeem, plaza, auth, users}
}
func assistantBody(c *gin.Context, v any) bool {
	raw, e := io.ReadAll(io.LimitReader(c.Request.Body, 12289))
	return e == nil && assistant.Strict(raw, v) == nil
}
func (h *AssistantHandler) Settings(c *gin.Context) {
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPut {
		var cfg assistant.Config
		if !assistantBody(c, &cfg) || !cfg.Valid() {
			response.BadRequest(c, "invalid")
			return
		}
		if h.settings.SetAssistantConfig(ctx, cfg) != nil {
			response.Error(c, 503, "unavailable")
			return
		}
	}
	cfg, e := h.settings.AssistantConfig(ctx)
	if e != nil {
		response.Error(c, 503, "unavailable")
		return
	}
	response.Success(c, cfg)
}

func assistantSubject(c *gin.Context) (assistant.AuthSubject, bool) {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	role, hasRole := middleware.GetUserRoleFromContext(c)
	a := assistant.AuthSubject{UserID: sub.UserID, Role: role, SessionID: c.GetString(middleware.ContextKeySessionID)}
	return a, ok && hasRole && role == service.RoleUser && a.Valid()
}
func assistantError(c *gin.Context, e error) {
	switch {
	case errors.Is(e, assistant.ErrLimited):
		c.Header("Retry-After", "60")
		response.Error(c, 429, "limited")
	case errors.Is(e, assistant.ErrStale):
		response.Error(c, 409, "stale")
	case errors.Is(e, assistant.ErrInvalid):
		response.Error(c, 400, "invalid")
	case errors.Is(e, assistant.ErrDisabled):
		response.Error(c, 403, "disabled")
	default:
		response.Error(c, 503, "unavailable")
	}
}
func (h *AssistantHandler) guard(c *gin.Context, kind string) (assistant.AuthSubject, assistant.Config, bool) {
	c.Header("Cache-Control", "no-store")
	var cfg assistant.Config
	a, ok := assistantSubject(c)
	if !ok || h == nil || h.settings == nil {
		response.Error(c, 403, "disabled")
		return a, cfg, false
	}
	if c.Request.Method == "POST" {
		origin := c.GetHeader("Origin")
		u, e := url.Parse(origin)
		if c.ContentType() != "application/json" || c.GetHeader("Sec-Fetch-Site") == "cross-site" || origin != "" && (e != nil || !strings.EqualFold(u.Host, c.Request.Host) || u.Scheme != "https" && u.Scheme != "http") {
			response.Error(c, 403, "invalid")
			return a, cfg, false
		}
	}
	ctx := c.Request.Context()
	reject := assistantError
	if kind == "confirm-key" || kind == "confirm-redeem" {
		reject = actionError
	}
	cfg, e := h.settings.AssistantConfig(ctx)
	if e != nil {
		reject(c, assistant.ErrUnavailable)
		return a, cfg, false
	}
	if !cfg.Enabled || h.settings.IsBackendModeEnabled(ctx) {
		response.Error(c, 403, "disabled")
		return a, cfg, false
	}
	perUser, perIP := 24, 120
	if kind == "preview" || kind == "confirm-redeem" {
		perUser, perIP = 3, 10
	}
	if kind == "confirm-key" {
		perUser, perIP = 6, 30
	}
	if e = h.store.Allow(ctx, a, middleware.SecurityClientIP(c), kind, perUser, perIP); e != nil {
		reject(c, e)
		return a, cfg, false
	}
	return a, cfg, true
}

func (h *AssistantHandler) Config(c *gin.Context) {
	a, cfg, ok := h.guard(c, "config")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	paid, e := h.store.Paid(ctx, a)
	if e != nil {
		paid = false
	}
	n, e := h.store.Remaining(ctx, a, paid)
	if e != nil {
		assistantError(c, e)
		return
	}
	t := assistant.Limits(paid)
	response.Success(c, gin.H{"failures_enabled": h.settings.IsUserErrorViewAllowed(ctx), "plaza_enabled": h.settings.GetModelPlazaRuntime(ctx).Enabled, "enabled": true, "inference_enabled": cfg.Inference, "prepare_key_enabled": cfg.Keys, "prepare_redeem_enabled": cfg.Redeem,
		"remaining": n, "limit": t.Daily, "max_chars": t.Chars, "reset_at": timezone.Today().AddDate(0, 0, 1)})
}

type assistantStream struct {
	c        *gin.Context
	id       string
	seq      int
	terminal bool
}

func (s *assistantStream) send(kind string, payload any) error {
	if s.terminal || s.c.Request.Context().Err() != nil {
		return assistant.ErrUnavailable
	}
	s.seq++
	s.terminal = kind == "done" || kind == "error"
	data, e := json.Marshal(gin.H{"v": 1, "turn_id": s.id, "seq": s.seq, "type": kind, "payload": payload})
	if e != nil {
		return e
	}
	if _, e = fmt.Fprintf(s.c.Writer, "data: %s\n\n", data); e == nil {
		s.c.Writer.Flush()
	}
	return e
}
func (h *AssistantHandler) active(ctx context.Context, a assistant.AuthSubject, token string, cfg assistant.Config) bool {
	claims, e := h.auth.ValidateToken(token)
	if e != nil || claims.UserID != a.UserID || claims.SessionID != a.SessionID {
		return false
	}
	user, e := h.users.GetByID(ctx, a.UserID)
	if e != nil || !user.IsActive() || user.Role != service.RoleUser || user.TokenVersion != claims.TokenVersion {
		return false
	}
	live, e := h.settings.AssistantConfig(ctx)
	return e == nil && live.Enabled && live.Revision == cfg.Revision && !h.settings.IsBackendModeEnabled(ctx)
}
func (h *AssistantHandler) Turn(c *gin.Context) {
	a, cfg, ok := h.guard(c, "turn")
	if !ok {
		return
	}
	var t assistant.Turn
	if !assistantBody(c, &t) || t.Normalize() != nil {
		assistantError(c, assistant.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 35*time.Second)
	defer cancel()
	paid, e := h.store.Paid(ctx, a)
	if e != nil {
		paid = false
	}
	tier := assistant.Limits(paid)
	if utf8.RuneCountInString(t.Text) > tier.Chars {
		assistantError(c, assistant.ErrInvalid)
		return
	}
	infer := t.Quick == ""
	if infer {
		if !cfg.Inference {
			assistantError(c, assistant.ErrDisabled)
			return
		}
		t.Text = assistant.Redact(t.Text)
		if t.Text == "" {
			assistantError(c, assistant.ErrInvalid)
			return
		}
	} else if issue := h.preflight(ctx, t, t.Quick, cfg); issue != nil {
		stream := startAssistantStream(c, t.ID)
		_ = stream.send("status", issue)
		_ = stream.send("done", gin.H{"inferred": false})
		return
	}
	cost := assistant.Cost{Backoff: assistant.Neutral}
	var lease assistant.Lease
	if infer {
		lease, e = h.store.Reserve(ctx, a, middleware.SecurityClientIP(c), t.ID, paid, cfg)
		if e != nil {
			assistantError(c, e)
			return
		}
		defer h.settle(ctx, lease, &cost)
		go h.watch(ctx, cancel, cfg)
	}
	stream := startAssistantStream(c, t.ID)
	_, token, _ := strings.Cut(c.GetHeader("Authorization"), " ")
	token = strings.TrimSpace(token)
	active := func() bool { return h.active(ctx, a, token, cfg) }
	if infer {
		if stream.send("status", gin.H{"state": "thinking"}) != nil {
			return
		}
		plaza := h.settings.GetModelPlazaRuntime(ctx)
		lookup := func(call assistant.ToolCall) (any, error) {
			query := t.WithCall(call)
			if issue := h.preflight(ctx, query, call.Name, cfg); issue != nil {
				if issue["code"] == "window" {
					if err := stream.send("status", issue); err != nil {
						return nil, err
					}
				}
				return gin.H{"available": false, "reason": issue["code"]}, nil
			}
			return h.lookup(ctx, a, cfg, query, call.Name, active, stream.send)
		}
		cost, e = h.model.Run(ctx, assistant.BoundedRequest{
			Config: cfg, Tier: tier, Locale: t.Locale, Text: t.Text, History: t.History,
			FailuresEnabled: h.settings.IsUserErrorViewAllowed(ctx), PlazaEnabled: plaza.Enabled && !plaza.ReadFailed,
			Explain: lease.Explain, Lookup: lookup,
		}, func(text string) error { return stream.send("delta", gin.H{"text": text}) })
	} else {
		_, e = h.lookup(ctx, a, cfg, t, t.Quick, active, stream.send)
	}
	if e != nil || ctx.Err() != nil {
		code := "unavailable"
		for _, known := range []error{assistant.ErrDisabled, assistant.ErrInvalid, assistant.ErrStale, assistant.ErrLimited} {
			if errors.Is(e, known) {
				code = known.Error()
			}
		}
		_ = stream.send("error", gin.H{"code": code})
		return
	}
	_ = stream.send("done", gin.H{"inferred": infer})
}
func startAssistantStream(c *gin.Context, id string) *assistantStream {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store, no-transform")
	c.Header("X-Accel-Buffering", "no")
	return &assistantStream{c: c, id: id}
}

func (h *AssistantHandler) settle(ctx context.Context, l assistant.Lease, cost *assistant.Cost) {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer stop()
	if err := h.store.Settle(cleanup, l, cost.MicroUSD, cost.Backoff); err != nil {
		slog.Warn("assistant reservation settlement failed", "reserved_micro_usd", l.Reserved)
	}
}

// Check quick actions before streaming and model-selected tools at execution.
func (h *AssistantHandler) preflight(ctx context.Context, t assistant.Turn, tool string, cfg assistant.Config) gin.H {
	issue := gin.H{"state": "options", "tool": tool, "code": "disabled"}
	switch tool {
	case assistant.Failures, assistant.UsageTool:
		if tool == assistant.Failures && !h.settings.IsUserErrorViewAllowed(ctx) {
			return issue
		}
		if _, _, err := t.Period(tool, time.Now()); err != nil {
			issue["code"] = "window"
			if tool == assistant.Failures {
				issue["windows"] = []string{"1h", "24h", "7d"}
			} else {
				issue["windows"] = []string{"today", "24h", "7d"}
			}
			return issue
		}
	case assistant.Quote:
		rt := h.settings.GetModelPlazaRuntime(ctx)
		if rt.ReadFailed {
			issue["code"] = "unavailable"
			return issue
		}
		if !rt.Enabled {
			return issue
		}
		if len(t.Models) > 5 {
			issue["code"] = "invalid"
			return issue
		}
	case assistant.PrepareKey:
		if !cfg.Keys {
			return issue
		}
	case assistant.PrepareRedeem:
		if !cfg.Redeem {
			return issue
		}
	}
	return nil
}

func (h *AssistantHandler) watch(ctx context.Context, cancel context.CancelFunc, cfg assistant.Config) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check, stop := context.WithTimeout(ctx, time.Second)
			live, e := h.settings.AssistantConfig(check)
			stop()
			if e != nil || live != cfg {
				cancel()
				return
			}
		}
	}
}

func direction(now, before float64) string {
	if now > before {
		return "up"
	}
	if now < before {
		return "down"
	}
	return "unchanged"
}

type assistantEmit func(string, any) error

func (h *AssistantHandler) lookup(ctx context.Context, a assistant.AuthSubject, cfg assistant.Config, t assistant.Turn, topic string, active func() bool, emit assistantEmit) (any, error) {
	if !a.Valid() {
		return nil, assistant.ErrInvalid
	}
	start := time.Now()
	if e := emit("status", gin.H{"state": "run", "tool": topic}); e != nil {
		return nil, e
	}
	var fact, summary, action any
	var e error
	n := 1
	switch topic {
	case assistant.Guide:
		fact = gin.H{"client": t.Client, "steps": t.Guide(), "step": t.Step}
		n = len(t.Guide())
		summary, e = t.GuideSummary()
	case assistant.BalanceTool:
		var b assistant.Balance
		b, e = h.store.Balance(ctx, a)
		fact = b
		f, err := strconv.ParseFloat(b.Amount, 64)
		state := "unknown"
		if err == nil {
			state = "nonpositive"
			if f > 0 {
				state = "positive"
			}
		}
		summary = gin.H{"balance_state": state, "trial_state": b.Trial.State, "pending_settlement": b.Pending}
	case assistant.UsageTool, assistant.Failures:
		from, limit, err := t.Period(topic, start)
		if err != nil {
			return nil, err
		}
		if topic == assistant.UsageTool {
			var u assistant.Usage
			u, e = h.store.Usage(ctx, a, from, start, limit)
			n = int(u.Requests)
			fact = u
			modes := []string{}
			for _, item := range u.Recent {
				if !slices.Contains(modes, item.Billing) {
					modes = append(modes, item.Billing)
				}
			}
			info := gin.H{"has_usage": u.Requests > 0, "billing_modes": modes, "comparison": "unavailable"}
			if e == nil && t.Quick == "" {
				prev, err := h.store.Usage(ctx, a, from.Add(-start.Sub(from)), from, 0)
				if err == nil && prev.Requests > 0 && u.Requests > 0 {
					info["comparison"] = "preceding_equal_period"
					info["requests"] = direction(float64(u.Requests), float64(prev.Requests))
					info["tokens"] = direction(float64(u.Input+u.Output), float64(prev.Input+prev.Output))
					current, _ := strconv.ParseFloat(u.Actual, 64)
					prior, _ := strconv.ParseFloat(prev.Actual, 64)
					info["spend"] = direction(current, prior)
				}
				result := struct {
					assistant.Usage
					Comparison any `json:"comparison"`
				}{u, info["comparison"]}
				fact = result
			}
			summary = info
		} else {
			if !h.settings.IsUserErrorViewAllowed(ctx) {
				return nil, assistant.ErrDisabled
			}
			items, err := h.store.Failures(ctx, a, from, start, limit)
			e = err
			fact = gin.H{"items": items, "from": from, "to": start}
			safe := []gin.H{}
			n = 0
			for _, item := range items {
				n += item.Count
				safe = append(safe, gin.H{"category": item.Category, "status": item.Status, "help": item.Help})
			}
			summary = gin.H{"items": safe}
		}
	case assistant.Groups, assistant.PrepareKey:
		if topic == assistant.PrepareKey && !cfg.Keys {
			return nil, assistant.ErrDisabled
		}
		if len(t.Refs) > 0 {
			b, display, err := h.binding(ctx, a, assistant.KeyPayload{Name: t.Name}, t.Refs, t.Locale)
			if err != nil {
				return nil, err
			}
			ticket, err := h.store.Issue(ctx, a, cfg.Revision, "create_key", b)
			if err != nil {
				return nil, err
			}
			action = gin.H{"kind": "create_key", "action_id": ticket.ID, "action_token": ticket.Token, "expires_at": ticket.Expires, "payload": b.Payload, "display": display}
		} else {
			items, err := h.choices(ctx, a, t.Locale)
			e = err
			n = len(items)
			fact = gin.H{"items": items}
			safe := []gin.H{}
			for _, item := range items {
				safe = append(safe, gin.H{"families": item.Families, "access": item.Access})
			}
			summary = gin.H{"items": safe[:min(len(safe), 6)]}
		}
	case assistant.Quote:
		var quote map[string]any
		quote, summary, e = h.quote(ctx, a, t)
		fact = quote
		if e == nil {
			if offers, ok := quote["offers"].([]assistantOffer); ok {
				n = len(offers)
			}
		}
	case assistant.PrepareRedeem:
		if !cfg.Redeem {
			return nil, assistant.ErrDisabled
		}
		ticket, err := h.store.Issue(ctx, a, cfg.Revision, "redeem_input", true)
		if err != nil {
			return nil, err
		}
		action = gin.H{"kind": "redeem_balance", "action_id": ticket.ID, "action_token": ticket.Token, "expires_at": ticket.Expires, "positive_only": true}
	default:
		return nil, assistant.ErrInvalid
	}
	if e != nil {
		return nil, e
	}
	if !active() {
		return nil, assistant.ErrDisabled
	}
	if e = emit("status", gin.H{"state": "done", "tool": topic, "ms": time.Since(start).Milliseconds(), "count": n}); e != nil {
		return nil, e
	}
	if action != nil {
		return gin.H{"confirmation_required": true}, emit("action", action)
	}
	return summary, emit("fact", gin.H{"tool": topic, "data": fact, "as_of": start})
}
