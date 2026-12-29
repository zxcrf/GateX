package jobs

import (
	"context"
	"math"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func testRow(t *testing.T, spec ScheduleSpec) scheduleRow {
	t.Helper()
	require.NoError(t, spec.Validate())
	row := scheduleRow{
		ID: spec.ID, Kind: spec.Kind, Queue: spec.Queue, ScheduleType: spec.Type(),
		Cron: spec.Cron, Timezone: spec.Timezone, Catchup: spec.Catchup,
		MisfireGrace: spec.MisfireGrace, MaxCatchupWindows: spec.MaxCatchupWindows,
		MaxCatchupAge: spec.MaxCatchupAge, Timeout: spec.Timeout, Enabled: !spec.Disabled,
		WindowMode: spec.WindowMode, WindowDelay: spec.WindowDelay, MaxAttempts: spec.MaxAttempts,
	}
	if spec.Type() == ScheduleInterval {
		row.Interval = spec.Every
	}
	return row
}

func ist(t *testing.T, value string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	parsed, err := time.ParseInLocation("2006-01-02 15:04:05", value, loc)
	require.NoError(t, err)
	return parsed
}

func pointerTo[T any](v T) *T { return &v }

func TestPlanDispatchSkipWithinGraceDispatchesOneWindow(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, Catchup: CatchupSkip, MisfireGrace: time.Minute}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	plan, err := planDispatch(row, next.Add(30*time.Second))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, next, plan.Windows[0].Window.Start)
	require.Equal(t, next.Add(time.Hour), plan.Windows[0].Window.End)
	require.Equal(t, next.Add(time.Hour), plan.NextRunAt)
}

func TestPlanDispatchSkipPastGraceAdvancesWithoutDispatch(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, Catchup: CatchupSkip, MisfireGrace: time.Minute}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	// 3h30m of downtime: windows 00,01,02,03 are due and the newest one (03:00)
	// is already 30m past its 60s grace, so nothing is dispatched and the next
	// natural trigger is 04:00.
	plan, err := planDispatch(row, next.Add(3*time.Hour+30*time.Minute))
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Equal(t, next.Add(4*time.Hour), plan.NextRunAt)
}

// The grace belongs to the newest due window: a replica that comes back 5s after
// the hour still runs the 03:00 window, even though the 00/01/02 windows are long
// past their grace.
func TestPlanDispatchSkipAfterLongDowntimeRunsNewestWindowInsideGrace(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, Catchup: CatchupSkip, MisfireGrace: time.Minute}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	plan, err := planDispatch(row, next.Add(3*time.Hour+5*time.Second))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, next.Add(3*time.Hour), plan.Windows[0].Window.Start, "the newest due window, not the oldest")
	require.Equal(t, next.Add(4*time.Hour), plan.Windows[0].Window.End)
	require.Equal(t, next.Add(4*time.Hour), plan.NextRunAt)
}

func TestPlanDispatchSkipAfterLongDowntimeOutsideGraceStillSkips(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, Catchup: CatchupSkip, MisfireGrace: time.Minute}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	// The newest due window started 5m ago: past the 60s grace, so skip it too.
	plan, err := planDispatch(row, next.Add(3*time.Hour+5*time.Minute))
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Equal(t, next.Add(4*time.Hour), plan.NextRunAt)
}

func TestPlanDispatchLatestOnlyCollapsesToNewest(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, Catchup: CatchupLatestOnly}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	plan, err := planDispatch(row, next.Add(2*time.Hour+10*time.Minute))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, next.Add(2*time.Hour), plan.Windows[0].Window.Start, "only the newest missed window")
	require.Equal(t, next.Add(3*time.Hour), plan.NextRunAt)
}

