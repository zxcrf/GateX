package logsink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// maxPageBytes bounds one search answer. A page holds PageSize documents of at
// most two bodies of the request log's body cap each.
const maxPageBytes = 1 << 30

// esTimeLayout is the request log's @timestamp layout (milliseconds, UTC).
const esTimeLayout = "2006-01-02T15:04:05.000Z"

// hit is one request-log document and its sort position.
type hit struct {
	ID     string
	Sort   []json.RawMessage
	Source reqlog.Document
}

// source reads the request log.
type source struct {
	es      reqlog.ESConfig
	indices string
	client  *http.Client
	timeout time.Duration
}

func newSource(cfg reqlog.Config) (*source, error) {
	client, err := reqlog.NewESClient(cfg.ES)
	if err != nil {
		return nil, err
	}
	return &source{es: cfg.ES, indices: cfg.ReadIndices(), client: client, timeout: 2 * time.Minute}, nil
}

// pageQuery is the search of the documents completed in [from, to), after the
// position after, in (@timestamp, client_request_id) order, without the
// statuses skip.
func pageQuery(from, to time.Time, after []json.RawMessage, size int, skip []int) map[string]any {
	filter := []any{map[string]any{"range": map[string]any{"@timestamp": map[string]any{
		"gte":    from.UTC().Format(esTimeLayout),
		"lt":     to.UTC().Format(esTimeLayout),
		"format": "strict_date_optional_time",
	}}}}
	boolQuery := map[string]any{"filter": filter}
	if len(skip) > 0 {
		boolQuery["must_not"] = []any{map[string]any{"terms": map[string]any{"status_code": skip}}}
	}
	q := map[string]any{
		"size":             size,
		"track_total_hits": false,
		"query":            map[string]any{"bool": boolQuery},
		"sort": []any{
			map[string]any{"@timestamp": map[string]any{"order": "asc"}},
			map[string]any{"client_request_id": map[string]any{"order": "asc"}},
		},
	}
	if len(after) > 0 {
		q["search_after"] = after
	}
	return q
}

// page returns the next documents of the range; fewer than size ends it.
func (s *source) page(ctx context.Context, from, to time.Time, after []json.RawMessage, size int, skip []int) ([]hit, error) {
	body, err := json.Marshal(pageQuery(from, to, after, size, skip))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	u := s.es.URL + "/" + url.PathEscape(s.indices) + "/_search?ignore_unavailable=true&allow_no_indices=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("building the search request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	s.es.Authorize(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search: %w", redactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The answer is not quoted: it may echo document content.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("search: Elasticsearch answered %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("search: reading the answer: %w", redactURLError(err))
	}
	if len(raw) > maxPageBytes {
		return nil, errors.New("search: the answer exceeds 1 GiB; lower GATEX_LOGSINK_PAGE_SIZE")
	}
	var parsed struct {
		Hits struct {
			Hits []struct {
				ID     string            `json:"_id"`
				Sort   []json.RawMessage `json:"sort"`
				Source reqlog.Document   `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("search: the answer is not valid JSON")
	}
	out := make([]hit, 0, len(parsed.Hits.Hits))
	for _, h := range parsed.Hits.Hits {
		out = append(out, hit{ID: h.ID, Sort: h.Sort, Source: h.Source})
	}
	return out, nil
}

// redactURLError drops the URL from a client error (it names the host only,
// but keeps the log free of anything configured).
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
