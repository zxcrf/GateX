//go:build integration

package rollup_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
	"github.com/Wei-Shaw/sub2api/migrations"
)

// #190: gatex_0054 laid out the first hourly partitions in the session time
// zone, so a +08 deployment produced bounds 8 hours early and the write
// engine's exact UTC months could no longer be created (partition overlap).
// gatex_0055 repairs those partitions; these tests replay the broken
// environments on a real PostgreSQL and prove the repair is timezone-free,
// lossless and a no-op where the layout is already correct.

const (
	rollupTablesMigration = "gatex_0054_usage_rollup_tables.sql"
	partitionRepairMig    = "gatex_0055_fix_usage_hourly_partition_bounds.sql"

	partitionBoundRe  = `FROM \('([^']+)'\) TO \('([^']+)'\)`
	partitionNameRe   = `^gatex_usage_hourly_p([0-9]{6})$`
	gapf              = "autovacuum_vacuum_scale_factor=0.02"
	shanghaiSessionTZ = "Asia/Shanghai"
	newYorkSessionTZ  = "America/New_York"
)

// execInZone runs one migration file in a transaction whose session time zone
// is zone, mimicked with a transaction-local SET LOCAL. It returns the session
// time zone before and after, so a test can prove the zone did not leak.
func execInZone(t *testing.T, db *sql.DB, sqlText, zone string) (string, string) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	var before string
	require.NoError(t, conn.QueryRowContext(ctx, "SHOW timezone").Scan(&before))

	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL timezone = '%s'", zone))
	require.NoError(t, err)
	var inside string
	require.NoError(t, tx.QueryRowContext(ctx, "SHOW timezone").Scan(&inside))
	require.Equalf(t, zone, inside, "the migration must run in the %s session", zone)
	_, err = tx.ExecContext(ctx, sqlText)
	require.NoErrorf(t, err, "apply migration in %s", zone)
	require.NoError(t, tx.Commit())

	var after string
	require.NoError(t, conn.QueryRowContext(ctx, "SHOW timezone").Scan(&after))
	require.Equal(t, before, after, "the migration must not leak its session time zone")
	return before, after
}

func applyMigrationInZone(t *testing.T, db *sql.DB, file, zone string) {
	t.Helper()
	content, err := migrations.FS.ReadFile(file)
	require.NoError(t, err)
	execInZone(t, db, strings.TrimSpace(string(content)), zone)
}

type hourlyPart struct {
	name    string
	lo, hi  time.Time
	oid     int64
	options string
}

// hourlyParts reads every hourly partition with its bound as an absolute
// instant; the cast runs in the database, so the Go side never parses a
// timezone-dependent string itself.
func hourlyParts(t *testing.T, db *sql.DB) []hourlyPart {
	t.Helper()
	rows, err := db.Query(`SELECT c.relname,
       (regexp_match(pg_get_expr(c.relpartbound, c.oid), $1))[1]::timestamptz,
       (regexp_match(pg_get_expr(c.relpartbound, c.oid), $1))[2]::timestamptz,
       c.oid::bigint,
       COALESCE(array_to_string(c.reloptions, ','), '')
  FROM pg_inherits i
  JOIN pg_class c ON c.oid = i.inhrelid
 WHERE i.inhparent = 'gatex_usage_hourly'::regclass
 ORDER BY 1`, partitionBoundRe)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []hourlyPart
	for rows.Next() {
		var p hourlyPart
		require.NoError(t, rows.Scan(&p.name, &p.lo, &p.hi, &p.oid, &p.options))
		out = append(out, p)
	}
	require.NoError(t, rows.Err())
	return out
}