func TestPlanDispatchNewestFirstTruncatesAndPrioritizes(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Queue: QueueDefault,
		Catchup: CatchupNewestFirst, MaxCatchupWindows: 3}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	plan, err := planDispatch(row, next.Add(5*time.Minute+30*time.Second))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 3, "max_catchup_windows caps the replay")
	require.Equal(t, next.Add(5*time.Minute), plan.Windows[0].Window.Start, "newest first")
	require.Equal(t, next.Add(4*time.Minute), plan.Windows[1].Window.Start)
	require.Equal(t, next.Add(3*time.Minute), plan.Windows[2].Window.Start)
	require.Equal(t, QueueDefault, plan.Windows[0].Queue)
	require.Equal(t, 1, plan.Windows[0].Priority, "the newest window stays high priority")
	for _, w := range plan.Windows[1:] {
		require.Equal(t, QueueCatchup, w.Queue)
		require.Equal(t, 4, w.Priority)
	}
	require.NotEmpty(t, plan.Warning, "the truncated gap is recorded")
	require.Equal(t, next.Add(6*time.Minute), plan.NextRunAt)
}

func TestPlanDispatchOldestFirstOneWindowAtATime(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Catchup: CatchupOldestFirst}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	plan, err := planDispatch(row, next.Add(3*time.Minute+30*time.Second))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1, "oldest-first never queues the whole backlog")
	require.Equal(t, next, plan.Windows[0].Window.Start)
	require.Equal(t, next.Add(time.Minute), plan.NextRunAt)

	// In flight (dispatched, not completed): the chain must wait, never skip.
	row.LastDispatched = &next
	plan, err = planDispatch(row, next.Add(4*time.Minute))
	require.NoError(t, err)
	require.True(t, plan.Wait)
	require.Empty(t, plan.Windows)

	// Completed: the next window may be dispatched.
	row.NextRunAt = next.Add(time.Minute)
	completed := next
	row.LastCompleted = &completed
	plan, err = planDispatch(row, next.Add(4*time.Minute))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, next.Add(time.Minute), plan.Windows[0].Window.Start)

	// A blocked chain stays idle until an operator retries.
	row.LastStatus = "blocked"
	plan, err = planDispatch(row, next.Add(5*time.Minute))
	require.NoError(t, err)
	require.True(t, plan.Wait)
	require.Empty(t, plan.Windows)
}

func TestPlanDispatchOldestFirstMaxCatchupAgeSkipsWithWarning(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Catchup: CatchupOldestFirst,
		MaxCatchupAge: time.Hour}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	// 3h of downtime with max_catchup_age=1h: every window that ended before
	// 02:00 aged out (00:00..01:59, 119 windows); the replay must start at the
	// oldest window that is still fresh instead of throwing the backlog away.
	plan, err := planDispatch(row, next.Add(3*time.Hour))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, next.Add(119*time.Minute), plan.Windows[0].Window.Start)
	require.Equal(t, next.Add(120*time.Minute), plan.NextRunAt, "the next window after the dispatched one")
	require.Contains(t, plan.Warning, "max_catchup_age")
	require.Contains(t, plan.Warning, "119 window(s)")
	require.Contains(t, plan.Warning, "2026-01-01T00:00:00")
	require.Contains(t, plan.Warning, "2026-01-01T01:58:00")
}

// A backlog deeper than the walk cap has no fresh window left to dispatch: the
// chain must record why and wait for the next natural trigger instead of
// dispatching a stale window or spinning.
func TestPlanDispatchOldestFirstAllWindowsAgedOut(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Catchup: CatchupOldestFirst,
		MaxCatchupAge: time.Hour}
	next := ist(t, "2026-01-01 00:00:00")
	row := testRow(t, spec)
	row.NextRunAt = next

	now := next.Add(2 * maxDueWindowsWalk * time.Minute)
	plan, err := planDispatch(row, now)
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Contains(t, plan.Warning, "max_catchup_age")
	require.True(t, plan.NextRunAt.After(now), "jumps to the next natural trigger, got %s", plan.NextRunAt)
}

