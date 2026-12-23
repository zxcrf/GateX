package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// Business usage board (docs/gatex/design/business-token-board.md): three
// read-only answers over one window for a platform or team caller — the
// adoption overview (summary), the daily/hourly shape (activity) and the three
// rankings (departments, application/API key, users).
//
// Rules of the figures:
//   - The window is the caller's, already cut to the elapsed part of a period in
//     progress (BusinessWindow): every current aggregation ends at EffectiveEnd
//     and the comparison window at PrevEffectiveEnd.
//   - A usage row belongs to the CURRENT team of its user's member row
//     (gatex_members.native_user_id is unique): usage_logs keeps no team. A user
//     without an onboarded member row is the fallback row of the department
//     ranking.
//   - "Onboarded" is one predicate (businessListed): a member row that is not
//     soft-deleted, not removed, in a team that is not soft-deleted, and — for
//     every caller but the platform administrator — whose upstream user is not
//     an admin. The department ranking, the adoption figures and the activity
//     tiers all read it; the fallback is everything else, by subtraction, so the
//     parts always add up to the totals.
//   - Two token reuse figures are kept apart: context_reuse_rate is cache reads
//     over the whole input (input, cache writes, cache reads), context_reuse_share
//     is cache reads over all tokens; the three shares sum to 1.
//   - The key value never leaves the database: store.MaskedKeyExpr.
//
// Reads (scans of the window's usage_logs; every answer is one read-only
// snapshot, and nothing else touches usage_logs):
//   - BusinessSummary: three — the totals with the size buckets, the comparison
//     window's totals, and the models — plus one read of the keys and
//     applications of the window and one of the member rows (adoption).
//   - BusinessActivity: one — the daily, weekday, hour and per-account grouping
//     sets of a single statement — plus one read of the member rows (the
//     account set's days are filtered to the onboarded members in Go).
//   - BusinessRankings: two — per account and model (the department roll-up,
//     its totals, the user ranking and the top 5 / top 10), and per key and
//     model (the key/application rows, their model split and the model palette)
//     — plus small reads that never touch usage_logs: the member rows, the keys'
//     labels, and the addresses of the accounts without a member row.

// Business board constants: the accepted department sorts and key modes, the
// limits, and the folding of a model breakdown.
const (
	BusinessDeptSortTokens         = "tokens"
	BusinessDeptSortLowPenetration = "low_penetration"

	BusinessKeyModeKey = "key"
	BusinessKeyModeApp = "app"

	DefaultBusinessDeptLimit = 20
	DefaultBusinessKeyLimit  = 20
	DefaultBusinessUserLimit = 20
	// MaxBusinessLimit bounds each of the three limits.
	MaxBusinessLimit = 100
	// MaxBusinessQueryLen bounds the keyword q, in characters.
	MaxBusinessQueryLen = 100

	// BusinessModelOther holds the models of a breakdown outside the palette.
	BusinessModelOther = "__other__"

	// The activity tier modes, picked by the window's elapsed days.
	BusinessTierShort    = "short"    // <= 7 days
	BusinessTierMedium   = "medium"   // 8..14 days
	BusinessTierStandard = "standard" // >= 15 days

	// businessTopModels is the size of model_palette_order and the kept part of
	// every model breakdown.
	businessTopModels = 4
	// businessDeptTopUsers is how many users a department row carries.
	businessDeptTopUsers = 3
)

// ErrInvalidBusinessQuery: dept_sort, key_mode, one of the limits or q is
// outside its accepted values.
var ErrInvalidBusinessQuery = errors.New("gatex usage: invalid business board query")

// BusinessScope is what a board read covers: the platform administrator's whole
// tree (TeamID 0), or one team (TeamID > 0) and, when Subtree, its descendants.
// The team must lie inside ActorScopePath, otherwise domain.ErrNotFound.
type BusinessScope struct {
	ActorScopePath string
	Platform       bool
	TeamID         int64
	Subtree        bool
}

// BusinessWindow is the window of a board read and the stretch it is compared
// with. EffectiveEnd cuts the current period at the snapshot instant when the
// period is still running (IsPartial), PrevEffectiveEnd the comparison window to
// the same elapsed length; ElapsedDays is the number of elapsed natural days in
// Loc, which is also the denominator of the daily average.
type BusinessWindow struct {
	Period           string    `json:"period"`
	Start            time.Time `json:"start"`
	End              time.Time `json:"end"`
	EffectiveEnd     time.Time `json:"effective_end"`
	PrevStart        time.Time `json:"prev_start"`
	PrevEnd          time.Time `json:"prev_end"`
	PrevEffectiveEnd time.Time `json:"prev_effective_end"`
	IsPartial        bool      `json:"is_partial"`
	ElapsedDays      int       `json:"elapsed_days"`
	// Loc is the zone of every day, weekday and hour bucket; nil means UTC.
	Loc *time.Location `json:"-"`
}

// Location is the zone of the buckets; nil Loc is UTC.
func (w BusinessWindow) Location() *time.Location {
	if w.Loc == nil {
		return time.UTC
	}
	return w.Loc
}

// effectiveEnd is EffectiveEnd, or End when the caller set no cut.
func (w BusinessWindow) effectiveEnd() time.Time {
	if w.EffectiveEnd.IsZero() {
		return w.End
	}
	return w.EffectiveEnd
}

// elapsedDays is ElapsedDays, or the natural days of the window counted here
// when the caller set none: the tier table of the activity histogram must not
// fall back to the shortest one on a window of a month.
func (w BusinessWindow) elapsedDays() int {
	if w.ElapsedDays > 0 {
		return w.ElapsedDays
	}
	return businessElapsedDays(w.Start, w.effectiveEnd(), w.Location())
}

// businessElapsedDays counts the natural days of loc that [start, end) has
// begun, the day of start included: the denominator of the daily average, and
// the number of daily buckets of the activity answer.
func businessElapsedDays(start, end time.Time, loc *time.Location) int {
	year, month, day := start.In(loc).Date()
	days := 0
	for d := time.Date(year, month, day, 0, 0, 0, 0, loc); d.Before(end.In(loc)); d = d.AddDate(0, 0, 1) {
		days++
	}
	return days
}

// BusinessWindowOf is the window of a board read computed once, here, rather
// than at every caller: the calendar bounds are the caller's (usage.PeriodWindow
// or usage.CustomWindow), the cut is this function's.
//
// A period still running (end after now) is aggregated to the snapshot instant
// and compared with the same elapsed stretch of the period before it — cut by
// that period's own end, which may be shorter (28 days against the 30th day). A
// window that has not begun has nothing to compare and is ErrInvalidRange; both
// halves are bounded by MaxRange (ErrRangeTooLarge). loc nil means UTC.
func BusinessWindowOf(period string, start, end, prevStart, prevEnd, now time.Time, loc *time.Location) (BusinessWindow, error) {
	if loc == nil {
		loc = time.UTC
	}
	// The instant is stated in the window's own zone, like start/end: the answer's effective_end reads +08:00 there too.
	now = now.In(loc)
	// A window that has not begun has nothing to compare: the board never
	// guesses, it refuses.
	if !now.After(start) {
		return BusinessWindow{}, ErrInvalidRange
	}
	if end.Sub(start) > MaxRange || prevEnd.Sub(prevStart) > MaxRange {
		return BusinessWindow{}, ErrRangeTooLarge
	}
	w := BusinessWindow{
		Period: period, Start: start, End: end,
		PrevStart: prevStart, PrevEnd: prevEnd, Loc: loc,
		IsPartial: end.After(now),
	}
	w.EffectiveEnd, w.PrevEffectiveEnd = end, prevEnd
	if w.IsPartial {
		w.EffectiveEnd = businessSnapshot(start, now, loc)
		if cut := prevStart.Add(w.EffectiveEnd.Sub(start)); cut.Before(prevEnd) {
			w.PrevEffectiveEnd = cut
		}
	}
	w.ElapsedDays = businessElapsedDays(w.Start, w.EffectiveEnd, loc)
	return w, nil
}

// businessSnapshot is the instant a running period is cut at. It is cut to the
// minute, not to the microsecond: the instant is part of the window and of its
// cache key, and two reads of the same window must share one answer.
//
// Two cuts are refused and the exact instant kept instead:
//   - a cut that falls on today's midnight would leave today out of the elapsed
//     days, and the daily average and the activity series with it;
//   - a cut that does not move past start is not a cut of the window at all.
func businessSnapshot(start, now time.Time, loc *time.Location) time.Time {
	snapshot := now.Truncate(time.Minute)
	if !snapshot.After(start) {
		return now
	}
	year, month, day := now.In(loc).Date()
	if !snapshot.After(time.Date(year, month, day, 0, 0, 0, 0, loc)) {
		return now
	}
	return snapshot
}

// prevEffectiveEnd is PrevEffectiveEnd, or PrevEnd when the caller set no cut.
func (w BusinessWindow) prevEffectiveEnd() time.Time {
	if w.PrevEffectiveEnd.IsZero() {
		return w.PrevEnd
	}
	return w.PrevEffectiveEnd
}

