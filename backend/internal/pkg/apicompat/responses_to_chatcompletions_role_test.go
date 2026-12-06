package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func collectRolesFromChunks(chunks []ChatCompletionsChunk) []string {
	var roles []string
	for _, chunk := range chunks {
		for _, choice := range chunk.Choices {
			if choice.Delta.Role != "" {
				roles = append(roles, choice.Delta.Role)
			}
		}
	}
	return roles
}

func TestResponsesEventToChatChunks_EmitsAssistantRoleWithoutResponseCreated(t *testing.T) {
	t.Run("first_event_tool_call", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		state.Model = "gpt-5.4"

		addedChunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:        "response.output_item.added",
			OutputIndex: 0,
			Item: &ResponsesOutput{
				Type:   "function_call",
				CallID: "call_1",
				Name:   "get_weather",
			},
		}, state)
		require.Len(t, addedChunks, 1)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(addedChunks))
		require.Len(t, addedChunks[0].Choices[0].Delta.ToolCalls, 1)
		assert.Equal(t, "get_weather", addedChunks[0].Choices[0].Delta.ToolCalls[0].Function.Name)

		argChunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:        "response.function_call_arguments.delta",
			OutputIndex: 0,
			Delta:       `{"city":"SF"}`,
		}, state)
		require.Len(t, argChunks, 1)
		assert.Empty(t, collectRolesFromChunks(argChunks))

		doneChunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:     "response.completed",
			Response: &ResponsesResponse{Status: "completed"},
		}, state)
		require.Len(t, doneChunks, 1)
		assert.Empty(t, collectRolesFromChunks(doneChunks))
		require.NotNil(t, doneChunks[0].Choices[0].FinishReason)
		assert.Equal(t, "tool_calls", *doneChunks[0].Choices[0].FinishReason)
	})

	t.Run("first_event_reasoning_delta", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		state.Model = "gpt-5.4"

		rChunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:  "response.reasoning_text.delta",
			Delta: "step 1",
		}, state)
		require.Len(t, rChunks, 1)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(rChunks))
		require.NotNil(t, rChunks[0].Choices[0].Delta.ReasoningContent)
		assert.Equal(t, "step 1", *rChunks[0].Choices[0].Delta.ReasoningContent)

		textChunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:  "response.output_text.delta",
			Delta: "answer",
		}, state)
		require.Len(t, textChunks, 1)
		assert.Empty(t, collectRolesFromChunks(textChunks))
	})

	t.Run("first_event_text_delta", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		state.Model = "gpt-5.4"

		chunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:  "response.output_text.delta",
			Delta: "hello",
		}, state)
		require.Len(t, chunks, 1)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(chunks))
		raw, err := json.Marshal(chunks[0])
		require.NoError(t, err)
		require.Contains(t, string(raw), `"role":"assistant"`)
		require.Contains(t, string(raw), `"content":"hello"`)
	})

	t.Run("empty_completion_without_created_or_deltas", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		state.IncludeUsage = true

		chunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type: "response.completed",
			Response: &ResponsesResponse{
				ID:     "resp_direct_done",
				Model:  "gpt-5.4",
				Status: "completed",
				Usage:  &ResponsesUsage{InputTokens: 3, OutputTokens: 0, TotalTokens: 3},
			},
		}, state)
		require.Len(t, chunks, 2)
		assert.Equal(t, "resp_direct_done", chunks[0].ID)
		assert.Equal(t, "gpt-5.4", chunks[0].Model)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(chunks))
		require.NotNil(t, chunks[0].Choices[0].FinishReason)
		assert.Equal(t, "stop", *chunks[0].Choices[0].FinishReason)
		require.NotNil(t, chunks[1].Usage)
	})

	t.Run("empty_finalize_without_created_or_deltas", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		state.Model = "gpt-5.4"

		chunks := FinalizeResponsesChatStream(state)
		require.Len(t, chunks, 1)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(chunks))
	})

	t.Run("response_created_dedupes_role", func(t *testing.T) {
		state := NewResponsesEventToChatState()
		var all []ChatCompletionsChunk
		all = append(all, ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:     "response.created",
			Response: &ResponsesResponse{ID: "resp_c", Model: "gpt-5.4"},
		}, state)...)
		all = append(all, ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:  "response.reasoning_summary_text.delta",
			Delta: "think",
		}, state)...)
		all = append(all, ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:        "response.output_item.added",
			OutputIndex: 1,
			Item:        &ResponsesOutput{Type: "function_call", CallID: "call_x", Name: "fn"},
		}, state)...)
		all = append(all, ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type:     "response.completed",
			Response: &ResponsesResponse{Status: "completed"},
		}, state)...)
		assert.Equal(t, []string{"assistant"}, collectRolesFromChunks(all))
	})
}
