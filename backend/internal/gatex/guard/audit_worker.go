package guard

// The bypass audit trail is written off the request path.
//
// Why a queue at all: an audit row is a database INSERT, and the gateway must
// never wait for one. The request path only appends to a buffered channel; one
// background goroutine turns the queue into batched INSERTs. The trade-off is
// explicit and deliberate: a full queue drops the event and counts it, because
// a guard that stalls the gateway in order to preserve its own log has the
// priority backwards.
//
// Why no retry: a database that is failing would turn the queue into an
// unbounded backlog that outlives the incident and then floods the database the
// moment it recovers. A failed batch is counted and logged, and those rows are
// lost on purpose — the counter is the signal, not a retry loop.
//
// There is no deadlock retry either. The write is a plain INSERT with no conflict
// clause, so two instances flushing the same dedup key no longer take a row lock
// on the same row and cannot cycle on it.

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	// defaultAuditQueueSize is how many events may wait for a flush. It is
	// generous on purpose: a burst of blocked requests must not lose rows, and
	// 4096 events is a few hundred kilobytes.
	defaultAuditQueueSize = 4096
	// defaultAuditBatchSize is how many events one INSERT carries.
	defaultAuditBatchSize = 100
	// defaultAuditFlushInterval bounds how long an event waits for a batch, so a
	// quiet gateway still writes its trail promptly instead of holding it until
	// the next burst.
	defaultAuditFlushInterval = time.Second
	// auditExcerptRunes is how much of the input a sampled clean pass keeps. It
	// matches maxEventExcerptRunes, the cap the input_excerpt check enforces.
	auditExcerptRunes = 1024
	// auditExcerptWindowRunes is how much context the two context modes keep on
	// each side of the first hit.
	auditExcerptWindowRunes = 100
	// auditShutdownTimeout bounds the final flush of Stop. The process is
	// exiting, so a database that does not answer must not hold it up.
	auditShutdownTimeout = 5 * time.Second
)

// The fixed markers an audit row carries instead of the input text.
const (
	auditExcerptBlocked  = "[BLOCKED]"
	auditExcerptRedacted = "[REDACTED]"
)

// IsExcerptMarker reports whether s is one of the fixed markers an audit row
// carries instead of the input text.
//
// A caller that has to tell "this excerpt is the request text" from "this
// excerpt is a marker" needs this: a marker is safe to hand out, the text is
// not. The check is exact, so a request that literally contained "[REDACTED]"
// is still treated as a marker — the alternative is a substring test that would
// call every excerpt containing the word a marker.
func IsExcerptMarker(s string) bool {
	return s == auditExcerptBlocked || s == auditExcerptRedacted
}

