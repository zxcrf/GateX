package ratelimit

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // every replica resolves a stored zone the same way, whatever its image ships
	"unicode/utf8"
)

// Scheduled periods (潮汐时段): a policy may carry up to MaxSchedules recurring
// periods of the week, each with its own request and token rules. While the
// clock is inside a period its rules replace the policy's base rules whole;
// outside every period the base rules apply. Periods are matched in list
// order, so the first one that covers the moment wins.
//
// Multi-instance deployments: nothing switches a policy. Every request, on
// every replica, resolves the period from its in-process snapshot (the same
// rows of the shared database) and the wall clock read in the policy's own
// stored time zone. So there is no job to elect a leader for, nothing that
// can run twice or be missed across a restart, the switch happens even while
// the database or Redis is down (the snapshot is kept), and replicas agree to
// within their clock skew (NTP), as the fixed windows already assume. The zone
// is stored with the policy rather than taken from each replica's TZ config,
// so two replicas configured differently still switch at the same instant.
//
// Counters are keyed by window length, not by period: when the rules change
// at a boundary, a window that both rule sets have (1 分钟, say) keeps what it
// has counted so far and is held to the new limit for the rest of the window.

// Bounds of a schedule.
const (
	MaxSchedules       = 8
	MaxScheduleNameLen = 50
	minutesPerDay      = 24 * 60
	minutesPerWeek     = 7 * minutesPerDay
)

// Schedule is one recurring period of the week with its own rules.
type Schedule struct {
	Name string
	// Days are ISO weekdays, 1 = Monday … 7 = Sunday, sorted, no repeats: the
	// days the period starts on.
	Days []int
	// Start and End are minutes of the day, 0..1439. End <= Start means the
	// period ends the next day (22:00–08:00); End == Start is a full 24 hours
	// (00:00–00:00 is the whole day).
	Start int
	End   int
	Rules Rules
}

// length is the period's duration in minutes, 1..1440.
func (s Schedule) length() int {
	n := (s.End - s.Start + minutesPerDay) % minutesPerDay
	if n == 0 {
		n = minutesPerDay
	}
	return n
}

// Covers reports whether minute of the week m (0 = Monday 00:00) is inside
// the period. A period that starts on Sunday evening runs into Monday morning.
func (s Schedule) Covers(m int) bool {
	n := s.length()
	for _, d := range s.Days {
		start := (d-1)*minutesPerDay + s.Start
		if ((m-start)%minutesPerWeek+minutesPerWeek)%minutesPerWeek < n {
			return true
		}
	}
	return false
}

// MinuteOfWeek is the wall-clock minute of t's week in t's location
// (0 = Monday 00:00 … 10079 = Sunday 23:59).
func MinuteOfWeek(t time.Time) int {
	day := (int(t.Weekday()) + 6) % 7
	return day*minutesPerDay + t.Hour()*60 + t.Minute()
}

// RulesAt returns the rules in force at now and the index of the period they
// come from (-1: the base rules). The periods are read in the policy's stored
// zone; fallback is used only for a policy without one (rows written before
// the column existed carry no periods, so it never decides in practice).
func (p *Policy) RulesAt(now time.Time, fallback *time.Location) (Rules, int) {
	if len(p.Schedules) == 0 {
		return p.Rules, -1
	}
	loc := p.loc
	if loc == nil {
		loc = fallback
	}
	if loc == nil {
		loc = time.UTC
	}
	m := MinuteOfWeek(now.In(loc))
	for i, s := range p.Schedules {
		if s.Covers(m) {
			return s.Rules, i
		}
	}
	return p.Rules, -1
}

// maxZoneLen bounds a stored zone name (the column is VARCHAR(64)).
const maxZoneLen = 64

// LoadZone resolves a stored IANA zone name. "Local" (and "") are refused:
// they mean each replica's own TZ, which is exactly what storing the zone
// avoids.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > maxZoneLen {
		return nil, fmt.Errorf("%w: timezone must be an IANA name such as Asia/Shanghai", ErrInvalidPolicy)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w: timezone %q is not a known IANA name", ErrInvalidPolicy, name)
	}
	return loc, nil
}

// zoneName names loc for storage: its IANA name, or UTC for a zone that has
// none a replica could load the same way (Local, a fixed offset).
func zoneName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	if _, err := LoadZone(loc.String()); err != nil {
		return "UTC"
	}
	return loc.String()
}

