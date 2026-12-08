// Package live tracks the gateway requests that are in flight right now, on
// this instance and (through Redis) on every instance of the deployment.
//
// Why: every other figure of the dashboards comes from usage_logs, which is
// written when a request ends. A request that waits half an hour for a stalled
// upstream is invisible for that half hour, and a backlog of a thousand such
// requests leaves the percentiles of the requests that did finish untouched.
// The tracker sees each request from the moment it reaches the gateway, what
// the client has been sent so far, and since when nothing has been sent.
//
// It never changes a request or its answer: the tap passes every byte, flush
// and header through and only watches the bytes that were written.
package live

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// StallAfter is how long without output an in-flight request may go before it
// counts as stalled (with output before) or as a long wait (without). It is the
// gateway's stall threshold (service/gatex_stream_truth.go).
const StallAfter = 60 * time.Second

// Tracker holds this instance's in-flight gateway requests.
type Tracker struct {
	now    func() time.Time
	nextID atomic.Uint64
	canon  atomic.Pointer[func(string) string]

	mu      sync.Mutex
	entries map[uint64]*entry
}

// SetCanonical installs the function that turns a requested model name into
// the name the in-flight view counts it under (nil removes it): a catalog
// alias (映射) is counted under its standard model, never on a row of its own.
// The gateway normally reports the standard name already (an alias's
// composite route rewrites the request before the handler notes it); fold
// covers any path that notes the name the client wrote.
func (t *Tracker) SetCanonical(fn func(string) string) {
	if fn == nil {
		t.canon.Store(nil)
		return
	}
	t.canon.Store(&fn)
}

func (t *Tracker) canonical(model string) string {
	if p := t.canon.Load(); p != nil && model != "" {
		return (*p)(model)
	}
	return model
}

// fold is the name a request for model is counted under. Only a request
// recorded on the public group (groupID, the group the entry records) is
// folded, so the folded model and the recorded group select it together
// (Filter{Model: code, GroupID: public group}); another group may serve the
// same name as a model of its own. The routing result comes first: when the
// composite middleware resolved this very name, the model its route sent on
// (an alias's code, as the route that served the request had it). Otherwise
// the alias mapping applied there (SetCanonical).
func (t *Tracker) fold(c *gin.Context, key *service.APIKey, groupID int64, model string) string {
	if model == "" || key == nil || groupID <= 0 {
		return model
	}
	// The recorded group, with its name when the key has it loaded.
	g := key.Group
	if g == nil || g.ID != groupID {
		g = &service.Group{ID: groupID}
	}
	if !servermiddleware.GatexIsPublicGroup(g) {
		return model
	}
	if c != nil && c.Request != nil {
		ctx := c.Request.Context()
		if req, ok := service.RequestedPublicModelFromContext(ctx); ok && req == model {
			if up, ok := service.ResolvedUpstreamModelFromContext(ctx); ok {
				return up
			}
		}
	}
	return t.canonical(model)
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{now: time.Now, entries: map[uint64]*entry{}}
}

// entry is one in-flight request. Its fields are written by the request's
// goroutine (and by whoever writes the answer) and read by snapshots.
type entry struct {
	id     uint64
	start  time.Time
	path   string
	client context.Context // the server's request context: done once the client is gone
	t      *Tracker

	mu           sync.Mutex
	model        string
	stream       bool
	accountID    int64
	apiKeyID     int64
	apiKeyName   string
	userID       int64
	groupID      int64
	firstByte    time.Time
	firstOutput  time.Time
	lastOutput   time.Time
	outputFrames int64
	terminal     bool
	writeFailed  bool
}

var _ service.GatexLiveEntry = (*entry)(nil)

