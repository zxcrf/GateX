//go:build integration

// The rollup-only operations-report read (#180/#197): the same crafted dataset
// read with the switch off (raw usage_logs) and on (daily + hourly summaries
// only), asserting the four report interfaces answer row by row identically on
// a window the summaries cover. A half-hour zone is refused instead of falling
// back to the raw table.
package usage_test

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// bizPin rolls the clock every test of this file shares.
var bizPin = time.Date(2026, 3, 9, 6, 5, 0, 0, time.UTC)

// bizReportRowNullKey seeds one report row with a NULL api_key_id (the rollup
// must bucket it as 0). schema: gatex_0054 keeps api_key_id NOT NULL, so the test
// drops that first, as the rollup tests do.
func (e *env) bizReportRowNullKey(native int64, model string, requestID, firstTokenMs any, tok [4]int, cost float64, durationMs int, stream bool, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, request_id,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost,
  duration_ms, first_token_ms, stream, created_at)
VALUES ($1,NULL,$2,$3,$4,$5,$6,$7,$8,$9,$9,$10,$11,$12,$13)`,
		native, e.acct, model, requestID, tok[0], tok[1], tok[2], tok[3], cost, durationMs, firstTokenMs, stream, at)
	require.NoError(e.t, err)
}

// bizMoveMember relocates a member across teams with the gatex_0048 guard (the
// report reads the current membership, SCD Type 1).
func (e *env) bizMoveMember(m *domain.Member, toTeam int64) {
	e.t.Helper()
	ctx := context.Background()
	tx, err := e.db.BeginTx(ctx, nil)
	require.NoError(e.t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('gatex.allow_member_move', 'on', true)`)
	require.NoError(e.t, err)
	_, err = tx.ExecContext(ctx, `UPDATE gatex_members SET team_id = $2 WHERE id = $1`, m.ID, toTeam)
	require.NoError(e.t, err)
	require.NoError(e.t, tx.Commit())
}

