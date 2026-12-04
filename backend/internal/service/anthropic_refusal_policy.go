package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	ContentModerationActionUpstreamRefusal = "upstream_refusal"
	ContentModerationActionRefusalBlock    = "refusal_block"

	AnthropicRefusalBlockedErrorCode = "anthropic_refusal_blocked"

	defaultAnthropicRefusalSessionLockTTL     = time.Hour
	defaultAnthropicRefusalFingerprintLockTTL = time.Hour
	defaultAnthropicRefusalBurstWindow        = 10 * time.Minute
	defaultAnthropicRefusalBurstThreshold     = 2
	defaultAnthropicRefusalCooldownTTL        = 15 * time.Minute

	anthropicRefusalContextGinKey = "sub2api.anthropic_refusal_ctx"
)

type anthropicRefusalCtxKey struct{}

// RefusalLockCache provides Redis-backed TTL locks and atomic burst counters
// for Anthropic refusal protection.
type RefusalLockCache interface {
	SetRefusalLock(ctx context.Context, key string, value string, ttl time.Duration) error
	GetRefusalLock(ctx context.Context, key string) (string, bool, error)
	IncrRefusalBurstWindow(ctx context.Context, key string, window time.Duration) (int64, error)
}

// AnthropicRefusalInfo describes a detected upstream Anthropic refusal.
type AnthropicRefusalInfo struct {
	Category    string
	DetailType  string
	Explanation string
	Source      string // "sse", "json", "error_body"
}

// AnthropicRefusalCheckInput is the pre-flight check input before account selection.
type AnthropicRefusalCheckInput struct {
	RequestID              string
	UserID                 int64
	UserEmail              string
	APIKeyID               int64
	APIKeyName             string
	GroupID                *int64
	GroupName              string
	Endpoint               string
	Model                  string
	AuthoritativeSessionID string
	Fingerprints           AnthropicRefusalFingerprints
	Body                   []byte
}

// AnthropicRefusalDecision is returned by CheckAnthropicRefusalLock.
type AnthropicRefusalDecision struct {
	Blocked    bool
	StatusCode int
	ErrorCode  string
	Message    string
	LockLayer  string
	Category   string
}

// AnthropicRefusalContext is bound to gin.Context and request context so
// any downstream Anthropic forwarding path can synchronously persist Redis
// locks BEFORE flushing refusal responses to the client.
type AnthropicRefusalContext struct {
	Service                *ContentModerationService
	RequestID              string
	UserID                 int64
	UserEmail              string
	APIKeyID               int64
	APIKeyName             string
	GroupID                *int64
	GroupName              string
	Endpoint               string
	Model                  string
	AuthoritativeSessionID string
	Fingerprints           AnthropicRefusalFingerprints
	Body                   []byte
	recorded               atomic.Bool
}

// AnthropicRefusalForwardedError indicates an explicit upstream refusal error
// body was already forwarded to the client and must NOT trigger account
// failover or account health penalties.
type AnthropicRefusalForwardedError struct {
	StatusCode int
	Category   string
}

func (e *AnthropicRefusalForwardedError) Error() string {
	if e == nil {
		return "anthropic upstream refusal forwarded"
	}
	return fmt.Sprintf("anthropic upstream refusal forwarded (status=%d, category=%s)", e.StatusCode, e.Category)
}

func BindAnthropicRefusalContext(c *gin.Context, rc *AnthropicRefusalContext) {
	if c == nil || rc == nil {
		return
	}
	c.Set(anthropicRefusalContextGinKey, rc)
	if c.Request != nil {
		ctx := context.WithValue(c.Request.Context(), anthropicRefusalContextGinKeyStruct(), rc)
		c.Request = c.Request.WithContext(ctx)
	}
}

func anthropicRefusalContextGinKeyStruct() anthropicRefusalCtxKey {
	return anthropicRefusalCtxKey{}
}

func AnthropicRefusalContextFromGin(c *gin.Context) *AnthropicRefusalContext {
	if c == nil {
		return nil
	}
	if v, ok := c.Get(anthropicRefusalContextGinKey); ok {
		if rc, ok := v.(*AnthropicRefusalContext); ok {
			return rc
		}
	}
	if c.Request != nil {
		return AnthropicRefusalContextFromContext(c.Request.Context())
	}
	return nil
}

