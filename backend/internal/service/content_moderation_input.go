package service

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"

	"github.com/tidwall/gjson"
)

const (
	systemReminderOpenTag  = "<system-reminder>"
	systemReminderCloseTag = "</system-reminder>"

	maxKeywordScanBudgetBytes   = 256 * 1024
	maxKeywordSystemBudgetBytes = 64 * 1024
	shortFollowUpMaxRunes       = 15
	shortFollowUpMergedMaxRunes = 3600
)

func ExtractContentModerationText(protocol string, body []byte) string {
	return ExtractContentModerationInput(protocol, body).Text
}

func ExtractContentModerationInput(protocol string, body []byte) ContentModerationInput {
	return extractContentModerationInput(protocol, body, true, true)
}

// extractContentModerationInputForAPI enriches short follow-up user messages
// (<= 15 runes) with the first and recent user turns so multi-turn attacks
// cannot bypass OpenAI moderation with a tiny follow-up like "1" or "继续".
// Agent tool-loop turns where ExtractContentModerationInput returns empty
// continue to be skipped.
func extractContentModerationInputForAPI(protocol string, body []byte) ContentModerationInput {
	_, apiIn, _ := extractContentModerationInputPairForAPI(protocol, body)
	return apiIn
}

func extractContentModerationInputPairForAPI(protocol string, body []byte) (singleTurn ContentModerationInput, apiInput ContentModerationInput, isMultiTurn bool) {
	singleTurn = ExtractContentModerationInput(protocol, body)
	apiInput = singleTurn
	if singleTurn.IsEmpty() {
		return singleTurn, apiInput, false
	}
	if len([]rune(singleTurn.Text)) > shortFollowUpMaxRunes {
		return singleTurn, apiInput, false
	}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return singleTurn, apiInput, false
	}
	collector := moderationTextCollector{filterReminders: true}
	var userTurns []string
	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		userTurns = collector.collectAllAnthropicUserTurns(gjson.GetBytes(body, "messages"))
	case ContentModerationProtocolOpenAIChat:
		userTurns = collector.collectAllRoleUserTurns(gjson.GetBytes(body, "messages"), "user")
	case ContentModerationProtocolOpenAIResponses:
		userTurns = collector.collectAllResponsesUserTurns(gjson.GetBytes(body, "input"))
	case ContentModerationProtocolGemini:
		userTurns = collector.collectAllGeminiUserTurns(gjson.GetBytes(body, "contents"))
	default:
		return singleTurn, apiInput, false
	}
	if len(userTurns) < 2 {
		return singleTurn, apiInput, false
	}
	merged := mergeBoundedUserTurnsForAPI(userTurns, shortFollowUpMergedMaxRunes)
	if merged == "" {
		return singleTurn, apiInput, false
	}
	apiInput.Text = normalizeContentModerationText(merged)
	apiInput.Normalize()
	return singleTurn, apiInput, true
}

// Keyword checks strip client-harness <system-reminder> blocks so normal IDE/agent
// instructions cannot false-positive on blocked keywords, while keeping full
// untruncated user text outside those tags.
func extractContentModerationKeywordText(protocol string, body []byte) string {
	return extractContentModerationInput(protocol, body, true, false).Text
}

