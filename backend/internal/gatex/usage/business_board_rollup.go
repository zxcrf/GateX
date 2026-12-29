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
// its untouched raw query. The additive primitives come from the src CTE; the
// figures that are not additive (the TTFT percentiles) stay on usage_logs, as
// #167/#166 measured (a percentile cannot be folded from summed slices).

// businessSrcDayBitmasks is businessDayBitmasks over src: the day offset is the
// local date of the segment bucket minus the window's first local date.
func businessSrcDayBitmasks(a *sqlArgs, startDate string) (string, string) {
	diff := `(src.bucket_ts::date  - ` + a.param(startDate) + `::date)`
	m0 := `COALESCE(BIT_OR(1::bigint << ` + diff + `) FILTER (WHERE ` + diff + ` >= 0 AND ` + diff + ` < 62), 0)`
	m1 := `COALESCE(BIT_OR(1::bigint << (` + diff + ` - 62)) FILTER (WHERE ` + diff + ` >= 62 AND ` + diff + ` < 124), 0)`
	return m0, m1
}

// businessPercentilesRaw reads the current window's censored TTFT P50/P90 and
// mean from usage_logs: the summary can afford the percentiles, and they are not
// additive, so they never come from the rollup.
func businessPercentilesRaw(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, start, end time.Time) (p50, p90, avg *float64, err error) {
	a := newSQLArgs(start, end)
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	err = tx.QueryRowContext(ctx, `SELECT `+businessTTFTPercentileCols+` FROM usage_logs ul`+cond, a.args...).
		Scan(&p50, &p90, &avg)
	return p50, p90, avg, err
}

// businessSummaryCurrentRollup reads the summary's additive totals, the duration
// pair and the active accounts/keys from the src CTE, and the TTFT percentiles
// from the raw table. It returns used=false when no summary covers the window.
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
	p50, p90, avg, err := businessPercentilesRaw(ctx, tx, bs, scopeUserIDs, w.Start, w.effectiveEnd())
	if err != nil {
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
	t.TTFTMs, t.TTFTP50Ms, t.TTFTP90Ms = avg, p50, p90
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
// from the src CTE and its percentiles from the raw table.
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
	p50, p90, avg, err := businessPercentilesRaw(ctx, tx, bs, scopeUserIDs, w.PrevStart, w.prevEffectiveEnd())
	if err != nil {
		return false, err
	}
	p := &res.PrevTotals
	p.Requests = m.requests
	p.PromptTokens = m.promptTokens()
	p.OutputTokens = m.output
	p.TotalTokens = m.totalTokens()
	p.Cost = m.cost
	p.ISL, p.OSL = m.isl(), m.osl()
	p.TTFTMs, p.TTFTP50Ms, p.TTFTP90Ms = avg, p50, p90
	p.TTFTSamples = m.ttftSamples
	p.OutputTPS = m.outputTPS()
	p.CostPerMillionToken = m.costPerMillionTokens()
	return true, nil
}

// businessActivityCalendarRollup reads the activity series from the rollup: the
// hour buckets from hourly+raw (the daily table has no hour), the per-user
// active-day bitmasks from daily+hourly+raw, and the day-level TTFT P50 and
// decode rate from the raw table (a percentile is not additive). It returns
// used=false when no summary covers the window.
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
		// Query 1: hourly buckets from hourly+raw, grouped in Go into the daily
		// series, the weekdays and the 24-hour distribution.
		a := &sqlArgs{}
		with := businessSrcCTE(a, hourSegs, loc, false)
		cond := businessWhere(bs.srcUsageCond(a, scopeUserIDs))
		bucketQuery := with + `SELECT src.bucket_ts,
       COALESCE(SUM(src.requests), 0),
       COALESCE(SUM(src.input_tokens + src.cache_creation_tokens + src.cache_read_tokens + src.output_tokens), 0),
       COALESCE(SUM(src.actual_cost), 0),
       COALESCE(SUM(src.input_tokens + src.cache_creation_tokens + src.cache_read_tokens), 0),
       COALESCE(SUM(src.output_tokens), 0)
FROM src` + cond + `
GROUP BY 1`
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				ts                      time.Time
				requests                int64
				totalTokens             int64
				cost                    float64
				promptTokens, outTokens int64
			)
			if err := rows.Scan(&ts, &requests, &totalTokens, &cost, &promptTokens, &outTokens); err != nil {
				return err
			}
			key := ts.Format("2006-01-02")
			d := byDate[key]
			if d == nil {
				d = &BusinessDaily{Date: key}
				byDate[key] = d
			}
			d.Requests += requests
			d.TotalTokens += totalTokens
			d.Cost += cost
			d.PromptTokens += promptTokens
			d.OutputTokens += outTokens
			dow := int(ts.Weekday())
			if dow == 0 {
				dow = 7
			}
			res.Weekdays[dow-1].Requests += requests
			res.Weekdays[dow-1].TotalTokens += totalTokens
			if h := ts.Hour(); h >= 0 && h <= 23 {
				res.Hours[h].Requests += requests
				res.Hours[h].TotalTokens += totalTokens
			}
			return nil
		}, bucketQuery, a.args...)
		if err != nil {
			return false, nil, err
		}

		// Query 2: the day-level TTFT P50 and decode rate stay on usage_logs.
		ea := newSQLArgs(w.Start, w.effectiveEnd())
		etz := ea.param(loc.String())
		econd := businessWhere(businessWindowCond, bs.usageCondFor(ea.param, scopeUserIDs))
		experienceQuery := `SELECT ((ul.created_at AT TIME ZONE ` + etz + `)::date)::text,
       percentile_cont(0.50) WITHIN GROUP (ORDER BY ` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       COUNT(` + censoredTTFT + `),
       COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + latencySample + `), 0),
       COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + latencySample + `), 0)
FROM usage_logs ul` + econd + `
GROUP BY 1`
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				key         string
				p50         *float64
				samples     int64
				decodeToken int64
				decodeMs    int64
			)
			if err := rows.Scan(&key, &p50, &samples, &decodeToken, &decodeMs); err != nil {
				return err
			}
			d := byDate[key]
			if d == nil {
				d = &BusinessDaily{Date: key}
				byDate[key] = d
			}
			d.TTFTMs = p50
			d.TTFTSamples = samples
			if decodeMs > 0 {
				v := float64(decodeToken) * 1000 / float64(decodeMs)
				d.OutputTPS = &v
			}
			return nil
		}, experienceQuery, ea.args...)
		if err != nil {
			return false, nil, err
		}

		// Query 3: per-user 124-bit day bitmasks from daily+hourly+raw.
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