// validate checks both halves of the window: start before (effective) end and at
// most MaxRange long.
func (w BusinessWindow) validate() error {
	if err := checkRange(w.Start, w.effectiveEnd()); err != nil {
		return err
	}
	if err := checkRange(w.PrevStart, w.prevEffectiveEnd()); err != nil {
		return err
	}
	if w.End.Sub(w.Start) > MaxRange || w.PrevEnd.Sub(w.PrevStart) > MaxRange {
		return ErrRangeTooLarge
	}
	return nil
}

// BusinessTotals are the window's sums. NewInputTokens is the uncached and
// cache-written input, ContextReuseTokens the cache reads, OutputTokens the
// generation: NewInputTokens + ContextReuseTokens + OutputTokens == TotalTokens.
// ContextReuseRate is the input-side reuse rate (null without input), the three
// shares parts of TotalTokens (they sum to 1). AvgDurationMs and
// DurationSampleCount describe the rows with a duration of their own.
type BusinessTotals struct {
	Requests            int64    `json:"requests"`
	TotalTokens         int64    `json:"total_tokens"`
	NewInputTokens      int64    `json:"new_input_tokens"`
	ContextReuseTokens  int64    `json:"context_reuse_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	NewInputShare       float64  `json:"new_input_share"`
	ContextReuseShare   float64  `json:"context_reuse_share"`
	OutputShare         float64  `json:"output_share"`
	Cost                float64  `json:"cost"`
	AvgDurationMs       *float64 `json:"avg_duration_ms"`
	DurationSampleCount int64    `json:"duration_sample_count"`
}

// BusinessPrevTotals are the comparison window's sums.
type BusinessPrevTotals struct {
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
}

// BusinessAdoption is how much of the organisation uses the gateway:
// ActiveMembers over TotalMembers (Penetration, null without a member), the
// teams with an active member, and the keys and applications with usage.
// ActiveUsersTotal counts every account with usage, fallback ones included, and
// is not the penetration numerator.
type BusinessAdoption struct {
	ActiveMembers    int64    `json:"active_members"`
	TotalMembers     int64    `json:"total_members"`
	ActiveUsersTotal int64    `json:"active_users_total"`
	Penetration      *float64 `json:"penetration"`
	CoveredTeams     int64    `json:"covered_teams"`
	ActiveKeys       int64    `json:"active_keys"`
	NamedKeys        int64    `json:"named_keys"`
	DistinctApps     int64    `json:"distinct_apps"`
}

// BusinessRequestSizeBuckets splits the window's requests by their tokens; the
// five counts sum to the window's requests.
type BusinessRequestSizeBuckets struct {
	Light             int64 `json:"light"`
	Medium            int64 `json:"medium"`
	Heavy             int64 `json:"heavy"`
	Ultra             int64 `json:"ultra"`
	ZeroTokenRequests int64 `json:"zero_token_requests"`
}

// BusinessModelRow is one model of the window.
type BusinessModelRow struct {
	Model               string   `json:"model"`
	Requests            int64    `json:"requests"`
	CallShare           float64  `json:"call_share"`
	TotalTokens         int64    `json:"total_tokens"`
	TokenShare          float64  `json:"token_share"`
	AvgTokensPerRequest *float64 `json:"avg_tokens_per_request"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	Cost                float64  `json:"cost"`
	AvgDurationMs       *float64 `json:"avg_duration_ms"`
}

// BusinessSummaryResult is the answer of BusinessSummary.
type BusinessSummaryResult struct {
	Window             BusinessWindow             `json:"window"`
	Timezone           string                     `json:"timezone"`
	SnapshotAt         time.Time                  `json:"snapshot_at"`
	Totals             BusinessTotals             `json:"totals"`
	PrevTotals         BusinessPrevTotals         `json:"prev_totals"`
	Adoption           BusinessAdoption           `json:"adoption"`
	RequestSizeBuckets BusinessRequestSizeBuckets `json:"request_size_buckets"`
	Models             []BusinessModelRow         `json:"models"`
}

// BusinessDaily is one natural day of the window in the caller's zone.
type BusinessDaily struct {
	Date        string  `json:"date"`
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
	DAU         int64   `json:"dau"`
}

// BusinessActivityTier is one tier of the activity histogram; MaxDays nil is
// open-ended.
type BusinessActivityTier struct {
	Key     string  `json:"key"`
	MinDays int     `json:"min_days"`
	MaxDays *int    `json:"max_days"`
	Users   int64   `json:"users"`
	Share   float64 `json:"share"`
}

// BusinessActivityTiers are the three tiers of the window's mode.
type BusinessActivityTiers struct {
	Mode  string                 `json:"mode"`
	Tiers []BusinessActivityTier `json:"tiers"`
}

// BusinessWeekday is one ISO weekday (1 = Monday .. 7 = Sunday).
type BusinessWeekday struct {
	DOW         int   `json:"dow"`
	Requests    int64 `json:"requests"`
	TotalTokens int64 `json:"total_tokens"`
}

// BusinessHour is one hour of the day (0..23).
type BusinessHour struct {
	Hour        int   `json:"hour"`
	Requests    int64 `json:"requests"`
	TotalTokens int64 `json:"total_tokens"`
}

// BusinessActivityResult is the answer of BusinessActivity.
type BusinessActivityResult struct {
	Window BusinessWindow `json:"window"`
	// Timezone is the zone of every bucket.
	Timezone      string                `json:"timezone"`
	Daily         []BusinessDaily       `json:"daily"`
	PeakDAU       int64                 `json:"peak_dau"`
	PeakDate      *string               `json:"peak_date"`
	ActivityTiers BusinessActivityTiers `json:"activity_tiers"`
	Weekdays      []BusinessWeekday     `json:"weekdays"`
	Hours         []BusinessHour        `json:"hours"`
	PeakHour      *int                  `json:"peak_hour"`
}

// BusinessDepartmentTotals are the sums of every department of the scope (the
// limit and the keyword do not apply).
type BusinessDepartmentTotals struct {
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
}

// BusinessDepartmentUser is one of a department's heaviest users.
type BusinessDepartmentUser struct {
	NativeUserID int64  `json:"native_user_id"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	TotalTokens  int64  `json:"total_tokens"`
}

// BusinessDepartment is one department of the ranking: a direct child team of
// the view root with its subtree rolled up, the view root's own members
// (IsSelf), or the fallback row of the usage no onboarded member row owns
// (IsFallback, TeamID 0).
type BusinessDepartment struct {
	TeamID        int64   `json:"team_id"`
	TeamCode      string  `json:"team_code"`
	TeamName      string  `json:"team_name"`
	Path          string  `json:"path"`
	Depth         int     `json:"depth"`
	IsFallback    bool    `json:"is_fallback"`
	IsSelf        bool    `json:"is_self"`
	Requests      int64   `json:"requests"`
	TotalTokens   int64   `json:"total_tokens"`
	TokenShare    float64 `json:"token_share"`
	Cost          float64 `json:"cost"`
	ActiveMembers int64   `json:"active_members"`
	TotalMembers  int64   `json:"total_members"`
	// Penetration is ActiveMembers over TotalMembers, null without a member.
	Penetration *float64                 `json:"penetration"`
	TopUsers    []BusinessDepartmentUser `json:"top_users"`
}

// BusinessDepartmentsOthers sums the departments the limit left out (only with
// no keyword and a truncated list).
type BusinessDepartmentsOthers struct {
	TeamCount   int     `json:"team_count"`
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
}

// BusinessDepartments is the department ranking. Only without a keyword do the
// items plus Others sum to Totals.
type BusinessDepartments struct {
	Totals           BusinessDepartmentTotals   `json:"totals"`
	TotalDepartments int                        `json:"total_departments"`
	Truncated        bool                       `json:"truncated"`
	Others           *BusinessDepartmentsOthers `json:"others"`
	Items            []BusinessDepartment       `json:"items"`
}

// BusinessModelTokens is one model of a breakdown.
type BusinessModelTokens struct {
	Model       string `json:"model"`
	TotalTokens int64  `json:"total_tokens"`
}

// BusinessKey is one row of the application / API key ranking: a key (key mode)
// or every key carrying one application name (app mode).
type BusinessKey struct {
	KeyID       int64    `json:"key_id"`
	KeyIDs      []int64  `json:"key_ids"`
	KeyCount    int      `json:"key_count"`
	KeyName     string   `json:"key_name"`
	KeyNames    []string `json:"key_names"`
	MaskedKey   string   `json:"masked_key"`
	AppName     string   `json:"app_name"`
	OwnerCount  int      `json:"owner_count"`
	OwnerUserID int64    `json:"owner_user_id"`
	OwnerName   string   `json:"owner_name"`
	OwnerEmail  string   `json:"owner_email"`
	TeamCount   int      `json:"team_count"`
	TeamID      int64    `json:"team_id"`
	TeamName    string   `json:"team_name"`
	Requests    int64    `json:"requests"`
	TotalTokens int64    `json:"total_tokens"`
	Cost        float64  `json:"cost"`
	// Editable: the row is one live key whose owner holds an onboarded member
	// row of the scope, exactly what teamsvc.SetKeyApp accepts.
	Editable       bool                  `json:"editable"`
	ModelBreakdown []BusinessModelTokens `json:"model_breakdown"`
}

// BusinessKeys is the application / API key ranking.
type BusinessKeys struct {
	Mode            string        `json:"mode"`
	UnnamedKeyCount int           `json:"unnamed_key_count"`
	TotalItems      int           `json:"total_items"`
	Truncated       bool          `json:"truncated"`
	Items           []BusinessKey `json:"items"`
}

// BusinessUser is one row of the user ranking.
type BusinessUser struct {
	NativeUserID int64  `json:"native_user_id"`
	MemberID     int64  `json:"member_id"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	TeamID       int64  `json:"team_id"`
	TeamName     string `json:"team_name"`
	// IsFallback: no onboarded member row owns the usage.
	IsFallback          bool                  `json:"is_fallback"`
	ActiveDays          int                   `json:"active_days"`
	ModelCount          int                   `json:"model_count"`
	Requests            int64                 `json:"requests"`
	TotalTokens         int64                 `json:"total_tokens"`
	AvgTokensPerRequest *float64              `json:"avg_tokens_per_request"`
	Cost                float64               `json:"cost"`
	ModelBreakdown      []BusinessModelTokens `json:"model_breakdown"`
}

