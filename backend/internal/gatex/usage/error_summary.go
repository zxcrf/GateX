package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The errors of a window (platform dashboard and ops page "错误分布"): how many,
// of which class (who it is put on, whether it counts against the SLA; see
// error_reasons.go, the classes add up to upstream's ops overview), why (one
// reason per row), and how they spread over the window's hours or days.
//
// Rows: every ops_error_logs row in [start, end) but count_tokens requests (as
// upstream's overview: repository/ops_repo_dashboard.go buildErrorWhere); a
// recovered upstream failure is counted apart (RecoveredCounts), any other row
// is an error of one class. Buckets are the database session time zone's
// hours or calendar days (TO_CHAR of created_at), like every bucket of the
// dashboard.
//
// Filters: group_id and platform are those of upstream's overview (the platform
// is compared lower-cased, as there). The model is the raw ops_error_logs.model
// column: the model the client asked for (ops_error_logger.go sets model and
// requested_model to the same name on every path but the content-policy row,
// which has model alone), the same basis as the dashboard's model filter and
// the provider distribution (model_providers.go).

// ErrorClassCounts counts the rows of each class; together they are the errors of the window.
type ErrorClassCounts struct {
	Upstream        int64 `json:"upstream"`
	Upstream429     int64 `json:"upstream_429"`
	Upstream529     int64 `json:"upstream_529"`
	Platform        int64 `json:"platform"`
	Client          int64 `json:"client"`
	BusinessLimited int64 `json:"business_limited"`
	StreamFailed    int64 `json:"stream_failed"`
	StreamBlocked   int64 `json:"stream_blocked"`
}

func (c *ErrorClassCounts) add(class string, n int64) {
	switch class {
	case ClassUpstream:
		c.Upstream += n
	case ClassUpstream429:
		c.Upstream429 += n
	case ClassUpstream529:
		c.Upstream529 += n
	case ClassPlatform:
		c.Platform += n
	case ClassClient:
		c.Client += n
	case ClassBusinessLimited:
		c.BusinessLimited += n
	case ClassStreamFailed:
		c.StreamFailed += n
	case ClassStreamBlocked:
		c.StreamBlocked += n
	}
}

// SLA is the errors that count against the SLA (upstream's error_count_sla).
func (c ErrorClassCounts) SLA() int64 {
	return c.Upstream + c.Upstream429 + c.Upstream529 + c.Platform + c.Client
}

// Total is every error of the window.
func (c ErrorClassCounts) Total() int64 {
	return c.SLA() + c.BusinessLimited + c.StreamFailed + c.StreamBlocked
}

// RecoveredCounts are upstream failures the request survived (status < 400):
// not errors of the window, but part of upstream's upstream error counts. The
// same split holds the provider part of stream_failed.
type RecoveredCounts struct {
	Total       int64 `json:"total"`
	Upstream    int64 `json:"upstream"`
	Upstream429 int64 `json:"upstream_429"`
	Upstream529 int64 `json:"upstream_529"`
}

func (r *RecoveredCounts) add(code int, n int64) {
	r.Total += n
	switch code {
	case 429:
		r.Upstream429 += n
	case 529:
		r.Upstream529 += n
	default:
		r.Upstream += n
	}
}

// ErrorReasonStat is one reason of the window: its errors, those of them that
// count against the SLA, the codes behind them (COALESCE(upstream_status_code,
// status_code), ascending; an error inside a started stream, whose answer was
// 200, has only its upstream's failing code, if any) and the classes they are in.
type ErrorReasonStat struct {
	Key     string           `json:"key"`
	Count   int64            `json:"count"`
	SLA     int64            `json:"sla"`
	Codes   []int            `json:"codes"`
	Classes ErrorClassCounts `json:"classes"`
}

// ErrorSummaryBucket is one hour or day of the window.
type ErrorSummaryBucket struct {
	Start     string           `json:"start"`
	Total     int64            `json:"total"`
	Classes   ErrorClassCounts `json:"classes"`
	Recovered int64            `json:"recovered"`
}

// ErrorSummaryResult: when Errors.Available is false there is no trustworthy
// error data for the window: the counts are null and the lists empty (never a
// zero that would read as "no errors").
type ErrorSummaryResult struct {
	Start       time.Time            `json:"start"`
	End         time.Time            `json:"end"`
	Granularity string               `json:"granularity"`
	Errors      ErrorsInfo           `json:"errors"`
	Total       *int64               `json:"total"`
	SLA         *int64               `json:"sla"`
	Classes     *ErrorClassCounts    `json:"classes"`
	Recovered   *RecoveredCounts     `json:"recovered"`
	Reasons     []ErrorReasonStat    `json:"reasons"`
	Trend       []ErrorSummaryBucket `json:"trend"`

	// streamFailedUpstream is the provider-owned, not business-limited part of
	// Classes.StreamFailed: with Recovered, what upstream's upstream error
	// counts hold besides the upstream classes (error_reasons.go).
	streamFailedUpstream RecoveredCounts
}

// ErrorSummaryFilter narrows the summary; zero fields are absent.
type ErrorSummaryFilter struct {
	GroupID  int64
	Platform string
	Model    string
}