// bizBuildRollup runs the real writer over the seeded history: every closed hour
// of [hourStart, hourEnd) and every Asia/Shanghai day of [dayStart, dayEnd).
func (e *env) bizBuildRollup(now, hourStart, hourEnd, dayStart, dayEnd time.Time) {
	e.t.Helper()
	ctx := context.Background()
	st := rollup.New(e.db.DB, rollup.Options{Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	if hourStart.Before(hourEnd) {
		_, err := st.RebuildHours(ctx, hourStart, hourEnd)
		require.NoError(e.t, err)
	}
	if dayStart.Before(dayEnd) {
		_, err := st.CompactDays(ctx, dayStart, dayEnd)
		require.NoError(e.t, err)
	}
}

// rollupRead is what one window answers through all four interfaces.
type rollupRead struct {
	Summary  *usage.BusinessSummaryResult
	Activity *usage.BusinessActivityResult
	Pivots   []*usage.BusinessPivotResult
	CSV      []string
	// SlicedCSV is the same dump under a models slicer (#200).
	SlicedCSV []string
	Stats     usage.BusinessPivotExportStats
}

// pivotQueries cover all six dimensions, a drilled level and the slicers of
// #200 — the last three narrow a level whose rows do not hold the sliced
// dimension, so both read paths must answer them identically.
var pivotQueries = pivotQueriesOf()

func pivotQueriesOf() []usage.BusinessPivotQuery {
	queries := []usage.BusinessPivotQuery{
		{Dims: []string{"dept", "user"}},
		{Dims: []string{"user", "model"}},
		{Dims: []string{"api_key", "model"}},
		{Dims: []string{"model", "task_category"}},
		{Dims: []string{"task_category", "model"}},
		{Dims: []string{"day", "dept"}},
		{Dims: []string{"day", "model"}, Level: 1, Filter: usage.BusinessPivotFilter{Day: "2026-03-07"}},
		// The slicers are promoted fields of an embedded struct, which a composite
		// literal cannot name: they are set on the value instead.
		{Dims: []string{"model", "day"}},
		{Dims: []string{"day", "user"}},
		{Dims: []string{"model"}},
	}
	queries[7].Models = []string{"m-a"}
	queries[8].Days = []string{"2026-03-07", "2026-03-08"}
	queries[9].TaskCategories = []string{"software"}
	return queries
}

// readAll answers every interface of one window with the switch as configured.
func readAll(t *testing.T, e *env, w usage.BusinessWindow) rollupRead {
	t.Helper()
	ctx := context.Background()
	sum, err := e.svc.BusinessSummary(ctx, bizPlatform(), w)
	require.NoError(t, err)
	act, err := e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	var pivots []*usage.BusinessPivotResult
	for _, q := range pivotQueries {
		pivots = append(pivots, pivotRead(t, e, bizPlatform(), w, q))
	}
	files, stats := exportZip(t, e, bizPlatform(), w, usage.BusinessPivotExportQuery{})
	return rollupRead{Summary: sum, Activity: act, Pivots: pivots, CSV: exportRows(t, files, stats), SlicedCSV: slicedRows(t, e, w), Stats: stats}
}

// exportRows is the CSV of an exported archive as one sortable string per row.
func exportRows(t *testing.T, files map[string][]byte, stats usage.BusinessPivotExportStats) []string {
	t.Helper()
	rows, _, _ := exportCSV(t, files, stats.CSVName)
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = strings.Join(r, "\x1f")
	}
	sort.Strings(out)
	return out
}

// slicedRows is the same dump narrowed to one model: the slice of #200 has to
// reach the CSV identically through both read paths.
func slicedRows(t *testing.T, e *env, w usage.BusinessWindow) []string {
	t.Helper()
	q := usage.BusinessPivotExportQuery{}
	q.Models = []string{"m-a"}
	files, stats := exportZip(t, e, bizPlatform(), w, q)
	return exportRows(t, files, stats)
}

// requireSameRead asserts two reads are identical row by row.
func requireSameRead(t *testing.T, raw, got rollupRead) {
	t.Helper()
	require.Equal(t, raw.Summary, got.Summary, "summary")
	require.Equal(t, raw.Activity, got.Activity, "activity")
	require.Len(t, got.Pivots, len(raw.Pivots))
	for i := range raw.Pivots {
		require.Equal(t, raw.Pivots[i], got.Pivots[i], "pivot %d (%v)", i, pivotQueries[i].Dims)
	}
	require.Equal(t, raw.Stats.Rows, got.Stats.Rows, "export row count")
	require.Equal(t, raw.CSV, got.CSV, "export csv rows")
	require.Equal(t, raw.SlicedCSV, got.SlicedCSV, "export csv rows of the sliced dump")
}

// seedRollupReport is the crafted dataset: two teams, four accounts (one with a
// NULL key), fractional NUMERIC costs, a non-streamed duration, a censored
// stream, every task bucket, rows straddling hour and day boundaries, and a
// member moved between teams after using the gateway.
func seedRollupReport(t *testing.T, e *env) {
	t.Helper()
	sh := bizLocation(t)
	at := func(day, hour, min, sec int) time.Time {
		return time.Date(2026, 3, day, hour, min, sec, 0, sh)
	}
	require.NoError(t, exec(e, `ALTER TABLE usage_logs ALTER COLUMN api_key_id DROP NOT NULL`))

	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	beta := e.team(root.ID, "beta")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	cy := e.person(beta.ID, "cy@x.co", "Cy")
	dee := e.person(beta.ID, "dee@x.co", "Dee")
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	deeKey := e.apiKey(dee.NativeUserID, "dee key", "sk-dee-abcdefghijklmnopqrstuvwxyz")
	e.bizApp(annKey, "console")

	// Day 6 (a whole day before the window): one labelled stream.
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", "r-sw", 100, [4]int{100, 20, 0, 0}, 0.0001234567, 1100, true, at(6, 9, 15, 0))
	e.bizTask("r-sw", annKey, "software", "software:debugging", at(6, 9, 15, 0))

	// Day 7: a labelled stream, a censored stream (no first token), an unlabelled
	// non-stream with a duration, and a stream on the last second of the day.
	e.bizReportRow(bob.NativeUserID, bobKey, "m-b", "r-day7", 200, [4]int{50, 12, 3, 7}, 1.0000000001, 1200, true, at(7, 8, 0, 0))
	e.bizTask("r-day7", bobKey, "software", "software:debugging", at(7, 8, 0, 0))
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", "r-cens", nil, [4]int{30, 0, 0, 0}, 0, 800, true, at(7, 12, 0, 0))
	e.bizReportRow(bob.NativeUserID, bobKey, "m-b", nil, nil, [4]int{20, 0, 0, 0}, 0, 400, false, at(7, 18, 30, 0))
	e.bizReportRow(cy.NativeUserID, cy.NativeUserID, "m-a", "r-unk", 150, [4]int{10, 15, 0, 0}, 0.5, 500, true, at(7, 23, 59, 59))
	e.bizTask("r-unk", cy.NativeUserID, "unknown", "unknown:unknown", at(7, 23, 59, 59))

	// Day 8: a NULL-key unknown stream just after midnight, a non-stream duration
	// at 03:30, a stream on the last second of the day, and an all-zero request.
	e.bizReportRowNullKey(dee.NativeUserID, "m-b", "r-nullkey", 50, [4]int{5, 10, 0, 0}, 0.25, 600, true, at(8, 0, 0, 1))
	e.bizTask("r-nullkey", deeKey, "unknown", "unknown:unknown", at(8, 0, 0, 1))
	e.bizReportRow(bob.NativeUserID, bobKey, "m-a", nil, nil, [4]int{7, 0, 0, 0}, 0, 900, false, at(8, 3, 30, 0))
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", "r-day8", 300, [4]int{40, 30, 2, 8}, 2.5000000003, 2000, true, at(8, 15, 59, 59))
	e.bizTask("r-day8", annKey, "software", "software:debugging", at(8, 15, 59, 59))
	e.bizReportRow(cy.NativeUserID, cy.NativeUserID, "m-b", "r-zero", nil, [4]int{0, 0, 0, 0}, 0, 0, false, at(8, 20, 0, 0))

	// Day 9 (today, partial): hourly closed hours, then the raw tail.
	e.bizReportRow(dee.NativeUserID, deeKey, "m-b", "r-today1", 120, [4]int{12, 11, 0, 0}, 0.0000000009, 700, true, at(9, 0, 0, 0))
	e.bizTask("r-today1", deeKey, "unknown", "unknown:unknown", at(9, 0, 0, 0))
	e.bizReportRow(cy.NativeUserID, cy.NativeUserID, "m-a", "r-today2", nil, [4]int{9, 0, 0, 0}, 0, 500, false, at(9, 1, 20, 0))
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", "r-settled", 90, [4]int{30, 10, 4, 0}, 0.75, 900, true, at(9, 4, 59, 59))
	// Raw tail: after the settled hour and before the window end.
	e.bizReportRow(bob.NativeUserID, bobKey, "m-b", "r-tail1", 60, [4]int{11, 10, 0, 0}, 0.125, 800, true, at(9, 5, 0, 1))
	e.bizReportRow(dee.NativeUserID, deeKey, "m-a", "r-tail2", nil, [4]int{6, 0, 0, 0}, 0, 700, false, at(9, 6, 10, 0))

	// SCD Type 1: bob used the gateway while in alpha, then moved to beta. The
	// report attributes all his usage to beta (current membership).
	e.bizMoveMember(bob, beta.ID)
}

func exec(e *env, query string, args ...any) error {
	_, err := e.db.Exec(query, args...)
	return err
}

func shanghaiMidnight(t *testing.T, y int, m time.Month, d int) time.Time {
	t.Helper()
	return time.Date(y, m, d, 0, 0, 0, 0, bizLocation(t))
}

// count runs a scalar COUNT and returns it.
func count(t *testing.T, e *env, query string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.db.QueryRow(query, args...).Scan(&n))
	return n
}