// extractContentModerationBoundedKeywordText scans top-level system (with
// <system-reminder> stripped) and all historical user text blocks within a
// bounded 256 KiB budget, excluding tool_result and assistant/model outputs.
func extractContentModerationBoundedKeywordText(protocol string, body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	if protocol == ContentModerationProtocolTypeSafeSystemOne {
		var parts []string
		moderationTextCollector{}.collectSystemOneInput(body, &parts)
		joined := normalizeContentModerationText(strings.Join(parts, "\n"))
		if len(joined) > maxKeywordScanBudgetBytes {
			return truncateUTF8ByBytes(joined, maxKeywordScanBudgetBytes)
		}
		return joined
	}

	collector := moderationTextCollector{filterReminders: true}
	var systemParts []string
	var userTurns []string

	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		collector.collectAnthropicSystem(gjson.GetBytes(body, "system"), &systemParts)
		collector.collectAnthropicSystemMessages(gjson.GetBytes(body, "messages"), &systemParts)
		userTurns = collector.collectAllAnthropicUserTurns(gjson.GetBytes(body, "messages"))
	case ContentModerationProtocolOpenAIChat:
		collector.collectOpenAISystemMessages(gjson.GetBytes(body, "messages"), &systemParts)
		userTurns = collector.collectAllRoleUserTurns(gjson.GetBytes(body, "messages"), "user")
	case ContentModerationProtocolOpenAIResponses:
		collector.collectContentValue(gjson.GetBytes(body, "instructions"), &systemParts, nil)
		collector.collectResponsesSystemItems(gjson.GetBytes(body, "input"), &systemParts)
		userTurns = collector.collectAllResponsesUserTurns(gjson.GetBytes(body, "input"))
	case ContentModerationProtocolGemini:
		collector.collectGeminiSystemInstruction(gjson.GetBytes(body, "systemInstruction"), &systemParts)
		collector.collectGeminiSystemInstruction(gjson.GetBytes(body, "system_instruction"), &systemParts)
		userTurns = collector.collectAllGeminiUserTurns(gjson.GetBytes(body, "contents"))
	case ContentModerationProtocolOpenAIImages:
		collector.addModerationText(&systemParts, gjson.GetBytes(body, "prompt").String())
	default:
		collector.collectOpenAISystemMessages(gjson.GetBytes(body, "messages"), &systemParts)
		collector.collectContentValue(gjson.GetBytes(body, "instructions"), &systemParts, nil)
		collector.collectGeminiSystemInstruction(gjson.GetBytes(body, "systemInstruction"), &systemParts)
		userTurns = append(userTurns, collector.collectAllResponsesUserTurns(gjson.GetBytes(body, "input"))...)
		userTurns = append(userTurns, collector.collectAllRoleUserTurns(gjson.GetBytes(body, "messages"), "user")...)
		userTurns = append(userTurns, collector.collectAllGeminiUserTurns(gjson.GetBytes(body, "contents"))...)
	}

	return assembleBoundedKeywordText(systemParts, userTurns, maxKeywordScanBudgetBytes, maxKeywordSystemBudgetBytes)
}

type moderationTextCollector struct {
	filterReminders bool
}

func extractContentModerationInput(protocol string, body []byte, filterReminders bool, truncate bool) ContentModerationInput {
	collector := moderationTextCollector{filterReminders: filterReminders}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ContentModerationInput{}
	}
	var parts []string
	var images []string
	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		collector.collectLastAnthropicUserMessage(gjson.GetBytes(body, "messages"), &parts, &images)
	case ContentModerationProtocolOpenAIChat:
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
	case ContentModerationProtocolOpenAIResponses:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
	case ContentModerationProtocolGemini:
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	case ContentModerationProtocolOpenAIImages:
		collector.addModerationText(&parts, gjson.GetBytes(body, "prompt").String())
		collector.collectContentValue(gjson.GetBytes(body, "images"), &parts, &images)
	case ContentModerationProtocolTypeSafeSystemOne:
		// System One carries no client-harness reminder blocks, so a literal
		// <system-reminder> is ordinary user text and must never be skipped.
		moderationTextCollector{}.collectSystemOneInput(body, &parts)
	default:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	}
	out := ContentModerationInput{
		Text:   normalizeContentModerationText(strings.Join(parts, "\n")),
		Images: normalizeModerationImages(images),
	}
	if truncate {
		out.Normalize()
	}
	return out
}

// collectSystemOneInput moderates every client-controlled text of a System One
// request: question IDs, every question field except the validated type,
// unknown top-level extension fields, and the evaluated state. Object keys are
// sent to Jev as part of the JSON, so they are moderated like values.
func (collector moderationTextCollector) collectSystemOneInput(body []byte, parts *[]string) {
	root := gjson.ParseBytes(body)
	questions := root.Get("questions")
	if !questions.IsObject() {
		collector.collectSystemOneText(questions, parts)
	}
	questions.ForEach(func(id, question gjson.Result) bool {
		collector.addModerationText(parts, id.String())
		if !question.IsObject() {
			collector.collectSystemOneText(question, parts)
			return true
		}
		question.ForEach(func(field, value gjson.Result) bool {
			switch field.String() {
			case "type":
				return true
			case "instructions", "criteria":
			default:
				collector.addModerationText(parts, field.String())
			}
			collector.collectSystemOneText(value, parts)
			return true
		})
		return true
	})
	root.ForEach(func(field, value gjson.Result) bool {
		switch field.String() {
		case "model", "stream", "state", "questions":
			return true
		}
		collector.addModerationText(parts, field.String())
		collector.collectSystemOneText(value, parts)
		return true
	})
	collector.collectSystemOneText(root.Get("state"), parts)
}