// ErrorSummary reads the errors of [start, end) matching f, bucketed by
// granularity: the shared granularityFormat (its range caps, the dashboard
// trend's: hours at most MaxHourlyRange, minutes at most MaxMinuteRange) and
// the shared bucketKeys. A granularity added there is one of this read too.
func (s *Service) ErrorSummary(ctx context.Context, start, end time.Time, granularity string, f ErrorSummaryFilter) (*ErrorSummaryResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	format, err := granularityFormat(granularity, start, end)
	if err != nil {
		return nil, err
	}
	query, args := errorSummaryQuery(format, start, end, f)
	res := &ErrorSummaryResult{Start: start, End: end, Granularity: granularity}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		res.Total, res.SLA, res.Classes, res.Recovered = nil, nil, nil, nil
		res.Reasons, res.Trend = []ErrorReasonStat{}, []ErrorSummaryBucket{}
		var err error
		if res.Errors, err = s.errorsInfo(ctx, tx, start); err != nil {
			return err
		}
		if !res.Errors.Available {
			return nil
		}
		keys, err := bucketKeys(ctx, tx, start, end, granularity)
		if err != nil {
			return err
		}
		agg := newErrorAggregate(keys)
		if err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var bucket string
			var sig errorSignature
			var n int64
			if err := rows.Scan(&bucket, &sig.Status, &sig.Code, &sig.Phase, &sig.Type, &sig.Owner, &sig.Limited, &sig.Marker, &sig.Recovered, &sig.NoUpstreamCode, &n); err != nil {
				return err
			}
			agg.add(bucket, sig, n)
			return nil
		}, query, args...); err != nil {
			return err
		}
		agg.finish(res)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: error summary: %w", err)
	}
	return res, nil
}

// errorSummaryQuery groups the window's rows by bucket and errorSignature.
func errorSummaryQuery(format string, start, end time.Time, f ErrorSummaryFilter) (string, []any) {
	markerFrom, marker, args := markerSQL([]any{start, end})
	var cond strings.Builder
	add := func(expr string, v any) {
		args = append(args, v)
		_, _ = cond.WriteString(" AND " + expr + " = $" + strconv.Itoa(len(args)))
	}
	if f.GroupID > 0 {
		add("e.group_id", f.GroupID)
	}
	if p := strings.ToLower(strings.TrimSpace(f.Platform)); p != "" {
		add("e.platform", p)
	}
	if m := strings.TrimSpace(f.Model); m != "" {
		add("e.model", m)
	}
	return `SELECT TO_CHAR(e.created_at, '` + format + `'),
       COALESCE(e.status_code, 0), COALESCE(e.upstream_status_code, e.status_code, 0),
       COALESCE(e.error_phase, ''), COALESCE(e.error_type, ''), COALESCE(e.error_owner, ''), e.is_business_limited,
       ` + marker + `, ` + recoveredSQL + `, ` + noUpstreamCodeSQL + `,
       COUNT(*)
FROM ops_error_logs e
` + markerFrom + `
WHERE e.created_at >= $1 AND e.created_at < $2 AND NOT e.is_count_tokens` + cond.String() + `
GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9, 10`, args
}

type reasonAcc struct {
	stat  ErrorReasonStat
	codes map[int]bool
}

// errorAggregate folds the grouped rows into the window's figures.
type errorAggregate struct {
	keys      []string
	classes   ErrorClassCounts
	recovered RecoveredCounts
	// the provider part of stream_failed
	failedUpstream RecoveredCounts
	reasons        map[string]*reasonAcc
	buckets        map[string]*ErrorSummaryBucket
}

func newErrorAggregate(keys []string) *errorAggregate {
	a := &errorAggregate{keys: keys, reasons: map[string]*reasonAcc{}, buckets: make(map[string]*ErrorSummaryBucket, len(keys))}
	for _, k := range keys {
		a.buckets[k] = &ErrorSummaryBucket{Start: k}
	}
	return a
}

func (a *errorAggregate) add(bucket string, sig errorSignature, n int64) {
	class, reason := classify(sig)
	b := a.buckets[bucket]
	if b == nil {
		// (a key outside the grid cannot happen for a row of the window; it is kept rather than lost)
		b = &ErrorSummaryBucket{Start: bucket}
		a.buckets[bucket] = b
		a.keys = append(a.keys, bucket)
	}
	if class == classRecovered {
		a.recovered.add(sig.Code, n)
		b.Recovered += n
		return
	}
	if class == ClassStreamFailed && sig.Owner == "provider" && !sig.Limited {
		a.failedUpstream.add(sig.Code, n)
	}
	a.classes.add(class, n)
	b.Classes.add(class, n)
	b.Total += n
	r := a.reasons[reason]
	if r == nil {
		r = &reasonAcc{stat: ErrorReasonStat{Key: reason}, codes: map[int]bool{}}
		a.reasons[reason] = r
	}
	r.stat.Count += n
	r.stat.Classes.add(class, n)
	if sig.Status >= 400 || sig.Code >= 400 {
		r.codes[sig.Code] = true
	}
}

func (a *errorAggregate) finish(res *ErrorSummaryResult) {
	total, sla := a.classes.Total(), a.classes.SLA()
	classes, recovered := a.classes, a.recovered
	res.Total, res.SLA, res.Classes, res.Recovered = &total, &sla, &classes, &recovered
	res.streamFailedUpstream = a.failedUpstream
	for _, r := range a.reasons {
		r.stat.SLA = r.stat.Classes.SLA()
		r.stat.Codes = make([]int, 0, len(r.codes))
		for c := range r.codes {
			r.stat.Codes = append(r.stat.Codes, c)
		}
		sort.Ints(r.stat.Codes)
		res.Reasons = append(res.Reasons, r.stat)
	}
	// Most errors first, the key on a tie.
	sort.Slice(res.Reasons, func(i, j int) bool {
		if res.Reasons[i].Count != res.Reasons[j].Count {
			return res.Reasons[i].Count > res.Reasons[j].Count
		}
		return res.Reasons[i].Key < res.Reasons[j].Key
	})
	sort.Strings(a.keys)
	for _, k := range a.keys {
		res.Trend = append(res.Trend, *a.buckets[k])
	}
}
