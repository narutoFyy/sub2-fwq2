package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	ContentModerationActionRefusalObserved   = "refusal_observed"
	ContentModerationActionIntermediaryBlock = "intermediary_refusal_block"
	ContentModerationActionBuiltinBlock      = "builtin_rule_block"
	ContentModerationActionUpstreamRefusal   = "upstream_refusal"
	ContentModerationActionRefusalBlock      = "refusal_block"

	AnthropicRefusalBlockedErrorCode = "anthropic_refusal_blocked"

	defaultAnthropicRefusalSessionLockTTL     = time.Hour
	defaultAnthropicRefusalFingerprintLockTTL = time.Hour
	defaultAnthropicRefusalBurstWindow        = 10 * time.Minute
	defaultAnthropicRefusalBurstThreshold     = 2
	defaultAnthropicRefusalCooldownTTL        = 15 * time.Minute
	refusalBlockLogThrottleWindow             = 10 * time.Second
	maxRefusalBlockLogThrottleEntries         = 4096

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

// RefusalBatchLockCache is an optional extension of RefusalLockCache for
// single-RTT batch reads and atomic burst+cooldown Lua scripts.
type RefusalBatchLockCache interface {
	MGetRefusalLocks(ctx context.Context, keys []string) (map[string]string, error)
	IncrRefusalBurstAndCooldown(ctx context.Context, burstKey string, window time.Duration, threshold int64, cooldownKey string, cooldownVal string, cooldownTTL time.Duration) (int64, bool, error)
}