func TestCadenceCronUsesAsiaShanghai(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 2 * * *", Timezone: DefaultTimezone}
	require.NoError(t, spec.Validate())
	cad, err := newCadence(spec)
	require.NoError(t, err)

	now := ist(t, "2026-01-01 01:00:00")
	next := cad.initialStart(now)
	require.Equal(t, ist(t, "2026-01-01 02:00:00"), next)
	require.Equal(t, ist(t, "2026-01-02 02:00:00"), cad.nextStart(next))

	// A window is [fire, next fire).
	win := cad.windowAt(next)
	require.Equal(t, time.Duration(24)*time.Hour, win.End.Sub(win.Start))

	// The same schedule anchored from a UTC instant still fires at 02:00 in
	// Asia/Shanghai, not at 02:00 UTC.
	utcNow := now.UTC()
	utcNext := cad.initialStart(utcNow)
	require.True(t, ist(t, "2026-01-01 02:00:00").Equal(utcNext), "got %s", utcNext)
	loc, err := time.LoadLocation(DefaultTimezone)
	require.NoError(t, err)
	require.Equal(t, 2, utcNext.In(loc).Hour())
}

func TestScheduleValidate(t *testing.T) {
	base := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute}
	require.NoError(t, base.Validate())
	require.Equal(t, DefaultTimezone, base.Timezone)
	require.Equal(t, CatchupSkip, base.Catchup)
	require.Equal(t, DefaultMisfireGrace, base.MisfireGrace)
	require.Equal(t, DefaultMaxCatchupWindows, base.MaxCatchupWindows)
	require.Equal(t, DefaultTimeout, base.Timeout)
	require.Equal(t, WindowModeForward, base.WindowMode, "an unspecified window mode keeps today's behaviour")
	require.Zero(t, base.WindowDelay)
	require.Zero(t, base.MaxAttempts)

	cases := []struct {
		name string
		spec ScheduleSpec
	}{
		{"missing_id", ScheduleSpec{Kind: "k", Every: time.Minute}},
		{"missing_kind", ScheduleSpec{ID: "s", Every: time.Minute}},
		{"both_cadences", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Cron: "* * * * *"}},
		{"no_cadence", ScheduleSpec{ID: "s", Kind: "k"}},
		{"bad_cron", ScheduleSpec{ID: "s", Kind: "k", Cron: "not a cron"}},
		{"bad_timezone", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Timezone: "Mars/Olympus"}},
		{"bad_policy", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, Catchup: "sometimes"}},
		{"negative_grace", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, MisfireGrace: -time.Second}},
		{"bad_window_mode", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, WindowMode: "sliding"}},
		{"negative_window_delay", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, WindowDelay: -time.Second}},
		{"huge_window_delay", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, WindowDelay: time.Duration(math.MaxInt32+1) * time.Second}},
		{"negative_max_attempts", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, MaxAttempts: -1}},
		{"huge_max_attempts", ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, MaxAttempts: math.MaxInt32 + 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			require.Error(t, spec.Validate())
		})
	}
}

type unitPayload struct{}

func (unitPayload) Kind() string { return "unit.payload" }

func TestRegistrationRejectsDuplicates(t *testing.T) {
	svc, err := New(nil, Options{})
	require.NoError(t, err)
	require.False(t, svc.Enabled())

	spec := ScheduleSpec{ID: "dup", Kind: "k", Every: time.Minute}
	require.NoError(t, svc.Schedule(spec, func(context.Context, Window) error { return nil }))
	require.ErrorIs(t, svc.Schedule(spec, func(context.Context, Window) error { return nil }), ErrDuplicateSchedule)

	require.NoError(t, Register(svc, func(context.Context, unitPayload) error { return nil }))
	require.ErrorIs(t, Register(svc, func(context.Context, unitPayload) error { return nil }), ErrDuplicateKind)
}

