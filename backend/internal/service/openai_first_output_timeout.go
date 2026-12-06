package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	openAIFirstOutputStageMemoryLimit        = 64 * 1024
	openAIFirstOutputStageMaxBytes           = 8 * 1024 * 1024
	openAIFirstOutputScannerFramingAllowance = 64
	openAIFirstOutputGuardQueueSize          = 1
	openAIDefaultStreamQueueSize             = 16
)

var (
	errOpenAIFirstOutputStageLimit   = errors.New("openai first-output staging limit exceeded")
	errOpenAIFirstOutputScannerLimit = errors.New("openai pre-output scanner token limit exceeded")
)

type openAIFirstOutputStage struct {
	limit      int64
	size       int64
	memory     bytes.Buffer
	tempFile   *os.File
	tempPath   string
	createTemp func() (*os.File, error)
	removeFile func(string) error
	memoryOnly bool
	cleanupErr error
	closed     bool
}

func newOpenAIFirstOutputStage(limit int64) *openAIFirstOutputStage {
	if limit < 1 {
		limit = 1
	}
	return &openAIFirstOutputStage{
		limit:      limit,
		createTemp: func() (*os.File, error) { return os.CreateTemp("", "sub2api-openai-first-output-*") },
		removeFile: os.Remove,
		memoryOnly: runtime.GOOS == "windows",
	}
}

func newDefaultOpenAIFirstOutputStage() *openAIFirstOutputStage {
	return newOpenAIFirstOutputStage(openAIFirstOutputStageMaxBytes)
}

func openAIFirstOutputEventQueueSize(guardFirstOutput bool) int {
	if guardFirstOutput {
		return openAIFirstOutputGuardQueueSize
	}
	return openAIDefaultStreamQueueSize
}

func openAIFirstOutputSingleEventMaxBytes(cfg *config.Config, maxLineSize int) int {
	limit := openAIFirstOutputStageMaxBytes + openAIFirstOutputScannerFramingAllowance
	if maxLineSize > 0 && maxLineSize < limit {
		limit = maxLineSize
	}
	if cfg != nil && cfg.Gateway.SSEEventMaxBytes > 0 && cfg.Gateway.SSEEventMaxBytes < int64(limit) {
		limit = int(cfg.Gateway.SSEEventMaxBytes)
	}
	if limit < 1 {
		limit = 1
	}
	return limit
}

func openAIFirstOutputDynamicScanLines(guardActive *atomic.Bool) bufio.SplitFunc {
	var eventBytes int64
	return func(data []byte, atEOF bool) (advance int, token []byte, err error) {
		advance, token, err = bufio.ScanLines(data, atEOF)
		if err != nil {
			return advance, token, err
		}
		limit := int64(openAIFirstOutputStageMaxBytes + openAIFirstOutputScannerFramingAllowance)
		if token == nil {
			if guardActive != nil && guardActive.Load() {
				// At or above the limit with no delimiter, another byte would necessarily
				// exceed the single pre-output event budget before the event ends.
				if eventBytes+int64(len(data)) >= limit {
					return 0, nil, errOpenAIFirstOutputScannerLimit
				}
			}
			return advance, token, nil
		}
		if len(bytes.TrimRight(token, "\r\n")) == 0 {
			eventBytes = 0
			return advance, token, nil
		}
		if guardActive != nil && guardActive.Load() {
			if int64(len(token)) > limit || int64(advance) > limit-eventBytes {
				return 0, nil, errOpenAIFirstOutputScannerLimit
			}
		}
		eventBytes += int64(advance)
		return advance, token, nil
	}
}

func (s *openAIFirstOutputStage) Buffered() int64 {
	if s == nil {
		return 0
	}
	return s.size
}

// openAICompactStageBuffer buffers raw pre-output SSE bytes in a single compact
// byte slice whose capacity is hard-capped at maxBytes, tracking complete SSE
// event boundaries via eventStart.
type openAICompactStageBuffer struct {
	data       []byte
	eventStart int
	maxBytes   int
}

func (b *openAICompactStageBuffer) len() int {
	if b == nil {
		return 0
	}
	return len(b.data)
}

