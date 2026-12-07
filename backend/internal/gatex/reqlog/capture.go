package reqlog

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// tailBytes is the size of the rolling window kept behind a truncated stream.
const tailBytes = 16 << 10

// requestIDPrefix is the prefix upstream gives a usage row whose id comes from
// the request context (service.resolveUsageBillingRequestID).
const requestIDPrefix = "client:"

// Gin context keys the gateway handlers set while serving a request
// (handler/ops_error_logger.go: opsModelKey, opsAccountIDKey); the error log
// reads the same keys. service.OpsUpstreamModelKey is exported.
const (
	ginKeyModel     = "ops_model"
	ginKeyAccountID = "ops_account_id"
)

// DocumentID returns the id of the document of the request carrying ctx: the
// bare ClientRequestID, read from the same context key as upstream. It is
// ops_error_logs.client_request_id, and usage_logs.request_id is "client:" + it
// (see UsageDocumentID).
//
// The usage row joins only for plain forwarded requests, where upstream
// resolves the usage id from the request context. It does NOT join the usage
// row of:
//   - forced ids, which win over the context: standalone web search
//     ("web_search:"), Grok video ("grok-video:"), Grok audio/TTS/STT
//     ("grok_audio:"), Grok realtime ("grok_realtime:"), Gemini cached content;
//   - /v1/live (and the Codex realtime call route), billed per call;
//   - batch and async image settlement, billed after the request returned;
//   - Responses WebSocket turns (WebSocket upgrades are not captured at all).
//
// Those usage rows have no request-log document to join.
func DocumentID(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	id, _ := ctx.Value(ctxkey.ClientRequestID).(string)
	id = strings.TrimSpace(id)
	if id == "" {
		return "", false
	}
	return id, true
}

// UsageDocumentID returns the document id of a usage row: its request_id
// without the "client:" prefix. Rows with any other id form (forced ids, see
// DocumentID) have no document.
func UsageDocumentID(requestID string) (string, bool) {
	id, ok := strings.CutPrefix(requestID, requestIDPrefix)
	if !ok || strings.TrimSpace(id) == "" {
		return "", false
	}
	return id, true
}

// HasDocumentID reports whether a usage_logs.request_id can have a document at
// all (see UsageDocumentID).
func HasDocumentID(requestID string) bool {
	_, ok := UsageDocumentID(requestID)
	return ok
}

// document is one captured request. The body slices are owned by it; cost is
// the in-flight budget held by its bodies and metadata until the writer has
// encoded them.
type document struct {
	id              string // the bare client request id
	serverRequestID string // ctxkey.RequestID (X-Request-Id)
	userID          int64
	apiKeyID        int64
	groupID         *int64
	accountID       *int64
	platform        string
	model           string
	requestedModel  string
	upstreamModel   string
	startedAt       time.Time
	completedAt     time.Time

	method        string
	path          string
	pathTruncated bool
	status        int
	stream        bool
	clientAborted bool
	reqHeaders    map[string]string
	respHeaders   map[string]string

	reqContentType string
	reqBytes       int64
	reqBody        []byte
	reqTruncated   bool
	reqSniff       bool // undeclared type: keep the body only if it is UTF-8 text

	respBytes     int64
	respBody      []byte
	respTruncated bool
	respTail      []byte
	respSniff     bool

	responseID string
	omitted    string
	// guard is the verdict of the guard gateway, nil when it did not evaluate
	// the request.
	guard *GuardSummary
	cost  int64 // everything this document holds of the budget
	// respCost is the part of cost held by the response buffers.
	respCost int64
}

// SetResponseSink makes the tap hand the response id and status of every
// identified request to sink (see ResponseStore). It must be called before the
// tap is installed.
func (s *Service) SetResponseSink(sink ResponseSink) { s.sink = sink }