func dropHourlyPartitions(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
 WHERE i.inhparent = 'gatex_usage_hourly'::regclass`)
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	for _, name := range names {
		_, err := db.Exec("DROP TABLE " + name)
		require.NoErrorf(t, err, "drop partition %s", name)
	}
	return names
}

func partitionName(month time.Time) string {
	return "gatex_usage_hourly_p" + month.Format("200601")
}

// expectedBounds is the UTC month a partition name promises.
func expectedBounds(t *testing.T, name string) (time.Time, time.Time) {
	t.Helper()
	m := regexp.MustCompile(partitionNameRe).FindStringSubmatch(name)
	require.NotNilf(t, m, "not an hourly month partition: %s", name)
	y, err := strconv.Atoi(m[1][:4])
	require.NoError(t, err)
	mo, err := strconv.Atoi(m[1][4:])
	require.NoError(t, err)
	lo := time.Date(y, time.Month(mo), 1, 0, 0, 0, 0, time.UTC)
	return lo, lo.AddDate(0, 1, 0)
}

func assertHourlyPartitionsAligned(t *testing.T, parts []hourlyPart) {
	t.Helper()
	require.NotEmpty(t, parts)
	for _, p := range parts {
		lo, hi := expectedBounds(t, p.name)
		require.Equalf(t, lo, p.lo.UTC(), "%s lower bound must be the UTC month start", p.name)
		require.Equalf(t, hi, p.hi.UTC(), "%s upper bound must be the next UTC month start", p.name)
		require.Containsf(t, p.options, gapf, "%s keeps the anti-bloat autovacuum setting", p.name)
	}
}

// hourlyRows is the full row content in a session-time-zone-independent order,
// used to prove a repair loses nothing.
func hourlyRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT to_char(bucket_hour AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || '|' || user_id || '|' || requests
  FROM gatex_usage_hourly ORDER BY 1`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

// hourlyPlacement says which partition each row currently lives in.
func hourlyPlacement(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT to_char(bucket_hour AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || '|' || user_id, tableoid::regclass::text
  FROM gatex_usage_hourly ORDER BY 1`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var key, part string
		require.NoError(t, rows.Scan(&key, &part))
		out[key] = part
	}
	require.NoError(t, rows.Err())
	return out
}

func insertHourly(t *testing.T, db *sql.DB, at time.Time, user, requests int64) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO gatex_usage_hourly (bucket_hour, user_id, requests) VALUES ($1, $2, $3)`,
		at, user, requests)
	require.NoError(t, err)
}

func hourKey(at time.Time, user int64) string {
	return at.UTC().Format("2006-01-02 15:04:05") + "|" + strconv.FormatInt(user, 10)
}

// currentUTCMonth is the first day of the real current UTC month, the anchor
// gatex_0054 uses for the months it pre-creates.
func currentUTCMonth() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Scenario 1: a fresh +08 deployment. gatex_0054 lays the four hourly months
// out 8 hours early; gatex_0055 realigns them to exact UTC months with the
// autovacuum setting, and the engine can then rebuild the previous, current and
// next month without a partition overlap.
func TestHourlyPartitionRepairInShanghaiSession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	dropHourlyPartitions(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, rollupTablesMigration, shanghaiSessionTZ)

	cur := currentUTCMonth()
	next := cur.AddDate(0, 1, 0)

	// Reproduction: every pre-created hourly partition starts 8 hours early.
	broken := hourlyParts(t, f.db.DB)
	require.Len(t, broken, 4)
	for _, p := range broken {
		lo, hi := expectedBounds(t, p.name)
		require.Equalf(t, lo.Add(-8*time.Hour), p.lo.UTC(), "%s is 8h early before the repair", p.name)
		require.Equalf(t, hi.Add(-8*time.Hour), p.hi.UTC(), "%s is 8h early before the repair", p.name)
	}

	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)
	repaired := hourlyParts(t, f.db.DB)
	require.Len(t, repaired, 4)
	assertHourlyPartitionsAligned(t, repaired)

	// The engine now walks across the previous, current and next month without
	// hitting "partition ... would overlap".
	u := f.user()
	k := f.key(u)
	f.clk.Set(time.Now().UTC())
	prevLastHour := cur.Add(-time.Hour)
	f.insertRaw(raw{user: u, key: k, model: "m", tokens: [4]int64{1, 1, 0, 0},
		actual: "1", total: "1", at: prevLastHour})
	_, err := f.st.RebuildHours(ctx, prevLastHour, cur)
	require.NoError(t, err, "previous month")

	f.insertRaw(raw{user: u, key: k, model: "m", tokens: [4]int64{1, 1, 0, 0},
		actual: "1", total: "1", at: cur})
	_, err = f.st.RebuildHours(ctx, cur, cur.Add(time.Hour))
	require.NoError(t, err, "current month")

	f.clk.Set(next.Add(48 * time.Hour))
	f.insertRaw(raw{user: u, key: k, model: "m", tokens: [4]int64{1, 1, 0, 0},
		actual: "1", total: "1", at: next})
	_, err = f.st.RebuildHours(ctx, next, next.Add(time.Hour))
	require.NoError(t, err, "next month")

	assertHourlyPartitionsAligned(t, hourlyParts(t, f.db.DB))
	var requests int64
	require.NoError(t, f.db.QueryRow(`SELECT COALESCE(SUM(requests), 0) FROM gatex_usage_hourly`).Scan(&requests))
	require.EqualValues(t, 3, requests)
	require.Equal(t, partitionName(prevLastHour), hourlyPlacement(t, f.db.DB)[hourKey(prevLastHour, u)])
	require.Equal(t, partitionName(next), hourlyPlacement(t, f.db.DB)[hourKey(next, u)])
}

