package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type assistantGroup struct {
	Option     string            `json:"option,omitempty"`
	Conflicts  []string          `json:"conflict_refs"`
	Rate       float64           `json:"rate"`
	Conditions []string          `json:"conditions,omitempty"`
	Ref        string            `json:"ref"`
	Label      string            `json:"label"`
	Families   []string          `json:"families"`
	Access     string            `json:"access"`
	Targets    map[string]string `json:"targets,omitempty"`
	Primary    bool              `json:"primary,omitempty"`
	group      service.Group
	snapshot   string
}
type keyBinding struct {
	Payload   assistant.KeyPayload
	Snapshots []string
}

func (h *AssistantHandler) available(ctx context.Context, a assistant.AuthSubject, fresh bool, lang string) ([]assistantGroup, error) {
	if !a.Valid() {
		return nil, assistant.ErrInvalid
	}
	rt := h.settings.GetModelPlazaRuntime(ctx)
	if rt.ReadFailed {
		return nil, assistant.ErrUnavailable
	}
	groups, e := h.keys.GetAvailableGroups(ctx, a.UserID)
	if e != nil {
		return nil, e
	}
	allowed, restrict, e := h.keys.GetUserGroupVisibility(ctx, a.UserID)
	if e != nil {
		return nil, e
	}
	rates, e := h.keys.GetUserGroupRates(ctx, a.UserID)
	if e != nil {
		return nil, e
	}
	var caps map[int64]service.GroupModelCapabilities
	if fresh {
		caps, e = h.plaza.plazaService.ListGroupModelCapabilities(ctx, h.plaza.modelLister)
		if e != nil {
			return nil, e
		}
	}
	out := []assistantGroup{}

	for _, g := range groups {
		if !g.IsActive() {
			continue
		}
		if _, ok := rt.HiddenGroupIDs[g.ID]; ok {
			continue
		}
		if _, ok := allowed[g.ID]; !ok && (restrict || g.IsExclusive) {
			continue
		}
		if fresh {
			cap, ok := caps[g.ID]
			if !ok {
				continue
			}
			g.ModelFamilies = cap.Families
			g.RoutableModels = cap.Models
		}
		item := displayGroup(g, rates, lang)
		out = append(out, item)
	}
	return out, nil
}

