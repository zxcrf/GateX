package logmirror

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// What GateX gives the document, where AIStack's entry had other sources:
//
//   - tokens: parsed from the answer the client was sent (usage.go); GateX's
//     request context carries no usage.
//   - first write (AIStack ClientFirstWriteMs): the time from the tap to the
//     first body byte (or header flush) the client was sent. GateX records no
//     first-token time, so it is also tokenDelay, as AIStack does for answers
//     without one; for streams it approximates the time to the first token
//     (heartbeats or an early header flush make it earlier).
//     x-envoy-upstream-service-time (time after the upstream call started) is
//     not known and left out, as AIStack does without it.
//   - a client that left before anything was written: status 499 with no
//     answer (request side only), when the chain returns. AIStack's 100 ms
//     early snapshot of a cancelled request is not ported: the document is
//     submitted when the chain returns.

const (
	// tailBytes is the rolling window kept behind a cut answer, so the usage
	// at its end is still found.
	tailBytes = 64 << 10
	// maxHeaderBytes bounds the request or response headers of one document;
	// headers past it are left out.
	maxHeaderBytes = 64 << 10
	// redacted replaces a credential when raw_credentials is off.
	redacted = "[redacted]"
	// maxIDBytes bounds a response id.
	maxIDBytes = 1024
)

// Gin context key the gateway handlers set to the model (reqlog uses it too).
const ginKeyModel = "ops_model"

// bodyDeniedRoutes never get bodies: the Live (WebRTC) call setup exchanges
// SDP, and SDP carries ICE credentials (the same routes as reqlog).
var bodyDeniedRoutes = map[string]struct{}{
	"/v1/live":                          {},
	"/live":                             {},
	"/backend-api/codex/realtime/calls": {},
}

// Tap wraps the first shared middleware of a gateway chain. While the mirror
// is off it costs one atomic load per request and buffers nothing. On, it tees
// the answer while the chain runs and submits one document when it returns;
// it never changes the request, the answer, its flushing or its timing.
func (m *Mirror) Tap(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if m.current.Load() == nil || c.Request == nil || c.IsWebsocket() {
			inner(c)
			return
		}
		m.capture(c, inner)
	}
}

func (m *Mirror) capture(c *gin.Context, inner gin.HandlerFunc) {
	start := time.Now()
	_, denied := bodyDeniedRoutes[c.FullPath()]
	tee := &teeWriter{ResponseWriter: c.Writer, m: m, start: start, limit: m.base.MaxResponseBytes, noBody: denied}
	completed := false
	defer func() {
		if c.Writer == gin.ResponseWriter(tee) {
			c.Writer = tee.ResponseWriter
		}
		resp := tee.close()
		if !completed {
			// The chain panicked: free the buffers and let the panic travel.
			m.release(resp.reserved)
			return
		}
		m.finish(c, resp, start, denied)
	}()
	c.Writer = tee
	inner(c)
	completed = true
}