// NoteRequest records the requested model and the caller's API key (with the
// key's group: the group the request is scheduled in).
func (e *entry) NoteRequest(c *gin.Context, model string, stream bool) {
	var keyID, userID, groupID int64
	var keyName string
	var key *service.APIKey
	if c != nil {
		if k, ok := servermiddleware.GetAPIKeyFromContext(c); ok && k != nil {
			key = k
			keyID, keyName, userID = k.ID, k.Name, k.UserID
			if k.GroupID != nil {
				groupID = *k.GroupID
			}
		}
	}
	if e.t != nil {
		model = e.t.fold(c, key, groupID, model)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if model != "" {
		e.model = model
	}
	e.stream = stream
	if keyID > 0 {
		e.apiKeyID, e.apiKeyName, e.userID, e.groupID = keyID, keyName, userID, groupID
	}
}

// NoteAccount records the upstream account the request was sent to.
func (e *entry) NoteAccount(accountID int64) {
	e.mu.Lock()
	e.accountID = accountID
	e.mu.Unlock()
}

// onFrame is called by the frame observer with e.mu held.
func (e *entry) onFrame(output, terminal bool) {
	if output {
		now := time.Now()
		if e.firstOutput.IsZero() {
			e.firstOutput = now
		}
		e.lastOutput = now
		e.outputFrames++
	}
	if terminal {
		e.terminal = true
	}
}

// Request is the snapshot of one in-flight request. Times are Unix
// milliseconds (0 = not yet), so snapshots of other instances compare on the
// reader's clock.
type Request struct {
	Instance     string `json:"i,omitempty"`
	ID           uint64 `json:"id"`
	StartMs      int64  `json:"s"`
	Path         string `json:"p,omitempty"`
	Model        string `json:"m,omitempty"`
	Stream       bool   `json:"st,omitempty"`
	AccountID    int64  `json:"a,omitempty"`
	APIKeyID     int64  `json:"k,omitempty"`
	APIKeyName   string `json:"kn,omitempty"`
	UserID       int64  `json:"u,omitempty"`
	GroupID      int64  `json:"g,omitempty"` // the caller's API key's group (0: none, or not known yet)
	FirstByteMs  int64  `json:"fb,omitempty"`
	FirstOutMs   int64  `json:"fo,omitempty"`
	LastOutMs    int64  `json:"lo,omitempty"`
	OutputFrames int64  `json:"of,omitempty"`
	Terminal     bool   `json:"t,omitempty"`
	ClientGone   bool   `json:"cg,omitempty"`
}

func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (e *entry) snapshot() Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return Request{
		ID: e.id, StartMs: unixMs(e.start), Path: e.path, Model: e.model, Stream: e.stream,
		AccountID: e.accountID, APIKeyID: e.apiKeyID, APIKeyName: e.apiKeyName, UserID: e.userID, GroupID: e.groupID,
		FirstByteMs: unixMs(e.firstByte), FirstOutMs: unixMs(e.firstOutput), LastOutMs: unixMs(e.lastOutput),
		OutputFrames: e.outputFrames, Terminal: e.terminal,
		ClientGone: e.writeFailed || (e.client != nil && e.client.Err() != nil),
	}
}

// Snapshot returns this instance's in-flight requests.
func (t *Tracker) Snapshot() []Request {
	t.mu.Lock()
	list := make([]*entry, 0, len(t.entries))
	for _, e := range t.entries {
		list = append(list, e)
	}
	t.mu.Unlock()
	out := make([]Request, 0, len(list))
	for _, e := range list {
		out = append(out, e.snapshot())
	}
	return out
}

// Len is the number of in-flight requests on this instance.
func (t *Tracker) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

func (t *Tracker) add(c *gin.Context) *entry {
	e := &entry{id: t.nextID.Add(1), start: t.now(), path: c.Request.URL.Path, client: c.Request.Context(), t: t}
	t.mu.Lock()
	t.entries[e.id] = e
	t.mu.Unlock()
	return e
}

func (t *Tracker) remove(e *entry) {
	t.mu.Lock()
	delete(t.entries, e.id)
	t.mu.Unlock()
}

// Tap wraps the first shared middleware of a gateway chain: the request is in
// flight from before the chain runs until it returns. WebSocket upgrades keep
// the bare writer and are not tracked (a socket is a session, not a request).
func (t *Tracker) Tap(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil || c.IsWebsocket() {
			inner(c)
			return
		}
		e := t.add(c)
		w := &observingWriter{ResponseWriter: c.Writer, e: e}
		c.Set(service.GatexLiveEntryKey, e)
		c.Writer = w
		defer func() {
			w.close()
			if c.Writer == gin.ResponseWriter(w) {
				c.Writer = w.ResponseWriter
			}
			t.remove(e)
		}()
		inner(c)
	}
}

// observingWriter passes everything to the wrapped writer and feeds the bytes
// it accepted to the frame observer.
type observingWriter struct {
	gin.ResponseWriter
	e *entry

	// guarded by e.mu
	closed  bool
	decided bool
	sse     bool
	frames  frameObserver
}

// Unwrap lets http.ResponseController reach the wrapped writer.
func (w *observingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *observingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	observeWrite(w, p[:max(min(n, len(p)), 0)], err != nil)
	return n, err
}

func (w *observingWriter) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	observeWrite(w, s[:max(min(n, len(s)), 0)], err != nil)
	return n, err
}

func observeWrite[T []byte | string](w *observingWriter, p T, failed bool) {
	if len(p) == 0 && !failed {
		return
	}
	e := w.e
	e.mu.Lock()
	defer e.mu.Unlock()
	if w.closed {
		return
	}
	if failed {
		e.writeFailed = true
	}
	if len(p) == 0 {
		return
	}
	if e.firstByte.IsZero() {
		e.firstByte = time.Now()
	}
	if !w.decided {
		w.decided = true
		w.sse = isEventStream(w.ResponseWriter.Header().Get("Content-Type"))
	}
	if w.sse {
		feed(&w.frames, p, e)
	}
}

func (w *observingWriter) close() {
	w.e.mu.Lock()
	w.closed = true
	w.e.mu.Unlock()
}

func isEventStream(contentType string) bool {
	return len(contentType) >= len("text/event-stream") &&
		equalFoldASCII(contentType[:len("text/event-stream")], "text/event-stream")
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
