package service

import (
	"strings"
	"unicode"
)

const (
	compactKeywordMinCJKRunes    = 4
	compactKeywordMinNonCJKRunes = 10
)

type contentModerationKeywordMatcher struct {
	exact    *acKeywordAutomaton
	compact  *acKeywordAutomaton
	keywords []string
}

type acKeywordPattern struct {
	pattern      string
	keywordIndex int32
}

type acKeywordAutomaton struct {
	nodes           []contentModerationKeywordNode
	edges           []contentModerationKeywordEdge
	rootTransitions [256]int32
}

type contentModerationKeywordNode struct {
	failure     int32
	bestKeyword int32
	edgeStart   uint32
	edgeCount   uint16
}

type contentModerationKeywordEdge struct {
	target int32
	label  byte
}

type contentModerationKeywordBuildEdge struct {
	target      int32
	nextSibling int32
	label       byte
}

// normalizeModerationKeywordText strips invisible format runes, zero-width
// joiners/fillers, variation selectors, folds fullwidth ASCII and ideographic
// space, collapses whitespace, and lowercases ASCII/Unicode.
func normalizeModerationKeywordText(text string) string {
	return normalizeModerationWhitespace(text, false)
}

// The rule matcher needs line boundaries for same-clause negation; keyword
// matching still treats every whitespace sequence as a single space.
func normalizeModerationWhitespace(text string, keepLines bool) string {
	if text == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(text))
	var separator byte
	for _, r := range text {
		if isInvisibleModerationRune(r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if unicode.IsSpace(r) {
			if keepLines && (r == '\r' || r == '\n') {
				separator = '\n'
			} else if separator == 0 {
				separator = ' '
			}
			continue
		}
		if separator != 0 && b.Len() > 0 {
			_ = b.WriteByte(separator)
		}
		separator = 0
		_, _ = b.WriteRune(r)
	}
	return strings.ToLower(strings.TrimSpace(b.String()))
}

func isInvisibleModerationRune(r rune) bool {
	if unicode.Is(unicode.Cf, r) {
		return true
	}
	switch r {
	case '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060', '\u00ad',
		'\u034f', '\u180e', '\u115f', '\u1160', '\u3164', '\uffa0':
		return true
	}
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
}

// compactModerationKeywordText removes whitespace, punctuation, and symbols from
// normalized text to catch space/hyphen-split keyword obfuscations.
func compactModerationKeywordText(normalized string) string {
	if normalized == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(normalized))
	for _, r := range normalized {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		_, _ = b.WriteRune(r)
	}
	return b.String()
}

func keywordEligibleForCompactMatch(compact string) bool {
	if compact == "" {
		return false
	}
	runeCount := 0
	hasCJK := false
	for _, r := range compact {
		runeCount++
		if unicode.Is(unicode.Han, r) {
			hasCJK = true
		}
	}
	if hasCJK {
		return runeCount >= compactKeywordMinCJKRunes
	}
	return runeCount >= compactKeywordMinNonCJKRunes
}

func newContentModerationKeywordMatcher(keywords []string) *contentModerationKeywordMatcher {
	if len(keywords) == 0 {
		return nil
	}

	originalKeywords := append([]string(nil), keywords...)
	exactPatterns := make([]acKeywordPattern, 0, len(keywords))
	compactPatterns := make([]acKeywordPattern, 0, len(keywords))

	for keywordIndex, keyword := range keywords {
		norm := normalizeModerationKeywordText(keyword)
		if norm == "" {
			continue
		}
		exactPatterns = append(exactPatterns, acKeywordPattern{
			pattern:      norm,
			keywordIndex: int32(keywordIndex),
		})
		compact := compactModerationKeywordText(norm)
		if keywordEligibleForCompactMatch(compact) {
			compactPatterns = append(compactPatterns, acKeywordPattern{
				pattern:      compact,
				keywordIndex: int32(keywordIndex),
			})
		}
	}

	exact := buildACKeywordAutomaton(exactPatterns)
	compact := buildACKeywordAutomaton(compactPatterns)
	if exact == nil && compact == nil {
		return nil
	}
	return &contentModerationKeywordMatcher{
		exact:    exact,
		compact:  compact,
		keywords: originalKeywords,
	}
}

