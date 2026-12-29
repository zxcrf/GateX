package usage

import (
	"strings"
	"time"

	"github.com/lib/pq"
)

// The unified source of a three-layer window (#180). Every read path that can
// use the rollup builds one `src` CTE: a UNION ALL of the planned segments, each
// projected onto the same 19 columns so the outer GROUP BY is written once and
// the layers never need to know about each other. The daily and hourly branches
// read the pre-summed columns; the raw branch recomputes the same per-row atoms
// from usage_logs, so a summed `src` equals the raw aggregate exactly.
//
// The 14 additive columns below are the report's own (business_metrics.go plus
// the duration pair): requests, the four token kinds, the actual cost (already
// filtered by actual_cost > 0), the usage sample count, the decode pair, the
// censored TTFT sum/samples/censored, and the duration sum/samples. total_cost
// and account_cost are stored by the rollup but the operations report never reads
// them, so they are left out of src.

// businessSrcMetricSumCols is businessMetricSumCols over the pre-aggregated src
// columns, in businessMetrics.dest's order.
const businessSrcMetricSumCols = `COALESCE(SUM(src.requests), 0),
       COALESCE(SUM(src.input_tokens), 0),
       COALESCE(SUM(src.cache_creation_tokens), 0),
       COALESCE(SUM(src.cache_read_tokens), 0),
       COALESCE(SUM(src.output_tokens), 0),
       COALESCE(SUM(src.actual_cost), 0),
       COALESCE(SUM(src.usage_requests), 0),
       COALESCE(SUM(src.decode_tokens), 0),
       COALESCE(SUM(src.decode_ms), 0),
       COALESCE(SUM(src.ttft_sum_ms), 0),
       COALESCE(SUM(src.ttft_samples), 0),
       COALESCE(SUM(src.ttft_censored), 0)`

// businessSrcRawTaskKey is the raw branch's task category. The join is added only
// when a level or filter reads the category (businessPivotNeedsTask); otherwise
// the column is an unused empty string and the raw segment keeps its join-free
// covering-index scan.
const businessSrcRawTaskKey = `COALESCE(x.task_macro, '` + businessPivotUnlabelled + `')`

// businessSrcColumns is the fixed column list of the src CTE: naming them on the
// CTE itself keeps every branch's positional SELECT valid whatever its aliases.
const businessSrcColumns = `user_id, api_key_id, model, task_macro, bucket_ts,
       requests, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens,
       actual_cost, usage_requests, decode_tokens, decode_ms,
       ttft_sum_ms, ttft_samples, ttft_censored, duration_sum_ms, duration_samples`

// businessSrcCTE builds the `WITH src AS (...)` clause of a window. It appends
// the segment bounds, the zone and (for the raw branch) the task join to a, in
// order, so a.args stays the single argument list of the outer query.
func businessSrcCTE(a *sqlArgs, segs []businessSegment, loc *time.Location, needTask bool) string {
	tz := loc.String()
	branches := make([]string, 0, len(segs))
	for _, seg := range segs {
		switch seg.tier {
		case businessTierDaily:
			branches = append(branches, businessSrcDailyBranch(a, seg))
		case businessTierHourly:
			branches = append(branches, businessSrcHourlyBranch(a, seg, tz))
		default:
			branches = append(branches, businessSrcRawBranch(a, seg, tz, needTask))
		}
	}
	return "WITH src (" + businessSrcColumns + ") AS (\n" + strings.Join(branches, "\nUNION ALL\n") + "\n)\n"
}

// businessSrcDailyBranch reads a whole Asia/Shanghai day from the daily table.
func businessSrcDailyBranch(a *sqlArgs, seg businessSegment) string {
	from := a.param(seg.start.In(businessShanghai).Format("2006-01-02"))
	to := a.param(seg.end.In(businessShanghai).Format("2006-01-02"))
	return `SELECT d.user_id, d.api_key_id, d.model, d.task_macro,
       d.bucket_day::timestamp AS bucket_ts,
       d.requests, d.input_tokens, d.cache_creation_tokens, d.cache_read_tokens,
       d.output_tokens, d.actual_cost, d.usage_requests, d.decode_tokens, d.decode_ms,
       d.ttft_sum_ms, d.ttft_samples, d.ttft_censored, d.duration_sum_ms, d.duration_samples
FROM ` + businessRollupDailyTable + ` d
WHERE d.bucket_day >= (` + from + `)::date AND d.bucket_day < (` + to + `)::date`
}

// businessSrcHourlyBranch reads closed UTC hours from the hourly table, bucketed
// to the window's local hour.
func businessSrcHourlyBranch(a *sqlArgs, seg businessSegment, tz string) string {
	from := a.param(seg.start.UTC())
	to := a.param(seg.end.UTC())
	tzp := a.param(tz)
	return `SELECT h.user_id, h.api_key_id, h.model, h.task_macro,
       date_trunc('hour', h.bucket_hour AT TIME ZONE ` + tzp + `) AS bucket_ts,
       h.requests, h.input_tokens, h.cache_creation_tokens, h.cache_read_tokens,
       h.output_tokens, h.actual_cost, h.usage_requests, h.decode_tokens, h.decode_ms,
       h.ttft_sum_ms, h.ttft_samples, h.ttft_censored, h.duration_sum_ms, h.duration_samples
FROM ` + businessRollupHourlyTable + ` h
WHERE h.bucket_hour >= ` + from + ` AND h.bucket_hour < ` + to + ``
}

