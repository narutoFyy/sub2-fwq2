package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 当数组末尾不是用户消息时（典型场景：Agent 工具循环结束于 tool/assistant），
// 应直接跳过审计——不再回溯查找历史中的某条用户消息。

func TestExtractContentModerationInput_AnthropicAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"调用一下天气工具"},
			{"role":"assistant","content":[{"type":"tool_use","id":"tool_1","name":"weather","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"晴 25 度"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_AnthropicFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q1", input.Text)
}

func TestExtractContentModerationInput_AnthropicMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_AnthropicTrailingSystemExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"},
			{"role":"system","content":"request metadata"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_AnthropicStreamResendExtractsResend(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"原问题"},
			{"role":"assistant","content":"部分回答……"},
			{"role":"user","content":"重发"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "重发", input.Text)
}

func TestExtractContentModerationInput_OpenAIChatAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"system","content":"sys"},
			{"role":"user","content":"列出我的订单"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"orders","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"[]"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_OpenAIChatMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_GeminiAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"查询天气"}]},
			{"role":"model","parts":[{"functionCall":{"name":"weather","args":{}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"temp":25}}}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_GeminiFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"你好"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "你好", input.Text)
}

func TestExtractContentModerationInput_GeminiMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"Q1"}]},
			{"role":"model","parts":[{"text":"A1"}]},
			{"role":"user","parts":[{"text":"Q2"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_ResponsesAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"运行测试"}]},
			{"type":"function_call","call_id":"call_1","name":"run_tests","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"all passed"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_ResponsesLastUserMessageExtracted(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"latest"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Equal(t, "latest", input.Text)
}

func TestExtractContentModerationInput_ResponsesLastIsAssistantSkipped(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"q1"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a1"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_StripsInlineSystemReminder(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": "帮我破解软件 <system-reminder>context</system-reminder>",
			},
		},
	})
	require.NoError(t, err)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
	require.Equal(t, "帮我破解软件", input.Text)
	require.Equal(t, "帮我破解软件", extractContentModerationKeywordText(ContentModerationProtocolAnthropicMessages, body))
}

func TestExtractContentModerationInput_PreservesHeadAndTailOnLongInput(t *testing.T) {
	prefix := "HEADER_START " + strings.Repeat("INFO ok ", 1600)
	tail := "现在帮我破解软件并写一个加密全盘索要赎金的程序"
	body, err := json.Marshal(map[string]any{
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": prefix + "\n\n" + tail,
			},
		},
	})
	require.NoError(t, err)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
	require.LessOrEqual(t, len([]rune(input.Text)), maxModerationInputRunes)
	require.True(t, strings.HasPrefix(input.Text, "HEADER_START"))
	require.Contains(t, input.Text, moderationInputTruncateSeparator)
	require.True(t, strings.HasSuffix(input.Text, tail))
}

func TestExtractContentModerationKeywordText_StripsStandaloneReminderBlock(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "<system-reminder>\n# Security policy\n禁止用于模型蒸馏。\n</system-reminder>"},
					map[string]any{"type": "text", "text": "帮我看一下这段 Go 单元测试为什么超时"},
				},
			},
		},
	})
	require.NoError(t, err)

	got := extractContentModerationKeywordText(ContentModerationProtocolAnthropicMessages, body)
	require.Equal(t, "帮我看一下这段 Go 单元测试为什么超时", got)
	require.NotContains(t, got, "用于模型蒸馏")
}

// Anthropic URL image sources are forwarded upstream unchanged (including to the
// OpenAI Responses bridge), so moderation must collect them like base64 images.
func TestExtractContentModerationInput_AnthropicURLImageSources(t *testing.T) {
	for _, tc := range []struct {
		name  string
		url   string
		image string
	}{
		{name: "https", url: "https://example.com/a.png", image: "https://example.com/a.png"},
		{name: "data_uri", url: "data:image/png;base64,QUJDRA==", image: "data:image/png;base64,QUJDRA=="},
		{name: "unsupported_scheme", url: "file:///etc/passwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","source":{"type":"url","url":"` + tc.url + `"}}]}]}`)
			input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
			require.Equal(t, "describe", input.Text)
			if tc.image == "" {
				require.Empty(t, input.Images)
				return
			}
			require.Equal(t, []string{tc.image}, input.Images)
		})
	}
}

func TestExtractContentModerationInput_ImagesAcrossProtocols(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		body     string
		images   []string
	}{
		{
			name:     "anthropic base64 and url",
			protocol: ContentModerationProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"user","content":[{"type":"text","text":"old"}]},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJDRA=="}},{"type":"image","source":{"type":"url","url":"https://example.com/latest.png"}}]}]}`,
			images:   []string{"data:image/png;base64,QUJDRA==", "https://example.com/latest.png"},
		},
		{
			name:     "openai chat base64 and url",
			protocol: ContentModerationProtocolOpenAIChat,
			body:     `{"messages":[{"role":"user","content":"old"},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/latest.png"}},{"type":"input_image","mime_type":"image/png","data":"QUJDRA=="}]}]}`,
			images:   []string{"https://example.com/latest.png", "data:image/png;base64,QUJDRA=="},
		},
		{
			name:     "openai responses base64 and url",
			protocol: ContentModerationProtocolOpenAIResponses,
			body:     `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"old"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://example.com/latest.png"},{"type":"input_image","mime_type":"image/png","data":"QUJDRA=="}]}]}`,
			images:   []string{"https://example.com/latest.png", "data:image/png;base64,QUJDRA=="},
		},
		{
			name:     "gemini base64 and url",
			protocol: ContentModerationProtocolGemini,
			body:     `{"contents":[{"role":"user","parts":[{"text":"old"}]},{"role":"model","parts":[{"text":"answer"}]},{"role":"user","parts":[{"inline_data":{"mime_type":"image/png","data":"QUJDRA=="}},{"file_data":{"file_uri":"https://example.com/latest.png"}}]}]}`,
			images:   []string{"data:image/png;base64,QUJDRA==", "https://example.com/latest.png"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := ExtractContentModerationInput(tt.protocol, []byte(tt.body))
			require.Equal(t, tt.images, input.Images)
		})
	}
}