// Scenario 2: a +08 database that already took damage. A row whose UTC month is
// the previous month lives in the wrongly built current-month partition, and the
// previous month has no partition at all. The repair must create that month from
// the stashed rows' own UTC month, move the row, lose nothing, and be idempotent.
func TestHourlyPartitionRepairRestoresCrossMonthRows(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, rollupTablesMigration, shanghaiSessionTZ)

	cur := currentUTCMonth()
	prev, next := cur.AddDate(0, -1, 0), cur.AddDate(0, 1, 0)
	// The previous month's partition never existed: the row below landed in the
	// current-month partition 8 hours early.
	_, err := f.db.Exec("DROP TABLE " + partitionName(prev))
	require.NoError(t, err)

	prevCross := cur.Add(-4 * time.Hour) // previous month 20:00Z, still inside the bad current partition
	mid := cur.AddDate(0, 0, 9).Add(12 * time.Hour)
	nextCross := next.AddDate(0, 0, 1).Add(3 * time.Hour)
	insertHourly(t, f.db.DB, prevCross, 101, 7)
	insertHourly(t, f.db.DB, mid, 102, 2)
	insertHourly(t, f.db.DB, nextCross, 103, 3)
	require.Equal(t, partitionName(cur), hourlyPlacement(t, f.db.DB)[hourKey(prevCross, 101)],
		"the cross-month row starts in the wrongly built current-month partition")

	before := hourlyRows(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)

	repaired := hourlyParts(t, f.db.DB)
	assertHourlyPartitionsAligned(t, repaired)
	require.Equal(t, before, hourlyRows(t, f.db.DB), "every stashed row is restored")

	names := make([]string, 0, len(repaired))
	for _, p := range repaired {
		names = append(names, p.name)
	}
	require.Contains(t, names, partitionName(prev), "the missing previous month is created from the stashed rows")
	placement := hourlyPlacement(t, f.db.DB)
	require.Equal(t, partitionName(prev), placement[hourKey(prevCross, 101)])
	require.Equal(t, partitionName(cur), placement[hourKey(mid, 102)])
	require.Equal(t, partitionName(next), placement[hourKey(nextCross, 103)])

	// Rerunning the repair on a healed database changes nothing at all.
	beforeRun := hourlyParts(t, f.db.DB)
	beforeRows := hourlyRows(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)
	require.Equal(t, beforeRun, hourlyParts(t, f.db.DB), "the second run is a strict no-op")
	require.Equal(t, beforeRows, hourlyRows(t, f.db.DB))
}

