package assistant

import (
	"net/netip"
	"regexp"
	"strings"
	"unicode"
)

// Redact explicit secrets before classifying ambiguous, unlabelled tokens.
// Keep these rules in sync with frontend privacy.ts via testdata/privacy.json.
var redactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile("(?is)-{2,}BEGIN [A-Z0-9 ]*PRIVATE KEY.*?(?:-{2,}END [A-Z0-9 ]*PRIVATE KEY-{2,}|$)"), "[已脱敏私钥]"},
	{regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|www\.)[^\s，。！？；<>\x60"']+`), "[已脱敏链接]"},
	{regexp.MustCompile(`(?i)(?:bearer[\s:=]+|sk-|AIza|gh[po]_|xox[a-z]*-|(?:api[_ -]?key|token|access[_-]?token|refresh[_-]?token|password|secret|authorization|cookie|密钥|密码|私钥)["'\s]*[:=：]["'\s\x60]*(?:bearer\s+)?)[a-z0-9_./+~%:=@!$#&*?-]+`), "[已脱敏密钥]"},
	{regexp.MustCompile(`(?i)(?:兑换码?|充值码|礼品码|redeem(?:ption)?\s+code|voucher)\s*(?:是|为|is\b)?[\s"'\x60：:=]*[a-z0-9_-]{6,}|redeem[\s"'\x60：:=]+[a-z_-]*[0-9][a-z0-9_-]*`), "[已脱敏兑换码]"},
	// ! and ? terminate streamed sentences. Never consume an earlier sentence.
	{regexp.MustCompile(`(?i)[a-z0-9.#$%&'*+/=^_{|}~-]+@[a-z0-9.-]+`), "[已脱敏邮箱]"},
	{regexp.MustCompile(`(?i)(?:[a-z0-9_-]{8,}\.){2}[a-z0-9_-]+|[a-z0-9+/]{22,}={1,2}`), "[已脱敏凭据]"},
}

var (
	ipCandidate     = regexp.MustCompile(`(?i)(?:[a-f0-9]{0,4}:){2,}(?:(?:[0-9]{1,3}\.){3}[0-9]{1,3}|[a-f0-9]{0,4})|(?:[0-9]{1,3}\.){3}[0-9]{1,3}`)
	base64Candidate = regexp.MustCompile(`[a-zA-Z0-9+/]{24,}`)
	tokenCandidate  = regexp.MustCompile(`[A-Za-z0-9_+-]{14,}`)
	modelToken      = regexp.MustCompile(`(?i)^(?:claude|gemini|gpt|deepseek|qwen|minimax|o[134])(?:[-_][a-z0-9]{1,15})+$`)
	groupedCode     = regexp.MustCompile(`(?i)^(?:[a-z0-9]{4,}-){2,}[a-z0-9]{4,}$`)
	technicalName   = regexp.MustCompile(`(?i)^[a-z]+(?:_(?:[a-z]+|v?[0-9]{1,3}))+$`)
	hexToken        = regexp.MustCompile(`(?i)^[a-f0-9]{24,}$`)
)

func identifierByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func redactIPs(text string) string {
	var out strings.Builder
	start := 0
	for _, span := range ipCandidate.FindAllStringIndex(text, -1) {
		lo, hi := span[0], span[1]
		// An adjacent label can leave its final hex characters or a colon
		// inside the match (e.g. "ip:2001:db8::1" or "source:fe80::1").
		candidate := text[lo:hi]
		colon := strings.IndexByte(candidate, ':')
		leadingLabel := colon == 0 && (!strings.HasPrefix(candidate, "::") || strings.HasPrefix(candidate, ":::"))
		if leadingLabel || (colon >= 0 && lo > 0 && identifierByte(text[lo-1])) {
			lo += colon + 1
		}
		// A valid compressed address can be a substring of std::vector.
		if strings.Contains(text[lo:hi], "::") && (lo > 0 && identifierByte(text[lo-1]) || hi < len(text) && identifierByte(text[hi])) {
			continue
		}
		if _, err := netip.ParseAddr(text[lo:hi]); err != nil {
			continue
		}
		_, _ = out.WriteString(text[start:lo])
		_, _ = out.WriteString("[已脱敏IP]")
		start = hi
	}
	if start == 0 {
		return text
	}
	_, _ = out.WriteString(text[start:])
	return out.String()
}

func tokenClasses(token string) (digit, upper, lower bool) {
	for _, c := range token {
		digit = digit || c >= '0' && c <= '9'
		upper = upper || c >= 'A' && c <= 'Z'
		lower = lower || c >= 'a' && c <= 'z'
	}
	return digit, upper, lower
}

func redactToken(token string) string {
	digit, upper, lower := tokenClasses(token)
	if modelToken.MatchString(token) || (!upper || !lower) && technicalName.MatchString(token) {
		return token
	}
	if digit && groupedCode.MatchString(token) {
		return "[已脱敏兑换码]"
	}
	// Ordinary snake_case errors and environment variables are not secrets.
	// A mixed-case token with digits may be short, as in older shop keys.
	if hexToken.MatchString(token) || len(token) >= 16 && digit && (upper && lower || !strings.ContainsAny(token, "_-")) ||
		len(token) >= 24 && (digit || upper && lower) {
		return "[已脱敏凭据]"
	}
	return token
}

func Redact(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	for _, rule := range redactions {
		s = rule.pattern.ReplaceAllString(s, rule.replacement)
	}
	// Slashes are not bare-token characters. Handle unpadded, mixed
	// base64 separately so ordinary API paths stay readable.
	s = base64Candidate.ReplaceAllStringFunc(s, func(value string) string {
		digit, upper, lower := tokenClasses(value)
		if strings.Contains(value, "/") && upper && lower && (digit || strings.Contains(value, "+")) {
			return "[已脱敏凭据]"
		}
		return value
	})
	return strings.TrimSpace(tokenCandidate.ReplaceAllStringFunc(redactIPs(s), redactToken))
}

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func cleanHistory(history []Message) ([]Message, error) {
	if len(history) > 8 || len(history)%2 != 0 {
		return nil, ErrInvalid
	}
	clean := make([]Message, 0, len(history))
	for i, msg := range history {
		if msg.Role != [2]string{"user", "assistant"}[i%2] {
			return nil, ErrInvalid
		}
		text := []rune(Redact(msg.Text))
		if len(text) == 0 {
			return nil, ErrInvalid
		}
		msg.Text = string(text[:min(len(text), 144)])
		clean = append(clean, msg)
	}
	return clean, nil
}
