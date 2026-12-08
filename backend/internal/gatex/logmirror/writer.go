package logmirror

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// AIStack's repository/es_body_log_mirror.go: documents are written with
// _bulk directly (no client library, no version negotiation; ES 6/7/8 and
// OpenSearch), batch by batch, failing over between the URLs.

const (
	// maxBatchBytes flushes a batch early; a single larger document is sent
	// alone.
	maxBatchBytes = 8 << 20
	// maxESAnswerBytes bounds what is read of an Elasticsearch answer.
	maxESAnswerBytes = 4 << 20
	// warnEvery is the shortest gap between two warnings of one kind.
	warnEvery = time.Minute
)

// writerSettings is the effective configuration of one writer.
type writerSettings struct {
	urls              []string
	indexPrefix       string
	loc               *time.Location
	routeNameTemplate string
	rawCredentials    bool
	// authorization is the Authorization header of every write
	// (Config.authorization; "" for none).
	authorization string
	insecure      bool
	queueSize     int
	batchSize     int
	flushInterval time.Duration
	timeout       time.Duration
}

// queued is one captured request waiting for the writer; cost is the in-flight
// budget its bodies and metadata hold until it is encoded.
type queued struct {
	entry *Entry
	cost  int64
}

// counters are the drops and failures of this process. The writers of
// successive configurations share the Mirror's, so a retired writer's counts
// stay in the status.
type counters struct {
	dropped  atomic.Int64
	failures atomic.Int64
}

// esWriter writes the documents of one effective configuration. A settings
// change replaces it (Mirror.apply) and drains the old one in the background.
type esWriter struct {
	cfg     writerSettings
	client  *http.Client
	queue   chan queued
	release func(int64)
	log     *slog.Logger
	stats   *counters

	submitMu sync.RWMutex
	stopped  atomic.Bool
	stopOnce sync.Once
	wg       sync.WaitGroup
	next     atomic.Uint64
	// ctx is cancelled when a bounded stop runs out of time: it ends the bulk
	// request in flight; the entries left are dropped and counted.
	ctx     context.Context
	cancel  context.CancelFunc
	aborted atomic.Bool

	lastDropWarn   atomic.Int64
	lastFailWarn   atomic.Int64
	lastEncodeWarn atomic.Int64
}

func newESWriter(cfg writerSettings, release func(int64), stats *counters, log *slog.Logger) (*esWriter, error) {
	cfg.urls = NormalizeURLs(cfg.urls)
	if len(cfg.urls) == 0 {
		return nil, errors.New("logmirror: no url")
	}
	if release == nil {
		release = func(int64) {}
	}
	if stats == nil {
		stats = &counters{}
	}
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &esWriter{
		cfg:     cfg,
		client:  newHTTPClient(cfg.insecure, cfg.timeout),
		queue:   make(chan queued, cfg.queueSize),
		release: release,
		log:     log,
		stats:   stats,
		ctx:     ctx,
		cancel:  cancel,
	}
	w.wg.Add(1)
	go w.run()
	return w, nil
}

// newHTTPClient never uses a proxy (the customer's Elasticsearch is internal;
// HTTP(S)_PROXY must not carry bodies and credentials away) and never follows
// a redirect (the body and the credentials must not go to another host).
func newHTTPClient(insecure bool, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     90 * time.Second,
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // explicit deployment setting
		},
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// submit queues q without ever blocking; a refused entry is dropped, counted
// and its budget returned.
func (w *esWriter) submit(q queued) {
	if !Eligible(q.entry) {
		w.release(q.cost)
		return
	}
	w.submitMu.RLock()
	defer w.submitMu.RUnlock()
	if w.stopped.Load() {
		w.release(q.cost)
		w.stats.dropped.Add(1)
		return
	}
	select {
	case w.queue <- q:
	default:
		w.release(q.cost)
		n := w.stats.dropped.Add(1)
		w.warn(&w.lastDropWarn, "gatex log mirror: queue full, dropping documents", "dropped_total", n)
	}
}

// stopWithin stops accepting and writes what is queued. With a positive
// deadline, when it runs out the bulk request in flight is cancelled and the
// rest is dropped and counted.
func (w *esWriter) stopWithin(deadline time.Duration) {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		w.submitMu.Lock()
		w.stopped.Store(true)
		close(w.queue)
		w.submitMu.Unlock()
		if deadline <= 0 {
			w.wg.Wait()
			w.cancel()
			w.client.CloseIdleConnections()
			return
		}
		done := make(chan struct{})
		go func() {
			w.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(deadline):
			w.aborted.Store(true)
			w.cancel()
			<-done
		}
		w.cancel()
		w.client.CloseIdleConnections()
	})
}