// TestBusinessFacetsFollowTheReadSource is the #200 candidate list under both
// sources: with the rollup read off the slicer panels must still offer what the
// raw table holds, because the pivot itself still reads that table then.
func TestBusinessFacetsFollowTheReadSource(t *testing.T) {
	e := newEnv(t)
	seedRollupReport(t, e)
	e.svc.SetNowForTest(func() time.Time { return bizPin })
	sh := bizLocation(t)
	w := bizWindow(sh, shanghaiMidnight(t, 2026, 3, 6), shanghaiMidnight(t, 2026, 3, 9))
	ctx := context.Background()

	// The raw source answers the raw table's own models and categories.
	e.svc.SetUsageRollupEnabled(false)
	raw, err := e.svc.BusinessFacets(ctx, bizPlatform(), w)
	require.NoError(t, err)
	require.Contains(t, raw.Models, "m-a")
	require.Contains(t, raw.TaskCategories, "software")
	require.NotContains(t, raw.Models, "", "an empty model is never a choice")

	// Once the summaries exist, the same list comes from them — identical here.
	e.bizBuildRollup(bizPin,
		time.Date(2026, 3, 5, 16, 0, 0, 0, time.UTC), time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC),
		shanghaiMidnight(t, 2026, 3, 6), shanghaiMidnight(t, 2026, 3, 9))
	e.svc.SetUsageRollupEnabled(true)
	rolled, err := e.svc.BusinessFacets(ctx, bizPlatform(), w)
	require.NoError(t, err)
	require.Equal(t, raw.Models, rolled.Models)
	require.Equal(t, raw.TaskCategories, rolled.TaskCategories)
}