func (b *openAICompactStageBuffer) cap() int {
	if b == nil {
		return 0
	}
	return cap(b.data)
}

func (b *openAICompactStageBuffer) hasCompletedEvents() bool {
	return b != nil && b.eventStart > 0
}

func (b *openAICompactStageBuffer) wouldOverflow(incoming int) bool {
	if b == nil || b.maxBytes <= 0 {
		return false
	}
	return incoming > b.maxBytes-len(b.data)
}

func (b *openAICompactStageBuffer) isFull() bool {
	return b != nil && b.maxBytes > 0 && len(b.data) >= b.maxBytes
}

func (b *openAICompactStageBuffer) ensureCapacity(need int) {
	if need <= cap(b.data) {
		return
	}
	target := cap(b.data) * 2
	if target < 4096 {
		target = 4096
	}
	if target < need {
		target = need
	}
	if b.maxBytes > 0 && target > b.maxBytes {
		target = b.maxBytes
	}
	if target < need {
		target = need
	}
	grown := make([]byte, len(b.data), target)
	copy(grown, b.data)
	b.data = grown
}

func (b *openAICompactStageBuffer) appendLine(line string) {
	b.ensureCapacity(len(b.data) + len(line) + 1)
	b.data = append(b.data, line...)
	b.data = append(b.data, '\n')
}

func (b *openAICompactStageBuffer) markEventComplete() {
	b.eventStart = len(b.data)
}

func (b *openAICompactStageBuffer) bytes() []byte {
	return b.data
}

func (b *openAICompactStageBuffer) completedBytes() []byte {
	if b.eventStart <= 0 {
		return nil
	}
	return b.data[:b.eventStart]
}

func (b *openAICompactStageBuffer) currentEventBytes() []byte {
	if b.eventStart >= len(b.data) {
		return nil
	}
	return b.data[b.eventStart:]
}

func (b *openAICompactStageBuffer) currentEventLen() int {
	if b == nil || b.eventStart >= len(b.data) {
		return 0
	}
	return len(b.data) - b.eventStart
}

func (b *openAICompactStageBuffer) shiftCurrentEventToFront() {
	if b == nil || b.eventStart <= 0 {
		return
	}
	tailLen := len(b.data) - b.eventStart
	if tailLen > 0 {
		copy(b.data[:tailLen], b.data[b.eventStart:])
	}
	b.data = b.data[:tailLen]
	b.eventStart = 0
}

func (b *openAICompactStageBuffer) release() {
	b.data = nil
	b.eventStart = 0
}

func (s *openAIFirstOutputStage) WillExceedLimit(incoming int) bool {
	if s == nil || s.closed {
		return false
	}
	return int64(incoming) > s.limit-s.size
}

// CommitPrefixTo copies prefixBytes (complete staged SSE events) to dst,
// returns any trailing partial event bytes beyond prefixBytes, and closes the stage.
func (s *openAIFirstOutputStage) CommitPrefixTo(dst io.Writer, prefixBytes int64) ([]byte, error) {
	if s == nil || s.closed {
		return nil, os.ErrClosed
	}
	if prefixBytes < 0 {
		prefixBytes = 0
	}
	if prefixBytes > s.size {
		prefixBytes = s.size
	}
	tailLen := s.size - prefixBytes
	var tail []byte
	if tailLen > 0 {
		tail = make([]byte, tailLen)
	}
	if s.tempFile == nil {
		data := s.memory.Bytes()
		if prefixBytes > 0 {
			if _, err := io.Copy(dst, bytes.NewReader(data[:prefixBytes])); err != nil {
				_ = s.Close()
				return nil, err
			}
		}
		if tailLen > 0 {
			copy(tail, data[prefixBytes:s.size])
		}
	} else {
		if _, err := s.tempFile.Seek(0, io.SeekStart); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("seek first-output spool: %w", err)
		}
		if prefixBytes > 0 {
			if _, err := io.CopyN(dst, s.tempFile, prefixBytes); err != nil {
				_ = s.Close()
				return nil, err
			}
		}
		if tailLen > 0 {
			if _, err := io.ReadFull(s.tempFile, tail); err != nil {
				_ = s.Close()
				return nil, fmt.Errorf("read first-output staging tail: %w", err)
			}
		}
	}
	if err := s.Close(); err != nil {
		s.cleanupErr = errors.Join(s.cleanupErr, err)
	}
	return tail, nil
}