// Use only the localized public name, never the description. The browser
// gets the same personal multiplier as the native plaza. The model receives
// neither field. The snapshot is independent of sort order and request locale.
func displayGroup(g service.Group, rates map[int64]float64, lang string) assistantGroup {
	item := assistantGroup{Access: "balance", group: g, Rate: g.RateMultiplier, Conflicts: []string{}}
	if g.IsSubscriptionType() {
		item.Access = "subscription"
	}
	if rate, ok := rates[g.ID]; ok {
		item.Rate = rate
	}
	if g.PeakRateEnabled {
		item.Conditions = append(item.Conditions, "peak")
	}
	if g.ImageRateIndependent {
		item.Conditions = append(item.Conditions, "image")
	}
	if g.VideoRateIndependent {
		item.Conditions = append(item.Conditions, "video")
	}
	for _, family := range g.ModelFamilies {
		if !slices.Contains([]string{"openai-chat", "openai-image", "claude", "gemini"}, family) {
			family = "other"
		}
		if !slices.Contains(item.Families, family) {
			item.Families = append(item.Families, family)
		}
	}
	if len(item.Families) == 0 {
		item.Families = []string{"other"}
	}
	item.Label, _ = g.I18n.LocalizeLanguage(domain.NormalizeAcceptLanguage(lang), g.Name, "")
	item.Label = strings.TrimSpace(item.Label)
	if item.Label == "" || utf8.RuneCountInString(item.Label) > 96 || strings.IndexFunc(item.Label, unicode.IsControl) >= 0 || strings.ContainsAny(item.Label, "@<>") || strings.Contains(item.Label, "://") || strings.HasPrefix(strings.ToLower(item.Label), "sk-") {
		family := strings.NewReplacer("openai-chat", "GPT", "openai-image", "GPT Image", "claude", "Claude", "gemini", "Gemini", "other", "API").Replace(strings.Join(item.Families, " + "))
		billing := item.Access
		if lang == "zh" {
			billing = map[string]string{"subscription": "订阅", "balance": "余额"}[item.Access]
		}
		item.Label = fmt.Sprintf("%s · %s · %g×", family, billing, item.Rate)
	}
	zh, _ := g.I18n.LocalizeLanguage("zh", g.Name, "")
	en, _ := g.I18n.LocalizeLanguage("en", g.Name, "")
	raw, _ := json.Marshal([]any{g.ID, g.Platform, zh, en, g.ModelFamilies, g.RoutableModels, item.Access, item.Rate, g.RateMultiplier, g.PeakRateEnabled, g.PeakStart, g.PeakEnd, g.PeakRateMultiplier, g.ImageRateMultiplier, g.VideoRateMultiplier, g.ImageRateIndependent, g.VideoRateIndependent})
	item.snapshot = fmt.Sprintf("%x", sha256.Sum256(raw))
	return item
}
func markConflicts(items []assistantGroup) {
	for i := range items {
		for j := i + 1; j < len(items); j++ {
			if _, conflict := service.GroupModelConflict(&items[i].group, &items[j].group); conflict {
				items[i].Conflicts = append(items[i].Conflicts, items[j].Ref)
				items[j].Conflicts = append(items[j].Conflicts, items[i].Ref)
			}
		}
	}
}
func (h *AssistantHandler) choices(ctx context.Context, a assistant.AuthSubject, lang string) ([]assistantGroup, error) {
	items, e := h.available(ctx, a, true, lang)
	if e != nil {
		return nil, e
	}
	items = items[:min(10, len(items))]
	for i := range items {
		items[i].Option = h.store.Option(a, items[i].group.ID)
		items[i].Ref, e = h.store.Ref(ctx, a, items[i].group.ID, items[i].snapshot)
		if e != nil {
			return nil, e
		}
	}
	markConflicts(items)
	return items, nil
}
func (h *AssistantHandler) binding(ctx context.Context, a assistant.AuthSubject, p assistant.KeyPayload, refs []string, lang string) (keyBinding, []assistantGroup, error) {
	var b keyBinding
	if !assistant.ValidName(p.Name) || len(refs)+len(p.GroupIDs) < 1 || len(refs)+len(p.GroupIDs) > 10 {
		return b, nil, assistant.ErrInvalid
	}
	groups, e := h.available(ctx, a, true, lang)
	if e != nil {
		return b, nil, e
	}
	var expected []string
	for _, ref := range refs {
		id, snap, e := h.store.Resolve(ctx, a, ref)
		if e != nil {
			return b, nil, e
		}
		p.GroupIDs = append(p.GroupIDs, id)
		expected = append(expected, snap)
	}
	var selected []assistantGroup
	for i, id := range p.GroupIDs {
		idx := slices.IndexFunc(groups, func(g assistantGroup) bool { return g.group.ID == id })
		if idx < 0 || len(refs) > 0 && expected[i] != groups[idx].snapshot {
			return b, nil, assistant.ErrStale
		}
		item := groups[idx]
		for _, prior := range selected {
			if _, conflict := service.GroupModelConflict(&item.group, &prior.group); conflict || item.group.ID == prior.group.ID {
				return b, nil, assistant.ErrStale
			}
		}
		// The local import client must match the actual selected platform.
		item.Targets = map[string]string{}
		for _, family := range item.Families {
			switch item.group.Platform {
			case service.PlatformAnthropic:
				if family == "claude" {
					item.Targets[family] = "anthropic"
				}
			case service.PlatformOpenAI:
				if family == "openai-chat" {
					item.Targets[family] = "openai"
				}
			case service.PlatformGemini:
				if family == "gemini" {
					item.Targets[family] = "gemini"
				}
			case service.PlatformAntigravity:
				if family == "gemini" || family == "claude" {
					item.Targets[family] = "antigravity"
				}
			}
		}
		item.Primary = i == 0
		if len(refs) > 0 {
			item.Ref = refs[i]
		}
		selected = append(selected, item)
		b.Snapshots = append(b.Snapshots, item.snapshot)
	}
	b.Payload = p
	return b, selected, nil
}

