package reqlog

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// The call lists (调用明细) show, per usage row, the response id, the HTTP
// status the gateway answered with and whether the client left before the
// answer was over (客户端中断). None of them is in usage_logs, and the bodies
// in Elasticsearch cannot be filtered with the list, so the gateway tap hands
// them to a ResponseStore, which batches them into gatex_response_ids
// (migrations gatex_0016_response_ids.sql, gatex_0033_response_client_aborted.sql),
// keyed like usage_logs.request_id ("client:" + the client request id). The
// lists LEFT JOIN that table.
//
// What holds:
//   - It is written whenever GateX has its database, with or without the
//     request log: the request log's tap (Service.Tap) records the rows while
//     it runs, whatever happens to the document (an open circuit, an exhausted
//     budget, a denied route (status only) or capture_errors off still record
//     the row); otherwise the bodiless ResponseTap does.
//   - The status is the one written to the client (gin's ResponseWriter), so it
//     is known, never guessed; the response id is NULL when the answer carried
//     none (errors, non-JSON answers, compressed answers).
//   - client_aborted is the request log document's client_aborted
//     (clientLeft): the request context was cancelled or a write to the client
//     failed. A stream the client left is still read to its end for the usage,
//     so the usage row of such a call is the one billed; this says the client
//     did not get all of it. NULL on rows written before the column existed.
//   - Nothing may block the gateway: the queue is bounded and a full queue or a
//     failed batch drops rows, counted.
//   - Rows older than the oldest usage_logs row (minus a day) are deleted, so
//     the table follows whatever retention usage_logs has.

// ResponseRecord is what the gateway answered one request with.
type ResponseRecord struct {
	// RequestID is the usage_logs.request_id form: "client:" + the client
	// request id.
	RequestID  string
	APIKeyID   int64
	ResponseID string // empty when the answer carried none
	StatusCode int    // 0 when no status was answered (stored as NULL)
	// ClientAborted: the client left before the request was over (clientLeft).
	ClientAborted bool
	At            time.Time
	// Task is the task label of the request (tasktag); the zero Label is
	// stored as NULLs.
	Task tasktag.Label
	// App is what the request's headers declared of its application
	// (tasktag.ReadAttribution); empty fields are stored as NULLs.
	App tasktag.Attribution
	// Auto is the auto router's attribution (empty for non-auto requests).
	Auto AutoDecision
}

// AutoDecision is the auto router attribution of a request (gatex_response_ids
// auto_* columns). Empty fields are stored as NULLs; it never carries a prompt.
type AutoDecision struct {
	Profile        string
	Tier           string
	Reason         string
	Shadow         bool
	ShadowKnown    bool
	SuggestedModel string
	DegradedReason string
}

// auto reports whether the request was routed by the auto router: a recorded
// decision (ShadowKnown) or any attribution field set. Only then is
// auto_shadow written, so a non-auto row keeps NULL there (gatex_0042).
func (a AutoDecision) auto() bool {
	return a.ShadowKnown || a.Profile != "" || a.Tier != "" || a.Reason != "" ||
		a.SuggestedModel != "" || a.DegradedReason != ""
}

// ResponseSink receives the records; Record must never block.
type ResponseSink interface {
	Record(ResponseRecord)
}

// ResponseStats are the counters of a ResponseStore.
type ResponseStats struct {
	Written uint64 // rows sent to PostgreSQL (duplicates included)
	Dropped uint64 // rows lost to a full queue or a failed batch
}

// ResponseStore batches records into gatex_response_ids.
type ResponseStore struct {
	db  *sql.DB
	log *slog.Logger

	q                chan ResponseRecord
	written, dropped atomic.Uint64
	warnLast         atomic.Int64

	flushEvery, timeout time.Duration
	batch, pruneBatch   int
	// The cleanup's schedule (pruneLoop): the first round, the gap after a
	// round that caught up, the gap after one that ran out of time or failed,
	// and how long one round may run.
	pruneFirst, pruneEvery, pruneBehind, pruneRound time.Duration

	started   atomic.Bool
	stopCh    chan struct{}
	stopCtx   context.Context // cancelled at Stop: ends a running DELETE
	cancel    context.CancelFunc
	done      chan struct{} // the writer has returned
	pruneDone chan struct{} // the cleanup has returned
	stopOnce  sync.Once
}