func (collector moderationTextCollector) collectSystemOneText(value gjson.Result, parts *[]string) {
	switch {
	case !value.Exists():
		return
	case value.Type == gjson.String:
		collector.addModerationText(parts, value.String())
	case value.IsArray():
		value.ForEach(func(_, child gjson.Result) bool {
			collector.collectSystemOneText(child, parts)
			return true
		})
	case value.IsObject():
		value.ForEach(func(key, child gjson.Result) bool {
			collector.addModerationText(parts, key.String())
			collector.collectSystemOneText(child, parts)
			return true
		})
	}
}

func (collector moderationTextCollector) collectLastRoleMessage(messages gjson.Result, role string, parts *[]string, images *[]string) {
	if !messages.IsArray() {
		return
	}
	array := messages.Array()
	if len(array) == 0 {
		return
	}
	last := array[len(array)-1]
	if strings.ToLower(strings.TrimSpace(last.Get("role").String())) != role {
		return
	}
	var candidate []string
	var candidateImages []string
	collector.collectContentValue(last.Get("content"), &candidate, &candidateImages)
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectLastAnthropicUserMessage(messages gjson.Result, parts *[]string, images *[]string) {
	if !messages.IsArray() {
		return
	}
	array := messages.Array()
	if len(array) == 0 {
		return
	}
	// Anthropic requests may append a system message after the user turn. It
	// does not represent a new model/tool turn, so retain the latest user
	// content while continuing to reject assistant/tool-ended loops.
	lastUser := len(array) - 1
	for lastUser >= 0 && strings.ToLower(strings.TrimSpace(array[lastUser].Get("role").String())) == "system" {
		lastUser--
	}
	if lastUser < 0 || strings.ToLower(strings.TrimSpace(array[lastUser].Get("role").String())) != "user" {
		return
	}
	var candidate []string
	var candidateImages []string
	collector.collectAnthropicUserContentValue(array[lastUser].Get("content"), &candidate, &candidateImages)
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectAnthropicUserContentValue(value gjson.Result, parts *[]string, images *[]string) {
	switch {
	case !value.Exists():
		return
	case value.Type == gjson.String:
		collector.addModerationText(parts, value.String())
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collector.collectAnthropicUserContentValue(item, parts, images)
			return true
		})
	case value.IsObject():
		typ := strings.ToLower(strings.TrimSpace(value.Get("type").String()))
		switch typ {
		case "", "text", "input_text", "message":
			if value.Get("text").Exists() {
				collector.addModerationText(parts, value.Get("text").String())
			}
			if value.Get("content").Exists() {
				collector.collectAnthropicUserContentValue(value.Get("content"), parts, images)
			}
		case "image_url", "input_image", "image":
			collector.collectContentValue(value, parts, images)
		}
	}
}

func (collector moderationTextCollector) collectLastResponsesInput(input gjson.Result, parts *[]string, images *[]string) {
	switch {
	case !input.Exists():
		return
	case input.Type == gjson.String:
		collector.addModerationText(parts, input.String())
	case input.IsArray():
		array := input.Array()
		if len(array) == 0 {
			return
		}
		last := array[len(array)-1]
		if !collector.isResponsesUserTextItem(last) {
			return
		}
		collector.collectContentValue(last.Get("content"), parts, images)
		if last.Get("type").String() == "input_text" || last.Get("text").Exists() {
			collector.collectContentValue(last, parts, images)
		}
	case input.IsObject():
		if collector.isResponsesUserTextItem(input) {
			collector.collectContentValue(input.Get("content"), parts, images)
			if input.Get("type").String() == "input_text" || input.Get("text").Exists() {
				collector.collectContentValue(input, parts, images)
			}
		}
	}
}

func (collector moderationTextCollector) isResponsesUserTextItem(item gjson.Result) bool {
	role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
	if role == "user" {
		return collector.responseItemHasModerationText(item)
	}
	if role != "" {
		return false
	}
	return collector.responseItemHasModerationText(item)
}

