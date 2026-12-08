package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Platform dashboard reads (admin only, platform-wide: no team scope). They are
// read-only aggregates over usage_logs, shaped like upstream's dashboard
// endpoints (and AIStack's latency-summary) so the dashboard can merge them.

const (
	// DashboardQueryTimeout bounds one dashboard read. A range-wide
	// percentile_cont sorts every sample, so it gets more room than the team
	// views (queryTimeout).
	DashboardQueryTimeout = 15 * time.Second

	// latencyTPOTMinOutputTokens is AIStack's TPOT sample threshold: shorter
	// outputs make the per-token time too noisy.
	latencyTPOTMinOutputTokens = 10
)

// ErrInvalidGranularity: the trend granularity is none of day, hour, minute.
var ErrInvalidGranularity = errors.New("gatex usage: granularity must be day, hour or minute")

// DashboardFilter narrows a dashboard read; zero fields are absent.
type DashboardFilter struct {
	Model    string
	UserID   int64
	APIKeyID int64
	GroupID  int64
}

// where appends the filter as numbered parameters after args. model is the SQL
// expression the Model field compares with.
func (f DashboardFilter) where(args []any, model string) (string, []any) {
	var b strings.Builder
	add := func(expr string, v any) {
		args = append(args, v)
		_, _ = b.WriteString(" AND " + expr + " = $" + strconv.Itoa(len(args)))
	}
	if f.UserID > 0 {
		add("ul.user_id", f.UserID)
	}
	if f.APIKeyID > 0 {
		add("ul.api_key_id", f.APIKeyID)
	}
	if f.GroupID > 0 {
		add("ul.group_id", f.GroupID)
	}
	if f.Model != "" {
		add(model, f.Model)
	}
	return b.String(), args
}

// LatencyStats is one metric's sample count, mean and percentiles; the values
// are null while there is no sample. Units: milliseconds (ms keys) or tokens
// per second (ThroughputStats).
type LatencyStats struct {
	SampleCount int64    `json:"sample_count"`
	Avg         *float64 `json:"avg_ms"`
	P50         *float64 `json:"p50_ms"`
	P90         *float64 `json:"p90_ms"`
	P95         *float64 `json:"p95_ms"`
	P99         *float64 `json:"p99_ms"`
}

// ThroughputStats is the output rate in tokens per second. Percentiles are
// taken "faster is better": P90 is the rate 90% of the requests reach.
type ThroughputStats struct {
	SampleCount int64    `json:"sample_count"`
	Avg         *float64 `json:"avg"`
	P50         *float64 `json:"p50"`
	P90         *float64 `json:"p90"`
	P95         *float64 `json:"p95"`
	P99         *float64 `json:"p99"`
}

// LatencySummary is the answer of LatencySummary.
type LatencySummary struct {
	TTFT            LatencyStats    `json:"ttft"`
	TPOT            LatencyStats    `json:"tpot"`
	Duration        LatencyStats    `json:"duration"`
	TokensPerSecond ThroughputStats `json:"tokens_per_second"`
	// The population behind the figures, so a reader can tell how much of the
	// traffic they cover: every finished request of the range, the streamed
	// ones (the TPOT coverage is TPOT.SampleCount / StreamRequests), the
	// streams that never got a first token (their TTFT is their duration, a
	// lower bound, see censoredTTFT) and the streams that ended without any
	// usage (cut before the final chunk, see incompleteStream).
	Requests       int64 `json:"requests"`
	StreamRequests int64 `json:"stream_requests"`
	TTFTCensored   int64 `json:"ttft_censored"`
	Incomplete     int64 `json:"incomplete"`
}

// latencySample: AIStack's TPOT/rate sample condition (streamed, first token
// seen, output of at least 10 tokens, finished after the first token).
var latencySample = fmt.Sprintf("ul.stream AND ul.first_token_ms > 0 AND ul.output_tokens >= %d AND ul.duration_ms > ul.first_token_ms", latencyTPOTMinOutputTokens)