// BusinessUsers is the user ranking; the two concentration shares are parts of
// the window's whole token total and do not follow the keyword.
type BusinessUsers struct {
	TotalUsers      int            `json:"total_users"`
	Truncated       bool           `json:"truncated"`
	Top5TokenShare  float64        `json:"top5_token_share"`
	Top10TokenShare float64        `json:"top10_token_share"`
	Items           []BusinessUser `json:"items"`
}

// BusinessRankingsResult is the answer of BusinessRankings.
type BusinessRankingsResult struct {
	Window            BusinessWindow      `json:"window"`
	Timezone          string              `json:"timezone"`
	ModelPaletteOrder []string            `json:"model_palette_order"`
	Departments       BusinessDepartments `json:"departments"`
	Keys              BusinessKeys        `json:"keys"`
	Users             BusinessUsers       `json:"users"`
}

// BusinessRankingsQuery is what the caller asks of the rankings. Zero values
// take the defaults: dept_sort tokens, key mode key, 20 rows each, no keyword.
type BusinessRankingsQuery struct {
	DeptSort  string
	DeptLimit int
	KeyLimit  int
	UserLimit int
	KeyMode   string
	Q         string
}

// normalize fills the defaults in and checks every field
// (ErrInvalidBusinessQuery). Normalizing twice changes nothing.
func (q *BusinessRankingsQuery) normalize() error {
	if q.DeptSort == "" {
		q.DeptSort = BusinessDeptSortTokens
	}
	if q.KeyMode == "" {
		q.KeyMode = BusinessKeyModeKey
	}
	if q.DeptLimit == 0 {
		q.DeptLimit = DefaultBusinessDeptLimit
	}
	if q.KeyLimit == 0 {
		q.KeyLimit = DefaultBusinessKeyLimit
	}
	if q.UserLimit == 0 {
		q.UserLimit = DefaultBusinessUserLimit
	}
	q.Q = strings.TrimSpace(q.Q)
	switch {
	case q.DeptSort != BusinessDeptSortTokens && q.DeptSort != BusinessDeptSortLowPenetration,
		q.KeyMode != BusinessKeyModeKey && q.KeyMode != BusinessKeyModeApp,
		q.DeptLimit < 1, q.DeptLimit > MaxBusinessLimit,
		q.KeyLimit < 1, q.KeyLimit > MaxBusinessLimit,
		q.UserLimit < 1, q.UserLimit > MaxBusinessLimit,
		utf8.RuneCountInString(q.Q) > MaxBusinessQueryLen:
		return ErrInvalidBusinessQuery
	}
	return nil
}

// Normalize fills the defaults in and checks every field, as the reads do
// (ErrInvalidBusinessQuery), so a caller that keys a cache by the query can
// normalize it first and key by the values the read will actually see.
func (q *BusinessRankingsQuery) Normalize() error {
	return q.normalize()
}

// businessScope is a resolved BusinessScope: nil team is the platform view.
type businessScope struct {
	platform bool
	team     *domain.Team
	subtree  bool
}

// businessScope resolves the caller's scope; a team outside actorScopePath is
// not found, like a missing one.
func (s *Service) businessScope(ctx context.Context, sc BusinessScope) (*businessScope, error) {
	if sc.TeamID <= 0 {
		return &businessScope{platform: sc.Platform}, nil
	}
	team, err := s.st.GetTeamByIDRaw(ctx, sc.TeamID)
	if err != nil {
		return nil, err
	}
	if !domain.InScope(sc.ActorScopePath, team.Path) {
		return nil, domain.ErrNotFound
	}
	return &businessScope{platform: sc.Platform, team: team, subtree: sc.Subtree}, nil
}

// memberCond is the team condition over gatex_members m joined to gatex_teams t
// ("" for the platform view); its values are parameters.
func (b *businessScope) memberCond(param func(any) string) string {
	if b.team == nil {
		return ""
	}
	if b.subtree {
		return `t.path LIKE ` + param(likeEscape(b.team.Path)) + ` || '%'`
	}
	return `m.team_id = ` + param(b.team.ID)
}

// usageCond is the predicate over usage_logs ul that limits the rows to the
// scope: the users holding a member row (of any state) of the team(s), and for
// every caller but the platform administrator no upstream admin's rows.
func (b *businessScope) usageCond(param func(any) string) string {
	var conds []string
	if b.team != nil {
		var team string
		if b.subtree {
			team = `bt.path LIKE ` + param(likeEscape(b.team.Path)) + ` || '%'`
		} else {
			team = `bm.team_id = ` + param(b.team.ID)
		}
		conds = append(conds, `ul.user_id IN (SELECT bm.native_user_id FROM gatex_members bm
  JOIN gatex_teams bt ON bt.id = bm.team_id WHERE `+team+`)`)
	}
	if !b.platform {
		conds = append(conds, businessNotAdminOfUsage)
	}
	return strings.Join(conds, " AND ")
}

// listedCond is the onboarded-member predicate over m and t, with the upstream
// admin exclusion of a non-platform caller.
func (b *businessScope) listedCond() string {
	if b.platform {
		return businessListed
	}
	return businessListed + ` AND ` + businessNotAdmin
}

// businessListed is the single "onboarded" predicate of the board: a member row
// that is not soft-deleted, not removed, of a team that is not soft-deleted. The
// fallback of the department ranking is its strict complement.
const businessListed = `m.id IS NOT NULL AND m.deleted_at IS NULL AND m.status <> 'removed' AND t.deleted_at IS NULL`

// businessNotAdmin excludes a member row whose upstream user is an
// administrator (invisible to everyone but the platform administrator).
const businessNotAdmin = `NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')`

// businessNotAdminOfUsage is the same exclusion over the usage rows ul, for the
// reads that join no member row.
const businessNotAdminOfUsage = `NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = ul.user_id AND ua.role = 'admin')`

// businessAppName is the application name of a key, trimmed; empty when unnamed.
const businessAppName = `COALESCE(btrim(ka.app_name), '')`

// businessWindowCond is the window predicate over usage_logs ul: $1 start
// (inclusive), $2 end (exclusive).
const businessWindowCond = `ul.created_at >= $1 AND ul.created_at < $2`

// businessTokenOf is one usage row's tokens.
const businessTokenOf = `(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens)`

// businessTokenSum sums the tokens of the usage rows ul.
const businessTokenSum = `COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)`

// businessCostSum follows upstream's success filter (actual_cost > 0).
const businessCostSum = `COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`

// businessWhere joins the non-empty predicates into a WHERE clause.
func businessWhere(conds ...string) string {
	var keep []string
	for _, c := range conds {
		if c != "" {
			keep = append(keep, c)
		}
	}
	if len(keep) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(keep, " AND ")
}