// Tap wraps the first shared middleware of a gateway chain (ClientRequestID,
// which runs the rest of the chain through c.Next): it tees the response while
// the chain runs and queues one document when it returns. It never changes the
// request, the response, or their timing.
func (s *Service) Tap(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		// WebSocket upgrades are not captured and must keep the bare writer.
		if c.Request == nil || c.IsWebsocket() || s.stopped.Load() {
			inner(c)
			return
		}
		// Elasticsearch is down: do not buffer what would be dropped anyway.
		// The response id is still read when a sink wants it (it costs no
		// buffer).
		circuit := s.circuitIsOpen()
		if circuit && s.sink == nil {
			inner(c)
			if _, _, ok := s.loggable(c, c.Writer.Status()); ok {
				s.stats.droppedCircuit.Add(1)
				s.guardDropped(requestContext(c))
			}
			return
		}
		tee := &teeWriter{ResponseWriter: c.Writer, svc: s, limit: s.cfg.MaxResponseBytes, noBody: circuit}
		denied := bodyDeniedRoute(c.FullPath())
		if denied {
			tee.noBody, tee.noID, tee.omitted = true, true, omitRoute
		}
		start := time.Now()
		completed := false
		defer func() {
			if c.Writer == gin.ResponseWriter(tee) {
				c.Writer = tee.ResponseWriter
			}
			if !completed {
				// The chain panicked: free the buffers and let the panic travel.
				tee.close().free(s)
				return
			}
			s.finish(c, tee, start, denied, circuit)
		}()
		c.Writer = tee
		inner(c)
		completed = true
	}
}

// identify returns the API key and the client request id of a finished
// request; both are needed for anything to be recorded.
func (s *Service) identify(c *gin.Context) (*service.APIKey, string, bool) {
	if c.Request == nil {
		return nil, "", false
	}
	apiKey, ok := servermiddleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return nil, "", false
	}
	id, ok := DocumentID(c.Request.Context())
	if !ok {
		return nil, "", false
	}
	return apiKey, id, true
}

// loggable reports whether a finished request gets a document: it must be
// identified and pass the capture_errors switch. A request the guard gateway
// recorded (a hit, a mask, a block) is always logged: a blocked request is a
// 403, and dropping it with capture_errors off would lose the audit trail.
func (s *Service) loggable(c *gin.Context, status int) (*service.APIKey, string, bool) {
	if !s.cfg.CaptureErrors && status >= http.StatusBadRequest {
		if v, ok := guardVerdict(requestContext(c)); !ok || !v.Recorded() {
			return nil, "", false
		}
	}
	return s.identify(c)
}

// requestContext is the context of the request being served, nil-safe.
func requestContext(c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return nil
	}
	return c.Request.Context()
}

// guardVerdict is the verdict the guard gateway published for the request.
func guardVerdict(ctx context.Context) (ctxkey.GuardVerdict, bool) {
	if ctx == nil {
		return ctxkey.GuardVerdict{}, false
	}
	v, ok := ctx.Value(ctxkey.GuardVerdictKey).(ctxkey.GuardVerdict)
	return v, ok
}

// guardRawBody is the inbound body the guard gateway published before masking
// it in place (ctxkey.GuardRawBodyKey). The slice belongs to the request.
func guardRawBody(ctx context.Context) ([]byte, bool) {
	if ctx == nil {
		return nil, false
	}
	raw, ok := ctx.Value(ctxkey.GuardRawBodyKey).([]byte)
	return raw, ok && len(raw) > 0
}

// excerptModeStrictRedacted is guard.ExcerptMode's strict_redacted: the audit
// trail keeps no input text at all. reqlog cannot import guard (guard publishes
// the verdict through ctxkey for exactly that reason), so the value is spelled
// out here.
const excerptModeStrictRedacted = "strict_redacted"

// guardExcerptMode is the retention mode the guard gateway published with the
// verdict: how much of the request the audit row keeps. Empty means the guard did
// not evaluate the request, or a writer that predates the field.
func guardExcerptMode(ctx context.Context) string {
	v, ok := guardVerdict(ctx)
	if !ok {
		return ""
	}
	return v.ExcerptMode
}

// captureGuard builds the guard object of a document from the verdict the guard
// gateway published: every field of the verdict, ExcerptMode included. The mode
// is what makes Masked unambiguous — under raw_excerpt the stored body is the
// inbound one, under masked_context it is the masked one — so a reader of the
// document can tell the two apart without the policy. A request the guard did not
// evaluate (no verdict, or one without an action) gets none.
func captureGuard(ctx context.Context) *GuardSummary {
	v, ok := guardVerdict(ctx)
	if !ok || v.FinalAction == "" {
		return nil
	}
	action, _ := cutText(v.FinalAction, maxModelBytes)
	exempt, _ := cutText(v.ExemptApplied, maxModelBytes)
	schema := v.SchemaVersion
	if schema == 0 {
		// A writer that predates the field: the summary is still this shape.
		schema = 1
	}
	return &GuardSummary{
		SchemaVersion:    schema,
		FinalAction:      action,
		DataLevel:        int(v.DataLevel),
		SensitiveContent: v.SensitiveContent,
		AttachmentHit:    v.AttachmentHit,
		Masked:           v.Masked,
		ExemptApplied:    exempt,
		SnapshotVersion:  v.SnapshotVersion,
		PolicyVersion:    v.PolicyVersion,
		HitCount:         v.HitCount,
		ExcerptMode:      v.ExcerptMode,
	}
}

