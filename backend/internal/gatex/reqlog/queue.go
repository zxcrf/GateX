package reqlog

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// tuning holds the fixed timings of the writer. Tests shorten them.
type tuning struct {
	httpTimeout     time.Duration // per Elasticsearch request
	maxRetries      int           // retries of a failed batch after the first attempt
	retryBackoff    time.Duration // first backoff, doubled per retry
	maxRetryAfter   time.Duration // cap of an honoured Retry-After
	circuitOpen     time.Duration // enqueue drops for this long after a failed batch
	templateRetry   time.Duration // first wait after a failed template PUT, doubled up to templateRetryMax
	templateRetryMx time.Duration
	finalFlush      time.Duration // bound of the flush done by Stop
	warnEvery       time.Duration // rate limit of the drop warnings
}

func defaultTuning() tuning {
	return tuning{
		httpTimeout:     10 * time.Second,
		maxRetries:      3,
		retryBackoff:    500 * time.Millisecond,
		maxRetryAfter:   10 * time.Second,
		circuitOpen:     30 * time.Second,
		templateRetry:   5 * time.Second,
		templateRetryMx: time.Minute,
		finalFlush:      3 * time.Second,
		warnEvery:       10 * time.Second,
	}
}

// Stats is a snapshot of the counters.
type Stats struct {
	Enqueued       uint64 // documents accepted by the queue
	DroppedFull    uint64 // documents dropped because the queue was full
	DroppedCircuit uint64 // documents not captured or dropped while Elasticsearch was unavailable (open circuit, missing template)
	DroppedBudget  uint64 // requests that lost their bodies, or their whole document, to an exhausted in-flight byte budget
	// DroppedGuard counts the subset of DroppedFull/DroppedCircuit documents that
	// carried a guard verdict. Those are the compliance rows: losing them is not
	// the same as losing an ordinary request log line, so they are counted apart.
	DroppedGuard  uint64
	Written       uint64 // documents acknowledged by Elasticsearch
	Rejected      uint64 // documents Elasticsearch refused (4xx item, 429/5xx item after its one retry, or a document sent alone answered 413/429: its stand-in without bodies counts in Written)
	FailedBatches uint64 // bulk requests given up on; their documents are lost

	InflightBytes int64 // body bytes currently held by requests and the queue
	Queued        int   // documents waiting in the queue
	CircuitOpen   bool

	// The response ids and statuses written to PostgreSQL (ResponseStore).
	ResponseIDsWritten uint64
	ResponseIDsDropped uint64
}

type counters struct {
	enqueued, droppedFull, droppedCircuit, droppedBudget atomic.Uint64
	droppedGuard                                         atomic.Uint64
	written, rejected, failedBatches                     atomic.Uint64
}

// Service captures gateway traffic (Tap) and ships it to Elasticsearch.
type Service struct {
	cfg Config
	tun tuning
	log *slog.Logger
	// sink receives the response id and status of every identified request
	// (nil: none are recorded). Set before the tap is installed.
	sink ResponseSink

	q        chan *document
	inflight atomic.Int64 // bytes reserved against cfg.InflightBudgetBytes
	encoded  atomic.Int64 // bytes of encoded documents in the writer's batch (encodeBudget)
	readHeld atomic.Int64 // bytes reserved against readBudget by reads in progress
	stats    counters
	// Bytes reserved against answerBudget by answers being written.
	answerHeld atomic.Int64

	circuitUntil atomic.Int64 // unix nanoseconds; enqueue drops before it
	// Unix nanoseconds of the last warning of each rate-limited kind.
	warnFull, warnRejected, warnOverload, warnEncode atomic.Int64

	client    *http.Client
	runCtx    context.Context // parent of every Elasticsearch request
	cancelRun context.CancelFunc

	started  atomic.Bool
	stopped  atomic.Bool
	stopCh   chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

// New validates cfg and builds a stopped service; call Start to run the
// writer. It fails when the feature is disabled or misconfigured.
func New(cfg Config, log *slog.Logger) (*Service, error) {
	if !cfg.Enabled {
		return nil, errors.New("reqlog: disabled")
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	client, err := newHTTPClient(cfg.ES)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: cfg, tun: defaultTuning(), log: log,
		q:      make(chan *document, cfg.QueueSize),
		client: client, runCtx: ctx, cancelRun: cancel,
		stopCh: make(chan struct{}), done: make(chan struct{}),
	}
	s.warnAtStartup()
	return s, nil
}

// Start runs the writer goroutine. It must be called at most once.
func (s *Service) Start() {
	if s.started.CompareAndSwap(false, true) {
		go s.run()
	}
}

// Stop ends capture, flushes what is queued (bounded by the final-flush
// timeout, about 3s) and waits for the writer, at most until ctx is done. It is
// safe to call more than once and on a nil service.
func (s *Service) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		s.stopped.Store(true)
		close(s.stopCh)
		// Whatever the writer is doing, every Elasticsearch request ends here.
		time.AfterFunc(s.tun.finalFlush, s.cancelRun)
	})
	if !s.started.Load() {
		s.cancelRun()
		return
	}
	select {
	case <-s.done:
		s.cancelRun()
		s.client.CloseIdleConnections()
	case <-ctx.Done():
		s.log.Warn("gatex reqlog: the writer did not stop in time")
	}
}