// businessShare is part over whole, 0 without a whole.
func businessShare(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

// businessRatio is part over whole, nil without a whole.
func businessRatio(part, whole int64) *float64 {
	if whole <= 0 {
		return nil
	}
	v := float64(part) / float64(whole)
	return &v
}

// BusinessSummary is the adoption overview of the scope over the window: the
// totals, the comparison window's totals, the adoption figures, the request size
// buckets and the model table.
func (s *Service) BusinessSummary(ctx context.Context, sc BusinessScope, w BusinessWindow) (*BusinessSummaryResult, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return nil, err
	}
	res := &BusinessSummaryResult{
		Window:     w,
		Timezone:   w.Location().String(),
		SnapshotAt: s.now().UTC(),
		Models:     []BusinessModelRow{},
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		if err := businessSummaryTotals(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessSummaryPrevTotals(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessSummaryModels(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessSummaryAdoption(ctx, tx, bs, w, res); err != nil {
			return err
		}
		return businessSummaryKeysApps(ctx, tx, bs, w, res)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business summary: %w", err)
	}
	res.Totals.finish()
	if res.Adoption.TotalMembers > 0 {
		res.Adoption.Penetration = businessRatio(res.Adoption.ActiveMembers, res.Adoption.TotalMembers)
	}
	for i := range res.Models {
		m := &res.Models[i]
		m.CallShare = businessShare(m.Requests, res.Totals.Requests)
		m.TokenShare = businessShare(m.TotalTokens, res.Totals.TotalTokens)
	}
	return res, nil
}

// finish derives the reuse rate and the three shares of the totals; the shares
// sum to 1.
func (t *BusinessTotals) finish() {
	t.ContextReuseRate = businessRatio(t.ContextReuseTokens, t.NewInputTokens+t.ContextReuseTokens)
	t.NewInputShare = businessShare(t.NewInputTokens, t.TotalTokens)
	t.ContextReuseShare = businessShare(t.ContextReuseTokens, t.TotalTokens)
	t.OutputShare = businessShare(t.OutputTokens, t.TotalTokens)
}

// businessSummaryTotals reads the window's sums, the size buckets and the
// distinct accounts and keys in one scan.
func businessSummaryTotals(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	var (
		in, cacheCreation, cacheRead, out int64
		avgDuration                       sql.NullFloat64
	)
	query := `SELECT COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.cache_creation_tokens), 0),
       COALESCE(SUM(ul.cache_read_tokens), 0), COALESCE(SUM(ul.output_tokens), 0),
       ` + businessCostSum + `,
       AVG(ul.duration_ms) FILTER (WHERE ul.duration_ms > 0),
       COUNT(*) FILTER (WHERE ul.duration_ms > 0),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 1 AND 2000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 2001 AND 10000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 10001 AND 50000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` > 50000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` = 0),
       COUNT(DISTINCT ul.user_id), COUNT(DISTINCT ul.api_key_id)
FROM usage_logs ul` + cond
	b := &res.RequestSizeBuckets
	if err := tx.QueryRowContext(ctx, query, a.args...).Scan(&res.Totals.Requests, &in, &cacheCreation, &cacheRead, &out,
		&res.Totals.Cost, &avgDuration, &res.Totals.DurationSampleCount,
		&b.Light, &b.Medium, &b.Heavy, &b.Ultra, &b.ZeroTokenRequests,
		&res.Adoption.ActiveUsersTotal, &res.Adoption.ActiveKeys); err != nil {
		return err
	}
	t := &res.Totals
	t.NewInputTokens = in + cacheCreation
	t.ContextReuseTokens = cacheRead
	t.OutputTokens = out
	t.TotalTokens = in + cacheCreation + cacheRead + out
	if avgDuration.Valid {
		v := avgDuration.Float64
		t.AvgDurationMs = &v
	}
	return nil
}

// businessSummaryPrevTotals reads the comparison window's sums.
func businessSummaryPrevTotals(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.PrevStart, w.prevEffectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT COUNT(*), ` + businessTokenSum + `, ` + businessCostSum + `
FROM usage_logs ul` + cond
	p := &res.PrevTotals
	return tx.QueryRowContext(ctx, query, a.args...).Scan(&p.Requests, &p.TotalTokens, &p.Cost)
}

// businessSummaryModels reads the window's per-model sums.
func businessSummaryModels(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT ul.model, COUNT(*), ` + businessTokenSum + `,
       COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.cache_creation_tokens), 0), COALESCE(SUM(ul.cache_read_tokens), 0),
       ` + businessCostSum + `,
       AVG(ul.duration_ms) FILTER (WHERE ul.duration_ms > 0)
FROM usage_logs ul` + cond + `
GROUP BY ul.model
ORDER BY 3 DESC, 2 DESC, ul.model ASC`
	return eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			m                 BusinessModelRow
			in, cacheCreation int64
			cacheRead         int64
			avgDuration       sql.NullFloat64
		)
		if err := rows.Scan(&m.Model, &m.Requests, &m.TotalTokens, &in, &cacheCreation, &cacheRead,
			&m.Cost, &avgDuration); err != nil {
			return err
		}
		m.ContextReuseRate = businessRatio(cacheRead, in+cacheCreation+cacheRead)
		m.AvgTokensPerRequest = businessRatio(m.TotalTokens, m.Requests)
		if avgDuration.Valid {
			v := avgDuration.Float64
			m.AvgDurationMs = &v
		}
		res.Models = append(res.Models, m)
		return nil
	}, query, a.args...)
}

// businessSummaryAdoption reads the onboarded member figures: how many there
// are, how many were active, and in how many teams.
func businessSummaryAdoption(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	active := `EXISTS (SELECT 1 FROM usage_logs u2 WHERE u2.user_id = m.native_user_id
  AND u2.created_at >= $1 AND u2.created_at < $2)`
	cond := businessWhere(bs.listedCond(), bs.memberCond(a.param))
	query := `SELECT COUNT(DISTINCT m.native_user_id),
       COUNT(DISTINCT m.native_user_id) FILTER (WHERE ` + active + `),
       COUNT(DISTINCT t.id) FILTER (WHERE ` + active + `)
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id` + cond
	ad := &res.Adoption
	return tx.QueryRowContext(ctx, query, a.args...).Scan(&ad.TotalMembers, &ad.ActiveMembers, &ad.CoveredTeams)
}

// businessSummaryKeysApps reads how many keys and applications the window's
// usage comes from; a key is named when it has an application name.
func businessSummaryKeysApps(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	named := businessAppName + ` <> ''`
	cond := businessWhere(businessWindowCond, `ul.api_key_id IS NOT NULL`, named, bs.usageCond(a.param))
	query := `SELECT COUNT(DISTINCT ul.api_key_id), COUNT(DISTINCT ` + businessAppName + `)
FROM usage_logs ul
LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = ul.api_key_id` + cond
	return tx.QueryRowContext(ctx, query, a.args...).Scan(&res.Adoption.NamedKeys, &res.Adoption.DistinctApps)
}

// BusinessActivity is the daily, weekly and hourly shape of the window: the
// daily series filled for the elapsed days only, the peak day and hour (null
// without tokens), the activity histogram of the onboarded members and the
// weekday and hour totals. One scan of the window's usage rows answers all of
// them (see businessActivityCalendar); the tiers come from its per-account set,
// filtered to the onboarded members in Go.
func (s *Service) BusinessActivity(ctx context.Context, sc BusinessScope, w BusinessWindow) (*BusinessActivityResult, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return nil, err
	}
	res := &BusinessActivityResult{
		Window:   w,
		Timezone: w.Location().String(),
		Daily:    []BusinessDaily{},
		Weekdays: make([]BusinessWeekday, 7),
		Hours:    make([]BusinessHour, 24),
	}
	for i := range res.Weekdays {
		res.Weekdays[i].DOW = i + 1
	}
	for i := range res.Hours {
		res.Hours[i].Hour = i
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		members, _, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		days, err := businessActivityCalendar(ctx, tx, bs, w, res)
		if err != nil {
			return err
		}
		businessActivityTiers(res, w, members, days)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business activity: %w", err)
	}
	for i := range res.Daily {
		d := &res.Daily[i]
		if d.DAU > res.PeakDAU {
			res.PeakDAU = d.DAU
		}
	}
	tokens := int64(0)
	for i := range res.Daily {
		d := &res.Daily[i]
		if d.TotalTokens > tokens {
			tokens = d.TotalTokens
			date := d.Date
			res.PeakDate = &date
		}
	}
	tokens = 0
	for i := range res.Hours {
		h := &res.Hours[i]
		if h.TotalTokens > tokens {
			tokens = h.TotalTokens
			hour := h.Hour
			res.PeakHour = &hour
		}
	}
	return res, nil
}