type assistantOffer struct {
	groupID     int64
	Rate        float64  `json:"rate"`
	Access      string   `json:"access"`
	Conditions  []string `json:"conditions,omitempty"`
	Ref         string   `json:"ref"`
	Label       string   `json:"label"`
	Model       string   `json:"model"`
	Unit        string   `json:"unit"`
	Input       *float64 `json:"input_usd"`
	Output      *float64 `json:"output_usd"`
	UnitPrice   *float64 `json:"unit_usd"`
	Conditional bool     `json:"conditional"`
}

func quoteOffer(g modelPlazaGroup, m modelPlazaModel, label string) assistantOffer {
	o := assistantOffer{groupID: g.ID, Label: label, Model: m.Name, Unit: "Mtoks", Conditional: true, Access: "balance"}
	if g.SubscriptionType == service.SubscriptionTypeSubscription {
		o.Access = "subscription"
	}
	p := m.Pricing
	rate := g.RateMultiplier
	if g.UserRateMultiplier != nil {
		rate = *g.UserRateMultiplier
	}
	o.Rate = rate
	if p == nil {
		return o
	}
	if p.BillingMode == "image" || p.BillingMode == "video" || p.BillingMode == "per_request" {
		o.Unit = p.BillingMode
	}
	if p.BillingMode == "image" && g.ImageRateIndependent {
		o.Rate = g.ImageRateMultiplier
		o.Conditions = append(o.Conditions, "image")
	}
	if p.BillingMode == "video" && g.VideoRateIndependent {
		o.Rate = max(0, g.VideoRateMultiplier)
		o.Conditions = append(o.Conditions, "video")
	}
	if g.PeakRateEnabled {
		o.Conditions = append(o.Conditions, "peak")
	}
	if m.TimePricing != nil {
		o.Conditions = append(o.Conditions, "time")
	}
	if g.PeakRateEnabled || m.TimePricing != nil || len(p.ReasoningEffortMultipliers) > 0 {
		return o
	}
	switch p.BillingMode {
	case "", "token":
		if p.InputPrice == nil || p.OutputPrice == nil || len(p.Intervals) > 1 {
			return o
		}
		in, out := *p.InputPrice*rate*1e6, *p.OutputPrice*rate*1e6
		o.Input = &in
		o.Output = &out
	case "image", "video", "per_request":
		unit := p.PerRequestPrice
		tiers := 0
		for _, tier := range p.Intervals {
			if tier.PerRequestPrice != nil {
				tiers++
				unit = tier.PerRequestPrice
			}
		}
		if unit == nil || tiers > 1 {
			return o
		}
		price := *unit * o.Rate
		o.UnitPrice = &price
	default:
		return o
	}
	o.Conditional = false
	return o
}
func (h *AssistantHandler) quote(ctx context.Context, a assistant.AuthSubject, t assistant.Turn) (map[string]any, any, error) {
	rt := h.settings.GetModelPlazaRuntime(ctx)
	if !rt.Enabled {
		return nil, nil, assistant.ErrDisabled
	}
	lang := domain.NormalizeAcceptLanguage(t.Locale)
	data, e := h.plaza.plazaData(ctx, rt, true, a.UserID, lang)
	if e != nil {
		return nil, nil, e
	}
	cache := h.plaza.cache
	if cache == nil {
		return nil, nil, assistant.ErrUnavailable
	}
	key := modelPlazaCacheKey(true, a.UserID, lang, rt.Description, rt.HiddenGroupIDs)
	cache.mu.Lock()
	entry, ok := cache.entries[key]
	cache.mu.Unlock()
	// The native page may return a non-cacheable fallback when personal rates
	// fail. Never quote such a response or relabel an old hit as freshly priced.
	if !ok || !bytes.Equal(data, entry.response) || !time.Now().Before(entry.expiresAt) {
		return nil, nil, assistant.ErrUnavailable
	}
	var body struct{ Data modelPlazaResponse }
	if json.Unmarshal(data, &body) != nil {
		return nil, nil, assistant.ErrUnavailable
	}
	groups, e := h.available(ctx, a, false, lang)
	if e != nil {
		return nil, nil, e
	}
	return h.projectOffers(ctx, a, t, body.Data.Groups, groups, entry.expiresAt.Add(-modelPlazaCacheTTL))
}

