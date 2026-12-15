package assistant

import (
	"regexp"
	"slices"
	"strings"
)

// Keep contractions together so that the suffix of "what's" can never be
// interpreted as an ID. Match only complete IDs, including their version.
var (
	quoteWord     = regexp.MustCompile(`[a-z0-9]+(?:[-_./:+'’][a-z0-9]+)*`)
	structuredID  = regexp.MustCompile(`^[a-z][a-z0-9._:+/-]*[0-9]`)
	quotePrefix   = regexp.MustCompile(`(?:\b(?:prices?|costs?|pricing|quotes?|rates?)\s+(?:of|for)|\bcheaper than|型号|模型|报价|询价)\s*[:：]?\s*$`)
	quoteSuffix   = regexp.MustCompile(`^\s*(?:的\s*)?(?:这个|这款|该)?(?:模型|型号)?\s*(?:价格|定价|报价|单价|比价|多少钱|价钱|哪个(?:分组|组|渠道).{0,8}(?:便宜|划算|低|贵))`)
	quoteEnd      = regexp.MustCompile(`^\s*(?:$|[,.!?;，。！？；、]|(?:across|in|on|for|per|by)\s+|(?:和|与|跟|及|以及|对比))`)
	quoteJoin     = regexp.MustCompile(`^\s*(?:和|与|跟|及|以及|对比|、|,|，|and|or|vs\.?|versus|with)\s*$`)
	comparePrefix = regexp.MustCompile(`\b(?:compare|between|comparing)\s*$`)
	genericObject = regexp.MustCompile(`^(?:models?|groups?|providers?|prices?|pricing|costs?|rates?|tokens?|coding|programming|input|output|api)$`)
)

// QuoteTargets merges visible catalog hits with explicit missing objects.
// Bare words are candidates only in a pricing slot or an anchored list.
// Vocabulary elsewhere in the sentence never creates a missing-price row.
func QuoteTargets(text string, visible map[string]bool) []string {
	text = strings.ToLower(text)
	spans := quoteWord.FindAllStringIndex(text, -1)
	// Treat connectors as the gap between two object spans, including
	// English words such as "and" that the tokenizer would otherwise keep.
	spans = slices.DeleteFunc(spans, func(span []int) bool {
		word := text[span[0]:span[1]]
		return !visible[word] && quoteJoin.MatchString(word)
	})
	selected := make([]bool, len(spans))
	candidates := make([]bool, len(spans))
	for i, span := range spans {
		word := text[span[0]:span[1]]
		if !CatalogID(word) {
			continue
		}
		if visible[word] {
			selected[i] = true
			candidates[i] = true
			continue
		}
		if word[0] < 'a' || word[0] > 'z' || genericObject.MatchString(word) {
			continue
		}
		candidates[i] = true
		before, after := text[:span[0]], text[span[1]:]
		selected[i] = structuredID.MatchString(word) || quoteSuffix.MatchString(after) ||
			(quotePrefix.MatchString(before) && quoteEnd.MatchString(after))
	}
	// Propagate only within an actual list. A generic "compare prices across
	// groups" has no model slot. "foo and o3-mini" includes both IDs.
	ids := []string{}
	for i := 0; i < len(spans); {
		if !candidates[i] {
			i++
			continue
		}
		j := i + 1
		for j < len(spans) && candidates[j] && quoteJoin.MatchString(text[spans[j-1][1]:spans[j][0]]) {
			j++
		}
		explicitList := j > i+1 && (comparePrefix.MatchString(text[:spans[i][0]]) || quotePrefix.MatchString(text[:spans[i][0]])) && quoteEnd.MatchString(text[spans[j-1][1]:])
		if explicitList || slices.Contains(selected[i:j], true) {
			for _, span := range spans[i:j] {
				word := text[span[0]:span[1]]
				if !slices.Contains(ids, word) {
					ids = append(ids, word)
				}
			}
		}
		i = j
	}
	return ids
}