// businessActivityCalendar reads the daily, weekday, hour and per-account sums
// of the window in ONE scan of its usage rows: the four GROUPING SETS of the
// statement share the read — the daily rows carry the DAU, the weekday and hour
// sets their sums, the account set each account's active natural days (the
// activity tiers' input). The series are then filled for the elapsed natural
// days in Go.
func businessActivityCalendar(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessActivityResult) (map[int64]int, error) {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	local := `(ul.created_at AT TIME ZONE ` + tz + `)`
	day := local + `::date`
	dow := `EXTRACT(ISODOW FROM ` + local + `)::int`
	hour := `EXTRACT(HOUR FROM ` + local + `)::int`
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT ` + day + `, ` + dow + `, ` + hour + `, ul.user_id, COUNT(*),
       ` + businessTokenSum + `, ` + businessCostSum + `, COUNT(DISTINCT ul.user_id),
       COUNT(DISTINCT ` + day + `)
FROM usage_logs ul` + cond + `
GROUP BY GROUPING SETS ((` + day + `), (` + dow + `), (` + hour + `), (ul.user_id))`
	byDate := map[string]*BusinessDaily{}
	days := map[int64]int{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			date        sql.NullTime
			weekday     sql.NullInt64
			hourOfDay   sql.NullInt64
			uid         sql.NullInt64
			requests    int64
			totalTokens int64
			cost        float64
			dau         int64
			activeDays  int
		)
		if err := rows.Scan(&date, &weekday, &hourOfDay, &uid, &requests, &totalTokens, &cost, &dau, &activeDays); err != nil {
			return err
		}
		switch {
		case date.Valid:
			key := date.Time.Format("2006-01-02")
			byDate[key] = &BusinessDaily{
				Date: key, Requests: requests, TotalTokens: totalTokens, Cost: cost, DAU: dau,
			}
		case weekday.Valid:
			if weekday.Int64 >= 1 && weekday.Int64 <= 7 {
				res.Weekdays[weekday.Int64-1].Requests = requests
				res.Weekdays[weekday.Int64-1].TotalTokens = totalTokens
			}
		case hourOfDay.Valid:
			if hourOfDay.Int64 >= 0 && hourOfDay.Int64 <= 23 {
				res.Hours[hourOfDay.Int64].Requests = requests
				res.Hours[hourOfDay.Int64].TotalTokens = totalTokens
			}
		case uid.Valid:
			days[uid.Int64] = activeDays
		}
		return nil
	}, query, a.args...)
	if err != nil {
		return nil, err
	}
	// The elapsed natural days of the window: [start, effective_end) contains
	// the instant of each of them, so a day that has not begun has no bar.
	loc := w.Location()
	year, month, date := w.Start.In(loc).Date()
	dayStart := time.Date(year, month, date, 0, 0, 0, 0, loc)
	for end := w.effectiveEnd().In(loc); dayStart.Before(end); dayStart = dayStart.AddDate(0, 0, 1) {
		key := dayStart.Format("2006-01-02")
		if d, ok := byDate[key]; ok {
			res.Daily = append(res.Daily, *d)
			continue
		}
		res.Daily = append(res.Daily, BusinessDaily{Date: key})
	}
	return days, nil
}

// businessActivityTiers counts the onboarded members by their number of active
// natural days in the window, in the tiers of the window's mode; the three
// counts sum to the adoption's active members. The days come from the window's
// own scan, filtered to the accounts holding an onboarded member row.
func businessActivityTiers(res *BusinessActivityResult, w BusinessWindow, members map[int64]*businessMember, days map[int64]int) {
	mode := businessTierMode(w.elapsedDays())
	defs := businessTierDefs(mode)
	counts := make([]int64, len(defs))
	var active int64
	for uid, n := range days {
		m := members[uid]
		if m == nil || !m.listed {
			continue
		}
		active++
		for i, d := range defs {
			if n >= d.MinDays && (d.MaxDays == 0 || n <= d.MaxDays) {
				counts[i]++
				break
			}
		}
	}
	res.ActivityTiers = BusinessActivityTiers{Mode: mode, Tiers: make([]BusinessActivityTier, len(defs))}
	for i, d := range defs {
		tier := BusinessActivityTier{Key: d.Key, MinDays: d.MinDays, Users: counts[i]}
		if d.MaxDays > 0 {
			maxDays := d.MaxDays
			tier.MaxDays = &maxDays
		}
		tier.Share = businessShare(counts[i], active)
		res.ActivityTiers.Tiers[i] = tier
	}
}

// businessTierMode picks the activity tier table of a window from its elapsed
// days.
func businessTierMode(elapsedDays int) string {
	switch {
	case elapsedDays <= 7:
		return BusinessTierShort
	case elapsedDays <= 14:
		return BusinessTierMedium
	default:
		return BusinessTierStandard
	}
}

// businessTierDef is one tier of a mode; MaxDays 0 is open-ended.
type businessTierDef struct {
	Key     string
	MinDays int
	MaxDays int
}

// businessTierDefs are the three tiers of a mode: low, regular, high.
func businessTierDefs(mode string) []businessTierDef {
	switch mode {
	case BusinessTierShort:
		return []businessTierDef{
			{Key: "low", MinDays: 1, MaxDays: 1},
			{Key: "regular", MinDays: 2, MaxDays: 3},
			{Key: "high", MinDays: 4},
		}
	case BusinessTierMedium:
		return []businessTierDef{
			{Key: "low", MinDays: 1, MaxDays: 2},
			{Key: "regular", MinDays: 3, MaxDays: 5},
			{Key: "high", MinDays: 6},
		}
	default:
		return []businessTierDef{
			{Key: "low", MinDays: 1, MaxDays: 2},
			{Key: "regular", MinDays: 3, MaxDays: 9},
			{Key: "high", MinDays: 10},
		}
	}
}

// BusinessRankings is the three rankings of the scope over the window: the
// departments (the view root's direct children with their subtrees rolled up,
// the root's own members and the fallback), the applications or API keys, and
// the users with their model breakdown, plus the model palette order.
//
// Two scans of the window's usage rows serve all three rankings (the grouping
// sets keep each read down to one pass):
//   - GROUP BY ul.user_id: every account's requests, tokens and cost — the
//     department roll-up, the department totals (the sum of these rows), the
//     user ranking and the top 5 / top 10 concentration.
//   - GROUP BY ul.api_key_id, ul.model: every key's usage, every key's model
//     split and the model palette.
//
// The chosen users take no read of their own: the first scan already carries
// each account's active natural days and model split, so the ranking is summed
// up in Go. Every other read is of the team tree, the member rows or api_keys,
// never of the window's usage_logs.
func (s *Service) BusinessRankings(ctx context.Context, sc BusinessScope, w BusinessWindow, q BusinessRankingsQuery) (*BusinessRankingsResult, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	if err := q.normalize(); err != nil {
		return nil, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return nil, err
	}
	res := &BusinessRankingsResult{
		Window:            w,
		Timezone:          w.Location().String(),
		ModelPaletteOrder: []string{},
		Departments:       BusinessDepartments{Items: []BusinessDepartment{}},
		Keys:              BusinessKeys{Mode: q.KeyMode, Items: []BusinessKey{}},
		Users:             BusinessUsers{Items: []BusinessUser{}},
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		members, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		keys, models, err := businessKeyScan(ctx, tx, bs, w)
		if err != nil {
			return err
		}
		res.ModelPaletteOrder = businessModelPaletteOrder(models)
		usage, err := businessUserScan(ctx, tx, bs, w)
		if err != nil {
			return err
		}
		if err := businessDepartments(ctx, tx, bs, w, q, res, usage, members, memberList); err != nil {
			return err
		}
		if err := businessKeys(ctx, tx, bs, w, q, res, keys, members); err != nil {
			return err
		}
		return businessUsers(ctx, tx, bs, w, q, res, usage, members)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business rankings: %w", err)
	}
	return res, nil
}

// businessMember is one member row the rankings read: the account's row, its
// team and its person, with the single onboarded predicate evaluated.
type businessMember struct {
	nativeUserID  int64
	memberID      int64
	teamID        int64
	teamName      string
	path          string
	displayName   string
	gatexEmail    string
	upstreamEmail string
	listed        bool
}

// name is what the ranking shows for the member: the display name, else the
// GateX address, else the upstream one.
func (m *businessMember) name() string {
	switch {
	case m == nil:
		return ""
	case m.displayName != "":
		return m.displayName
	case m.gatexEmail != "":
		return m.gatexEmail
	}
	return m.upstreamEmail
}

// email is the member's address, the GateX one when there is one.
func (m *businessMember) email() string {
	switch {
	case m == nil:
		return ""
	case m.gatexEmail != "":
		return m.gatexEmail
	}
	return m.upstreamEmail
}

// businessMemberRows reads every member row of the scope with its team and its
// person: the member base of the department ranking and the labels of the user
// and key rankings. One read of gatex_members, never of usage_logs.
func businessMemberRows(ctx context.Context, tx *sql.Tx, bs *businessScope) (map[int64]*businessMember, []*businessMember, error) {
	a := &sqlArgs{}
	cond := businessWhere(bs.memberCond(a.param))
	query := `SELECT m.native_user_id, m.id, m.team_id, COALESCE(t.name, ''), COALESCE(t.path, ''),
       COALESCE(gu.display_name, ''), COALESCE(gu.email, ''), COALESCE(gus.email, ''),
       (` + bs.listedCond() + `)
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id
LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
LEFT JOIN gatex_gateway_users gus ON gus.id = m.native_user_id` + cond
	by := map[int64]*businessMember{}
	var list []*businessMember
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var m businessMember
		if err := rows.Scan(&m.nativeUserID, &m.memberID, &m.teamID, &m.teamName, &m.path,
			&m.displayName, &m.gatexEmail, &m.upstreamEmail, &m.listed); err != nil {
			return err
		}
		mem := m
		by[mem.nativeUserID] = &mem
		list = append(list, &mem)
		return nil
	}, query, a.args...)
	return by, list, err
}

// businessUserUsage is one account's usage of the window: the first of the two
// scans of its usage rows, its active natural days and its models included.
type businessUserUsage struct {
	uid        int64
	requests   int64
	tokens     int64
	cost       float64
	activeDays int
	models     map[string]int64
}

// businessUserScan reads the window's usage per account and per model in one
// pass: the two GROUPING SETS of the statement give each account's totals (with
// its active natural days) and its model split, so the user ranking needs no
// second read of the window.
func businessUserScan(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow) ([]businessUserUsage, error) {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT ul.user_id, ul.model, COUNT(*), ` + businessTokenSum + `, ` + businessCostSum + `,
       COUNT(DISTINCT (ul.created_at AT TIME ZONE ` + tz + `)::date)
FROM usage_logs ul` + cond + `
GROUP BY GROUPING SETS ((ul.user_id), (ul.user_id, ul.model))`
	by := map[int64]*businessUserUsage{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			uid      int64
			model    sql.NullString
			requests int64
			tokens   int64
			cost     float64
			days     int
		)
		if err := rows.Scan(&uid, &model, &requests, &tokens, &cost, &days); err != nil {
			return err
		}
		u := by[uid]
		if u == nil {
			u = &businessUserUsage{uid: uid, models: map[string]int64{}}
			by[uid] = u
		}
		if model.Valid {
			u.models[model.String] += tokens
			return nil
		}
		u.requests, u.tokens, u.cost, u.activeDays = requests, tokens, cost, days
		return nil
	}, query, a.args...)
	if err != nil {
		return nil, err
	}
	out := make([]businessUserUsage, 0, len(by))
	for _, u := range by {
		out = append(out, *u)
	}
	return out, nil
}

