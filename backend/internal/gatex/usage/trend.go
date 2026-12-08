package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/lib/pq"
)

// Trend and model split aggregate the same rows TeamUsage totals, with the same
// rules, so their sums equal its totals for the same team, subtree flag and
// range: every usage_logs row of the id set in [start, end) is a request and
// contributes its tokens (metrics.go); cost is upstream's batch-stats cost, the
// sum of actual_cost over the rows with actual_cost > 0.

const (
	GranularityDay  = "day"
	GranularityHour = "hour"
	// GranularityMinute buckets are wall-clock minutes, for a range of at most
	// MaxMinuteRange (ErrMinuteRangeTooLarge).
	GranularityMinute = "minute"
)

// Totals are request, token and cost sums.
type Totals struct {
	Metrics
	Cost float64 `json:"cost"`
}

func (t *Totals) add(o Totals) {
	t.Metrics.add(o.Metrics)
	t.Cost += o.Cost
}

// Bucket is one day or hour of a trend. Start is the bucket's first instant in
// the requested time zone; the first bucket may begin before the range does, but
// only rows inside the range are counted.
type Bucket struct {
	Start time.Time `json:"start"`
	Totals
}

// TrendResult is the answer of Trend. Buckets are contiguous and zero-filled.
type TrendResult struct {
	Granularity string    `json:"granularity"`
	Timezone    string    `json:"timezone"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Buckets     []Bucket  `json:"buckets"`
	Totals      Totals    `json:"totals"`
}

// ModelUsage is one requested model's share.
type ModelUsage struct {
	Model string `json:"model"`
	Totals
}

// ModelsResult is the answer of Models, sorted by cost (highest first).
type ModelsResult struct {
	Start  time.Time    `json:"start"`
	End    time.Time    `json:"end"`
	Models []ModelUsage `json:"models"`
	Totals Totals       `json:"totals"`
}

// aggCols are the per-group sums; the cost filter is upstream's success filter.
const aggCols = `COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.output_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0), COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`

const aggWhere = `
FROM usage_logs ul
WHERE ul.user_id = ANY($1::bigint[]) AND ul.created_at >= $2 AND ul.created_at < $3`

// trendQuery groups by the index of the bucket whose start is the last one not
// after created_at. The bucket starts are computed in Go (time-zone and DST
// aware) and passed as a parameter, so the database needs no time-zone data.
const trendQuery = `SELECT width_bucket(ul.created_at, $4::timestamptz[]), ` + aggCols + aggWhere + ` GROUP BY 1`

const modelsQuery = `SELECT ` + modelExpr + `, ` + aggCols + aggWhere + ` GROUP BY 1`

func scanTotals(dst ...any) (*Totals, []any) {
	t := &Totals{}
	return t, append(dst, &t.Requests, &t.InputTokens, &t.OutputTokens, &t.CacheCreationTokens, &t.CacheReadTokens, &t.Cost)
}

func (t *Totals) finish() {
	t.TotalTokens = t.InputTokens + t.OutputTokens + t.CacheCreationTokens + t.CacheReadTokens
}

// eachRow runs a query in tx and calls fn for every row.
func eachRow(ctx context.Context, tx *sql.Tx, fn func(rows *sql.Rows) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// intoHour is how far the wall clock of x (in x's location) is into its hour.
func intoHour(x time.Time) time.Duration {
	_, off := x.Zone()
	return time.Duration((x.Unix()+int64(off))%3600)*time.Second + time.Duration(x.Nanosecond())
}

func sameWallHour(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd && a.Hour() == b.Hour()
}

// hourStart is the first instant of the wall-clock hour that contains x.
// Normally that is x cut to the hour; when the zone's offset changed inside that
// hour the hour begins at the change (the clock jumped into it) or before it (the
// clock was set back inside it).
func hourStart(x time.Time) time.Time {
	fl := x.Add(-intoHour(x))
	zs, _ := x.ZoneBounds()
	if zs.IsZero() || !fl.Before(zs) {
		return fl
	}
	if prev := zs.Add(-time.Nanosecond); sameWallHour(prev, x) {
		return prev.Add(-intoHour(prev))
	}
	return zs
}

// nextHour is the first instant after bucket start b at which the wall clock
// shows another hour.
func nextHour(b time.Time) time.Time {
	c := b.Add(time.Hour)
	fl := c.Add(-intoHour(c))
	zs, _ := c.ZoneBounds()
	switch {
	case zs.IsZero() || !zs.After(b) || !fl.Before(zs):
		return fl // no offset change inside the hour, or one on a whole hour
	case !sameWallHour(zs, b):
		return zs // the clock jumped forward out of b's hour
	}
	// The clock was set back inside b's hour: the hour lasts until the clock
	// leaves it again.
	return zs.Add(time.Hour - intoHour(zs))
}

// bucketStarts lists the starts of the day, hour or minute buckets that cover
// [start, end) in loc. Days follow the calendar of loc (23 or 25 hours across a
// DST change). Hours are wall-clock hours of loc, aligned bucket by bucket, so
// they stay on the clock across any offset change, whole-hour or not. A whole
// wall-clock hour that occurs twice is two buckets; an hour the clock is set
// back inside (a 30-minute change) is one longer bucket. Minutes are whole
// minutes of absolute time, which are the wall clock's in every zone (offsets
// are whole minutes): a minute that occurs twice is two buckets.
func bucketStarts(start, end time.Time, granularity string, loc *time.Location) []time.Time {
	s := start.In(loc)
	var out []time.Time
	switch granularity {
	case GranularityMinute:
		for b := s.Truncate(time.Minute); b.Before(end); b = b.Add(time.Minute) {
			out = append(out, b)
		}
		return out
	case GranularityHour:
		for b := hourStart(s); b.Before(end); b = nextHour(b) {
			out = append(out, b)
		}
		return out
	}
	y, m, d := s.Date()
	for i := 0; ; i++ {
		b := time.Date(y, m, d+i, 0, 0, 0, 0, loc)
		if !b.Before(end) {
			return out
		}
		out = append(out, b)
	}
}

// Trend returns the usage of teamID (and its descendants with subtree) in
// [start, end) per day, hour or minute of loc. Hourly and minute buckets are
// limited to MaxHourlyRange and MaxMinuteRange (CheckGranularity).
func (s *Service) Trend(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, start, end time.Time, granularity string, loc *time.Location) (*TrendResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	if err := CheckGranularity(granularity, start, end); err != nil {
		return nil, err
	}
	if loc == nil {
		loc = time.UTC
	}
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, subtree)
	if err != nil {
		return nil, err
	}
	starts := bucketStarts(start, end, granularity, loc)
	res := &TrendResult{Granularity: granularity, Timezone: loc.String(), Start: start.In(loc), End: end.In(loc), Buckets: make([]Bucket, len(starts))}
	bounds := make([]string, len(starts))
	for i, b := range starts {
		res.Buckets[i].Start = b
		bounds[i] = b.UTC().Format(time.RFC3339)
	}
	sums := make([]Totals, len(starts))
	err = s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		clear(sums)
		for i := 0; i < len(ids); i += ChunkSize {
			err := eachRow(ctx, tx, func(rows *sql.Rows) error {
				var idx int
				t, dst := scanTotals(&idx)
				if err := rows.Scan(dst...); err != nil {
					return err
				}
				if idx < 1 || idx > len(sums) {
					return fmt.Errorf("bucket %d out of range", idx)
				}
				sums[idx-1].add(*t)
				return nil
			}, trendQuery, pq.Array(ids[i:min(i+ChunkSize, len(ids))]), start, end, pq.Array(bounds))
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: trend: %w", err)
	}
	for i := range res.Buckets {
		res.Buckets[i].Totals = sums[i]
		res.Buckets[i].finish()
		res.Totals.add(res.Buckets[i].Totals)
	}
	res.Totals.finish()
	return res, nil
}

// Models returns the usage of teamID (and its descendants with subtree) in
// [start, end) per requested model.
func (s *Service) Models(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, start, end time.Time) (*ModelsResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, subtree)
	if err != nil {
		return nil, err
	}
	by := map[string]*Totals{}
	err = s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		clear(by)
		for i := 0; i < len(ids); i += ChunkSize {
			err := eachRow(ctx, tx, func(rows *sql.Rows) error {
				var model string
				t, dst := scanTotals(&model)
				if err := rows.Scan(dst...); err != nil {
					return err
				}
				if by[model] == nil {
					by[model] = &Totals{}
				}
				by[model].add(*t)
				return nil
			}, modelsQuery, pq.Array(ids[i:min(i+ChunkSize, len(ids))]), start, end)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: models: %w", err)
	}
	res := &ModelsResult{Start: start, End: end, Models: make([]ModelUsage, 0, len(by))}
	for model, t := range by {
		t.finish()
		res.Models = append(res.Models, ModelUsage{Model: model, Totals: *t})
		res.Totals.add(*t)
	}
	res.Totals.finish()
	sort.Slice(res.Models, func(i, j int) bool {
		a, b := res.Models[i], res.Models[j]
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.Model < b.Model
	})
	return res, nil
}