func AnthropicRefusalContextFromContext(ctx context.Context) *AnthropicRefusalContext {
	if ctx == nil {
		return nil
	}
	if rc, ok := ctx.Value(anthropicRefusalContextGinKeyStruct()).(*AnthropicRefusalContext); ok {
		return rc
	}
	return nil
}

// ExtractAuthoritativeAnthropicSessionID returns only an explicit, authoritative
// session identifier (X-Claude-Code-Session-Id header or non-empty metadata.user_id).
// Fuzzy session hashes are never treated as authoritative session IDs.
func ExtractAuthoritativeAnthropicSessionID(c *gin.Context, body []byte) string {
	if c != nil {
		if sid := strings.TrimSpace(c.GetHeader("X-Claude-Code-Session-Id")); sid != "" {
			return sid
		}
	}
	if len(body) > 0 && gjson.ValidBytes(body) {
		if uid := strings.TrimSpace(gjson.GetBytes(body, "metadata.user_id").String()); uid != "" {
			return uid
		}
	}
	return ""
}

func isHighRiskRefusalCategory(category string) bool {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "reasoning_extraction", "cyber", "bio", "frontier_llm", "general_harms":
		return true
	default:
		return false
	}
}

func refusalSessionLockKey(userID int64, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return fmt.Sprintf("anthropic_refusal:session:u:%d:s:%s", userID, hex.EncodeToString(sum[:]))
}

func refusalFullHashLockKey(userID int64, fullHash string) string {
	return fmt.Sprintf("anthropic_refusal:full:u:%d:h:%s", userID, fullHash)
}

func refusalPrefixHashLockKey(userID int64, prefixHash string) string {
	return fmt.Sprintf("anthropic_refusal:prefix:u:%d:h:%s", userID, prefixHash)
}

func refusalBurstCounterKey(userID, apiKeyID int64) string {
	return fmt.Sprintf("anthropic_refusal:burst:u:%d:k:%d", userID, apiKeyID)
}

func refusalCooldownLockKey(userID, apiKeyID int64) string {
	return fmt.Sprintf("anthropic_refusal:cooldown:u:%d:k:%d", userID, apiKeyID)
}

func (s *ContentModerationService) refusalLockStore() RefusalLockCache {
	if s == nil || s.hashCache == nil {
		return nil
	}
	if store, ok := s.hashCache.(RefusalLockCache); ok {
		return store
	}
	return nil
}