// guardDropped counts and reports a request the guard recorded whose document
// the open circuit dropped. Ordinary drops are only counted; a lost compliance
// row is counted apart (Stats.DroppedGuard) and named in the log (rate limited
// like the other warnings). The circuit is open before the request comes in, so
// no document is built and the queue's own counting never sees it.
func (s *Service) guardDropped(ctx context.Context) {
	v, ok := guardVerdict(ctx)
	if !ok || !v.Recorded() {
		return
	}
	s.stats.droppedGuard.Add(1)
	s.warnRateLimited(&s.warnOverload, "gatex reqlog: Elasticsearch is unavailable; a request the guard recorded was not logged",
		"final_action", v.FinalAction, "hit_count", v.HitCount)
}

// finish records the response of a completed request and builds and queues
// its document. circuit: Elasticsearch was unavailable when the request came
// in, no body was buffered and the document is dropped.
func (s *Service) finish(c *gin.Context, tee *teeWriter, start time.Time, bodyDenied, circuit bool) {
	resp := tee.close()
	status := tee.ResponseWriter.Status()
	completedAt := time.Now()
	if s.sink != nil {
		// The response id and the status are metadata of the call, recorded
		// whatever becomes of the document (capture_errors included). Nothing
		// written yet and gin's default status: no status was answered (the
		// client is usually gone), so none is recorded. A status the chain set
		// without a body (c.Status(204)) is what gin sends after it: kept.
		if apiKey, id, ok := s.identify(c); ok {
			answered := status
			if !tee.ResponseWriter.Written() && status == http.StatusOK {
				answered = 0
			}
			s.sink.Record(ResponseRecord{RequestID: requestIDPrefix + id, APIKeyID: apiKey.ID,
				ResponseID: resp.responseID, StatusCode: answered, At: completedAt})
		}
	}
	apiKey, id, ok := s.loggable(c, status)
	if !ok {
		resp.free(s)
		return
	}
	if circuit {
		s.stats.droppedCircuit.Add(1)
		s.guardDropped(requestContext(c))
		resp.free(s)
		return
	}

	d := &document{
		id:          id,
		userID:      apiKey.UserID,
		apiKeyID:    apiKey.ID,
		startedAt:   start,
		completedAt: completedAt,
		method:      c.Request.Method,
		status:      status,
		responseID:  resp.responseID,
		// A cancelled request context or a failed write means the client left.
		clientAborted: c.Request.Context().Err() != nil || resp.writeFailed,
		stream:        resp.stream,
		respBytes:     resp.total,
		respBody:      resp.head,
		respTruncated: resp.truncated,
		respTail:      resp.tail,
		respSniff:     resp.sniff,
		omitted:       resp.omitted,
		cost:          resp.reserved,
		respCost:      resp.reserved,
	}
	if apiKey.GroupID != nil {
		g := *apiKey.GroupID
		d.groupID = &g
	}
	s.captureRouting(c, apiKey, d)
	d.guard = captureGuard(c.Request.Context())

	// Metadata is client controlled too: it is bounded and charged like bodies.
	var reqHeaderBytes, respHeaderBytes int
	d.reqHeaders, reqHeaderBytes = redactHeaders(c.Request.Header, requestHeaderAllowed)
	d.respHeaders, respHeaderBytes = redactHeaders(tee.ResponseWriter.Header(), responseHeaderAllowed)
	d.reqContentType, _ = cutText(c.Request.Header.Get("Content-Type"), maxHeaderValueBytes)
	if c.Request.URL != nil {
		// Path only: Gemini clients may pass the key as ?key=.
		d.path, d.pathTruncated = cutText(c.Request.URL.Path, maxPathBytes)
	}
	meta := int64(len(d.id) + len(d.serverRequestID) + len(d.platform) + len(d.model) + len(d.requestedModel) + len(d.upstreamModel) +
		len(d.method) + len(d.path) + len(d.reqContentType) + len(d.responseID) + reqHeaderBytes + respHeaderBytes)
	if g := d.guard; g != nil {
		meta += int64(len(g.FinalAction) + len(g.ExemptApplied))
	}
	if !s.reserve(meta) {
		// Not even the metadata fits: the document is dropped.
		if d.omitted != omitBudget {
			s.stats.droppedBudget.Add(1)
		}
		s.discard(d)
		return
	}
	d.cost += meta

	if bodyDenied {
		d.omitted = omitRoute
	}
	s.captureRequestBody(c.Request, d)
	s.enqueue(d)
}

