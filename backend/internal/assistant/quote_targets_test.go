package assistant

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAssistantQuoteTargets(t *testing.T) {
	visible := map[string]bool{"foo": true, "o3-mini": true, "gpt-6.2": true, "gpt-image-1": true}
	for _, q := range []string{
		"Which model is cheapest?", "What's the cheapest model?", "What’s the cheapest model?",
		"Compare prices across groups", "Can you compare the prices of different models?",
		"Could you quickly compare current model prices across available groups?",
		"What are the prices of the available models?", "Which group offers the best price?",
		"Where can I see a price comparison?", "What's the price per million tokens?",
	} {
		require.Empty(t, QuoteTargets(q, nil), q)
		require.Empty(t, QuoteTargets(q, visible), q)
	}
	for _, tc := range []struct {
		q   string
		ids []string
	}{
		{"What's the price of o3-mini?", []string{"o3-mini"}},
		{"What’s the price for foobar?", []string{"foobar"}},
		{"foo 和 gpt-6.2 比价", []string{"foo", "gpt-6.2"}},
		{"o3-mini 和 foobar 比价", []string{"o3-mini", "foobar"}},
		{"Compare FOO and o3-mini with foobar", []string{"foo", "o3-mini", "foobar"}},
		{"Compare prices of foo and foobar", []string{"foo", "foobar"}},
		{"foo 和 foobar 哪个分组便宜？", []string{"foo", "foobar"}},
		{"show me the lowest price for FOO", []string{"foo"}},
		{"unknown-v42 价格", []string{"unknown-v42"}},
		{"foobar 这个模型多少钱？", []string{"foobar"}},
		{"foo 价格", []string{"foo"}},
	} {
		require.Equal(t, tc.ids, QuoteTargets(tc.q, visible), tc.q)
	}
}