// AuditWorker writes the bypass audit trail off the request path.
type AuditWorker struct {
	st  *Store
	log *slog.Logger

	// The knobs are copied out of RuntimeOptions at construction, so the worker
	// never reads a struct another goroutine may still be filling in.
	batchSize     int
	flushInterval time.Duration

	ch chan AuditEvent

	// stopping rejects new events before the drain, so Stop's final flush sees a
	// bounded set instead of racing the request path.
	stopping atomic.Bool

	// queued counts the events accepted since construction, so the events still
	// in flight are queued - flushed - failed.
	queued  atomic.Int64
	dropped atomic.Int64
	flushed atomic.Int64
	failed  atomic.Int64

	// mu guards the lifecycle fields only, so Enqueue never waits for Start or
	// Stop.
	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// newAuditWorker builds a worker that is not running yet. The zero options are
// usable: the defaults are applied here rather than in RuntimeOptions.defaults,
// because a caller may build a worker without ever building a Runtime.
func newAuditWorker(st *Store, opts RuntimeOptions, log *slog.Logger) *AuditWorker {
	if opts.AuditQueueSize <= 0 {
		opts.AuditQueueSize = defaultAuditQueueSize
	}
	if opts.AuditBatchSize <= 0 {
		opts.AuditBatchSize = defaultAuditBatchSize
	}
	if opts.AuditFlushInterval <= 0 {
		opts.AuditFlushInterval = defaultAuditFlushInterval
	}
	if log == nil {
		log = slog.Default()
	}
	return &AuditWorker{
		st:            st,
		log:           log,
		batchSize:     opts.AuditBatchSize,
		flushInterval: opts.AuditFlushInterval,
		ch:            make(chan AuditEvent, opts.AuditQueueSize),
	}
}

// NewAuditWorker is the exported entry point of newAuditWorker, for the
// composition root and the integration tests, which live outside this package.
func NewAuditWorker(st *Store, opts RuntimeOptions, log *slog.Logger) *AuditWorker {
	return newAuditWorker(st, opts, log)
}

// Start launches the flush goroutine. It is idempotent: a second call is a
// no-op, so a caller that wires the worker from two places cannot end up with
// two writers draining one queue.
//
// The goroutine deliberately does not inherit ctx: it is derived from
// context.Background() and lives until Stop is called, exactly the way
// Runtime.Start detaches its poll loops. The composition root passes the
// startup context of the wiring phase, and that context is cancelled as soon as
// wiring returns; a worker that followed it would exit before the first request
// and every audit event would then be dropped. ctx is kept in the signature for
// the callers and tests that pass one, and is intentionally ignored.
func (w *AuditWorker) Start(ctx context.Context) {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.stopping.Store(false)
	bg, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	done := make(chan struct{})
	w.done = done
	w.mu.Unlock()

	go func() {
		defer close(done)
		w.loop(bg)
	}()
}

// Stop refuses new events, drains the queue and writes one last batch, bounded
// by ctx. It is idempotent and safe on a worker that was never started.
func (w *AuditWorker) Stop(ctx context.Context) {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return
	}
	w.started = false
	cancel, done := w.cancel, w.done
	w.cancel, w.done = nil, nil
	w.mu.Unlock()

	// The flag goes up before the cancel: an event accepted after this point
	// would arrive after the loop's own drain and be lost without a count.
	w.stopping.Store(true)
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			w.log.Warn("gatex: guard audit worker did not drain before the deadline",
				"error", ctx.Err())
			return
		}
	}
	// A request that passed the stopping check just before it was set can still
	// land in the queue after the loop drained it; this is the last sweep.
	w.drain(ctx, nil)
}

// Enqueue never blocks: a full queue drops the event and counts it.
func (w *AuditWorker) Enqueue(ev AuditEvent) {
	if w.stopping.Load() {
		w.dropped.Add(1)
		return
	}
	select {
	case w.ch <- ev:
		w.queued.Add(1)
	default:
		w.dropped.Add(1)
	}
}

// Stats returns queued, dropped, flushed and failed counts. queued is the
// number of events accepted since construction, so the events still in flight
// are queued - flushed - failed. failed counts events, not batches: one refused
// INSERT of 100 rows is 100 lost rows.
func (w *AuditWorker) Stats() (queued, dropped, flushed, failed int64) {
	return w.queued.Load(), w.dropped.Load(), w.flushed.Load(), w.failed.Load()
}

// loop is the single writer. One goroutine owns the batch, so no lock is needed
// on the hot path and the INSERTs stay in order.
func (w *AuditWorker) loop(ctx context.Context) {
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()
	batch := make([]AuditEvent, 0, w.batchSize)
	for {
		select {
		case <-ctx.Done():
			// Nothing drains the queue once this goroutine is gone, so new
			// events are refused from here on instead of filling a buffer that
			// nobody will ever write.
			w.stopping.Store(true)
			// The events already accepted must still reach the database: a
			// shutdown is not a reason to lose the tail of the trail. The
			// context is detached from the cancelled one and bounded instead.
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditShutdownTimeout)
			w.drain(fctx, batch)
			cancel()
			return
		case ev := <-w.ch:
			batch = append(batch, ev)
			if len(batch) >= w.batchSize {
				w.flush(ctx, batch)
				batch = batch[:0]
			}
		case <-ticker.C:
			if len(batch) > 0 {
				w.flush(ctx, batch)
				batch = batch[:0]
			}
		}
	}
}

// drain empties the queue into batch and writes it, in batches. It is used on
// shutdown only, where the queue is closed to new events and the caller wants
// everything that is left.
func (w *AuditWorker) drain(ctx context.Context, batch []AuditEvent) {
	for {
		select {
		case ev := <-w.ch:
			batch = append(batch, ev)
			if len(batch) >= w.batchSize {
				w.flush(ctx, batch)
				batch = batch[:0]
			}
		default:
			w.flush(ctx, batch)
			return
		}
	}
}