// ParseClock reads "HH:MM" (24-hour, two digits each) as a minute of the day.
func ParseClock(v string) (int, error) {
	digit := func(i int) (int, bool) { return int(v[i] - '0'), v[i] >= '0' && v[i] <= '9' }
	if len(v) == 5 && v[2] == ':' {
		h1, ok1 := digit(0)
		h2, ok2 := digit(1)
		m1, ok3 := digit(3)
		m2, ok4 := digit(4)
		h, m := h1*10+h2, m1*10+m2
		if ok1 && ok2 && ok3 && ok4 && h <= 23 && m <= 59 {
			return h*60 + m, nil
		}
	}
	return 0, fmt.Errorf("%w: time %q must be HH:MM between 00:00 and 23:59", ErrInvalidPolicy, v)
}

// FormatClock renders a minute of the day as "HH:MM".
func FormatClock(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// NormalizeSchedules validates the periods and returns them with trimmed
// names, sorted days and normalized rules (never nil). The list order is kept:
// it is the priority.
func NormalizeSchedules(in []Schedule) ([]Schedule, error) {
	if len(in) > MaxSchedules {
		return nil, fmt.Errorf("%w: at most %d scheduled periods", ErrInvalidPolicy, MaxSchedules)
	}
	out := make([]Schedule, 0, len(in))
	for i, s := range in {
		n := i + 1
		s.Name = strings.TrimSpace(s.Name)
		if utf8.RuneCountInString(s.Name) > MaxScheduleNameLen {
			return nil, fmt.Errorf("%w: period %d: name must be at most %d characters", ErrInvalidPolicy, n, MaxScheduleNameLen)
		}
		if len(s.Days) == 0 {
			return nil, fmt.Errorf("%w: period %d: pick at least one day", ErrInvalidPolicy, n)
		}
		seen := [8]bool{}
		days := make([]int, 0, len(s.Days))
		for _, d := range s.Days {
			if d < 1 || d > 7 {
				return nil, fmt.Errorf("%w: period %d: days must be 1 (Monday) to 7 (Sunday)", ErrInvalidPolicy, n)
			}
			if !seen[d] {
				seen[d] = true
				days = append(days, d)
			}
		}
		sort.Ints(days)
		s.Days = days
		if s.Start < 0 || s.Start >= minutesPerDay || s.End < 0 || s.End >= minutesPerDay {
			return nil, fmt.Errorf("%w: period %d: start and end must be between 00:00 and 23:59", ErrInvalidPolicy, n)
		}
		r, err := s.Rules.Normalize()
		if err != nil {
			return nil, fmt.Errorf("%w: period %d: %s", ErrInvalidPolicy, n, strings.TrimPrefix(err.Error(), ErrInvalidPolicy.Error()+": "))
		}
		s.Rules = r
		out = append(out, s)
	}
	return out, nil
}

// scheduleJSON is a period as the schedules JSONB column stores it (times as
// "HH:MM", readable in the database).
type scheduleJSON struct {
	Name         string `json:"name"`
	Days         []int  `json:"days"`
	Start        string `json:"start"`
	End          string `json:"end"`
	RequestRules []Rule `json:"request_rules"`
	TokenRules   []Rule `json:"token_rules"`
}

// marshalSchedules renders the periods for the JSONB column ("[]" for none).
func marshalSchedules(in []Schedule) ([]byte, error) {
	out := make([]scheduleJSON, 0, len(in))
	for _, s := range in {
		req, tok := s.Rules.Request, s.Rules.Token
		if req == nil {
			req = []Rule{}
		}
		if tok == nil {
			tok = []Rule{}
		}
		out = append(out, scheduleJSON{Name: s.Name, Days: s.Days, Start: FormatClock(s.Start), End: FormatClock(s.End),
			RequestRules: req, TokenRules: tok})
	}
	return json.Marshal(out)
}

// parseSchedules decodes and validates the stored periods. Like the rules, a
// list that no longer validates (a hand edit) is reported, not half-applied.
func parseSchedules(raw []byte) ([]Schedule, error) {
	if len(raw) == 0 {
		return []Schedule{}, nil
	}
	var stored []scheduleJSON
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("schedules: %w", err)
	}
	in := make([]Schedule, 0, len(stored))
	for _, j := range stored {
		start, err := ParseClock(j.Start)
		if err != nil {
			return nil, fmt.Errorf("schedules: %w", err)
		}
		end, err := ParseClock(j.End)
		if err != nil {
			return nil, fmt.Errorf("schedules: %w", err)
		}
		in = append(in, Schedule{Name: j.Name, Days: j.Days, Start: start, End: end, Rules: Rules{Request: j.RequestRules, Token: j.TokenRules}})
	}
	out, err := NormalizeSchedules(in)
	if err != nil {
		return nil, fmt.Errorf("schedules: %w", err)
	}
	return out, nil
}