func TestDisabledServiceRefusesEnqueue(t *testing.T) {
	svc, err := New(nil, Options{})
	require.NoError(t, err)
	require.ErrorIs(t, svc.Enqueue(context.Background(), unitPayload{}), ErrDisabled)
}

// SyncDefaults must never overwrite a row an operator overrode: the upsert
// carries the config_overridden guard (the integration test proves the effect,
// this pins the SQL contract).
func TestSyncDefaultsUsesOverridePreservingUpsert(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc, err := New(db, Options{Enabled: true})
	require.NoError(t, err)
	spec := ScheduleSpec{ID: "sync", Kind: "sync", Every: time.Minute}
	require.NoError(t, svc.Schedule(spec, func(context.Context, Window) error { return nil }))

	mock.ExpectExec(`(?s)INSERT INTO gatex_job_schedules .*WHERE gatex_job_schedules\.config_overridden = FALSE`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, svc.SyncDefaults(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
}

// The override surface is what the operator API calls, so every illegal value
// must be refused before it reaches PostgreSQL: the table CHECK constraints would
// otherwise turn a typo into a 500.
func TestScheduleUpdateValidate(t *testing.T) {
	queues := map[string]struct{}{QueueDefault: {}, QueueMaintenance: {}, QueueCatchup: {}}
	known := func(name string) bool { _, ok := queues[name]; return ok }

	require.NoError(t, ScheduleUpdate{}.Validate(known), "an empty override is a no-op")

	valid := ScheduleUpdate{
		Enabled:           pointerTo(false),
		Every:             pointerTo(time.Hour),
		Timezone:          pointerTo(DefaultTimezone),
		Catchup:           pointerTo(CatchupOldestFirst),
		MisfireGrace:      pointerTo(2 * time.Minute),
		MaxCatchupWindows: pointerTo(3),
		MaxCatchupAge:     pointerTo(24 * time.Hour),
		Timeout:           pointerTo(30 * time.Second),
		Queue:             pointerTo(QueueCatchup),
		WindowMode:        pointerTo(WindowModeClosed),
		WindowDelay:       pointerTo(5 * time.Minute),
		MaxAttempts:       pointerTo(3),
	}
	require.NoError(t, valid.Validate(known))
	require.NoError(t, ScheduleUpdate{Cron: pointerTo("*/5 * * * *")}.Validate(known))
	require.NoError(t, ScheduleUpdate{MaxAttempts: pointerTo(0)}.Validate(known), "0 means the deployment default, not an error")
	require.NoError(t, ScheduleUpdate{WindowDelay: pointerTo(time.Duration(0))}.Validate(known))

	cases := []struct {
		name string
		upd  ScheduleUpdate
	}{
		{"both_cadences", ScheduleUpdate{Every: pointerTo(time.Minute), Cron: pointerTo("* * * * *")}},
		{"sub_second_period", ScheduleUpdate{Every: pointerTo(500 * time.Millisecond)}},
		{"empty_cron", ScheduleUpdate{Cron: pointerTo("  ")}},
		{"bad_cron", ScheduleUpdate{Cron: pointerTo("every hour")}},
		{"bad_timezone", ScheduleUpdate{Timezone: pointerTo("Mars/Olympus")}},
		{"bad_policy", ScheduleUpdate{Catchup: pointerTo(CatchupPolicy("sometimes"))}},
		{"negative_grace", ScheduleUpdate{MisfireGrace: pointerTo(-time.Second)}},
		{"zero_catchup_windows", ScheduleUpdate{MaxCatchupWindows: pointerTo(0)}},
		{"negative_catchup_age", ScheduleUpdate{MaxCatchupAge: pointerTo(-time.Second)}},
		{"sub_second_timeout", ScheduleUpdate{Timeout: pointerTo(200 * time.Millisecond)}},
		{"empty_queue", ScheduleUpdate{Queue: pointerTo("  ")}},
		{"unregistered_queue", ScheduleUpdate{Queue: pointerTo("bulkhead-nobody-works")}},
		{"empty_timezone", ScheduleUpdate{Timezone: pointerTo("  ")}},
		{"container_local_timezone", ScheduleUpdate{Timezone: pointerTo("Local")}},
		{"lowercase_local_timezone", ScheduleUpdate{Timezone: pointerTo("local")}},
		{"bad_window_mode", ScheduleUpdate{WindowMode: pointerTo(WindowMode("sliding"))}},
		{"empty_window_mode", ScheduleUpdate{WindowMode: pointerTo(WindowMode("  "))}},
		{"negative_window_delay", ScheduleUpdate{WindowDelay: pointerTo(-time.Second)}},
		{"huge_window_delay", ScheduleUpdate{WindowDelay: pointerTo(time.Duration(math.MaxInt32+1) * time.Second)}},
		{"negative_max_attempts", ScheduleUpdate{MaxAttempts: pointerTo(-1)}},
		{"huge_max_attempts", ScheduleUpdate{MaxAttempts: pointerTo(math.MaxInt32 + 1)}},
		// The gatex_job_schedules columns are PostgreSQL INTEGER: anything above
		// math.MaxInt32 seconds would be refused by the database (a 500) or
		// silently overflow time.Duration.
		{"huge_period", ScheduleUpdate{Every: pointerTo(time.Duration(math.MaxInt32+1) * time.Second)}},
		{"huge_grace", ScheduleUpdate{MisfireGrace: pointerTo(time.Duration(math.MaxInt32+1) * time.Second)}},
		{"huge_catchup_age", ScheduleUpdate{MaxCatchupAge: pointerTo(time.Duration(math.MaxInt32+1) * time.Second)}},
		{"huge_timeout", ScheduleUpdate{Timeout: pointerTo(time.Duration(math.MaxInt32+1) * time.Second)}},
		{"huge_catchup_windows", ScheduleUpdate{MaxCatchupWindows: pointerTo(int(math.MaxInt32) + 1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.upd.Validate(known))
		})
	}
}

// window boundary alignment (#178): a backfill replays exactly the natural
// windows, so its first window is never cut skew and a historical range still
// works.
func TestCadenceFirstStartAtOrAfterAlignsToTheLattice(t *testing.T) {
	hourly := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour}
	require.NoError(t, hourly.Validate())
	interval, err := newCadence(hourly)
	require.NoError(t, err)
	anchor := ist(t, "2026-01-01 10:00:00")

	for _, tc := range []struct {
		name string
		at   time.Time
		want time.Time
	}{
		{"inside", ist(t, "2026-01-01 10:30:00"), ist(t, "2026-01-01 11:00:00")},
		{"exactly_on_a_boundary", anchor, anchor},
		{"before_the_anchor", ist(t, "2026-01-01 09:30:00"), ist(t, "2026-01-01 10:00:00")},
		{"a_historical_boundary", ist(t, "2026-01-01 07:00:00"), ist(t, "2026-01-01 07:00:00")},
		{"deep_history", ist(t, "2025-12-30 13:20:00"), ist(t, "2025-12-30 14:00:00")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, interval.firstStartAtOrAfter(tc.at, anchor))
		})
	}

	daily := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 2 * * *", Timezone: DefaultTimezone}
	require.NoError(t, daily.Validate())
	cad, err := newCadence(daily)
	require.NoError(t, err)
	// The cron expression is parsed in the argument's zone, so an aligned start
	// stays 02:00 Asia/Shanghai even when the caller hands over a UTC instant.
	require.Equal(t, ist(t, "2026-01-02 02:00:00"), cad.firstStartAtOrAfter(ist(t, "2026-01-01 09:00:00").UTC(), time.Time{}))
	require.Equal(t, ist(t, "2026-01-02 02:00:00"), cad.firstStartAtOrAfter(ist(t, "2026-01-02 02:00:00"), time.Time{}))
}