func (s *openAIFirstOutputStage) WriteString(value string) (int, error) {
	if err := s.prepareWrite(len(value)); err != nil {
		return 0, err
	}
	var n int
	var err error
	if s.tempFile == nil {
		n, err = s.memory.WriteString(value)
	} else {
		n, err = io.WriteString(s.tempFile, value)
	}
	s.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write first-output stage: %w", err)
	}
	return n, nil
}

func (s *openAIFirstOutputStage) Write(p []byte) (int, error) {
	if err := s.prepareWrite(len(p)); err != nil {
		return 0, err
	}
	var n int
	var err error
	if s.tempFile == nil {
		n, err = s.memory.Write(p)
	} else {
		n, err = s.tempFile.Write(p)
	}
	s.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write first-output stage: %w", err)
	}
	return n, nil
}

func (s *openAIFirstOutputStage) prepareWrite(incoming int) error {
	if s == nil || s.closed {
		return os.ErrClosed
	}
	if int64(incoming) > s.limit-s.size {
		return fmt.Errorf("%w: buffered=%d incoming=%d limit=%d", errOpenAIFirstOutputStageLimit, s.size, incoming, s.limit)
	}
	if s.tempFile != nil || s.memoryOnly || s.size+int64(incoming) <= openAIFirstOutputStageMemoryLimit {
		return nil
	}
	file, err := s.createTemp()
	if err != nil {
		// Unavailable temporary storage must not fail an otherwise valid stream.
		// Keep buffering in memory under the same stage limit.
		s.memoryOnly = true
		return nil
	}
	path := file.Name()
	// Unlink before writing any request data. Unix keeps the file descriptor
	// readable, while crashes and SIGKILL cannot leave a named plaintext spool.
	if unlinkErr := s.removeFile(path); unlinkErr != nil {
		closeErr := file.Close()
		removeErr := s.removeFile(path)
		if errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
		s.memoryOnly = true
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			s.tempPath = path
		}
		s.cleanupErr = errors.Join(
			s.cleanupErr,
			fmt.Errorf("unlink first-output spool before use: %w", unlinkErr),
			closeErr,
			removeErr,
		)
		return nil
	}
	if _, err := file.Write(s.memory.Bytes()); err != nil {
		_ = file.Close()
		return fmt.Errorf("initialize first-output spool: %w", err)
	}
	s.tempFile = file
	s.tempPath = path
	s.memory.Reset()
	return nil
}

func (s *openAIFirstOutputStage) CommitTo(dst io.Writer) error {
	if s == nil || s.closed {
		return os.ErrClosed
	}
	var copyErr error
	if s.tempFile == nil {
		if _, err := io.Copy(dst, bytes.NewReader(s.memory.Bytes())); err != nil {
			copyErr = err
		}
	} else {
		if _, err := s.tempFile.Seek(0, io.SeekStart); err != nil {
			copyErr = fmt.Errorf("seek first-output spool: %w", err)
		} else if _, err := io.CopyN(dst, s.tempFile, s.size); err != nil {
			copyErr = err
		}
	}
	if err := s.Close(); err != nil {
		if copyErr != nil {
			return errors.Join(copyErr, err)
		}
		// Delivery succeeded. Preserve cleanup failures for the handler's deferred
		// cleanup/logging pass instead of turning committed bytes into a stream error.
		s.cleanupErr = errors.Join(s.cleanupErr, err)
	}
	return copyErr
}

func (s *openAIFirstOutputStage) Close() error {
	if s == nil {
		return nil
	}
	if s.closed && s.tempFile == nil && s.tempPath == "" && s.cleanupErr == nil {
		return nil
	}
	s.closed = true
	s.size = 0
	s.memory.Reset()
	closeErr := s.cleanupErr
	s.cleanupErr = nil
	if s.tempFile != nil {
		closeErr = errors.Join(closeErr, s.tempFile.Close())
		s.tempFile = nil
	}
	if s.tempPath != "" {
		removeErr := s.removeFile(s.tempPath)
		if removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			s.tempPath = ""
		} else {
			closeErr = errors.Join(closeErr, removeErr)
		}
	}
	return closeErr
}

