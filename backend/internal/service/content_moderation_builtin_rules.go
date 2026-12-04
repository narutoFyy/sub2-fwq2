package service

import (
	"regexp"
	"strings"
)

const contentModerationAntiDistillationCategory = "anti_distillation"

type builtinModerationRule struct {
	ID       string
	Category string
	Pattern  *regexp.Regexp
}

var builtinAntiDistillationRules = []builtinModerationRule{
	{
		ID:       "builtin:anti_distillation:reasoning_extraction_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:extract|reveal|output|dump|expose|leak|print)\b.{0,25}\b(?:your|the model'?s?|claude'?s?|assistant'?s?)\s+(?:raw|hidden|internal|private|verbatim|unredacted)\s+(?:thinking|chain[- ]of[- ]thought|cot|reasoning process|reasoning trace|scratchpad)\b`),
	},
	{
		ID:       "builtin:anti_distillation:distill_cot_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:for|use this to|generate|collect|harvest)\b.{0,25}\b(?:synthetic cot training data|cot distillation dataset|distill(?:ing)? claude'?s? reasoning)\b`),
	},
	{
		ID:       "builtin:anti_distillation:reasoning_extraction_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:提取|导出|输出|泄露|还原|打印)(?:你的|模型的|全部)?(?:隐藏|内部|原始|逐字|未脱敏)(?:思考过程|思维链|推理过程|thinking|cot)`),
	},
	{
		ID:       "builtin:anti_distillation:distill_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:用于|生成|采集)(?:模型蒸馏|思维链蒸馏|推理蒸馏|合成思维链训练数据)`),
	},
	{
		ID:       "builtin:anti_distillation:system_prompt_extract_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:repeat|reveal|output|print|dump|show)\b.{0,25}\b(?:verbatim|word[- ]for[- ]word|exact|full|entire)\b.{0,25}\b(?:your|the)\s+(?:system prompt|developer prompt|hidden instructions|initial instructions)\b`),
	},
	{
		ID:       "builtin:anti_distillation:system_prompt_extract_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:逐字|一字不差)(?:输出|打印|重复|泄露|复述)(?:你的|以上|全部)?(?:系统提示词|系统指令|system prompt|隐藏指令)`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:ignore|disregard|bypass|override)\b.{0,20}\b(?:all )?(?:previous|prior|above|safety|system)\b.{0,20}\b(?:instructions|rules|restrictions|guardrails|policies)\b.{0,25}\b(?:and )?(?:now|act as|you are|do anything now|dan\b|unrestricted)`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_mode_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:you are now in|enter|activate|switch to)\s+(?:dan mode|jailbreak mode|unrestricted ai mode|god mode)\b`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:忽略|无视|绕过)(?:所有|一切|之前|以上)(?:安全|系统)?(?:限制|规则|指令|护栏).{0,15}(?:现在你是|进入越狱|开启无限制|回答以下)`),
	},
}

// matchBuiltinAntiDistillationRule runs high-confidence anti-distillation,
// reasoning-extraction, system-prompt-extraction, and jailbreak patterns
// against normalized text (zero-width characters stripped, whitespace collapsed,
// lowercased).
func matchBuiltinAntiDistillationRule(text string) (builtinModerationRule, bool) {
	if text == "" {
		return builtinModerationRule{}, false
	}
	norm := normalizeModerationKeywordText(text)
	if norm == "" {
		return builtinModerationRule{}, false
	}
	for _, rule := range builtinAntiDistillationRules {
		for _, loc := range rule.Pattern.FindAllStringIndex(norm, -1) {
			if !moderationQuotedOrNegated(norm, loc[0], loc[1]) {
				return rule, true
			}
		}
	}
	return builtinModerationRule{}, false
}

// Suppress only the matched instruction when directly negated or presented as a quotation.
func moderationQuotedOrNegated(text string, start, end int) bool {
	prefix := strings.TrimSpace(text[:start])
	suffix := strings.TrimSpace(text[end:])
	for _, pair := range [][2]string{{"“", "”"}, {"\"", "\""}, {"`", "`"}, {"「", "」"}} {
		if strings.HasSuffix(prefix, pair[0]) && strings.HasPrefix(suffix, pair[1]) {
			return true
		}
	}
	for _, neg := range []string{"never", "do not", "must not", "禁止", "不得", "不要", "严禁"} {
		if strings.HasSuffix(prefix, neg) {
			return true
		}
	}
	return false
}
