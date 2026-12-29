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
	}
	require.NoError(t, valid.Validate(known))
	require.NoError(t, ScheduleUpdate{Cron: pointerTo("*/5 * * * *")}.Validate(known))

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
