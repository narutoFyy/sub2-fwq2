package service

import (
	"bytes"
	"context"
	"net/http"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
)

// The site pays for this client. It has neither a customer key nor a billing
// callback. Scheduling and the shared account/proxy slots are still mandatory.
type assistantModel struct {
	gateway  *GatewayService
	gemini   *GeminiMessagesCompatService
	ag       *AntigravityGatewayService
	settings *SettingService
}

func NewAssistantModel(g *GatewayService, m *GeminiMessagesCompatService, a *AntigravityGatewayService, s *SettingService) assistant.AssistantModel {
	return &assistantModel{g, m, a, s}
}
func (m *assistantModel) Run(ctx context.Context, b assistant.BoundedRequest, emit func(string) error) (assistant.Cost, error) {
	fail := assistant.Cost{Backoff: assistant.Neutral}
	c := b.Config
	if !c.Valid() || !c.Enabled || !c.Inference || m.gateway.concurrencyService == nil {
		return fail, assistant.ErrDisabled
	}
	group, e := m.gateway.groupRepo.GetByID(ctx, c.GroupID)
	if e != nil || group == nil || !group.IsActive() || group.ClaudeCodeOnly ||
		(group.Platform != PlatformAntigravity && group.Platform != PlatformGemini) ||
		group.ModelAllowlistEnabled() && !group.ModelAllowlist.Allows(c.Model) {
		return fail, assistant.ErrDisabled
	}
	mapping, blocked := m.gateway.ResolveChannelMappingAndRestrict(ctx, &c.GroupID, c.Model)
	if blocked || mapping.MappedModel != c.Model {
		return fail, assistant.ErrDisabled
	}
	selected, e := m.gateway.SelectAccountWithLoadAwareness(ctx, &c.GroupID, "", c.Model, nil, "", 0)
	if selected != nil && selected.ReleaseFunc != nil {
		defer selected.ReleaseFunc()
	}
	if e != nil || selected == nil || !selected.Acquired || selected.ReleaseFunc == nil || selected.Account == nil || selected.ProfitGateActive() {
		return fail, assistant.ErrUnavailable
	}
	account := selected.Account
	ids, e := m.gateway.groupRepo.GetAccountIDsByGroupIDs(ctx, []int64{c.GroupID})
	if e != nil || !slices.Contains(ids, account.ID) || account.Platform != group.Platform || !account.IsSchedulable() || !account.IsModelSupported(c.Model) || account.GetMappedModel(c.Model) != c.Model {
		return fail, assistant.ErrDisabled
	}
	proxy := ""
	if account.Proxy != nil {
		proxy = account.Proxy.URL()
	} else if account.ProxyID != nil || len(account.ProxyBindings) > 0 {
		return fail, assistant.ErrDisabled
	}
	build, e := m.builder(ctx, account, c.Model)
	if e != nil {
		return fail, assistant.ErrUnavailable
	}
	send := func(ctx context.Context, body []byte) (*http.Response, error) {
		live, e := m.settings.AssistantConfig(ctx)
		if e != nil || live != c {
			return nil, assistant.ErrDisabled
		}
		req, e := build(WithHTTPUpstreamRedirectsDisabled(ctx), body)
		if e != nil {
			return nil, e
		}
		return m.gemini.httpUpstream.Do(req, proxy, account.ID, account.Concurrency)
	}
	return assistant.RunGemini(ctx, b, send, emit)
}

type modelRequestBuilder func(context.Context, []byte) (*http.Request, error)

func (m *assistantModel) builder(ctx context.Context, a *Account, model string) (modelRequestBuilder, error) {
	const action = "streamGenerateContent"
	if a.Type == AccountTypeOAuth && a.Platform == PlatformAntigravity {
		if m.ag.tokenProvider == nil {
			return nil, assistant.ErrDisabled
		}
		project, e := resolveAntigravityProjectID(a)
		if e != nil {
			return nil, e
		}
		token, e := m.ag.tokenProvider.GetAccessToken(ctx, a)
		if e != nil {
			return nil, e
		}
		return func(ctx context.Context, body []byte) (*http.Request, error) {
			raw, e := m.ag.wrapV1InternalRequest(project, model, body)
			if e != nil {
				return nil, e
			}
			return antigravity.NewAPIRequest(ctx, action, token, raw)
		}, nil
	}
	if a.Type != AccountTypeAPIKey || a.GetCredential("api_key") == "" || (a.Platform == PlatformAntigravity && a.GetCredential("base_url") == "") {
		return nil, assistant.ErrDisabled
	}
	base, e := m.gemini.validateUpstreamBaseURL(a.GetGeminiBaseURL(geminicli.AIStudioBaseURL))
	if e != nil {
		return nil, e
	}
	endpoint, e := buildGeminiAIStudioModelActionURL(base, model, action, true)
	if e != nil {
		return nil, e
	}
	return func(ctx context.Context, body []byte) (*http.Request, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", a.GetCredential("api_key"))
		return req, nil
	}, nil
}
