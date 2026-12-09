package lifecycle

import (
	"context"
	"net/http"
	"time"

	"go.uber.org/zap"
)

const (
	// DefaultShutdownForceGrace is how long, after the shutdown timeout, the
	// handlers get to write their protocol's error event and submit the usage
	// of the streams cut by Force, before the connections are closed.
	DefaultShutdownForceGrace = 10 * time.Second
	// DefaultShutdownProgressInterval is how often the shutdown logs what is
	// still running.
	DefaultShutdownProgressInterval = 30 * time.Second
	// shutdownCloseWait bounds the wait for handlers after http.Server.Close.
	shutdownCloseWait = 2 * time.Second
)

// ShutdownOptions configures GracefulShutdown.
type ShutdownOptions struct {
	// DrainDelay keeps serving (readiness 503, keep-alive off) so endpoints,
	// kube-proxy and upstream proxies stop sending new requests first.
	DrainDelay time.Duration
	// Timeout bounds the wait for in-flight requests (streams, WebSocket
	// sessions) after the listener is closed.
	Timeout time.Duration
	// ForceGrace: see DefaultShutdownForceGrace. Zero means the default.
	ForceGrace time.Duration
	// ProgressInterval: see DefaultShutdownProgressInterval. Zero means the default.
	ProgressInterval time.Duration
	// Abort, when closed (a second signal), skips the rest of the drain delay
	// and of the timeout: the remaining streams are ended at once.
	Abort  <-chan struct{}
	Logger *zap.Logger
}

// ShutdownReport summarizes GracefulShutdown.
type ShutdownReport struct {
	// Forced: the timeout expired (or Abort) with work still running.
	Forced          bool
	ForcedStreams   int
	ForcedWebSocket int
	// Closed: connections were still open after the force grace and were closed.
	Closed bool
	// Remaining handlers still running when GracefulShutdown returned.
	Remaining int64
	Elapsed   time.Duration
}

// GracefulShutdown stops srv without cutting the requests in flight:
//
//  1. readiness answers 503 and keep-alive is turned off (responses carry
//     "Connection: close", idle keep-alive connections are closed), requests
//     are still served for DrainDelay;
//  2. http.Server.Shutdown closes the listener and waits for the in-flight
//     requests; WebSocket sessions (hijacked, not tracked by Shutdown) are
//     counted by lc and close between turns;
//  3. when Timeout expires, lc.Force ends the remaining streams with their
//     protocol's error event, waits ForceGrace for the handlers to finish, then
//     closes what is left.
//
// srv.Handler must be wrapped by lc.Handler.
func (lc *Coordinator) GracefulShutdown(srv *http.Server, opts ShutdownOptions) ShutdownReport {
	start := time.Now()
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}
	log = log.With(zap.String("component", "server.shutdown"))
	forceGrace := opts.ForceGrace
	if forceGrace <= 0 {
		forceGrace = DefaultShutdownForceGrace
	}
	progressEvery := opts.ProgressInterval
	if progressEvery <= 0 {
		progressEvery = DefaultShutdownProgressInterval
	}
	statsFields := func() []zap.Field {
		s := lc.Stats()
		return []zap.Field{
			zap.Int64("inflight_requests", s.InFlight),
			zap.Int64("upstream_streams", s.UpstreamStreams),
			zap.Int64("websocket_sessions", s.WebSockets),
		}
	}

	// 1. Drain.
	lc.StartDraining()
	srv.SetKeepAlivesEnabled(false)
	log.Info("shutdown.drain_started", append(statsFields(),
		zap.Duration("drain_delay", opts.DrainDelay),
		zap.Duration("shutdown_timeout", opts.Timeout),
	)...)
	if !SleepOrDone(context.Background(), opts.DrainDelay, opts.Abort) {
		log.Warn("shutdown.drain_aborted", zap.Duration("after", time.Since(start)))
	}

	// 2. Shutdown: no new connections, wait for the in-flight requests.
	lc.BeginShutdown()
	log.Info("shutdown.http_shutdown_started", statsFields()...)
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()
	go func() {
		select {
		case <-opts.Abort:
			cancel()
		case <-ctx.Done():
		}
	}()
	progressDone := make(chan struct{})
	go func() {
		t := time.NewTicker(progressEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				log.Info("shutdown.waiting", append(statsFields(), zap.Duration("elapsed", time.Since(start)))...)
			case <-progressDone:
				return
			}
		}
	}()
	err := srv.Shutdown(ctx)
	if err == nil {
		err = lc.WaitIdle(ctx)
	}
	close(progressDone)

	report := ShutdownReport{}
	if err != nil {
		// 3. Timeout: end what is left within its protocol, then close.
		fr := lc.Force()
		report.Forced = true
		report.ForcedStreams = fr.UpstreamStreams
		report.ForcedWebSocket = fr.WebSockets
		log.Warn("shutdown.forced", append(statsFields(),
			zap.Int("forced_upstream_streams", fr.UpstreamStreams),
			zap.Int("forced_websocket_sessions", fr.WebSockets),
			zap.Duration("force_grace", forceGrace),
			zap.Error(err),
		)...)
		graceCtx, graceCancel := context.WithTimeout(context.Background(), forceGrace)
		gerr := srv.Shutdown(graceCtx)
		if gerr == nil {
			gerr = lc.WaitIdle(graceCtx)
		}
		graceCancel()
		if gerr != nil {
			report.Closed = true
			_ = srv.Close()
			closeCtx, closeCancel := context.WithTimeout(context.Background(), shutdownCloseWait)
			_ = lc.WaitIdle(closeCtx)
			closeCancel()
			log.Error("shutdown.connections_closed", statsFields()...)
		}
	}
	report.Remaining = lc.Stats().InFlight
	report.Elapsed = time.Since(start)
	log.Info("shutdown.http_done",
		zap.Bool("forced", report.Forced),
		zap.Int("forced_upstream_streams", report.ForcedStreams),
		zap.Int("forced_websocket_sessions", report.ForcedWebSocket),
		zap.Bool("connections_closed", report.Closed),
		zap.Int64("remaining_handlers", report.Remaining),
		zap.Duration("elapsed", report.Elapsed),
	)
	return report
}
