package reqlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The scan (ScanDocs) reads a window of the request log for the usage audit.
const (
	// scanPageSize is how many documents one search asks for.
	scanPageSize = 100
	// scanPageTimeout bounds one page (a page can carry large bodies).
	scanPageTimeout = 90 * time.Second
	// scanAnswerLimit bounds the bytes of one page's answer. The documents are
	// decoded one at a time, so memory holds one document, not the page.
	scanAnswerLimit = 1 << 30
	// scanMaxMonths bounds the monthly indices a window may name.
	scanMaxMonths = 13
)

// ErrScanIncomplete: Elasticsearch answered a page without every shard.
var ErrScanIncomplete = errors.New("reqlog: the scan answer misses shards")

// ScanDocs hands every document of [from, to) to fn, oldest first (by
// @timestamp, then client_request_id), at most max of them, from the monthly
// indices of the current and the legacy patterns. It pages with search_after,
// so no scroll context is left open on the cluster, and decodes the answer
// one document at a time. fn may keep nothing of the document's bodies after
// it returns. It returns how many documents were read and whether max cut the
// window short (more documents remain). An error of fn stops the scan and is
// returned as it is; the others never carry a body or credentials.
func (s *Service) ScanDocs(ctx context.Context, from, to time.Time, max int, fn func(*Document) error) (read int, truncated bool, err error) {
	if !to.After(from) || max <= 0 {
		return 0, false, nil
	}
	indices, err := s.scanIndices(from, to)
	if err != nil {
		return 0, false, err
	}
	path := "/" + strings.Join(indices, ",") + "/_search?ignore_unavailable=true&allow_no_indices=true&filter_path=_shards.failed,hits.hits._source,hits.hits.sort"
	var after []any
	for read < max {
		if err := ctx.Err(); err != nil {
			return read, false, err
		}
		size := min(scanPageSize, max-read)
		q := map[string]any{
			"size":  size,
			"query": map[string]any{"range": map[string]any{"@timestamp": map[string]any{"gte": from.UTC().Format(time.RFC3339Nano), "lt": to.UTC().Format(time.RFC3339Nano)}}},
			// unmapped_type: an index of the window that lacks a field (another
			// pipeline's mapping) sorts it as missing instead of failing its shards.
			"sort": []any{map[string]any{"@timestamp": map[string]any{"order": "asc", "unmapped_type": "date"}},
				map[string]any{"client_request_id": map[string]any{"order": "asc", "unmapped_type": "keyword"}}},
		}
		if after != nil {
			q["search_after"] = after
		}
		n, last, err := s.scanPage(ctx, path, q, fn)
		read += n
		if err != nil {
			return read, false, err
		}
		if n < size || last == nil {
			return read, false, nil
		}
		after = last
	}
	// max is reached: whether documents remain is one more document away.
	more, err := s.scanRest(ctx, path, from, to, after)
	return read, more, err
}

// scanRest: a document of the window follows after.
func (s *Service) scanRest(ctx context.Context, path string, from, to time.Time, after []any) (bool, error) {
	if after == nil {
		return false, nil
	}
	q := map[string]any{
		"size":         1,
		"query":        map[string]any{"range": map[string]any{"@timestamp": map[string]any{"gte": from.UTC().Format(time.RFC3339Nano), "lt": to.UTC().Format(time.RFC3339Nano)}}},
		"sort":         []any{map[string]any{"@timestamp": map[string]any{"order": "asc", "unmapped_type": "date"}}, map[string]any{"client_request_id": map[string]any{"order": "asc", "unmapped_type": "keyword"}}},
		"search_after": after,
	}
	n, _, err := s.scanPage(ctx, path, q, func(*Document) error { return nil })
	return n > 0, err
}

// scanIndices are the exact monthly indices (UTC months) the window touches,
// of every read pattern.
func (s *Service) scanIndices(from, to time.Time) ([]string, error) {
	var months []string
	for m := time.Date(from.UTC().Year(), from.UTC().Month(), 1, 0, 0, 0, 0, time.UTC); m.Before(to.UTC()); m = m.AddDate(0, 1, 0) {
		months = append(months, m.Format(indexMonthLayout))
		if len(months) > scanMaxMonths {
			return nil, fmt.Errorf("reqlog: a scan window spans at most %d months", scanMaxMonths)
		}
	}
	var out []string
	for _, p := range s.cfg.readPrefixes() {
		for _, m := range months {
			out = append(out, url.PathEscape(p+m))
		}
	}
	return out, nil
}

// scanPage reads one page and hands its documents to fn as they are decoded.
// It returns how many there were and the sort values of the last one.
func (s *Service) scanPage(ctx context.Context, path string, q map[string]any, fn func(*Document) error) (int, []any, error) {
	raw, err := json.Marshal(q)
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, scanPageTimeout)
	defer cancel()
	req, err := s.newRequest(ctx, http.MethodPost, path, raw, "application/json")
	if err != nil {
		return 0, nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, fmt.Errorf("%w: elasticsearch scan timed out", ErrUnavailable)
		}
		return 0, nil, fmt.Errorf("%w: elasticsearch scan failed", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return 0, nil, fmt.Errorf("%w: elasticsearch answered %d", ErrUnavailable, resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, scanAnswerLimit))
	n := 0
	var last []any
	var fnErr error
	bad := func() (int, []any, error) {
		return n, nil, fmt.Errorf("%w: unreadable elasticsearch scan answer", ErrUnavailable)
	}
	// {"_shards":{"failed":0},"hits":{"hits":[{"_source":{…},"sort":[…]},…]}}
	if !delim(dec, '{') {
		return bad()
	}
	for dec.More() {
		key, ok := keyOf(dec)
		if !ok {
			return bad()
		}
		switch key {
		case "_shards":
			var sh struct {
				Failed int `json:"failed"`
			}
			if dec.Decode(&sh) != nil {
				return bad()
			}
			if sh.Failed > 0 {
				return n, nil, ErrScanIncomplete
			}
		case "hits":
			if !delim(dec, '{') {
				return bad()
			}
			for dec.More() {
				inner, ok := keyOf(dec)
				if !ok {
					return bad()
				}
				if inner != "hits" {
					var skip json.RawMessage
					if dec.Decode(&skip) != nil {
						return bad()
					}
					continue
				}
				if !delim(dec, '[') {
					return bad()
				}
				for dec.More() {
					var hit struct {
						Source Document `json:"_source"`
						Sort   []any    `json:"sort"`
					}
					if dec.Decode(&hit) != nil {
						return bad()
					}
					n++
					last = hit.Sort
					if fnErr == nil {
						fnErr = fn(&hit.Source)
					}
					if fnErr != nil {
						return n, nil, fnErr
					}
				}
				if !delim(dec, ']') {
					return bad()
				}
			}
			if !delim(dec, '}') {
				return bad()
			}
		default:
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return bad()
			}
		}
	}
	return n, last, nil
}

func delim(dec *json.Decoder, want json.Delim) bool {
	tok, err := dec.Token()
	d, ok := tok.(json.Delim)
	return err == nil && ok && d == want
}

func keyOf(dec *json.Decoder) (string, bool) {
	tok, err := dec.Token()
	k, ok := tok.(string)
	return k, err == nil && ok
}