// Row predicates and the TTFT of the latency figures (usage_logs ul).
const (
	// censoredTTFT is a row's first-token time for the latency figures. A
	// streamed request that ended without a first token waited its whole
	// duration for one, so its TTFT is at least its duration. Taking the first
	// token column alone drops exactly the requests that waited longest (a
	// stream the upstream left silent until the client gave up), and the
	// percentiles of the rest stay pretty while the model is unusable.
	censoredTTFT = "CASE WHEN ul.first_token_ms > 0 THEN ul.first_token_ms::float8 WHEN ul.stream AND ul.duration_ms > 0 THEN ul.duration_ms::float8 END"
	// ttftCensoredRow: the row's TTFT is its duration (see censoredTTFT).
	ttftCensoredRow = "(ul.stream AND COALESCE(ul.first_token_ms, 0) <= 0 AND COALESCE(ul.duration_ms, 0) > 0)"
	// hasUsage: the upstream reported usage (every token kind is 0 otherwise).
	hasUsage = "(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens > 0)"
	// incompleteStream: a stream that ended without usage. Usage comes with the
	// final chunk, so the stream was cut (or stalled) before it ended; such a
	// row is a request but no ISL/OSL sample.
	incompleteStream = "(ul.stream AND NOT " + hasUsage + ")"
	// ttftSample: the row has a TTFT (censoredTTFT is not null).
	ttftSample = "(" + censoredTTFT + ") IS NOT NULL"
)

// latencyMetric is the aggregate columns of one metric of the samples relation:
// count, mean, P50, P90, P95, P99 over its positive values.
func latencyMetric(metric, order string) string {
	return latencyMetricWhere(metric, order, "")
}

// latencyMetricWhere is latencyMetric over the rows that also meet cond (an
// SQL fragment starting with " AND ", or "").
func latencyMetricWhere(metric, order, cond string) string {
	filter := "FILTER (WHERE " + metric + " > 0" + cond + ")"
	pc := func(p string) string {
		return "percentile_cont(" + p + ") WITHIN GROUP (ORDER BY " + metric + " " + order + ") " + filter
	}
	return strings.Join([]string{"COUNT(*) " + filter, "AVG(" + metric + ") " + filter,
		pc("0.50"), pc("0.90"), pc("0.95"), pc("0.99")}, ", ")
}

// latencyQuery: TTFT (censoredTTFT) and duration use every row with a positive
// value (the non-streamed rows have no first token); TPOT and rate use only
// latencySample rows, as AIStack does. The rate is output tokens over the time
// after the first token, and its percentiles run descending. The last four
// columns are the population counts of LatencySummary.
var latencyQuery = `SELECT ` + strings.Join([]string{
	latencyMetric("ttft", "ASC"), latencyMetric("tpot", "ASC"),
	latencyMetric("duration", "ASC"), latencyMetric("tps", "DESC"),
	"COUNT(*), COUNT(*) FILTER (WHERE stream), COUNT(*) FILTER (WHERE ttft_censored), COUNT(*) FILTER (WHERE incomplete)",
}, ",\n") + ` FROM (
SELECT ` + censoredTTFT + ` AS ttft,
       ul.duration_ms::float8 AS duration,
       CASE WHEN ` + latencySample + ` THEN (ul.duration_ms - ul.first_token_ms)::float8 / ul.output_tokens END AS tpot,
       CASE WHEN ` + latencySample + ` THEN ul.output_tokens::float8 * 1000 / (ul.duration_ms - ul.first_token_ms) END AS tps,
       ul.stream, ` + ttftCensoredRow + ` AS ttft_censored, ` + incompleteStream + ` AS incomplete
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2`

// LatencySummary returns the latency distribution of the usage_logs rows in
// [start, end) matching f. The model filter is the raw usage_logs.model column,
// the same as LatencyTrend and upstream's dashboard trend, so the summary and
// the merged trend cover the same rows (index idx_usage_logs_model_created_at).
func (s *Service) LatencySummary(ctx context.Context, start, end time.Time, f DashboardFilter) (*LatencySummary, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	cond, args := f.where([]any{start, end}, "ul.model")
	out := &LatencySummary{}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		dest := make([]any, 0, 28)
		for _, g := range []*LatencyStats{&out.TTFT, &out.TPOT, &out.Duration} {
			dest = append(dest, &g.SampleCount, &g.Avg, &g.P50, &g.P90, &g.P95, &g.P99)
		}
		t := &out.TokensPerSecond
		dest = append(dest, &t.SampleCount, &t.Avg, &t.P50, &t.P90, &t.P95, &t.P99)
		dest = append(dest, &out.Requests, &out.StreamRequests, &out.TTFTCensored, &out.Incomplete)
		return tx.QueryRowContext(ctx, latencyQuery+cond+") samples", args...).Scan(dest...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: latency summary: %w", err)
	}
	return out, nil
}

