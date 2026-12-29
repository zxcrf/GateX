// Package rollup is the write side of the GateX usage report (#179): two
// derived, rebuildable summaries of usage_logs + gatex_response_ids and the
// watermarks that say which time slices of them are complete.
//
//	gatex_usage_hourly  closed UTC hours, per user/key/model/task macro
//	gatex_usage_daily   closed Asia/Shanghai days, compressed from the hourly
//	                    table by CompactDays (single writer: the hourly pass
//	                    never touches it)
//	gatex_usage_rollup_coverage
//	                    one row per covered slice, empty slices included
//
// Truth stays in the raw tables: every slice can be rebuilt at any time, so a
// missed run, a crash mid-write or a changed label is repaired by rebuilding
// the slice rather than by patching it. The writes are differential MVCC
// upserts under advisory locks — never TRUNCATE, never DELETE+INSERT of a whole
// slice — so a rebuild never blocks a reader and an unchanged slice creates no
// dead tuples.
//
// The package owns the SQL and the locks; the schedule wiring and the cold-start
// backfill enqueue live in gatex (jobs_wiring.go), so nothing here imports the
// job queue.
package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// The two fact tables and the granularity names of the coverage table.
const (
	GranularityHour = "hour"
	GranularityDay  = "day"

	hourlyTable    = "gatex_usage_hourly"
	dailyTable     = "gatex_usage_daily"
	coverageTable  = "gatex_usage_rollup_coverage"
	bootstrapTable = "gatex_usage_rollup_bootstrap"
)

// Advisory lock classes: the (classid, objid) two-key form, objid being the UTC
// epoch day of the slice. Writers lock every day their range touches in
// ascending order, so two overlapping passes queue instead of deadlocking, and
// a day pass locks the hour class before the day class — one global order.
const (
	hourLockClass int32 = 0x47585248 // "GXRH"
	dayLockClass  int32 = 0x47585244 // "GXRD"
)

// Errors a caller has to tell apart (the wiring logs them, the tests assert
// them).
var (
	// ErrMisaligned: the range does not start and end on the granularity's own
	// boundary (a UTC hour, an Asia/Shanghai midnight).
	ErrMisaligned = errors.New("rollup: range is not aligned to its bucket boundary")
	// ErrEmptyRange: the range is empty or reversed.
	ErrEmptyRange = errors.New("rollup: empty range")
	// ErrOpenHour: the range reaches into the hour still being written.
	ErrOpenHour = errors.New("rollup: range reaches an hour that has not closed")
	// ErrOpenDay: the range reaches into today (Asia/Shanghai), which is still
	// being written and belongs to the hourly layer alone.
	ErrOpenDay = errors.New("rollup: range reaches a day that has not closed")
	// ErrBeforeRetention: the range starts before the raw tables still hold
	// data, and rebuilding it would zero or degrade the summary the retention
	// already removed from the source. Force rebuilds anyway.
	ErrBeforeRetention = errors.New("rollup: range starts before the raw retention floor")
	// ErrUnknownTable names a detach of a table this package does not own.
	ErrUnknownTable = errors.New("rollup: unknown rollup table")
)

// AsiaShanghai is the reporting zone of the product (the day grain of the
// operations report, docs/gatex/design/job-queue.md §5.2). It has no DST, so a
// day is always 24 hours and an hour bucket is never repeated or skipped.
var AsiaShanghai = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic("rollup: Asia/Shanghai is missing from the time zone database: " + err.Error())
	}
	return loc
}()

// Options configures a Store. The zero value is usable: the system clock and
// the discard logger.
type Options struct {
	// Logger receives the structural log lines of a rebuild, a compaction, a
	// partition detach and the bootstrap claim.
	Logger *slog.Logger
	// Now is the clock; tests replace it to pin "the last closed hour" and
	// "today" (Asia/Shanghai).
	Now func() time.Time
}

// Store reads the raw tables and maintains the rollup tables.
type Store struct {
	db  *sql.DB
	log *slog.Logger
	now func() time.Time
}

// New builds a Store. A nil database is a programming error, not a runtime
// state: the module only builds one when it has a database.
func New(db *sql.DB, opt Options) *Store {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.DiscardHandler)
	}
	return &Store{db: db, log: opt.Logger, now: opt.Now}
}

// Stats is what one pass did, for the structured log and the calibration line
// of the daily reconcile: Slices coverage rows written, Rows row groups the
// slices hold afterwards, Deleted row groups the source no longer has, and the
// request totals before and after (a non-zero difference is a late row or a
// label the raw tables fixed).
type Stats struct {
	Slices int
	// Rows is how many row groups the slices hold after the pass; Inserted and
	// Updated split how they got there, Deleted counts the groups whose source
	// keys no longer exist. A rerun over unchanged data reports all three as 0,
	// which is the dead-tuple guarantee of the differential write.
	Rows      int64
	Inserted  int64
	Updated   int64
	Deleted   int64
	BeforeSum int64
	AfterSum  int64
}

// Coverage is one completed slice watermark.
type Coverage struct {
	Granularity  string
	BucketStart  time.Time
	Status       string
	RowCount     int64
	ComputedAt   time.Time
	ReconciledAt *time.Time
}

// hourFloor truncates to the UTC hour a slice starts at.
func hourFloor(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// HourFloor is the UTC hour boundary of t: the wiring clamps a closed hourly
// window to it.
func HourFloor(t time.Time) time.Time { return hourFloor(t) }

// ShanghaiDayStart is the Asia/Shanghai midnight of t's calendar day, the day
// boundary the wiring clamps the daily window to.
func ShanghaiDayStart(t time.Time) time.Time { return shanghaiDayStart(t) }

// shanghaiDayStart is the Asia/Shanghai midnight of t's calendar day, as an absolute
// instant (16:00 UTC of the previous day).
func shanghaiDayStart(t time.Time) time.Time {
	y, m, d := t.In(AsiaShanghai).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, AsiaShanghai)
}

// todayStart is the Asia/Shanghai midnight of the clock's current day.
func (s *Store) todayStart() time.Time { return shanghaiDayStart(s.now()) }

// lastClosedHour is the start of the most recent hour whose data has closed.
func (s *Store) lastClosedHour() time.Time { return hourFloor(s.now()) }

// epochDay is the advisory lock object key of a slice's UTC day.
func epochDay(t time.Time) int64 { return t.UTC().Unix() / 86400 }

// utcDays lists, ascending, the UTC days [start, end) touches.
func utcDays(start, end time.Time) []time.Time {
	first := hourFloor(start).UTC().Truncate(24 * time.Hour)
	out := make([]time.Time, 0, 4)
	for d := first; d.Before(end); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return out
}

// monthStart truncates to the first day of the UTC month.
func monthStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// monthName is the partition suffix of a month (202612).
func monthName(t time.Time) string { return t.UTC().Format("200601") }

// lockDays takes the advisory xact locks of one class over the UTC days
// [start, end) in ascending order.
func lockDays(ctx context.Context, tx *sql.Tx, class int32, start, end time.Time) error {
	for _, d := range utcDays(start, end) {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::int4, $2::int4)`, class, epochDay(d)); err != nil {
			return fmt.Errorf("rollup: advisory lock %d day %s: %w", class, d.Format("2006-01-02"), err)
		}
	}
	return nil
}
