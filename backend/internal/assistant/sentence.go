package assistant

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// A period ending a numeric fragment might be part of a split decimal. Keep
// it until the next frame. Never release a partial word from a domain name.
func sentenceEnd(s string, final bool) int {
	for pos, ch := range s {
		end := pos + utf8.RuneLen(ch)
		switch ch {
		case '。', '！', '？', '!', '?':
			return end
		case '.':
			if pos == 0 {
				continue
			}
			before := strings.ToLower(s[:end])
			word := before[strings.LastIndexAny(before, " \t\n(")+1:]
			switch word {
			case "mr.", "mrs.", "ms.", "dr.", "prof.", "vs.", "etc.", "e.g.", "i.e.", "u.s.", "no.", "fig.":
				continue
			}
			prev, _ := utf8.DecodeLastRuneInString(s[:pos])
			if end == len(s) && !final && (unicode.IsDigit(prev) || len(word) == 2) {
				continue
			}
			if end < len(s) {
				next, _ := utf8.DecodeRuneInString(s[end:])
				if unicode.IsDigit(prev) && unicode.IsDigit(next) || unicode.IsLetter(next) && next < 128 {
					continue
				}
			}
			return end
		}
	}
	if final {
		return len(s)
	}
	return 0
}
