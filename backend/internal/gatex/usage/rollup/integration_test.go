//go:build integration

package rollup_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// clock is the pinned "now" of a fixture (the rollup refuses to write an hour or
// a day that has not closed, so every test pins the clock instead of waiting).
type clock struct{ at atomic.Pointer[time.Time] }

func (c *clock) Now() time.Time { return *c.at.Load() }
func (c *clock) Set(at time.Time) {
	v := at
	c.at.Store(&v)
}

type fixture struct {
	t    *testing.T
	db   *testharness.DB
	st   *rollup.Store
	clk  *clock
	acct int64
	seq  int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testharness.New(t)
	c := &clock{}
	f := &fixture{t: t, db: db, clk: c, seq: 0}
	f.st = rollup.New(db.DB, rollup.Options{Logger: quietLogger(), Now: c.Now})
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acc','anthropic','oauth') RETURNING id`).Scan(&f.acct))
	f.clk.Set(time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC))
	return f
}

func (f *fixture) user() int64 {
	f.t.Helper()
	f.seq++
	var id int64
	require.NoError(f.t, f.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1,'x') RETURNING id`,
		"u"+itoa(f.seq)+"@x.test").Scan(&id))
	return id
}

func (f *fixture) key(user int64) int64 {
	f.t.Helper()
	f.seq++
	var id int64
	require.NoError(f.t, f.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,'k') RETURNING id`,
		user, "sk-"+itoa(f.seq)).Scan(&id))
	return id
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// raw is one usage_logs row plus the optional response row that labels it.
type raw struct {
	user, key int64
	// keyNull inserts a NULL api_key_id (the FK allows it; only the test drops
	// the NOT NULL, to prove the rollup's 0 default).
	keyNull  bool
	model    string
	request  string
	tokens   [4]int64 // input, output, cache creation, cache read
	actual   string   // NUMERIC text, exact
	total    string
	acctCost *string
	acctRate *string
	stream   bool
	firstMs  *int
	duration *int
	at       time.Time
	macro    string // response row task_macro; empty = no response row
}

func (f *fixture) insertRaw(r raw) {
	f.t.Helper()
	var key any = r.key
	if r.keyNull {
		key = nil
	}
	var request any = r.request
	if r.request == "" {
		request = nil
	}
	if r.actual == "" {
		r.actual = "0"
	}
	if r.total == "" {
		r.total = "0"
	}
	var acctCost, acctRate any = nil, nil
	if r.acctCost != nil {
		acctCost = *r.acctCost
	}
	if r.acctRate != nil {
		acctRate = *r.acctRate
	}
	_, err := f.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, request_id,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost,
  account_stats_cost, account_rate_multiplier, stream, first_token_ms, duration_ms, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		r.user, key, f.acct, r.model, request,
		r.tokens[0], r.tokens[1], r.tokens[2], r.tokens[3], r.actual, r.total,
		acctCost, acctRate, r.stream, r.firstMs, r.duration, r.at)
	require.NoError(f.t, err)
	if r.macro != "" {
		_, err = f.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro)
VALUES ($1,$2,200,$3,$4)`, r.request, r.key, r.at, r.macro)
		require.NoError(f.t, err)
	}
}

// hourRow is one gatex_usage_hourly row as the assertions read it.
type hourRow struct {
	BucketHour   time.Time
	UserID       int64
	APIKeyID     int64
	Model        string
	TaskMacro    string
	Requests     int64
	Input        int64
	CacheCreate  int64
	CacheRead    int64
	Output       int64
	ActualCost   string
	TotalCost    string
	AccountCost  string
	UsageReqs    int64
	DecodeTokens int64
	DecodeMs     int64
	TTFTSumMs    float64
	TTFTSamples  int64
	TTFTCensored int64
	TTFTFast     int64
	TTFTSlow     int64
	DurationSum  int64
	DurationSamp int64
}

func (f *fixture) hours(start, end time.Time) []hourRow {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT bucket_hour, user_id, api_key_id, model, task_macro,
  requests, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens,
  actual_cost::text, total_cost::text, account_cost::text, usage_requests, decode_tokens, decode_ms,
  ttft_sum_ms, ttft_samples, ttft_censored, ttft_le_1000_count, ttft_gt_3000_count, duration_sum_ms, duration_samples
FROM gatex_usage_hourly WHERE bucket_hour >= $1 AND bucket_hour < $2
ORDER BY bucket_hour, user_id, api_key_id, model, task_macro`, start, end)
	require.NoError(f.t, err)
	defer func() { _ = rows.Close() }()
	out := []hourRow{}
	for rows.Next() {
		var h hourRow
		require.NoError(f.t, rows.Scan(&h.BucketHour, &h.UserID, &h.APIKeyID, &h.Model, &h.TaskMacro,
			&h.Requests, &h.Input, &h.CacheCreate, &h.CacheRead, &h.Output,
			&h.ActualCost, &h.TotalCost, &h.AccountCost, &h.UsageReqs, &h.DecodeTokens, &h.DecodeMs,
			&h.TTFTSumMs, &h.TTFTSamples, &h.TTFTCensored, &h.TTFTFast, &h.TTFTSlow, &h.DurationSum, &h.DurationSamp))
		out = append(out, h)
	}
	require.NoError(f.t, rows.Err())
	return out
}