func (w *esWriter) run() {
	defer w.wg.Done()
	ticker := time.NewTicker(w.cfg.flushInterval)
	defer ticker.Stop()
	var buf bytes.Buffer
	count := 0
	flush := func() {
		if count == 0 {
			return
		}
		if w.aborted.Load() {
			w.stats.dropped.Add(int64(count))
		} else if failed, err := w.bulk(buf.Bytes(), count); err != nil || failed > 0 {
			n := w.stats.failures.Add(int64(failed))
			w.warn(&w.lastFailWarn, "gatex log mirror: bulk write failed", "error", errText(err), "failed", failed, "failures_total", n)
		}
		buf.Reset()
		if buf.Cap() > 2*maxBatchBytes {
			// One large document must not keep its buffer.
			buf = bytes.Buffer{}
		}
		count = 0
	}
	for {
		select {
		case q, ok := <-w.queue:
			if !ok {
				flush()
				return
			}
			if w.aborted.Load() {
				w.release(q.cost)
				w.stats.dropped.Add(1)
				continue
			}
			// The scans of the bodies run here, off the request path.
			q.entry.derive()
			err := w.appendEntry(&buf, q.entry)
			w.release(q.cost)
			if err != nil {
				w.stats.failures.Add(1)
				w.warn(&w.lastEncodeWarn, "gatex log mirror: encode failed", "error", errText(err))
				continue
			}
			count++
			if count >= w.cfg.batchSize || buf.Len() >= maxBatchBytes {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

type bulkAction struct {
	Index bulkMeta `json:"index"`
}

type bulkMeta struct {
	Index string `json:"_index"`
	ID    string `json:"_id"`
}

func (w *esWriter) appendEntry(buf *bytes.Buffer, entry *Entry) error {
	index, id, doc := BuildDocument(entry, w.cfg.indexPrefix, w.cfg.loc, w.cfg.rawCredentials, w.cfg.routeNameTemplate)
	source, err := MarshalDocument(doc)
	if err != nil {
		return err
	}
	action, err := json.Marshal(bulkAction{Index: bulkMeta{Index: index, ID: id}})
	if err != nil {
		return err
	}
	_, _ = buf.Write(action)
	_ = buf.WriteByte('\n')
	_, _ = buf.Write(source)
	_ = buf.WriteByte('\n')
	return nil
}

// bulk tries the URLs in turn: a network error, 429 or 5xx moves on to the
// next one; item errors are counted, not retried. It returns how many of the
// docs documents were not written.
func (w *esWriter) bulk(payload []byte, docs int) (int, error) {
	var lastErr error
	for attempt := 0; attempt < len(w.cfg.urls); attempt++ {
		base := w.cfg.urls[int(w.next.Add(1)-1)%len(w.cfg.urls)]
		failed, retry, err := w.bulkOnce(base, payload, docs)
		if err == nil {
			return failed, nil
		}
		lastErr = err
		if !retry || w.aborted.Load() {
			return docs, err
		}
	}
	return docs, lastErr
}

// esError is a failed bulk request, described without the answer's body (it
// may echo document content).
type esError struct {
	status int
	cause  string
}

func (e *esError) Error() string {
	if e.status > 0 {
		return fmt.Sprintf("elasticsearch answered %d", e.status)
	}
	return "elasticsearch unreachable: " + e.cause
}

func (w *esWriter) bulkOnce(base string, payload []byte, docs int) (failed int, retry bool, err error) {
	ctx, cancel := context.WithTimeout(w.ctx, w.cfg.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/_bulk?filter_path=errors,items.*.status,items.*.error.type", bytes.NewReader(payload))
	if err != nil {
		return docs, false, &esError{cause: "invalid request"}
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	w.authorize(req)
	resp, err := w.client.Do(req)
	if err != nil {
		return docs, true, &esError{cause: netCause(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxESAnswerBytes))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return docs, true, &esError{status: resp.StatusCode}
	}
	if resp.StatusCode >= 300 {
		return docs, false, &esError{status: resp.StatusCode}
	}
	return countItemFailures(body), false, nil
}

func (w *esWriter) authorize(req *http.Request) {
	if w.cfg.authorization != "" {
		req.Header.Set("Authorization", w.cfg.authorization)
	}
}

// countItemFailures counts the items of a bulk answer that were not written.
func countItemFailures(body []byte) int {
	var parsed struct {
		Errors bool `json:"errors"`
		Items  []map[string]struct {
			Status int `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || !parsed.Errors {
		return 0
	}
	failed := 0
	for _, item := range parsed.Items {
		for _, result := range item {
			if result.Status >= 300 {
				failed++
			}
		}
	}
	return failed
}

// netCause names a transport failure without its text (which carries the URL).
func netCause(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	default:
		return "connection failed"
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// warn logs at most one warning per warnEvery for the kind that owns last.
func (w *esWriter) warn(last *atomic.Int64, msg string, args ...any) {
	now := time.Now().UnixNano()
	prev := last.Load()
	if prev != 0 && now-prev < int64(warnEvery) {
		return
	}
	if last.CompareAndSwap(prev, now) {
		w.log.Warn(msg, args...)
	}
}
