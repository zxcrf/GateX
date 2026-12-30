package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// Operations report (#167, ex business usage board): two read-only answers over
// one window for a platform or team caller — the adoption overview (summary) and
// the daily/hourly shape with its experience figures (activity); the
// six-dimension tree pivot lives in business_pivot.go on the same window, and
// the figures shared by all three in business_metrics.go.
//
// Rules of the figures:
//   - The window is the caller's, already cut to the elapsed part of a period in
//     progress (BusinessWindow): every current aggregation ends at EffectiveEnd
//     and the comparison window at PrevEffectiveEnd.
//   - A usage row belongs to the CURRENT team of its user's member row
//     (gatex_members.native_user_id is unique): usage_logs keeps no team.
//   - "Onboarded" is one predicate (businessListed): a member row that is not
//     soft-deleted, not removed, in a team that is not soft-deleted, and — for
//     every caller but the platform administrator — whose upstream user is not
//     an admin. The adoption figures and the activity tiers read it.
//   - Two token reuse figures are kept apart: context_reuse_rate is cache reads
//     over the whole input (input, cache writes, cache reads), context_reuse_share
//     is cache reads over all tokens; the three shares sum to 1.
//   - The key value never leaves the database: store.MaskedKeyExpr.
//
// Reads (scans of the window's usage_logs; every answer is one read-only
// snapshot, and nothing else touches usage_logs):
//   - BusinessSummary: one plain aggregate of the current window (the additive
//     primitives of business_metrics.go plus the censored TTFT's P50/P90), one
//     GROUPING SETS scan over user_id and api_key_id for the active accounts
//     and keys (zero COUNT(DISTINCT)), one plain aggregate of the comparison
//     window, one read of the member rows and one lookup of
//     gatex_api_key_apps by active key ids.
//   - BusinessActivity: the window's hourly buckets in its zone for the daily,
//     weekday and 24-hour rollups, one day-level scan for the daily censored
//     TTFT P50 and decode rate (a percentile is not additive, so it cannot be
//     folded from the hourly buckets), and GROUP BY user_id with two 62-bit
//     BIT_OR day bitmasks for exact per-user active days and per-day DAU — the
//     DAU scan stays the narrow (day, user) one #166 measured — plus one read
//     of the member rows.
//
// The board's read of a window is covered by idx_usage_logs_biz_board_cover
// (created_at with the aggregated columns included, first_token_ms, stream and
// request_id among them), so it is an Index Only Scan of one index instead of a
// heap scan of the window's rows.
//
// For team scopes, usage_logs is filtered by a pre-resolved sorted slice of
// member native_user_ids (ul.user_id = ANY($N::bigint[])) rather than a
// correlated subquery or admin anti-join, so the planner has both the window's
// cover index and idx_usage_logs_user_created to choose from.

// Business board constants: the accepted department sorts and key modes, the
// limits, and the folding of a model breakdown.
// Business board constants: the activity tier modes and the keyword bound.
const (
	// MaxBusinessQueryLen bounds the keyword q, in characters.
	MaxBusinessQueryLen = 100

	// The activity tier modes, picked by the window's elapsed days.
	BusinessTierShort    = "short"    // <= 7 days
	BusinessTierMedium   = "medium"   // 8..14 days
	BusinessTierStandard = "standard" // >= 15 days
)

// ErrInvalidBusinessQuery: a business board query (dims, level, sort, filter,
// limit or q) is outside its accepted values.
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
	// RollupOnly says the window's figures come from the usage rollup summaries
	// only (#197), cut at the Event-Time Watermark instead of the snapshot
	// instant; usage_logs is never read. An empty window (EffectiveEnd at Start)
	// is then a legal first-hour answer, not an invalid range.
	RollupOnly bool `json:"rollup_only"`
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

