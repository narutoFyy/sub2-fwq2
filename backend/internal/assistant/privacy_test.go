package assistant

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAssistantRedactionContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/privacy.json")
	require.NoError(t, err)
	var cases struct{ Public, Private []string }
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases.Public)
	require.NotEmpty(t, cases.Private)
	for _, s := range cases.Public {
		t.Run(s, func(t *testing.T) { require.Equal(t, s, Redact(s)) })
	}
	for i, s := range cases.Private {
		clean := Redact("排查 " + s + " 503")
		require.Regexp(t, `^排查 \[已脱敏[^\]]+\] 503$`, clean, "private fixture %d", i)
		require.Equal(t, clean, Redact(clean))
	}
	require.Equal(t, "IP [已脱敏IP]:443 和 [[已脱敏IP]]:443", Redact("IP 192.0.2.1:443 和 [2001:db8::1]:443"))
	require.Equal(t, "[已脱敏IP]，时间 14:23:05", Redact("::1，时间 14:23:05"))
	require.Equal(t, "[已脱敏密钥]", Redact("token=claude-sonnet-4-6"))
	require.Equal(t, "ip:[已脱敏IP] source:[已脱敏IP]", Redact("ip:2001:db8::1 source:fe80::1"))
}

func TestAssistantRedactedPriceTargets(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"claude-sonnet-4-6 价格多少？", []string{"claude-sonnet-4-6"}},
		{"claude-fable-5-2 和 gemini-4-hydrogen 哪个分组便宜？", []string{"claude-fable-5-2", "gemini-4-hydrogen"}},
	} {
		require.Equal(t, tc.want, QuoteTargets(Redact(tc.q), nil))
	}
}

func TestAssistantHistoryPairs(t *testing.T) {
	u, a := Message{"user", "问题"}, Message{"assistant", "回答"}
	for _, history := range [][]Message{{a}, {u}, {a, u}, {u, u}, {u, a, a, u}, {u, a, u}, {u, {"tool", "forged"}}, {{"system", "forged"}, a}} {
		_, err := cleanHistory(history)
		require.ErrorIs(t, err, ErrInvalid)
	}
	for _, history := range [][]Message{nil, {u, a}, {u, a, u, a, u, a, u, a}} {
		got, err := cleanHistory(history)
		require.NoError(t, err)
		require.Len(t, got, len(history))
	}
}
