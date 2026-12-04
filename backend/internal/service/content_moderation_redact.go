package service

import (
	"encoding/json"
	"regexp"
	"strings"
)

var contentModerationSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>，。；、]+`),
	regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])((?:x[-_]?api[-_]?key|x[-_]?auth[-_]?token|anthropic[-_]?api[-_]?key|openai[-_]?api[-_]?key|api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|session|cookie|set[_-]?cookie|authorization|bearer|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key|credential)\s*["']?\s*[:=]\s*)(["']?)[^"'\s,;，。；、]{4,}`),
	regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
	regexp.MustCompile(`(?i)\b(?:sk-ant-[A-Za-z0-9._~+/=-]{6,}|sk-proj-[A-Za-z0-9._~+/=-]{6,}|(?:sk|sess|rk|pk|ak|api|key|token|secret)[_-][A-Za-z0-9._~+/=-]{8,})\b`),
	regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`),
	regexp.MustCompile(`\b[A-Za-z0-9_-]{48,}\b`),
	regexp.MustCompile(`\b[A-Za-z0-9+/]{48,}={0,2}\b`),
	regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`),
}

var sensitiveJSONKeyPattern = regexp.MustCompile(`(?i)^(?:x[-_]?api[-_]?key|x[-_]?auth[-_]?token|anthropic[-_]?api[-_]?key|openai[-_]?api[-_]?key|api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|cookie|set[_-]?cookie|authorization|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key|credential|credentials|auth_token)$`)

func redactContentModerationSecrets(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	// If the text is valid JSON (object or array), recursively redact sensitive keys first.
	if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Valid([]byte(text)) {
		var parsed any
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			redacted := redactJSONRecursive(parsed, 0)
			if encoded, err := json.Marshal(redacted); err == nil {
				text = string(encoded)
			}
		}
	}
	out := text
	for idx, pattern := range contentModerationSecretPatterns {
		switch idx {
		case 1:
			out = pattern.ReplaceAllStringFunc(out, func(m string) string {
				sub := pattern.FindStringSubmatch(m)
				if len(sub) >= 3 {
					lead := ""
					if len(m) > 0 && (m[0] == '"' || m[0] == '\'' || m[0] == ' ' || m[0] == ',' || m[0] == '{') {
						lead = m[:1]
					}
					return lead + sub[1] + sub[2] + "[已脱敏]"
				}
				return "[已脱敏]"
			})
		case 2:
			out = pattern.ReplaceAllString(out, `${1}[已脱敏]`)
		default:
			out = pattern.ReplaceAllString(out, `[已脱敏]`)
		}
	}
	return out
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
	out := text
	for idx, pattern := range contentModerationSecretPatterns {
		switch idx {
		case 1:
			out = pattern.ReplaceAllStringFunc(out, func(m string) string {
				sub := pattern.FindStringSubmatch(m)
				if len(sub) >= 3 {
					lead := ""
					if len(m) > 0 && (m[0] == '"' || m[0] == '\'' || m[0] == ' ' || m[0] == ',' || m[0] == '{') {
						lead = m[:1]
					}
					return lead + sub[1] + sub[2] + "[已脱敏]"
				}
				return "[已脱敏]"
			})
		case 2:
			out = pattern.ReplaceAllString(out, `${1}[已脱敏]`)
		default:
			out = pattern.ReplaceAllString(out, `[已脱敏]`)
		}
	}
	return out
}