// CutBusinessRollupWindow turns a board window into its rollup-only form (#197):
// a running period is cut at the Event-Time Watermark (the end of the newest
// contiguous complete hour, RollupWatermark) instead of the minute-truncated
// snapshot, and the comparison window keeps the same elapsed length. A watermark
// at or before start leaves the window empty: the period's first hour has no
// summary yet and the page shows its empty state.
//
// A finished period keeps its bounds (all of its slices are closed) but is still
// marked RollupOnly, so its reads never fall back to usage_logs.
func CutBusinessRollupWindow(w BusinessWindow, watermark time.Time) BusinessWindow {
	w.RollupOnly = true
	if !w.IsPartial {
		return w
	}
	cut := watermark
	if cut.After(w.End) {
		cut = w.End
	}
	if cut.Before(w.Start) {
		cut = w.Start
	}
	w.EffectiveEnd = cut
	w.PrevEffectiveEnd = w.PrevStart
	if elapsed := cut.Sub(w.Start); elapsed > 0 {
		if p := w.PrevStart.Add(elapsed); p.Before(w.PrevEnd) {
			w.PrevEffectiveEnd = p
		}
	}
	w.ElapsedDays = businessElapsedDays(w.Start, w.EffectiveEnd, w.Location())
	return w
}

// validate checks both halves of the window: start before (effective) end and at
// most MaxRange long. A rollup-only window may be empty (its first hour has no
// summary yet): that is a legal answer, not an invalid range.
func (w BusinessWindow) validate() error {
	if w.RollupOnly {
		if w.Start.IsZero() || w.effectiveEnd().Before(w.Start) {
			return ErrInvalidRange
		}
		if w.PrevStart.IsZero() || w.prevEffectiveEnd().Before(w.PrevStart) {
			return ErrInvalidRange
		}
	} else {
		if err := checkRange(w.Start, w.effectiveEnd()); err != nil {
			return err
		}
		if err := checkRange(w.PrevStart, w.prevEffectiveEnd()); err != nil {
			return err
		}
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
//
// The experience and shape figures are the shared semantics of
// business_metrics.go: PromptTokens is the whole input, ISL/OSL are the mean
// prompt and output tokens of the requests that reported usage, TTFTMs the mean
// censored first-token time (the rollup's own additive ttft_sum_ms /
// ttft_samples, so the summary and the pivot read one figure), OutputTPS the
// token-weighted decode rate and CostPerMillionTokens the mean price of a
// million tokens. TTFTFastRate / TTFTSlowRate are the additive latency buckets
// (share of samples at or under 1000 ms / over 3000 ms). Each is null without a
// sample, and the two rates also while their slice predates gatex_0056.
type BusinessTotals struct {
	Requests            int64    `json:"requests"`
	PromptTokens        int64    `json:"prompt_tokens"`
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
	ISL                 *float64 `json:"isl"`
	OSL                 *float64 `json:"osl"`
	TTFTMs              *float64 `json:"ttft_ms"`
	TTFTSamples         int64    `json:"ttft_samples"`
	TTFTCensored        int64    `json:"ttft_censored"`
	TTFTFastRate        *float64 `json:"ttft_fast_rate"`
	TTFTSlowRate        *float64 `json:"ttft_slow_rate"`
	OutputTPS           *float64 `json:"output_tps"`
	CostPerMillionToken *float64 `json:"cost_per_million_tokens"`
}

// BusinessPrevTotals are the comparison window's sums, in the same shape as the
// current ones so every 环比 (TTFT included) is one subtraction.
type BusinessPrevTotals struct {
	Requests            int64    `json:"requests"`
	PromptTokens        int64    `json:"prompt_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	Cost                float64  `json:"cost"`
	ISL                 *float64 `json:"isl"`
	OSL                 *float64 `json:"osl"`
	TTFTMs              *float64 `json:"ttft_ms"`
	TTFTSamples         int64    `json:"ttft_samples"`
	TTFTFastRate        *float64 `json:"ttft_fast_rate"`
	TTFTSlowRate        *float64 `json:"ttft_slow_rate"`
	OutputTPS           *float64 `json:"output_tps"`
	CostPerMillionToken *float64 `json:"cost_per_million_tokens"`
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

// BusinessSummaryResult is the answer of BusinessSummary.
type BusinessSummaryResult struct {
	Window     BusinessWindow     `json:"window"`
	Timezone   string             `json:"timezone"`
	SnapshotAt time.Time          `json:"snapshot_at"`
	Totals     BusinessTotals     `json:"totals"`
	PrevTotals BusinessPrevTotals `json:"prev_totals"`
	Adoption   BusinessAdoption   `json:"adoption"`
}

// BusinessDaily is one natural day of the window in the caller's zone. TTFTMs is
// the mean censored first-token time of the day (the same additive mean as the
// summary and the pivot, so no percentile ever sorts a day's samples), TTFTSamples
// its sample count and OutputTPS the day's token-weighted decode rate.
type BusinessDaily struct {
	Date         string   `json:"date"`
	Requests     int64    `json:"requests"`
	PromptTokens int64    `json:"prompt_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	TotalTokens  int64    `json:"total_tokens"`
	Cost         float64  `json:"cost"`
	DAU          int64    `json:"dau"`
	TTFTMs       *float64 `json:"ttft_ms"`
	TTFTSamples  int64    `json:"ttft_samples"`
	OutputTPS    *float64 `json:"output_tps"`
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
// that is not soft-deleted, not removed, of a team that is not soft-deleted.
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
// totals, the comparison window's totals and the adoption figures.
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
		activeUsers, activeKeyIDs, err := businessSummaryCurrent(ctx, tx, bs, scopeUserIDs, w, res, s)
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
		return businessSummaryPrevTotals(ctx, tx, bs, scopeUserIDs, w, res, s)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business summary: %w", err)
	}
	res.Totals.finish()
	if res.Adoption.TotalMembers > 0 {
		res.Adoption.Penetration = businessRatio(res.Adoption.ActiveMembers, res.Adoption.TotalMembers)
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

// businessSummaryCurrent reads the current window's totals (the shared additive
// primitives, the censored TTFT mean included) in one plain aggregate, then the
// active accounts and keys in one GROUPING SETS scan (zero COUNT(DISTINCT) sorts).
func businessSummaryCurrent(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult, s *Service) (map[int64]struct{}, []int64, error) {
	if used, users, keys, err := businessSummaryCurrentRollup(ctx, tx, bs, scopeUserIDs, w, res, s); used || err != nil {
		return users, keys, err
	}
	a := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	// The duration figures stay on the summary (the pivot never reads them), so
	// they are appended here rather than in the shared metric columns.
	query := `SELECT ` + businessMetricSumCols + `,
       COALESCE(SUM(ul.duration_ms::bigint) FILTER (WHERE ul.duration_ms > 0), 0),
       COUNT(*) FILTER (WHERE ul.duration_ms > 0)
FROM usage_logs ul` + cond
	var m businessMetrics
	var durSum, durCnt int64
	if err := tx.QueryRowContext(ctx, query, a.args...).Scan(
		append(m.dest(), &durSum, &durCnt)...); err != nil {
		return nil, nil, err
	}
	t := &res.Totals
	t.Requests = m.requests
	t.PromptTokens = m.promptTokens()
	t.NewInputTokens = m.newInputTokens()
	t.ContextReuseTokens = m.cacheRead
	t.OutputTokens = m.output
	t.TotalTokens = m.totalTokens()
	t.Cost = m.cost
	t.ISL, t.OSL = m.isl(), m.osl()
	t.TTFTMs = m.ttftMs()
	t.TTFTSamples, t.TTFTCensored = m.ttftSamples, m.ttftCensored
	t.TTFTFastRate, t.TTFTSlowRate = m.ttftFastRate(), m.ttftSlowRate()
	t.OutputTPS = m.outputTPS()
	t.CostPerMillionToken = m.costPerMillionTokens()
	t.DurationSampleCount = durCnt
	if durCnt > 0 {
		value := float64(durSum) / float64(durCnt)
		t.AvgDurationMs = &value
	}

	// The active accounts and keys: one GROUPING SETS scan over the same window
	// (a (user_id) set and an (api_key_id) set), never a COUNT(DISTINCT).
	activeQuery := `SELECT GROUPING(ul.user_id), ul.user_id, COALESCE(ul.api_key_id, 0)
FROM usage_logs ul` + cond + `
GROUP BY GROUPING SETS ((ul.user_id), (ul.api_key_id))`
	activeUsers := map[int64]struct{}{}
	var activeKeyIDs []int64
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			gid   int
			uid   sql.NullInt64
			keyID int64
		)
		if err := rows.Scan(&gid, &uid, &keyID); err != nil {
			return err
		}
		switch {
		case gid == 0:
			if uid.Valid {
				activeUsers[uid.Int64] = struct{}{}
			}
		case keyID > 0:
			activeKeyIDs = append(activeKeyIDs, keyID)
		}
		return nil
	}, activeQuery, a.args...)
	if err != nil {
		return nil, nil, err
	}
	res.Adoption.ActiveUsersTotal = int64(len(activeUsers))
	res.Adoption.ActiveKeys = int64(len(activeKeyIDs))
	return activeUsers, activeKeyIDs, nil
}

