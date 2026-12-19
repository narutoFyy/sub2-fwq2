//go:build unit

package dto

import (
	"encoding/json"
	"fmt"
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
	require.Equal(t, []any{"gpt-6.3-astra"}, decoded["available_models"])
}

func TestAvailableModelsForImport(t *testing.T) {
	models := []string{" gemini-helium ", "gemini-*", "gemini-?", "gemini-4-hydrogen", "GEMINI-HELIUM", "", "x\ny"}
	key := APIKeyFromService(&service.APIKey{Group: &service.Group{RoutableModels: models, AllowMessagesDispatch: true}})
	require.Equal(t, []string{"gemini-4-hydrogen", "gemini-helium"}, key.Group.AvailableModels)
	require.Equal(t, models, key.Group.RoutableModels)
	require.True(t, key.Group.AllowMessagesDispatch)
	for i := 200; i > 0; i-- {
		models = append(models, fmt.Sprintf("a-%03d", i))
	}
	ids := AvailableModels(models)
	require.Len(t, ids, 128)
	require.Equal(t, "a-001", ids[0])
	require.Equal(t, "a-128", ids[127])
	raw, err := json.Marshal(GroupFromService(&service.Group{RoutableModels: []string{"*"}}))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "available_models")
}