// The visible catalog itself defines eligible model IDs. Never look up a
// group by a translated label or fall back to other models on an exact miss.
func (h *AssistantHandler) projectOffers(ctx context.Context, a assistant.AuthSubject, t assistant.Turn, catalog []modelPlazaGroup, groups []assistantGroup, asOf time.Time) (map[string]any, any, error) {
	byID := make(map[int64]assistantGroup, len(groups))
	for _, item := range groups {
		byID[item.group.ID] = item
	}
	ids := append([]string{}, t.Models...)
	if t.Model != "" && len(ids) == 0 {
		ids = []string{t.Model}
	}
	if t.Quick == "" && t.Text != "" {
		visible := make(map[string]bool)
		for _, g := range catalog {
			if _, ok := byID[g.ID]; !ok {
				continue
			}
			for _, m := range g.Models {
				if assistant.CatalogID(m.Name) {
					visible[strings.ToLower(m.Name)] = true
				}
			}
		}
		// Free questions are resolved afresh in sentence order. A refresh
		// keeps its explicit normalized query and does not reparse UI text.
		ids = assistant.QuoteTargets(t.Text, visible)
	}
	if len(ids) > 5 {
		return nil, nil, assistant.ErrInvalid
	}
	offers := []assistantOffer{}
	found := map[string]bool{}
	for _, g := range catalog {
		item, ok := byID[g.ID]
		if !ok {
			continue
		}
		for _, m := range g.Models {
			if !assistant.CatalogID(m.Name) {
				continue
			}
			if len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return strings.EqualFold(id, m.Name) }) {
				continue
			}
			o := quoteOffer(g, m, g.Name)
			// Cache uses the same localized public name. Reuse the vetted fallback
			// for empty/unsafe names, and never display a cached description.
			o.Label = item.Label
			o.Access = item.Access
			if t.Coding && o.Unit != "Mtoks" {
				continue
			}
			found[strings.ToLower(m.Name)] = true
			offers = append(offers, o)
		}
	}
	order := map[string]int{"Mtoks": 0, "per_request": 1, "image": 2, "video": 3}
	sort.SliceStable(offers, func(i, j int) bool {
		x, y := offers[i], offers[j]
		if x.Unit != y.Unit {
			return order[x.Unit] < order[y.Unit]
		}
		xp, yp := x.Input, y.Input
		if x.Unit != "Mtoks" {
			xp, yp = x.UnitPrice, y.UnitPrice
		}
		if xp == nil {
			return false
		}
		return yp == nil || *xp < *yp
	})
	// For an explicit comparison reserve at least one row per matched
	// model before filling remaining slots in unit/price order.
	if len(offers) > 5 && len(ids) > 1 {
		chosen := map[int]bool{}
		for _, id := range ids {
			for j, o := range offers {
				if strings.EqualFold(id, o.Model) {
					chosen[j] = true
					break
				}
			}
		}
		filtered := make([]assistantOffer, 0, 5)
		for j := range offers {
			if len(chosen) < 5 {
				chosen[j] = true
			}
			if chosen[j] {
				filtered = append(filtered, offers[j])
			}
		}
		offers = filtered
	}
	offers = offers[:min(len(offers), 5)]
	refs := []string{}
	refByID := map[int64]string{}
	conditional := false
	for i := range offers {
		o := &offers[i]
		item := byID[o.groupID]
		ref := refByID[o.groupID]
		if ref == "" {
			var err error
			ref, err = h.store.Ref(ctx, a, o.groupID, item.snapshot)
			if err != nil {
				return nil, nil, err
			}
			refByID[o.groupID] = ref
			refs = append(refs, ref)
		}
		o.Ref = ref
		conditional = conditional || o.Conditional
	}
	missing := []string{}
	for _, id := range ids {
		if !found[strings.ToLower(id)] {
			missing = append(missing, id)
		}
	}
	return map[string]any{"offers": offers, "query": map[string]any{"quote_models": ids, "coding": t.Coding}, "missing": missing, "ttl_s": 45, "as_of": asOf}, map[string]any{"found": len(offers) > 0, "conditional": conditional, "group_refs": refs}, nil
}
