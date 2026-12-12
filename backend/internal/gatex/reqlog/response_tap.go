package reqlog

import (
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// ResponseTap records what the gateway answered each identified request with
// (the response id, the status and whether the client left) into a
// ResponseSink, without the request log: it keeps no body, buffers nothing
// beyond the response id it looks for, and needs no Elasticsearch. The module
// installs it whenever the request log does not run, so the call lists
// (gatex_response_ids) are filled either way; while the request log runs, its
// own tap (Service.Tap) records the same rows and this one is not installed.
type ResponseTap struct {
	sink    ResponseSink
	stopped atomic.Bool
}

// NewResponseTap returns a tap handing its records to sink.
func NewResponseTap(sink ResponseSink) *ResponseTap {
	return &ResponseTap{sink: sink}
}

// Stop makes the tap pass every later request straight through. The gateway
// chains were built once and keep the tap. Safe on nil and more than once.
func (t *ResponseTap) Stop() {
	if t != nil {
		t.stopped.Store(true)
	}
}

// Tap wraps the first shared middleware of a gateway chain (ClientRequestID),
// like Service.Tap. It never changes the request, the response, or their
// timing.
func (t *ResponseTap) Tap(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		// WebSocket upgrades are not observed and must keep the bare writer.
		if t == nil || t.sink == nil || c.Request == nil || c.IsWebsocket() || t.stopped.Load() {
			inner(c)
			return
		}
		tee := &teeWriter{ResponseWriter: c.Writer, noBody: true}
		if bodyDeniedRoute(c.FullPath()) {
			tee.noID, tee.omitted = true, omitRoute
		}
		completed := false
		defer func() {
			if c.Writer == gin.ResponseWriter(tee) {
				c.Writer = tee.ResponseWriter
			}
			// Nothing is buffered, so nothing is freed; on a panic the
			// writer is only closed, and the panic travels on.
			resp := tee.close()
			if completed {
				recordResponse(t.sink, c, tee, resp, time.Now())
			}
		}()
		c.Writer = tee
		inner(c)
		completed = true
	}
}

// recordResponse hands sink what the gateway answered a finished, identified
// request with. Nothing written yet and gin's default status: no status was
// answered (the client is usually gone), so none is recorded. A status the
// chain set without a body (c.Status(204)) is what gin sends after it: kept.
func recordResponse(sink ResponseSink, c *gin.Context, tee *teeWriter, resp captured, at time.Time) {
	apiKey, id, ok := identify(c)
	if !ok {
		return
	}
	status := tee.Status()
	if !tee.Written() && status == http.StatusOK {
		status = 0
	}
	sink.Record(ResponseRecord{RequestID: requestIDPrefix + id, APIKeyID: apiKey.ID,
		ResponseID: resp.responseID, StatusCode: status, ClientAborted: clientLeft(c, resp.writeFailed), At: at})
}

// clientLeft reports whether the client went away while the request was
// served: its request context was cancelled, or a write to it failed. It is
// read when the chain returns, after a stream the client left has been read to
// its end for the usage (the drain), so it covers a client that left at any
// point; a client that closes the connection the moment the last byte reached
// it, before the handler returned, counts as gone too.
func clientLeft(c *gin.Context, writeFailed bool) bool {
	return writeFailed || (c.Request != nil && c.Request.Context().Err() != nil)
}
