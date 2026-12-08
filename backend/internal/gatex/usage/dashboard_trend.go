package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// UsageTrendResult is the answer of UsageTrend: upstream's dashboard trend
// points (GET /api/v1/admin/dashboard/trend, field for field), only buckets
// with rows, in key order.
type UsageTrendResult struct {
	Granularity string                      `json:"granularity"`
	Trend       []usagestats.TrendDataPoint `json:"trend"`
}

// usageTrendCols are upstream's trend columns, copied from
// getUsageTrendWithFilters (repository/usage_log_repo_trend.go): every
// usage_logs row of the range is a request (no success filter, no join on
// users), total tokens are the four kinds summed, cost is total_cost and
// actual_cost is actual_cost. Keep it in step when upstream changes it.
const usageTrendCols = `COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0),
       COALESCE(SUM(ul.output_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0),
       COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.total_cost), 0),
       COALESCE(SUM(ul.actual_cost), 0)`

// UsageTrend returns the requests, tokens and cost per bucket of the rows in
// [start, end) matching f: upstream's dashboard trend read GateX's way, the
// window to the minute (upstream takes whole days) and minute buckets besides
// day and hour (CheckGranularity: hours at most 7 days, minutes at most 24
// hours). The figures and the bucket key are upstream's exactly: its raw query
// (the one it runs whenever a filter is set; without one it reads its own
// pre-aggregated tables, which hold the same sums once aggregated), TO_CHAR of
// created_at in the database session time zone (bucketFormat), the model filter
// on the raw model column, so the keys merge with LatencyTrend's.
func (s *Service) UsageTrend(ctx context.Context, start, end time.Time, granularity string, f DashboardFilter) (*UsageTrendResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	format, err := granularityFormat(granularity, start, end)
	if err != nil {
		return nil, err
	}
	cond, args := f.where([]any{start, end}, "ul.model")
	query := `SELECT TO_CHAR(ul.created_at, '` + format + `') AS date, ` + usageTrendCols + `
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2` + cond + ` GROUP BY date ORDER BY date ASC`
	res := &UsageTrendResult{Granularity: granularity, Trend: []usagestats.TrendDataPoint{}}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return eachRow(ctx, tx, func(rows *sql.Rows) error {
			var p usagestats.TrendDataPoint
			if err := rows.Scan(&p.Date, &p.Requests, &p.InputTokens, &p.OutputTokens, &p.CacheCreationTokens,
				&p.CacheReadTokens, &p.TotalTokens, &p.Cost, &p.ActualCost); err != nil {
				return err
			}
			res.Trend = append(res.Trend, p)
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: usage trend: %w", err)
	}
	return res, nil
}