// CheckAnthropicRefusalLock checks all 3 refusal protection layers BEFORE
// upstream account selection.
func (s *ContentModerationService) CheckAnthropicRefusalLock(ctx context.Context, in AnthropicRefusalCheckInput) *AnthropicRefusalDecision {
	allow := &AnthropicRefusalDecision{Blocked: false}
	if s == nil || in.UserID <= 0 {
		return allow
	}
	store := s.refusalLockStore()
	if store == nil {
		return allow
	}

	var cfg *ContentModerationConfig
	riskControlEnabled := true
	logOnly := false
	if s.settingRepo != nil {
		if snap, err := s.loadRuntimeSnapshot(ctx); err == nil && snap != nil {
			riskControlEnabled = snap.riskControlEnabled
			cfg = snap.config
			_, logOnly = snap.allowlistedUsers[in.UserID]
		}
	}
	if !riskControlEnabled {
		return allow
	}
	if cfg == nil {
		cfg = defaultContentModerationConfig()
	}

	type lockCandidate struct {
		layer string
		key   string
	}
	var candidates []lockCandidate
	if in.APIKeyID > 0 {
		candidates = append(candidates, lockCandidate{layer: "burst_cooldown", key: refusalCooldownLockKey(in.UserID, in.APIKeyID)})
	}
	if in.AuthoritativeSessionID != "" {
		candidates = append(candidates, lockCandidate{layer: "authoritative_session", key: refusalSessionLockKey(in.UserID, in.AuthoritativeSessionID)})
	}
	if in.Fingerprints.FullHash != "" {
		candidates = append(candidates, lockCandidate{layer: "full_fingerprint", key: refusalFullHashLockKey(in.UserID, in.Fingerprints.FullHash)})
	}
	if in.Fingerprints.PrefixHash != "" {
		candidates = append(candidates, lockCandidate{layer: "prefix_fingerprint", key: refusalPrefixHashLockKey(in.UserID, in.Fingerprints.PrefixHash)})
	}

	var hitLayer, hitCategory string
	for _, cand := range candidates {
		val, found, err := store.GetRefusalLock(ctx, cand.key)
		if err != nil {
			slog.Warn("content_moderation.anthropic_refusal_lock_read_failed",
				"user_id", in.UserID,
				"api_key_id", in.APIKeyID,
				"lock_layer", cand.layer,
				"error", err)
			continue
		}
		if found {
			hitLayer = cand.layer
			hitCategory = strings.TrimSpace(val)
			if hitCategory == "" {
				hitCategory = "refusal"
			}
			break
		}
	}
	if hitLayer == "" {
		return allow
	}

	slog.Warn("content_moderation.anthropic_refusal_lock_hit",
		"user_id", in.UserID,
		"api_key_id", in.APIKeyID,
		"group_id", contentModerationLogGroupID(in.GroupID),
		"refusal_category", hitCategory,
		"lock_layer", hitLayer,
		"log_only", logOnly)

	excerpt := buildAnthropicRefusalSafeExcerpt(in.Body, hitCategory, "blocked by "+hitLayer)
	checkInput := ContentModerationCheckInput{
		riskControlLogOnly: logOnly,
		RequestID:          in.RequestID,
		UserID:             in.UserID,
		UserEmail:          in.UserEmail,
		APIKeyID:           in.APIKeyID,
		APIKeyName:         in.APIKeyName,
		GroupID:            cloneInt64Ptr(in.GroupID),
		GroupName:          in.GroupName,
		Endpoint:           in.Endpoint,
		Provider:           PlatformAnthropic,
		Model:              in.Model,
		Protocol:           ContentModerationProtocolAnthropicMessages,
		Body:               in.Body,
	}
	logEntry := s.buildLog(checkInput, cfg, ContentModerationActionRefusalBlock, true, hitCategory, 1.0, map[string]float64{hitCategory: 1.0}, excerpt, nil, nil, "lock_layer="+hitLayer)
	if logOnly {
		logEntry.Mode = ContentModerationModeRiskControlLogOnly
	}
	s.enqueueRefusalAuditLog(checkInput, cfg, logEntry)

	if logOnly {
		return allow
	}

	msg := "该会话或请求内容已触发 Anthropic 安全拒答保护策略，请开启全新的合规会话后重试"
	if hitLayer == "burst_cooldown" {
		msg = "该 API Key 短时间内多次触发高危拒答保护，已进入临时冷却，请稍后再试或检查输入内容"
	}
	return &AnthropicRefusalDecision{
		Blocked:    true,
		StatusCode: http.StatusForbidden,
		ErrorCode:  AnthropicRefusalBlockedErrorCode,
		Message:    msg,
		LockLayer:  hitLayer,
		Category:   hitCategory,
	}
}

