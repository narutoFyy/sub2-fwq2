package service

import "strings"

// Bound the source before handing any subtree to gjson. Count structural tokens
// outside strings without allocating a token or recursing on untrusted input.
func moderationSourceAdmitted(body []byte) bool {
	const maxSourceBytes = 4 << 20
	if len(body) > maxSourceBytes {
		return false
	}
	depth, nodes := 0, 0
	quoted := false
	for i := 0; i < len(body); i++ {
		ch := body[i]
		if quoted {
			switch ch {
			case '\\':
				i++
			case '"':
				quoted = false
			}
			continue
		}
		switch ch {
		case '"':
			quoted = true
			nodes++
		case '{', '[':
			depth++
			nodes++
		case '}', ']':
			depth--
		case ',', ':':
			nodes++
		}
		if nodes > 65536 || depth > 48 {
			return false
		}
	}
	return true
}

// Keep a bounded first window and a rolling last window while selecting user
// turns. The final assembler chooses exact UTF-8 boundaries for its budget.
type moderationTurnWindow struct {
	head, tail                  []string
	headBytes, tailBytes, limit int
	overflow                    bool
}

func (w *moderationTurnWindow) add(text string) {
	if w.limit == 0 {
		w.limit = maxKeywordScanBudgetBytes
	}
	if text == "" {
		return
	}
	if !w.overflow && w.headBytes+len(text)+1 <= w.limit {
		w.head = append(w.head, text)
		w.headBytes += len(text) + 1
		return
	}
	if !w.overflow {
		w.overflow = true
		w.tail = append(w.tail, w.head...)
		w.tailBytes = w.headBytes
		if n := w.limit - w.headBytes; n > 0 {
			w.head = append(w.head, truncateUTF8ByBytes(text, n))
		}
	}
	text = tailUTF8ByBytes(text, w.limit)
	w.tail = append(w.tail, text)
	w.tailBytes += len(text) + 1
	for len(w.tail) > 1 && w.tailBytes-(len(w.tail[0])+1) >= w.limit {
		w.tailBytes -= len(w.tail[0]) + 1
		w.tail[0] = ""
		w.tail = w.tail[1:]
	}
}
func (w *moderationTurnWindow) values() []string {
	if w.overflow {
		return append(w.head, w.tail...)
	}
	return w.head
}

func boundedModerationPart(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return strings.Join([]string{truncateUTF8ByBytes(text, limit/2), tailUTF8ByBytes(text, limit/2)}, " ")
}