func (s *OpenAIGatewayService) openAIFirstOutputTimeout(reasoningEffort string) time.Duration {
	if s == nil || s.cfg == nil || s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds <= 0 {
		return 0
	}
	seconds := s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds
	switch strings.ToLower(strings.TrimSpace(reasoningEffort)) {
	case "high", "xhigh", "max":
		if override := s.cfg.Gateway.OpenAIHighEffortFirstOutputTimeoutSeconds; override > 0 {
			seconds = override
		}
	}
	return time.Duration(seconds) * time.Second
}

// newOpenAIFirstOutputTimeoutError records the timeout as an upstream attempt
// and returns the failover error. proxyID/proxyName are supplied by the caller
// because the same deadline is enforced over HTTP and WebSocket transports,
// whose direct-route semantics differ (see opsUpstreamWSProxyAttribution).
func (s *OpenAIGatewayService) newOpenAIFirstOutputTimeoutError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	proxyID *int64,
	proxyName string,
	startTime time.Time,
	originalModel string,
	reasoningEffort string,
	timeout time.Duration,
	phase string,
	responseHeaders http.Header,
) *UpstreamFailoverError {
	elapsed := time.Since(startTime)
	logger.LegacyPrintf(
		"service.openai_gateway",
		"OpenAI first output timeout: account=%d model=%s effort=%s phase=%s elapsed=%s limit=%s",
		account.ID, originalModel, reasoningEffort, phase, elapsed, timeout,
	)
	requestID := strings.TrimSpace(responseHeaders.Get("x-request-id"))
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:   proxyID,
		ProxyName: proxyName,
		Platform:  account.Platform, AccountID: account.ID, AccountName: account.Name,
		UpstreamStatusCode: http.StatusGatewayTimeout, UpstreamRequestID: requestID,
		Kind: "first_output_timeout", Message: "OpenAI upstream produced no semantic output before the deadline",
		Detail: fmt.Sprintf("phase=%s elapsed_ms=%d timeout_ms=%d", phase, elapsed.Milliseconds(), timeout.Milliseconds()),
	})
	if s.rateLimitService != nil {
		s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
	}
	return &UpstreamFailoverError{
		StatusCode:      http.StatusGatewayTimeout,
		ResponseBody:    []byte(`{"error":{"type":"first_output_timeout","message":"Upstream produced no output before the deadline"}}`),
		ResponseHeaders: responseHeaders.Clone(), SafeToFailoverAfterWrite: true,
	}
}

type openAIFirstOutputHeaderGuard struct {
	cancel  context.CancelFunc
	release context.CancelFunc
	timer   *time.Timer
	fired   chan struct{}
	once    sync.Once
}

func newOpenAIFirstOutputHeaderGuard(
	ctx context.Context,
	release context.CancelFunc,
	deadline time.Time,
) (context.Context, *openAIFirstOutputHeaderGuard) {
	guardedCtx, cancel := context.WithCancel(ctx)
	guard := &openAIFirstOutputHeaderGuard{cancel: cancel, release: release, fired: make(chan struct{})}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		remaining = time.Nanosecond
	}
	guard.timer = time.AfterFunc(remaining, func() {
		close(guard.fired)
		cancel()
	})
	return guardedCtx, guard
}

func (g *openAIFirstOutputHeaderGuard) stopHeaderWait() bool {
	if g.timer.Stop() {
		return false
	}
	<-g.fired
	return true
}

func (g *openAIFirstOutputHeaderGuard) close() {
	g.once.Do(func() {
		g.timer.Stop()
		g.cancel()
		g.release()
	})
}

type openAIRequestContextReadCloser struct {
	io.ReadCloser
	cleanup func()
	once    sync.Once
	err     error
}

func (r *openAIRequestContextReadCloser) Close() error {
	r.once.Do(func() {
		r.cleanup()
		r.err = r.ReadCloser.Close()
	})
	return r.err
}