func (f *fixture) coverage(granularity string, start, end time.Time) []rollup.Coverage {
	f.t.Helper()
	got, err := f.st.Coverage(context.Background(), granularity, start, end)
	require.NoError(f.t, err)
	return got
}

func ptr[T any](v T) *T { return &v }

var shanghai = mustLocation("Asia/Shanghai")

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, shanghai) }

func hourAt(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// Test 1: the 16 columns are the report's own figures — decimal costs, the
// account-rate cost, the unlabelled vs unknown buckets, a NULL api_key_id into
// the 0 grain, the censored TTFT and the zero-traffic coverage slice.
func TestHourlyRollupMatchesTheRawReport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The production schema keeps usage_logs.api_key_id NOT NULL; drop it here
	// only so a NULL row can prove the rollup's COALESCE(api_key_id, 0) grain.
	_, err := f.db.Exec(`ALTER TABLE usage_logs ALTER COLUMN api_key_id DROP NOT NULL`)
	require.NoError(t, err)

	u1, u2, u3 := f.user(), f.user(), f.user()
	k1, k2, k3 := f.key(u1), f.key(u2), f.key(u3)
	h := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", request: "r1",
		tokens: [4]int64{100, 20, 30, 40}, actual: "0.1234567891", total: "0.5",
		acctCost: ptr("0.4"), acctRate: ptr("1.5"), stream: true, firstMs: ptr(100), duration: ptr(1100),
		at: h.Add(5 * time.Minute), macro: "software"})
	f.insertRaw(raw{user: u1, key: k1, model: "m-a",
		at: h.Add(15 * time.Minute)})
	f.insertRaw(raw{user: u2, key: k2, model: "m-b", request: "r3",
		tokens: [4]int64{10, 5, 0, 0}, actual: "0", total: "0.25",
		stream: true, duration: ptr(500), at: h.Add(20 * time.Minute), macro: "unknown"})
	f.insertRaw(raw{user: u2, keyNull: true, model: "",
		tokens: [4]int64{7, 0, 0, 0}, actual: "0", total: "0", at: h.Add(40 * time.Minute)})
	// Not a latency sample (not streamed, output below the TPOT floor) but a
	// measured duration: the duration pair must still count it.
	f.insertRaw(raw{user: u3, key: k3, model: "m-c",
		tokens: [4]int64{1, 2, 0, 0}, actual: "0", total: "0",
		duration: ptr(300), at: h.Add(45 * time.Minute)})

	stats, err := f.st.RebuildHours(ctx, h, h.Add(2*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 5, stats.Rows)

	rows := f.hours(h, h.Add(2*time.Hour))
	require.Len(t, rows, 5)
	byGrain := map[string]hourRow{}
	for _, r := range rows {
		byGrain[itoa(int(r.UserID))+"/"+itoa(int(r.APIKeyID))+"/"+r.Model+"/"+r.TaskMacro] = r
	}
	software := byGrain[itoa(int(u1))+"/"+itoa(int(k1))+"/m-a/software"]
	unlabelled := byGrain[itoa(int(u1))+"/"+itoa(int(k1))+"/m-a/unlabelled"]
	unknown := byGrain[itoa(int(u2))+"/"+itoa(int(k2))+"/m-b/unknown"]
	nullKey := byGrain[itoa(int(u2))+"/0//unlabelled"]
	shortCall := byGrain[itoa(int(u3))+"/"+itoa(int(k3))+"/m-c/unlabelled"]
	rows = []hourRow{software, unlabelled, unknown, nullKey, shortCall}

	require.Equal(t, int64(u1), rows[0].UserID)
	require.Equal(t, int64(k1), rows[0].APIKeyID)
	require.Equal(t, "m-a", rows[0].Model)
	require.Equal(t, "software", rows[0].TaskMacro)
	require.Equal(t, int64(1), rows[0].Requests)
	require.Equal(t, int64(100), rows[0].Input)
	require.Equal(t, int64(30), rows[0].CacheCreate)
	require.Equal(t, int64(40), rows[0].CacheRead)
	require.Equal(t, int64(20), rows[0].Output)
	require.Equal(t, "0.1234567891", rows[0].ActualCost, "the decimal cost is kept to the last digit")
	require.Equal(t, "0.5000000000", rows[0].TotalCost)
	require.Equal(t, "0.6000000000", rows[0].AccountCost, "account_stats_cost * account_rate_multiplier")
	require.Equal(t, int64(1), rows[0].UsageReqs)
	require.Equal(t, int64(20), rows[0].DecodeTokens)
	require.Equal(t, int64(1000), rows[0].DecodeMs)
	require.Equal(t, 100.0, rows[0].TTFTSumMs)
	require.Equal(t, int64(1), rows[0].TTFTSamples)
	require.Zero(t, rows[0].TTFTCensored)
	require.Equal(t, int64(1100), rows[0].DurationSum)
	require.Equal(t, int64(1), rows[0].DurationSamp)

	// The same hour and key without a response row is the unlabelled bucket.
	require.Equal(t, "unlabelled", rows[1].TaskMacro)
	require.Equal(t, int64(1), rows[1].Requests)
	require.Zero(t, rows[1].UsageReqs)
	require.Equal(t, "0.0000000000", rows[1].AccountCost)

	// A labelled 'unknown' row is its own bucket, distinct from unlabelled.
	require.Equal(t, "unknown", rows[2].TaskMacro)
	require.Equal(t, int64(1), rows[2].TTFTSamples, "a stream without a first token is a sample")
	require.Equal(t, int64(1), rows[2].TTFTCensored, "…and a censored one (its TTFT is its duration)")
	require.Equal(t, 500.0, rows[2].TTFTSumMs)
	require.Zero(t, rows[2].DecodeMs, "no first token: no decode sample")
	require.Equal(t, "0.2500000000", rows[2].AccountCost, "no stats cost: the total cost is the account cost")
	require.Equal(t, int64(500), rows[2].DurationSum, "a duration is counted even without a decode sample")
	require.Equal(t, int64(1), rows[2].DurationSamp)

	// A NULL api_key_id and an empty model land on the 0 / '' grain.
	require.Zero(t, rows[3].APIKeyID)
	require.Equal(t, "", rows[3].Model)
	require.Equal(t, int64(7), rows[3].Input)
	require.Zero(t, rows[3].DurationSamp)

	// A short non-streamed call: no TPOT sample, but its duration counts.
	require.Zero(t, rows[4].DecodeMs)
	require.Equal(t, int64(2), rows[4].Output)
	require.Equal(t, int64(300), rows[4].DurationSum)
	require.Equal(t, int64(1), rows[4].DurationSamp)

	// The duration pair is the business board's own predicate
	// (businessSummaryCurrent: FILTER (WHERE ul.duration_ms > 0)), so a row-by-row
	// comparison of #180 cannot disagree with the summary.
	var rawDurSum, rawDurSamples int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(duration_ms::bigint) FILTER (WHERE duration_ms > 0), 0),
  COUNT(*) FILTER (WHERE duration_ms > 0) FROM usage_logs WHERE created_at >= $1 AND created_at < $2`,
		h, h.Add(2*time.Hour)).Scan(&rawDurSum, &rawDurSamples))
	var rollDurSum, rollDurSamples int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(duration_sum_ms), 0), COALESCE(SUM(duration_samples), 0)
  FROM gatex_usage_hourly WHERE bucket_hour >= $1 AND bucket_hour < $2`,
		h, h.Add(2*time.Hour)).Scan(&rollDurSum, &rollDurSamples))
	require.Equal(t, rawDurSum, rollDurSum)
	require.Equal(t, rawDurSamples, rollDurSamples)

	// Coverage: one row per hour, the empty second hour included.
	cov := f.coverage(rollup.GranularityHour, h, h.Add(2*time.Hour))
	require.Len(t, cov, 2)
	require.Equal(t, int64(5), cov[0].RowCount)
	require.Zero(t, cov[1].RowCount)
	require.Equal(t, "complete", cov[1].Status)
}