// finish builds the entry of a completed request and hands it to the current
// writer.
func (m *Mirror) finish(c *gin.Context, resp captured, start time.Time, denied bool) {
	cost := resp.reserved
	drop := func() {
		m.release(cost)
		m.stats.dropped.Add(1)
	}
	if resp.overBudget {
		drop()
		return
	}
	req := c.Request
	completedAt := time.Now()
	status := resp.status
	if !resp.written && req.Context().Err() != nil {
		// Nothing was sent and the client is gone: no answer.
		status = statusClientClosedRequest
	}
	raw := m.base.RawCredentials

	e := &Entry{
		Timestamp:        completedAt.UTC(),
		RequestStartedAt: start,
		Method:           req.Method,
		Host:             req.Host,
		Scheme:           requestScheme(req),
		StatusCode:       status,
		Stream:           resp.stream,
		IPAddress:        c.ClientIP(),
	}
	e.ClientRequestID = ctxString(req, ctxkey.ClientRequestID)
	e.RequestID = ctxString(req, ctxkey.RequestID)
	if req.URL != nil {
		e.Path = req.URL.Path
		e.RequestURI = req.URL.RequestURI()
		if !raw {
			e.RequestURI = redactQuery(e.RequestURI)
		}
	}
	var headerBytes int
	e.RequestHeader, headerBytes = headerMap(req.Header, !raw)
	if raw {
		// The redacted map is not used: the raw one replaces it in the document.
		e.RawRequestHeader, e.RequestHeader = e.RequestHeader, nil
	}
	var respHeaderBytes int
	e.ResponseHeader, respHeaderBytes = headerMap(resp.header, true)

	if apiKey, ok := servermiddleware.GetAPIKeyFromContext(c); ok && apiKey != nil {
		e.APIKey = MaskAPIKey(apiKey.Key)
		e.APIKeyName = apiKey.Name
		if apiKey.Group != nil {
			e.GroupName = apiKey.Group.Name
		}
		if raw {
			e.RawAPIKey = apiKey.Key
		}
	} else if raw {
		// The site records the key a refused request carried.
		e.RawAPIKey = headerAPIKey(req)
	}

	// Timing (see the file comment).
	elapsed := int(completedAt.Sub(start).Milliseconds())
	e.DurationMs = &elapsed
	e.ClientFirstWriteMs = resp.firstWriteMs
	if !resp.writeFailed && req.Context().Err() == nil {
		e.ClientCompleteMs = resp.lastWriteMs
	}

	// The request body the chain buffered (PrereadBody); an unread one is
	// never touched.
	var reqBody []byte
	reqTruncated := false
	if pre, ok := req.Body.(*httputil.PrereadBody); ok && !denied {
		body := pre.Bytes()
		n := min(len(body), m.base.MaxRequestBytes)
		reqTruncated = n < len(body)
		reqBody = body[:n]
	}
	meta := int64(headerBytes + respHeaderBytes + len(e.Host) + len(e.RequestURI) + len(e.Path) + 512)
	if !m.reserve(meta + int64(len(reqBody))) {
		drop()
		return
	}
	cost += meta + int64(len(reqBody))
	if len(reqBody) > 0 {
		e.RequestBody = append(make([]byte, 0, len(reqBody)), reqBody...)
	}

	// Only cheap lookups here; the scans of the bodies (the model of the
	// request body, the usage and the response id of the answer) run in the
	// writer goroutine (Entry.derive), so the request is not held up by them.
	e.RequestedModel = contextModel(c)
	p := &pendingScan{reqTruncated: reqTruncated}
	if status != statusClientClosedRequest || len(resp.head) > 0 {
		e.ResponseBody = resp.head
		p.answer, p.tail, p.truncated, p.tailContiguous = true, resp.tail, resp.truncated, resp.tailContiguous
	} else if resp.tail != nil {
		m.release(tailBytes)
		cost -= tailBytes
	}
	e.pending = p

	w := m.current.Load()
	if w == nil {
		// Switched off while the request ran.
		m.release(cost)
		return
	}
	w.submit(queued{entry: e, cost: cost})
}

// pendingScan is what Entry.derive needs to finish an entry in the writer.
type pendingScan struct {
	reqTruncated   bool
	answer         bool // an answer was captured: read its usage and id
	tail           []byte
	truncated      bool
	tailContiguous bool
}

// ScanBodies fills the fields that need a scan of the bodies (the requested
// model when absent, the usage and the response id) of an entry built outside
// the gateway tap: the access-log export (logsink) reads the bodies back from
// the request log. tail is the end of a truncated stream answer, not
// contiguous with ResponseBody.
func (e *Entry) ScanBodies(reqTruncated, respTruncated bool, tail []byte) {
	e.pending = &pendingScan{
		reqTruncated: reqTruncated,
		answer:       e.StatusCode != 0,
		tail:         tail,
		truncated:    respTruncated,
	}
	e.derive()
}

// derive fills the fields that need a scan of the bodies. It runs once, in
// the writer goroutine.
func (e *Entry) derive() {
	p := e.pending
	if p == nil {
		return
	}
	e.pending = nil
	if e.RequestedModel == "" {
		e.RequestedModel = bodyModel(e.RequestBody, p.reqTruncated)
	}
	if !p.answer {
		return
	}
	// When the answer carries no usage the counts stay 0 (written "0" on a
	// success, like the site's numeric strings).
	u := parseUsage(e.ResponseBody, p.tail, e.Stream, p.truncated, p.tailContiguous)
	e.InputTokens, e.OutputTokens = u.input, u.output
	e.CacheReadTokens, e.CacheCreationTokens = u.cacheRead, u.cacheCreation
	if !e.Stream && !p.truncated {
		e.ResponseID = responseIDOf(e.ResponseBody)
	}
}

// contextModel is the public model the gateway resolved: its requested public
// model, else its model.
func contextModel(c *gin.Context) string {
	if v := ctxString(c.Request, ctxkey.RequestedPublicModel); v != "" {
		return v
	}
	if v, ok := c.Get(ginKeyModel); ok {
		if s, _ := v.(string); strings.TrimSpace(s) != "" {
			return cut(strings.TrimSpace(s), 256)
		}
	}
	return ctxString(c.Request, ctxkey.Model)
}