func (collector moderationTextCollector) responseItemHasModerationText(item gjson.Result) bool {
	var parts []string
	var images []string
	collector.collectContentValue(item.Get("content"), &parts, &images)
	if item.Get("type").String() == "input_text" || item.Get("text").Exists() {
		collector.collectContentValue(item, &parts, &images)
	}
	return normalizeContentModerationText(strings.Join(parts, "\n")) != "" || len(images) > 0
}

func (collector moderationTextCollector) collectLastGeminiContent(contents gjson.Result, parts *[]string, images *[]string) {
	if !contents.IsArray() {
		return
	}
	array := contents.Array()
	if len(array) == 0 {
		return
	}
	last := array[len(array)-1]
	role := strings.ToLower(strings.TrimSpace(last.Get("role").String()))
	if role != "" && role != "user" {
		return
	}
	var candidate []string
	var candidateImages []string
	if arr := last.Get("parts"); arr.IsArray() {
		arr.ForEach(func(_, part gjson.Result) bool {
			collector.addModerationText(&candidate, part.Get("text").String())
			addGeminiModerationImage(&candidateImages, part)
			return true
		})
	}
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectContentValue(value gjson.Result, parts *[]string, images *[]string) {
	switch {
	case !value.Exists():
		return
	case value.Type == gjson.String:
		collector.addModerationText(parts, value.String())
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collector.collectContentValue(item, parts, images)
			return true
		})
	case value.IsObject():
		typ := strings.ToLower(strings.TrimSpace(value.Get("type").String()))
		addModerationImage(images, value.Get("image_url.url").String())
		addModerationImage(images, value.Get("image_url").String())
		addModerationImage(images, value.Get("url").String())
		// Anthropic URL image sources ({"type":"url","url":...}) are forwarded
		// upstream as-is, so they must be moderated like any other image URL.
		addModerationImage(images, value.Get("source.url").String())
		addModerationImageData(images, value.Get("source.media_type").String(), value.Get("source.data").String())
		addModerationImageData(images, value.Get("source.mediaType").String(), value.Get("source.data").String())
		addModerationImageData(images, value.Get("media_type").String(), value.Get("data").String())
		addModerationImageData(images, value.Get("mime_type").String(), value.Get("data").String())
		addModerationImageData(images, value.Get("mimeType").String(), value.Get("data").String())
		addModerationImage(images, value.Get("source.data").String())
		addModerationImage(images, value.Get("data").String())
		addModerationImage(images, value.Get("base64").String())
		switch typ {
		case "", "text", "input_text", "message":
			if value.Get("text").Exists() {
				collector.addModerationText(parts, value.Get("text").String())
			}
			if value.Get("content").Exists() {
				collector.collectContentValue(value.Get("content"), parts, images)
			}
		case "image_url", "input_image", "image":
		}
	}
}

func addGeminiModerationImage(images *[]string, part gjson.Result) {
	if inlineData := part.Get("inline_data"); inlineData.IsObject() {
		mimeType := strings.TrimSpace(inlineData.Get("mime_type").String())
		data := strings.TrimSpace(inlineData.Get("data").String())
		if mimeType != "" && data != "" {
			addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
		}
	}
	if inlineData := part.Get("inlineData"); inlineData.IsObject() {
		mimeType := strings.TrimSpace(inlineData.Get("mimeType").String())
		data := strings.TrimSpace(inlineData.Get("data").String())
		if mimeType != "" && data != "" {
			addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
		}
	}
	addModerationImage(images, part.Get("file_data.file_uri").String())
	addModerationImage(images, part.Get("fileData.fileUri").String())
}

func addModerationImageData(images *[]string, mimeType string, data string) {
	mimeType = strings.TrimSpace(mimeType)
	data = strings.TrimSpace(data)
	if mimeType == "" || data == "" {
		return
	}
	addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
}

func addModerationImage(images *[]string, image string) {
	image = strings.TrimSpace(image)
	if image == "" {
		return
	}
	if strings.HasPrefix(image, "data:") || strings.HasPrefix(image, "http://") || strings.HasPrefix(image, "https://") {
		*images = append(*images, image)
	}
}