// Test 2: a rerun over unchanged raw data updates nothing (no dead tuple), and
// a late label fix only rewrites the affected row groups.
func TestHourlyRollupIsDifferential(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, k1 := f.user(), int64(0)
	k1 = f.key(u1)
	h := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", request: "r1",
		tokens: [4]int64{10, 1, 0, 0}, actual: "1", total: "1", at: h.Add(time.Minute)})

	first, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Inserted)
	require.Zero(t, first.Updated)

	second, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)
	require.Zero(t, second.Inserted, "nothing to insert")
	require.Zero(t, second.Updated, "IS DISTINCT FROM skips the unchanged row group")
	require.Zero(t, second.Deleted)

	// The response row arrives late: the same hour is now labelled, and the
	// unlabelled row group it used to be in must disappear.
	_, err = f.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro)
VALUES ('r1',$1,200,$2,'software')`, k1, h.Add(time.Minute))
	require.NoError(t, err)
	third, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, third.Inserted)
	require.EqualValues(t, 1, third.Deleted, "the stale unlabelled row group is removed")

	rows := f.hours(h, h.Add(time.Hour))
	require.Len(t, rows, 1)
	require.Equal(t, "software", rows[0].TaskMacro)
}

// Test 3: the retention guard refuses to zero (or unlabel) a slice the raw
// tables no longer cover, and force is the explicit override.
func TestHourlyRollupRetentionGuard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, k1 := f.user(), int64(0)
	k1 = f.key(u1)
	older := time.Date(2026, 3, 1, 5, 0, 0, 0, time.UTC)
	newer := older.Add(2 * time.Hour)
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", request: "r-old", tokens: [4]int64{1, 1, 0, 0},
		actual: "1", total: "1", at: older, macro: "software"})
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", request: "r-new", tokens: [4]int64{2, 2, 0, 0},
		actual: "2", total: "2", at: newer, macro: "software"})
	_, err := f.st.RebuildHours(ctx, older, newer.Add(time.Hour))
	require.NoError(t, err)

	// The raw rows of the older hour are gone (retention ran): rebuilding it
	// would zero it, so the guard refuses.
	_, err = f.db.Exec(`DELETE FROM usage_logs WHERE created_at < $1`, newer)
	require.NoError(t, err)
	_, err = f.st.RebuildHours(ctx, older, newer)
	require.ErrorIs(t, err, rollup.ErrBeforeRetention)
	require.Len(t, f.hours(older, older.Add(time.Hour)), 1, "the summary is untouched")

	// The task labels have their own floor: with the response rows pruned the
	// surviving labelled hour would be rewritten into the unlabelled bucket.
	_, err = f.db.Exec(`DELETE FROM gatex_response_ids WHERE created_at < $1`, newer.Add(time.Hour))
	require.NoError(t, err)
	_, err = f.st.RebuildHours(ctx, newer, newer.Add(time.Hour))
	require.ErrorIs(t, err, rollup.ErrBeforeRetention)

	// Force accepts the loss, and an already empty slice is always safe.
	forced, err := f.st.ForceRebuildHours(ctx, older, newer.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, forced.Rows, "the older hour is gone, the newer one survives")
	rows := f.hours(newer, newer.Add(time.Hour))
	require.Len(t, rows, 1)
	require.Equal(t, "unlabelled", rows[0].TaskMacro, "force accepts the label loss")
	_, err = f.st.RebuildHours(ctx, older, older.Add(time.Hour))
	require.NoError(t, err, "an already empty slice is safe to rebuild")
}

// Test 4: two writers of overlapping slices queue on the advisory locks instead
// of deadlocking, and the result is the same as a serial run.
func TestHourlyAndDailyWritersDoNotDeadlock(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, k1 := f.user(), int64(0)
	k1 = f.key(u1)
	base := day(2026, 3, 2)
	for i := 0; i < 24; i++ {
		f.insertRaw(raw{user: u1, key: k1, model: "m-a", tokens: [4]int64{int64(i + 1), 1, 0, 0},
			actual: "1", total: "1", at: base.Add(time.Duration(i) * time.Hour)})
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	wg.Add(4)
	go func() { defer wg.Done(); _, errs[0] = f.st.RebuildHours(ctx, base, base.Add(12*time.Hour)) }()
	go func() {
		defer wg.Done()
		_, errs[1] = f.st.RebuildHours(ctx, base.Add(6*time.Hour), base.Add(18*time.Hour))
	}()
	go func() { defer wg.Done(); _, errs[2] = f.st.CompactDays(ctx, base, base.AddDate(0, 0, 1)) }()
	go func() { defer wg.Done(); _, errs[3] = f.st.CompactDays(ctx, base, base.AddDate(0, 0, 1)) }()
	wg.Wait()
	for i, err := range errs {
		require.NoErrorf(t, err, "writer %d", i)
	}

	// Once settled, a serial rebuild reproduces exactly the same figures.
	var beforeSum int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(requests),0) FROM gatex_usage_hourly`).Scan(&beforeSum))
	require.EqualValues(t, 24, beforeSum)
	again, err := f.st.RebuildHours(ctx, base, base.Add(24*time.Hour))
	require.NoError(t, err)
	require.Zero(t, again.Inserted)
	require.Zero(t, again.Updated)
	require.Zero(t, again.Deleted)

	var dailyRows int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM gatex_usage_daily`).Scan(&dailyRows))
	require.Equal(t, 1, dailyRows)
	var dailySum int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(requests),0) FROM gatex_usage_daily`).Scan(&dailySum))
	require.EqualValues(t, 24, dailySum)
}