// businessSrcRawBranch restates the report's per-row atoms (businessMetricSumCols
// and the duration pair) so a SUM over it matches the raw aggregate exactly.
func businessSrcRawBranch(a *sqlArgs, seg businessSegment, tz string, needTask bool) string {
	from := a.param(seg.start.UTC())
	to := a.param(seg.end.UTC())
	tzp := a.param(tz)
	task := `''`
	join := ""
	if needTask {
		task = businessSrcRawTaskKey
		join = businessPivotTaskJoin
	}
	return `SELECT ul.user_id, COALESCE(ul.api_key_id, 0), COALESCE(ul.model, ''),
       ` + task + ` AS task_macro,
       date_trunc('hour', ul.created_at AT TIME ZONE ` + tzp + `) AS bucket_ts,
       1,
       COALESCE(ul.input_tokens, 0), COALESCE(ul.cache_creation_tokens, 0),
       COALESCE(ul.cache_read_tokens, 0), COALESCE(ul.output_tokens, 0),
       CASE WHEN ul.actual_cost > 0 THEN ul.actual_cost ELSE 0 END,
       CASE WHEN ` + hasUsage + ` THEN 1 ELSE 0 END,
       CASE WHEN ` + latencySample + ` THEN ul.output_tokens ELSE 0 END,
       CASE WHEN ` + latencySample + ` THEN (ul.duration_ms - ul.first_token_ms)::bigint ELSE 0 END,
       COALESCE(` + censoredTTFT + `, 0),
       CASE WHEN (` + censoredTTFT + `) IS NOT NULL THEN 1 ELSE 0 END,
       CASE WHEN ` + ttftCensoredRow + ` THEN 1 ELSE 0 END,
       CASE WHEN ul.duration_ms > 0 THEN ul.duration_ms::bigint ELSE 0 END,
       CASE WHEN ul.duration_ms > 0 THEN 1 ELSE 0 END
FROM usage_logs ul` + join + `
WHERE ul.created_at >= ` + from + ` AND ul.created_at < ` + to + ``
}

// businessSrcDimExpr is businessPivotKeyExpr over src: every dimension is a text
// key of the pre-aggregated row. The day is the local date of the segment's
// bucket, which is the same local date the raw branch computed.
func businessSrcDimExpr(dim string) string {
	switch dim {
	case BusinessPivotDimUser:
		return `src.user_id::text`
	case BusinessPivotDimAPIKey:
		return `src.api_key_id::text`
	case BusinessPivotDimModel:
		return `src.model`
	case BusinessPivotDimTaskCategory:
		return `src.task_macro`
	case BusinessPivotDimDay:
		return `(src.bucket_ts::date)::text`
	}
	return `'0'`
}

// srcUsageCond is usageCondFor over src.
func (b *businessScope) srcUsageCond(a *sqlArgs, scopeUserIDs []int64) string {
	if b.team != nil {
		return `src.user_id = ANY(` + a.param(pq.Array(scopeUserIDs)) + `::bigint[])`
	}
	if !b.platform {
		return `NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = src.user_id AND ua.role = 'admin')`
	}
	return ""
}

// businessPivotSrcParentConds is businessPivotParentConds over src: the same
// exact filters, expressed on the pre-aggregated columns.
func businessPivotSrcParentConds(conds []string, a *sqlArgs, f BusinessPivotFilter, memberList []*businessMember, teams []businessTeam, root *businessTeam) []string {
	switch {
	case f.DeptID > 0:
		conds = appendBusinessPivotSrcUserIDs(conds, a, businessPivotListedUnder(teams, memberList, f.DeptID))
	case f.DeptSelf:
		if root == nil {
			conds = append(conds, "FALSE")
		} else {
			conds = appendBusinessPivotSrcUserIDs(conds, a, businessPivotListedOfTeam(memberList, root.ID))
		}
	case f.DeptFallback:
		listed := businessPivotListedIDs(memberList)
		if len(listed) > 0 {
			conds = append(conds, `NOT (src.user_id = ANY(`+a.param(pq.Array(listed))+`::bigint[]))`)
		}
	}
	if f.UserID > 0 {
		conds = append(conds, `src.user_id = `+a.param(f.UserID))
	}
	switch {
	case f.APIKeyID > 0:
		conds = append(conds, `src.api_key_id = `+a.param(f.APIKeyID))
	case f.APIKeyNone:
		conds = append(conds, `src.api_key_id = 0`)
	}
	if f.Model != "" {
		conds = append(conds, `src.model = `+a.param(f.Model))
	}
	if f.TaskCategory != "" {
		conds = append(conds, `src.task_macro = `+a.param(f.TaskCategory))
	}
	if f.Day != "" {
		conds = append(conds, `(src.bucket_ts::date)::text = `+a.param(f.Day))
	}
	return conds
}

// appendBusinessPivotSrcUserIDs limits the scan to the given native user ids; an
// empty set matches nothing.
func appendBusinessPivotSrcUserIDs(conds []string, a *sqlArgs, ids []int64) []string {
	if len(ids) == 0 {
		return append(conds, "FALSE")
	}
	return append(conds, `src.user_id = ANY(`+a.param(pq.Array(ids))+`::bigint[])`)
}