// Scenario 3: a negative-offset deployment (America/New_York) shifts the
// partitions later, so a row at the start of the next UTC month lives in the
// current-month partition. With the next month's partition dropped, the repair
// must recreate it from the stashed rows and realign everything to UTC.
func TestHourlyPartitionRepairWithNegativeOffset(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, rollupTablesMigration, newYorkSessionTZ)

	cur := currentUTCMonth()
	next := cur.AddDate(0, 1, 0)

	broken := hourlyParts(t, f.db.DB)
	require.NotEmpty(t, broken)
	for _, p := range broken {
		lo, _ := expectedBounds(t, p.name)
		require.Truef(t, p.lo.UTC().After(lo), "%s starts later than UTC before the repair", p.name)
	}
	_, err := f.db.Exec("DROP TABLE " + partitionName(next))
	require.NoError(t, err)

	cross := next.Add(2 * time.Hour) // next UTC month 02:00Z, inside the bad current partition
	insertHourly(t, f.db.DB, cross, 201, 5)
	require.Equal(t, partitionName(cur), hourlyPlacement(t, f.db.DB)[hourKey(cross, 201)])

	before := hourlyRows(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, partitionRepairMig, newYorkSessionTZ)

	repaired := hourlyParts(t, f.db.DB)
	assertHourlyPartitionsAligned(t, repaired)
	require.Len(t, repaired, 4)
	require.Equal(t, before, hourlyRows(t, f.db.DB))
	require.Equal(t, partitionName(next), hourlyPlacement(t, f.db.DB)[hourKey(cross, 201)],
		"the cross-month row moves into the recreated next-month partition")
}

// Scenario 4a: a UTC deployment is already correct. The repair must not drop or
// rewrite anything (same partition OIDs, same rows), even when it runs from a
// +08 session.
func TestHourlyPartitionRepairLeavesUTCPartitionsAlone(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, rollupTablesMigration, "UTC")
	assertHourlyPartitionsAligned(t, hourlyParts(t, f.db.DB))

	insertHourly(t, f.db.DB, currentUTCMonth().AddDate(0, 0, 3).Add(10*time.Hour), 301, 4)
	beforeParts := hourlyParts(t, f.db.DB)
	beforeRows := hourlyRows(t, f.db.DB)

	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)
	require.Equal(t, beforeParts, hourlyParts(t, f.db.DB), "same partitions, same OIDs: nothing was recreated")
	require.Equal(t, beforeRows, hourlyRows(t, f.db.DB))
}

// Scenario 4b: an operator already repaired a +08 database by hand with explicit
// UTC literals. The migration must detect that as correct and stay a no-op.
func TestHourlyPartitionRepairNoOpOnHandFixedShanghaiPartitions(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)

	cur := currentUTCMonth()
	var ddl strings.Builder
	for _, m := range []time.Time{cur.AddDate(0, -1, 0), cur, cur.AddDate(0, 1, 0)} {
		next := m.AddDate(0, 1, 0)
		fmt.Fprintf(&ddl,
			"CREATE TABLE %s PARTITION OF gatex_usage_hourly FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00');\n",
			partitionName(m), m.Format("2006-01-02"), next.Format("2006-01-02"))
		fmt.Fprintf(&ddl, "ALTER TABLE %s SET (autovacuum_vacuum_scale_factor = 0.02);\n", partitionName(m))
	}
	execInZone(t, f.db.DB, ddl.String(), shanghaiSessionTZ)
	assertHourlyPartitionsAligned(t, hourlyParts(t, f.db.DB))

	insertHourly(t, f.db.DB, cur.AddDate(0, 0, 5), 401, 6)
	beforeParts := hourlyParts(t, f.db.DB)
	beforeRows := hourlyRows(t, f.db.DB)

	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)
	require.Equal(t, beforeParts, hourlyParts(t, f.db.DB))
	require.Equal(t, beforeRows, hourlyRows(t, f.db.DB))
}