// captureRouting reads what the gateway learnt while serving the request: the
// server request id, the upstream account, the platform and the models. Every
// value is bounded; an absent one stays empty.
func (s *Service) captureRouting(c *gin.Context, apiKey *service.APIKey, d *document) {
	ctx := c.Request.Context()
	d.serverRequestID = ctxString(ctx, ctxkey.RequestID)
	if v, ok := c.Get(ginKeyAccountID); ok {
		if id, ok := v.(int64); ok && id > 0 {
			d.accountID = &id
		}
	}
	if d.accountID == nil {
		if id, ok := ctx.Value(ctxkey.AccountID).(int64); ok && id > 0 {
			d.accountID = &id
		}
	}
	d.platform = ctxString(ctx, ctxkey.Platform)
	if d.platform == "" && apiKey.Group != nil {
		d.platform, _ = cutText(strings.TrimSpace(apiKey.Group.Platform), maxModelBytes)
	}
	d.model = ginString(c, ginKeyModel)
	if d.model == "" {
		d.model = ctxString(ctx, ctxkey.Model)
	}
	d.requestedModel = ctxString(ctx, ctxkey.RequestedPublicModel)
	if d.requestedModel == "" {
		d.requestedModel = d.model
	}
	d.upstreamModel = ginString(c, service.OpsUpstreamModelKey)
	if d.upstreamModel == "" {
		d.upstreamModel = ctxString(ctx, ctxkey.ResolvedUpstreamModel)
	}
}

// maxModelBytes bounds a model, platform or request id copied into a document.
const maxModelBytes = 256

func ctxString(ctx context.Context, k ctxkey.Key) string {
	v, _ := ctx.Value(k).(string)
	v, _ = cutText(strings.TrimSpace(v), maxModelBytes)
	return v
}

func ginString(c *gin.Context, k string) string {
	v, ok := c.Get(k)
	if !ok {
		return ""
	}
	str, _ := v.(string)
	str, _ = cutText(strings.TrimSpace(str), maxModelBytes)
	return str
}

// captureRequestBody copies at most MaxRequestBytes of the request body. What it
// copies is decided by the policy's retention mode, which the guard gateway
// published with the verdict:
//
//   - raw_excerpt: the inbound body the guard published before masking it in
//     place (ctxkey.GuardRawBodyKey). The audit trail keeps what the client sent,
//     and guard.masked says it was masked.
//   - masked_context: the body the gateway chain has already buffered
//     (PrereadBody, set by RejectConflictingRequestFields on every chain), which
//     is the masked one.
//   - strict_redacted: nothing. The mode promises the audit trail holds no input
//     text at all, and a block answers 403 without rewriting the body, so the
//     buffered body is still the client's original text — storing it would break
//     the promise on exactly the requests the mode exists for.
//
// An unread body is never touched.
func (s *Service) captureRequestBody(req *http.Request, d *document) {
	if guardExcerptMode(req.Context()) == excerptModeStrictRedacted {
		// The body is not read at all, not even to count it: the declared length
		// is metadata, the bytes are not.
		if req.ContentLength > 0 {
			d.reqBytes = req.ContentLength
		}
		if d.omitted == "" {
			d.omitted = omitGuardStrictRedacted
		}
		return
	}
	body, ok := guardRawBody(req.Context())
	if !ok {
		preread, isPreread := req.Body.(*httputil.PrereadBody)
		if !isPreread {
			if req.ContentLength > 0 {
				d.reqBytes = req.ContentLength
			}
			return
		}
		body = preread.Bytes()
	}
	d.reqBytes = int64(len(body))
	if len(body) == 0 || d.omitted == omitBudget || d.omitted == omitRoute {
		return
	}
	switch classifyContentType(d.reqContentType) {
	case bodyMultipart:
		d.omitted = omitMultipart
		return
	case bodyBinary:
		if d.omitted == "" {
			d.omitted = omitBinary
		}
		return
	case bodyUnknown:
		d.reqSniff = true
	}
	n := min(len(body), s.cfg.MaxRequestBytes)
	if !s.reserve(int64(n)) {
		// Out of budget: give up both bodies of this request, keep the metadata.
		s.stats.droppedBudget.Add(1)
		s.release(d.respCost)
		d.cost -= d.respCost
		d.respCost = 0
		d.respBody, d.respTail = nil, nil
		d.omitted = omitBudget
		return
	}
	d.cost += int64(n)
	d.reqBody = append(make([]byte, 0, n), body[:n]...)
	d.reqTruncated = n < len(body)
}

