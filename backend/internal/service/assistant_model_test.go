//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/stretchr/testify/require"
)

type assistantGroupRepo struct {
	*mockGroupRepoForGateway
	members []int64
}

func (r *assistantGroupRepo) GetAccountIDsByGroupIDs(_ context.Context, _ []int64) ([]int64, error) {
	return r.members, nil
}

// Use the real scheduler, native transport builder and Gemini SSE decoder.
// There is no API key service, customer account, or billing sink to fall back to.
func TestAssistantModelPinnedAccount(t *testing.T) {
	c := assistant.Defaults()
	c.Enabled = true
	c.Inference = true
	c.GroupID = 27
	raw, e := json.Marshal(c)
	require.NoError(t, e)
	cfg := testConfig()
	settings := NewSettingService(&settingRepoStub{values: map[string]string{assistantSetting: string(raw)}}, cfg)
	g := &Group{ID: c.GroupID, Platform: PlatformAntigravity, Status: StatusActive}
	repo := &assistantGroupRepo{mockGroupRepoForGateway: &mockGroupRepoForGateway{groups: map[int64]*Group{g.ID: g}}, members: []int64{82}}
	acc := Account{ID: 82, Status: StatusActive, Platform: g.Platform, Type: AccountTypeAPIKey, Concurrency: 3, Schedulable: true, AccountGroups: []AccountGroup{{GroupID: g.ID}}, Credentials: map[string]any{"base_url": "https://assistant.example.invalid", "api_key": "unit-test", "model_mapping": map[string]any{c.Model: c.Model}}}
	accounts := &mockAccountRepoForPlatform{accounts: []Account{acc}, accountsByID: map[int64]*Account{acc.ID: &acc}}
	slots := &stubConcurrencyCacheForTest{acquireResult: true}
	gateway := &GatewayService{cfg: cfg, accountRepo: accounts, groupRepo: repo, cache: &mockGatewayCacheForPlatform{}, concurrencyService: NewConcurrencyService(slots)}
	stream := `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"my_balance","args":{}}}]},"finishReason":"STOP"}]}` + "\n\n"
	transport := &geminiCompatHTTPUpstreamStub{response: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}}
	model := NewAssistantModel(gateway, &GeminiMessagesCompatService{cfg: cfg, httpUpstream: transport}, nil, settings)
	calls := 0
	request := assistant.BoundedRequest{Config: c, Tier: assistant.Limits(false), Text: "查余额", Locale: "zh", Lookup: func(call assistant.ToolCall) (any, error) {
		require.Equal(t, assistant.BalanceTool, call.Name)
		calls++
		return map[string]string{"balance_state": "nonpositive"}, nil
	}}
	cost, e := model.Run(t.Context(), request, func(string) error { t.Fatal("no model text expected"); return nil })
	require.NoError(t, e)
	require.Equal(t, 1, calls)
	require.Equal(t, request.Tier.Reserve(), cost.MicroUSD)
	require.Equal(t, []int64{acc.ID}, slots.releasedAccountIDs)
	require.Equal(t, 1, transport.calls)
	require.Equal(t, "/antigravity/v1beta/models/gemini-4-hydrogen:streamGenerateContent", transport.lastReq.URL.Path)
	require.True(t, HTTPUpstreamRedirectsDisabled(transport.lastReq.Context()))
	require.Empty(t, transport.lastReq.Header.Get("Authorization"))
	require.Equal(t, "unit-test", transport.lastReq.Header.Get("x-goog-api-key"))
	repo.members = nil
	_, e = model.Run(t.Context(), request, nil)
	require.Error(t, e)
	require.Equal(t, 1, transport.calls)
	require.Len(t, slots.releasedAccountIDs, 2)
}