// bodyModel is the "model" of a whole JSON request body.
func bodyModel(body []byte, truncated bool) string {
	if !truncated && len(body) > 0 && gjson.ValidBytes(body) {
		if model := gjson.GetBytes(body, "model"); model.Type == gjson.String {
			return cut(strings.TrimSpace(model.String()), 256)
		}
	}
	return ""
}

// responseIDOf is the id of a JSON answer: the top-level "id", else Gemini's
// "responseId" (AIStack's response id of a non-stream answer).
func responseIDOf(body []byte) string {
	for _, path := range []string{"id", "responseId"} {
		if v := gjson.GetBytes(body, path); v.Type == gjson.String && v.String() != "" && len(v.String()) <= maxIDBytes {
			return v.String()
		}
	}
	return ""
}

func ctxString(req *http.Request, k ctxkey.Key) string {
	v, _ := req.Context().Value(k).(string)
	return cut(strings.TrimSpace(v), 256)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// MaskAPIKey is AIStack's BodyLogMaskAPIKey: the first and last four
// characters and a short SHA-256 digest; keys of 8 characters or fewer only
// the digest.
func MaskAPIKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	digest := hex.EncodeToString(sum[:])
	if len(raw) <= 8 {
		return "sha256:" + digest[:12]
	}
	return raw[:4] + "..." + raw[len(raw)-4:] + ":sha256:" + digest[:12]
}

// credentialHeader reports the headers AIStack's body log never writes in
// clear (plus apikey, which its gateway accepts as a key header).
func credentialHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "apikey", "x-goog-api-key", "x-auth-token", "cookie", "set-cookie":
		return true
	}
	return false
}

// headerMap flattens h (values joined by ","), credentials replaced by
// [redacted] when redact is set. It is bounded by maxHeaderBytes.
func headerMap(h http.Header, redact bool) (map[string]string, int) {
	if len(h) == 0 {
		return nil, 0
	}
	out := make(map[string]string, len(h))
	size := 0
	for key, values := range h {
		value := strings.Join(values, ",")
		if redact && credentialHeader(key) {
			value = redacted
		}
		if size+len(key)+len(value) > maxHeaderBytes {
			continue
		}
		size += len(key) + len(value)
		out[key] = value
	}
	return out, size
}

// credentialParams are the query parameters that carry a key (Gemini ?key=).
var credentialParams = map[string]struct{}{
	"key": {}, "api_key": {}, "apikey": {}, "api-key": {}, "x-api-key": {}, "x-goog-api-key": {},
	"access_token": {}, "token": {}, "auth": {}, "authorization": {},
}

// redactQuery replaces the values of credential parameters in a request URI,
// keeping everything else as sent.
func redactQuery(uri string) string {
	path, query, ok := strings.Cut(uri, "?")
	if !ok || query == "" {
		return uri
	}
	parts := strings.Split(query, "&")
	changed := false
	for i, part := range parts {
		name, _, hasValue := strings.Cut(part, "=")
		// Compare the decoded name: ?%6Bey= is ?key= to the server.
		decoded, err := url.QueryUnescape(name)
		if err != nil {
			decoded = name
		}
		if _, sensitive := credentialParams[strings.ToLower(strings.TrimSpace(decoded))]; sensitive && hasValue {
			parts[i] = name + "=" + redacted
			changed = true
		}
	}
	if !changed {
		return uri
	}
	return path + "?" + strings.Join(parts, "&")
}

// headerAPIKey is the key a request carries (only for refused requests with
// raw_credentials): a key header, a bearer token, or Gemini's ?key=.
func headerAPIKey(req *http.Request) string {
	for _, name := range []string{"Apikey", "X-Api-Key", "X-Goog-Api-Key"} {
		if value := strings.TrimSpace(req.Header.Get(name)); value != "" {
			return value
		}
	}
	auth := strings.TrimSpace(req.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if req.URL != nil {
		return strings.TrimSpace(req.URL.Query().Get("key"))
	}
	return ""
}

// requestScheme is the client's scheme: X-Forwarded-Proto, else TLS.
func requestScheme(r *http.Request) string {
	if proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); proto != "" {
		return strings.ToLower(cut(proto, 16))
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// teeWriter copies what the handler writes into a bounded head buffer and a
// rolling tail, and records when the client was first and last written to.
// Every method of the wrapped writer is passed through unchanged; Write,
// WriteString, Flush and WriteHeaderNow are observed after the wrapped writer
// has run them.
type teeWriter struct {
	gin.ResponseWriter
	m      *Mirror
	start  time.Time
	limit  int
	noBody bool

	mu          sync.Mutex
	closed      bool
	decided     bool
	stream      bool
	truncated   bool
	writeFailed bool
	overBudget  bool
	reserved    int64
	head        []byte
	tail        []byte // ring of tailBytes once the head is full
	tailPos     int
	tailFull    bool
	firstWrite  *int64
	lastWrite   *int64
}

// Unwrap lets http.ResponseController reach the wrapped writer.
func (w *teeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *teeWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	observe(w, p[:max(min(n, len(p)), 0)], err != nil)
	return n, err
}

func (w *teeWriter) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	observe(w, s[:max(min(n, len(s)), 0)], err != nil)
	return n, err
}

func (w *teeWriter) Flush() {
	w.ResponseWriter.Flush()
	w.markIfWritten()
}

func (w *teeWriter) WriteHeaderNow() {
	w.ResponseWriter.WriteHeaderNow()
	w.markIfWritten()
}

func (w *teeWriter) markIfWritten() {
	if !w.Written() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.mark()
	}
}