// businessKeyUsage is one key's usage of the window, its models included.
type businessKeyUsage struct {
	requests int64
	tokens   int64
	cost     float64
	models   map[string]int64
}

// businessModelUsage is one model's usage of the whole window, keyless rows
// included: the palette's order.
type businessModelUsage struct {
	requests int64
	tokens   int64
}

// businessKeyScan reads the window's usage per key and model in one pass: every
// key's row, every key's model split and the model totals of the palette. The
// group 0 is the usage without a key (it counts for the palette only).
func businessKeyScan(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow) (map[int64]*businessKeyUsage, map[string]*businessModelUsage, error) {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	keys := map[int64]*businessKeyUsage{}
	models := map[string]*businessModelUsage{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			kid      int64
			model    string
			requests int64
			tokens   int64
			cost     float64
		)
		if err := rows.Scan(&kid, &model, &requests, &tokens, &cost); err != nil {
			return err
		}
		if kid > 0 {
			u := keys[kid]
			if u == nil {
				u = &businessKeyUsage{models: map[string]int64{}}
				keys[kid] = u
			}
			u.requests += requests
			u.tokens += tokens
			u.cost += cost
			u.models[model] += tokens
		}
		m := models[model]
		if m == nil {
			m = &businessModelUsage{}
			models[model] = m
		}
		m.requests += requests
		m.tokens += tokens
		return nil
	}, `SELECT COALESCE(ul.api_key_id, 0), ul.model, COUNT(*), `+businessTokenSum+`, `+businessCostSum+`
FROM usage_logs ul`+cond+`
GROUP BY 1, 2`, a.args...)
	return keys, models, err
}

// businessModelPaletteOrder is the window's heaviest models — tokens, then
// calls, then name — the order every model breakdown keeps.
func businessModelPaletteOrder(models map[string]*businessModelUsage) []string {
	out := make([]string, 0, len(models))
	for model := range models {
		out = append(out, model)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := models[out[i]], models[out[j]]
		if a.tokens != b.tokens {
			return a.tokens > b.tokens
		}
		if a.requests != b.requests {
			return a.requests > b.requests
		}
		return out[i] < out[j]
	})
	if len(out) > businessTopModels {
		out = out[:businessTopModels]
	}
	return out
}

// businessTeam is one live team of the view root's subtree.
type businessTeam struct {
	ID    int64
	Code  string
	Name  string
	Path  string
	Depth int
}

// businessDept is one department row while it is built: the bucket team, its
// member counts and the usage of its onboarded members.
type businessDept struct {
	team     *businessTeam
	members  int64
	requests int64
	tokens   int64
	cost     float64
	active   int64
	topUsers []BusinessDepartmentUser
}

// businessDepartments builds the department ranking from the member base and
// the per-account scan: the view root's direct children with their subtrees
// rolled up, the root's own members, and the fallback of the usage no onboarded
// member row owns (the totals minus the onboarded part, so the parts add up to
// the totals). The items plus Others equal the totals without a keyword.
func businessDepartments(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult, usage []businessUserUsage, members map[int64]*businessMember, memberList []*businessMember) error {
	// The scope's whole usage: the totals every department is a part of, and
	// the sum of the per-account rows of the scan.
	totals := &res.Departments.Totals
	for _, u := range usage {
		totals.Requests += u.requests
		totals.TotalTokens += u.tokens
		totals.Cost += u.cost
	}
	teams, root, err := businessTeams(ctx, tx, bs)
	if err != nil {
		return err
	}
	if root == nil {
		return nil
	}
	byPath := make(map[string]*businessTeam, len(teams))
	byID := make(map[int64]*businessTeam, len(teams))
	for i := range teams {
		t := &teams[i]
		byPath[t.Path] = t
		byID[t.ID] = t
	}
	buckets := map[string]*businessDept{}
	var order []string
	bucket := func(path string) *businessDept {
		if d, ok := buckets[path]; ok {
			return d
		}
		d := &businessDept{team: byPath[path], topUsers: []BusinessDepartmentUser{}}
		buckets[path] = d
		order = append(order, path)
		return d
	}
	for i := range teams {
		bucket(businessDeptBucket(root.Path, teams[i].Path))
	}
	// The onboarded members, counted in their bucket.
	bucketOf := make(map[int64]*businessDept, len(memberList))
	for _, mem := range memberList {
		if !mem.listed {
			continue
		}
		t := byID[mem.teamID]
		if t == nil {
			continue
		}
		d := bucket(businessDeptBucket(root.Path, t.Path))
		d.members++
		bucketOf[mem.nativeUserID] = d
	}
	// Their usage, from the per-account scan; the rest is the fallback.
	var onboarded businessSums
	for _, u := range usage {
		d := bucketOf[u.uid]
		if d == nil {
			continue
		}
		d.requests += u.requests
		d.tokens += u.tokens
		d.cost += u.cost
		d.active++
		onboarded.Requests += u.requests
		onboarded.TotalTokens += u.tokens
		onboarded.Cost += u.cost
		if mem := members[u.uid]; mem != nil {
			d.topUsers = append(d.topUsers, BusinessDepartmentUser{
				NativeUserID: u.uid, DisplayName: mem.name(), Email: mem.email(), TotalTokens: u.tokens,
			})
		}
	}

	// The items: the direct child teams with their subtrees, plus the view root's
	// own members as a row of its own (the platform root's administrators are
	// onboarded members of the root team), plus the fallback by subtraction.
	departmentOf := func(d *businessDept, self bool) BusinessDepartment {
		return BusinessDepartment{
			TeamID: d.team.ID, TeamCode: d.team.Code, TeamName: d.team.Name,
			Path: d.team.Path, Depth: d.team.Depth, IsSelf: self,
			Requests: d.requests, TotalTokens: d.tokens, Cost: d.cost,
			TokenShare:    businessShare(d.tokens, totals.TotalTokens),
			ActiveMembers: d.active, TotalMembers: d.members,
			Penetration: businessRatio(d.active, d.members),
			TopUsers:    topUsers(d.topUsers),
		}
	}
	var pool []BusinessDepartment
	for _, path := range order {
		d := buckets[path]
		if d == nil || d.team == nil {
			continue
		}
		if path == root.Path {
			// The root's own row only when it has members or usage, or when the
			// root is the whole view (which then needs a row to show).
			if d.members > 0 || d.requests > 0 || len(order) == 1 {
				pool = append(pool, departmentOf(d, true))
			}
			continue
		}
		if d.members == 0 && d.requests == 0 && d.tokens == 0 {
			continue
		}
		pool = append(pool, departmentOf(d, false))
	}
	fallback := BusinessDepartment{
		IsFallback: true, TopUsers: []BusinessDepartmentUser{},
		Requests:    totals.Requests - onboarded.Requests,
		TotalTokens: totals.TotalTokens - onboarded.TotalTokens,
		Cost:        totals.Cost - onboarded.Cost,
	}
	if fallback.Cost < 0 {
		fallback.Cost = 0
	}
	fallback.TokenShare = businessShare(fallback.TotalTokens, totals.TotalTokens)
	hasFallback := fallback.Requests > 0 || fallback.TotalTokens > 0

	// The keyword narrows the named departments only; the fallback has no name.
	if q.Q != "" {
		keyword := strings.ToLower(q.Q)
		kept := pool[:0]
		for _, item := range pool {
			if strings.Contains(strings.ToLower(item.TeamName), keyword) ||
				strings.Contains(strings.ToLower(item.TeamCode), keyword) {
				kept = append(kept, item)
			}
		}
		pool = kept
	}
	businessSortDepartments(pool, q.DeptSort)
	res.Departments.TotalDepartments = len(pool)
	if len(pool) > q.DeptLimit {
		res.Departments.Truncated = true
		if q.Q == "" {
			others := &BusinessDepartmentsOthers{TeamCount: len(pool) - q.DeptLimit}
			for _, item := range pool[q.DeptLimit:] {
				others.Requests += item.Requests
				others.TotalTokens += item.TotalTokens
				others.Cost += item.Cost
			}
			res.Departments.Others = others
		}
		pool = pool[:q.DeptLimit]
	}
	if pool == nil {
		pool = []BusinessDepartment{}
	}
	res.Departments.Items = pool
	// The fallback row is appended after the ranking, never counted by the
	// limit and never sorted by penetration: without it the parts would not add
	// up to the totals.
	if q.Q == "" && hasFallback {
		res.Departments.Items = append(res.Departments.Items, fallback)
	}
	return nil
}