func normalizeModerationImages(images []string) []string {
	out := make([]string, 0, len(images))
	seen := make(map[string]struct{}, len(images))
	for _, image := range images {
		image = strings.TrimSpace(image)
		if image == "" {
			continue
		}
		if _, ok := seen[image]; ok {
			continue
		}
		seen[image] = struct{}{}
		out = append(out, image)
	}
	return out
}

func limitContentModerationImages(images []string) []string {
	if len(images) <= maxContentModerationInputImages {
		return images
	}
	idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(images))))
	if err != nil {
		return images[:maxContentModerationInputImages]
	}
	return []string{images[int(idx.Int64())]}
}

func (collector moderationTextCollector) addModerationText(parts *[]string, text string) {
	if collector.filterReminders {
		text = stripSystemReminderTags(text)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	*parts = append(*parts, text)
}

func asciiEqualFoldAt(s string, idx int, target string) bool {
	if idx < 0 || idx+len(target) > len(s) {
		return false
	}
	for i := 0; i < len(target); i++ {
		c := s[idx+i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != target[i] {
			return false
		}
	}
	return true
}

// stripSystemReminderTags removes balanced <system-reminder>...</system-reminder>
// blocks in O(n) time using raw-byte ASCII case-insensitive matching (avoiding
// UTF-8 byte-length shifts from strings.ToLower on characters like 'İ').
// Unclosed tags are preserved verbatim so attackers cannot hide payloads behind
// an unclosed <system-reminder>.
func stripSystemReminderTags(text string) string {
	if text == "" {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	var stack []int
	strippedAny := false
	needSpace := false

	for i := 0; i < len(text); {
		if text[i] == '<' {
			if asciiEqualFoldAt(text, i, systemReminderOpenTag) {
				stack = append(stack, b.Len())
				b.WriteString(text[i : i+len(systemReminderOpenTag)])
				i += len(systemReminderOpenTag)
				continue
			}
			if asciiEqualFoldAt(text, i, systemReminderCloseTag) {
				if len(stack) > 0 {
					startLen := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					// Truncate builder back to before the matching open tag.
					raw := b.String()[:startLen]
					b.Reset()
					b.WriteString(raw)
					strippedAny = true
					if b.Len() > 0 && raw[len(raw)-1] != ' ' && raw[len(raw)-1] != '\n' && raw[len(raw)-1] != '\t' {
						needSpace = true
					}
					i += len(systemReminderCloseTag)
					continue
				}
			}
		}
		if needSpace && len(stack) == 0 {
			if text[i] != ' ' && text[i] != '\n' && text[i] != '\t' && text[i] != '\r' {
				b.WriteByte(' ')
			}
			needSpace = false
		}
		b.WriteByte(text[i])
		i++
	}
	if !strippedAny && len(stack) == 0 {
		return text
	}
	return strings.TrimSpace(b.String())
}

func normalizeContentModerationText(text string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
}

func (collector moderationTextCollector) collectAnthropicSystem(system gjson.Result, parts *[]string) {
	switch {
	case !system.Exists():
		return
	case system.Type == gjson.String:
		collector.addModerationText(parts, system.String())
	case system.IsArray():
		system.ForEach(func(_, item gjson.Result) bool {
			if item.Type == gjson.String {
				collector.addModerationText(parts, item.String())
				return true
			}
			if item.IsObject() {
				typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
				if typ == "" || typ == "text" {
					collector.addModerationText(parts, item.Get("text").String())
				}
			}
			return true
		})
	}
}

func (collector moderationTextCollector) collectAnthropicSystemMessages(messages gjson.Result, parts *[]string) {
	if !messages.IsArray() {
		return
	}
	messages.ForEach(func(_, msg gjson.Result) bool {
		if strings.ToLower(strings.TrimSpace(msg.Get("role").String())) == "system" {
			collector.collectAnthropicUserContentValue(msg.Get("content"), parts, nil)
		}
		return true
	})
}

func (collector moderationTextCollector) collectAllAnthropicUserTurns(messages gjson.Result) []string {
	if !messages.IsArray() {
		return nil
	}
	var turns []string
	messages.ForEach(func(_, msg gjson.Result) bool {
		if strings.ToLower(strings.TrimSpace(msg.Get("role").String())) != "user" {
			return true
		}
		var parts []string
		collector.collectAnthropicUserContentValue(msg.Get("content"), &parts, nil)
		if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
			turns = append(turns, joined)
		}
		return true
	})
	return turns
}

func (collector moderationTextCollector) collectOpenAISystemMessages(messages gjson.Result, parts *[]string) {
	if !messages.IsArray() {
		return
	}
	messages.ForEach(func(_, msg gjson.Result) bool {
		role := strings.ToLower(strings.TrimSpace(msg.Get("role").String()))
		if role == "system" || role == "developer" {
			collector.collectContentValue(msg.Get("content"), parts, nil)
		}
		return true
	})
}

func (collector moderationTextCollector) collectAllRoleUserTurns(messages gjson.Result, role string) []string {
	if !messages.IsArray() {
		return nil
	}
	var turns []string
	messages.ForEach(func(_, msg gjson.Result) bool {
		if strings.ToLower(strings.TrimSpace(msg.Get("role").String())) != role {
			return true
		}
		var parts []string
		collector.collectContentValue(msg.Get("content"), &parts, nil)
		if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
			turns = append(turns, joined)
		}
		return true
	})
	return turns
}

func (collector moderationTextCollector) collectResponsesSystemItems(input gjson.Result, parts *[]string) {
	if !input.IsArray() {
		return
	}
	input.ForEach(func(_, item gjson.Result) bool {
		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		if role == "system" || role == "developer" {
			collector.collectContentValue(item.Get("content"), parts, nil)
			if item.Get("type").String() == "input_text" || item.Get("text").Exists() {
				collector.collectContentValue(item, parts, nil)
			}
		}
		return true
	})
}

func (collector moderationTextCollector) collectAllResponsesUserTurns(input gjson.Result) []string {
	switch {
	case !input.Exists():
		return nil
	case input.Type == gjson.String:
		var parts []string
		collector.addModerationText(&parts, input.String())
		if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
			return []string{joined}
		}
		return nil
	case input.IsArray():
		var turns []string
		input.ForEach(func(_, item gjson.Result) bool {
			if !collector.isResponsesUserTextItem(item) {
				return true
			}
			var parts []string
			collector.collectContentValue(item.Get("content"), &parts, nil)
			if item.Get("type").String() == "input_text" || item.Get("text").Exists() {
				collector.collectContentValue(item, &parts, nil)
			}
			if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
				turns = append(turns, joined)
			}
			return true
		})
		return turns
	case input.IsObject():
		if !collector.isResponsesUserTextItem(input) {
			return nil
		}
		var parts []string
		collector.collectContentValue(input.Get("content"), &parts, nil)
		if input.Get("type").String() == "input_text" || input.Get("text").Exists() {
			collector.collectContentValue(input, &parts, nil)
		}
		if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
			return []string{joined}
		}
		return nil
	}
	return nil
}