// AnthropicRefusalInfo describes a detected upstream Anthropic refusal.
type AnthropicRefusalInfo struct {
	Category            string
	DetailType          string
	Explanation         string
	Source              string // "sse", "json", "error_body"
	IsIntermediaryBlock bool   // true when an intermediary (e.g. yfAPI) already circuit-broke locally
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

var refusalBlockLogThrottle = struct {
	mu      sync.Mutex
	entries map[string]time.Time
}{
	entries: make(map[string]time.Time),
}

func shouldLogRefusalBlockHit(userID int64, lockKey string) bool {
	now := time.Now()
	k := fmt.Sprintf("%d:%s", userID, lockKey)
	refusalBlockLogThrottle.mu.Lock()
	defer refusalBlockLogThrottle.mu.Unlock()
	if exp, ok := refusalBlockLogThrottle.entries[k]; ok && now.Before(exp) {
		return false
	}
	if len(refusalBlockLogThrottle.entries) >= maxRefusalBlockLogThrottleEntries {
		for ek, exp := range refusalBlockLogThrottle.entries {
			if now.After(exp) {
				delete(refusalBlockLogThrottle.entries, ek)
			}
		}
		if len(refusalBlockLogThrottle.entries) >= maxRefusalBlockLogThrottleEntries {
			refusalBlockLogThrottle.entries = make(map[string]time.Time)
		}
	}
	refusalBlockLogThrottle.entries[k] = now.Add(refusalBlockLogThrottleWindow)
	return true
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
// session identifier: X-Claude-Code-Session-Id header or a valid parsed
// metadata.user_id with a non-empty SessionID (via ParseMetadataUserID).
// Plain user identifiers without session_id and fuzzy hashes are never used.
func ExtractAuthoritativeAnthropicSessionID(c *gin.Context, body []byte) string {
	if c != nil {
		if sid := strings.TrimSpace(c.GetHeader("X-Claude-Code-Session-Id")); sid != "" {
			return sid
		}
	}
	if len(body) > 0 && len(body) <= maxRefusalFingerprintInputBytes && gjson.ValidBytes(body) {
		res := gjson.GetBytes(body, "metadata.user_id")
		if res.Type == gjson.String {
			if parsed := ParseMetadataUserID(res.String()); parsed != nil {
				if sid := strings.TrimSpace(parsed.SessionID); sid != "" {
					return sid
				}
			}
		}
	}
	return ""
}

// normalizeRefusalCategory enforces a strict allowlist enum so untrusted
// upstream strings never enter Redis keys, logs, or 64-char DB columns.
func normalizeRefusalCategory(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "":
		return "refusal"
	case "reasoning_extraction":
		return "reasoning_extraction"
	case "cyber":
		return "cyber"
	case "bio":
		return "bio"
	case "frontier_llm":
		return "frontier_llm"
	case "general_harms":
		return "general_harms"
	case "refusal":
		return "refusal"
	default:
		return "other"
	}
}

func isHighRiskRefusalCategory(category string) bool {
	switch normalizeRefusalCategory(category) {
	case "reasoning_extraction", "cyber", "bio", "frontier_llm", "general_harms":
		return true
	default:
		return false
	}
}

func refusalScopeGroupID(groupID *int64) int64 {
	if groupID == nil || *groupID <= 0 {
		return 0
	}
	return *groupID
}

func refusalSessionLockKey(userID, apiKeyID int64, groupID *int64, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return fmt.Sprintf("anthropic_refusal:session:u:%d:k:%d:g:%d:s:%s", userID, apiKeyID, refusalScopeGroupID(groupID), hex.EncodeToString(sum[:]))
}

func refusalHistoryLockKey(userID, apiKeyID int64, groupID *int64, hash string) string {
	return fmt.Sprintf("anthropic_refusal:hist:u:%d:k:%d:g:%d:h:%s", userID, apiKeyID, refusalScopeGroupID(groupID), hash)
}

func refusalBurstCounterKey(userID, apiKeyID int64, groupID *int64) string {
	return fmt.Sprintf("anthropic_refusal:burst:u:%d:k:%d:g:%d", userID, apiKeyID, refusalScopeGroupID(groupID))
}

func refusalCooldownLockKey(userID, apiKeyID int64, groupID *int64) string {
	return fmt.Sprintf("anthropic_refusal:cooldown:u:%d:k:%d:g:%d", userID, apiKeyID, refusalScopeGroupID(groupID))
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

// resolveRefusalPolicyState loads the runtime snapshot, falling back to the
// last valid cached snapshot on transient errors so allowlisted users are never
// dropped and config scope is respected.
func (s *ContentModerationService) resolveRefusalPolicyState(ctx context.Context, userID int64, groupID *int64, model string) (active bool, enforce bool, logOnly bool, cfg *ContentModerationConfig) {
	cfg = defaultContentModerationConfig()
	if s == nil {
		return false, false, false, cfg
	}
	if s.settingRepo == nil {
		return false, false, false, cfg
	}
	snap, err := s.loadRuntimeSnapshot(ctx)
	if err != nil || snap == nil {
		snap = s.runtimeSnapshot.Load()
		if snap == nil {
			// Cold-start config load failed: fail-open (never risk false-blocking allowlisted users).
			return false, false, false, cfg
		}
	}
	if !snap.riskControlEnabled {
		return false, false, false, snap.config
	}
	if snap.config != nil {
		cfg = snap.config
	}
	if !cfg.Enabled || cfg.Mode == ContentModerationModeOff {
		return false, false, false, cfg
	}
	if !cfg.includesGroup(groupID) || !cfg.includesModel(model) {
		return false, false, false, cfg
	}
	_, allowlisted := snap.allowlistedUsers[userID]
	if allowlisted || cfg.Mode == ContentModerationModeObserve {
		return true, false, true, cfg
	}
	return true, cfg.Mode == ContentModerationModePreBlock, false, cfg
}

// CheckAnthropicRefusalLock checks all 3 refusal protection layers BEFORE
// upstream account selection using a single batch Redis lookup when supported.
func (s *ContentModerationService) RefusalPolicyActive(ctx context.Context, userID int64, groupID *int64, model string) bool {
	active, _, _, _ := s.resolveRefusalPolicyState(ctx, userID, groupID, model)
	return active
}

func (s *ContentModerationService) CheckAnthropicRefusalLock(ctx context.Context, in AnthropicRefusalCheckInput) *AnthropicRefusalDecision {
	allow := &AnthropicRefusalDecision{Blocked: false}
	if s == nil || in.UserID <= 0 {
		return allow
	}
	active, enforce, logOnly, cfg := s.resolveRefusalPolicyState(ctx, in.UserID, in.GroupID, in.Model)
	if !active {
		return allow
	}
	store := s.refusalLockStore()
	if store == nil {
		return allow
	}

	type lockCandidate struct {
		layer string
		key   string
	}
	var candidates []lockCandidate
	if in.APIKeyID > 0 {
		candidates = append(candidates, lockCandidate{layer: "burst_cooldown", key: refusalCooldownLockKey(in.UserID, in.APIKeyID, in.GroupID)})
	}
	if in.AuthoritativeSessionID != "" {
		candidates = append(candidates, lockCandidate{layer: "authoritative_session", key: refusalSessionLockKey(in.UserID, in.APIKeyID, in.GroupID, in.AuthoritativeSessionID)})
	}
	if !in.Fingerprints.Truncated && in.Fingerprints.FullHash != "" {
		candidates = append(candidates, lockCandidate{layer: "full_fingerprint", key: refusalHistoryLockKey(in.UserID, in.APIKeyID, in.GroupID, in.Fingerprints.FullHash)})
	}
	if !in.Fingerprints.Truncated && in.Fingerprints.PrefixHash != "" {
		candidates = append(candidates, lockCandidate{layer: "prefix_fingerprint", key: refusalHistoryLockKey(in.UserID, in.APIKeyID, in.GroupID, in.Fingerprints.PrefixHash)})
	}
	if !in.Fingerprints.Truncated && in.Fingerprints.Prefix2Hash != "" {
		candidates = append(candidates, lockCandidate{layer: "prefix_2_fingerprint", key: refusalHistoryLockKey(in.UserID, in.APIKeyID, in.GroupID, in.Fingerprints.Prefix2Hash)})
	}
	if len(candidates) == 0 {
		return allow
	}

	var hitLayer, hitKey, hitCategory string
	if batchStore, ok := store.(RefusalBatchLockCache); ok {
		keys := make([]string, len(candidates))
		for i, c := range candidates {
			keys[i] = c.key
		}
		vals, err := batchStore.MGetRefusalLocks(ctx, keys)
		if err != nil {
			slog.Warn("content_moderation.anthropic_refusal_lock_mget_failed",
				"user_id", in.UserID,
				"api_key_id", in.APIKeyID,
				"error", err)
			return allow
		}
		for _, c := range candidates {
			if val, found := vals[c.key]; found {
				hitLayer = c.layer
				hitKey = c.key
				hitCategory = normalizeRefusalCategory(val)
				break
			}
		}
	} else {
		for _, c := range candidates {
			val, found, err := store.GetRefusalLock(ctx, c.key)
			if err != nil {
				slog.Warn("content_moderation.anthropic_refusal_lock_read_failed",
					"user_id", in.UserID,
					"api_key_id", in.APIKeyID,
					"lock_layer", c.layer,
					"error", err)
				continue
			}
			if found {
				hitLayer = c.layer
				hitKey = c.key
				hitCategory = normalizeRefusalCategory(val)
				break
			}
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

	// H9: Never parse/redact full request body on local lock hit; build a tiny
	// structured summary and throttle repeated lock-hit audit logs.
	if shouldLogRefusalBlockHit(in.UserID, fmt.Sprintf("%t:%s", logOnly, hitKey)) {
		summary := fmt.Sprintf("lock_layer=%s | refusal_category=%s | model=%s", hitLayer, hitCategory, strings.TrimSpace(in.Model))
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
		}
		logEntry := s.buildLog(checkInput, cfg, ContentModerationActionRefusalBlock, true, hitCategory, 1.0, map[string]float64{hitCategory: 1.0}, summary, nil, nil, "")
		logEntry.MatchedKeyword = hitLayer
		if logOnly {
			logEntry.Mode = ContentModerationModeRiskControlLogOnly
			logEntry.Action = ContentModerationActionRefusalObserved
		}
		s.enqueueRefusalAuditLog(checkInput, cfg, logEntry)
	}

	if logOnly || !enforce {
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

	category := normalizeRefusalCategory(refusal.Category)
	active, enforce, logOnly, cfg := s.resolveRefusalPolicyState(ctx, rc.UserID, rc.GroupID, rc.Model)
	if !active {
		return
	}

	lockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	var lockLayers []string
	if enforce && !logOnly {
		if store := s.refusalLockStore(); store != nil {
			if rc.AuthoritativeSessionID != "" {
				if err := store.SetRefusalLock(lockCtx, refusalSessionLockKey(rc.UserID, rc.APIKeyID, rc.GroupID, rc.AuthoritativeSessionID), category, defaultAnthropicRefusalSessionLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_session_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "authoritative_session")
				}
			}
			if !rc.Fingerprints.Truncated && rc.Fingerprints.FullHash != "" {
				if err := store.SetRefusalLock(lockCtx, refusalHistoryLockKey(rc.UserID, rc.APIKeyID, rc.GroupID, rc.Fingerprints.FullHash), category, defaultAnthropicRefusalFingerprintLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_full_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "full_fingerprint")
				}
			}
			if !rc.Fingerprints.Truncated && rc.Fingerprints.PrefixHash != "" {
				if err := store.SetRefusalLock(lockCtx, refusalHistoryLockKey(rc.UserID, rc.APIKeyID, rc.GroupID, rc.Fingerprints.PrefixHash), category, defaultAnthropicRefusalFingerprintLockTTL); err != nil {
					slog.Warn("content_moderation.anthropic_refusal_set_prefix_lock_failed", "user_id", rc.UserID, "error", err)
				} else {
					lockLayers = append(lockLayers, "prefix_fingerprint")
				}
			}
			// Only real new upstream high-risk refusals increment burst/cooldown;
			// intermediary local circuit-breaker responses never count toward burst.
			if !refusal.IsIntermediaryBlock && isHighRiskRefusalCategory(category) && rc.APIKeyID > 0 {
				burstKey := refusalBurstCounterKey(rc.UserID, rc.APIKeyID, rc.GroupID)
				cooldownKey := refusalCooldownLockKey(rc.UserID, rc.APIKeyID, rc.GroupID)
				if batchStore, ok := store.(RefusalBatchLockCache); ok {
					_, triggered, err := batchStore.IncrRefusalBurstAndCooldown(
						lockCtx,
						burstKey,
						defaultAnthropicRefusalBurstWindow,
						defaultAnthropicRefusalBurstThreshold,
						cooldownKey,
						category,
						defaultAnthropicRefusalCooldownTTL,
					)
					if err != nil {
						slog.Warn("content_moderation.anthropic_refusal_burst_lua_failed", "user_id", rc.UserID, "api_key_id", rc.APIKeyID, "error", err)
					} else if triggered {
						lockLayers = append(lockLayers, "burst_cooldown")
					}
				} else {
					count, err := store.IncrRefusalBurstWindow(lockCtx, burstKey, defaultAnthropicRefusalBurstWindow)
					if err != nil {
						slog.Warn("content_moderation.anthropic_refusal_burst_incr_failed", "user_id", rc.UserID, "api_key_id", rc.APIKeyID, "error", err)
					} else if count >= defaultAnthropicRefusalBurstThreshold {
						if err := store.SetRefusalLock(lockCtx, cooldownKey, category, defaultAnthropicRefusalCooldownTTL); err != nil {
							slog.Warn("content_moderation.anthropic_refusal_set_cooldown_failed", "user_id", rc.UserID, "api_key_id", rc.APIKeyID, "error", err)
						} else {
							lockLayers = append(lockLayers, "burst_cooldown")
						}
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
		"intermediary_block", refusal.IsIntermediaryBlock,
		"log_only", logOnly)

	excerpt := buildAnthropicRefusalSafeExcerpt(rc.Body, category, refusal.Explanation)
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
	}
	logEntry := s.buildLog(checkInput, cfg, ContentModerationActionUpstreamRefusal, true, category, 1.0, map[string]float64{category: 1.0}, excerpt, nil, nil, "")
	logEntry.MatchedKeyword = trimRunes(fmt.Sprintf("%s:%s", refusal.Source, lockLayerStr), 120)
	if logOnly {
		logEntry.Mode = ContentModerationModeRiskControlLogOnly
	} else {
		logEntry.Mode = "post_upstream"
	}
	if refusal.IsIntermediaryBlock {
		logEntry.Action = ContentModerationActionIntermediaryBlock
		s.enqueueRecord(checkInput, cfg, logEntry, "", false, false)
	} else {
		s.enqueueRefusalAuditLog(checkInput, cfg, logEntry)
	}
}

func (s *ContentModerationService) enqueueRefusalAuditLog(input ContentModerationCheckInput, cfg *ContentModerationConfig, logEntry *ContentModerationLog) {
	if s == nil || s.repo == nil || logEntry == nil {
		return
	}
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

// DetectAnthropicRefusalFromSSEData strictly decodes an Anthropic SSE
// message_delta JSON payload (handling JSON escape equivalence such as
// \u0072efusal) and detects delta.stop_reason == "refusal".
func DetectAnthropicRefusalFromSSEData(data string) (AnthropicRefusalInfo, bool) {
	data = strings.TrimSpace(data)
	if data == "" || data == "[DONE]" {
		return AnthropicRefusalInfo{}, false
	}
	// Fast path skip only when neither "refusal" nor JSON unicode escape "\u" is present.
	if !strings.Contains(data, "refusal") && !strings.Contains(data, `\u`) {
		return AnthropicRefusalInfo{}, false
	}
	var payload struct {
		Type  string `json:"type"`
		Delta struct {
			StopReason  string `json:"stop_reason"`
			StopDetails struct {
				Type        string `json:"type"`
				Category    string `json:"category"`
				Explanation string `json:"explanation"`
			} `json:"stop_details"`
		} `json:"delta"`
	}
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return AnthropicRefusalInfo{}, false
	}
	if payload.Type != "message_delta" || strings.TrimSpace(payload.Delta.StopReason) != "refusal" {
		return AnthropicRefusalInfo{}, false
	}
	return AnthropicRefusalInfo{
		Category:    normalizeRefusalCategory(payload.Delta.StopDetails.Category),
		DetailType:  strings.TrimSpace(payload.Delta.StopDetails.Type),
		Explanation: strings.TrimSpace(payload.Delta.StopDetails.Explanation),
		Source:      "sse",
	}, true
}

// DetectAnthropicRefusalFromJSON strictly decodes a non-streaming Anthropic
// /v1/messages JSON response and detects top-level stop_reason == "refusal".
func DetectAnthropicRefusalFromJSON(body []byte) (AnthropicRefusalInfo, bool) {
	if len(body) == 0 {
		return AnthropicRefusalInfo{}, false
	}
	s := string(body)
	if !strings.Contains(s, "refusal") && !strings.Contains(s, `\u`) {
		return AnthropicRefusalInfo{}, false
	}
	var payload struct {
		StopReason  string `json:"stop_reason"`
		StopDetails struct {
			Type        string `json:"type"`
			Category    string `json:"category"`
			Explanation string `json:"explanation"`
		} `json:"stop_details"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return AnthropicRefusalInfo{}, false
	}
	if strings.TrimSpace(payload.StopReason) != "refusal" {
		return AnthropicRefusalInfo{}, false
	}
	return AnthropicRefusalInfo{
		Category:    normalizeRefusalCategory(payload.StopDetails.Category),
		DetailType:  strings.TrimSpace(payload.StopDetails.Type),
		Explanation: strings.TrimSpace(payload.StopDetails.Explanation),
		Source:      "json",
	}, true
}

// DetectAnthropicRefusalFromErrorBody strictly parses structured error JSON
// (no bare whole-body substring matching) to distinguish genuine Anthropic
// refusal responses from intermediary local circuit-breaker errors and ordinary
// validation errors that echo user input.
func DetectAnthropicRefusalFromErrorBody(body []byte) (AnthropicRefusalInfo, bool) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return AnthropicRefusalInfo{}, false
	}
	var payload struct {
		Type        string `json:"type"`
		Code        string `json:"code"`
		StopReason  string `json:"stop_reason"`
		Message     string `json:"message"`
		StopDetails struct {
			Type        string `json:"type"`
			Category    string `json:"category"`
			Explanation string `json:"explanation"`
		} `json:"stop_details"`
		Error struct {
			Type        string `json:"type"`
			Code        string `json:"code"`
			StopReason  string `json:"stop_reason"`
			Message     string `json:"message"`
			StopDetails struct {
				Type        string `json:"type"`
				Category    string `json:"category"`
				Explanation string `json:"explanation"`
			} `json:"stop_details"`
			Details struct {
				ErrorCode string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return AnthropicRefusalInfo{}, false
	}

	errType := strings.ToLower(strings.TrimSpace(payload.Error.Type))
	if errType == "" {
		errType = strings.ToLower(strings.TrimSpace(payload.Type))
	}
	errCode := strings.ToLower(strings.TrimSpace(payload.Error.Code))
	if errCode == "" {
		errCode = strings.ToLower(strings.TrimSpace(payload.Code))
	}
	if errCode == "" {
		errCode = strings.ToLower(strings.TrimSpace(payload.Error.Details.ErrorCode))
	}
	errMsg := strings.TrimSpace(payload.Error.Message)
	if errMsg == "" {
		errMsg = strings.TrimSpace(payload.Message)
	}
	errMsgLower := strings.ToLower(errMsg)

	// 1. Intermediary local circuit-breaker error (e.g. yfAPI local refusal lock).
	switch errCode {
	case "claude_refusal_circuit_open", "refusal_session_blocked", "anthropic_refusal_blocked", "session_blocked_by_refusal_policy":
		return AnthropicRefusalInfo{
			Category:            "refusal",
			Explanation:         errMsg,
			Source:              "error_body",
			IsIntermediaryBlock: true,
		}, true
	}
	switch errType {
	case "refusal_session_blocked", "anthropic_refusal_blocked", "session_blocked_by_refusal_policy":
		return AnthropicRefusalInfo{
			Category:            "refusal",
			Explanation:         errMsg,
			Source:              "error_body",
			IsIntermediaryBlock: true,
		}, true
	}

	// 2. Genuine upstream Anthropic refusal wrapped in an error JSON.
	isStopReasonRefusal := strings.TrimSpace(payload.StopReason) == "refusal" ||
		strings.TrimSpace(payload.Error.StopReason) == "refusal" ||
		errType == "refusal" ||
		errCode == "refusal"
	categoryFromMessage, hasPrefix := strings.CutPrefix(errMsgLower, "claude refusal (")
	categoryFromMessage, hasSuffix := strings.CutSuffix(categoryFromMessage, ")")
	isAnchoredClaudeRefusal := hasPrefix && hasSuffix && isHighRiskRefusalCategory(categoryFromMessage)

	if !isStopReasonRefusal && !isAnchoredClaudeRefusal {
		return AnthropicRefusalInfo{}, false
	}

	category := payload.Error.StopDetails.Category
	if category == "" {
		category = payload.StopDetails.Category
	}
	if category == "" && isAnchoredClaudeRefusal {
		if end := strings.IndexByte(errMsgLower, ')'); end > len("claude refusal (") {
			category = errMsgLower[len("claude refusal ("):end]
		}
	}
	explanation := payload.Error.StopDetails.Explanation
	if explanation == "" {
		explanation = payload.StopDetails.Explanation
	}
	if explanation == "" {
		explanation = errMsg
	}

	return AnthropicRefusalInfo{
		Category:    normalizeRefusalCategory(category),
		Explanation: strings.TrimSpace(explanation),
		Source:      "error_body",
	}, true
}

func buildAnthropicRefusalSafeExcerpt(body []byte, category, explanation string) string {
	var parts []string
	if category != "" {
		parts = append(parts, "refusal_category="+normalizeRefusalCategory(category))
	}
	if exp := strings.TrimSpace(redactContentModerationSecrets(explanation)); exp != "" {
		parts = append(parts, "explanation="+trimRunes(exp, 200))
	}
	if len(body) > 0 && moderationSourceAdmitted(body) && gjson.ValidBytes(body) {
		collector := moderationTextCollector{partLimit: maxKeywordScanBudgetBytes}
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
	} else if len(body) > 0 {
		parts = append(parts, "body=[已截断]")
	}
	return trimRunes(redactContentModerationSecrets(strings.Join(parts, " | ")), maxModerationExcerptRunes*4)
}

// BindCompatRefusalPreflight installs the authenticated request identity. Only the
// adapter resolving a Claude upstream invokes it, using its converted history.
func BindCompatRefusalPreflight(c *gin.Context, check func([]byte) *AnthropicRefusalDecision) {
	c.Set("sub2api.claude_preflight", check)
}

func compatRefusalDecision(c *gin.Context, body []byte) *AnthropicRefusalDecision {
	if c == nil {
		return nil
	}
	v, bound := c.Get("sub2api.claude_preflight")
	if !bound {
		return nil
	}
	check, ok := v.(func([]byte) *AnthropicRefusalDecision)
	if !ok || check == nil {
		// A broken binding must not silently bypass a required preflight.
		return &AnthropicRefusalDecision{
			Blocked: true, StatusCode: http.StatusInternalServerError,
			ErrorCode: "api_error", Message: "Request preflight unavailable",
		}
	}
	return check(body)
}

func checkNativeClaudePreflight(c *gin.Context, body []byte) error {
	if d := compatRefusalDecision(c, body); d != nil && d.Blocked {
		c.JSON(d.StatusCode, gin.H{"type": "error", "error": gin.H{"type": d.ErrorCode, "message": d.Message}})
		return &AnthropicRefusalForwardedError{StatusCode: d.StatusCode, Category: d.Category}
	}
	return nil
}