func buildACKeywordAutomaton(patterns []acKeywordPattern) *acKeywordAutomaton {
	if len(patterns) == 0 {
		return nil
	}

	buildNodes := []contentModerationKeywordNode{newContentModerationKeywordNode()}
	buildEdges := make([]contentModerationKeywordBuildEdge, 0)

	for _, item := range patterns {
		if item.pattern == "" {
			continue
		}
		state := int32(0)
		for _, label := range []byte(item.pattern) {
			next := contentModerationKeywordBuildTransition(buildNodes, buildEdges, state, label)
			if next < 0 {
				next = int32(len(buildNodes))
				buildNodes = append(buildNodes, newContentModerationKeywordNode())
				buildEdges = append(buildEdges, contentModerationKeywordBuildEdge{
					target:      next,
					nextSibling: contentModerationKeywordBuildFirstEdge(buildNodes[state]),
					label:       label,
				})
				buildNodes[state].edgeStart = uint32(len(buildEdges))
			}
			state = next
		}
		buildNodes[state].bestKeyword = minKeywordIndex(buildNodes[state].bestKeyword, item.keywordIndex)
	}

	if len(buildNodes) == 1 {
		return nil
	}

	queue := make([]int32, 0, len(buildNodes)-1)
	var rootTransitions [256]int32
	for edgeIndex := contentModerationKeywordBuildFirstEdge(buildNodes[0]); edgeIndex >= 0; edgeIndex = buildEdges[edgeIndex].nextSibling {
		edge := buildEdges[edgeIndex]
		rootTransitions[edge.label] = edge.target
		queue = append(queue, edge.target)
	}

	for queueIndex := 0; queueIndex < len(queue); queueIndex++ {
		state := queue[queueIndex]
		for edgeIndex := contentModerationKeywordBuildFirstEdge(buildNodes[state]); edgeIndex >= 0; edgeIndex = buildEdges[edgeIndex].nextSibling {
			edge := buildEdges[edgeIndex]
			failure := buildNodes[state].failure
			fallback := contentModerationKeywordBuildTransition(buildNodes, buildEdges, failure, edge.label)
			for fallback < 0 && failure != 0 {
				failure = buildNodes[failure].failure
				fallback = contentModerationKeywordBuildTransition(buildNodes, buildEdges, failure, edge.label)
			}
			if fallback >= 0 {
				buildNodes[edge.target].failure = fallback
			}
			buildNodes[edge.target].bestKeyword = minKeywordIndex(
				buildNodes[edge.target].bestKeyword,
				buildNodes[buildNodes[edge.target].failure].bestKeyword,
			)
			queue = append(queue, edge.target)
		}
	}

	edges := make([]contentModerationKeywordEdge, 0, len(buildEdges))
	var outgoing [256]contentModerationKeywordEdge
	for nodeIndex := range buildNodes {
		count := 0
		for edgeIndex := contentModerationKeywordBuildFirstEdge(buildNodes[nodeIndex]); edgeIndex >= 0; edgeIndex = buildEdges[edgeIndex].nextSibling {
			edge := buildEdges[edgeIndex]
			outgoing[count] = contentModerationKeywordEdge{target: edge.target, label: edge.label}
			count++
		}
		for index := 1; index < count; index++ {
			current := outgoing[index]
			insertAt := index
			for insertAt > 0 && current.label < outgoing[insertAt-1].label {
				outgoing[insertAt] = outgoing[insertAt-1]
				insertAt--
			}
			outgoing[insertAt] = current
		}
		buildNodes[nodeIndex].edgeStart = uint32(len(edges))
		buildNodes[nodeIndex].edgeCount = uint16(count)
		edges = append(edges, outgoing[:count]...)
	}

	return &acKeywordAutomaton{
		nodes:           buildNodes,
		edges:           edges,
		rootTransitions: rootTransitions,
	}
}

func newContentModerationKeywordNode() contentModerationKeywordNode {
	return contentModerationKeywordNode{bestKeyword: -1}
}

func contentModerationKeywordBuildFirstEdge(node contentModerationKeywordNode) int32 {
	if node.edgeStart == 0 {
		return -1
	}
	return int32(node.edgeStart - 1)
}

func contentModerationKeywordBuildTransition(
	nodes []contentModerationKeywordNode,
	edges []contentModerationKeywordBuildEdge,
	state int32,
	label byte,
) int32 {
	if state < 0 || int(state) >= len(nodes) {
		return -1
	}
	for edgeIndex := contentModerationKeywordBuildFirstEdge(nodes[state]); edgeIndex >= 0; edgeIndex = edges[edgeIndex].nextSibling {
		if edges[edgeIndex].label == label {
			return edges[edgeIndex].target
		}
	}
	return -1
}

func minKeywordIndex(left, right int32) int32 {
	if left < 0 {
		return right
	}
	if right < 0 || left < right {
		return left
	}
	return right
}

func (m *contentModerationKeywordMatcher) Match(text string) (string, bool) {
	if m == nil || text == "" || len(m.keywords) == 0 {
		return "", false
	}
	norm := normalizeModerationKeywordText(text)
	if norm == "" {
		return "", false
	}
	bestKeyword := int32(-1)
	if m.exact != nil {
		bestKeyword = m.exact.matchIndex(norm)
	}
	if bestKeyword != 0 && m.compact != nil {
		if compact := compactModerationKeywordText(norm); compact != "" {
			bestKeyword = minKeywordIndex(bestKeyword, m.compact.matchIndex(compact))
		}
	}
	if bestKeyword < 0 || int(bestKeyword) >= len(m.keywords) {
		return "", false
	}
	return m.keywords[bestKeyword], true
}

func (a *acKeywordAutomaton) matchIndex(input string) int32 {
	if a == nil || input == "" || len(a.nodes) == 0 {
		return -1
	}
	state := int32(0)
	bestKeyword := int32(-1)
	for index := 0; index < len(input); index++ {
		label := input[index]
		for {
			next := a.next(state, label)
			if next != 0 {
				state = next
				break
			}
			if state == 0 {
				break
			}
			state = a.nodes[state].failure
		}
		bestKeyword = minKeywordIndex(bestKeyword, a.nodes[state].bestKeyword)
		if bestKeyword == 0 {
			return 0
		}
	}
	return bestKeyword
}

func (a *acKeywordAutomaton) next(state int32, label byte) int32 {
	if state == 0 {
		return a.rootTransitions[label]
	}
	if state < 0 || int(state) >= len(a.nodes) {
		return 0
	}
	node := a.nodes[state]
	left := int(node.edgeStart)
	right := left + int(node.edgeCount)
	for left < right {
		middle := left + (right-left)/2
		edge := a.edges[middle]
		if edge.label < label {
			left = middle + 1
			continue
		}
		right = middle
	}
	end := int(node.edgeStart) + int(node.edgeCount)
	if left < end && a.edges[left].label == label {
		return a.edges[left].target
	}
	return 0
}