// mark records a write to the client; the first time stays.
func (w *teeWriter) mark() {
	elapsed := time.Since(w.start).Milliseconds()
	if w.firstWrite == nil {
		w.firstWrite = &elapsed
	}
	w.lastWrite = &elapsed
}

// observe records bytes the wrapped writer accepted.
func observe[T []byte | string](w *teeWriter, p T, failed bool) {
	if len(p) == 0 && !failed {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if failed {
		w.writeFailed = true
	}
	if len(p) == 0 {
		return
	}
	w.mark()
	if !w.decided {
		w.decided = true
		w.stream = isEventStream(w.ResponseWriter.Header().Get("Content-Type"))
	}
	if w.noBody || w.overBudget {
		return
	}
	off := 0
	if room := w.limit - len(w.head); room > 0 {
		off = min(room, len(p))
		if !w.growHead(len(w.head) + off) {
			w.dropForBudget()
			return
		}
		w.head = append(w.head, p[:off]...)
	}
	rest := len(p) - off
	if rest == 0 {
		return
	}
	w.truncated = true
	if w.tail == nil {
		if !w.m.reserve(tailBytes) {
			w.dropForBudget()
			return
		}
		w.reserved += tailBytes
		w.tail = make([]byte, tailBytes)
	}
	if rest >= tailBytes {
		copy(w.tail, p[len(p)-tailBytes:])
		w.tailPos, w.tailFull = 0, true
		return
	}
	n := copy(w.tail[w.tailPos:], p[off:])
	if n < rest {
		copy(w.tail, p[off+n:])
		w.tailPos, w.tailFull = rest-n, true
		return
	}
	w.tailPos += n
	if w.tailPos == tailBytes {
		w.tailPos, w.tailFull = 0, true
	}
}

// growHead makes room for need bytes, charging the growth to the budget.
func (w *teeWriter) growHead(need int) bool {
	if need <= cap(w.head) {
		return true
	}
	newCap := min(max(2*cap(w.head), 4096, need), w.limit)
	delta := int64(newCap - cap(w.head))
	if !w.m.reserve(delta) {
		return false
	}
	w.reserved += delta
	grown := make([]byte, len(w.head), newCap)
	copy(grown, w.head)
	w.head = grown
	return true
}

// dropForBudget gives up this request's document.
func (w *teeWriter) dropForBudget() {
	w.m.release(w.reserved)
	w.reserved = 0
	w.head, w.tail = nil, nil
	w.overBudget = true
}

// captured is what a closed teeWriter hands over.
type captured struct {
	head, tail     []byte
	tailContiguous bool
	reserved       int64
	status         int
	written        bool
	header         http.Header
	stream         bool
	truncated      bool
	writeFailed    bool
	overBudget     bool
	firstWriteMs   *int64
	lastWriteMs    *int64
}

// close ends the observation and returns the buffers. A goroutine that still
// holds the writer afterwards writes straight through.
func (w *teeWriter) close() captured {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return captured{}
	}
	w.closed = true
	out := captured{
		head: w.head, reserved: w.reserved, stream: w.stream, truncated: w.truncated,
		writeFailed: w.writeFailed, overBudget: w.overBudget, firstWriteMs: w.firstWrite, lastWriteMs: w.lastWrite,
		status: w.Status(), written: w.Written(), header: w.Header().Clone(),
	}
	if w.tail != nil {
		if w.tailFull {
			lin := make([]byte, 0, tailBytes)
			lin = append(lin, w.tail[w.tailPos:]...)
			out.tail = append(lin, w.tail[:w.tailPos]...)
		} else {
			out.tail = w.tail[:w.tailPos]
			out.tailContiguous = true
		}
	}
	w.head, w.tail, w.reserved = nil, nil, 0
	return out
}

// isEventStream reports a server-sent-events content type.
func isEventStream(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
}