// Default sizes of a ResponseStore.
//
// Cleanup capacity: a round deletes batches of responsePruneBatch rows (the
// oldest first, by idx_gatex_response_ids_created_at) for at most
// responsePruneRound; a round that ran out of time or failed (a batch over
// its 5 s timeout) is followed by another after responsePruneBehind, one that
// caught up by the next after
// responsePruneEvery. Measured (TestMeasureResponseIDFilter, 405K rows, local
// PostgreSQL): about 50 ms a batch, 95-110K rows a second, so a round clears
// about ten million rows and a backlog shrinks by millions a minute; the table
// only grows for good above tens of thousands of calls a second sustained.
const (
	responseQueueSize   = 8192
	responseBatchSize   = 500
	responseFlushEvery  = 500 * time.Millisecond
	responseTimeout     = 5 * time.Second
	responsePruneBatch  = 5000
	responsePruneFirst  = time.Minute
	responsePruneEvery  = 6 * time.Hour
	responsePruneBehind = time.Minute
	responsePruneRound  = 2 * time.Minute
)

// NewResponseStore builds a stopped store; call Start.
func NewResponseStore(db *sql.DB, log *slog.Logger) *ResponseStore {
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ResponseStore{db: db, log: log, q: make(chan ResponseRecord, responseQueueSize),
		flushEvery: responseFlushEvery, timeout: responseTimeout, batch: responseBatchSize, pruneBatch: responsePruneBatch,
		pruneFirst: responsePruneFirst, pruneEvery: responsePruneEvery, pruneBehind: responsePruneBehind, pruneRound: responsePruneRound,
		stopCh: make(chan struct{}), stopCtx: ctx, cancel: cancel, done: make(chan struct{}), pruneDone: make(chan struct{})}
}

// Record queues r without blocking; a full queue drops it.
func (s *ResponseStore) Record(r ResponseRecord) {
	if s == nil || r.RequestID == "" {
		return
	}
	select {
	case s.q <- r:
	default:
		n := s.dropped.Add(1)
		s.warn("gatex reqlog: response id queue full, dropping rows", "dropped", n)
	}
}

// Stats returns the counters.
func (s *ResponseStore) Stats() ResponseStats {
	if s == nil {
		return ResponseStats{}
	}
	return ResponseStats{Written: s.written.Load(), Dropped: s.dropped.Load()}
}

// Start runs the writer and the cleanup, each in its own goroutine (a slow
// cleanup never holds up the writes). It must be called at most once.
func (s *ResponseStore) Start() {
	if s.started.CompareAndSwap(false, true) {
		go s.run()
		go s.pruneLoop()
	}
}

// Stop writes what is queued (bounded by the store's timeout), ends a running
// cleanup and waits for both, at most until ctx is done. Safe on nil and more
// than once.
func (s *ResponseStore) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
		s.cancel()
	})
	if !s.started.Load() {
		return
	}
	for _, ch := range []chan struct{}{s.done, s.pruneDone} {
		select {
		case <-ch:
		case <-ctx.Done():
			s.log.Warn("gatex reqlog: the response id writer did not stop in time")
			return
		}
	}
}

func (s *ResponseStore) run() {
	defer close(s.done)
	tick := time.NewTicker(s.flushEvery)
	defer tick.Stop()
	buf := make([]ResponseRecord, 0, s.batch)
	for {
		select {
		case <-s.stopCh:
			s.drain(buf)
			return
		case r := <-s.q:
			buf = append(buf, r)
			if len(buf) >= s.batch {
				s.flush(buf)
				buf = buf[:0]
			}
		case <-tick.C:
			s.flush(buf)
			buf = buf[:0]
		}
	}
}

// pruneLoop runs the cleanup rounds until Stop.
func (s *ResponseStore) pruneLoop() {
	defer close(s.pruneDone)
	wait := s.pruneFirst
	for {
		t := time.NewTimer(wait)
		select {
		case <-s.stopCh:
			t.Stop()
			return
		case <-t.C:
		}
		_, caughtUp, err := s.prune(s.stopCtx)
		switch {
		case s.stopCtx.Err() != nil:
			return
		case err != nil:
			// Maybe behind, maybe not: try again soon rather than in six hours.
			s.warn("gatex reqlog: pruning response ids failed", "error", err)
			wait = s.pruneBehind
		case !caughtUp:
			wait = s.pruneBehind
		default:
			wait = s.pruneEvery
		}
	}
}

