package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/bits"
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
//   - BusinessSummary: one pure-HashAggregate scan of the current window
//     (GROUPING SETS over model, user_id and api_key_id; zero COUNT(DISTINCT))
//     plus one plain aggregate of the comparison window, one read of the member
//     rows and one lookup of gatex_api_key_apps by active key ids.
//   - BusinessActivity: two simple single-GROUP BY scans (zero COUNT(DISTINCT)
//     and zero multi-set Sort): date_trunc('hour', created_at AT TIME ZONE $tz)
//     for daily, weekday and 24-hour rollups, plus GROUP BY user_id with two
//     62-bit BIT_OR day bitmasks for exact per-user active days and per-day DAU,
//     plus one read of the member rows.
//   - BusinessRankings: one pure-HashAggregate scan over base columns
//     (GROUP BY user_id, COALESCE(api_key_id, 0), model, rolled up in Go to the
//     three rankings) using the same 124-bit BIT_OR day bitmasks for exact
//     per-user active days (zero COUNT(DISTINCT), zero Sort), plus small reads of
//     the team tree, member rows, api_keys and fallback user emails. The scan is
//     read once as a snapshot (BusinessRankingsSnapshot) and every ordering,
//     grouping, keyword and limit is shaped from it in Go
//     (ShapeBusinessRankings).
//
// The board's read of a window is covered by idx_usage_logs_biz_board_cover
// (created_at with the aggregated columns included), so it is an Index Only Scan
// of one index instead of a heap scan of the window's rows.
//
// For team scopes, usage_logs is filtered by a pre-resolved sorted slice of
// member native_user_ids (ul.user_id = ANY($N::bigint[])) rather than a
// correlated subquery or admin anti-join, so the planner has both the window's
// cover index and idx_usage_logs_user_created to choose from.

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