// businessSums sums the department usage that onboarded member rows own.
type businessSums struct {
	Requests    int64
	TotalTokens int64
	Cost        float64
}

// businessSortDepartments orders the named departments: by usage, or by
// penetration from the least used (a staffed department with no request first,
// a department without a member last).
func businessSortDepartments(items []BusinessDepartment, sortBy string) {
	if sortBy == BusinessDeptSortLowPenetration {
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i], items[j]
			switch {
			case a.Penetration == nil && b.Penetration == nil:
				return a.TeamID < b.TeamID
			case a.Penetration == nil:
				return false
			case b.Penetration == nil:
				return true
			case *a.Penetration != *b.Penetration:
				return *a.Penetration < *b.Penetration
			}
			if a.TotalTokens != b.TotalTokens {
				return a.TotalTokens > b.TotalTokens
			}
			return a.TeamID < b.TeamID
		})
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.TeamID < b.TeamID
	})
}

// topUsers keeps the heaviest users of a department, at most
// businessDeptTopUsers, from the per-team rows of its subtree.
func topUsers(users []BusinessDepartmentUser) []BusinessDepartmentUser {
	sort.SliceStable(users, func(i, j int) bool {
		if users[i].TotalTokens != users[j].TotalTokens {
			return users[i].TotalTokens > users[j].TotalTokens
		}
		return users[i].NativeUserID < users[j].NativeUserID
	})
	if len(users) > businessDeptTopUsers {
		users = users[:businessDeptTopUsers]
	}
	if users == nil {
		users = []BusinessDepartmentUser{}
	}
	return users
}

// businessTeams is the view root and the live teams of its subtree. The platform
// view's root is the root team of the tree; the team view's is the caller's
// team, alone when subtree is off.
func businessTeams(ctx context.Context, tx *sql.Tx, bs *businessScope) ([]businessTeam, *businessTeam, error) {
	if bs.team != nil && !bs.subtree {
		root := businessTeam{ID: bs.team.ID, Code: bs.team.Code, Name: bs.team.Name, Path: bs.team.Path, Depth: bs.team.Depth}
		return []businessTeam{root}, &root, nil
	}
	var rootPath string
	if bs.team != nil {
		rootPath = bs.team.Path
	} else {
		var root businessTeam
		err := tx.QueryRowContext(ctx, `SELECT id, code, name, path, depth FROM gatex_teams
WHERE kind = 'root' AND deleted_at IS NULL ORDER BY id LIMIT 1`).
			Scan(&root.ID, &root.Code, &root.Name, &root.Path, &root.Depth)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		rootPath = root.Path
	}
	var teams []businessTeam
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var t businessTeam
		if err := rows.Scan(&t.ID, &t.Code, &t.Name, &t.Path, &t.Depth); err != nil {
			return err
		}
		teams = append(teams, t)
		return nil
	}, `SELECT id, code, name, path, depth FROM gatex_teams
WHERE path LIKE $1 || '%' AND deleted_at IS NULL ORDER BY depth, id`, likeEscape(rootPath))
	if err != nil {
		return nil, nil, err
	}
	for i := range teams {
		if teams[i].Path == rootPath {
			return teams, &teams[i], nil
		}
	}
	return teams, nil, nil
}

// businessDeptBucket is the path of the direct child of the view root that a
// team rolls up into (the root itself for the root team).
func businessDeptBucket(rootPath, teamPath string) string {
	if teamPath == rootPath {
		return rootPath
	}
	rest := strings.TrimPrefix(teamPath, rootPath)
	seg, _, _ := strings.Cut(rest, "/")
	return rootPath + seg + "/"
}

// businessKeyMeta is one key of the window: what its row shows and whether its
// owner holds an onboarded member row of the scope.
type businessKeyMeta struct {
	kid        int64
	name       string
	masked     string
	deleted    bool
	appName    string
	owner      int64
	listed     bool
	teamID     int64
	teamName   string
	ownerName  string
	ownerEmail string
}

