package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Live latency: the percentiles of the requests that finished in the last few
// minutes, alone and together with the requests still in flight. The in-flight
// values are lower bounds (a request without output has waited at least its
// age for its first token), so "with in-flight" percentiles are lower bounds
// too, and they rise as soon as a backlog forms instead of half an hour later
// when the stuck requests finally end.

const (
	// DefaultLiveWindow and MaxLiveWindow bound the window of finished requests.
	DefaultLiveWindow = 5 * time.Minute
	MaxLiveWindow     = time.Hour
	// liveQueryTimeout bounds one live read (a few minutes of rows).
	liveQueryTimeout = 5 * time.Second
)

// InflightValues are the in-flight requests' lower bounds (live.Samples).
type InflightValues struct {
	TTFT         []float64
	TTFTCensored int
	Duration     []float64
	TPOT         []float64
}

// LatencyBlock is TTFT, TPOT and duration of one population.
type LatencyBlock struct {
	TTFT     LatencyStats `json:"ttft"`
	TPOT     LatencyStats `json:"tpot"`
	Duration LatencyStats `json:"duration"`
}

// LiveLatency is the answer of LiveLatency.
type LiveLatency struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Completed: the window's finished requests only (what the other
	// dashboards show, with TTFT censoring, see LatencySummary).
	Completed LatencyBlock `json:"completed"`
	// WithInFlight: the finished requests and every in-flight one.
	WithInFlight LatencyBlock `json:"with_in_flight"`
	// The window's finished requests, how many streamed, how many streams had
	// no first token (their TTFT counts as their duration, a lower bound), and
	// how many streams ended without any usage (cut before the final chunk).
	CompletedRequests int64 `json:"completed_requests"`
	StreamRequests    int64 `json:"stream_requests"`
	TTFTCensored      int64 `json:"ttft_censored"`
	Incomplete        int64 `json:"incomplete"`
	// InFlightTTFTCensored: in-flight streams without a first token yet.
	InFlightTTFTCensored int `json:"in_flight_ttft_censored"`
}

// LiveLatency returns the latency of the usage_logs rows in [start, end)
// matching f, alone and merged with the in-flight values.
func (s *Service) LiveLatency(ctx context.Context, start, end time.Time, f DashboardFilter, in InflightValues) (*LiveLatency, error) {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return nil, ErrInvalidRange
	}
	if end.Sub(start) > MaxLiveWindow {
		return nil, ErrRangeTooLarge
	}
	cond, args := f.where([]any{start, end}, "ul.model")
	arg := func(v []float64) string {
		if v == nil {
			v = []float64{}
		}
		args = append(args, pq.Float64Array(v))
		return "$" + strconv.Itoa(len(args)) + "::float8[]"
	}
	ttftArr, durArr, tpotArr := arg(in.TTFT), arg(in.Duration), arg(in.TPOT)
	cols := []string{}
	for _, src := range []string{" AND src = 0", ""} {
		cols = append(cols, latencyMetricWhere("ttft", "ASC", src), latencyMetricWhere("tpot", "ASC", src),
			latencyMetricWhere("duration", "ASC", src))
	}
	query := `WITH c AS (
SELECT ul.stream,
       ` + censoredTTFT + ` AS ttft,
       ul.duration_ms::float8 AS duration,
       CASE WHEN ` + latencySample + ` THEN (ul.duration_ms - ul.first_token_ms)::float8 / ul.output_tokens END AS tpot,
       ` + ttftCensoredRow + ` AS ttft_censored,
       ` + incompleteStream + ` AS incomplete
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2` + cond + `
), s AS (
SELECT 0 AS src, ttft, duration, tpot FROM c
UNION ALL SELECT 1, v, NULL::float8, NULL::float8 FROM unnest(` + ttftArr + `) v
UNION ALL SELECT 1, NULL::float8, v, NULL::float8 FROM unnest(` + durArr + `) v
UNION ALL SELECT 1, NULL::float8, NULL::float8, v FROM unnest(` + tpotArr + `) v
)
SELECT (SELECT COUNT(*) FROM c), (SELECT COUNT(*) FILTER (WHERE stream) FROM c),
       (SELECT COUNT(*) FILTER (WHERE ttft_censored) FROM c), (SELECT COUNT(*) FILTER (WHERE incomplete) FROM c),
       ` + strings.Join(cols, ",\n       ") + `
FROM s`
	out := &LiveLatency{Start: start, End: end, InFlightTTFTCensored: in.TTFTCensored}
	err := s.readTx(ctx, liveQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		dest := []any{&out.CompletedRequests, &out.StreamRequests, &out.TTFTCensored, &out.Incomplete}
		for _, b := range []*LatencyBlock{&out.Completed, &out.WithInFlight} {
			for _, g := range []*LatencyStats{&b.TTFT, &b.TPOT, &b.Duration} {
				dest = append(dest, &g.SampleCount, &g.Avg, &g.P50, &g.P90, &g.P95, &g.P99)
			}
		}
		return tx.QueryRowContext(ctx, query, args...).Scan(dest...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: live latency: %w", err)
	}
	return out, nil
}

// AccountRef is an upstream account's name and platform (Deleted: soft-deleted).
type AccountRef struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Deleted  bool   `json:"deleted"`
}

// AccountRefs returns the name and platform of the accounts ids (an unknown
// id is absent from the answer).
func (s *Service) AccountRefs(ctx context.Context, ids []int64) (map[int64]AccountRef, error) {
	out := map[int64]AccountRef{}
	if len(ids) == 0 {
		return out, nil
	}
	ps := make([]ProviderStat, len(ids))
	for i, id := range ids {
		ps[i].AccountID = id
	}
	err := s.readTx(ctx, liveQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return loadAccounts(ctx, tx, ps)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: account names: %w", err)
	}
	for _, p := range ps {
		if p.Name != "" || p.Platform != "" {
			out[p.AccountID] = AccountRef{Name: p.Name, Platform: p.Platform, Deleted: p.Deleted}
		}
	}
	return out, nil
}
