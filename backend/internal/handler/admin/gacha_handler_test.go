package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGachaConfigRequestRequiresExplicitNumbers(t *testing.T) {
	cfg := service.DefaultGachaConfig()
	cfg.FreeMinRecharge30d = 0
	cfg.URFallbackAmount = 0
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var req gachaConfigRequest
	require.NoError(t, json.Unmarshal(raw, &req))
	require.NoError(t, service.GachaConfig(req).Validate())
	for _, key := range []string{"free_min_recharge_30d", "free_daily_budget", "ur_fallback_amount", "tickets_per_user_month_cap", "launch_threshold", "invite_paid_threshold", "ur_monthly_stock", "pity_threshold", "invite_daily_cap", "ticket_tiers"} {
		t.Run(key, func(t *testing.T) {
			var fields map[string]any
			require.NoError(t, json.Unmarshal(raw, &fields))
			for _, missing := range []bool{false, true} {
				fields[key] = nil
				if missing {
					delete(fields, key)
				}
				bad, err := json.Marshal(fields)
				require.NoError(t, err)
				require.Error(t, json.Unmarshal(bad, &req))
			}
		})
	}
	for _, key := range []string{"ticket_tiers", "free_pool", "single_pool", "guaranteed_pool"} {
		var fields map[string]any
		require.NoError(t, json.Unmarshal(raw, &fields))
		field := "weight"
		if key == "ticket_tiers" {
			field = "tickets"
		}
		rows, ok := fields[key].([]any)
		require.True(t, ok)
		require.NotEmpty(t, rows)
		row, ok := rows[0].(map[string]any)
		require.True(t, ok)
		row[field] = nil
		bad, err := json.Marshal(fields)
		require.NoError(t, err)
		require.Error(t, json.Unmarshal(bad, &req))
	}
}

func TestGachaAdminGrantResponsesHideRedeemCode(t *testing.T) {
	const code = "USED-PRIVATE-123456"
	grant := service.GachaTicketGrant{Source: service.GachaSourceRecharge, SourceRef: service.GachaRedeemSourceRef(code)}
	for _, response := range []any{[]service.GachaTicketGrant{grant}, &grant} {
		raw, err := json.Marshal(response)
		require.NoError(t, err)
		require.NotContains(t, string(raw), code)
		require.NotContains(t, string(raw), "source_ref")
	}
	require.Contains(t, grant.SourceRef, code)
}
