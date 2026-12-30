package usage

import (
	"context"
	"database/sql"
	"math/bits"
	"time"
)

// The operations report's three-layer reads (#180) for the summary and the
// activity series. Each helper first asks the planner for the window's segments
// and returns used=false when no summary covers any of it, so the caller keeps
// its untouched raw query. Every experience figure is the additive censored TTFT
// mean (ttft_sum_ms / ttft_samples) and the token-weighted decode rate, so no
// percentile ever sorts the samples of the raw table.

// businessSrcDayBitmasks is businessDayBitmasks over src: the day offset is the
// local date of the segment bucket minus the window's first local date.
func businessSrcDayBitmasks(a *sqlArgs, startDate string) (string, string) {
	diff := `(src.bucket_ts::date  - ` + a.param(startDate) + `::date)`
	m0 := `COALESCE(BIT_OR(1::bigint << ` + diff + `) FILTER (WHERE ` + diff + ` >= 0 AND ` + diff + ` < 62), 0)`
	m1 := `COALESCE(BIT_OR(1::bigint << (` + diff + ` - 62)) FILTER (WHERE ` + diff + ` >= 62 AND ` + diff + ` < 124), 0)`
	return m0, m1
}

// businessSummaryCurrentRollup reads the summary's additive totals, the duration
// pair, the active accounts/keys and the experience mean from the src CTE. It
// returns used=false when no summary covers the window.
func businessSummaryCurrentRollup(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult, s *Service) (bool, map[int64]struct{}, []int64, error) {
	if !s.usageRollupEnabled() {
		return false, nil, nil, nil
	}
	segs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true)
	if err != nil {
		return false, nil, nil, err
	}
	if !businessSegmentsHaveRollup(segs) {
		return false, nil, nil, nil
	}
	a := &sqlArgs{}
	with := businessSrcCTE(a, segs, w.Location(), false)
	cond := businessWhere(bs.srcUsageCond(a, scopeUserIDs))

	var (
		m              businessMetrics
		durSum, durCnt int64
	)
	query := with + `SELECT ` + businessSrcMetricSumCols + `,
       COALESCE(SUM(src.duration_sum_ms), 0),
       COALESCE(SUM(src.duration_samples), 0)
FROM src` + cond
	if err := tx.QueryRowContext(ctx, query, a.args...).Scan(
		append(m.dest(), &durSum, &durCnt)...); err != nil {
		return false, nil, nil, err
	}

	t := &res.Totals
	t.Requests = m.requests
	t.PromptTokens = m.promptTokens()
	t.NewInputTokens = m.newInputTokens()
	t.ContextReuseTokens = m.cacheRead
	t.OutputTokens = m.output
	t.TotalTokens = m.totalTokens()
	t.Cost = m.cost
	t.ISL, t.OSL = m.isl(), m.osl()
	t.TTFTMs = m.ttftMs()
	t.TTFTSamples, t.TTFTCensored = m.ttftSamples, m.ttftCensored
	t.OutputTPS = m.outputTPS()
	t.CostPerMillionToken = m.costPerMillionTokens()
	t.DurationSampleCount = durCnt
	if durCnt > 0 {
		value := float64(durSum) / float64(durCnt)
		t.AvgDurationMs = &value
	}

	activeQuery := with + `SELECT GROUPING(src.user_id), src.user_id, COALESCE(src.api_key_id, 0)
FROM src` + cond + `
GROUP BY GROUPING SETS ((src.user_id), (src.api_key_id))`
	activeUsers := map[int64]struct{}{}
	var activeKeyIDs []int64
	err = eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			gid   int
			uid   sql.NullInt64
			keyID int64
		)
		if err := rows.Scan(&gid, &uid, &keyID); err != nil {
			return err
		}
		switch {
		case gid == 0:
			if uid.Valid {
				activeUsers[uid.Int64] = struct{}{}
			}
		case keyID > 0:
			activeKeyIDs = append(activeKeyIDs, keyID)
		}
		return nil
	}, activeQuery, a.args...)
	if err != nil {
		return false, nil, nil, err
	}
	res.Adoption.ActiveUsersTotal = int64(len(activeUsers))
	res.Adoption.ActiveKeys = int64(len(activeKeyIDs))
	return true, activeUsers, activeKeyIDs, nil
}