// The previous boundary is what anchors a closed schedule and its manual trigger.
func TestCadenceLastStartAtOrBefore(t *testing.T) {
	daily := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 2 * * *", Timezone: DefaultTimezone}
	require.NoError(t, daily.Validate())
	cad, err := newCadence(daily)
	require.NoError(t, err)

	prev, ok := cad.lastStartAtOrBefore(ist(t, "2026-01-01 01:00:00"), time.Time{})
	require.True(t, ok)
	require.Equal(t, ist(t, "2025-12-31 02:00:00"), prev)

	at, ok := cad.lastStartAtOrBefore(ist(t, "2026-01-01 02:00:00"), time.Time{})
	require.True(t, ok)
	require.Equal(t, ist(t, "2026-01-01 02:00:00"), at, "a boundary exactly at the instant counts as at or before")

	// A leap-day expression has a four-year gap: the backwards probe must reach
	// across it instead of reporting "no boundary" (which would stop a closed
	// schedule from starting).
	leap := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 0 29 2 *", Timezone: DefaultTimezone}
	require.NoError(t, leap.Validate())
	leapCad, err := newCadence(leap)
	require.NoError(t, err)
	leapDay, ok := leapCad.lastStartAtOrBefore(ist(t, "2028-02-27 12:00:00"), time.Time{})
	require.True(t, ok, "the previous leap day must still be reachable")
	require.Equal(t, ist(t, "2028-02-29 00:00:00").AddDate(-4, 0, 0), leapDay)

	// Whatever the expression and its zone (DST included), the answer must be the
	// last fire at or before the instant: never after it, and the next fire is.
	zone := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 2 * * *", Timezone: "America/New_York"}
	require.NoError(t, zone.Validate())
	ny, err := newCadence(zone)
	require.NoError(t, err)
	for _, instant := range []time.Time{
		time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC),  // spring forward
		time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), // fall back
		time.Date(2026, 6, 1, 0, 30, 0, 0, time.UTC),
	} {
		boundary, ok := ny.lastStartAtOrBefore(instant, time.Time{})
		require.True(t, ok)
		require.False(t, boundary.After(instant), "%s: %s is after the instant", instant, boundary)
		require.True(t, ny.nextStart(boundary).After(instant), "%s: %s is not the last fire", instant, boundary)
	}

	hourly := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour}
	require.NoError(t, hourly.Validate())
	interval, err := newCadence(hourly)
	require.NoError(t, err)
	require.Equal(t, ist(t, "2026-01-01 10:00:00"), func() time.Time {
		at, _ := interval.lastStartAtOrBefore(ist(t, "2026-01-01 10:37:00"), time.Time{})
		return at
	}())
	// A tracked anchor wins over the epoch grid: after a period change the row keeps
	// running on the lattice it already advances.
	shifted := ist(t, "2026-01-01 10:13:00")
	at, ok = interval.lastStartAtOrBefore(ist(t, "2026-01-01 12:00:00"), shifted)
	require.True(t, ok)
	require.Equal(t, ist(t, "2026-01-01 11:13:00"), at)
	uneven := ScheduleSpec{ID: "s", Kind: "k", Every: 7 * time.Hour}
	require.NoError(t, uneven.Validate())
	seven, err := newCadence(uneven)
	require.NoError(t, err)
	at, ok = seven.lastStartAtOrBefore(ist(t, "2026-01-01 10:00:00"), time.Time{})
	require.True(t, ok)
	require.False(t, at.After(ist(t, "2026-01-01 10:00:00")))
	require.True(t, at.Add(7*time.Hour).After(ist(t, "2026-01-01 10:00:00")))
}

