// Package lifecycle tracks the serving state of the HTTP server for a graceful
// shutdown (Kubernetes rolling updates): serving, draining, shutting down,
// forced.
//
//   - draining: SIGTERM received. The readiness endpoint answers 503 so the
//     pod stops being a serving endpoint, but requests are still served (the
//     endpoint list, kube-proxy and upstream proxies take a few seconds to
//     converge).
//   - shutting down: http.Server.Shutdown has been called: no new connections;
//     in-flight requests (including WebSocket sessions, which Shutdown does not
//     track) run to completion. WebSocket sessions close between turns.
//   - forced: the shutdown timeout expired. Upstream response bodies still open
//     fail their next read with ErrShuttingDown, so each streaming loop ends its
//     response with its protocol's own error event (and records the usage seen
//     so far) instead of having the TCP connection cut; WebSocket sessions get a
//     1012 (service restart) close frame.
//
// Service code reaches the process-wide coordinator through Default().
package lifecycle

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ReadyPath is the readiness endpoint: 200 while serving, 503 once draining.
// Liveness keeps using /health, which stays 200 until the process exits.
const ReadyPath = "/ready"

// ErrShuttingDown ends upstream reads (and refuses new upstream requests) once
// the shutdown timeout has expired. Its text is shown to clients by the stream
// error paths, so it must stay free of internal details.
var ErrShuttingDown = errors.New("gateway is restarting: response ended at the shutdown deadline, please retry")

// Phase is the serving state.
type Phase int32

const (
	PhaseServing Phase = iota
	PhaseDraining
	PhaseShuttingDown
	PhaseForced
)

func (p Phase) String() string {
	switch p {
	case PhaseServing:
		return "serving"
	case PhaseDraining:
		return "draining"
	case PhaseShuttingDown:
		return "shutting_down"
	case PhaseForced:
		return "forced"
	default:
		return "unknown"
	}
}

// Stats is a snapshot of the work still running.
type Stats struct {
	// InFlight counts HTTP handlers still running, WebSocket sessions included.
	InFlight int64
	// WebSockets counts upgraded (WebSocket) requests still running.
	WebSockets int64
	// UpstreamStreams counts upstream response bodies still open. A body opens
	// when the upstream sends its response headers, so a long-lived open body
	// is a streaming response in progress.
	UpstreamStreams int64
}

// ForceResult reports what Force ended.
type ForceResult struct {
	UpstreamStreams int
	WebSockets      int
}

type hookKind int

const (
	hookUpstream hookKind = iota
	hookWebSocket
)

type hook struct {
	kind hookKind
	fn   func()
}

// Coordinator holds the shutdown state of one server.
type Coordinator struct {
	phase atomic.Int32

	shutdownOnce sync.Once
	shutdownCh   chan struct{}
	forceOnce    sync.Once
	forcedCh     chan struct{}

	inFlight        atomic.Int64
	webSockets      atomic.Int64
	upstreamStreams atomic.Int64

	idleMu sync.Mutex
	idleCh chan struct{} // closed (and replaced) whenever inFlight reaches 0

	hooksMu sync.Mutex
	nextID  uint64
	hooks   map[uint64]hook
}

// New returns a coordinator in the serving phase.
func New() *Coordinator {
	return &Coordinator{
		shutdownCh: make(chan struct{}),
		forcedCh:   make(chan struct{}),
		idleCh:     make(chan struct{}),
		hooks:      make(map[uint64]hook),
	}
}

var defaultCoordinator atomic.Pointer[Coordinator]

func init() { defaultCoordinator.Store(New()) }

// Default returns the process-wide coordinator.
func Default() *Coordinator { return defaultCoordinator.Load() }

// SetDefaultForTest replaces the process-wide coordinator and returns a
// function restoring the previous one.
func SetDefaultForTest(c *Coordinator) (restore func()) {
	prev := defaultCoordinator.Swap(c)
	return func() { defaultCoordinator.Store(prev) }
}

// Phase returns the current phase.
func (c *Coordinator) Phase() Phase { return Phase(c.phase.Load()) }

// Ready reports whether the server should receive new traffic.
func (c *Coordinator) Ready() bool { return c.Phase() == PhaseServing }

// advance moves to phase p if it is later than the current one.
func (c *Coordinator) advance(p Phase) bool {
	for {
		cur := c.phase.Load()
		if cur >= int32(p) {
			return false
		}
		if c.phase.CompareAndSwap(cur, int32(p)) {
			return true
		}
	}
}

// StartDraining makes the readiness endpoint answer 503. Requests are still
// served. It reports whether this call changed the phase.
func (c *Coordinator) StartDraining() bool { return c.advance(PhaseDraining) }

// BeginShutdown marks the start of http.Server.Shutdown: WebSocket sessions
// waiting for their next turn close, the others close after the current turn.
func (c *Coordinator) BeginShutdown() {
	c.advance(PhaseShuttingDown)
	c.shutdownOnce.Do(func() { close(c.shutdownCh) })
}

// ShuttingDown is closed once BeginShutdown has been called.
func (c *Coordinator) ShuttingDown() <-chan struct{} { return c.shutdownCh }

// IsShuttingDown reports whether BeginShutdown has been called.
func (c *Coordinator) IsShuttingDown() bool {
	select {
	case <-c.shutdownCh:
		return true
	default:
		return false
	}
}

// Forced is closed once Force has been called.
func (c *Coordinator) Forced() <-chan struct{} { return c.forcedCh }