// drain writes what is queued at Stop, for at most the store's timeout.
func (s *ResponseStore) drain(buf []ResponseRecord) {
	deadline := time.Now().Add(s.timeout)
	for time.Now().Before(deadline) {
		select {
		case r := <-s.q:
			buf = append(buf, r)
			if len(buf) >= s.batch {
				s.flush(buf)
				buf = buf[:0]
			}
		default:
			s.flush(buf)
			return
		}
	}
	s.flush(buf)
}

// insertResponses writes a batch; a request id seen before keeps its row.
// The task label (gatex_0035) is NULL when the request was not labelled, the
// declared application (gatex_0037) when none was declared, and the auto
// router attribution (gatex_0042) on a call the router did not route (there
// auto_shadow is NULL too: the pointer slice carries no value).
const insertResponses = `INSERT INTO gatex_response_ids (request_id, api_key_id, response_id, status_code, client_aborted, created_at,
  task_macro, task_tag, task_source, task_version, app_title, app_referer,
  auto_profile, auto_tier, auto_reason, auto_shadow, auto_suggested_model, auto_degraded_reason)
SELECT r.request_id, r.api_key_id, NULLIF(r.response_id, ''), NULLIF(r.status_code, 0), r.client_aborted, r.created_at,
  NULLIF(r.task_macro, ''), NULLIF(r.task_tag, ''), NULLIF(r.task_source, ''), NULLIF(r.task_version, 0)::smallint,
  NULLIF(r.app_title, ''), NULLIF(r.app_referer, ''),
  NULLIF(r.auto_profile, ''), NULLIF(r.auto_tier, ''), NULLIF(r.auto_reason, ''), r.auto_shadow,
  NULLIF(r.auto_suggested_model, ''), NULLIF(r.auto_degraded_reason, '')
FROM unnest($1::text[], $2::bigint[], $3::text[], $4::int[], $5::bool[], $6::timestamptz[], $7::text[], $8::text[], $9::text[], $10::int[],
  $11::text[], $12::text[], $13::text[], $14::text[], $15::text[], $16::bool[], $17::text[], $18::text[])
  AS r(request_id, api_key_id, response_id, status_code, client_aborted, created_at, task_macro, task_tag, task_source, task_version,
    app_title, app_referer, auto_profile, auto_tier, auto_reason, auto_shadow, auto_suggested_model, auto_degraded_reason)
ON CONFLICT (request_id) DO NOTHING`