// CheckBusinessScope verifies that sc.TeamID exists and lies within
// sc.ActorScopePath (returning domain.ErrNotFound otherwise). Handlers call
// this before looking up the shared dashboard cache.
func (s *Service) CheckBusinessScope(ctx context.Context, sc BusinessScope) error {
	_, err := s.businessScope(ctx, sc)
	return err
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

// businessScopeUserIDs collects the deduplicated, sorted native user ids of a
// team scope from its member rows (including removed/deleted rows), excluding
// upstream administrators for non-platform callers. Returns nil for the
// platform-wide view (no team filter).
func businessScopeUserIDs(bs *businessScope, memberList []*businessMember) []int64 {
	if bs.team == nil {
		return nil
	}
	seen := make(map[int64]struct{}, len(memberList))
	ids := make([]int64, 0, len(memberList))
	for _, m := range memberList {
		if !bs.platform && m.isAdmin {
			continue
		}
		if _, dup := seen[m.nativeUserID]; dup {
			continue
		}
		seen[m.nativeUserID] = struct{}{}
		ids = append(ids, m.nativeUserID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// usageCondFor is the predicate over usage_logs ul that limits the rows to the
// scope: for team scopes it filters by the pre-resolved member native user ids
// (avoiding a subquery and admin anti-join so idx_usage_logs_user_created can
// be used); for platform-wide non-platform callers it keeps the admin filter.
func (b *businessScope) usageCondFor(param func(any) string, userIDs []int64) string {
	if b.team != nil {
		return `ul.user_id = ANY(` + param(pq.Array(userIDs)) + `::bigint[])`
	}
	if !b.platform {
		return businessNotAdminOfUsage
	}
	return ""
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

// businessWindowCond is the window predicate over usage_logs ul: $1 start
// (inclusive), $2 end (exclusive).
const businessWindowCond = `ul.created_at >= $1 AND ul.created_at < $2`

// businessTokenOf is one usage row's tokens.
const businessTokenOf = `(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens)`

// businessTokenSum sums the tokens of the usage rows ul.
const businessTokenSum = `COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)`

// businessCostSum follows upstream's success filter (actual_cost > 0).
const businessCostSum = `COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`

// businessDayBitmasks returns the two SQL BIT_OR expressions encoding which
// calendar days (offset 0..123 from startDate in loc) each group was active on.
// Using bits 0..61 per signed bigint avoids sign-bit shift overflow and covers
// well beyond MaxRange (93 days), while AT TIME ZONE keeps DST exact.
//
// The zone conversion stays: an integer offset from the first local midnight
// (FLOOR(EXTRACT(EPOCH FROM created_at - $start_utc) / 86400)) was measured at
// 449-463ms against 238-276ms for this date subtraction over 500k rows, because
// EXTRACT(EPOCH FROM interval) is arbitrary-precision numeric; see
// TestMeasureBusinessBoard.
func businessDayBitmasks(tzParam, startDateParam string) (string, string) {
	diff := `((ul.created_at AT TIME ZONE ` + tzParam + `)::date - ` + startDateParam + `::date)`
	m0 := `COALESCE(BIT_OR(1::bigint << ` + diff + `) FILTER (WHERE ` + diff + ` >= 0 AND ` + diff + ` < 62), 0)`
	m1 := `COALESCE(BIT_OR(1::bigint << (` + diff + ` - 62)) FILTER (WHERE ` + diff + ` >= 62 AND ` + diff + ` < 124), 0)`
	return m0, m1
}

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
		_, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		listedUsers := make(map[int64]struct{}, len(memberList))
		for _, m := range memberList {
			if m.listed {
				listedUsers[m.nativeUserID] = struct{}{}
			}
		}
		res.Adoption.TotalMembers = int64(len(listedUsers))

		scopeUserIDs := businessScopeUserIDs(bs, memberList)
		if bs.team != nil && len(scopeUserIDs) == 0 {
			return nil
		}
		activeUsers, activeKeyIDs, err := businessSummaryCurrent(ctx, tx, bs, scopeUserIDs, w, res)
		if err != nil {
			return err
		}
		activeListed := make(map[int64]struct{}, len(activeUsers))
		coveredTeams := make(map[int64]struct{})
		for _, m := range memberList {
			if !m.listed {
				continue
			}
			if _, ok := activeUsers[m.nativeUserID]; !ok {
				continue
			}
			activeListed[m.nativeUserID] = struct{}{}
			coveredTeams[m.teamID] = struct{}{}
		}
		res.Adoption.ActiveMembers = int64(len(activeListed))
		res.Adoption.CoveredTeams = int64(len(coveredTeams))
		if len(activeKeyIDs) > 0 {
			if err := businessSummaryKeysApps(ctx, tx, activeKeyIDs, res); err != nil {
				return err
			}
		}
		return businessSummaryPrevTotals(ctx, tx, bs, scopeUserIDs, w, res)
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

// businessSummaryCurrent reads the current window's totals, size buckets,
// models, active users and active keys in ONE pure-HashAggregate scan (no
// COUNT(DISTINCT) sorts).
func businessSummaryCurrent(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult) (map[int64]struct{}, []int64, error) {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	query := `SELECT GROUPING(ul.model, ul.user_id, ul.api_key_id),
       ul.model,
       ul.user_id,
       ul.api_key_id,
       COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0),
       COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.output_tokens), 0),
       ` + businessCostSum + `,
       COALESCE(SUM(ul.duration_ms::bigint) FILTER (WHERE ul.duration_ms > 0), 0),
       COUNT(*) FILTER (WHERE ul.duration_ms > 0),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 1 AND 2000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 2001 AND 10000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` BETWEEN 10001 AND 50000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` > 50000),
       COUNT(*) FILTER (WHERE ` + businessTokenOf + ` = 0)
FROM usage_logs ul` + cond + `
GROUP BY GROUPING SETS ((ul.model), (ul.user_id), (ul.api_key_id))`
	var (
		totalIn, totalCacheCreation, totalCacheRead, totalOut int64
		totalDurSum, totalDurCnt                              int64
	)
	activeUsers := map[int64]struct{}{}
	var activeKeyIDs []int64
	b := &res.RequestSizeBuckets
	t := &res.Totals
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			gid                                int
			model                              sql.NullString
			uid, kid                           sql.NullInt64
			reqs                               int64
			in, cacheCreation, cacheRead, out  int64
			cost                               float64
			durSum, durCnt                     int64
			light, medium, heavy, ultra, zeros int64
		)
		if err := rows.Scan(&gid, &model, &uid, &kid, &reqs, &in, &cacheCreation, &cacheRead, &out,
			&cost, &durSum, &durCnt, &light, &medium, &heavy, &ultra, &zeros); err != nil {
			return err
		}
		switch gid {
		case 3: // 0b011: (ul.model)
			row := BusinessModelRow{
				Model:       model.String,
				Requests:    reqs,
				TotalTokens: in + cacheCreation + cacheRead + out,
				Cost:        cost,
			}
			row.ContextReuseRate = businessRatio(cacheRead, in+cacheCreation+cacheRead)
			row.AvgTokensPerRequest = businessRatio(row.TotalTokens, row.Requests)
			if durCnt > 0 {
				avg := float64(durSum) / float64(durCnt)
				row.AvgDurationMs = &avg
			}
			res.Models = append(res.Models, row)
			t.Requests += reqs
			totalIn += in
			totalCacheCreation += cacheCreation
			totalCacheRead += cacheRead
			totalOut += out
			t.Cost += cost
			totalDurSum += durSum
			totalDurCnt += durCnt
			b.Light += light
			b.Medium += medium
			b.Heavy += heavy
			b.Ultra += ultra
			b.ZeroTokenRequests += zeros
		case 5: // 0b101: (ul.user_id)
			if uid.Valid {
				activeUsers[uid.Int64] = struct{}{}
			}
		case 6: // 0b110: (ul.api_key_id)
			if kid.Valid {
				activeKeyIDs = append(activeKeyIDs, kid.Int64)
			}
		}
		return nil
	}, query, a.args...)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(res.Models, func(i, j int) bool {
		if res.Models[i].TotalTokens != res.Models[j].TotalTokens {
			return res.Models[i].TotalTokens > res.Models[j].TotalTokens
		}
		if res.Models[i].Requests != res.Models[j].Requests {
			return res.Models[i].Requests > res.Models[j].Requests
		}
		return res.Models[i].Model < res.Models[j].Model
	})
	t.NewInputTokens = totalIn + totalCacheCreation
	t.ContextReuseTokens = totalCacheRead
	t.OutputTokens = totalOut
	t.TotalTokens = totalIn + totalCacheCreation + totalCacheRead + totalOut
	t.DurationSampleCount = totalDurCnt
	if totalDurCnt > 0 {
		avg := float64(totalDurSum) / float64(totalDurCnt)
		t.AvgDurationMs = &avg
	}
	res.Adoption.ActiveUsersTotal = int64(len(activeUsers))
	res.Adoption.ActiveKeys = int64(len(activeKeyIDs))
	return activeUsers, activeKeyIDs, nil
}

// businessSummaryPrevTotals reads the comparison window's sums.
func businessSummaryPrevTotals(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult) error {
	a := newSQLArgs(w.PrevStart, w.prevEffectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	query := `SELECT COUNT(*), ` + businessTokenSum + `, ` + businessCostSum + `
FROM usage_logs ul` + cond
	p := &res.PrevTotals
	return tx.QueryRowContext(ctx, query, a.args...).Scan(&p.Requests, &p.TotalTokens, &p.Cost)
}

// businessSummaryKeysApps counts how many of the window's active keys carry an
// application name and how many distinct application names exist, reading only
// gatex_api_key_apps (never usage_logs).
func businessSummaryKeysApps(ctx context.Context, tx *sql.Tx, activeKeyIDs []int64, res *BusinessSummaryResult) error {
	query := `SELECT COUNT(DISTINCT ka.api_key_id), COUNT(DISTINCT btrim(ka.app_name))
FROM gatex_api_key_apps ka
WHERE ka.api_key_id = ANY($1::bigint[]) AND btrim(ka.app_name) <> ''`
	return tx.QueryRowContext(ctx, query, pq.Array(activeKeyIDs)).Scan(&res.Adoption.NamedKeys, &res.Adoption.DistinctApps)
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
		members, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		scopeUserIDs := businessScopeUserIDs(bs, memberList)
		days, err := businessActivityCalendar(ctx, tx, bs, scopeUserIDs, w, res)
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

// businessActivityCalendar reads the daily, weekday, hour and per-account
// active-day figures of the window in two simple single-GROUP BY scans (zero
// COUNT(DISTINCT) and zero multi-set Sort):
//   - date_trunc('hour', created_at AT TIME ZONE $tz): at most 93×24 groups
//     yielding daily totals, ISO weekdays and 24-hour distribution in Go.
//   - GROUP BY ul.user_id with 124-bit BIT_OR day bitmasks: pure HashAggregate
//     yielding both each account's unique active natural days and each day's
//     DAU.
//
// The daily series is then zero-filled for the elapsed natural days in Go.
func businessActivityCalendar(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessActivityResult) (map[int64]int, error) {
	byDate := map[string]*BusinessDaily{}
	days := map[int64]int{}
	var dauByOffset [124]int64
	loc := w.Location()
	if bs.team == nil || len(scopeUserIDs) > 0 {
		a := newSQLArgs(w.Start, w.effectiveEnd())
		tz := a.param(loc.String())
		cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
		// Query 1: hourly buckets in the window's local zone (safe across DST).
		bucketQuery := `SELECT date_trunc('hour', ul.created_at AT TIME ZONE ` + tz + `),
       COUNT(*), ` + businessTokenSum + `, ` + businessCostSum + `
FROM usage_logs ul` + cond + `
GROUP BY 1`
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				ts          time.Time
				requests    int64
				totalTokens int64
				cost        float64
			)
			if err := rows.Scan(&ts, &requests, &totalTokens, &cost); err != nil {
				return err
			}
			key := ts.Format("2006-01-02")
			d := byDate[key]
			if d == nil {
				d = &BusinessDaily{Date: key}
				byDate[key] = d
			}
			d.Requests += requests
			d.TotalTokens += totalTokens
			d.Cost += cost
			dow := int(ts.Weekday())
			if dow == 0 {
				dow = 7
			}
			res.Weekdays[dow-1].Requests += requests
			res.Weekdays[dow-1].TotalTokens += totalTokens
			if h := ts.Hour(); h >= 0 && h <= 23 {
				res.Hours[h].Requests += requests
				res.Hours[h].TotalTokens += totalTokens
			}
			return nil
		}, bucketQuery, a.args...)
		if err != nil {
			return nil, err
		}

		// Query 2: plain-column GROUP BY user_id with 124-bit day bitmasks.
		ua := newSQLArgs(w.Start, w.effectiveEnd())
		mask0, mask1 := businessDayBitmasks(ua.param(loc.String()), ua.param(w.Start.In(loc).Format("2006-01-02")))
		ucond := businessWhere(businessWindowCond, bs.usageCondFor(ua.param, scopeUserIDs))
		userQuery := `SELECT ul.user_id, ` + mask0 + `, ` + mask1 + `
FROM usage_logs ul` + ucond + `
GROUP BY ul.user_id`
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				uid    int64
				m0, m1 int64
			)
			if err := rows.Scan(&uid, &m0, &m1); err != nil {
				return err
			}
			u0, u1 := uint64(m0), uint64(m1)
			days[uid] = bits.OnesCount64(u0) + bits.OnesCount64(u1)
			for m := u0; m != 0; m &= m - 1 {
				dauByOffset[bits.TrailingZeros64(m)]++
			}
			for m := u1; m != 0; m &= m - 1 {
				dauByOffset[62+bits.TrailingZeros64(m)]++
			}
			return nil
		}, userQuery, ua.args...)
		if err != nil {
			return nil, err
		}
	}
	// The elapsed natural days of the window: [start, effective_end) contains
	// the instant of each of them, so a day that has not begun has no bar.
	year, month, date := w.Start.In(loc).Date()
	dayStart := time.Date(year, month, date, 0, 0, 0, 0, loc)
	for offset, end := 0, w.effectiveEnd().In(loc); dayStart.Before(end); offset, dayStart = offset+1, dayStart.AddDate(0, 0, 1) {
		key := dayStart.Format("2006-01-02")
		var item BusinessDaily
		if d, ok := byDate[key]; ok {
			item = *d
		} else {
			item = BusinessDaily{Date: key}
		}
		if offset < len(dauByOffset) {
			item.DAU = dauByOffset[offset]
		}
		res.Daily = append(res.Daily, item)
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
// It is a snapshot read followed by ShapeBusinessRankings, so a caller holding
// one cached snapshot answers every shaping of it without reading again.
func (s *Service) BusinessRankings(ctx context.Context, sc BusinessScope, w BusinessWindow, q BusinessRankingsQuery) (*BusinessRankingsResult, error) {
	if err := q.normalize(); err != nil {
		return nil, err
	}
	snap, err := s.BusinessRankingsSnapshot(ctx, sc, w)
	if err != nil {
		return nil, err
	}
	return ShapeBusinessRankings(snap, q), nil
}

// BusinessRankingsSnapshot is the slice of a rankings read before the request's
// own shaping: the window's usage aggregated per (account, key, model) in one
// scan, the scope's members and teams, the keys' labels and the upstream
// addresses of the accounts without a member row. It is what the 30 s dashboard
// cache holds, so re-sorting the departments, switching the key/application
// rows, searching or limiting a list cost no SQL.
type BusinessRankingsSnapshot struct {
	Window            BusinessWindow
	ModelPaletteOrder []string

	usage      []businessUserUsage
	keys       map[int64]*businessKeyUsage
	members    map[int64]*businessMember
	memberList []*businessMember
	teams      []businessTeam
	root       *businessTeam
	keyMetas   map[int64]*businessKeyMeta
	upstream   map[int64]string
}

// BusinessRankingsSnapshot reads the slice of a rankings read: one transaction,
// one usage_logs scan for all three rankings, everything else from the team
// tree, the member rows, api_keys or the upstream accounts.
func (s *Service) BusinessRankingsSnapshot(ctx context.Context, sc BusinessScope, w BusinessWindow) (*BusinessRankingsSnapshot, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return nil, err
	}
	snap := &BusinessRankingsSnapshot{
		Window:            w,
		ModelPaletteOrder: []string{},
		keys:              map[int64]*businessKeyUsage{},
		keyMetas:          map[int64]*businessKeyMeta{},
		upstream:          map[int64]string{},
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		members, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		snap.members, snap.memberList = members, memberList
		scopeUserIDs := businessScopeUserIDs(bs, memberList)
		usage, keys, models, err := businessRankingsScan(ctx, tx, bs, scopeUserIDs, w)
		if err != nil {
			return err
		}
		snap.usage, snap.keys = usage, keys
		snap.ModelPaletteOrder = businessModelPaletteOrder(models)
		if snap.teams, snap.root, err = businessTeams(ctx, tx, bs); err != nil {
			return err
		}
		if snap.keyMetas, err = businessKeyMetaRows(ctx, tx, bs, businessKeyIDs(keys)); err != nil {
			return err
		}
		snap.upstream, err = businessUpstreamEmails(ctx, tx, usage, members)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business rankings: %w", err)
	}
	return snap, nil
}

