package reqlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrNotRecorded: Elasticsearch answered and holds no document for the id
	// (dropped, not written or not searchable yet, or deleted by retention).
	ErrNotRecorded = errors.New("reqlog: no document recorded for this request")
	// ErrUnavailable: Elasticsearch could not be asked (down, timeout, refused
	// credentials, unreadable or partial answer).
	ErrUnavailable = errors.New("reqlog: Elasticsearch is unavailable")
	// ErrBusy: the reads in progress hold the read budget (readBudget); try
	// again shortly.
	ErrBusy = errors.New("reqlog: too many large reads in progress")
)

// fetchEnvelopeBytes is what an answer may hold beyond the document itself.
const fetchEnvelopeBytes = 1 << 20

// fetchLimit is the largest answer Fetch accepts: one document with full bodies
// (JSON escaping can cost up to six bytes per byte) plus the envelope, and
// never more than the largest document the writer sends (maxDocumentBytes).
func (s *Service) fetchLimit() int64 {
	doc := int64(s.cfg.MaxRequestBytes) + int64(s.cfg.MaxResponseBytes) + tailBytes
	return min(6*doc, int64(maxDocumentBytes)) + fetchEnvelopeBytes
}

// Reads are bounded in memory by a byte budget of their own. A read is charged
// readCostFactor times its answer, as the answer arrives: the answer itself
// (with the slack of a growing buffer), the decoded document, and the read
// endpoint's encoding of it. The charge is held until Document.Release.
const (
	readCostFactor = 3
	// readChunkMin and readChunkMax bound how much more is charged each time an
	// answer of unknown length grows: a quarter of what arrived so far.
	readChunkMin = 64 << 10
	readChunkMax = 4 << 20
)

// readBudget is room for the largest possible read at once, or for many
// ordinary ones; a read that does not fit is ErrBusy.
func (s *Service) readBudget() int64 { return readCostFactor * s.fetchLimit() }

// reserveRead takes n bytes of the read budget; false means it is exhausted.
func (s *Service) reserveRead(n int64) bool {
	if n <= 0 {
		return true
	}
	if s.readHeld.Add(n) > s.readBudget() {
		s.readHeld.Add(-n)
		return false
	}
	return true
}

// readHold is what one fetched document holds of the read budget.
type readHold struct {
	s    *Service
	n    int64
	once sync.Once
}

func (h *readHold) release() {
	h.once.Do(func() { h.s.readHeld.Add(-h.n) })
}

// answerBudget bounds the answers of reads being written to their clients.
// Once encoded, a read's answer is written without the read budget (a slow
// reader must not hold what other reads need), against this budget instead,
// as large as the read budget: three of the largest answers, many ordinary ones.
func (s *Service) answerBudget() int64 { return s.readBudget() }

// HoldAnswer trades what reading d holds of the read budget for n bytes of the
// answer budget: the read endpoint calls it once d is encoded into an answer of
// n bytes, and calls release once the answer is written or abandoned (safe more
// than once). False means the answer budget is exhausted: nothing is held, and
// the read budget is given back all the same. A document that was not fetched
// holds nothing.
func (d *Document) HoldAnswer(n int) (release func(), ok bool) {
	if d == nil || d.hold == nil {
		return func() {}, true
	}
	s := d.hold.s
	d.Release()
	if s.answerHeld.Add(int64(n)) > s.answerBudget() {
		s.answerHeld.Add(-int64(n))
		return func() {}, false
	}
	var once sync.Once
	return func() { once.Do(func() { s.answerHeld.Add(-int64(n)) }) }, true
}

// Release hands back what reading the document holds of the read budget. The
// read endpoint trades it for the answer budget once its answer is encoded
// (HoldAnswer); it is safe on nil, on a document that was not fetched, and more
// than once.
func (d *Document) Release() {
	if d != nil && d.hold != nil {
		d.hold.release()
	}
}

// readAnswer reads an answer of at most limit bytes, charging it to the read
// budget as it arrives (exactly, when its length is announced). held is what
// it charged; the caller hands it back. arrived(n) is told how much the answer
// is about to hold, before it is read, so the deadline can grow with it.
func (s *Service) readAnswer(body io.Reader, contentLength, limit int64, arrived func(n int64)) (raw []byte, held int64, err error) {
	charge := func(total int64) error {
		// The byte past the limit is read only to see the answer is too large.
		if need := readCostFactor*min(total, limit) - held; need > 0 {
			if !s.reserveRead(need) {
				return ErrBusy
			}
			held += need
		}
		return nil
	}
	if contentLength > limit {
		return nil, 0, errAnswerTooLarge
	}
	if contentLength >= 0 {
		if err := charge(contentLength); err != nil {
			return nil, held, err
		}
		arrived(contentLength)
		raw = make([]byte, contentLength)
		_, err := io.ReadFull(body, raw)
		return raw, held, err
	}
	var buf bytes.Buffer
	for {
		have := int64(buf.Len())
		next := min(have+min(max(have/4, readChunkMin), readChunkMax), limit+1)
		if err := charge(next); err != nil {
			return nil, held, err
		}
		arrived(next)
		_, err := io.CopyN(&buf, body, next-have)
		switch {
		case int64(buf.Len()) > limit:
			return nil, held, errAnswerTooLarge
		case errors.Is(err, io.EOF):
			return buf.Bytes(), held, nil
		case err != nil:
			return nil, held, err
		}
	}
}