// flush writes one batch. A failure is counted and logged, never retried: the
// write is a plain INSERT, so a failure is the database's, not a race with
// another instance.
//
// The counters count events, not rows, and the batch is written as it arrived:
// one audited request is one row, so len(batch) is both.
func (w *AuditWorker) flush(ctx context.Context, batch []AuditEvent) {
	if len(batch) == 0 {
		return
	}
	if err := w.st.BatchInsertEvents(ctx, batch); err != nil {
		w.failed.Add(int64(len(batch)))
		w.log.Warn("gatex: guard audit batch was not written; the events are dropped",
			"events", len(batch), "error", err)
		return
	}
	w.flushed.Add(int64(len(batch)))
}

// ShouldAudit reports whether an evaluation is worth a row.
//
// Anything that changed the request, or that hit a rule at all, is always
// recorded: the trail exists to explain what the guard did, and sampling that
// away would hide exactly the rows an incident review needs. Only a clean pass
// is sampled, and that sample is what measures the miss rate of the rule set.
func ShouldAudit(p Policy, res EvalResult) bool {
	if res.FinalAction != ActionAllow || res.HitCount > 0 || res.AttachmentHit {
		return true
	}
	rate := int(p.AuditSampleRate)
	switch {
	case rate <= 0:
		return false
	case rate >= 100:
		return true
	}
	// math/rand/v2's top-level source is safe for concurrent use, which is what
	// lets the request path sample without a lock.
	return rand.IntN(100) < rate
}

// BuildExcerpt renders the input_excerpt of an audit row under the policy's
// retention mode.
//
// The excerpt is the only place the request text could reach the database, so
// the rule is decided by the mode and never by the caller:
//
//   - strict_redacted: no input text at all. A block keeps the fixed marker, any
//     other hit keeps the redaction marker, and a clean pass keeps nothing.
//   - masked_context: a window around the first hit with every hit span replaced
//     by a marker, so the row shows where the hit sat without carrying it.
//   - raw_excerpt: the same window, unmasked. This is the mode an incident
//     review needs and the one a regulated deployment must not enable.
//
// fields are the scanned fields in walk order; the first one with hits is the
// one the excerpt is taken from. A clean pass has no hit to centre on, so it
// keeps the head of the first field that is not the system prompt: the standing
// instruction is the least useful thing to sample for a miss-rate review.
//
// Every cut lands on a rune boundary, so a Chinese prompt is never split into
// invalid UTF-8, and the result is capped at maxEventExcerptRunes.
func BuildExcerpt(mode ExcerptMode, fields []FieldHit, agg EvalResult) string {
	if !ValidExcerptMode(mode) {
		// An unset mode is the column default, and a row written before the mode
		// existed is read the same way.
		mode = ExcerptMaskedContext
	}
	switch mode {
	case ExcerptStrictRedacted:
		return strictExcerpt(agg)
	case ExcerptRawExcerpt:
		return contextExcerpt(fields, false)
	default:
		return contextExcerpt(fields, true)
	}
}

// strictExcerpt keeps no input text: only the fixed markers.
func strictExcerpt(agg EvalResult) string {
	switch {
	case agg.FinalAction == ActionBlock:
		return auditExcerptBlocked
	case agg.HitCount > 0 || agg.AttachmentHit:
		return auditExcerptRedacted
	}
	// A clean pass has nothing to redact and nothing worth keeping.
	return ""
}

// contextExcerpt renders the window around the first hit of the first field that
// has one. masked replaces every hit span with a marker; raw keeps the bytes.
func contextExcerpt(fields []FieldHit, masked bool) string {
	for _, f := range fields {
		if len(f.Hits) == 0 {
			continue
		}
		if masked {
			return truncateRunes(maskedWindow(f), maxEventExcerptRunes)
		}
		return truncateRunes(rawWindow(f), maxEventExcerptRunes)
	}
	return cleanExcerpt(fields)
}

// cleanExcerpt is the sampled clean pass: the head of the first field that is
// not the system prompt, falling back to the first field when every field is
// one.
func cleanExcerpt(fields []FieldHit) string {
	for _, f := range fields {
		if f.Role == "system" {
			continue
		}
		return truncateRunes(f.Text, auditExcerptRunes)
	}
	if len(fields) == 0 {
		return ""
	}
	return truncateRunes(fields[0].Text, auditExcerptRunes)
}

// rawWindow is the original text around the first hit.
func rawWindow(f FieldHit) string {
	first := sortedHits(f.Hits)[0]
	return windowAround(f.Text, first.Offset, first.Offset+first.Length)
}