// Stats returns the counters.
func (s *Service) Stats() Stats {
	st := Stats{
		Enqueued:       s.stats.enqueued.Load(),
		DroppedFull:    s.stats.droppedFull.Load(),
		DroppedCircuit: s.stats.droppedCircuit.Load(),
		DroppedBudget:  s.stats.droppedBudget.Load(),
		DroppedGuard:   s.stats.droppedGuard.Load(),
		Written:        s.stats.written.Load(),
		Rejected:       s.stats.rejected.Load(),
		FailedBatches:  s.stats.failedBatches.Load(),
		InflightBytes:  s.inflight.Load(),
		Queued:         len(s.q),
		CircuitOpen:    s.circuitIsOpen(),
	}
	if rs, ok := s.sink.(interface{ Stats() ResponseStats }); ok {
		r := rs.Stats()
		st.ResponseIDsWritten, st.ResponseIDsDropped = r.Written, r.Dropped
	}
	return st
}

// reserve takes n bytes of the in-flight budget; false means it is exhausted.
func (s *Service) reserve(n int64) bool {
	if n <= 0 {
		return true
	}
	if s.inflight.Add(n) > s.cfg.InflightBudgetBytes {
		s.inflight.Add(-n)
		return false
	}
	return true
}

func (s *Service) release(n int64) {
	if n > 0 {
		s.inflight.Add(-n)
	}
}

// encodeBudget bounds the writer's encoded documents: one batch, which holds
// at most bulk_max_bytes of documents or one document sent alone (at most
// maxDocumentBytes). It is the writer's own, apart from the in-flight budget
// capture draws on, so a document already captured is not refused its bodies
// because the gateway captured more meanwhile. By the batch rule (add) it is
// never exhausted; the check guards that rule.
func (s *Service) encodeBudget() int64 { return int64(max(s.cfg.BulkMaxBytes, maxDocumentBytes)) }

// reserveEncoded takes n bytes of the encode budget; false means it is
// exhausted.
func (s *Service) reserveEncoded(n int64) bool {
	if s.encoded.Add(n) > s.encodeBudget() {
		s.encoded.Add(-n)
		return false
	}
	return true
}

func (s *Service) circuitIsOpen() bool {
	until := s.circuitUntil.Load()
	return until != 0 && time.Now().UnixNano() < until
}

func (s *Service) openCircuit(d time.Duration) {
	s.circuitUntil.Store(time.Now().Add(d).UnixNano())
}

// enqueue hands d to the writer without ever blocking. A document that is not
// accepted is dropped and counted.
func (s *Service) enqueue(d *document) {
	if s.stopped.Load() {
		s.discard(d)
		return
	}
	if s.circuitIsOpen() {
		s.stats.droppedCircuit.Add(1)
		s.countGuardDrop(d)
		s.discard(d)
		return
	}
	select {
	case s.q <- d:
		s.stats.enqueued.Add(1)
	default:
		n := s.stats.droppedFull.Add(1)
		s.countGuardDrop(d)
		s.discard(d)
		s.warnRateLimited(&s.warnFull, "gatex reqlog: queue full, dropping documents", "dropped_full", n)
	}
}

// countGuardDrop records that a document carrying a guard verdict was dropped.
// The compliance trail is the reason the guard writes to the request log at all,
// so its loss has to be visible as a number, not only as a warning line.
func (s *Service) countGuardDrop(d *document) {
	if d != nil && d.guard != nil {
		s.stats.droppedGuard.Add(1)
	}
}

// discard returns the budget held by d.
func (s *Service) discard(d *document) {
	s.release(d.cost)
	d.cost = 0
	d.reqBody, d.respBody, d.respTail = nil, nil, nil
}

// dropQueued empties the queue, counting the documents as circuit drops.
func (s *Service) dropQueued() {
	for {
		select {
		case d := <-s.q:
			s.stats.droppedCircuit.Add(1)
			s.countGuardDrop(d)
			s.discard(d)
		default:
			return
		}
	}
}

// warnRateLimited logs at most one warning per tuning.warnEvery for the kind
// of warning that owns last.
func (s *Service) warnRateLimited(last *atomic.Int64, msg string, args ...any) {
	now := time.Now().UnixNano()
	prev := last.Load()
	if prev != 0 && now-prev < int64(s.tun.warnEvery) {
		return
	}
	if last.CompareAndSwap(prev, now) {
		s.log.Warn(msg, args...)
	}
}

// warnAtStartup reports configuration that works but deserves attention.
func (s *Service) warnAtStartup() {
	if s.cfg.ES.TLSSkipVerify {
		s.log.Warn("gatex reqlog: es.tls_skip_verify is on: the Elasticsearch certificate is NOT verified; prompts and credentials can be intercepted")
	}
	if need := int64(s.cfg.MaxRequestBytes) + int64(s.cfg.MaxResponseBytes) + tailBytes; s.cfg.InflightBudgetBytes < need {
		s.log.Warn("gatex reqlog: inflight_budget_bytes is smaller than one full request (max_request_bytes + max_response_bytes): large bodies will be omitted",
			"inflight_budget_bytes", s.cfg.InflightBudgetBytes, "one_request_bytes", need)
	}
	if !s.cfg.ES.ManageTemplate {
		s.log.Warn("gatex reqlog: es.manage_template is off: the index template is not installed by GateX; make sure the mapping of the index pattern does not index bodies",
			"pattern", s.indexWildcard())
	}
	if s.cfg.legacyPrefix {
		s.log.Warn("gatex reqlog: index_prefix is no longer used: documents go to the monthly indices of index_pattern, and the old daily indices are not read; delete them when they are no longer needed",
			"index_pattern", s.cfg.IndexPattern)
	}
}