// teeWriter copies what the handler writes into a bounded head buffer and,
// for streams, a rolling tail, and reads the response id of what it writes.
// Every method of the wrapped writer is passed through unchanged; only Write
// and WriteString are observed, after the wrapped writer has taken the bytes.
type teeWriter struct {
	gin.ResponseWriter
	svc   *Service
	limit int
	// noBody: nothing of the body is buffered (a denied route, or
	// Elasticsearch unavailable); noID: the response id is not looked for.
	noBody, noID bool

	mu          sync.Mutex
	closed      bool // the chain returned: later writes pass through unobserved
	decided     bool // the response content type has been looked at
	watchID     bool // the bytes go through rid
	rid         responseIDObserver
	capture     bool
	stream      bool
	sniff       bool
	truncated   bool
	writeFailed bool
	omitted     string
	total       int64
	reserved    int64
	head        []byte
	tail        []byte // ring of tailBytes once the head is full
	tailPos     int
	tailFull    bool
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
	w.total += int64(len(p))
	if !w.decided {
		w.decide()
	}
	if w.watchID {
		observeResponseID(&w.rid, p, w.stream)
	}
	if !w.capture {
		return
	}
	// off is how much of p went into the head; the rest goes to the tail.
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
	if !w.stream {
		return
	}
	if w.tail == nil {
		if !w.svc.reserve(tailBytes) {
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

// decide looks at the response headers once, at the first body byte.
func (w *teeWriter) decide() {
	w.decided = true
	h := w.ResponseWriter.Header()
	contentType := h.Get("Content-Type")
	w.stream = isEventStream(contentType)
	if enc := strings.TrimSpace(h.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		if w.omitted == "" {
			w.omitted = omitBinary
		}
		return
	}
	kind := classifyContentType(contentType)
	// Only text can carry a response id (JSON or an event stream; an
	// undeclared type is tried too, the observer gives up on anything else).
	w.watchID = !w.noID && (kind == bodyText || kind == bodyUnknown)
	if w.noBody {
		return
	}
	switch kind {
	case bodyText:
		w.capture = true
	case bodyUnknown:
		w.capture, w.sniff = true, true
	default:
		w.omitted = omitBinary
	}
}

// growHead makes room for need bytes, charging the growth to the budget.
func (w *teeWriter) growHead(need int) bool {
	if need <= cap(w.head) {
		return true
	}
	newCap := min(max(2*cap(w.head), 1024, need), w.limit)
	delta := int64(newCap - cap(w.head))
	if !w.svc.reserve(delta) {
		return false
	}
	w.reserved += delta
	grown := make([]byte, len(w.head), newCap)
	copy(grown, w.head)
	w.head = grown
	return true
}

// dropForBudget gives up the capture of this response.
func (w *teeWriter) dropForBudget() {
	w.svc.stats.droppedBudget.Add(1)
	w.svc.release(w.reserved)
	w.reserved = 0
	w.head, w.tail = nil, nil
	w.capture = false
	w.omitted = omitBudget
}

// captured is what a closed teeWriter hands over.
type captured struct {
	head, tail  []byte
	total       int64
	reserved    int64
	stream      bool
	sniff       bool
	truncated   bool
	writeFailed bool
	omitted     string
	responseID  string
}

func (r captured) free(s *Service) { s.release(r.reserved) }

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
		head: w.head, total: w.total, reserved: w.reserved, stream: w.stream, sniff: w.sniff,
		truncated: w.truncated, writeFailed: w.writeFailed, omitted: w.omitted,
	}
	if w.watchID {
		out.responseID = w.rid.finish()
	}
	if w.tail != nil {
		// Linearise the ring; the window keeps its budget until it is encoded.
		if w.tailFull {
			lin := make([]byte, 0, tailBytes)
			lin = append(lin, w.tail[w.tailPos:]...)
			out.tail = append(lin, w.tail[:w.tailPos]...)
		} else {
			out.tail = w.tail[:w.tailPos]
		}
	}
	w.head, w.tail, w.reserved = nil, nil, 0
	return out
}