// Test 5: a rebuild creates the month partition it needs with the anti-bloat
// autovacuum setting, and the detach helper unmounts a month for archiving.
func TestPartitionsAreCreatedAndDetached(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, k1 := f.user(), int64(0)
	k1 = f.key(u1)
	// Three months before the clock: the migration only pre-creates the current
	// month and its neighbours.
	h := time.Date(2025, 12, 10, 8, 0, 0, 0, time.UTC)
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", tokens: [4]int64{1, 1, 0, 0}, actual: "1", total: "1", at: h})
	_, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)

	var options sql.NullString
	require.NoError(t, f.db.QueryRow(`SELECT array_to_string(reloptions, ',') FROM pg_class WHERE relname = 'gatex_usage_hourly_p202512'`).Scan(&options))
	require.Contains(t, options.String, "autovacuum_vacuum_scale_factor=0.02")

	detached, err := f.st.DetachMonth(ctx, rollup.GranularityHour, h)
	require.NoError(t, err)
	require.Equal(t, "gatex_usage_hourly_p202512", detached)
	var stillChild bool
	require.NoError(t, f.db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE c.relname = 'gatex_usage_hourly_p202512')`).Scan(&stillChild))
	require.False(t, stillChild, "the detached month is a standalone table now")
	var kept int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM gatex_usage_hourly_p202512`).Scan(&kept))
	require.Equal(t, 1, kept, "detach keeps the rows for archiving")
}

