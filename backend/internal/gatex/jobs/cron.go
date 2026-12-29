package jobs

import (
	"errors"
	"fmt"
	"time"

	"github.com/robfig/cron/v3"
)

// maxDueWindowsWalk bounds how many due windows one dispatch decision walks. A
// downtime of weeks must not materialize every window; the bound is far above
// any realistic backlog.
const maxDueWindowsWalk = 100000

// cadence turns a schedule spec into window boundaries. Interval schedules are
// anchored at next_run_at; cron schedules are absolute instants in the
// schedule's timezone.
type cadence struct {
	spec ScheduleSpec
	loc  *time.Location
	cron cron.Schedule
}

func parseCronSpec(expr string) (cron.Schedule, error) {
	return cron.ParseStandard(expr)
}

// newCadence validates the cadence of an already validated spec.
func newCadence(spec ScheduleSpec) (*cadence, error) {
	tz := spec.Timezone
	if tz == "" {
		tz = DefaultTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, errors.New("jobs: unknown timezone " + tz)
	}
	c := &cadence{spec: spec, loc: loc}
	if spec.Cron != "" {
		if c.cron, err = parseCronSpec(spec.Cron); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// nextStart returns the start of the window following the window that starts at
// start (which must be a window boundary).
func (c *cadence) nextStart(start time.Time) time.Time {
	if c.cron != nil {
		// cron expressions are wall-clock in the schedule's timezone; the
		// driver hands timestamps back in the session zone, so re-anchor.
		return c.cron.Next(start.In(c.loc))
	}
	return start.Add(c.spec.Every)
}

// windowAt returns [start, nextStart(start)).
func (c *cadence) windowAt(start time.Time) Window {
	return Window{Start: start, End: c.nextStart(start)}
}

// initialStart returns the first window boundary strictly after t.
func (c *cadence) initialStart(t time.Time) time.Time {
	if c.cron != nil {
		return c.cron.Next(t.In(c.loc))
	}
	return t.Add(c.spec.Every)
}

// firstStartAfter returns the first window boundary strictly after t, without
// walking every missed window (downtime may be days long). anchor is the
// schedule's current window boundary; interval windows are aligned to it.
func (c *cadence) firstStartAfter(t, anchor time.Time) time.Time {
	if c.cron != nil {
		return c.cron.Next(t.In(c.loc))
	}
	if !t.After(anchor) {
		return anchor
	}
	steps := t.Sub(anchor) / c.spec.Every
	next := anchor.Add(steps * c.spec.Every)
	if !next.After(t) {
		next = next.Add(c.spec.Every)
	}
	return next
}

// firstStartAtOrAfter returns the first window boundary at or after t, on the
// same lattice as the natural windows: interval windows keep the anchor lattice
// of the schedule's boundary watermark, cron windows are absolute fires in the
// schedule's timezone. A backfill therefore reuses the (schedule_id,
// window_start) key of the windows the dispatcher would have written, instead of
// cutting a skewed first window.
//
// The returned time can be before the anchor: a historical range is exactly the
// case a backfill exists for.
func (c *cadence) firstStartAtOrAfter(t, anchor time.Time) time.Time {
	if c.cron != nil {
		// cron.Next is strictly after its argument, so step back one nanosecond:
		// a boundary that falls exactly on t still counts as "at" it. The
		// argument carries the schedule zone because ParseStandard leaves the
		// schedule in time.Local, which robfig resolves from the argument.
		return c.cron.Next(t.Add(-time.Nanosecond).In(c.loc))
	}
	if c.spec.Every <= 0 {
		return time.Time{}
	}
	if anchor.IsZero() {
		// No tracked boundary: fall back to the epoch grid of the period, which is
		// the lattice a new interval schedule is anchored on.
		anchor = t.Truncate(c.spec.Every)
	}
	// Integer division truncates toward zero, so for a start before the anchor
	// steps*Every already lands at or after t and the step below never fires.
	steps := t.Sub(anchor) / c.spec.Every
	next := anchor.Add(steps * c.spec.Every)
	if next.Before(t) {
		next = next.Add(c.spec.Every)
	}
	return next
}

// cronBoundarySearchLimit bounds the backwards search for the previous cron
// boundary. The probe doubles from one minute, so the limit has to clear the
// largest step the loop can take — 2^22 minutes ≈ 2913 days — and cover the
// longest gap a valid five-field expression can have (Feb 29, 1461 days).
// robfig/cron itself gives up after five years.
const cronBoundarySearchLimit = 8 * 365 * 24 * time.Hour

// cronBoundaryWalkLimit caps the forward walk of the previous-boundary search.
// The walk starts inside the first probed gap that contains a fire, so it is a
// handful of steps in practice; the cap is defence in depth, and hitting it is
// reported as "no boundary" rather than as a boundary that may be wrong.
const cronBoundaryWalkLimit = 10000

// lastStartAtOrBefore returns the latest window boundary at or before t, which is
// the start of the natural window containing t. anchor is the interval lattice
// the caller tracks (zero means "the epoch lattice of the period"); cron windows
// are absolute fires and ignore it.
//
// robfig/cron only walks forward, so the previous fire is found by probing
// backwards with a doubling step and then walking that (at most one period wide)
// gap forward.
func (c *cadence) lastStartAtOrBefore(t, anchor time.Time) (time.Time, bool) {
	if c.cron == nil {
		if c.spec.Every <= 0 {
			return time.Time{}, false
		}
		if anchor.IsZero() {
			anchor = t.Truncate(c.spec.Every)
		}
		// Integer division truncates toward zero: for a t before the anchor the
		// step lands at or after t and the adjustment below pulls it back by one
		// period, which is exactly the boundary at or before t.
		steps := t.Sub(anchor) / c.spec.Every
		boundary := anchor.Add(steps * c.spec.Every)
		if boundary.After(t) {
			boundary = boundary.Add(-c.spec.Every)
		}
		return boundary, true
	}
	for step := time.Minute; step <= cronBoundarySearchLimit; step *= 2 {
		first := c.cron.Next(t.Add(-step).In(c.loc))
		if first.IsZero() || first.After(t) {
			continue
		}
		last := first
		for walk := 0; walk < cronBoundaryWalkLimit; walk++ {
			next := c.cron.Next(last)
			if next.IsZero() || next.After(t) {
				return last, true
			}
			last = next
		}
		// Denser than the cap allows to walk: refuse rather than answer with a
		// boundary that may not be the last one.
		return time.Time{}, false
	}
	return time.Time{}, false
}

// initialWatermarks derives the watermarks of a schedule at now: its next natural
// trigger and, in closed mode, the start of the window that is still open.
//
// A forward interval schedule starts now and a forward cron schedule waits for its
// next fire, exactly as before. A closed schedule anchors on the window containing
// now, so its first run happens right after that window closes (+ WindowDelay):
// no partial first window, and no waiting for a whole extra period.
func initialWatermarks(spec ScheduleSpec, now time.Time) (time.Time, *time.Time, error) {
	cad, err := newCadence(spec)
	if err != nil {
		return time.Time{}, nil, err
	}
	if spec.WindowMode == WindowModeClosed {
		// A brand-new closed schedule defines its interval lattice as the epoch
		// grid of its period (a zero anchor says so); an existing row is anchored
		// on the watermark it already tracks.
		start, ok := cad.lastStartAtOrBefore(now, time.Time{})
		if !ok {
			return time.Time{}, nil, fmt.Errorf("%w: schedule %s has no natural window at %s",
				ErrInvalidArgument, spec.ID, now.Format(time.RFC3339))
		}
		win := cad.windowAt(start)
		return win.End.Add(spec.WindowDelay), &win.Start, nil
	}
	if spec.Type() == ScheduleCron {
		return cad.initialStart(now), nil, nil
	}
	return now, nil, nil
}

// watermarksAfter answers the derived watermarks of a row a cadence override was
// just applied to. A closed schedule that is already anchored keeps its
// next_window_start: re-timing the pending window is what an operator means,
// while re-deriving it would replay a window that already ran.
func watermarksAfter(row scheduleRow, now time.Time) (time.Time, *time.Time, error) {
	spec := row.spec()
	if spec.WindowMode == WindowModeClosed && row.NextWindowStart != nil {
		cad, err := newCadence(spec)
		if err != nil {
			return time.Time{}, nil, err
		}
		return cad.windowAt(*row.NextWindowStart).End.Add(spec.WindowDelay), row.NextWindowStart, nil
	}
	return initialWatermarks(spec, now)
}

// dueWindows walks the windows starting at nextRunAt whose Start is not after
// now. It keeps the newest window and the newest keep windows (newest first), so
// a long downtime never materializes every window.
type dueWindows struct {
	Last   Window
	Newest []Window
	Total  int
}

func (c *cadence) collect(nextRunAt, now time.Time, keep int) dueWindows {
	var due dueWindows
	start := nextRunAt
	if start.IsZero() || start.After(now) {
		return due
	}
	for !start.After(now) {
		win := c.windowAt(start)
		due.Total++
		due.Last = win
		if keep > 0 {
			if len(due.Newest) == keep {
				copy(due.Newest, due.Newest[1:])
				due.Newest[len(due.Newest)-1] = win
			} else {
				due.Newest = append(due.Newest, win)
			}
		}
		next := win.End
		if !next.After(start) {
			// A malformed cadence must not spin forever; the CHECK constraints
			// reject zero periods, this is defence in depth.
			break
		}
		start = next
		if due.Total >= maxDueWindowsWalk {
			break
		}
	}
	return due
}

// ageSkip summarizes the due windows an oldest-first replay dropped because they
// were older than max_catchup_age.
type ageSkip struct {
	Count int
	From  Window
	To    Window
}

// oldestWithinAge walks the due windows from nextRunAt and returns the oldest one
// that is not older than maxAge at now. Only the stale prefix is skipped: a
// stopped replica that missed more than maxAge must still replay the part of the
// backlog that has not aged out. ok is false when every walked window has aged
// out (a backlog deeper than maxDueWindowsWalk).
func (c *cadence) oldestWithinAge(nextRunAt, now time.Time, maxAge time.Duration) (Window, ageSkip, bool) {
	var skips ageSkip
	start := nextRunAt
	if start.IsZero() || start.After(now) {
		return Window{}, skips, false
	}
	for !start.After(now) {
		win := c.windowAt(start)
		if maxAge <= 0 || now.Sub(win.End) <= maxAge {
			return win, skips, true
		}
		if skips.Count == 0 {
			skips.From = win
		}
		skips.To = win
		skips.Count++
		next := win.End
		if !next.After(start) {
			break
		}
		start = next
		if skips.Count >= maxDueWindowsWalk {
			break
		}
	}
	return Window{}, skips, false
}