// errAnswerTooLarge: the answer is larger than fetchLimit.
var errAnswerTooLarge = errors.New("answer too large")

// plausibleDocumentID: a client request id is normally a UUID the gateway
// generated (middleware.ClientRequestID). An id with a prefix (the forced usage
// ids hold a ':'), blanks or control characters, or of unusual length is not
// one.
func plausibleDocumentID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if ch := id[i]; ch <= ' ' || ch == ':' || ch == 0x7f {
			return false
		}
	}
	return true
}

// plausibleRequestID: request_id is the correlation id the gateway answered
// with (X-Request-Id), any non-empty text of bounded length. Unlike a client
// request id it may hold a ':' or a blank.
func plausibleRequestID(id string) bool {
	if id == "" || len(id) > maxModelBytes {
		return false
	}
	for i := 0; i < len(id); i++ {
		if ch := id[i]; ch < ' ' || ch == 0x7f {
			return false
		}
	}
	return true
}

// fetchIndices are the monthly indices a document recorded around at can be
// in: its month, and the neighbouring one when at is within a day of the month
// boundary (the row's time and the document's @timestamp are taken a moment
// apart); of the current pattern, then of the legacy ones (a call recorded
// before the index was renamed).
func (s *Service) fetchIndices(at time.Time) []string {
	at = at.UTC()
	months := []string{at.Format(indexMonthLayout)}
	for _, t := range []time.Time{at.AddDate(0, 0, -1), at.AddDate(0, 0, 1)} {
		if m := t.Format(indexMonthLayout); !slices.Contains(months, m) {
			months = append(months, m)
		}
	}
	prefixes := s.cfg.readPrefixes()
	out := make([]string, 0, len(prefixes)*len(months))
	for _, p := range prefixes {
		for _, m := range months {
			out = append(out, p+m)
		}
	}
	return out
}

// newestFirst is the sort of a lookup: the newest document wins.
func newestFirst() []any {
	return []any{
		map[string]any{"@timestamp": map[string]any{"order": "desc", "missing": "_last", "unmapped_type": "date"}},
		map[string]any{"created_at": map[string]any{"order": "desc", "missing": "_last", "unmapped_type": "date"}},
	}
}

// bodyLogQuery is AIStack's lookup of a body-log document (esBodyLogQuery in
// AIStack's sub2api module): the id in any of the id fields, newest first.
func bodyLogQuery(id string) map[string]any {
	should := make([]any, 0, 8)
	for _, field := range []string{"client_request_id", "request_id", "uuid", "uId"} {
		should = append(should,
			map[string]any{"term": map[string]any{field: id}},
			map[string]any{"term": map[string]any{field + ".keyword": id}},
		)
	}
	return map[string]any{
		"size": 1,
		"query": map[string]any{"bool": map[string]any{
			"should": should, "minimum_should_match": 1,
		}},
		"sort": newestFirst(),
	}
}

// requestIDQuery is the exact lookup of a document by its server request id:
// request_id is a keyword, so one term, nothing analyzed.
func requestIDQuery(requestID string) map[string]any {
	return map[string]any{
		"size":  1,
		"query": map[string]any{"term": map[string]any{"request_id": requestID}},
		"sort":  newestFirst(),
	}
}

