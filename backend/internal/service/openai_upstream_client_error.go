package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// openAIUpstreamClientErrorFallbackType 是上游没给 error.type 时的兜底值。
// 与 handleCompatErrorResponse 对 400 的取值保持一致。
const openAIUpstreamClientErrorFallbackType = "invalid_request_error"

// openAIUpstreamClientErrorFallbackMessage 是上游连 message 都没给时的兜底文案。
// 仍然比 "Upstream request failed" 明确：它说明拒绝来自请求本身，而不是链路故障。
const openAIUpstreamClientErrorFallbackMessage = "Upstream rejected the request"

// isOpenAIDeterministicClientError 判断上游状态码是否表示「请求本身非法」。
//
// 只认 400：同一份请求体换任何账号、重试多少次都会得到同样的结果。
//   - 401/402/403 是网关运营方的凭据/账单问题，继续包成 502，不向客户端暴露上游账号状态。
//   - 404/405 既可能是模型不存在，也可能是上游 base_url 配错，同属运营方问题，保持现状。
//   - 429 已有独立分支映射成 429。
//   - 413 在更上面就按 request-body-too-large 走 failover 了。
func isOpenAIDeterministicClientError(statusCode int) bool {
	return statusCode == http.StatusBadRequest
}

// writeOpenAIUpstreamClientError 以 OpenAI 错误体形状回写确定性客户端错误。
//
// 保留上游的 type/code/param：客户端靠 param 定位是哪个字段非法（上游会给出形如
// input[8].tools[1].tools[2].parameters 的路径），靠 code 判断是否值得重试。归一成
// {type:"upstream_error", message:"Upstream request failed"} 会把这些信息全部抹掉。
//
// upstreamMsg 由调用方传入，调用方已做过 sanitizeUpstreamErrorMessage 与
// redactAgentIdentitySensitiveBody；这里不重复清洗，也不回落读取原始 body 的
// message，避免绕开那两道脱敏。
// writeOpenAIContextLengthExceededError writes the OpenAI Responses shape for a
// prompt that does not fit the model's context window, so clients can tell it
// apart from other rejected requests (for example to compact and resend).
func writeOpenAIContextLengthExceededError(c *gin.Context, statusCode int, message string) {
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    "invalid_request_error",
			"code":    "context_length_exceeded",
			"message": message,
		},
	})
}

func writeOpenAIUpstreamClientError(c *gin.Context, statusCode int, body []byte, upstreamMsg string) {
	errType := strings.TrimSpace(gjson.GetBytes(body, "error.type").String())
	if errType == "" {
		errType = openAIUpstreamClientErrorFallbackType
	}
	code := strings.TrimSpace(extractUpstreamErrorCode(body))
	param := strings.TrimSpace(gjson.GetBytes(body, "error.param").String())
	message := strings.TrimSpace(upstreamMsg)
	if message == "" {
		message = openAIUpstreamClientErrorFallbackMessage
	}
	writeOpenAIErrorResponseAware(c, statusCode, errType, code, param, message)
}

// ClearUncommittedOpenAISSEHeaders strips stale SSE headers when a prior
// streaming attempt failed before committing bytes and the gateway is writing a
// normal JSON error response instead.
func ClearUncommittedOpenAISSEHeaders(c *gin.Context) {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return
	}
	header := c.Writer.Header()
	if strings.Contains(strings.ToLower(header.Get("Content-Type")), "text/event-stream") {
		header.Del("Content-Type")
		header.Del("Cache-Control")
		header.Del("Connection")
		header.Del("X-Accel-Buffering")
	}
}

func isOpenAIChatCompletionsInbound(c *gin.Context) bool {
	if c == nil {
		return false
	}
	p := strings.TrimRight(strings.TrimSpace(c.FullPath()), "/")
	if p == "" && c.Request != nil && c.Request.URL != nil {
		p = strings.TrimRight(strings.TrimSpace(c.Request.URL.Path), "/")
	}
	return strings.HasSuffix(p, "/chat/completions")
}

// SanitizeOpenAICapacityShedClientCode rewrites upstream capacity-shedding
// codes to a client-retryable error code while preserving non-shed codes such as
// rate_limit_exceeded.
func SanitizeOpenAICapacityShedClientCode(code string) string {
	trimmed := strings.TrimSpace(code)
	switch strings.ToLower(trimmed) {
	case "server_is_overloaded", "slow_down":
		return openAICapacityShedRetryableClientCode
	default:
		return trimmed
	}
}

