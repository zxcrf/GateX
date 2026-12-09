//go:build unit

package handler

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/lifecycle"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Graceful shutdown end to end: a real http.Server wrapped by the lifecycle
// coordinator, the real gateway handlers, and a slow streaming upstream that
// sends one chunk per second (max_tokens chunks). The shutdown is started 3s
// into a 20s stream with the same function main runs on SIGTERM.

const (
	shutdownTestChunkInterval = time.Second
	shutdownTestLongChunks    = 20
	shutdownTestShortChunks   = 1
	shutdownTestInputTokens   = 12
)

type shutdownTestProtocol struct {
	name     string
	path     string
	body     func(chunks int) string
	terminal string // success marker the client must see last
	// partialInput: input tokens the upstream has reported by the time a
	// stream is cut (see TestGracefulShutdown_TimeoutEndsStreamWithProtocolError).
	partialInput int
}

var shutdownTestProtocols = []shutdownTestProtocol{
	{
		name: "anthropic_messages",
		path: "/v1/messages",
		body: func(chunks int) string {
			return `{"model":"claude-sonnet-4.5","max_tokens":` + strconv.Itoa(chunks) + `,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
		},
		terminal:     "event: message_stop",
		partialInput: shutdownTestInputTokens,
	},
	{
		name: "openai_chat_completions",
		path: "/v1/chat/completions",
		body: func(chunks int) string {
			return `{"model":"deepseek-v4-flash","max_tokens":` + strconv.Itoa(chunks) + `,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
		},
		terminal: "data: [DONE]",
	},
}

// slowStreamUpstream writes max_tokens chunks, one per interval, in the
// protocol of the request path, then the protocol's terminal events.
func slowStreamUpstream(t *testing.T, interval time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		chunks := int(gjson.GetBytes(body, "max_tokens").Int())
		if chunks <= 0 {
			chunks = 1
		}
		anthropic := strings.HasSuffix(r.URL.Path, "/messages")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, canFlush := w.(http.Flusher)
		if !canFlush {
			t.Error("mock upstream: ResponseWriter is not a Flusher")
			return
		}
		write := func(s string) bool {
			if _, err := io.WriteString(w, s); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}
		if anthropic {
			write("event: message_start\n" +
				`data: {"type":"message_start","message":{"id":"msg_shutdown","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4.5","usage":{"input_tokens":` + strconv.Itoa(shutdownTestInputTokens) + `,"output_tokens":1}}}` + "\n\n" +
				"event: content_block_start\n" +
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n")
		}
		for i := 1; i <= chunks; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(interval):
			}
			var ok bool
			if anthropic {
				ok = write("event: content_block_delta\n" +
					`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"tok` + strconv.Itoa(i) + ` "}}` + "\n\n")
			} else {
				ok = write(`data: {"id":"chatcmpl-shutdown","object":"chat.completion.chunk","created":1,"model":"deepseek-v4-flash","choices":[{"index":0,"delta":{"content":"tok` + strconv.Itoa(i) + ` "},"finish_reason":null}]}` + "\n\n")
			}
			if !ok {
				return
			}
		}
		if anthropic {
			write("event: content_block_stop\n" +
				`data: {"type":"content_block_stop","index":0}` + "\n\n" +
				"event: message_delta\n" +
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":` + strconv.Itoa(chunks) + `}}` + "\n\n" +
				"event: message_stop\n" +
				`data: {"type":"message_stop"}` + "\n\n")
			return
		}
		write(`data: {"id":"chatcmpl-shutdown","object":"chat.completion.chunk","created":1,"model":"deepseek-v4-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
			`data: {"id":"chatcmpl-shutdown","object":"chat.completion.chunk","created":1,"model":"deepseek-v4-flash","choices":[],"usage":{"prompt_tokens":` + strconv.Itoa(shutdownTestInputTokens) + `,"completion_tokens":` + strconv.Itoa(chunks) + `,"total_tokens":` + strconv.Itoa(shutdownTestInputTokens+chunks) + `}}` + "\n\n" +
			"data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// lifecycleHTTPUpstream does real HTTP to the mock upstream and treats the
// response body like repository.httpUpstreamService.doUpstreamRequest does:
// refused once forced, body wrapped by the coordinator so Force ends it.
type lifecycleHTTPUpstream struct {
	service.HTTPUpstream
	lc     *lifecycle.Coordinator
	target *url.URL
	client *http.Client
	calls  atomic.Int32
}

func (u *lifecycleHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.do(req)
}

func (u *lifecycleHTTPUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.do(req)
}

func (u *lifecycleHTTPUpstream) do(req *http.Request) (*http.Response, error) {
	u.calls.Add(1)
	if err := u.lc.RefuseUpstream(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	out := req.Clone(ctx)
	out.URL.Scheme = u.target.Scheme
	out.URL.Host = u.target.Host
	out.Host = u.target.Host
	out.RequestURI = ""
	resp, err := u.client.Do(out)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = u.lc.WrapUpstreamBody(&shutdownTestCancelBody{ReadCloser: resp.Body, cancel: cancel}, cancel)
	return resp, nil
}

type shutdownTestCancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *shutdownTestCancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

type shutdownHarness struct {
	lc          *lifecycle.Coordinator
	srv         *http.Server
	baseURL     string
	addr        string
	upstream    *lifecycleHTTPUpstream
	pool        *service.UsageRecordWorkerPool
	usageLogs   chan *service.UsageLog
	billingRepo *compatStreamUsageBillingRepo
	serveErr    chan error
}

func newShutdownHarness(t *testing.T) *shutdownHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	mock := slowStreamUpstream(t, shutdownTestChunkInterval)
	target, err := url.Parse(mock.URL)
	require.NoError(t, err)

	h := &shutdownHarness{
		lc:          lifecycle.New(),
		usageLogs:   make(chan *service.UsageLog, 16),
		billingRepo: &compatStreamUsageBillingRepo{},
		serveErr:    make(chan error, 1),
	}
	h.upstream = &lifecycleHTTPUpstream{lc: h.lc, target: target, client: &http.Client{Transport: &http.Transport{}}}
	h.pool = service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
		WorkerCount: 2, QueueSize: 16, TaskTimeout: 5 * time.Second, OverflowPolicy: "drop",
	})
	t.Cleanup(h.pool.Stop)
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: h.usageLogs}
	billingCache := service.NewBillingCacheService(newHandlerInflightCache(100), nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)

	// Anthropic /v1/messages through GatewayHandler.
	anthropicGroupID := int64(9600)
	anthropicGroup := &service.Group{ID: anthropicGroupID, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1}
	anthropicAccount := &service.Account{
		ID: 9601, Name: "shutdown-anthropic", Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 10,
		Credentials:   map[string]any{"api_key": "test-key"},
		AccountGroups: []service.AccountGroup{{AccountID: 9601, GroupID: anthropicGroupID}},
	}
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{anthropicAccount}}, nil, nil, nil, nil)
	gw := service.NewGatewayService(
		nil, &fakeGroupRepo{group: anthropicGroup}, usageRepo, h.billingRepo, nil, nil, nil, nil, cfg,
		snapshot, nil, service.NewBillingService(cfg, nil), nil, nil, nil, h.upstream,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	gatewayHandler := &GatewayHandler{
		gatewayService: gw, billingCacheService: billingCache, cfg: cfg, maxAccountSwitches: 1,
		usageRecordWorkerPool: h.pool,
		concurrencyHelper:     NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0),
	}
	anthropicKey := &service.APIKey{ID: 9602, UserID: 9603, GroupID: &anthropicGroupID, Group: anthropicGroup, User: &service.User{ID: 9603, Balance: 100}}

	// OpenAI-compatible /v1/chat/completions through OpenAIGatewayHandler: a
	// DeepSeek API key account speaking native Chat Completions (raw path).
	chatGroupID := int64(9700)
	chatGroup := &service.Group{ID: chatGroupID, Hydrated: true, Platform: service.PlatformDeepseek, Status: service.StatusActive, RateMultiplier: 1}
	chatAccount := service.Account{
		ID: 9701, Name: "shutdown-deepseek", Platform: service.PlatformDeepseek, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 10,
		Credentials: map[string]any{
			"api_key":      "sk-test",
			"api_protocol": service.APIProtocolChatCompletions,
			"account_mode": service.AccountModePayG,
			"base_url":     "https://api.deepseek.example", // the upstream stub sends it to the mock
		},
		AccountGroups: []service.AccountGroup{{AccountID: 9701, GroupID: chatGroupID}},
	}
	openAIGateway := service.NewOpenAIGatewayService(
		openAIImagesFailoverAccountRepo{accounts: []service.Account{chatAccount}}, usageRepo, h.billingRepo,
		nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, h.upstream,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	openAIHandler := NewOpenAIGatewayHandler(
		openAIGateway, service.NewConcurrencyService(nil), billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), h.pool, nil, nil, nil, cfg,
	)
	openAIHandler.maxAccountSwitches = 1
	chatKey := &service.APIKey{ID: 9702, UserID: 9703, GroupID: &chatGroupID, Group: chatGroup, User: &service.User{ID: 9703, Balance: 100}}

	engine := gin.New()
	engine.GET("/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	engine.POST("/v1/messages", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), anthropicKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: anthropicKey.UserID})
		gatewayHandler.Messages(c)
	})
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), chatKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: chatKey.UserID})
		openAIHandler.ChatCompletions(c)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	h.addr = ln.Addr().String()
	h.baseURL = "http://" + h.addr
	h.srv = &http.Server{Handler: h.lc.Handler(engine), ReadHeaderTimeout: 5 * time.Second}
	go func() { h.serveErr <- h.srv.Serve(ln) }()
	t.Cleanup(func() { _ = h.srv.Close() })
	return h
}

// shutdownTestStream is a streaming request read line by line in the
// background, the way an SDK client reads SSE.
type shutdownTestStream struct {
	resp    *http.Response
	mu      sync.Mutex
	lines   []string
	readErr error
	done    chan struct{}
	started time.Time
}

func (h *shutdownHarness) startStream(t *testing.T, p shutdownTestProtocol, chunks int) *shutdownTestStream {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.baseURL+p.path, strings.NewReader(p.body(chunks)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	// A fresh transport per request: a new TCP connection, as from another client.
	client := &http.Client{Transport: &http.Transport{}}
	s := &shutdownTestStream{done: make(chan struct{}), started: time.Now()}
	resp, err := client.Do(req)
	require.NoError(t, err)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("%s: status %d: %s", p.path, resp.StatusCode, b)
	}
	s.resp = resp
	go func() {
		defer close(s.done)
		defer func() { _ = resp.Body.Close() }()
		r := bufio.NewReader(resp.Body)
		for {
			line, err := r.ReadString('\n')
			if line != "" {
				s.mu.Lock()
				s.lines = append(s.lines, strings.TrimRight(line, "\r\n"))
				s.mu.Unlock()
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					s.mu.Lock()
					s.readErr = err
					s.mu.Unlock()
				}
				return
			}
		}
	}()
	return s
}

func (s *shutdownTestStream) wait(t *testing.T, timeout time.Duration) (string, error) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(timeout):
		t.Fatalf("stream did not end within %s", timeout)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "\n"), s.readErr
}

func (s *shutdownTestStream) countContaining(sub string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.lines {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

func (h *shutdownHarness) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	resp, err := client.Get(h.baseURL + path)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// flushUsage stops the usage pool like main does after the HTTP server stopped,
// then returns the usage logs written and the billing commands applied.
func (h *shutdownHarness) flushUsage() ([]*service.UsageLog, []*service.UsageBillingCommand) {
	h.pool.Stop()
	var logs []*service.UsageLog
	for {
		select {
		case l := <-h.usageLogs:
			logs = append(logs, l)
			continue
		default:
		}
		break
	}
	h.billingRepo.mu.Lock()
	defer h.billingRepo.mu.Unlock()
	return logs, append([]*service.UsageBillingCommand(nil), h.billingRepo.commands...)
}

func waitStreamProgress(t *testing.T, s *shutdownTestStream, marker string, until time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool { return s.countContaining(marker) > 0 }, until, 20*time.Millisecond,
		"the stream must have produced output before the shutdown starts")
	if d := time.Until(s.started.Add(until)); d > 0 {
		time.Sleep(d)
	}
}

// TestGracefulShutdown_StreamCompletesDuringRollingUpdate: shutdown starts 3s
// into a 20s stream. Readiness turns 503 at once, liveness stays 200, requests
// arriving during the drain delay are served (with Connection: close), new
// connections are refused after it, and the stream runs to its normal end with
// its usage recorded in full.
func TestGracefulShutdown_StreamCompletesDuringRollingUpdate(t *testing.T) {
	for _, p := range shutdownTestProtocols {
		t.Run(p.name, func(t *testing.T) {
			h := newShutdownHarness(t)
			_, body := h.get(t, lifecycle.ReadyPath)
			require.Contains(t, body, `"ready"`)

			stream := h.startStream(t, p, shutdownTestLongChunks)
			waitStreamProgress(t, stream, "tok1 ", 3*time.Second)
			sentAt := stream.countContaining("tok")

			reportCh := make(chan lifecycle.ShutdownReport, 1)
			go func() {
				reportCh <- h.lc.GracefulShutdown(h.srv, lifecycle.ShutdownOptions{
					DrainDelay:       3 * time.Second,
					Timeout:          60 * time.Second,
					ProgressInterval: 5 * time.Second,
					Logger:           shutdownTestLogger(t),
				})
			}()

			// Readiness 503 at once; liveness unchanged.
			require.Eventually(t, func() bool {
				resp, _ := h.get(t, lifecycle.ReadyPath)
				return resp.StatusCode == http.StatusServiceUnavailable
			}, time.Second, 10*time.Millisecond)
			resp, body := h.get(t, "/health")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Contains(t, body, "ok")
			require.True(t, resp.Close, "responses during the drain carry Connection: close")

			// A new request arriving during the drain delay is still served.
			short := h.startStream(t, p, shutdownTestShortChunks)
			require.True(t, short.resp.Close, "responses during the drain carry Connection: close")
			shortOut, shortErr := short.wait(t, 10*time.Second)
			require.NoError(t, shortErr)
			require.Contains(t, shortOut, "tok1 ")
			require.Contains(t, shortOut, p.terminal)

			// After the drain delay the listener is closed: new connections are refused.
			require.Eventually(t, h.lc.IsShuttingDown, 5*time.Second, 10*time.Millisecond)
			require.Eventually(t, func() bool {
				conn, err := net.DialTimeout("tcp", h.addr, 200*time.Millisecond)
				if err == nil {
					_ = conn.Close()
					return false
				}
				return true
			}, 2*time.Second, 20*time.Millisecond, "new connections must be refused after the drain delay")
			require.Equal(t, int64(1), h.lc.Stats().InFlight, "the long stream is still in flight")

			// The long stream runs to its normal end.
			out, readErr := stream.wait(t, 40*time.Second)
			require.NoError(t, readErr, "the client must not see a read error")
			require.Greater(t, sentAt, 0)
			for i := 1; i <= shutdownTestLongChunks; i++ {
				require.Contains(t, out, fmt.Sprintf("tok%d ", i))
			}
			require.Contains(t, out, p.terminal)
			require.NotContains(t, out, "gateway_shutting_down")
			require.NotContains(t, out, lifecycle.ErrShuttingDown.Error())
			elapsed := time.Since(stream.started)
			require.GreaterOrEqual(t, elapsed, time.Duration(shutdownTestLongChunks)*shutdownTestChunkInterval)

			report := <-reportCh
			require.False(t, report.Forced)
			require.False(t, report.Closed)
			require.Zero(t, report.Remaining)
			require.ErrorIs(t, <-h.serveErr, http.ErrServerClosed)

			logs, commands := h.flushUsage()
			require.Len(t, logs, 2, "usage of the long and the short stream")
			require.Len(t, commands, 2)
			outputs := []int{commands[0].OutputTokens, commands[1].OutputTokens}
			require.ElementsMatch(t, []int{shutdownTestShortChunks, shutdownTestLongChunks}, outputs)
			for _, cmd := range commands {
				require.Equal(t, shutdownTestInputTokens, cmd.InputTokens)
			}
			t.Logf("shutdown report: %+v; stream elapsed %s; usage output tokens %v", report, elapsed.Round(time.Millisecond), outputs)
		})
	}
}

// TestGracefulShutdown_TimeoutEndsStreamWithProtocolError: shutdown_timeout=2s
// is shorter than the stream. At the deadline the client gets its protocol's
// error event and a clean end of the response (not a cut connection), and the
// usage seen so far is recorded.
func TestGracefulShutdown_TimeoutEndsStreamWithProtocolError(t *testing.T) {
	for _, p := range shutdownTestProtocols {
		t.Run(p.name, func(t *testing.T) {
			h := newShutdownHarness(t)
			stream := h.startStream(t, p, shutdownTestLongChunks)
			waitStreamProgress(t, stream, "tok1 ", 3*time.Second)

			start := time.Now()
			report := h.lc.GracefulShutdown(h.srv, lifecycle.ShutdownOptions{
				DrainDelay: 0,
				Timeout:    2 * time.Second,
				ForceGrace: 5 * time.Second,
				Logger:     shutdownTestLogger(t),
			})
			took := time.Since(start)

			out, readErr := stream.wait(t, 5*time.Second)
			require.NoError(t, readErr, "the response must end cleanly, not with a cut connection")
			require.True(t, report.Forced)
			require.Equal(t, 1, report.ForcedStreams)
			require.False(t, report.Closed, "the handler finished within the force grace")
			require.Zero(t, report.Remaining)
			require.Less(t, took, 4*time.Second)

			require.Contains(t, out, "tok1 ")
			require.NotContains(t, out, fmt.Sprintf("tok%d ", shutdownTestLongChunks))
			require.NotContains(t, out, p.terminal, "the stream did not complete")
			require.Contains(t, out, "event: error", "the stream ends with its protocol's error event")
			require.Contains(t, out, lifecycle.ErrShuttingDown.Error())
			if p.name == "openai_chat_completions" {
				require.Contains(t, out, service.OpenAIGatewayShuttingDownCode)
			}
			require.Equal(t, int32(1), h.upstream.calls.Load(), "no failover after the deadline")

			// The first error event the client sees is the shutdown one. (On
			// /v1/messages the handler then appends its generic fallback error
			// frame, as for any mid-stream upstream error.)
			firstErr := strings.Index(out, "event: error")
			require.GreaterOrEqual(t, firstErr, 0)
			firstErrFrame, _, _ := strings.Cut(out[firstErr:], "\n\n")
			require.Contains(t, firstErrFrame, lifecycle.ErrShuttingDown.Error())

			// The cut stream is recorded with the usage the upstream reported so
			// far: Anthropic reports input tokens in message_start, output tokens
			// only in message_delta; Chat Completions reports usage only in its
			// last chunk. The gateway does not estimate tokens.
			logs, commands := h.flushUsage()
			require.Len(t, logs, 1, "the cut stream is recorded")
			require.Len(t, commands, 1)
			require.Equal(t, p.partialInput, commands[0].InputTokens)
			require.Zero(t, commands[0].OutputTokens)
			t.Logf("forced report: %+v; shutdown took %s; usage input=%d output=%d", report, took.Round(time.Millisecond), commands[0].InputTokens, commands[0].OutputTokens)
			t.Logf("client tail: %s", shutdownTestTail(out, 400))
		})
	}
}

func shutdownTestTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

type shutdownTestLogWriter struct{ t *testing.T }

func (w shutdownTestLogWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// shutdownTestLogger shows the shutdown logs in the test output.
func shutdownTestLogger(t *testing.T) *zap.Logger {
	enc := zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	return zap.New(zapcore.NewCore(enc, zapcore.AddSync(shutdownTestLogWriter{t: t}), zap.DebugLevel))
}