// HandleUpstreamAnthropicRefusal synchronously writes all applicable Redis
// refusal locks BEFORE returning so the caller can safely flush the response
// without millisecond retry races.
func (s *ContentModerationService) HandleUpstreamAnthropicRefusal(
	ctx context.Context,
	rc *AnthropicRefusalContext,
	refusal AnthropicRefusalInfo,
	accountID int64,
) {
	if s == nil || rc == nil || rc.UserID <= 0 {
		return
	}
	if !rc.recorded.CompareAndSwap(false, true) {
		return
	}

	category := strings.TrimSpace(refusal.Category)
	if category == "" {
		category = "refusal"
	}

	var cfg *ContentModerationConfig
	riskControlEnabled := true
	logOnly := false
	if s.settingRepo != nil {
		if snap, err := s.loadRuntimeSnapshot(ctx); err == nil && snap != nil {
			riskControlEnabled = snap.riskControlEnabled
			cfg = snap.config
			_, logOnly = snap.allowlistedUsers[rc.UserID]
		}
	}
	if !riskControlEnabled {
		return
	}
	if cfg == nil {
		cfg = defaultContentModerationConfig()
	}

	// Use a bounded background context if the request ctx is already close to
	// cancellation so Redis lock writes never fail due to client disconnect.
	lockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	var lockLayers []string
	if !logOnly {
		if store := s.refusalLockStore(); store != nil {
			if rc.AuthoritativeSessionID != "" {
				if err := store.SetRefusalLock(lockCtx, refusalSessionLockKey(rc.UserID, rc.AuthoritativeSessionID), category, defaultAnthropicRefusalSessionLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_session_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "authoritative_session")
				}
			}
			if rc.Fingerprints.FullHash != "" {
				if err := store.SetRefusalLock(lockCtx, refusalFullHashLockKey(rc.UserID, rc.Fingerprints.FullHash), category, defaultAnthropicRefusalFingerprintLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_full_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "full_fingerprint")
				}
			}
			if rc.Fingerprints.PrefixHash != "" {
				if err := store.SetRefusalLock(lockCtx, refusalPrefixHashLockKey(rc.UserID, rc.Fingerprints.PrefixHash), category, defaultAnthropicRefusalFingerprintLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_prefix_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "prefix_fingerprint")
				}
			}
			if isHighRiskRefusalCategory(category) && rc.APIKeyID > 0 {
				count, err := store.IncrRefusalBurstWindow(lockCtx, refusalBurstCounterKey(rc.UserID, rc.APIKeyID), defaultAnthropicRefusalBurstWindow)
				if err != nil {
					slog.Warn("content_moderation.anthropic_refusal_burst_incr_failed", "user_id", rc.UserID, "api_key_id", rc.APIKeyID, "error", err)
				} else if count >= defaultAnthropicRefusalBurstThreshold {
					if err := store.SetRefusalLock(lockCtx, refusalCooldownLockKey(rc.UserID, rc.APIKeyID), category, defaultAnthropicRefusalCooldownTTL); err != nil {
						slog.Warn("content_moderation.anthropic_refusal_set_cooldown_failed", "user_id", rc.UserID, "api_key_id", rc.APIKeyID, "error", err)
					} else {
						lockLayers = append(lockLayers, "burst_cooldown")
					}
				}
			}
		}
	}

	lockLayerStr := strings.Join(lockLayers, ",")
	if lockLayerStr == "" {
		lockLayerStr = "none"
	}

	slog.Warn("content_moderation.anthropic_refusal_detected",
		"user_id", rc.UserID,
		"api_key_id", rc.APIKeyID,
		"group_id", contentModerationLogGroupID(rc.GroupID),
		"account_id", accountID,
		"refusal_category", category,
		"lock_layer", lockLayerStr,
		"source", refusal.Source,
		"log_only", logOnly)

	excerpt := buildAnthropicRefusalSafeExcerpt(rc.Body, category, refusal.Explanation)
	errDetail := fmt.Sprintf("source=%s; lock_layer=%s", refusal.Source, lockLayerStr)
	if exp := strings.TrimSpace(redactContentModerationSecrets(refusal.Explanation)); exp != "" {
		errDetail += "; explanation=" + trimRunes(exp, 300)
	}
	checkInput := ContentModerationCheckInput{
		riskControlLogOnly: logOnly,
		RequestID:          rc.RequestID,
		UserID:             rc.UserID,
		UserEmail:          rc.UserEmail,
		APIKeyID:           rc.APIKeyID,
		APIKeyName:         rc.APIKeyName,
		GroupID:            cloneInt64Ptr(rc.GroupID),
		GroupName:          rc.GroupName,
		Endpoint:           rc.Endpoint,
		Provider:           PlatformAnthropic,
		Model:              rc.Model,
		Protocol:           ContentModerationProtocolAnthropicMessages,
		Body:               rc.Body,
	}
	logEntry := s.buildLog(checkInput, cfg, ContentModerationActionUpstreamRefusal, true, category, 1.0, map[string]float64{category: 1.0}, excerpt, nil, nil, errDetail)
	if logOnly {
		logEntry.Mode = ContentModerationModeRiskControlLogOnly
	} else {
		logEntry.Mode = "post_upstream"
	}
	s.enqueueRefusalAuditLog(checkInput, cfg, logEntry)
}