func TestBusinessRollupReadMatchesRaw(t *testing.T) {
	e := newEnv(t)
	seedRollupReport(t, e)
	e.svc.SetNowForTest(func() time.Time { return bizPin })

	sh := bizLocation(t)
	// The newest hour whose rows had landed at bizPin (06:05 minus the 10m delay).
	settled := time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC)
	// Window A: Mar 7 00:00 Shanghai .. the last settled hour. Two complete days
	// (daily) and today's closed hours (hourly).
	wA := bizWindow(sh, shanghaiMidnight(t, 2026, 3, 7), settled)
	// Window B: a New York window over the 2026-03-08 spring-forward transition.
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	wB := bizWindow(ny, time.Date(2026, 3, 7, 0, 0, 0, 0, ny), settled)
	// Window C: a half-hour zone, which cannot bucket UTC hours locally.
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	wC := bizWindow(kolkata, time.Date(2026, 3, 8, 0, 0, 0, 0, kolkata), settled)

	// Raw baseline with the switch off.
	e.svc.SetUsageRollupEnabled(false)
	rawA, rawB := readAll(t, e, wA), readAll(t, e, wB)
	var teamID int64
	var teamPath string
	require.NoError(t, e.db.QueryRow(`SELECT id, path FROM gatex_teams WHERE code = 'alpha' AND deleted_at IS NULL`).
		Scan(&teamID, &teamPath))
	teamScope := usage.BusinessScope{TeamID: teamID, ActorScopePath: teamPath}
	rawTeam := pivotRead(t, e, teamScope, wA, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})

	// Populate the writer: hours from Mar 6 00:00 Shanghai, days Mar 6..8, so the
	// windows' closed slices are complete.
	e.bizBuildRollup(bizPin,
		time.Date(2026, 3, 5, 16, 0, 0, 0, time.UTC), time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC),
		shanghaiMidnight(t, 2026, 3, 6), shanghaiMidnight(t, 2026, 3, 9))

	// The windows' slices are actually populated: two complete days and today's
	// closed hours. (The planner's own tests prove they are the layers chosen.)
	var days, hours int64
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage
	  WHERE status = 'complete' AND granularity = 'day' AND bucket_start >= $1 AND bucket_start < $2`,
		shanghaiMidnight(t, 2026, 3, 7), shanghaiMidnight(t, 2026, 3, 9)).Scan(&days))
	require.EqualValues(t, 2, days, "Mar 7 and Mar 8 are complete days")
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage
	  WHERE status = 'complete' AND granularity = 'hour' AND bucket_start >= $1 AND bucket_start < $2`,
		time.Date(2026, 3, 8, 16, 0, 0, 0, time.UTC), time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC)).Scan(&hours))
	require.EqualValues(t, 13, hours, "today's closed hours before the settled cut")
	require.NotZero(t, count(t, e, `SELECT COUNT(*) FROM gatex_usage_daily`))
	require.NotZero(t, count(t, e, `SELECT COUNT(*) FROM gatex_usage_hourly`))

	e.svc.SetUsageRollupEnabled(true)
	_, err = e.svc.BusinessSummary(context.Background(), bizPlatform(), wC)
	require.ErrorIs(t, err, usage.ErrRollupWindowUnsupported,
		"a half-hour zone is refused, never served from usage_logs")
	_, err = e.svc.BusinessActivity(context.Background(), bizPlatform(), wC)
	require.ErrorIs(t, err, usage.ErrRollupWindowUnsupported)
	requireSameRead(t, rawA, readAll(t, e, wA))
	requireSameRead(t, rawB, readAll(t, e, wB))
	require.Equal(t, rawTeam, pivotRead(t, e, teamScope, wA, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}}),
		"team scope pivot reads the same rows")

	// A partial day coverage row is not trusted: its hours serve the day instead.
	// The answer still matches the raw read exactly.
	_, err = e.db.Exec(`UPDATE gatex_usage_rollup_coverage SET status = 'partial'
	  WHERE granularity = 'day' AND bucket_start = $1`, shanghaiMidnight(t, 2026, 3, 8))
	require.NoError(t, err)
	requireSameRead(t, rawA, readAll(t, e, wA))
	requireSameRead(t, rawB, readAll(t, e, wB))

	// A partial hour is a hole: rollup-only mode does not fall back to its raw
	// rows, so the answer loses exactly that hour and still answers with no error.
	partialHour := time.Date(2026, 3, 8, 20, 0, 0, 0, time.UTC) // 04:00-04:59 Shanghai, r-settled
	_, err = e.db.Exec(`UPDATE gatex_usage_rollup_coverage SET status = 'partial'
	  WHERE granularity = 'hour' AND bucket_start = $1`, partialHour)
	require.NoError(t, err)
	hole := readAll(t, e, wA)
	require.Less(t, hole.Summary.Totals.Requests, rawA.Summary.Totals.Requests,
		"the partial hour is not read from usage_logs")
	require.EqualValues(t, 1, rawA.Summary.Totals.Requests-hole.Summary.Totals.Requests,
		"only that hour's request is missing (r-settled, 04:59:59 Shanghai on Mar 9)")
}