func (collector moderationTextCollector) collectGeminiSystemInstruction(sys gjson.Result, parts *[]string) {
	if !sys.Exists() {
		return
	}
	if arr := sys.Get("parts"); arr.IsArray() {
		arr.ForEach(func(_, part gjson.Result) bool {
			collector.addModerationText(parts, part.Get("text").String())
			return true
		})
	}
}

func (collector moderationTextCollector) collectAllGeminiUserTurns(contents gjson.Result) []string {
	if !contents.IsArray() {
		return nil
	}
	var turns []string
	contents.ForEach(func(_, item gjson.Result) bool {
		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		if role != "" && role != "user" {
			return true
		}
		var parts []string
		if arr := item.Get("parts"); arr.IsArray() {
			arr.ForEach(func(_, part gjson.Result) bool {
				collector.addModerationText(&parts, part.Get("text").String())
				return true
			})
		}
		if joined := normalizeContentModerationText(strings.Join(parts, "\n")); joined != "" {
			turns = append(turns, joined)
		}
		return true
	})
	return turns
}

func assembleBoundedKeywordText(systemParts []string, userTurns []string, totalBudgetBytes int, systemBudgetBytes int) string {
	if totalBudgetBytes <= 0 {
		return ""
	}
	var b strings.Builder
	remaining := totalBudgetBytes

	if len(systemParts) > 0 && systemBudgetBytes > 0 {
		sysJoined := normalizeContentModerationText(strings.Join(systemParts, "\n"))
		if sysJoined != "" {
			if len(sysJoined) > systemBudgetBytes {
				sysJoined = truncateUTF8ByBytes(sysJoined, systemBudgetBytes)
			}
			b.WriteString(sysJoined)
			remaining -= len(sysJoined)
		}
	}

	if len(userTurns) == 0 || remaining <= 1 {
		return b.String()
	}

	// Check if all user turns fit within remaining budget.
	totalUserBytes := 0
	for i, turn := range userTurns {
		if i > 0 {
			totalUserBytes++
		}
		totalUserBytes += len(turn)
	}
	if b.Len() > 0 {
		totalUserBytes++ // leading newline/space
	}
	if totalUserBytes <= remaining {
		for _, turn := range userTurns {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(turn)
		}
		return b.String()
	}

	// Oversized request: split remaining budget 50/50 between head user turns and tail user turns.
	if b.Len() > 0 {
		b.WriteByte('\n')
		remaining--
	}
	headBudget := remaining / 2
	tailBudget := remaining - headBudget - 1 // reserve 1 byte for separator

	var headBuilder strings.Builder
	headIdx := 0
	for headIdx < len(userTurns) && headBuilder.Len() < headBudget {
		turn := userTurns[headIdx]
		need := len(turn)
		if headBuilder.Len() > 0 {
			need++
		}
		if headBuilder.Len()+need <= headBudget {
			if headBuilder.Len() > 0 {
				headBuilder.WriteByte('\n')
			}
			headBuilder.WriteString(turn)
			headIdx++
		} else {
			avail := headBudget - headBuilder.Len()
			if headBuilder.Len() > 0 {
				avail--
			}
			if avail > 0 {
				if headBuilder.Len() > 0 {
					headBuilder.WriteByte('\n')
				}
				headBuilder.WriteString(truncateUTF8ByBytes(turn, avail))
			}
			break
		}
	}

	var tailParts []string
	tailBytes := 0
	for i := len(userTurns) - 1; i >= headIdx && tailBytes < tailBudget; i-- {
		turn := userTurns[i]
		need := len(turn)
		if len(tailParts) > 0 {
			need++
		}
		if tailBytes+need <= tailBudget {
			tailParts = append(tailParts, turn)
			tailBytes += need
		} else {
			avail := tailBudget - tailBytes
			if len(tailParts) > 0 {
				avail--
			}
			if avail > 0 {
				tailParts = append(tailParts, tailUTF8ByBytes(turn, avail))
			}
			break
		}
	}
	// Reverse tailParts so they appear in chronological order.
	for i, j := 0, len(tailParts)-1; i < j; i, j = i+1, j-1 {
		tailParts[i], tailParts[j] = tailParts[j], tailParts[i]
	}

	b.WriteString(headBuilder.String())
	if len(tailParts) > 0 {
		if headBuilder.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.Join(tailParts, "\n"))
	}
	return b.String()
}

