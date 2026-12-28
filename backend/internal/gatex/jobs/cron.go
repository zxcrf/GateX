package jobs

import (
	"errors"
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
