package service

import (
	"encoding/json"
	"regexp"
	"strings"
)

var contentModerationSecretPatterns = []*regexp.Regexp{
	// Full HTTP/HTTPS URLs.
	regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>，。；、]+`),
	// Full Authorization / Proxy-Authorization / Cookie / Set-Cookie headers or lines (including spaces/semicolons until newline or quote).
	regexp.MustCompile(`(?i)\b((?:proxy[-_]?)?authorization\s*[:=]\s*)(?:(?:bearer|basic|token|digest)\s+)?[^\r\n"',;]+`),
	regexp.MustCompile(`(?i)\b((?:set[-_]?)?cookie\s*[:=]\s*)[^\r\n"']+`),
	// Bearer / Basic tokens anywhere.
	regexp.MustCompile(`(?i)\b((?:Bearer|Basic)\s+)[A-Za-z0-9._~+/=-]+`),
	// Other sensitive key=value or JSON-style key:value pairs (including values with spaces when quoted, or unquoted tokens).
	regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])((?:x[-_]?api[-_]?key|x[-_]?auth[-_]?token|anthropic[-_]?api[-_]?key|openai[-_]?api[-_]?key|api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|session|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key|credential)\s*["']?\s*[:=]\s*)(?:"[^"\r\n]{1,256}"|'[^'\r\n]{1,256}'|[^\s"',;，。；、]+)`),
	// JWTs.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
	// Prefixed API keys / secrets.
	regexp.MustCompile(`(?i)\b(?:sk-ant-[A-Za-z0-9._~+/=-]{6,}|sk-proj-[A-Za-z0-9._~+/=-]{6,}|(?:sk|sess|rk|pk|ak|api|key|token|secret)[_-][A-Za-z0-9._~+/=-]{8,})\b`),
	// Long hex, base64url, base64, and UUIDs.
	regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`),
	regexp.MustCompile(`\b[A-Za-z0-9_-]{48,}\b`),
	regexp.MustCompile(`\b[A-Za-z0-9+/]{48,}={0,2}\b`),
	regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`),
}

var sensitiveJSONKeyPattern = regexp.MustCompile(`(?i)^(?:x[-_]?api[-_]?key|x[-_]?auth[-_]?token|anthropic[-_]?api[-_]?key|openai[-_]?api[-_]?key|api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|cookie|set[-_]?cookie|authorization|proxy[-_]?authorization|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key|credential|credentials|auth_token)$`)

var completeSecretField = regexp.MustCompile(`(?im)\b((?:proxy[-_]?)?authorization|(?:set[-_]?)?cookie|password|passwd|pwd)\s*[:=][^\r\n]*`)

const maxRedactJSONBytes = 512 * 1024

func redactContentModerationSecrets(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if len(text) > maxRedactJSONBytes {
		return "[已截断]"
	}
	// If the text is valid JSON (object or array), recursively redact sensitive keys first.
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		if !moderationSourceWithinLimits([]byte(text), maxRedactJSONBytes, 65536, 48) {
			return "[已截断]"
		}
		var parsed any
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			redacted := redactJSONRecursive(parsed, 0)
			if encoded, err := json.Marshal(redacted); err == nil {
				text = string(encoded)
			}
		}
	}
	return redactContentModerationSecretsPlain(text)
}

func redactJSONRecursive(v any, depth int) any {
	if depth > 16 {
		return "[已截断]"
	}
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, child := range val {
			if sensitiveJSONKeyPattern.MatchString(strings.TrimSpace(k)) {
				out[k] = "[已脱敏]"
				continue
			}
			out[k] = redactJSONRecursive(child, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, child := range val {
			out[i] = redactJSONRecursive(child, depth+1)
		}
		return out
	case string:
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			if depth >= 16 || !moderationSourceWithinLimits([]byte(trimmed), 65536, 65536, 48) {
				return "[已截断]"
			}
			var nested any
			if err := json.Unmarshal([]byte(trimmed), &nested); err == nil {
				redactedNested := redactJSONRecursive(nested, depth+1)
				if encoded, err := json.Marshal(redactedNested); err == nil {
					return redactContentModerationSecretsPlain(string(encoded))
				}
			}
		}
		return redactContentModerationSecretsPlain(val)
	default:
		return val
	}
}

func redactContentModerationSecretsPlain(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	out := completeSecretField.ReplaceAllString(text, `${1}[已脱敏]`)
	for idx, pattern := range contentModerationSecretPatterns {
		switch idx {
		case 1, 2, 3:
			out = pattern.ReplaceAllString(out, `${1}[已脱敏]`)
		case 4:
			out = pattern.ReplaceAllStringFunc(out, func(m string) string {
				sub := pattern.FindStringSubmatch(m)
				if len(sub) >= 2 {
					lead := ""
					if len(m) > 0 && (m[0] == '"' || m[0] == '\'' || m[0] == ' ' || m[0] == ',' || m[0] == '{') {
						lead = m[:1]
					}
					return lead + sub[1] + "[已脱敏]"
				}
				return "[已脱敏]"
			})
		default:
			out = pattern.ReplaceAllString(out, `[已脱敏]`)
		}
	}
	return out
}