// ConsumeOpenAISSECommitted atomically stops any request-level keepalive first
// (establishing happens-before with the keepalive goroutine) and then reports
// whether HTTP 200 text/event-stream headers/bytes have already been committed.
func ConsumeOpenAISSECommitted(c *gin.Context) bool {
	if c == nil {
		return false
	}
	keepaliveCommitted := StopOpenAICompactSSEKeepaliveCommitted(c)
	if keepaliveCommitted || IsOpenAISSECommitted(c) {
		return true
	}
	if c.Writer != nil && c.Writer.Written() &&
		strings.Contains(strings.ToLower(c.Writer.Header().Get("Content-Type")), "text/event-stream") {
		MarkOpenAISSECommitted(c)
		return true
	}
	return false
}

// WriteOpenAIChatCompletionsSSEError writes exactly one Chat Completions SSE
// terminal error frame (data: {"error":...}\n\ndata: [DONE]\n\n) onto an already
// committed HTTP 200 SSE stream and marks terminal error delivery complete.
func WriteOpenAIChatCompletionsSSEError(c *gin.Context, statusCode int, errType, errCode, param, message string) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	StopOpenAICompactSSEKeepaliveCommitted(c)
	if IsOpenAISSETerminalErrorDelivered(c) {
		return false
	}
	MarkResponseCommitted(c)
	MarkOpenAISSECommitted(c)
	MarkOpenAISSETerminalErrorDelivered(c)

	errType = firstNonEmpty(strings.TrimSpace(errType), "upstream_error")
	errCode = SanitizeOpenAICapacityShedClientCode(errCode)
	param = strings.TrimSpace(param)
	message = sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
	if message == "" {
		message = "Upstream request failed"
	}
	MarkOpsStreamError(c, errType, message, statusCode)

	errorPayload := gin.H{
		"type":    errType,
		"message": message,
	}
	if errCode != "" {
		errorPayload["code"] = errCode
	}
	if param != "" {
		errorPayload["param"] = param
	}
	payload, err := json.Marshal(gin.H{"error": errorPayload})
	if err != nil {
		payload = []byte(`{"error":{"type":"upstream_error","message":"Upstream request failed"}}`)
	}
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\ndata: [DONE]\n\n", payload); err != nil {
		_ = c.Error(err)
		return false
	}
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return true
}

func writeOpenAIErrorResponseAware(c *gin.Context, statusCode int, errType, errCode, param, message string) {
	if c == nil {
		return
	}
	errType = firstNonEmpty(strings.TrimSpace(errType), "upstream_error")
	errCode = strings.TrimSpace(errCode)
	param = strings.TrimSpace(param)
	if ConsumeOpenAISSECommitted(c) {
		if IsOpenAISSETerminalErrorDelivered(c) {
			return
		}
		if isOpenAIChatCompletionsInbound(c) {
			WriteOpenAIChatCompletionsSSEError(c, statusCode, errType, errCode, param, message)
			return
		}
		code := SanitizeOpenAICapacityShedClientCode(errCode)
		if code == "" {
			code = SanitizeOpenAICapacityShedClientCode(errType)
		}
		cleanMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
		if cleanMsg == "" {
			cleanMsg = "Upstream request failed"
		}
		writeOpenAICompactSSEFailureEvent(c, statusCode, errType, code, cleanMsg)
		return
	}

	ClearUncommittedOpenAISSEHeaders(c)
	MarkResponseCommitted(c)
	errorPayload := gin.H{
		"type":    errType,
		"message": message,
	}
	if errCode != "" {
		errorPayload["code"] = errCode
	}
	if param != "" {
		errorPayload["param"] = param
	}
	c.JSON(statusCode, gin.H{"error": errorPayload})
}

// WriteOpenAIUpstreamClientError preserves a structured deterministic upstream
// client error when the handler has exhausted all eligible accounts.
func WriteOpenAIUpstreamClientError(c *gin.Context, statusCode int, body []byte, upstreamMsg string) {
	writeOpenAIUpstreamClientError(c, statusCode, body, upstreamMsg)
}