func (s *ContentModerationService) enqueueRefusalAuditLog(input ContentModerationCheckInput, cfg *ContentModerationConfig, logEntry *ContentModerationLog) {
	if s == nil || s.repo == nil || logEntry == nil {
		return
	}
	// Never apply auto-ban side effects from refusal_block or when CyberPolicyExcludeFromBanCount is enabled.
	applySideEffects := logEntry.Action == ContentModerationActionUpstreamRefusal &&
		!input.riskControlLogOnly &&
		cfg != nil &&
		!cfg.CyberPolicyExcludeFromBanCount
	s.enqueueRecord(input, cfg, logEntry, "", false, applySideEffects)
}

// NotifyAnthropicRefusalOnSSEData inspects an Anthropic SSE data payload for
// message_delta with stop_reason == "refusal" and synchronously triggers
// HandleUpstreamAnthropicRefusal before the caller flushes the event.
func NotifyAnthropicRefusalOnSSEData(ctx context.Context, c *gin.Context, data string, accountID int64) (AnthropicRefusalInfo, bool) {
	info, ok := DetectAnthropicRefusalFromSSEData(data)
	if !ok {
		return AnthropicRefusalInfo{}, false
	}
	rc := AnthropicRefusalContextFromGin(c)
	if rc == nil {
		rc = AnthropicRefusalContextFromContext(ctx)
	}
	if rc != nil && rc.Service != nil {
		rc.Service.HandleUpstreamAnthropicRefusal(ctx, rc, info, accountID)
	}
	return info, true
}

// NotifyAnthropicRefusalOnJSON inspects a non-streaming Anthropic JSON body for
// stop_reason == "refusal" and synchronously triggers HandleUpstreamAnthropicRefusal.
func NotifyAnthropicRefusalOnJSON(ctx context.Context, c *gin.Context, body []byte, accountID int64) (AnthropicRefusalInfo, bool) {
	info, ok := DetectAnthropicRefusalFromJSON(body)
	if !ok {
		return AnthropicRefusalInfo{}, false
	}
	rc := AnthropicRefusalContextFromGin(c)
	if rc == nil {
		rc = AnthropicRefusalContextFromContext(ctx)
	}
	if rc != nil && rc.Service != nil {
		rc.Service.HandleUpstreamAnthropicRefusal(ctx, rc, info, accountID)
	}
	return info, true
}

// NotifyAnthropicRefusalOnErrorBody inspects a non-200 upstream error body for
// explicit Anthropic refusal signatures and synchronously triggers
// HandleUpstreamAnthropicRefusal.
func NotifyAnthropicRefusalOnErrorBody(ctx context.Context, c *gin.Context, body []byte, accountID int64) (AnthropicRefusalInfo, bool) {
	info, ok := DetectAnthropicRefusalFromErrorBody(body)
	if !ok {
		return AnthropicRefusalInfo{}, false
	}
	rc := AnthropicRefusalContextFromGin(c)
	if rc == nil {
		rc = AnthropicRefusalContextFromContext(ctx)
	}
	if rc != nil && rc.Service != nil {
		rc.Service.HandleUpstreamAnthropicRefusal(ctx, rc, info, accountID)
	}
	return info, true
}

// DetectAnthropicRefusalFromSSEData detects stop_reason == "refusal" in an
// Anthropic SSE message_delta JSON payload.
func DetectAnthropicRefusalFromSSEData(data string) (AnthropicRefusalInfo, bool) {
	if data == "" || data == "[DONE]" || !strings.Contains(data, "refusal") {
		return AnthropicRefusalInfo{}, false
	}
	parsed := gjson.Parse(data)
	if parsed.Get("type").String() != "message_delta" {
		return AnthropicRefusalInfo{}, false
	}
	delta := parsed.Get("delta")
	if strings.TrimSpace(delta.Get("stop_reason").String()) != "refusal" {
		return AnthropicRefusalInfo{}, false
	}
	details := delta.Get("stop_details")
	return AnthropicRefusalInfo{
		Category:    strings.TrimSpace(details.Get("category").String()),
		DetailType:  strings.TrimSpace(details.Get("type").String()),
		Explanation: strings.TrimSpace(details.Get("explanation").String()),
		Source:      "sse",
	}, true
}

