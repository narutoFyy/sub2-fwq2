package assistant

import (
	"context"
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

type GuideStep struct {
	Step    string   `json:"step"`
	Title   string   `json:"title"`
	Actions []string `json:"actions"`
	Anchor  string   `json:"anchor"`
	Shots   []string `json:"shot_ids"`
}

//go:embed guides.json
var guideData []byte
var guides map[string][]GuideStep

func init() {
	if err := json.Unmarshal(guideData, &guides); err != nil {
		panic(err)
	}
}

type Turn struct {
	ID       string   `json:"turn_id"`
	Context  []Intent `json:"context,omitempty"`
	Intent   Intent   `json:"-"`
	Models   []string `json:"quote_models,omitempty"`
	Coding   bool     `json:"coding,omitempty"`
	Text     string   `json:"text"`
	Locale   string   `json:"locale"`
	Timezone string   `json:"timezone"`
	Client   string   `json:"client,omitempty"`
	Page     string   `json:"page,omitempty"`
	// UI shortcuts and edits are always deterministic and never sent upstream.
	Quick  string   `json:"quick,omitempty"`
	Name   string   `json:"name,omitempty"`
	Refs   []string `json:"group_refs,omitempty"`
	Window string   `json:"window,omitempty"`
	Limit  *int     `json:"limit,omitempty"`
	Model  string   `json:"quote_model,omitempty"`
	Step   string   `json:"step,omitempty"`
}

const (
	Guide         = "guide_step"
	BalanceTool   = "my_balance"
	UsageTool     = "my_usage"
	Failures      = "my_failures"
	Groups        = "my_groups"
	Quote         = "plaza_quote"
	PrepareKey    = "prepare_key"
	PrepareRedeem = "prepare_redeem"
)

var tools = []string{Guide, BalanceTool, UsageTool, Failures, Groups, Quote, PrepareKey, PrepareRedeem}
var steps = []string{"shop", "redeem", "key", "install", "import", "enable", "verify"}
var modelMention = regexp.MustCompile(`(?i)[a-z][a-z0-9]*(?:[-_./:][a-z0-9]+)+|\b[a-z]+[0-9][a-z0-9]*\b`)
var modelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/+-]{0,79}$`)
var durationMention = regexp.MustCompile(`(?:^|[^a-z0-9.])([0-9]{1,4})\s*(hours?|days?|[hd]|天|小时)(?:$|[^a-z0-9])`)
var explanationWords = regexp.MustCompile(`\b(?:how|why|which|explain|rules?|what if|what is|when)\b`)
var statusMention = regexp.MustCompile(`(?i)\b(401|402|403|429|5[0-9]{2}|5xx)\b`)

func containsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// An explicit calendar period must never acquire the default rolling
// window. Period rejects unsupported windows for both primary and companion
// lookups, so the handler can return the existing choices before reservation.
const unsupportedWindow = "unsupported"

func requestedWindow(text string) string {
	if containsAny(text, "昨天", "昨日", "昨晚", "昨夜", "前天", "前日", "上周", "上星期", "本周", "这周", "上个月", "上月", "本月", "这个月", "去年", "今年", "yesterday", "last night", "last week", "this week", "last month", "this month", "this year", "last year") {
		return unsupportedWindow
	}
	if match := durationMention.FindStringSubmatch(text); len(match) > 0 {
		unit := "d"
		if match[2] == "小时" || strings.HasPrefix(match[2], "h") {
			unit = "h"
		}
		return match[1] + unit
	}
	switch {
	case containsAny(text, "今天", "今日", "today"):
		return "today"
	case containsAny(text, "一天", "past day"):
		return "24h"
	case containsAny(text, "一周", "七天", "week"):
		return "7d"
	case containsAny(text, "一小时", "an hour", "past hour"):
		return "1h"
	}
	return ""
}

func (t Turn) Guide() []GuideStep { return guides[t.Locale+"/"+t.Client] }
func (t *Turn) Normalize() error {
	if !ValidID(t.ID) || !slices.Contains([]string{"zh", "en"}, t.Locale) || !slices.Contains([]string{"", "dashboard", "usage", "keys", "redeem", "plaza"}, t.Page) {
		return ErrInvalid
	}
	if t.Timezone == "" || len(t.Timezone) > 64 || strings.Contains(t.Timezone, "..") {
		return ErrInvalid
	}
	if _, e := time.LoadLocation(t.Timezone); e != nil {
		return ErrInvalid
	}
	if t.Client == "" {
		t.Client = "claude-code"
		if len(t.Context) > 0 && !strings.Contains(strings.ToLower(t.Text), "claude") {
			t.Client = t.Context[len(t.Context)-1].Client
		}
		if strings.Contains(strings.ToLower(t.Text), "codex") {
			t.Client = "codex"
		}
	}
	if len(t.Context) > 2 || len(t.Models) > 5 {
		return ErrInvalid
	}
	for _, prior := range t.Context {
		if !prior.valid() {
			return ErrInvalid
		}
	}
	if t.Model != "" {
		if len(t.Models) > 0 {
			return ErrInvalid
		}
		t.Models = []string{t.Model}
	}
	for _, m := range t.Models {
		if !CatalogID(m) {
			return ErrInvalid
		}
	}
	if len(t.Guide()) != 7 || t.Step != "" && !slices.Contains(steps, t.Step) {
		return ErrInvalid
	}
	t.Text = strings.TrimSpace(t.Text)
	if t.Quick == "" && t.Text == "" || Sensitive(t.Text) || t.Quick != "" && !slices.Contains(tools, t.Quick) {
		return ErrInvalid
	}
	if t.Quick != PrepareKey && (t.Name != "" || len(t.Refs) > 0) || t.Name != "" && !ValidName(t.Name) || len(t.Refs) > 10 {
		return ErrInvalid
	}
	for _, ref := range t.Refs {
		if !ValidID(ref) {
			return ErrInvalid
		}
	}
	if t.Limit != nil && (*t.Limit < 0 || *t.Limit > 5) {
		return ErrInvalid
	}
	if t.Window == "yesterday" {
		t.Window = unsupportedWindow
	}
	if t.Window != "" && !slices.Contains([]string{"today", "1h", "24h", "7d", unsupportedWindow}, t.Window) {
		return ErrInvalid
	}
	return nil
}
func (t Turn) Period(tool string, to time.Time) (time.Time, int, error) {
	n := 5
	if t.Limit != nil {
		n = *t.Limit
	}
	if tool == Failures && n == 0 {
		return to, 0, ErrInvalid
	}
	switch t.Window {
	case "today":
		if tool == UsageTool {
			loc, e := time.LoadLocation(t.Timezone)
			if e != nil {
				return to, 0, e
			}
			v := to.In(loc)
			return time.Date(v.Year(), v.Month(), v.Day(), 0, 0, 0, 0, loc), n, nil
		}
	case "1h":
		if tool == Failures {
			return to.Add(-time.Hour), n, nil
		}
	case "24h":
		return to.Add(-24 * time.Hour), n, nil
	case "7d":
		return to.Add(-7 * 24 * time.Hour), n, nil
	case "":
		if tool == Failures {
			return to.Add(-24 * time.Hour), n, nil
		}
		return to.Add(-7 * 24 * time.Hour), n, nil
	}
	return to, 0, ErrInvalid
}

type BoundedRequest struct {
	Intent                      Intent
	Context                     []Intent
	Config                      Config
	Tier                        Tier
	Topic, Locale, Client, Step string
	Explain                     bool
	// Lookup has a fixed, argument-free binding to this turn's scoped tool.
	Lookup func() (any, error)
}
type AssistantModel interface {
	Run(context.Context, BoundedRequest, func(string) error) (Cost, error)
}
type Cost struct {
	MicroUSD int64
	Backoff  time.Duration
}

// Quote IDs come exclusively from the already filtered public catalog. Usage
// logs have no such trust boundary and retain the stricter PublicModel list.
func CatalogID(id string) bool {
	return modelID.MatchString(id) && !strings.HasPrefix(strings.ToLower(id), "sk-") && !strings.Contains(id, "://")
}

// GuideSummary uses the same reviewed bilingual index as the browser card.
// Overviews need only the ordered titles. A named step gets its own actions.
func (t Turn) GuideSummary() (any, error) {
	index := t.Guide()
	if len(index) != len(steps) {
		return nil, ErrInvalid
	}
	titles := make([]string, 0, len(index))
	for _, step := range index {
		if t.Step == step.Step {
			return map[string]any{"title": step.Title, "actions": step.Actions}, nil
		}
		titles = append(titles, step.Title)
	}
	if t.Step != "" {
		return nil, ErrInvalid
	}
	return map[string]any{"titles": titles}, nil
}