// IsForced reports whether Force has been called.
func (c *Coordinator) IsForced() bool {
	select {
	case <-c.forcedCh:
		return true
	default:
		return false
	}
}

// Force ends the work still running: open upstream bodies fail their next read
// with ErrShuttingDown and registered WebSocket sessions are closed. Hooks run
// concurrently; Force does not wait for them. Only the first call counts.
func (c *Coordinator) Force() ForceResult {
	var res ForceResult
	c.forceOnce.Do(func() {
		c.advance(PhaseForced)
		c.shutdownOnce.Do(func() { close(c.shutdownCh) })
		c.hooksMu.Lock()
		close(c.forcedCh)
		hooks := make([]hook, 0, len(c.hooks))
		for _, h := range c.hooks {
			hooks = append(hooks, h)
		}
		c.hooks = make(map[uint64]hook)
		c.hooksMu.Unlock()
		for _, h := range hooks {
			switch h.kind {
			case hookUpstream:
				res.UpstreamStreams++
			case hookWebSocket:
				res.WebSockets++
			}
			go h.fn()
		}
	})
	return res
}

// register adds a hook run by Force. When Force has already run, fn runs at
// once (in a goroutine) and the returned unregister does nothing.
func (c *Coordinator) register(kind hookKind, fn func()) (unregister func()) {
	c.hooksMu.Lock()
	if c.IsForced() {
		c.hooksMu.Unlock()
		go fn()
		return func() {}
	}
	c.nextID++
	id := c.nextID
	c.hooks[id] = hook{kind: kind, fn: fn}
	c.hooksMu.Unlock()
	return func() {
		c.hooksMu.Lock()
		delete(c.hooks, id)
		c.hooksMu.Unlock()
	}
}

// OnForceWebSocket registers fn, which must close one WebSocket session with a
// close frame, to run when the shutdown timeout expires. Call the returned
// function when the session ends.
func (c *Coordinator) OnForceWebSocket(fn func()) (unregister func()) {
	return c.register(hookWebSocket, fn)
}

// Stats returns a snapshot of the work still running.
func (c *Coordinator) Stats() Stats {
	return Stats{
		InFlight:        c.inFlight.Load(),
		WebSockets:      c.webSockets.Load(),
		UpstreamStreams: c.upstreamStreams.Load(),
	}
}

func (c *Coordinator) requestStarted() { c.inFlight.Add(1) }

func (c *Coordinator) requestDone() {
	if c.inFlight.Add(-1) != 0 {
		return
	}
	c.idleMu.Lock()
	close(c.idleCh)
	c.idleCh = make(chan struct{})
	c.idleMu.Unlock()
}

// WaitIdle waits until no handler is running (WebSocket sessions included) or
// ctx ends.
func (c *Coordinator) WaitIdle(ctx context.Context) error {
	for {
		c.idleMu.Lock()
		ch := c.idleCh
		c.idleMu.Unlock()
		if c.inFlight.Load() == 0 {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Handler serves ReadyPath and counts the requests running through next.
// It must wrap the whole server handler so every request is counted.
func (c *Coordinator) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ReadyPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			c.serveReady(w, r)
			return
		}
		c.requestStarted()
		defer c.requestDone()
		if isWebSocketUpgrade(r) {
			c.webSockets.Add(1)
			defer c.webSockets.Add(-1)
		}
		next.ServeHTTP(w, r)
	})
}

func (c *Coordinator) serveReady(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	status, body := http.StatusOK, `{"status":"ready"}`
	if p := c.Phase(); p != PhaseServing {
		status, body = http.StatusServiceUnavailable, `{"status":"`+p.String()+`"}`
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

// WrapUpstreamBody wraps an upstream response body so that Force ends it:
// once forced, every Read returns ErrShuttingDown (never context.Canceled,
// which the streaming loops take for a client that went away) and cancel is
// called to unblock a Read waiting on the network. cancel may be nil.
func (c *Coordinator) WrapUpstreamBody(body io.ReadCloser, cancel func()) io.ReadCloser {
	if body == nil {
		return nil
	}
	b := &upstreamBody{ReadCloser: body, owner: c}
	c.upstreamStreams.Add(1)
	b.unregister = c.register(hookUpstream, func() {
		b.forced.Store(true)
		if cancel != nil {
			cancel()
		}
	})
	return b
}

type upstreamBody struct {
	io.ReadCloser
	owner      *Coordinator
	forced     atomic.Bool
	unregister func()
	closeOnce  sync.Once
}

func (b *upstreamBody) Read(p []byte) (int, error) {
	if b.forced.Load() {
		return 0, ErrShuttingDown
	}
	n, err := b.ReadCloser.Read(p)
	if b.forced.Load() {
		return n, ErrShuttingDown
	}
	return n, err
}

func (b *upstreamBody) Close() error {
	b.closeOnce.Do(func() {
		b.unregister()
		b.owner.upstreamStreams.Add(-1)
	})
	return b.ReadCloser.Close()
}

// RefuseUpstream returns ErrShuttingDown once the shutdown timeout has expired,
// so failover loops do not start new upstream requests that would be cut
// immediately.
func (c *Coordinator) RefuseUpstream() error {
	if c.IsForced() {
		return ErrShuttingDown
	}
	return nil
}

// SleepOrDone waits d, or less when ctx ends or abort is closed. It reports
// whether the full duration elapsed.
func SleepOrDone(ctx context.Context, d time.Duration, abort <-chan struct{}) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	case <-abort:
		return false
	}
}