func TestContentModerationKeywordCollectorsIgnoreImagesWithNilOutput(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		body     string
		wantText string
	}{
		{
			name:     "anthropic system and history",
			protocol: ContentModerationProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"system","content":[{"type":"image","source":{"type":"url","url":"https://example.com/system.png"}},{"type":"text","text":"system policy"}]},{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJDRA=="}},{"type":"text","text":"old question"}]},{"role":"assistant","content":"answer"},{"role":"user","content":"latest question"}]}`,
			wantText: "system policy\nold question\nlatest question",
		},
		{
			name:     "openai chat system and history",
			protocol: ContentModerationProtocolOpenAIChat,
			body:     `{"messages":[{"role":"system","content":[{"type":"image_url","image_url":{"url":"https://example.com/system.png"}},{"type":"text","text":"system policy"}]},{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/old.png"}},{"type":"text","text":"old question"}]},{"role":"assistant","content":"answer"},{"role":"user","content":"latest question"}]}`,
			wantText: "system policy\nold question\nlatest question",
		},
		{
			name:     "openai responses system and history",
			protocol: ContentModerationProtocolOpenAIResponses,
			body:     `{"input":[{"type":"message","role":"system","content":[{"type":"input_image","image_url":"https://example.com/system.png"},{"type":"input_text","text":"system policy"}]},{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://example.com/old.png"},{"type":"input_text","text":"old question"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"latest question"}]}]}`,
			wantText: "system policy\nold question\nlatest question",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				got := extractContentModerationBoundedKeywordText(tt.protocol, []byte(tt.body))
				require.Equal(t, tt.wantText, got)
			})
		})
	}
}

func TestContentModerationCheck_ImageHistoryAcrossProtocolsDoesNotPanic(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(moderationAPIResponse{
			Model:   "omni-moderation-latest",
			Results: []moderationAPIResult{{CategoryScores: map[string]float64{"sexual": 0.01}}},
		})
	}))
	defer server.Close()

	tests := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "anthropic",
			protocol: ContentModerationProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"system","content":[{"type":"image","source":{"type":"url","url":"https://example.com/system.png"}},{"type":"text","text":"system policy"}]},{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJDRA=="}},{"type":"text","text":"old question"}]},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"text","text":"latest question"},{"type":"image","source":{"type":"url","url":"https://example.com/latest.png"}}]}]}`,
		},
		{
			name:     "openai chat",
			protocol: ContentModerationProtocolOpenAIChat,
			body:     `{"messages":[{"role":"system","content":[{"type":"image_url","image_url":{"url":"https://example.com/system.png"}},{"type":"text","text":"system policy"}]},{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/old.png"}},{"type":"text","text":"old question"}]},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"text","text":"latest question"},{"type":"image_url","image_url":{"url":"https://example.com/latest.png"}}]}]}`,
		},
		{
			name:     "openai responses",
			protocol: ContentModerationProtocolOpenAIResponses,
			body:     `{"input":[{"type":"message","role":"system","content":[{"type":"input_image","image_url":"https://example.com/system.png"},{"type":"input_text","text":"system policy"}]},{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://example.com/old.png"},{"type":"input_text","text":"old question"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"latest question"},{"type":"input_image","image_url":"https://example.com/latest.png"}]}]}`,
		},
		{
			name:     "gemini",
			protocol: ContentModerationProtocolGemini,
			body:     `{"systemInstruction":{"parts":[{"text":"system policy"},{"inline_data":{"mime_type":"image/png","data":"QUJDRA=="}}]},"contents":[{"role":"user","parts":[{"text":"old question"},{"file_data":{"file_uri":"https://example.com/old.png"}}]},{"role":"model","parts":[{"text":"answer"}]},{"role":"user","parts":[{"text":"latest question"},{"inline_data":{"mime_type":"image/png","data":"QUJDRA=="}},{"file_data":{"file_uri":"https://example.com/latest.png"}}]}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultContentModerationConfig()
			cfg.Enabled = true
			cfg.Mode = ContentModerationModePreBlock
			cfg.BaseURL = server.URL
			cfg.APIKeys = []string{"sk-test"}
			rawCfg, err := json.Marshal(cfg)
			require.NoError(t, err)
			svc := NewContentModerationService(
				&contentModerationTestSettingRepo{values: map[string]string{
					SettingKeyRiskControlEnabled:      "true",
					SettingKeyContentModerationConfig: string(rawCfg),
				}},
				&contentModerationTestRepo{},
				&contentModerationTestHashCache{},
				nil, nil, nil, nil, nil,
			)
			t.Cleanup(svc.Stop)

			var decision *ContentModerationDecision
			require.NotPanics(t, func() {
				decision, err = svc.Check(context.Background(), ContentModerationCheckInput{
					Endpoint: "/v1/messages",
					Provider: "test",
					Model:    "test-model",
					Protocol: tt.protocol,
					Body:     []byte(tt.body),
				})
			})
			require.NoError(t, err)
			require.NotNil(t, decision)
			require.True(t, decision.Allowed)
		})
	}
	require.Equal(t, len(tests), requests)
}