// TestBusinessRollupReadMidBackfill: ten days of history, only the recent three
// backfilled. The unrebuilt seven days are holes and contribute nothing (they are
// never read from usage_logs); after the full backfill the four interfaces match
// the raw read exactly.
func TestBusinessRollupReadMidBackfill(t *testing.T) {
	e := newEnv(t)
	sh := bizLocation(t)
	require.NoError(t, exec(e, `ALTER TABLE usage_logs ALTER COLUMN api_key_id DROP NOT NULL`))
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	// Ten complete Asia/Shanghai days ending the day before the pinned today.
	start := shanghaiMidnight(t, 2026, 3, 8)
	for d := 0; d < 10; d++ {
		for h := 0; h < 3; h++ {
			at := start.AddDate(0, 0, d).Add(time.Duration(h*7) * time.Hour)
			e.bizReportRow(ann.NativeUserID, key, "m-a", nil, 100,
				[4]int{10 + d, 1 + h, 0, d}, float64(d+1)*0.000000001*float64(h)+0.0000000001, 600, true, at)
		}
	}

	pin := time.Date(2026, 3, 20, 6, 5, 0, 0, time.UTC)
	e.svc.SetNowForTest(func() time.Time { return pin })
	window := bizWindow(sh, start, start.AddDate(0, 0, 10))
	e.svc.SetUsageRollupEnabled(false)
	raw := readAll(t, e, window)

	// Backfill only the newest three days.
	dayEnd := start.AddDate(0, 0, 10)
	recent := start.AddDate(0, 0, 7)
	e.bizBuildRollup(pin,
		recent.UTC(), dayEnd.AddDate(0, 0, -1).UTC(),
		recent, dayEnd)
	e.svc.SetUsageRollupEnabled(true)
	// Rollup-only: the seven unrebuilt days are holes, so the totals cover only
	// the three backfilled days (3 rows a day) and nothing is read from the raw
	// table. The window itself is unchanged.
	partial := readAll(t, e, window)
	require.EqualValues(t, 9, partial.Summary.Totals.Requests)
	require.EqualValues(t, 9, partial.Summary.Totals.TTFTSamples)
	require.True(t, partial.Summary.Window.Start.Equal(window.Start))
	require.Len(t, partial.Activity.Daily, 10, "the elapsed days stay on the chart, the holes as zero bars")

	// Backfill the rest; the same window now reads entirely from the summaries.
	e.bizBuildRollup(pin, start.UTC(), recent.UTC(), start, recent)
	requireSameRead(t, raw, readAll(t, e, window))

	// Sanity: the seven earlier days now have daily coverage.
	var days int64
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage
	  WHERE granularity = 'day' AND status = 'complete' AND bucket_start >= $1 AND bucket_start < $2`,
		start, dayEnd).Scan(&days))
	require.EqualValues(t, 10, days)
}