// businessSummaryPrevTotals reads the comparison window's sums and experience
// figures, so the caller can subtract any KPI of the answer (TTFT included).
func businessSummaryPrevTotals(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessSummaryResult, s *Service) error {
	if used, err := businessSummaryPrevTotalsRollup(ctx, tx, bs, scopeUserIDs, w, res, s); used || err != nil {
		return err
	}
	a := newSQLArgs(w.PrevStart, w.prevEffectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
	query := `SELECT ` + businessMetricSumCols + `
FROM usage_logs ul` + cond
	var m businessMetrics
	if err := tx.QueryRowContext(ctx, query, a.args...).Scan(m.dest()...); err != nil {
		return err
	}
	p := &res.PrevTotals
	p.Requests = m.requests
	p.PromptTokens = m.promptTokens()
	p.OutputTokens = m.output
	p.TotalTokens = m.totalTokens()
	p.Cost = m.cost
	p.ISL, p.OSL = m.isl(), m.osl()
	p.TTFTMs = m.ttftMs()
	p.TTFTSamples = m.ttftSamples
	p.TTFTFastRate, p.TTFTSlowRate = m.ttftFastRate(), m.ttftSlowRate()
	p.OutputTPS = m.outputTPS()
	p.CostPerMillionToken = m.costPerMillionTokens()
	return nil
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
		days, err := businessActivityCalendar(ctx, tx, bs, scopeUserIDs, w, res, s)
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

// businessActivityBucket folds one local hour of the window into the daily
// series, the weekday and hour distributions, and the day's additive experience
// sums (so a day's TTFT mean and decode rate never need a second scan).
type businessActivityBucket struct {
	res    *BusinessActivityResult
	byDate map[string]*BusinessDaily
	acc    map[string]*businessMetrics
}

// newBusinessActivityBucket returns a folder over the daily series in byDate.
func newBusinessActivityBucket(res *BusinessActivityResult, byDate map[string]*BusinessDaily) *businessActivityBucket {
	return &businessActivityBucket{res: res, byDate: byDate, acc: map[string]*businessMetrics{}}
}

// add folds one hour bucket: its totals, its experience atoms, and its share of
// the weekday and hour figures.
func (b *businessActivityBucket) add(ts time.Time, requests, totalTokens int64, cost float64, promptTokens, outTokens int64, e businessMetrics) {
	key := ts.Format("2006-01-02")
	d := b.byDate[key]
	if d == nil {
		d = &BusinessDaily{Date: key}
		b.byDate[key] = d
	}
	d.Requests += requests
	d.TotalTokens += totalTokens
	d.Cost += cost
	d.PromptTokens += promptTokens
	d.OutputTokens += outTokens
	acc := b.acc[key]
	if acc == nil {
		acc = &businessMetrics{}
		b.acc[key] = acc
	}
	acc.add(e)
	d.TTFTMs, d.TTFTSamples = acc.ttftMs(), acc.ttftSamples
	d.OutputTPS = acc.outputTPS()
	dow := int(ts.Weekday())
	if dow == 0 {
		dow = 7
	}
	b.res.Weekdays[dow-1].Requests += requests
	b.res.Weekdays[dow-1].TotalTokens += totalTokens
	if h := ts.Hour(); h >= 0 && h <= 23 {
		b.res.Hours[h].Requests += requests
		b.res.Hours[h].TotalTokens += totalTokens
	}
}

// businessActivityCalendar reads the daily, weekday, hour and per-account
// active-day figures of the window in two simple single-GROUP BY scans (zero
// COUNT(DISTINCT) and zero multi-set Sort):
//   - date_trunc('hour', created_at AT TIME ZONE $tz): at most 93×24 groups
//     yielding the daily totals, the weekdays, the 24-hour distribution and the
//     day's experience sums in Go. The censored TTFT mean and the decode rate are
//     folded from those sums, never from a percentile (a percentile sorts every
//     sample of the window, and the mean is what the pivot reports too).
//   - GROUP BY ul.user_id with 124-bit BIT_OR day bitmasks: pure HashAggregate
//     yielding both each account's unique active natural days and each day's
//     DAU. It stays the narrow two-column scan #166 measured: attaching the sums
//     to (day, user) spilled 28MB at work_mem=4MB.
//
// The daily series is then zero-filled for the elapsed natural days in Go.
func businessActivityCalendar(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, res *BusinessActivityResult, s *Service) (map[int64]int, error) {
	if used, days, err := businessActivityCalendarRollup(ctx, tx, bs, scopeUserIDs, w, res, s); used || err != nil {
		return days, err
	}
	byDate := map[string]*BusinessDaily{}
	days := map[int64]int{}
	var dauByOffset [124]int64
	loc := w.Location()
	if bs.team == nil || len(scopeUserIDs) > 0 {
		a := newSQLArgs(w.Start, w.effectiveEnd())
		tz := a.param(loc.String())
		cond := businessWhere(businessWindowCond, bs.usageCondFor(a.param, scopeUserIDs))
		// Query 1: the hour buckets in the window's local zone (safe across DST),
		// with the day's censored TTFT and decode atoms so the mean and the rate
		// come from the same scan.
		bucketQuery := `SELECT date_trunc('hour', ul.created_at AT TIME ZONE ` + tz + `),
       COUNT(*), ` + businessTokenSum + `, ` + businessCostSum + `,
       COALESCE(SUM(` + businessPromptTokens + `), 0),
       COALESCE(SUM(ul.output_tokens), 0),
       COALESCE(SUM(` + censoredTTFT + `), 0),
       COUNT(` + censoredTTFT + `),
       COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + latencySample + `), 0),
       COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + latencySample + `), 0)
FROM usage_logs ul` + cond + `
GROUP BY 1`
		bucket := newBusinessActivityBucket(res, byDate)
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				ts                      time.Time
				requests                int64
				totalTokens             int64
				cost                    float64
				promptTokens, outTokens int64
				e                       businessMetrics
			)
			if err := rows.Scan(&ts, &requests, &totalTokens, &cost, &promptTokens, &outTokens,
				&e.ttftSumMs, &e.ttftSamples, &e.decodeTokens, &e.decodeMs); err != nil {
				return err
			}
			bucket.add(ts, requests, totalTokens, cost, promptTokens, outTokens, e)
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
	businessActivityFill(res, w, byDate, dauByOffset)
	return days, nil
}

// businessActivityFill zero-fills the daily series for the elapsed natural days
// of the window: [start, effective_end) contains the instant of each of them, so
// a day that has not begun has no bar.
func businessActivityFill(res *BusinessActivityResult, w BusinessWindow, byDate map[string]*BusinessDaily, dauByOffset [124]int64) {
	loc := w.Location()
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

// businessMember is one member row the board reads: the account's row, its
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

// name is what the board shows for the member: the display name, else the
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
// person: the member base of the pivot and the onboarded predicate of the
// summary and activity figures. One read of gatex_members, never of usage_logs.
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

// businessTeam is one live team of the view root's subtree.
type businessTeam struct {
	ID    int64
	Code  string
	Name  string
	Path  string
	Depth int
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
