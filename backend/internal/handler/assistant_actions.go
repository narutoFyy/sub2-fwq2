package handler

import (
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func previewBinding(code string, p assistant.Preview) []any {
	return []any{code, p.ID, p.Value, p.ExpiresAt, service.RedeemTypeBalance}
}
func (h *AssistantHandler) Preview(c *gin.Context) {
	a, cfg, ok := h.guard(c, "preview")
	if !ok {
		return
	}
	if !cfg.Redeem {
		assistantError(c, assistant.ErrDisabled)
		return
	}
	var body assistant.RedeemPayload
	if !assistantBody(c, &body) || len(body.Code) > 128 || strings.TrimSpace(body.Code) == "" {
		assistantError(c, assistant.ErrInvalid)
		return
	}
	code := strings.TrimSpace(body.Code)
	ctx := c.Request.Context()
	// A standalone preview needs only the authenticated user. When a
	// conversation card supplied its input ticket, also enforce that binding.
	// Rechecking the same input card never authorizes redemption.
	if len(c.Request.Header.Values("X-Assistant-Action")) != 0 {
		if !validAssistantActionHeaders(c) {
			assistantError(c, assistant.ErrInvalid)
			return
		}
		if _, e := h.store.Claim(ctx, a, cfg.Revision, "redeem_input", c.GetHeader("Idempotency-Key"), c.GetHeader("X-Assistant-Action"), true); e != nil {
			assistantError(c, e)
			return
		}
	}
	p, e := h.redeem.AssistantPreview(ctx, a, code)
	if e != nil {
		actionError(c, e)
		return
	}
	ticket, e := h.store.Issue(ctx, a, cfg.Revision, "redeem_balance", previewBinding(code, p))
	if e != nil {
		assistantError(c, e)
		return
	}
	response.Success(c, struct {
		assistant.Ticket
		assistant.Preview
	}{ticket, p})
}

func validAssistantActionHeaders(c *gin.Context) bool {
	return len(c.Request.Header.Values("X-Assistant-Action")) == 1 && len(c.Request.Header.Values("Idempotency-Key")) == 1 &&
		c.GetHeader("X-Assistant-Action") != "" && assistant.ValidID(c.GetHeader("Idempotency-Key"))
}

// Missing header is the ordinary native route. An empty, duplicated or
// invalid header must never fall through to the unbound handler.
func (h *AssistantHandler) confirmation(c *gin.Context, kind string) (assistant.AuthSubject, assistant.Config, bool) {
	if len(c.Request.Header.Values("X-Assistant-Action")) == 0 {
		return assistant.AuthSubject{}, assistant.Config{}, false
	}
	c.Abort()
	a, cfg, ok := h.guard(c, kind)
	if !ok {
		return a, cfg, false
	}
	if !validAssistantActionHeaders(c) {
		assistantError(c, assistant.ErrInvalid)
		return a, cfg, false
	}
	return a, cfg, true
}
func (h *AssistantHandler) ConfirmKey(c *gin.Context) {
	a, cfg, ok := h.confirmation(c, "confirm-key")
	if !ok {
		return
	}
	if !cfg.Keys {
		assistantError(c, assistant.ErrDisabled)
		return
	}
	var p assistant.KeyPayload
	if !assistantBody(c, &p) {
		assistantError(c, assistant.ErrInvalid)
		return
	}
	ctx := c.Request.Context()
	b, _, e := h.binding(ctx, a, p, nil, c.GetHeader("Accept-Language"))
	if e != nil {
		actionError(c, e)
		return
	}
	id := c.GetHeader("Idempotency-Key")
	first, e := h.store.Claim(ctx, a, cfg.Revision, "create_key", id, c.GetHeader("X-Assistant-Action"), b)
	if e != nil {
		actionError(c, e)
		return
	}
	if !first {
		receipt, e := h.store.Replay(ctx, a, id, p)
		if e != nil {
			response.Error(c, 409, "check_records")
			return
		}
		response.Success(c, receipt)
		return
	}
	receipt, secret, e := h.keys.CreateAssistantKey(ctx, a, h.store, id, p)
	if e != nil {
		actionError(c, e)
		return
	}
	response.Success(c, struct {
		assistant.Receipt
		Key string `json:"key"`
	}{receipt, secret})
}
func (h *AssistantHandler) ConfirmRedeem(c *gin.Context) {
	a, cfg, ok := h.confirmation(c, "confirm-redeem")
	if !ok {
		return
	}
	if !cfg.Redeem {
		assistantError(c, assistant.ErrDisabled)
		return
	}
	var body assistant.RedeemPayload
	if !assistantBody(c, &body) || len(body.Code) > 128 || strings.TrimSpace(body.Code) == "" {
		assistantError(c, assistant.ErrInvalid)
		return
	}
	ctx := c.Request.Context()
	code := strings.TrimSpace(body.Code)
	p, e := h.redeem.AssistantPreview(ctx, a, code)
	if e != nil {
		actionError(c, e)
		return
	}
	first, e := h.store.Claim(ctx, a, cfg.Revision, "redeem_balance", c.GetHeader("Idempotency-Key"), c.GetHeader("X-Assistant-Action"), previewBinding(code, p))
	if e != nil {
		actionError(c, e)
		return
	}
	if !first {
		response.Error(c, 409, "check_records")
		return
	}
	if e = h.redeem.AssistantRedeem(ctx, a, code, p); e != nil {
		actionError(c, e)
		return
	}
	response.Success(c, gin.H{"status": "succeeded", "value": p.Value})
}

// Only an ambiguous COMMIT or an in-flight duplicate requires manual
// reconciliation. Never expose native errors containing group or code data.
func actionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, assistant.ErrCommitUnknown):
		response.Error(c, 503, "check_records")
	case errors.Is(err, service.ErrAPIKeyCountExceeded):
		response.Error(c, 409, "key_limit")
	case errors.Is(err, assistant.ErrLimited), errors.Is(err, service.ErrAPIKeyCreateLimited), errors.Is(err, service.ErrAPIKeyRateLimited), errors.Is(err, service.ErrRedeemRateLimited):
		assistantError(c, assistant.ErrLimited)
	case errors.Is(err, service.ErrRedeemCodeUsed):
		response.Error(c, 409, "code_used")
	case errors.Is(err, service.ErrRedeemCodeExpired):
		response.Error(c, 409, "code_expired")
	case infraerrors.Reason(err) == "API_KEY_GROUP_MODEL_CONFLICT", errors.Is(err, service.ErrGroupNotAllowed), errors.Is(err, service.ErrRedeemCodeNotFound), errors.Is(err, assistant.ErrStale):
		assistantError(c, assistant.ErrStale)
	case errors.Is(err, assistant.ErrInvalid), errors.Is(err, assistant.ErrDisabled):
		assistantError(c, err)
	default:
		response.Error(c, 503, "not_committed")
	}
}
