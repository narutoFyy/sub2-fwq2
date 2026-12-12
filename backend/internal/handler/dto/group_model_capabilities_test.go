//go:build unit

package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAvailableGroupCarriesBackendModelCapabilities(t *testing.T) {
	group := GroupFromService(&service.Group{
		ID:             16,
		Name:           "GPT",
		Platform:       service.PlatformOpenAI,
		RoutableModels: []string{"gpt-6.3-astra"},
		ModelFamilies:  []string{"openai-chat"},
	})

	raw, err := json.Marshal(group)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, []any{"gpt-6.3-astra"}, decoded["routable_models"])
	require.Equal(t, []any{"openai-chat"}, decoded["model_families"])
}