// maskedWindow is the masked text around the first hit. The window is measured
// on the masked text, so the marker itself is what the trailing context starts
// from.
//
// The right bound is clamped to the end of the last masked span when the field's
// hit list is at the engine's cap. capHits keeps the first maxHitsPerEval hits
// by offset while HitCount keeps the true number, so a hit past the cap is not
// in f.Hits and is therefore not masked; those hits all sit after the last
// masked span, so stopping there is what keeps one out of the excerpt. A field
// below the cap lost no hit, and its trailing context is safe to keep — clamping
// unconditionally would cut the context off every ordinary excerpt.
func maskedWindow(f FieldHit) string {
	masked, start, end, lastEnd := maskHits(f)
	left := runeBack(masked, start, auditExcerptWindowRunes)
	right := runeForward(masked, end, auditExcerptWindowRunes)
	if len(f.Hits) >= maxHitsPerEval && lastEnd < right {
		right = lastEnd
	}
	if right < left {
		right = left
	}
	return masked[left:right]
}

// maskHits replaces every hit span of one field with its marker and returns the
// masked text, the byte span of the first marker, and the byte offset just past
// the last marker.
//
// The spans are byte offsets, so the splice is done on bytes; each bound is
// snapped to a rune boundary first, because a user expression can match a
// partial rune and a cut there would leave invalid UTF-8.
func maskHits(f FieldHit) (masked string, firstStart, firstEnd, lastEnd int) {
	hits := sortedHits(f.Hits)
	var sb strings.Builder
	last := 0
	firstStart, firstEnd = -1, -1
	for _, h := range hits {
		start := snapDown(f.Text, h.Offset)
		end := snapUp(f.Text, h.Offset+h.Length)
		if end < start {
			end = start
		}
		if start < last {
			// A nested or overlapping span: the earlier marker already covers
			// its head, so only the tail past that marker is left to replace.
			if end <= last {
				continue
			}
			start = last
		}
		sb.WriteString(f.Text[last:start])
		marker := hitMarker(h)
		if firstStart < 0 {
			firstStart = sb.Len()
			firstEnd = firstStart + len(marker)
		}
		sb.WriteString(marker)
		lastEnd = sb.Len()
		last = end
	}
	sb.WriteString(f.Text[last:])
	if firstStart < 0 {
		// No span was replaced. A masking helper must never fall back to the
		// original text, so the marker is the answer even though this branch is
		// unreachable from maskedWindow, which only runs on a field with hits.
		return auditExcerptRedacted, 0, len(auditExcerptRedacted), len(auditExcerptRedacted)
	}
	return sb.String(), firstStart, firstEnd, lastEnd
}

// hitMarker is what a masked span is replaced with. The rule name is the most
// useful label; a hit without one falls back to its category, and a hit with
// neither to the bare marker.
func hitMarker(h MatchHit) string {
	switch {
	case h.RuleName != "":
		return "[已脱敏:" + h.RuleName + "]"
	case h.Category != "":
		return "[已脱敏:" + h.Category + "]"
	}
	return "[已脱敏]"
}

// sortedHits returns the hits ordered by offset, so the splice above walks the
// text once. The engine already orders them; a caller that merged several
// verdicts may not have.
func sortedHits(hits []MatchHit) []MatchHit {
	out := make([]MatchHit, len(hits))
	copy(out, hits)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Offset < out[j].Offset })
	return out
}

// windowAround returns the slice of text that starts auditExcerptWindowRunes
// runes before start and ends auditExcerptWindowRunes runes after end. Both
// bounds are clamped to the text and snapped to rune boundaries, so the result
// is always valid UTF-8.
func windowAround(text string, start, end int) string {
	return text[runeBack(text, start, auditExcerptWindowRunes):runeForward(text, end, auditExcerptWindowRunes)]
}

// runeBack returns the byte offset n runes before at, clamped to 0 and snapped
// down to a rune start.
func runeBack(text string, at, n int) int {
	at = snapDown(text, at)
	for i := 0; i < n && at > 0; i++ {
		at--
		for at > 0 && !utf8.RuneStart(text[at]) {
			at--
		}
	}
	return at
}

// runeForward returns the byte offset n runes after at, clamped to len(text) and
// snapped up to a rune start.
func runeForward(text string, at, n int) int {
	at = snapUp(text, at)
	for i := 0; i < n && at < len(text); i++ {
		at++
		for at < len(text) && !utf8.RuneStart(text[at]) {
			at++
		}
	}
	return at
}