// Test 6: the two latency buckets (#199) count the same right-censored TTFT the
// table sums — the boundaries 1000 ms (fast) and 3000 ms (not slow), the
// censored sample's duration, a row without a TTFT sample, and the day
// compaction that sums the pair.
func TestHourlyRollupLatencyBuckets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1 := f.user()
	k1 := f.key(u1)
	h := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		first, duration int
		stream          bool
		model           string
	}{
		{1000, 1500, true, "m-a"},   // exactly 1000 ms: fast
		{1001, 2000, true, "m-a"},   // just above: neither bucket
		{3000, 4000, true, "m-a"},   // exactly 3000 ms: not slow
		{3001, 5000, true, "m-a"},   // just above: slow
		{0, 4000, true, "m-a"},      // censored: its duration (4000 ms) is the TTFT, slow
		{0, 500, false, "m-nosamp"}, // no TTFT sample at all: neither counter
	} {
		f.insertRaw(raw{user: u1, key: k1, model: c.model, tokens: [4]int64{1, 1, 0, 0},
			actual: "0", total: "0", stream: c.stream, firstMs: ptr(c.first), duration: ptr(c.duration),
			at: h.Add(time.Duration(i) * time.Minute)})
	}

	stats, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.Rows)

	rows := f.hours(h, h.Add(time.Hour))
	require.Len(t, rows, 2)
	sampled, unsampled := rows[0], rows[1]
	require.Equal(t, "m-a", sampled.Model)
	require.EqualValues(t, 5, sampled.TTFTSamples)
	require.EqualValues(t, 1, sampled.TTFTFast, "exactly 1000 ms is fast")
	require.EqualValues(t, 2, sampled.TTFTSlow, "3001 ms and the censored 4000 ms")
	require.EqualValues(t, 1, sampled.TTFTCensored)
	require.Zero(t, unsampled.TTFTSamples)
	require.Zero(t, unsampled.TTFTFast)
	require.Zero(t, unsampled.TTFTSlow, "a row without a TTFT sample fills neither bucket")

	// The pair is the raw report's own predicate over usage_logs.
	var rawFast, rawSlow int64
	require.NoError(t, f.db.QueryRow(`SELECT
  COUNT(*) FILTER (WHERE (CASE WHEN first_token_ms > 0 THEN first_token_ms::float8
                               WHEN stream AND duration_ms > 0 THEN duration_ms::float8 END) <= 1000),
  COUNT(*) FILTER (WHERE (CASE WHEN first_token_ms > 0 THEN first_token_ms::float8
                               WHEN stream AND duration_ms > 0 THEN duration_ms::float8 END) > 3000)
FROM usage_logs WHERE created_at >= $1 AND created_at < $2`, h, h.Add(time.Hour)).Scan(&rawFast, &rawSlow))
	require.EqualValues(t, rawFast, sampled.TTFTFast)
	require.EqualValues(t, rawSlow, sampled.TTFTSlow)

	// A rerun over unchanged data writes nothing (the new columns are inside the
	// IS DISTINCT FROM row).
	again, err := f.st.RebuildHours(ctx, h, h.Add(time.Hour))
	require.NoError(t, err)
	require.Zero(t, again.Inserted)
	require.Zero(t, again.Updated)
	require.Zero(t, again.Deleted)

	// The day compaction sums the pair and is idempotent too.
	d := day(2026, 3, 2)
	days, err := f.st.CompactDays(ctx, d, d.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.EqualValues(t, 2, days.Rows)
	var fast, slow int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(ttft_le_1000_count), 0), COALESCE(SUM(ttft_gt_3000_count), 0)