// UserLatency is one user's first-token and per-output-token times over the
// rows of a range, with LatencySummary's sample rules: TTFT over censoredTTFT
// (a stream that never got a first token counts with its duration, a lower
// bound), TPOT over latencySample rows. The percentiles are those of the
// provider distribution (P50, P75, P90, P95, P99); one is null while there is
// no sample. Milliseconds. The last three fields are the population behind
// them, as in LatencySummary: the streamed requests (the TPOT coverage is
// TPOTSamples / StreamRequests), the streams that never got a first token and
// the streams that ended without usage.
type UserLatency struct {
	TTFTSamples int64    `json:"ttft_samples"`
	TTFTP50     *float64 `json:"ttft_p50_ms"`
	TTFTP75     *float64 `json:"ttft_p75_ms"`
	TTFTP90     *float64 `json:"ttft_p90_ms"`
	TTFTP95     *float64 `json:"ttft_p95_ms"`
	TTFTP99     *float64 `json:"ttft_p99_ms"`
	TPOTSamples int64    `json:"tpot_samples"`
	TPOTP50     *float64 `json:"tpot_p50_ms"`
	TPOTP75     *float64 `json:"tpot_p75_ms"`
	TPOTP90     *float64 `json:"tpot_p90_ms"`
	TPOTP95     *float64 `json:"tpot_p95_ms"`
	TPOTP99     *float64 `json:"tpot_p99_ms"`

	StreamRequests int64 `json:"stream_requests"`
	TTFTCensored   int64 `json:"ttft_censored"`
	Incomplete     int64 `json:"incomplete"`
}

// tpotExpr is the per-output-token time of a latencySample row.
const tpotExpr = "(ul.duration_ms - ul.first_token_ms)::float8 / ul.output_tokens"

// latencyPercentiles are the percentiles of UserLatency, as named in its columns.
var latencyPercentiles = []string{"p50", "p75", "p90", "p95", "p99"}

// percentileAt is the i-th (0-based) percentile of percentileList of expr over
// the rows that meet cond. Every call of one expr and cond is the same
// aggregate, which PostgreSQL computes once: one sort for all five.
func percentileAt(expr, cond string, i int) string {
	return fmt.Sprintf("(percentile_cont(%s) WITHIN GROUP (ORDER BY %s) FILTER (WHERE %s))[%d]", percentileList, expr, cond, i+1)
}

// userLatencyCol is one UserLatency column: its name in the ranking and its
// aggregate over rows aliased ul. count: never null (0 without rows).
type userLatencyCol struct {
	name, expr string
	count      bool
}

// userLatencyColumns are UserLatency's columns, in field order (scan with dest).
var userLatencyColumns = func() []userLatencyCol {
	metric := func(prefix, expr, cond string) []userLatencyCol {
		out := []userLatencyCol{{name: prefix + "_samples", expr: "COUNT(*) FILTER (WHERE " + cond + ")", count: true}}
		for i, p := range latencyPercentiles {
			out = append(out, userLatencyCol{name: prefix + "_" + p, expr: percentileAt(expr, cond, i)})
		}
		return out
	}
	cols := append(metric("ttft", censoredTTFT, ttftSample), metric("tpot", tpotExpr, latencySample)...)
	return append(cols,
		userLatencyCol{name: "stream_requests", expr: "COUNT(*) FILTER (WHERE ul.stream)", count: true},
		userLatencyCol{name: "ttft_censored", expr: "COUNT(*) FILTER (WHERE " + ttftCensoredRow + ")", count: true},
		userLatencyCol{name: "incomplete", expr: "COUNT(*) FILTER (WHERE " + incompleteStream + ")", count: true})
}()

// userLatencyCols are the aggregates as a select list; userLatencyColsNamed
// names them for the ranking's CTE; userLatencyColsOf reads the named columns
// of relation rel (the counts 0 where rel has no row).
var (
	userLatencyCols      = joinLatency(func(c userLatencyCol) string { return c.expr }, ", ")
	userLatencyColsNamed = joinLatency(func(c userLatencyCol) string { return c.expr + " AS " + c.name }, ",\n         ")
)

func userLatencyColsOf(rel string) string {
	return joinLatency(func(c userLatencyCol) string {
		if c.count {
			return "COALESCE(" + rel + "." + c.name + ", 0)"
		}
		return rel + "." + c.name
	}, ", ")
}

// userLatencyColsOfNamed is userLatencyColsOf keeping the column names.
func userLatencyColsOfNamed(rel string) string {
	return joinLatency(func(c userLatencyCol) string {
		if c.count {
			return "COALESCE(" + rel + "." + c.name + ", 0) AS " + c.name
		}
		return rel + "." + c.name
	}, ",\n         ")
}

