//go:build unit

package lifecycle

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHandler_ReadyFollowsPhaseAndHealthPassesThrough(t *testing.T) {
	lc := New()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "next:"+r.Method+" "+r.URL.Path)
	})
	h := lc.Handler(next)
	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	rec := do(http.MethodGet, ReadyPath)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"status":"ready"}`, rec.Body.String())
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	require.True(t, lc.StartDraining())
	require.False(t, lc.StartDraining(), "only the first call changes the phase")
	rec = do(http.MethodGet, ReadyPath)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.JSONEq(t, `{"status":"draining"}`, rec.Body.String())
	rec = do(http.MethodHead, ReadyPath)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Empty(t, rec.Body.String())

	// Liveness and everything else still go to the application.
	rec = do(http.MethodGet, "/health")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "next:GET /health", rec.Body.String())
	rec = do(http.MethodPost, ReadyPath)
	require.Equal(t, "next:POST /ready", rec.Body.String())

	lc.BeginShutdown()
	require.JSONEq(t, `{"status":"shutting_down"}`, do(http.MethodGet, ReadyPath).Body.String())
	lc.Force()
	require.JSONEq(t, `{"status":"forced"}`, do(http.MethodGet, ReadyPath).Body.String())
	lc.StartDraining()
	require.Equal(t, PhaseForced, lc.Phase(), "phases never go back")
}

func TestHandler_CountsInFlightAndWebSockets(t *testing.T) {
	lc := New()
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	h := lc.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	go h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
	ws := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	ws.Header.Set("Upgrade", "WebSocket")
	go h.ServeHTTP(httptest.NewRecorder(), ws)
	<-entered
	<-entered
	require.Equal(t, Stats{InFlight: 2, WebSockets: 1}, lc.Stats())

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, lc.WaitIdle(ctx), context.DeadlineExceeded)

	done := make(chan error, 1)
	go func() { done <- lc.WaitIdle(context.Background()) }()
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("WaitIdle did not return once the handlers ended")
	}
	require.Equal(t, Stats{}, lc.Stats())
	require.NoError(t, lc.WaitIdle(context.Background()), "idle: returns at once")
}

func TestWrapUpstreamBody_ForceEndsReadsAndCancels(t *testing.T) {
	lc := New()
	pr, pw := io.Pipe()
	var canceled atomic.Bool
	body := lc.WrapUpstreamBody(pr, func() {
		canceled.Store(true)
		_ = pw.CloseWithError(context.Canceled) // what canceling the request does to a blocked read
	})
	require.Equal(t, int64(1), lc.Stats().UpstreamStreams)

	go func() { _, _ = io.WriteString(pw, "chunk") }()
	buf := make([]byte, 16)
	n, err := body.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "chunk", string(buf[:n]))

	readErr := make(chan error, 1)
	go func() {
		_, err := body.Read(buf)
		readErr <- err
	}()
	require.NoError(t, lc.RefuseUpstream())
	require.Equal(t, ForceResult{UpstreamStreams: 1}, lc.Force())
	select {
	case err := <-readErr:
		require.ErrorIs(t, err, ErrShuttingDown, "never context.Canceled: that means the client went away")
	case <-time.After(2 * time.Second):
		t.Fatal("blocked read not ended")
	}
	require.True(t, canceled.Load())
	_, err = body.Read(buf)
	require.ErrorIs(t, err, ErrShuttingDown)
	require.ErrorIs(t, lc.RefuseUpstream(), ErrShuttingDown)
	require.Equal(t, ForceResult{}, lc.Force(), "only the first Force counts")

	require.NoError(t, body.Close())
	require.NoError(t, body.Close())
	require.Zero(t, lc.Stats().UpstreamStreams)
	require.Nil(t, lc.WrapUpstreamBody(nil, nil))
}

func TestWrapUpstreamBody_AfterForceEndsAtOnce(t *testing.T) {
	lc := New()
	lc.Force()
	var canceled atomic.Bool
	body := lc.WrapUpstreamBody(io.NopCloser(strings.NewReader("late")), func() { canceled.Store(true) })
	require.Eventually(t, canceled.Load, time.Second, 5*time.Millisecond)
	_, err := body.Read(make([]byte, 8))
	require.ErrorIs(t, err, ErrShuttingDown)
	require.NoError(t, body.Close())
}

func TestOnForceWebSocket_RunsHooksOnce(t *testing.T) {
	lc := New()
	fired := make(chan string, 3)
	lc.OnForceWebSocket(func() { fired <- "a" })
	unregister := lc.OnForceWebSocket(func() { fired <- "b" })
	unregister() // session ended before the deadline
	require.Equal(t, ForceResult{WebSockets: 1}, lc.Force())
	require.Equal(t, "a", <-fired)
	lc.OnForceWebSocket(func() { fired <- "late" })()
	require.Equal(t, "late", <-fired, "registered after Force: runs at once")
	select {
	case got := <-fired:
		t.Fatalf("unexpected hook %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	require.True(t, lc.IsShuttingDown(), "Force implies shutting down")
	require.True(t, lc.IsForced())
}

func TestSleepOrDone(t *testing.T) {
	require.True(t, SleepOrDone(context.Background(), 0, nil))
	require.True(t, SleepOrDone(context.Background(), 10*time.Millisecond, nil))
	abort := make(chan struct{})
	close(abort)
	require.False(t, SleepOrDone(context.Background(), time.Hour, abort))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, SleepOrDone(ctx, time.Hour, nil))
}

type shutdownTestServer struct {
	lc   *Coordinator
	srv  *http.Server
	addr string
}

func startShutdownTestServer(t *testing.T, h http.Handler) *shutdownTestServer {
	t.Helper()
	lc := New()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &shutdownTestServer{lc: lc, addr: ln.Addr().String(), srv: &http.Server{Handler: lc.Handler(h)}}
	go func() { _ = s.srv.Serve(ln) }()
	t.Cleanup(func() { _ = s.srv.Close() })
	return s
}

// http.Server.Shutdown does not wait for hijacked (WebSocket) connections; the
// coordinator does.
func TestGracefulShutdown_WaitsForHijackedConnection(t *testing.T) {
	var lc *Coordinator
	hold := 300 * time.Millisecond
	s := startShutdownTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("ResponseWriter is not a Hijacker")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		<-lc.ShuttingDown() // a session closing after its current turn
		time.Sleep(hold)
		_, _ = rw.WriteString("bye")
		_ = rw.Flush()
	}))
	lc = s.lc

	conn, err := net.Dial("tcp", s.addr)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = io.WriteString(conn, "GET /v1/responses HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, status, "101")
	require.Eventually(t, func() bool { return lc.Stats().WebSockets == 1 }, time.Second, 5*time.Millisecond)

	report := lc.GracefulShutdown(s.srv, ShutdownOptions{Timeout: 5 * time.Second})
	require.False(t, report.Forced)
	require.Zero(t, report.Remaining)
	require.GreaterOrEqual(t, report.Elapsed, hold)
	rest, _ := io.ReadAll(br)
	require.True(t, strings.HasSuffix(string(rest), "bye"), "the session finished its turn: %q", rest)
}

// A second signal skips the rest of the drain delay and of the timeout: open
// upstream bodies end at once.
func TestGracefulShutdown_AbortForcesAtOnce(t *testing.T) {
	var lc *Coordinator
	s := startShutdownTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pr, _ := io.Pipe()
		body := lc.WrapUpstreamBody(pr, func() { _ = pr.Close() })
		defer func() { _ = body.Close() }()
		_, err := body.Read(make([]byte, 8))
		if errors.Is(err, ErrShuttingDown) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "ended: "+err.Error())
		}
	}))
	lc = s.lc
	respCh := make(chan *http.Response, 1)
	go func() {
		resp, err := http.Post("http://"+s.addr+"/v1/messages", "application/json", strings.NewReader("{}"))
		if err == nil {
			respCh <- resp
		}
		close(respCh)
	}()
	require.Eventually(t, func() bool { return lc.Stats().UpstreamStreams == 1 }, 2*time.Second, 5*time.Millisecond)

	abort := make(chan struct{})
	time.AfterFunc(100*time.Millisecond, func() { close(abort) })
	report := lc.GracefulShutdown(s.srv, ShutdownOptions{DrainDelay: time.Hour, Timeout: time.Hour, Abort: abort})
	require.True(t, report.Forced)
	require.Equal(t, 1, report.ForcedStreams)
	require.False(t, report.Closed)
	require.Less(t, report.Elapsed, 5*time.Second)

	resp := <-respCh
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	require.Contains(t, string(body), ErrShuttingDown.Error())
	require.True(t, resp.Close, "keep-alive is off during the shutdown")
}

// A handler that ignores the deadline is cut after the force grace.
func TestGracefulShutdown_ClosesConnectionsAfterForceGrace(t *testing.T) {
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	s := startShutdownTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-stuck
	}))
	resp, err := http.Get("http://" + s.addr + "/stuck")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	report := s.lc.GracefulShutdown(s.srv, ShutdownOptions{Timeout: 100 * time.Millisecond, ForceGrace: 100 * time.Millisecond})
	require.True(t, report.Forced)
	require.True(t, report.Closed)
	require.Equal(t, int64(1), report.Remaining, "the handler itself is still blocked")
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err, "the connection was closed")
}
