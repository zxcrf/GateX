package jobs

import (
	"context"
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

	// 3h30m of downtime: windows 00,01,02,03 are due; the 00 window is past its
	// grace, so everything is skipped and the next natural trigger is 04:00.
	plan, err := planDispatch(row, next.Add(3*time.Hour+30*time.Minute))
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

	// The first window ended 3h ago: too old, skip it (and the whole backlog)
	// and record why.
	plan, err := planDispatch(row, next.Add(3*time.Hour))
	require.NoError(t, err)
	require.Empty(t, plan.Windows)
	require.Contains(t, plan.Warning, "max_catchup_age")
	require.Equal(t, next.Add(3*time.Hour+time.Minute), plan.NextRunAt)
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