func joinLatency(f func(userLatencyCol) string, sep string) string {
	parts := make([]string, len(userLatencyColumns))
	for i, c := range userLatencyColumns {
		parts[i] = f(c)
	}
	return strings.Join(parts, sep)
}

func (l *UserLatency) dest() []any {
	return []any{&l.TTFTSamples, &l.TTFTP50, &l.TTFTP75, &l.TTFTP90, &l.TTFTP95, &l.TTFTP99,
		&l.TPOTSamples, &l.TPOTP50, &l.TPOTP75, &l.TPOTP90, &l.TPOTP95, &l.TPOTP99,
		&l.StreamRequests, &l.TTFTCensored, &l.Incomplete}
}

// LatencyBucket is one trend bucket. Date is upstream's bucket key.
type LatencyBucket struct {
	Date              string   `json:"date"`
	AverageTTFTMS     *float64 `json:"average_ttft_ms"`
	TTFTSampleCount   int64    `json:"ttft_sample_count"`
	AverageDurationMS *float64 `json:"average_duration_ms"`
	// TTFTP50MS and TTFTP90MS are the first-token percentiles of the bucket's
	// TTFT samples (GateX addition).
	TTFTP50MS *float64 `json:"ttft_p50_ms"`
	TTFTP90MS *float64 `json:"ttft_p90_ms"`
	// PrefillInputAvg is the mean prefill input of the same samples: the input
	// the model had to process before its first token, uncached input plus
	// cache writes (a cache hit is not prefilled again). It is what the first
	// token waits on, so the dashboard plots it beside TTFT (GateX addition).
	PrefillInputAvg *float64 `json:"prefill_input_avg"`
}

// LatencyTrendResult is the answer of LatencyTrend: only buckets with rows.
type LatencyTrendResult struct {
	Granularity string          `json:"granularity"`
	Buckets     []LatencyBucket `json:"buckets"`
}

// bucketFormat are upstream's TO_CHAR formats (repository dateFormatWhitelist),
// and the minute GateX adds in the same pattern. Read it through
// granularityFormat, which checks the range limit of the granularity too.
var bucketFormat = map[string]string{GranularityHour: "YYYY-MM-DD HH24:00", GranularityDay: "YYYY-MM-DD", GranularityMinute: "YYYY-MM-DD HH24:MI"}

// LatencyTrend returns the mean first-token and total time per bucket of the
// rows in [start, end) matching f, with the first-token P50 and P90 and the
// mean prefill input of the rows with a first token. The first-token figures
// take censoredTTFT, like LatencySummary: a stream that never got a first
// token counts with its duration (a lower bound) instead of dropping out; the
// prefill mean leaves those rows out, their input is unknown (no usage) or
// was not what they waited on. The bucket key is computed exactly like
// upstream's usage trend (TO_CHAR(created_at, format) in the database session
// time zone, which the upstream pool and this one share), so the keys of both
// can be merged. The model filter is the raw model column, as upstream's
// dashboard trend filters it. Hourly and minute buckets are limited to
// MaxHourlyRange and MaxMinuteRange (CheckGranularity), like the team trend.
func (s *Service) LatencyTrend(ctx context.Context, start, end time.Time, granularity string, f DashboardFilter) (*LatencyTrendResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	format, err := granularityFormat(granularity, start, end)
	if err != nil {
		return nil, err
	}
	cond, args := f.where([]any{start, end}, "ul.model")
	query := `SELECT TO_CHAR(ul.created_at, '` + format + `') AS date,
       AVG(` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       COUNT(*) FILTER (WHERE ` + ttftSample + `),
       AVG(ul.duration_ms) FILTER (WHERE ul.duration_ms > 0),
       percentile_cont(0.5) WITHIN GROUP (ORDER BY ` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       percentile_cont(0.9) WITHIN GROUP (ORDER BY ` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       AVG(ul.input_tokens + ul.cache_creation_tokens) FILTER (WHERE ul.first_token_ms > 0)
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2` + cond + ` GROUP BY date ORDER BY date ASC`
	res := &LatencyTrendResult{Granularity: granularity, Buckets: []LatencyBucket{}}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return eachRow(ctx, tx, func(rows *sql.Rows) error {
			var b LatencyBucket
			if err := rows.Scan(&b.Date, &b.AverageTTFTMS, &b.TTFTSampleCount, &b.AverageDurationMS, &b.TTFTP50MS, &b.TTFTP90MS, &b.PrefillInputAvg); err != nil {
				return err
			}
			res.Buckets = append(res.Buckets, b)
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: latency trend: %w", err)
	}
	return res, nil
}