// ShapeBusinessRankings shapes a slice into the answer of one request: the
// department rows with their order, limits and fallback, the key or application
// rows, the keyword and the user rows. It only reads the snapshot, so one cached
// slice answers many requests. q must be normalized
// (BusinessRankingsQuery.Normalize).
func ShapeBusinessRankings(snap *BusinessRankingsSnapshot, q BusinessRankingsQuery) *BusinessRankingsResult {
	res := &BusinessRankingsResult{
		Window:            snap.Window,
		Timezone:          snap.Window.Location().String(),
		ModelPaletteOrder: snap.ModelPaletteOrder,
		Departments:       BusinessDepartments{Items: []BusinessDepartment{}},
		Keys:              BusinessKeys{Mode: q.KeyMode, Items: []BusinessKey{}},
		Users:             BusinessUsers{Items: []BusinessUser{}},
	}
	if res.ModelPaletteOrder == nil {
		res.ModelPaletteOrder = []string{}
	}
	businessDepartments(res, q, snap.usage, snap.members, snap.memberList, snap.teams, snap.root)
	businessKeys(res, q, snap.keys, snap.keyMetas)
	businessUsers(res, q, snap.usage, snap.members, snap.upstream)
	return res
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
	isAdmin       bool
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
       (` + bs.listedCond() + `),
       COALESCE(gus.role = 'admin', false)
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id
LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
LEFT JOIN gatex_gateway_users gus ON gus.id = m.native_user_id` + cond
	by := map[int64]*businessMember{}
	var list []*businessMember
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var m businessMember
		if err := rows.Scan(&m.nativeUserID, &m.memberID, &m.teamID, &m.teamName, &m.path,
			&m.displayName, &m.gatexEmail, &m.upstreamEmail, &m.listed, &m.isAdmin); err != nil {
			return err
		}
		mem := m
		by[mem.nativeUserID] = &mem
		list = append(list, &mem)
		return nil
	}, query, a.args...)
	return by, list, err
}

// businessUserUsage is one account's usage of the window, its active natural
// days and its models included.
type businessUserUsage struct {
	uid        int64
	requests   int64
	tokens     int64
	cost       float64
	activeDays int
	dayMask0   uint64
	dayMask1   uint64
	models     map[string]int64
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

// businessRankingsScan reads the window's usage for all three rankings in ONE
// pure-HashAggregate scan over base columns (zero COUNT(DISTINCT) and zero
// Sort): GROUP BY (ul.user_id, COALESCE(ul.api_key_id, 0), ul.model), rolled up
// in this pass to
//   - each account's totals, model breakdown and 124-bit day bitmasks
//     (activeDays);
//   - each key's totals and model breakdown (key 0 is the keyless rows);
//   - each model's whole-window totals, keyless rows included (the palette).
func businessRankingsScan(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow) ([]businessUserUsage, map[int64]*businessKeyUsage, map[string]*businessModelUsage, error) {
	keys := map[int64]*businessKeyUsage{}
	models := map[string]*businessModelUsage{}
	if bs.team != nil && len(scopeUserIDs) == 0 {
		return nil, keys, models, nil
	}
	a := newSQLArgs(w.Start, w.effectiveEnd())
	loc := w.Location()
	mask0, mask1 := businessDayBitmasks(a.param(loc.String()), a.param(w.Start.In(loc).Format("2006-01-02")))
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	query := `SELECT ul.user_id,
       COALESCE(ul.api_key_id, 0),
       ul.model,
       COUNT(*),
       ` + businessTokenSum + `,
       ` + businessCostSum + `,
       ` + mask0 + `,
       ` + mask1 + `
FROM usage_logs ul` + cond + `
GROUP BY ul.user_id, COALESCE(ul.api_key_id, 0), ul.model`
	byUser := map[int64]*businessUserUsage{}
	ensureUser := func(uid int64) *businessUserUsage {
		u := byUser[uid]
		if u == nil {
			u = &businessUserUsage{uid: uid, models: map[string]int64{}}
			byUser[uid] = u
		}
		return u
	}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			uid      int64
			kid      int64
			model    sql.NullString
			requests int64
			tokens   int64
			cost     float64
			m0, m1   int64
		)
		if err := rows.Scan(&uid, &kid, &model, &requests, &tokens, &cost, &m0, &m1); err != nil {
			return err
		}
		u := ensureUser(uid)
		u.requests += requests
		u.tokens += tokens
		u.cost += cost
		u.dayMask0 |= uint64(m0)
		u.dayMask1 |= uint64(m1)
		if model.Valid {
			u.models[model.String] += tokens
		}
		if kid > 0 {
			ku := keys[kid]
			if ku == nil {
				ku = &businessKeyUsage{models: map[string]int64{}}
				keys[kid] = ku
			}
			ku.requests += requests
			ku.tokens += tokens
			ku.cost += cost
			ku.models[model.String] += tokens
		}
		mu := models[model.String]
		if mu == nil {
			mu = &businessModelUsage{}
			models[model.String] = mu
		}
		mu.requests += requests
		mu.tokens += tokens
		return nil
	}, query, a.args...)
	if err != nil {
		return nil, keys, models, err
	}
	out := make([]businessUserUsage, 0, len(byUser))
	for _, u := range byUser {
		u.activeDays = bits.OnesCount64(u.dayMask0) + bits.OnesCount64(u.dayMask1)
		out = append(out, *u)
	}
	return out, keys, models, nil
}

// businessKeyIDs is a scan's keys in ascending order, the order their labels are
// read and their rows grouped in.
func businessKeyIDs(keys map[int64]*businessKeyUsage) []int64 {
	ids := make([]int64, 0, len(keys))
	for kid := range keys {
		ids = append(ids, kid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// businessUpstreamEmails reads the upstream addresses of the accounts that hold
// no member row, the label the user ranking shows for them.
func businessUpstreamEmails(ctx context.Context, tx *sql.Tx, usage []businessUserUsage, members map[int64]*businessMember) (map[int64]string, error) {
	out := map[int64]string{}
	var missing []int64
	for i := range usage {
		if uid := usage[i].uid; members[uid] == nil {
			missing = append(missing, uid)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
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
		out[uid] = email
		return nil
	}, `SELECT id, COALESCE(email, '') FROM gatex_gateway_users WHERE id = ANY(`+list+`::bigint[])`, a.args...)
	if err != nil {
		return nil, err
	}
	return out, nil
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
func businessDepartments(res *BusinessRankingsResult, q BusinessRankingsQuery, usage []businessUserUsage, members map[int64]*businessMember, memberList []*businessMember, teams []businessTeam, root *businessTeam) {
	// The scope's whole usage: the totals every department is a part of, and
	// the sum of the per-account rows of the scan.
	totals := &res.Departments.Totals
	for _, u := range usage {
		totals.Requests += u.requests
		totals.TotalTokens += u.tokens
		totals.Cost += u.cost
	}
	if root == nil {
		return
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
func businessKeys(res *BusinessRankingsResult, q BusinessRankingsQuery, keys map[int64]*businessKeyUsage, metas map[int64]*businessKeyMeta) {
	app := q.KeyMode == BusinessKeyModeApp
	ids := businessKeyIDs(keys)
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
func businessUsers(res *BusinessRankingsResult, q BusinessRankingsQuery, usage []businessUserUsage, members map[int64]*businessMember, upstream map[int64]string) {
	rows := make([]*businessUserRow, 0, len(usage))
	for i := range usage {
		u := &usage[i]
		rows = append(rows, &businessUserRow{usage: u, member: members[u.uid]})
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
		return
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
}