// A closed scheduled window is only dispatched once its data range ended.
func TestPlanDispatchClosedWaitsForTheWindowToClose(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, WindowMode: WindowModeClosed,
		WindowDelay: 5 * time.Minute}
	require.NoError(t, spec.Validate())
	row := testRow(t, spec)
	start := ist(t, "2026-01-01 10:00:00")
	row.NextWindowStart = &start
	row.NextRunAt = start.Add(time.Hour + 5*time.Minute)

	// One minute before the range closed plus the delay: nothing runs, and the
	// trigger time is not moved.
	plan, err := planDispatch(row, ist(t, "2026-01-01 11:04:00"))
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Equal(t, row.NextRunAt, plan.NextRunAt)
	require.Nil(t, plan.NextWindowStart)

	plan, err = planDispatch(row, ist(t, "2026-01-01 11:05:00"))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, start, plan.Windows[0].Window.Start)
	require.Equal(t, start.Add(time.Hour), plan.Windows[0].Window.End)
	require.Equal(t, spec.Queue, plan.Windows[0].Queue)
	require.Equal(t, 1, plan.Windows[0].Priority)
	require.Equal(t, ist(t, "2026-01-01 12:05:00"), plan.NextRunAt, "next trigger is the following window end plus the delay")
	require.NotNil(t, plan.NextWindowStart)
	require.Equal(t, start.Add(time.Hour), *plan.NextWindowStart)
}

