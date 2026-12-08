//go:build unit

package reqlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// scanFake answers search_after pages over docs (sorted by time, then id).
func scanFake(t *testing.T, es *fakeES, docs []map[string]any, failShards bool) *[]map[string]any {
	t.Helper()
	var queries []map[string]any
	es.setSearch(func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		var q map[string]any
		require.NoError(t, json.Unmarshal(body, &q))
		q["_path"] = r.URL.Path
		q["_query"] = r.URL.RawQuery
		queries = append(queries, q)
		start := 0
		if after, ok := q["search_after"].([]any); ok {
			for i, d := range docs {
				if d["client_request_id"] == after[1] {
					start = i + 1
				}
			}
		}
		size := int(q["size"].(float64))
		hits := []any{}
		for _, d := range docs[start:min(start+size, len(docs))] {
			hits = append(hits, map[string]any{"_source": d, "sort": []any{d["@timestamp"], d["client_request_id"]}, "_index": "x"})
		}
		failed := 0
		if failShards {
			failed = 1
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"took": 3, "_shards": map[string]any{"failed": failed}, "hits": map[string]any{"total": 99, "hits": hits}})
		return true
	})
	return &queries
}

func scanDocs(n int, at time.Time) []map[string]any {
	out := make([]map[string]any, n)
	for i := range out {
		out[i] = map[string]any{
			"@timestamp": at.Add(time.Duration(i) * time.Second).UTC().Format(timeLayout), "client_request_id": fmt.Sprintf("r-%04d", i),
			"model": "m", "path": "/v1/messages", "status_code": 200,
			"request_header": map[string]any{"user-agent": "python-requests/2", "x-stainless-retry": 1},
			"request_body":   `{"messages":[{"role":"user","content":"hi"}]}`, "response_body": "data: x\n\n",
		}
	}
	return out
}

func TestScanDocsPagesTheWindowOfEveryPattern(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	from := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	docs := scanDocs(250, from)
	queries := scanFake(t, es, docs, false)

	var got []string
	read, truncated, err := s.ScanDocs(context.Background(), from, to, 1000, func(d *Document) error {
		got = append(got, d.ClientRequestID)
		require.Equal(t, "python-requests/2", d.RequestHeader["user-agent"])
		require.Contains(t, d.RequestBody, "hi")
		return nil
	})
	require.NoError(t, err)
	require.False(t, truncated)
	require.Equal(t, 250, read)
	require.Len(t, got, 250)
	require.Equal(t, "r-0000", got[0])
	require.Equal(t, "r-0249", got[249])
	q := *queries
	require.Len(t, q, 3, "pages of 100")
	// Both months of the window, of the current and the earlier default name.
	require.Equal(t, "/gatex-body-log-2026.11,gatex-body-log-2026.12,sub2api-gateway-body-log-2026.11,sub2api-gateway-body-log-2026.12/_search", q[0]["_path"])
	require.Contains(t, q[0]["_query"], "ignore_unavailable=true")
	require.NotContains(t, q[0], "search_after")
	require.Equal(t, []any{docs[99]["@timestamp"], "r-0099"}, q[1]["search_after"])
	rng := q[0]["query"].(map[string]any)["range"].(map[string]any)["@timestamp"].(map[string]any)
	require.Equal(t, "2026-11-30T20:00:00Z", rng["gte"])
	require.Equal(t, "2026-12-01T04:00:00Z", rng["lt"])
}

func TestScanDocsStopsAtMaxAndOnErrors(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	queries := scanFake(t, es, scanDocs(250, from), false)

	read, truncated, err := s.ScanDocs(context.Background(), from, to, 150, func(*Document) error { return nil })
	require.NoError(t, err)
	require.True(t, truncated, "more documents remain past max")
	require.Equal(t, 150, read)
	require.EqualValues(t, 50, (*queries)[1]["size"], "the last page asks only for what max leaves")
	require.Len(t, *queries, 3, "one more document is looked for past max")
	require.EqualValues(t, 1, (*queries)[2]["size"])
	require.Equal(t, "r-0149", (*queries)[2]["search_after"].([]any)[1])
	// A window of exactly max documents is not cut short.
	read, truncated, err = s.ScanDocs(context.Background(), from, to, 250, func(*Document) error { return nil })
	require.NoError(t, err)
	require.False(t, truncated, "nothing remains past the last document")
	require.Equal(t, 250, read)
	// The sort tolerates an index that lacks the fields.
	require.Equal(t, []any{
		map[string]any{"@timestamp": map[string]any{"order": "asc", "unmapped_type": "date"}},
		map[string]any{"client_request_id": map[string]any{"order": "asc", "unmapped_type": "keyword"}},
	}, (*queries)[0]["sort"])

	// fn's error stops the scan as it is.
	stop := errors.New("stop")
	n := 0
	read, _, err = s.ScanDocs(context.Background(), from, to, 1000, func(*Document) error {
		n++
		if n == 5 {
			return stop
		}
		return nil
	})
	require.ErrorIs(t, err, stop)
	require.Equal(t, 5, read)

	// A window of no time reads nothing; a window too long is refused.
	read, _, err = s.ScanDocs(context.Background(), to, to, 10, func(*Document) error { return nil })
	require.NoError(t, err)
	require.Zero(t, read)
	_, _, err = s.ScanDocs(context.Background(), from, from.AddDate(2, 0, 0), 10, func(*Document) error { return nil })
	require.Error(t, err)
}

func TestScanDocsRefusesAnIncompleteOrBrokenAnswer(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	scanFake(t, es, scanDocs(3, from), true)
	_, _, err := s.ScanDocs(context.Background(), from, from.Add(time.Hour), 10, func(*Document) error { return nil })
	require.ErrorIs(t, err, ErrScanIncomplete)

	es2 := newFakeES(t)
	s2 := newService(t, es2, svcOpt{noStart: true})
	es2.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"secret detail"}`))
		return true
	})
	_, _, err = s2.ScanDocs(context.Background(), from, from.Add(time.Hour), 10, func(*Document) error { return nil })
	require.ErrorIs(t, err, ErrUnavailable)
	require.False(t, strings.Contains(err.Error(), "secret"))

	es2.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		_, _ = w.Write([]byte(`{"hits":{"hits":[{"_source":{"client_request_id":"a"}},{"_sou`))
		return true
	})
	read, _, err := s2.ScanDocs(context.Background(), from, from.Add(time.Hour), 10, func(*Document) error { return nil })
	require.ErrorIs(t, err, ErrUnavailable)
	require.Equal(t, 1, read, "what was decoded before the cut was handed over")
}
