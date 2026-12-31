package opsagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// gatewayChatPath is the gateway endpoint the in-process transport reaches. The
// model agent's LLM config pins the base URL to a placeholder host, so the
// transport owns the whole route.
const gatewayChatPath = "/v1/chat/completions"

// gatewayModelsPath lists the models the resolved key may call, through the
// same gateway middleware chain as external clients.
const gatewayModelsPath = "/v1/models"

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
	// path overrides the gateway endpoint; empty means gatewayChatPath.
	path string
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
	path := t.path
	if path == "" {
		path = gatewayChatPath
	}
	out.URL = &url.URL{Path: path, RawQuery: ""}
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

// gatewayModelIDs asks the in-process gateway for the models the key may call,
// reusing the streaming transport's cancellation cleanup: reading the body to
// EOF and closing it unblocks and reaps the gateway goroutine.
func (s *Service) gatewayModelIDs(ctx context.Context, key string) ([]string, error) {
	if s.gatewayHandler() == nil {
		return nil, errors.New("opsagent: gateway router not bound")
	}
	req, err := http.NewRequestWithContext(withGatewayAPIKey(ctx, key), http.MethodGet, gatewayPlaceholderBaseURL+gatewayModelsPath, nil)
	if err != nil {
		return nil, err
	}
	transport := &inProcessTransport{engine: s.gatewayHandler, path: gatewayModelsPath}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("opsagent: gateway /v1/models returned %d", resp.StatusCode)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("opsagent: decode gateway models: %w", err)
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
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