// A closed schedule without an anchor has nothing to run: it must not invent a
// window, and it must not spin.
func TestPlanDispatchClosedWithoutAnAnchorDoesNothing(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, WindowMode: WindowModeClosed}
	require.NoError(t, spec.Validate())
	row := testRow(t, spec)
	row.NextRunAt = ist(t, "2026-01-01 10:00:00")

	plan, err := planDispatch(row, ist(t, "2026-02-01 10:00:00"))
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Equal(t, row.NextRunAt, plan.NextRunAt)
}

// A blocked oldest-first chain stays blocked in closed mode as well: the consumed
// window must be retried before the next range runs.
func TestPlanDispatchClosedOldestFirstWaitsWhileBlocked(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, WindowMode: WindowModeClosed,
		Catchup: CatchupOldestFirst}
	require.NoError(t, spec.Validate())
	row := testRow(t, spec)
	start := ist(t, "2026-01-01 10:00:00")
	row.NextWindowStart = &start
	row.NextRunAt = start.Add(time.Hour)
	row.LastStatus = "blocked"

	plan, err := planDispatch(row, ist(t, "2026-01-01 12:00:00"))
	require.NoError(t, err)
	require.True(t, plan.Wait)
	require.Empty(t, plan.Windows)
}

// A cadence shorter than the scan interval must not build an endless backlog: one
// pass dispatches every range that is already closed.
func TestPlanDispatchClosedCatchesUpEveryClosedWindow(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Minute, WindowMode: WindowModeClosed}
	require.NoError(t, spec.Validate())
	row := testRow(t, spec)
	start := ist(t, "2026-01-01 10:00:00")
	row.NextWindowStart = &start
	row.NextRunAt = start.Add(time.Minute)

	plan, err := planDispatch(row, ist(t, "2026-01-01 10:03:00"))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 3, "10:00, 10:01 and 10:02 all closed")
	for i, w := range plan.Windows {
		require.Equal(t, start.Add(time.Duration(i)*time.Minute), w.Window.Start)
	}
	require.NotNil(t, plan.NextWindowStart)
	require.Equal(t, start.Add(3*time.Minute), *plan.NextWindowStart)
	require.Equal(t, start.Add(4*time.Minute), plan.NextRunAt)

	// An oldest-first chain still takes exactly one window: the next one follows
	// from its finish callback, so a slow run never overlaps the following range.
	spec.Catchup = CatchupOldestFirst
	require.NoError(t, spec.Validate())
	chain := testRow(t, spec)
	chain.NextWindowStart = &start
	chain.NextRunAt = start.Add(time.Minute)
	plan, err = planDispatch(chain, ist(t, "2026-01-01 10:03:00"))
	require.NoError(t, err)
	require.Len(t, plan.Windows, 1)
	require.Equal(t, start, plan.Windows[0].Window.Start)
	require.Equal(t, start.Add(time.Minute), *plan.NextWindowStart)
}