// businessKeyMetaRows reads the labels of the given keys, their application
// name and their owner's membership: one read of api_keys, never of usage_logs.
// The key value never leaves the database (store.MaskedKeyExpr).
func businessKeyMetaRows(ctx context.Context, tx *sql.Tx, bs *businessScope, ids []int64) (map[int64]*businessKeyMeta, error) {
	out := make(map[int64]*businessKeyMeta, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	a := &sqlArgs{}
	list := a.param(pq.Array(ids))
	listed := `(` + bs.listedCond() + `)`
	if mc := bs.memberCond(a.param); mc != "" {
		listed = `(` + bs.listedCond() + ` AND ` + mc + `)`
	}
	query := `SELECT k.id, COALESCE(k.name, ''),
       CASE WHEN k.deleted_at IS NULL THEN ` + store.MaskedKeyExpr + ` ELSE '' END,
       COALESCE(k.deleted_at IS NOT NULL, false),
       COALESCE(btrim(ka.app_name), ''),
       COALESCE(k.user_id, 0),
       ` + listed + `,
       COALESCE(m.team_id, 0), COALESCE(t.name, ''),
       COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), NULLIF(gus.email, ''), ''),
       COALESCE(gu.email, gus.email, '')
FROM api_keys k
LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = k.id
LEFT JOIN gatex_members m ON m.native_user_id = k.user_id
LEFT JOIN gatex_teams t ON t.id = m.team_id
LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
LEFT JOIN gatex_gateway_users gus ON gus.id = k.user_id
WHERE k.id = ANY(` + list + `::bigint[])`
	return out, eachRow(ctx, tx, func(rows *sql.Rows) error {
		var m businessKeyMeta
		if err := rows.Scan(&m.kid, &m.name, &m.masked, &m.deleted, &m.appName, &m.owner, &m.listed,
			&m.teamID, &m.teamName, &m.ownerName, &m.ownerEmail); err != nil {
			return err
		}
		meta := m
		out[meta.kid] = &meta
		return nil
	}, query, a.args...)
}

// businessKeyGroup is one row of the application / API key ranking while it is
// built: its keys, their whole usage and their models.
type businessKeyGroup struct {
	gkey     string
	requests int64
	tokens   int64
	cost     float64
	kids     []int64
	models   map[string]int64
}

// businessKeys builds the application / API key ranking from the per-key scan
// and the keys' labels: the top rows by tokens, each with its keys, its owners
// and its model breakdown. The keyword selects the rows (any of their keys
// matches); a selected application keeps the usage of every key it carries.
func businessKeys(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult, keys map[int64]*businessKeyUsage, members map[int64]*businessMember) error {
	app := q.KeyMode == BusinessKeyModeApp
	ids := make([]int64, 0, len(keys))
	for kid := range keys {
		ids = append(ids, kid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	metas, err := businessKeyMetaRows(ctx, tx, bs, ids)
	if err != nil {
		return err
	}
	groups := map[string]*businessKeyGroup{}
	var order []string
	for _, kid := range ids {
		u := keys[kid]
		meta := metas[kid]
		gkey := "k:" + strconv.FormatInt(kid, 10)
		if app && meta != nil && meta.appName != "" {
			gkey = "a:" + meta.appName
		}
		g := groups[gkey]
		if g == nil {
			g = &businessKeyGroup{gkey: gkey, models: map[string]int64{}}
			groups[gkey] = g
			order = append(order, gkey)
		}
		g.requests += u.requests
		g.tokens += u.tokens
		g.cost += u.cost
		g.kids = append(g.kids, kid)
		for model, tokens := range u.models {
			g.models[model] += tokens
		}
	}
	// The keyword: a group matches when any of its keys does.
	keyword := strings.ToLower(q.Q)
	matched := make([]*businessKeyGroup, 0, len(groups))
	for _, gkey := range order {
		g := groups[gkey]
		if keyword != "" && !businessKeyGroupMatches(g, metas, keyword) {
			continue
		}
		matched = append(matched, g)
	}
	res.Keys.TotalItems = len(matched)
	res.Keys.Truncated = len(matched) > q.KeyLimit
	sort.SliceStable(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		if a.tokens != b.tokens {
			return a.tokens > b.tokens
		}
		if a.requests != b.requests {
			return a.requests > b.requests
		}
		return a.gkey < b.gkey
	})
	if len(matched) > q.KeyLimit {
		matched = matched[:q.KeyLimit]
	}
	for _, g := range matched {
		item := BusinessKey{
			KeyIDs: []int64{}, KeyNames: []string{}, ModelBreakdown: []BusinessModelTokens{},
			Requests: g.requests, TotalTokens: g.tokens, Cost: g.cost,
		}
		// The group's keys, the heaviest first.
		kids := append([]int64(nil), g.kids...)
		sort.SliceStable(kids, func(i, j int) bool {
			ti, tj := keys[kids[i]].tokens, keys[kids[j]].tokens
			if ti != tj {
				return ti > tj
			}
			return kids[i] < kids[j]
		})
		owners := map[int64]struct{}{}
		teams := map[int64]struct{}{}
		for _, kid := range kids {
			item.KeyCount++
			item.KeyIDs = append(item.KeyIDs, kid)
			meta := metas[kid]
			if meta == nil {
				continue
			}
			item.KeyNames = append(item.KeyNames, meta.name)
			if item.AppName == "" {
				item.AppName = meta.appName
			}
			if meta.owner > 0 {
				owners[meta.owner] = struct{}{}
			}
			if meta.listed && meta.teamID > 0 {
				teams[meta.teamID] = struct{}{}
			}
		}
		if len(kids) == 1 {
			meta := metas[kids[0]]
			item.KeyID = kids[0]
			if meta != nil {
				item.KeyName = meta.name
				item.MaskedKey = meta.masked
				item.Editable = !meta.deleted && meta.listed
			}
		}
		item.OwnerCount = len(owners)
		if item.OwnerCount == 1 {
			for _, kid := range kids {
				meta := metas[kid]
				if meta != nil && meta.owner > 0 {
					item.OwnerUserID, item.OwnerName, item.OwnerEmail = meta.owner, meta.ownerName, meta.ownerEmail
					break
				}
			}
		}
		item.TeamCount = len(teams)
		if item.TeamCount == 1 {
			for _, kid := range kids {
				meta := metas[kid]
				if meta != nil && meta.listed && meta.teamID > 0 {
					item.TeamID, item.TeamName = meta.teamID, meta.teamName
					break
				}
			}
		}
		item.ModelBreakdown = businessFoldModels(g.models, res.ModelPaletteOrder)
		res.Keys.Items = append(res.Keys.Items, item)
	}
	unnamed := 0
	for _, meta := range metas {
		if meta.appName == "" {
			unnamed++
		}
	}
	res.Keys.UnnamedKeyCount = unnamed
	return nil
}

// businessKeyGroupMatches reports whether any key of the group carries the
// keyword in its name, its application name or its owner's name or address.
func businessKeyGroupMatches(g *businessKeyGroup, metas map[int64]*businessKeyMeta, keyword string) bool {
	for _, kid := range g.kids {
		meta := metas[kid]
		if meta == nil {
			continue
		}
		if strings.Contains(strings.ToLower(meta.name), keyword) ||
			strings.Contains(strings.ToLower(meta.appName), keyword) ||
			strings.Contains(strings.ToLower(meta.ownerName), keyword) ||
			strings.Contains(strings.ToLower(meta.ownerEmail), keyword) {
			return true
		}
	}
	return false
}

// businessFoldModels folds a model map into the palette's models (heaviest
// first) and one "__other__" row; the parts always sum to the whole.
func businessFoldModels(models map[string]int64, palette []string) []BusinessModelTokens {
	if len(models) == 0 {
		return []BusinessModelTokens{}
	}
	kept := make([]BusinessModelTokens, 0, len(models))
	var other int64
	for model, totalTokens := range models {
		inPalette := false
		for _, p := range palette {
			if p == model {
				inPalette = true
				break
			}
		}
		if inPalette {
			kept = append(kept, BusinessModelTokens{Model: model, TotalTokens: totalTokens})
			continue
		}
		other += totalTokens
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].TotalTokens != kept[j].TotalTokens {
			return kept[i].TotalTokens > kept[j].TotalTokens
		}
		return kept[i].Model < kept[j].Model
	})
	if len(kept) > businessTopModels {
		for _, m := range kept[businessTopModels:] {
			other += m.TotalTokens
		}
		kept = kept[:businessTopModels]
	}
	if other > 0 {
		kept = append(kept, BusinessModelTokens{Model: BusinessModelOther, TotalTokens: other})
	}
	return kept
}

// businessUserRow is one account of the user ranking while it is built.
type businessUserRow struct {
	usage  *businessUserUsage
	member *businessMember
}

// name is what the user ranking shows for the account.
func (r *businessUserRow) name(upstream map[int64]string) string {
	if r.member != nil {
		return r.member.name()
	}
	return upstream[r.usage.uid]
}

// email is the account's address.
func (r *businessUserRow) email(upstream map[int64]string) string {
	if r.member != nil {
		return r.member.email()
	}
	return upstream[r.usage.uid]
}

// businessUsers builds the user ranking from the per-account scan: the heaviest
// accounts with their active days and model breakdown, both read by that same
// scan and only summed up here, and the top 5 / top 10 concentration of the
// whole window, which does not follow the keyword.
func businessUsers(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult, usage []businessUserUsage, members map[int64]*businessMember) error {
	rows := make([]*businessUserRow, 0, len(usage))
	var missing []int64
	for i := range usage {
		u := &usage[i]
		m := members[u.uid]
		if m == nil {
			missing = append(missing, u.uid)
		}
		rows = append(rows, &businessUserRow{usage: u, member: m})
	}
	// The upstream addresses of the accounts without a member row.
	upstream := map[int64]string{}
	if len(missing) > 0 {
		a := &sqlArgs{}
		list := a.param(pq.Array(missing))
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				uid   int64
				email string
			)
			if err := rows.Scan(&uid, &email); err != nil {
				return err
			}
			upstream[uid] = email
			return nil
		}, `SELECT id, COALESCE(email, '') FROM gatex_gateway_users WHERE id = ANY(`+list+`::bigint[])`, a.args...)
		if err != nil {
			return err
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].usage, rows[j].usage
		if a.tokens != b.tokens {
			return a.tokens > b.tokens
		}
		if a.requests != b.requests {
			return a.requests > b.requests
		}
		return a.uid < b.uid
	})
	// The concentration counts the whole window, whatever the keyword.
	var top5, top10 int64
	for i, r := range rows {
		if i < 5 {
			top5 += r.usage.tokens
		}
		if i < 10 {
			top10 += r.usage.tokens
		}
	}
	whole := res.Departments.Totals.TotalTokens
	res.Users.Top5TokenShare = businessShare(top5, whole)
	res.Users.Top10TokenShare = businessShare(top10, whole)

	keyword := strings.ToLower(q.Q)
	matched := make([]*businessUserRow, 0, len(rows))
	for _, r := range rows {
		if keyword != "" &&
			!strings.Contains(strings.ToLower(r.name(upstream)), keyword) &&
			!strings.Contains(strings.ToLower(r.email(upstream)), keyword) {
			continue
		}
		matched = append(matched, r)
	}
	res.Users.TotalUsers = len(matched)
	res.Users.Truncated = len(matched) > q.UserLimit
	if len(matched) > q.UserLimit {
		matched = matched[:q.UserLimit]
	}
	if len(matched) == 0 {
		return nil
	}

	// The chosen accounts' active days and models come from the same scan.
	for _, r := range matched {
		u := r.usage
		item := BusinessUser{
			NativeUserID: u.uid, DisplayName: r.name(upstream), Email: r.email(upstream),
			IsFallback: r.member == nil || !r.member.listed,
			ActiveDays: u.activeDays, ModelCount: len(u.models),
			Requests: u.requests, TotalTokens: u.tokens,
			AvgTokensPerRequest: businessRatio(u.tokens, u.requests),
			Cost:                u.cost,
			ModelBreakdown:      businessFoldModels(u.models, res.ModelPaletteOrder),
		}
		if r.member != nil {
			item.MemberID = r.member.memberID
			item.TeamID = r.member.teamID
			item.TeamName = r.member.teamName
		}
		res.Users.Items = append(res.Users.Items, item)
	}
	return nil
}