func (s *ResponseStore) flush(rows []ResponseRecord) {
	if len(rows) == 0 {
		return
	}
	ids, keys, resp := make([]string, len(rows)), make([]int64, len(rows)), make([]string, len(rows))
	status, aborted, at := make([]int64, len(rows)), make([]bool, len(rows)), make([]time.Time, len(rows))
	macro, tag, source, version := make([]string, len(rows)), make([]string, len(rows)), make([]string, len(rows)), make([]int64, len(rows))
	title, referer := make([]string, len(rows)), make([]string, len(rows))
	autoProfile, autoTier, autoReason := make([]string, len(rows)), make([]string, len(rows)), make([]string, len(rows))
	autoSuggested, autoDegraded := make([]string, len(rows)), make([]string, len(rows))
	autoShadow := make([]*bool, len(rows))
	for i, r := range rows {
		title[i], referer[i] = r.App.Title, r.App.Referer
		autoProfile[i] = truncateUTF8(r.Auto.Profile, 64)
		autoTier[i] = truncateUTF8(r.Auto.Tier, 16)
		autoReason[i] = truncateUTF8(r.Auto.Reason, 200)
		autoSuggested[i] = truncateUTF8(r.Auto.SuggestedModel, 200)
		autoDegraded[i] = truncateUTF8(r.Auto.DegradedReason, 200)
		if r.Auto.auto() {
			shadow := r.Auto.Shadow
			autoShadow[i] = &shadow
		}
		ids[i], keys[i], resp[i], status[i], aborted[i], at[i] = r.RequestID, r.APIKeyID, r.ResponseID, int64(r.StatusCode), r.ClientAborted, r.At.UTC()
		if r.Task.Macro != "" {
			macro[i], tag[i], source[i], version[i] = r.Task.Macro, r.Task.Tag(), r.Task.Source, tasktag.Version
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, insertResponses, pq.Array(ids), pq.Array(keys), pq.Array(resp), pq.Array(status), pq.Array(aborted), pq.Array(timeStrings(at)),
		pq.Array(macro), pq.Array(tag), pq.Array(source), pq.Array(version), pq.Array(title), pq.Array(referer),
		pq.Array(autoProfile), pq.Array(autoTier), pq.Array(autoReason), pq.Array(autoShadow),
		pq.Array(autoSuggested), pq.Array(autoDegraded)); err != nil {
		n := s.dropped.Add(uint64(len(rows)))
		s.warn("gatex reqlog: writing response ids failed; rows dropped", "rows", len(rows), "dropped", n, "error", err)
		return
	}
	s.written.Add(uint64(len(rows)))
}

// timeStrings renders instants for a timestamptz[] parameter.
func timeStrings(at []time.Time) []string {
	out := make([]string, len(at))
	for i, t := range at {
		out[i] = t.Format(time.RFC3339Nano)
	}
	return out
}

// pruneResponses deletes one batch of rows older than the oldest usage row
// (minus a day): rows of usage rows that retention already removed.
const pruneResponses = `DELETE FROM gatex_response_ids
WHERE request_id IN (
  SELECT request_id FROM gatex_response_ids
  WHERE created_at < (SELECT MIN(created_at) FROM usage_logs) - INTERVAL '1 day'
  ORDER BY created_at
  LIMIT $1)`

// pruneSamples deletes one batch of classified samples (gatex_task_samples)
// older than the oldest usage row (minus a day).
const pruneSamples = `DELETE FROM gatex_task_samples
WHERE request_id IN (
  SELECT request_id FROM gatex_task_samples
  WHERE created_at < (SELECT MIN(created_at) FROM usage_logs) - INTERVAL '1 day'
  ORDER BY created_at
  LIMIT $1)`

// Prune runs one round of the cleanup: the rows older than the oldest
// usage_logs row (minus a day), in batches, for at most the round's time. It
// returns how many rows it deleted.
func (s *ResponseStore) Prune(ctx context.Context) (int64, error) {
	n, _, err := s.prune(ctx)
	return n, err
}

// prune is one round: at least one batch, then more while the round's time
// lasts. caughtUp is false when it stopped with rows left.
func (s *ResponseStore) prune(ctx context.Context) (total int64, caughtUp bool, err error) {
	until := time.Now().Add(s.pruneRound)
	for {
		select {
		case <-s.stopCh:
			return total, false, nil
		case <-ctx.Done():
			return total, false, ctx.Err()
		default:
		}
		bctx, cancel := context.WithTimeout(ctx, s.timeout)
		res, err := s.db.ExecContext(bctx, pruneResponses, s.pruneBatch)
		cancel()
		if err != nil {
			return total, false, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(s.pruneBatch) {
			// The classified samples (gatex_task_samples) follow the same
			// retention; they are few (a capped share of the calls).
			bctx, cancel := context.WithTimeout(ctx, s.timeout)
			res, err := s.db.ExecContext(bctx, pruneSamples, s.pruneBatch)
			cancel()
			if err != nil {
				return total, false, err
			}
			m, _ := res.RowsAffected()
			return total + m, m < int64(s.pruneBatch), nil
		}
		if !time.Now().Before(until) {
			return total, false, nil
		}
	}
}

// warn logs at most one warning per 10 seconds.
func (s *ResponseStore) warn(msg string, args ...any) {
	now := time.Now().UnixNano()
	prev := s.warnLast.Load()
	if prev != 0 && now-prev < int64(10*time.Second) {
		return
	}
	if s.warnLast.CompareAndSwap(prev, now) {
		s.log.Warn(msg, args...)
	}
}

// truncateUTF8 cuts s to at most maxBytes without splitting a UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