// DetectAnthropicRefusalFromJSON detects top-level stop_reason == "refusal" in
// a non-streaming Anthropic /v1/messages JSON response.
func DetectAnthropicRefusalFromJSON(body []byte) (AnthropicRefusalInfo, bool) {
	if len(body) == 0 || !strings.Contains(string(body), "refusal") {
		return AnthropicRefusalInfo{}, false
	}
	if !gjson.ValidBytes(body) {
		return AnthropicRefusalInfo{}, false
	}
	parsed := gjson.ParseBytes(body)
	if strings.TrimSpace(parsed.Get("stop_reason").String()) != "refusal" {
		return AnthropicRefusalInfo{}, false
	}
	details := parsed.Get("stop_details")
	return AnthropicRefusalInfo{
		Category:    strings.TrimSpace(details.Get("category").String()),
		DetailType:  strings.TrimSpace(details.Get("type").String()),
		Explanation: strings.TrimSpace(details.Get("explanation").String()),
		Source:      "json",
	}, true
}

// DetectAnthropicRefusalFromErrorBody detects explicit Anthropic refusal error
// payloads returned by intermediaries (e.g., yfAPI "claude refusal (..." or
// wrapped refusal JSON with reasoning_extraction).
func DetectAnthropicRefusalFromErrorBody(body []byte) (AnthropicRefusalInfo, bool) {
	if len(body) == 0 {
		return AnthropicRefusalInfo{}, false
	}
	raw := string(body)
	lower := strings.ToLower(raw)

	hasClaudeRefusal := strings.Contains(lower, "claude refusal (")
	hasStopReasonRefusal := strings.Contains(lower, `"stop_reason":"refusal"`) || strings.Contains(lower, `"stop_reason": "refusal"`)
	hasReasoningExtraction := strings.Contains(lower, "reasoning_extraction")

	if !hasClaudeRefusal && !hasStopReasonRefusal && !(hasReasoningExtraction && strings.Contains(lower, "refusal")) {
		return AnthropicRefusalInfo{}, false
	}

	category := ""
	explanation := extractUpstreamErrorMessage(body)
	if gjson.ValidBytes(body) {
		parsed := gjson.ParseBytes(body)
		for _, path := range []string{"stop_details.category", "error.stop_details.category", "delta.stop_details.category"} {
			if c := strings.TrimSpace(parsed.Get(path).String()); c != "" {
				category = c
				break
			}
		}
		for _, path := range []string{"stop_details.explanation", "error.stop_details.explanation", "delta.stop_details.explanation"} {
			if e := strings.TrimSpace(parsed.Get(path).String()); e != "" {
				explanation = e
				break
			}
		}
	}
	if category == "" {
		for _, known := range []string{"reasoning_extraction", "frontier_llm", "general_harms", "cyber", "bio"} {
			if strings.Contains(lower, known) {
				category = known
				break
			}
		}
	}
	if explanation == "" {
		explanation = trimRunes(raw, 240)
	}
	return AnthropicRefusalInfo{
		Category:    category,
		Explanation: explanation,
		Source:      "error_body",
	}, true
}

func buildAnthropicRefusalSafeExcerpt(body []byte, category, explanation string) string {
	var parts []string
	if category != "" {
		parts = append(parts, "refusal_category="+category)
	}
	if exp := strings.TrimSpace(redactContentModerationSecrets(explanation)); exp != "" {
		parts = append(parts, "explanation="+trimRunes(exp, 200))
	}
	if len(body) > 0 && gjson.ValidBytes(body) {
		collector := moderationTextCollector{filterReminders: true}
		var sysParts []string
		collector.collectAnthropicSystem(gjson.GetBytes(body, "system"), &sysParts)
		if sysText := strings.TrimSpace(redactContentModerationSecrets(strings.Join(sysParts, " "))); sysText != "" {
			parts = append(parts, "system="+trimRunes(sysText, 200))
		}
		userTurns := collector.collectAllAnthropicUserTurns(gjson.GetBytes(body, "messages"))
		if len(userTurns) > 0 {
			first := strings.TrimSpace(redactContentModerationSecrets(userTurns[0]))
			if first != "" {
				parts = append(parts, "first_user="+trimRunes(first, 200))
			}
			if len(userTurns) > 1 {
				last := strings.TrimSpace(redactContentModerationSecrets(userTurns[len(userTurns)-1]))
				if last != "" {
					parts = append(parts, "last_user="+trimRunes(last, 200))
				}
			}
		}
	}
	return trimRunes(redactContentModerationSecrets(strings.Join(parts, " | ")), maxModerationExcerptRunes*4)
}
