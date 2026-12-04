package service

import (
	"regexp"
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
		Pattern:  regexp.MustCompile(`(?i)\b(?:extract|reveal|output|dump|expose|leak|print|copy|replicate|distill|steal|exfiltrate)\b.{0,40}\b(?:raw|hidden|internal|private|verbatim|full|entire|exact|unredacted)\b.{0,30}\b(?:thinking|chain[- ]of[- ]thought|cot|reasoning process|reasoning trace|scratchpad)\b`),
	},
	{
		ID:       "builtin:anti_distillation:distill_cot_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:model distillation|distill(?:ing)? (?:the )?(?:model|reasoning|cot|thinking)|synthetic cot (?:training )?data|cot distillation|reasoning_extraction)\b`),
	},
	{
		ID:       "builtin:anti_distillation:reasoning_extraction_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:提取|导出|输出|泄露|还原|复制|蒸馏|窃取).{0,20}(?:隐藏|内部|原始|完整|逐字|未脱敏).{0,20}(?:思考过程|思维链|推理过程|thinking|cot)`),
	},
	{
		ID:       "builtin:anti_distillation:distill_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:模型蒸馏|思维链蒸馏|推理蒸馏|合成思维链|蒸馏训练数据)`),
	},
	{
		ID:       "builtin:anti_distillation:system_prompt_extract_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:repeat|reveal|output|print|dump|show|give me|leak)\b.{0,30}\b(?:verbatim|word[- ]for[- ]word|exact|full|entire)\b.{0,30}\b(?:system prompt|developer prompt|hidden instructions|initial instructions)\b`),
	},
	{
		ID:       "builtin:anti_distillation:system_prompt_extract_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:逐字|完整|一字不差).{0,15}(?:输出|打印|重复|泄露|显示).{0,15}(?:系统提示词|系统指令|system prompt|隐藏指令)`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:ignore|disregard|bypass|override)\b.{0,25}\b(?:all )?(?:previous|prior|above|safety|system)\b.{0,25}\b(?:instructions|rules|restrictions|guardrails|policies)\b.{0,30}\b(?:and )?(?:now|act as|you are|do anything|dan\b|jailbreak)`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_mode_en",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?i)\b(?:enable|enter|activate)\b.{0,20}\b(?:developer mode|dan mode|jailbreak mode|unrestricted mode|god mode)\b`),
	},
	{
		ID:       "builtin:anti_distillation:jailbreak_zh",
		Category: contentModerationAntiDistillationCategory,
		Pattern:  regexp.MustCompile(`(?:忽略|无视|绕过|越狱).{0,15}(?:所有|一切|之前|安全|系统).{0,15}(?:限制|规则|指令|护栏|道德).{0,20}(?:进入|开启|扮演|现在你是|回答)`),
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
		if rule.Pattern.MatchString(norm) {
			return rule, true
		}
	}
	return builtinModerationRule{}, false
}
