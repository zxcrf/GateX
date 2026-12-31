package opsagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
)

// gatewayChatPath is the gateway endpoint the in-process transport reaches. The
// model agent's LLM config pins the base URL to a placeholder host, so the
// transport owns the whole route.
const gatewayChatPath = "/v1/chat/completions"

type gatewayKeyCtxKey struct{}

// withGatewayAPIKey carries the resolved plaintext gateway key from the request
// handler down to the transport. It never leaves the process.
func withGatewayAPIKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, gatewayKeyCtxKey{}, key)
}

func gatewayAPIKeyFromContext(ctx context.Context) (string, bool) {
	key, ok := ctx.Value(gatewayKeyCtxKey{}).(string)
	if !ok || key == "" {
		return "", false
	}
	return key, true
}

var errMissingGatewayKey = errors.New("opsagent: gateway api key missing from request context")

// inProcessTransport is the RoundTripper behind every model agent's LLM client:
// it calls the injected GateX router (`POST /v1/chat/completions`) directly via
// ServeHTTP, keeping the whole gateway path - auth, grants, routing, billing and
// audit - while streaming the response back through an io.Pipe.
type inProcessTransport struct {
	// engine resolves the gateway router at call time so the transport works no
	// matter when the host binds the router.
	engine func() http.Handler
}

func (t *inProcessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("opsagent: nil gateway request")
	}
	var engine http.Handler
	if t.engine != nil {
		engine = t.engine()
	}
	if engine == nil {
		return nil, errors.New("opsagent: gateway router not bound")
	}
	key, ok := gatewayAPIKeyFromContext(req.Context())
	if !ok {
		return nil, errMissingGatewayKey
	}

	out := req.Clone(req.Context())
	out.URL = &url.URL{Path: gatewayChatPath, RawQuery: ""}
	out.RequestURI = ""
	out.Header = req.Header.Clone()
	// The browser's GateX JWT never reaches the gateway; the resolved key does.
	out.Header.Set("Authorization", "Bearer "+key)
	out.Header.Set("Content-Type", "application/json")

	pr, pw := io.Pipe()
	// Closing both ends on cancellation unblocks either side: the gateway's
	// Write returns ErrClosedPipe and the reader stops waiting, so neither
	// goroutine can outlive the request.
	stop := context.AfterFunc(req.Context(), func() {
		err := req.Context().Err()
		_ = pw.CloseWithError(err)
		_ = pr.CloseWithError(err)
	})
	sw := &streamResponseWriter{w: pw, header: http.Header{}, ready: make(chan struct{})}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				sw.finish(0)
				_ = pw.CloseWithError(fmt.Errorf("opsagent: gateway panic: %v", r))
				return
			}
			sw.finish(sw.statusOrOK())
			_ = pw.Close()
		}()
		engine.ServeHTTP(sw, out)
	}()

	select {
	case <-sw.ready:
	case <-req.Context().Done():
		stop()
		err := req.Context().Err()
		_ = pw.CloseWithError(err)
		_ = pr.CloseWithError(err)
		return nil, err
	}

	return &http.Response{
		StatusCode:    sw.statusOrOK(),
		Status:        fmt.Sprintf("%d %s", sw.statusOrOK(), http.StatusText(sw.statusOrOK())),
		Header:        sw.headerSnapshot(),
		Body:          &cancelBody{ReadCloser: pr, stop: stop},
		ContentLength: -1,
		Request:       out,
	}, nil
}

// cancelBody releases the cancellation hook once the client is done with the
// body, and unblocks the pipe if the caller stops reading early.
type cancelBody struct {
	io.ReadCloser
	stop func() bool
}

func (b *cancelBody) Close() error {
	b.stop()
	return b.ReadCloser.Close()
}

// streamResponseWriter forwards the gateway's response as it is written: the
// status and headers are published once, every Write streams into the pipe.
type streamResponseWriter struct {
	w        io.Writer
	header   http.Header
	snapshot http.Header
	status   int
	ready    chan struct{}
	readyMu  sync.Once
	closed   bool
	closeMu  sync.Mutex
}

func (s *streamResponseWriter) Header() http.Header { return s.header }

func (s *streamResponseWriter) WriteHeader(code int) {
	if code <= 0 {
		code = http.StatusOK
	}
	s.closeMu.Lock()
	if s.status == 0 {
		s.status = code
	}
	s.publish()
	s.closeMu.Unlock()
}

func (s *streamResponseWriter) Write(b []byte) (int, error) {
	s.closeMu.Lock()
	if s.status == 0 {
		s.status = http.StatusOK
	}
	closed := s.closed
	s.publish()
	s.closeMu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	return s.w.Write(b)
}

// Flush is a no-op: every Write already goes straight into the pipe, and gin
// type-asserts http.Flusher without checking, so it must be present.
func (s *streamResponseWriter) Flush() {}

func (s *streamResponseWriter) statusOrOK() int {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}

// publish freezes the headers once, exactly like net/http does at WriteHeader.
func (s *streamResponseWriter) publish() {
	s.readyMu.Do(func() {
		s.snapshot = s.header.Clone()
		close(s.ready)
	})
}

func (s *streamResponseWriter) headerSnapshot() http.Header {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.snapshot
}

// finish publishes a terminal status if the handler wrote nothing and marks the
// writer closed so late writes fail instead of blocking on a dead pipe.
func (s *streamResponseWriter) finish(status int) {
	s.closeMu.Lock()
	if s.status == 0 {
		s.status = status
	}
	s.closed = true
	s.publish()
	s.closeMu.Unlock()
}
