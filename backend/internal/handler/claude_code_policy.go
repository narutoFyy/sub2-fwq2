package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const claudeCodeProbeWindow = time.Minute
const claudeCodeProbeLimitMessage = "Claude Code auxiliary request limit exceeded"

type claudeCodeProbeBucket struct {
	id          int64
	user        bool
	countTokens bool
}

// Each gateway process bounds both credentials and users to a rolling minute.
type claudeCodeProbeLimiter struct {
	mu        sync.Mutex
	windows   map[claudeCodeProbeBucket][]time.Time
	nextSweep time.Time
}

func (l *claudeCodeProbeLimiter) allow(apiKeyID, userID int64, countTokens bool) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-claudeCodeProbeWindow)
	if l.windows == nil {
		l.windows = make(map[claudeCodeProbeBucket][]time.Time)
	}
	if !now.Before(l.nextSweep) {
		for key, times := range l.windows {
			if !times[len(times)-1].After(cutoff) {
				delete(l.windows, key)
			}
		}
		l.nextSweep = now.Add(claudeCodeProbeWindow)
	}

	limits := [2]int{12, 30}
	if countTokens {
		limits = [2]int{60, 120}
	}
	keys := [2]claudeCodeProbeBucket{
		{id: apiKeyID, countTokens: countTokens},
		{id: userID, user: true, countTokens: countTokens},
	}
	var active [2][]time.Time
	var retryAfter time.Duration
	for i, key := range keys {
		times := l.windows[key]
		for len(times) > 0 && !times[0].After(cutoff) {
			times = times[1:]
		}
		active[i] = times
		if len(times) >= limits[i] {
			retryAfter = max(retryAfter, times[0].Sub(cutoff))
		}
	}
	if retryAfter > 0 {
		return false, int((retryAfter + time.Second - 1) / time.Second)
	}
	for i, key := range keys {
		l.windows[key] = append(active[i], now)
	}
	return true, 0
}

// applyClaudeCodePolicy authorizes the protected group before account selection.
// Only an inference request with full evidence receives a sticky key. Known
// auxiliary requests may keep using the gateway independently of that binding.
func (h *GatewayHandler) applyClaudeCodePolicy(c *gin.Context, apiKey *service.APIKey, userID int64, validation service.ClaudeCodeValidation, metadataUserID string) (string, bool) {
	group := apiKey.Group
	if group == nil || !group.ClaudeCodeOnly {
		return "", true
	}

	switch validation {
	case service.ClaudeCodeFull:
		identity := service.ParseMetadataUserID(metadataUserID)
		if identity != nil {
			ctx := service.WithClaudeCodePolicyAdmission(c.Request.Context(), group.ID, validation, identity.SessionID)
			c.Request = c.Request.WithContext(ctx)
			return claudeCodePolicySessionKey(apiKey.ID, identity.SessionID), true
		}
	case service.ClaudeCodeCountTokens, service.ClaudeCodeOneTokenProbe, service.ClaudeCodeHaikuProbe:
		allowed, retryAfter := h.claudeCodeProbeLimiter.allow(apiKey.ID, userID, validation == service.ClaudeCodeCountTokens)
		logClaudeCodePolicyBypass(c, apiKey.ID, userID, group.ID, validation, allowed)
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			h.writeClaudeCodePolicyError(c, http.StatusTooManyRequests, "rate_limit_error", claudeCodeProbeLimitMessage)
			return "", false
		}
		ctx := service.WithClaudeCodePolicyAdmission(c.Request.Context(), group.ID, validation, "")
		c.Request = c.Request.WithContext(ctx)
		return "", true
	case service.ClaudeCodeUserAgentOnly:
		logClaudeCodePolicyBypass(c, apiKey.ID, userID, group.ID, validation, false)
	}

	// Preserve the configured fallback for a new non-Claude-Code session.
	// A request claiming an established session with degraded evidence is rejected.
	_, forcedPlatform := middleware.GetForcePlatformFromContext(c)
	if validation != service.ClaudeCodeFull && group.FallbackGroupID != nil && !forcedPlatform {
		identity := service.ParseMetadataUserID(metadataUserID)
		if identity == nil {
			return "", true
		}
		sessionKey := claudeCodePolicySessionKey(apiKey.ID, identity.SessionID)
		boundAccount, err := h.gatewayService.GetCachedSessionAccountID(c.Request.Context(), apiKey.GroupID, sessionKey)
		if boundAccount == 0 && (err == nil || errors.Is(err, service.ErrStickySessionNotFound)) {
			return "", true
		}
	}
	h.writeClaudeCodePolicyError(c, http.StatusForbidden, "permission_error", service.ErrClaudeCodeOnly.Error())
	return "", false
}

func (h *GatewayHandler) writeClaudeCodePolicyError(c *gin.Context, status int, errType, message string) {
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	h.handleStreamingAwareError(c, status, errType, message, false)
}

func claudeCodePolicySessionKey(apiKeyID int64, sessionID string) string {
	// Version the namespace so previously unqualified bindings cannot be reused.
	digest := sha256.Sum256([]byte(strconv.FormatInt(apiKeyID, 10) + ":" + sessionID))
	return "claude-code:" + hex.EncodeToString(digest[:])
}

func logClaudeCodePolicyBypass(c *gin.Context, apiKeyID, userID, groupID int64, reason service.ClaudeCodeValidation, allowed bool) {
	const component = "audit.claude_code_policy"
	const message = "gateway.claude_code_policy_bypass"
	digest := sha256.Sum256([]byte(c.Request.UserAgent()))
	fields := []zap.Field{
		zap.Int64("user_id", userID),
		zap.Int64("api_key_id", apiKeyID),
		zap.Int64("group_id", groupID),
		zap.String("client_ip", ip.GetTrustedClientIP(c)),
		zap.String("path", c.FullPath()),
		zap.String("bypass_reason", string(reason)),
		zap.String("ua_sha256", hex.EncodeToString(digest[:])),
		zap.Bool("allowed", allowed),
	}
	// Index each audit event before the application logger's level and sampler.
	encoded := zapcore.NewMapObjectEncoder()
	for _, field := range fields {
		field.AddTo(encoded)
	}
	logger.WriteSinkEvent("info", component, message, encoded.Fields)
	requestLogger(c, component, zap.Bool(logger.OpsSystemLogSkipField, true)).Info(message, fields...)
}