FROM gatex_usage_daily WHERE bucket_day = $1`, d).Scan(&fast, &slow))
	require.EqualValues(t, 1, fast)
	require.EqualValues(t, 2, slow)
	recompact, err := f.st.CompactDays(ctx, d, d.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.Zero(t, recompact.Inserted)
	require.Zero(t, recompact.Updated)
	require.Zero(t, recompact.Deleted)
}

func TestDayCompactionCompressesTheClosedDayOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, k1 := f.user(), int64(0)
	k1 = f.key(u1)
	d := day(2026, 3, 3)
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", request: "r1",
		tokens: [4]int64{10, 2, 0, 0}, actual: "1.5", total: "2", stream: true, firstMs: ptr(10), duration: ptr(1010),
		at: d.Add(23*time.Hour + 30*time.Minute), macro: "software"})
	f.insertRaw(raw{user: u1, key: k1, model: "m-a", tokens: [4]int64{5, 0, 0, 0}, actual: "0", total: "0", at: d})

	stats, err := f.st.CompactDays(ctx, d, d.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.Equal(t, 1, stats.Slices)
	require.EqualValues(t, 2, stats.Rows, "one labelled group and one unlabelled group")

	var requests, tokens, labels int
	var cost, account string
	require.NoError(t, f.db.QueryRow(`SELECT SUM(requests), SUM(input_tokens), COUNT(*), SUM(actual_cost)::text, SUM(account_cost)::text
FROM gatex_usage_daily WHERE bucket_day = $1`, d).Scan(&requests, &tokens, &labels, &cost, &account))
	require.Equal(t, 2, requests)
	require.Equal(t, 15, tokens)
	require.Equal(t, 2, labels)
	require.Equal(t, "1.5000000000", cost)
	require.Equal(t, "2.0000000000", account, "no stats cost: account_cost is the total cost")

	// The daily rows are the hourly rows summed: the single-writer invariant.
	again, err := f.st.CompactDays(ctx, d, d.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.Zero(t, again.Inserted)
	require.Zero(t, again.Updated)

	cov := f.coverage(rollup.GranularityDay, d, d.AddDate(0, 0, 1))
	require.Len(t, cov, 1)
	require.Equal(t, "complete", cov[0].Status)
	require.NotNil(t, cov[0].ReconciledAt)

	// Today is still being written: the daily layer refuses it.
	_, err = f.st.CompactDays(ctx, day(2026, 3, 5), day(2026, 3, 6))
	require.ErrorIs(t, err, rollup.ErrOpenDay)
}