// A new closed schedule anchors on the window containing now, so its first run
// happens right after that window closes instead of a period later.
func TestInitialWatermarksClosedMode(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, WindowMode: WindowModeClosed,
		WindowDelay: 2 * time.Minute}
	require.NoError(t, spec.Validate())
	next, start, err := initialWatermarks(spec, ist(t, "2026-01-01 10:37:00"))
	require.NoError(t, err)
	require.NotNil(t, start)
	require.Equal(t, ist(t, "2026-01-01 10:00:00"), *start)
	require.Equal(t, ist(t, "2026-01-01 11:02:00"), next)

	daily := ScheduleSpec{ID: "s", Kind: "k", Cron: "0 2 * * *", Timezone: DefaultTimezone,
		WindowMode: WindowModeClosed}
	require.NoError(t, daily.Validate())
	next, start, err = initialWatermarks(daily, ist(t, "2026-01-01 01:00:00"))
	require.NoError(t, err)
	require.NotNil(t, start)
	require.Equal(t, ist(t, "2025-12-31 02:00:00"), *start)
	require.Equal(t, ist(t, "2026-01-01 02:00:00"), next)

	// Forward mode is untouched: an interval schedule starts now, a cron one waits
	// for its next fire, and neither carries a closed-mode anchor.
	fwd := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour}
	require.NoError(t, fwd.Validate())
	next, start, err = initialWatermarks(fwd, ist(t, "2026-01-01 10:37:00"))
	require.NoError(t, err)
	require.Nil(t, start)
	require.Equal(t, ist(t, "2026-01-01 10:37:00"), next)
}

// A manual trigger of a closed schedule runs the last range that already closed,
// never a window cut out at the current instant.
func TestClosedWindowBeforeUsesTheLastClosedRange(t *testing.T) {
	spec := ScheduleSpec{ID: "s", Kind: "k", Every: time.Hour, WindowMode: WindowModeClosed}
	require.NoError(t, spec.Validate())
	cad, err := newCadence(spec)
	require.NoError(t, err)

	win, err := closedWindowBefore(cad, ist(t, "2026-01-01 10:37:00"), time.Time{})
	require.NoError(t, err)
	require.Equal(t, ist(t, "2026-01-01 09:00:00"), win.Start)
	require.Equal(t, ist(t, "2026-01-01 10:00:00"), win.End)
	require.False(t, win.End.After(ist(t, "2026-01-01 10:37:00")), "the range must be closed")

	// Exactly on a boundary the range that just closed is the previous one.
	win, err = closedWindowBefore(cad, ist(t, "2026-01-01 10:00:00"), time.Time{})
	require.NoError(t, err)
	require.Equal(t, ist(t, "2026-01-01 09:00:00"), win.Start)
}

// schedule tags must satisfy River's tag rule \A[\w][\w\-]+[\w]\z (and 255 chars)
// while staying distinct for IDs that sanitize alike.
func TestScheduleTagIsRiverSafeAndDistinct(t *testing.T) {
	tagRE := regexp.MustCompile(`\A[\w][\w\-]+[\w]\z`)
	for _, id := range []string{"usage.hourly", "usage-hourly", "a/b:c d", "", "x"} {
		tag := ScheduleTag(id)
		require.LessOrEqual(t, len(tag), 255, id)
		require.Regexp(t, tagRE, tag, "id %q", id)
		require.Equal(t, tag, ScheduleTag(id), "the tag is stable")
	}
	require.NotEqual(t, ScheduleTag("usage.hourly"), ScheduleTag("usage-hourly"),
		"two ids that sanitize to the same base must not share jobs")
	require.Contains(t, ScheduleTag("usage.hourly"), "usage-hourly")
}