// businessSummaryPrevTotalsRollup reads the comparison window's additive totals
// from the src CTE, the experience mean included.
func businessSummaryPrevTotalsRollup(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult, s *Service) (bool, error) {
	if !s.usageRollupEnabled() {
		return false, nil
	}
	segs, err := s.businessPlanSegments(ctx, tx, w.PrevStart, w.prevEffectiveEnd(), w.Location(), true)
	if err != nil {
		return false, err
	}
	if !businessSegmentsHaveRollup(segs) {
		return false, nil
	}
	a := &sqlArgs{}
	with := businessSrcCTE(a, segs, w.Location(), false)
	cond := businessWhere(bs.srcUsageCond(a, scopeUserIDs))
	var m businessMetrics
	query := with + `SELECT ` + businessSrcMetricSumCols + `
FROM src` + cond
	if err := tx.QueryRowContext(ctx, query, a.args...).Scan(m.dest()...); err != nil {
		return false, err
	}
	p := &res.PrevTotals
	p.Requests = m.requests
	p.PromptTokens = m.promptTokens()
	p.OutputTokens = m.output
	p.TotalTokens = m.totalTokens()
	p.Cost = m.cost
	p.ISL, p.OSL = m.isl(), m.osl()
	p.TTFTMs = m.ttftMs()
	p.TTFTSamples = m.ttftSamples
	p.OutputTPS = m.outputTPS()
	p.CostPerMillionToken = m.costPerMillionTokens()
	return true, nil
}

// businessActivityCalendarRollup reads the activity series from the rollup: the
// hour buckets (and their censored TTFT and decode atoms, which give each day its
// mean and rate) from hourly+raw (the daily table has no hour), and the per-user
// active-day bitmasks from daily+hourly+raw. No percentile and no second pass
// over usage_logs. It returns used=false when no summary covers the window.
func businessActivityCalendarRollup(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessActivityResult, s *Service) (bool, map[int64]int, error) {
	if !s.usageRollupEnabled() {
		return false, nil, nil
	}
	hourSegs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), false)
	if err != nil {
		return false, nil, err
	}
	daySegs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true)
	if err != nil {
		return false, nil, err
	}
	if !businessSegmentsHaveRollup(hourSegs) && !businessSegmentsHaveRollup(daySegs) {
		return false, nil, nil
	}
	byDate := map[string]*BusinessDaily{}
	days := map[int64]int{}
	var dauByOffset [124]int64
	loc := w.Location()
	if bs.team == nil || len(scopeUserIDs) > 0 {
		// Query 1: the hour buckets from hourly+raw, with their experience atoms,
		// grouped in Go into the daily series, the weekdays and the 24-hour
		// distribution.
		a := &sqlArgs{}
		with := businessSrcCTE(a, hourSegs, loc, false)
		cond := businessWhere(bs.srcUsageCond(a, scopeUserIDs))
		bucketQuery := with + `SELECT src.bucket_ts,
       COALESCE(SUM(src.requests), 0),
       COALESCE(SUM(src.input_tokens + src.cache_creation_tokens + src.cache_read_tokens + src.output_tokens), 0),
       COALESCE(SUM(src.actual_cost), 0),
       COALESCE(SUM(src.input_tokens + src.cache_creation_tokens + src.cache_read_tokens), 0),
       COALESCE(SUM(src.output_tokens), 0),
       COALESCE(SUM(src.ttft_sum_ms), 0),
       COALESCE(SUM(src.ttft_samples), 0),
       COALESCE(SUM(src.decode_tokens), 0),
       COALESCE(SUM(src.decode_ms), 0)
FROM src` + cond + `
GROUP BY 1`
		bucket := newBusinessActivityBucket(res, byDate)
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				ts                      time.Time
				requests                int64
				totalTokens             int64
				cost                    float64
				promptTokens, outTokens int64
				e                       businessMetrics
			)
			if err := rows.Scan(&ts, &requests, &totalTokens, &cost, &promptTokens, &outTokens,
				&e.ttftSumMs, &e.ttftSamples, &e.decodeTokens, &e.decodeMs); err != nil {
				return err
			}
			bucket.add(ts, requests, totalTokens, cost, promptTokens, outTokens, e)
			return nil
		}, bucketQuery, a.args...)
		if err != nil {
			return false, nil, err
		}

		// Query 2: per-user 124-bit day bitmasks from daily+hourly+raw.
		ba := &sqlArgs{}
		bwith := businessSrcCTE(ba, daySegs, loc, false)
		bcond := businessWhere(bs.srcUsageCond(ba, scopeUserIDs))
		mask0, mask1 := businessSrcDayBitmasks(ba, w.Start.In(loc).Format("2006-01-02"))
		userQuery := bwith + `SELECT src.user_id, ` + mask0 + `, ` + mask1 + `
FROM src` + bcond + `
GROUP BY src.user_id`
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				uid    int64
				m0, m1 int64
			)
			if err := rows.Scan(&uid, &m0, &m1); err != nil {
				return err
			}
			u0, u1 := uint64(m0), uint64(m1)
			days[uid] = bits.OnesCount64(u0) + bits.OnesCount64(u1)
			for m := u0; m != 0; m &= m - 1 {
				dauByOffset[bits.TrailingZeros64(m)]++
			}
			for m := u1; m != 0; m &= m - 1 {
				dauByOffset[62+bits.TrailingZeros64(m)]++
			}
			return nil
		}, userQuery, ba.args...)
		if err != nil {
			return false, nil, err
		}
	}
	businessActivityFill(res, w, byDate, dauByOffset)
	return true, days, nil
}