// The engine's own DDL stays UTC-correct in a non-UTC session: creating the
// partitions it needs through a rebuild must not reintroduce the shifted
// bounds the migration just repaired.
func TestEnginePartitionDDLIsSessionTimezoneIndependent(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, rollupTablesMigration, shanghaiSessionTZ)
	applyMigrationInZone(t, f.db.DB, partitionRepairMig, shanghaiSessionTZ)

	// Rebuild a month far enough back that its partition does not exist yet,
	// from a session pinned to a non-UTC zone.
	u := f.user()
	k := f.key(u)
	ctx := context.Background()
	target := currentUTCMonth().AddDate(0, -4, 0).Add(9 * time.Hour)
	f.clk.Set(time.Now().UTC())
	f.insertRaw(raw{user: u, key: k, model: "m", tokens: [4]int64{1, 1, 0, 0},
		actual: "1", total: "1", at: target})
	// A dedicated pool whose sessions default to +08: the engine's own DDL must
	// keep writing exact UTC bounds.
	dsn, err := url.Parse(f.db.DSN)
	require.NoError(t, err)
	query := dsn.Query()
	query.Set("timezone", "Asia/Shanghai")
	dsn.RawQuery = query.Encode()
	tzDB, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	defer func() { _ = tzDB.Close() }()
	require.NoError(t, tzDB.PingContext(ctx))
	store := rollup.New(tzDB, rollup.Options{Now: f.clk.Now})
	_, err = store.RebuildHours(ctx, target, target.Add(time.Hour))
	require.NoError(t, err)

	parts := hourlyParts(t, f.db.DB)
	assertHourlyPartitionsAligned(t, parts)
	var found bool
	for _, p := range parts {
		if p.name == partitionName(target) {
			found = true
		}
	}
	require.True(t, found, "the rebuild created the partition it needed")
}

// Rework #1 of #190: the expected upper bound is a UTC calendar month. Adding
// interval '1 month' directly to a TIMESTAMPTZ resolves the month in the
// session zone, which in America/New_York lands on 2026-03-28T23:00Z for March
// and one hour off for November. Correctly aligned partitions of both DST
// transition months must therefore be recognised as correct and left alone.
func TestHourlyPartitionRepairNoOpAcrossDSTMonths(t *testing.T) {
	f := newFixture(t)
	dropHourlyPartitions(t, f.db.DB)

	// 2026-03-08 spring-forward and 2026-11-01 fall-back: the two months whose
	// session-zone month arithmetic the old expression got wrong.
	months := []time.Time{
		time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
	}
	var ddl strings.Builder
	for _, m := range months {
		fmt.Fprintf(&ddl,
			"CREATE TABLE %s PARTITION OF gatex_usage_hourly FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00');\n",
			partitionName(m), m.Format("2006-01-02"), m.AddDate(0, 1, 0).Format("2006-01-02"))
		fmt.Fprintf(&ddl, "ALTER TABLE %s SET (autovacuum_vacuum_scale_factor = 0.02);\n", partitionName(m))
	}
	execInZone(t, f.db.DB, ddl.String(), newYorkSessionTZ)
	assertHourlyPartitionsAligned(t, hourlyParts(t, f.db.DB))

	insertHourly(t, f.db.DB, months[0].AddDate(0, 0, 9).Add(12*time.Hour), 501, 8)
	insertHourly(t, f.db.DB, months[1].AddDate(0, 0, 9).Add(12*time.Hour), 502, 9)

	beforeParts := hourlyParts(t, f.db.DB)
	beforeRows := hourlyRows(t, f.db.DB)
	applyMigrationInZone(t, f.db.DB, partitionRepairMig, newYorkSessionTZ)

	require.Equal(t, beforeParts, hourlyParts(t, f.db.DB),
		"UTC-aligned March/November partitions must not be rebuilt in a negative-offset session")
	require.Equal(t, beforeRows, hourlyRows(t, f.db.DB))
}