func mergeBoundedUserTurnsForAPI(userTurns []string, maxRunes int) string {
	if len(userTurns) == 0 || maxRunes <= 0 {
		return ""
	}
	if len(userTurns) == 1 {
		return trimModerationInputRunes(userTurns[0], maxRunes)
	}
	// Always include the first user turn and the latest user turn, then fill
	// backwards from recent turns while staying within maxRunes.
	first := trimModerationInputRunes(userTurns[0], maxRunes/2)
	latest := trimModerationInputRunes(userTurns[len(userTurns)-1], maxRunes/2)
	usedRunes := len([]rune(first)) + len([]rune(latest)) + 1

	var middle []string
	for i := len(userTurns) - 2; i >= 1; i-- {
		r := len([]rune(userTurns[i])) + 1
		if usedRunes+r > maxRunes {
			break
		}
		middle = append(middle, userTurns[i])
		usedRunes += r
	}
	for i, j := 0, len(middle)-1; i < j; i, j = i+1, j-1 {
		middle[i], middle[j] = middle[j], middle[i]
	}

	out := make([]string, 0, len(middle)+2)
	out = append(out, first)
	out = append(out, middle...)
	out = append(out, latest)
	return strings.Join(out, "\n")
}

func truncateUTF8ByBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func tailUTF8ByBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && (s[start]&0xC0) == 0x80 {
		start++
	}
	return s[start:]
}