// searchResponse decodes the hit straight into a Document (no copy of its raw
// JSON in between).
type searchResponse struct {
	Shards *struct {
		Failed int `json:"failed"`
	} `json:"_shards"`
	Hits struct {
		Hits []struct {
			Source *Document `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
}

// searchOne runs query against the monthly indices of at and returns the newest
// hit, or ErrNotRecorded when there is none. shardsFailed reports that part of
// the data could not be searched, so "not recorded" would be a guess. The
// returned document holds its part of the read budget until Release; whether it
// is the document the caller asked for is the caller's to decide.
//
// The request is bounded by ctx and by Config.ReadTimeout plus the time the
// answer takes at bulkBytesPerSecond (the deadline grows as it arrives, like the
// writer's), uses the writer's client (same credentials, TLS and proxy rule, no
// redirects) and reads a bounded answer. Errors never carry bodies or
// credentials.
func (s *Service) searchOne(ctx context.Context, query map[string]any, at time.Time) (*Document, bool, error) {
	body, err := json.Marshal(query)
	if err != nil {
		return nil, false, fmt.Errorf("%w: building the request failed", ErrUnavailable)
	}
	indices := s.fetchIndices(at)
	for i := range indices {
		indices[i] = url.PathEscape(indices[i])
	}
	path := "/" + strings.Join(indices, ",") +
		"/_search?ignore_unavailable=true&allow_no_indices=true&filter_path=_shards.failed,hits.hits._source"
	// The deadline: ReadTimeout, plus the transfer time of what the answer is
	// about to hold once it arrives.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := time.Now()
	var expired atomic.Bool
	deadline := time.AfterFunc(s.cfg.ReadTimeout, func() { expired.Store(true); cancel() })
	defer deadline.Stop()
	arrived := func(n int64) {
		deadline.Reset(time.Until(started.Add(s.cfg.ReadTimeout + time.Duration(n*int64(time.Second)/bulkBytesPerSecond))))
	}
	failed := func(what string) error {
		if expired.Load() {
			return fmt.Errorf("%w: timeout", ErrUnavailable)
		}
		return fmt.Errorf("%w: %s", ErrUnavailable, what)
	}

	req, err := s.newRequest(ctx, http.MethodPost, path, body, "application/json")
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, false, failed("request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// Redirects end here too: the client never follows one.
		return nil, false, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	limit := s.fetchLimit()
	raw, held, err := s.readAnswer(resp.Body, resp.ContentLength, limit, arrived)
	hold := &readHold{s: s, n: held}
	switch {
	case errors.Is(err, ErrBusy):
		hold.release()
		return nil, false, err
	case errors.Is(err, errAnswerTooLarge):
		hold.release()
		return nil, false, fmt.Errorf("%w: answer larger than %d bytes", ErrUnavailable, limit)
	case err != nil:
		hold.release()
		return nil, false, failed("reading the answer failed")
	}
	var parsed searchResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		hold.release()
		return nil, false, fmt.Errorf("%w: unreadable answer", ErrUnavailable)
	}
	shardsFailed := parsed.Shards != nil && parsed.Shards.Failed > 0
	if len(parsed.Hits.Hits) > 0 && parsed.Hits.Hits[0].Source != nil {
		hit := parsed.Hits.Hits[0].Source
		hit.hold = hold
		return hit, shardsFailed, nil
	}
	hold.release()
	if shardsFailed {
		// Nothing found and part of the data could not be searched: "not
		// recorded" would be a guess.
		return nil, true, fmt.Errorf("%w: a shard could not be searched", ErrUnavailable)
	}
	return nil, false, ErrNotRecorded
}

// Fetch reads the document of the request whose client request id is id (bare,
// or the "client:" form of usage_logs.request_id). at is when PostgreSQL
// recorded the request: the document lives in the monthly index of its
// completion, that month or a neighbour (fetchIndices). A missing index is not
// an error.
//
// It returns the document, ErrNotRecorded, ErrBusy (the read budget is taken by
// reads in progress) or ErrUnavailable. A returned document holds its part of
// the read budget until Release (see searchOne for the bounds of the request).
func (s *Service) Fetch(ctx context.Context, id string, at time.Time) (*Document, error) {
	id = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), requestIDPrefix))
	if !plausibleDocumentID(id) {
		// Forced usage ids ("web_search:…") and junk never reach Elasticsearch.
		return nil, ErrNotRecorded
	}
	doc, shardsFailed, err := s.searchOne(ctx, bodyLogQuery(id), at)
	if err != nil {
		return nil, err
	}
	// The query also matches request_id; only the document of this client
	// request id is ever handed out.
	if strings.TrimPrefix(doc.ClientRequestID, requestIDPrefix) == id {
		return doc, nil
	}
	doc.Release()
	if shardsFailed {
		return nil, fmt.Errorf("%w: a shard could not be searched", ErrUnavailable)
	}
	return nil, ErrNotRecorded
}

// FetchByRequestID reads the document of the request whose server request id is
// requestID (request_id, the X-Request-Id of the answer). at is when the request
// happened: the document lives in the monthly index of its completion, that
// month or a neighbour (fetchIndices). A missing index is not an error.
//
// Unlike Fetch it matches request_id alone, with one exact term: a document
// whose client_request_id happens to equal requestID is not the document asked
// for. The outcomes, the budget (Release) and the bounds are Fetch's.
func (s *Service) FetchByRequestID(ctx context.Context, requestID string, at time.Time) (*Document, error) {
	requestID = strings.TrimSpace(requestID)
	if !plausibleRequestID(requestID) {
		return nil, ErrNotRecorded
	}
	doc, shardsFailed, err := s.searchOne(ctx, requestIDQuery(requestID), at)
	if err != nil {
		return nil, err
	}
	if doc.RequestID == requestID {
		return doc, nil
	}
	doc.Release()
	if shardsFailed {
		return nil, fmt.Errorf("%w: a shard could not be searched", ErrUnavailable)
	}
	return nil, ErrNotRecorded
}
