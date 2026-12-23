package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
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
	loc := w.Location()
	year, month, day := w.Start.In(loc).Date()
	days := 0
	for d := time.Date(year, month, day, 0, 0, 0, 0, loc); d.Before(w.effectiveEnd().In(loc)); d = d.AddDate(0, 0, 1) {
		days++
	}
	return days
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

// businessSearch is the keyword predicate over the given columns ("" without a
// keyword); pattern is already a parameter with the LIKE wildcards around the
// escaped keyword.
func businessSearch(pattern string, cols ...string) string {
	if pattern == "" {
		return ""
	}
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = c + ` ILIKE ` + pattern + ` ESCAPE '\'`
	}
	return "(" + strings.Join(parts, " OR ") + ")"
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
		SnapshotAt: time.Now().UTC(),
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
// weekday and hour totals.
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
		if err := businessActivityDaily(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessActivityWeekdays(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessActivityHours(ctx, tx, bs, w, res); err != nil {
			return err
		}
		return businessActivityTiers(ctx, tx, bs, w, res)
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

// businessActivityDaily reads the daily sums of the window, the days in Loc.
func businessActivityDaily(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessActivityResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT to_char(ul.created_at AT TIME ZONE ` + tz + `, 'YYYY-MM-DD'), COUNT(*),
       ` + businessTokenSum + `, ` + businessCostSum + `, COUNT(DISTINCT ul.user_id)
FROM usage_logs ul` + cond + `
GROUP BY 1`
	byDate := map[string]*BusinessDaily{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var d BusinessDaily
		if err := rows.Scan(&d.Date, &d.Requests, &d.TotalTokens, &d.Cost, &d.DAU); err != nil {
			return err
		}
		byDate[d.Date] = &d
		return nil
	}, query, a.args...)
	if err != nil {
		return err
	}
	// The elapsed natural days of the window: [start, effective_end) contains
	// the instant of each of them, so a day that has not begun has no bar.
	loc := w.Location()
	year, month, date := w.Start.In(loc).Date()
	day := time.Date(year, month, date, 0, 0, 0, 0, loc)
	for end := w.effectiveEnd().In(loc); day.Before(end); day = day.AddDate(0, 0, 1) {
		key := day.Format("2006-01-02")
		if d, ok := byDate[key]; ok {
			res.Daily = append(res.Daily, *d)
			continue
		}
		res.Daily = append(res.Daily, BusinessDaily{Date: key})
	}
	return nil
}

// businessActivityWeekdays reads the ISO weekday sums (1 = Monday .. 7 = Sunday).
func businessActivityWeekdays(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessActivityResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT EXTRACT(ISODOW FROM ul.created_at AT TIME ZONE ` + tz + `)::int, COUNT(*), ` + businessTokenSum + `
FROM usage_logs ul` + cond + `
GROUP BY 1`
	return eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			dow         int
			requests    int64
			totalTokens int64
		)
		if err := rows.Scan(&dow, &requests, &totalTokens); err != nil {
			return err
		}
		if dow < 1 || dow > 7 {
			return nil
		}
		res.Weekdays[dow-1].Requests = requests
		res.Weekdays[dow-1].TotalTokens = totalTokens
		return nil
	}, query, a.args...)
}

// businessActivityHours reads the hour-of-day sums (0..23).
func businessActivityHours(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessActivityResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT EXTRACT(HOUR FROM ul.created_at AT TIME ZONE ` + tz + `)::int, COUNT(*), ` + businessTokenSum + `
FROM usage_logs ul` + cond + `
GROUP BY 1`
	return eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			hour        int
			requests    int64
			totalTokens int64
		)
		if err := rows.Scan(&hour, &requests, &totalTokens); err != nil {
			return err
		}
		if hour < 0 || hour > 23 {
			return nil
		}
		res.Hours[hour].Requests = requests
		res.Hours[hour].TotalTokens = totalTokens
		return nil
	}, query, a.args...)
}

// businessActivityTiers counts the onboarded members by their number of active
// natural days in the window, in the tiers of the window's mode; the three
// counts sum to the adoption's active members.
func businessActivityTiers(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessActivityResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	tz := a.param(w.Location().String())
	cond := businessWhere(bs.listedCond(), bs.memberCond(a.param))
	query := `SELECT m.native_user_id, COUNT(DISTINCT (ul.created_at AT TIME ZONE ` + tz + `)::date)
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id
JOIN usage_logs ul ON ul.user_id = m.native_user_id AND ` + businessWindowCond + cond + `
GROUP BY 1`
	days := []int{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			id int64
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		days = append(days, n)
		return nil
	}, query, a.args...)
	if err != nil {
		return err
	}
	mode := businessTierMode(w.elapsedDays())
	defs := businessTierDefs(mode)
	counts := make([]int64, len(defs))
	var active int64
	for _, n := range days {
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
	return nil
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
		if err := businessModelPalette(ctx, tx, bs, w, res); err != nil {
			return err
		}
		if err := businessDepartments(ctx, tx, bs, w, q, res); err != nil {
			return err
		}
		if err := businessKeys(ctx, tx, bs, w, q, res); err != nil {
			return err
		}
		return businessUsers(ctx, tx, bs, w, q, res)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business rankings: %w", err)
	}
	return res, nil
}

// businessModelPalette is the window's heaviest models, the order every model
// breakdown keeps.
func businessModelPalette(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, res *BusinessRankingsResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	limit := a.param(businessTopModels)
	cond := businessWhere(businessWindowCond, bs.usageCond(a.param))
	query := `SELECT ul.model
FROM usage_logs ul` + cond + `
GROUP BY ul.model
ORDER BY ` + businessTokenSum + ` DESC, COUNT(*) DESC, ul.model ASC
LIMIT ` + limit
	return eachRow(ctx, tx, func(rows *sql.Rows) error {
		var model string
		if err := rows.Scan(&model); err != nil {
			return err
		}
		res.ModelPaletteOrder = append(res.ModelPaletteOrder, model)
		return nil
	}, query, a.args...)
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

// businessDepartments builds the department ranking: the view root's direct
// children with their subtrees rolled up, the root's own members, and the
// fallback of the usage no onboarded member row owns. The items plus Others
// equal the totals without a keyword.
func businessDepartments(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult) error {
	// The scope's whole usage: the totals every department is a part of.
	a := newSQLArgs(w.Start, w.effectiveEnd())
	totals := &res.Departments.Totals
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), `+businessTokenSum+`, `+businessCostSum+`
FROM usage_logs ul`+businessWhere(businessWindowCond, bs.usageCond(a.param)), a.args...).
		Scan(&totals.Requests, &totals.TotalTokens, &totals.Cost); err != nil {
		return err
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
	// The onboarded member counts of every team.
	m := &sqlArgs{}
	cond := businessWhere(bs.listedCond(), bs.memberCond(m.param))
	err = eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			teamID int64
			n      int64
		)
		if err := rows.Scan(&teamID, &n); err != nil {
			return err
		}
		if t := byID[teamID]; t != nil {
			bucket(businessDeptBucket(root.Path, t.Path)).members += n
		}
		return nil
	}, `SELECT m.team_id, COUNT(DISTINCT m.native_user_id)
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id`+cond+`
GROUP BY 1`, m.args...)
	if err != nil {
		return err
	}
	// Their usage in the window.
	u := newSQLArgs(w.Start, w.effectiveEnd())
	cond = businessWhere(businessWindowCond, bs.listedCond(), bs.memberCond(u.param))
	err = eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			teamID   int64
			requests int64
			tokens   int64
			cost     float64
			active   int64
		)
		if err := rows.Scan(&teamID, &requests, &tokens, &cost, &active); err != nil {
			return err
		}
		if t := byID[teamID]; t != nil {
			d := bucket(businessDeptBucket(root.Path, t.Path))
			d.requests += requests
			d.tokens += tokens
			d.cost += cost
			d.active += active
		}
		return nil
	}, `SELECT m.team_id, COUNT(*), `+businessTokenSum+`, `+businessCostSum+`, COUNT(DISTINCT ul.user_id)
FROM usage_logs ul
JOIN gatex_members m ON m.native_user_id = ul.user_id
JOIN gatex_teams t ON t.id = m.team_id`+cond+`
GROUP BY 1`, u.args...)
	if err != nil {
		return err
	}
	// The three heaviest users of every team, rolled up like its usage.
	tu := newSQLArgs(w.Start, w.effectiveEnd())
	cond = businessWhere(businessWindowCond, bs.listedCond(), bs.memberCond(tu.param))
	err = eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			teamID int64
			user   BusinessDepartmentUser
		)
		if err := rows.Scan(&teamID, &user.NativeUserID, &user.DisplayName, &user.Email, &user.TotalTokens); err != nil {
			return err
		}
		if t := byID[teamID]; t != nil {
			d := bucket(businessDeptBucket(root.Path, t.Path))
			d.topUsers = append(d.topUsers, user)
		}
		return nil
	}, `SELECT team_id, native_user_id, display_name, email, tokens FROM (
  SELECT m.team_id AS team_id, ul.user_id AS native_user_id,
         COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), NULLIF(gus.email, ''), '') AS display_name,
         COALESCE(gu.email, gus.email, '') AS email,
         `+businessTokenSum+` AS tokens,
         row_number() OVER (PARTITION BY m.team_id ORDER BY `+businessTokenSum+` DESC, ul.user_id ASC) AS rn
  FROM usage_logs ul
  JOIN gatex_members m ON m.native_user_id = ul.user_id
  JOIN gatex_teams t ON t.id = m.team_id
  LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
  LEFT JOIN gatex_gateway_users gus ON gus.id = ul.user_id`+cond+`
  GROUP BY m.team_id, ul.user_id, gu.display_name, gu.email, gus.email
) x WHERE rn <= `+tu.param(businessDeptTopUsers)+`
ORDER BY team_id, tokens DESC, native_user_id`, tu.args...)
	if err != nil {
		return err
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
	var onboarded businessSums
	for _, path := range order {
		d := buckets[path]
		if d == nil || d.team == nil {
			continue
		}
		onboarded.Requests += d.requests
		onboarded.TotalTokens += d.tokens
		onboarded.Cost += d.cost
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
			return a.TotalTokens > b.TotalTokens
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

// businessPerKey is the window's usage of every key of the scope, one row per
// key (kid, requests, tokens, cost).
func businessPerKey(a *sqlArgs, bs *businessScope, w BusinessWindow) string {
	cond := businessWhere(businessWindowCond, `ul.api_key_id IS NOT NULL`, bs.usageCond(a.param))
	return `perkey AS (
  SELECT ul.api_key_id AS kid, COUNT(*) AS requests, ` + businessTokenSum + ` AS tokens, ` + businessCostSum + ` AS cost
  FROM usage_logs ul` + cond + `
  GROUP BY 1
)`
}

// businessKeyGroupExpr is the grouping column of a key row: the key itself (key
// mode), or its trimmed application name with every unnamed key a group of its
// own (app mode).
func businessKeyGroupExpr(app bool) string {
	if !app {
		return `'k:' || p.kid`
	}
	return `CASE WHEN ` + businessAppName + ` = '' THEN 'k:' || p.kid ELSE 'a:' || ` + businessAppName + ` END`
}

// businessKeyRow is one key of a chosen group: what the row shows and how much
// of the window's usage the key owns.
type businessKeyRow struct {
	gkey       string
	kid        int64
	requests   int64
	tokens     int64
	cost       float64
	keyName    string
	maskedKey  string
	keyDeleted bool
	appName    string
	owner      int64
	listed     bool
	teamID     int64
	teamName   string
	display    string
	email      string
}

// businessKeys builds the application / API key ranking: the top groups of the
// window by tokens, their keys with the owning member rows, and the model
// breakdown of those keys.
func businessKeys(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult) error {
	app := q.KeyMode == BusinessKeyModeApp
	groupExpr := businessKeyGroupExpr(app)
	// Step 1: the top groups.
	a := newSQLArgs(w.Start, w.effectiveEnd())
	limit := a.param(q.KeyLimit)
	var pattern string
	if q.Q != "" {
		pattern = a.param("%" + likeEscape(q.Q) + "%")
	}
	search := businessSearch(pattern, `COALESCE(k.name, '')`, businessAppName,
		`COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), '')`, `COALESCE(gu.email, gus.email, '')`)
	step1 := `WITH ` + businessPerKey(a, bs, w) + `,
row AS (
  SELECT ` + groupExpr + ` AS gkey, p.kid, p.requests, p.tokens, p.cost
  FROM perkey p
  JOIN api_keys k ON k.id = p.kid
  LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = p.kid
  LEFT JOIN gatex_members m ON m.native_user_id = k.user_id
  LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
  LEFT JOIN gatex_gateway_users gus ON gus.id = k.user_id` + businessWhere(search) + `
)
SELECT gkey, SUM(requests), SUM(tokens), SUM(cost), COUNT(*) OVER ()
FROM row
GROUP BY gkey
ORDER BY SUM(tokens) DESC, SUM(requests) DESC, gkey ASC
LIMIT ` + limit
	type group struct {
		gkey     string
		requests int64
		tokens   int64
		cost     float64
	}
	var (
		groups []group
		total  int
	)
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var g group
		if err := rows.Scan(&g.gkey, &g.requests, &g.tokens, &g.cost, &total); err != nil {
			return err
		}
		groups = append(groups, g)
		return nil
	}, step1, a.args...)
	if err != nil {
		return err
	}
	res.Keys.TotalItems = total
	res.Keys.Truncated = total > q.KeyLimit

	// Step 2: the keys of the chosen groups.
	gkeys := make([]string, len(groups))
	for i, g := range groups {
		gkeys[i] = g.gkey
	}
	byGroup := map[string][]businessKeyRow{}
	var kids []int64
	if len(gkeys) > 0 {
		b := newSQLArgs(w.Start, w.effectiveEnd())
		filter := b.param(pq.Array(gkeys))
		listed := `(` + bs.listedCond() + `)`
		if mc := bs.memberCond(b.param); mc != "" {
			listed = `(` + bs.listedCond() + ` AND ` + mc + `)`
		}
		step2 := `WITH ` + businessPerKey(b, bs, w) + `,
row AS (
  SELECT ` + groupExpr + ` AS gkey, p.kid, p.requests, p.tokens, p.cost,
         COALESCE(k.name, '') AS key_name,
         CASE WHEN k.deleted_at IS NULL THEN ` + store.MaskedKeyExpr + ` ELSE '' END AS masked_key,
         COALESCE(k.deleted_at IS NOT NULL, false) AS key_deleted,
         ` + businessAppName + ` AS app_name,
         COALESCE(k.user_id, 0) AS owner_native,
         ` + listed + ` AS listed,
         COALESCE(m.team_id, 0) AS team_id,
         COALESCE(t.name, '') AS team_name,
         COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), NULLIF(gus.email, ''), '') AS display_name,
         COALESCE(gu.email, gus.email, '') AS email
  FROM perkey p
  JOIN api_keys k ON k.id = p.kid
  LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = p.kid
  LEFT JOIN gatex_members m ON m.native_user_id = k.user_id
  LEFT JOIN gatex_teams t ON t.id = m.team_id
  LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
  LEFT JOIN gatex_gateway_users gus ON gus.id = k.user_id
)
SELECT * FROM row WHERE gkey = ANY(` + filter + `::text[])
ORDER BY tokens DESC, kid ASC`
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var r businessKeyRow
			if err := rows.Scan(&r.gkey, &r.kid, &r.requests, &r.tokens, &r.cost, &r.keyName, &r.maskedKey,
				&r.keyDeleted, &r.appName, &r.owner, &r.listed, &r.teamID, &r.teamName,
				&r.display, &r.email); err != nil {
				return err
			}
			byGroup[r.gkey] = append(byGroup[r.gkey], r)
			kids = append(kids, r.kid)
			return nil
		}, step2, b.args...)
		if err != nil {
			return err
		}
	}

	// Step 3: the models of those keys.
	models := map[int64]map[string]int64{}
	if len(kids) > 0 {
		c := newSQLArgs(w.Start, w.effectiveEnd())
		ids := c.param(pq.Array(kids))
		cond := businessWhere(businessWindowCond, `ul.api_key_id = ANY(`+ids+`::bigint[])`, bs.usageCond(c.param))
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				kid         int64
				model       string
				totalTokens int64
			)
			if err := rows.Scan(&kid, &model, &totalTokens); err != nil {
				return err
			}
			if models[kid] == nil {
				models[kid] = map[string]int64{}
			}
			models[kid][model] = totalTokens
			return nil
		}, `SELECT ul.api_key_id, ul.model, `+businessTokenSum+`
FROM usage_logs ul`+cond+`
GROUP BY 1, 2`, c.args...)
		if err != nil {
			return err
		}
	}

	for _, g := range groups {
		rows := byGroup[g.gkey]
		// A group's figures are its keys' whole usage, not only the rows the
		// keyword matched: a selected application is shown with all its keys.
		item := BusinessKey{
			KeyIDs: []int64{}, KeyNames: []string{}, ModelBreakdown: []BusinessModelTokens{},
		}
		owners := map[int64]struct{}{}
		teams := map[int64]struct{}{}
		modelsOfItem := map[string]int64{}
		for _, r := range rows {
			item.KeyCount++
			item.KeyIDs = append(item.KeyIDs, r.kid)
			item.KeyNames = append(item.KeyNames, r.keyName)
			item.Requests += r.requests
			item.TotalTokens += r.tokens
			item.Cost += r.cost
			if item.AppName == "" {
				item.AppName = r.appName
			}
			if r.owner > 0 {
				owners[r.owner] = struct{}{}
			}
			if r.listed && r.teamID > 0 {
				teams[r.teamID] = struct{}{}
			}
			for model, totalTokens := range models[r.kid] {
				modelsOfItem[model] += totalTokens
			}
		}
		if len(rows) == 1 {
			r := rows[0]
			item.KeyID = r.kid
			item.KeyName = r.keyName
			item.MaskedKey = r.maskedKey
			item.Editable = !r.keyDeleted && r.listed
		}
		item.OwnerCount = len(owners)
		if item.OwnerCount == 1 {
			for _, r := range rows {
				if _, ok := owners[r.owner]; ok && r.owner > 0 {
					item.OwnerUserID, item.OwnerName, item.OwnerEmail = r.owner, r.display, r.email
					break
				}
			}
		}
		item.TeamCount = len(teams)
		if item.TeamCount == 1 {
			for _, r := range rows {
				if r.listed && r.teamID > 0 {
					item.TeamID, item.TeamName = r.teamID, r.teamName
					break
				}
			}
		}
		item.ModelBreakdown = businessFoldModels(modelsOfItem, res.ModelPaletteOrder)
		res.Keys.Items = append(res.Keys.Items, item)
	}

	// The keys of the window without an application name.
	u := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, `ul.api_key_id IS NOT NULL`, businessAppName+` = ''`, bs.usageCond(u.param))
	return tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT ul.api_key_id)
FROM usage_logs ul
LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = ul.api_key_id`+cond, u.args...).
		Scan(&res.Keys.UnnamedKeyCount)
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

// businessUserRow is one user of the user ranking.
type businessUserRow struct {
	uid        int64
	requests   int64
	tokens     int64
	cost       float64
	memberID   int64
	listed     bool
	teamID     int64
	teamName   string
	display    string
	email      string
	models     map[string]int64
	activeDays int
}

// businessUsers builds the user ranking: the window's heaviest accounts with
// their model breakdown and active days, and the top 5 / top 10 concentration.
func businessUsers(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessRankingsQuery, res *BusinessRankingsResult) error {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	limit := a.param(q.UserLimit)
	var pattern string
	if q.Q != "" {
		pattern = a.param("%" + likeEscape(q.Q) + "%")
	}
	listed := `(` + bs.listedCond() + `)`
	if mc := bs.memberCond(a.param); mc != "" {
		listed = `(` + bs.listedCond() + ` AND ` + mc + `)`
	}
	search := businessSearch(pattern,
		`COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), NULLIF(gus.email, ''), '')`,
		`COALESCE(gu.email, gus.email, '')`)
	query := `WITH peruser AS (
  SELECT ul.user_id AS uid, COUNT(*) AS requests, ` + businessTokenSum + ` AS tokens, ` + businessCostSum + ` AS cost
  FROM usage_logs ul` + businessWhere(businessWindowCond, bs.usageCond(a.param)) + `
  GROUP BY 1
)
SELECT p.uid, p.requests, p.tokens, p.cost, COUNT(*) OVER (),
       COALESCE(m.id, 0), ` + listed + `, COALESCE(m.team_id, 0), COALESCE(t.name, ''),
       COALESCE(NULLIF(gu.display_name, ''), NULLIF(gu.email, ''), NULLIF(gus.email, ''), ''),
       COALESCE(gu.email, gus.email, '')
FROM peruser p
LEFT JOIN gatex_members m ON m.native_user_id = p.uid
LEFT JOIN gatex_teams t ON t.id = m.team_id
LEFT JOIN gatex_users gu ON gu.id = m.gatex_user_id
LEFT JOIN gatex_gateway_users gus ON gus.id = p.uid` + businessWhere(search) + `
ORDER BY p.tokens DESC, p.requests DESC, p.uid ASC
LIMIT ` + limit
	var (
		users []businessUserRow
		total int
	)
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var u businessUserRow
		if err := rows.Scan(&u.uid, &u.requests, &u.tokens, &u.cost, &total, &u.memberID, &u.listed,
			&u.teamID, &u.teamName, &u.display, &u.email); err != nil {
			return err
		}
		users = append(users, u)
		return nil
	}, query, a.args...)
	if err != nil {
		return err
	}
	res.Users.TotalUsers = total
	res.Users.Truncated = total > q.UserLimit

	// Step 2: the models and the active natural days of the chosen users.
	if len(users) > 0 {
		ids := make([]int64, len(users))
		for i := range users {
			ids[i] = users[i].uid
			users[i].models = map[string]int64{}
		}
		b := newSQLArgs(w.Start, w.effectiveEnd())
		list := b.param(pq.Array(ids))
		cond := businessWhere(businessWindowCond, `ul.user_id = ANY(`+list+`::bigint[])`, bs.usageCond(b.param))
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				uid         int64
				model       string
				totalTokens int64
			)
			if err := rows.Scan(&uid, &model, &totalTokens); err != nil {
				return err
			}
			for i := range users {
				if users[i].uid == uid {
					users[i].models[model] = totalTokens
				}
			}
			return nil
		}, `SELECT ul.user_id, ul.model, `+businessTokenSum+`
FROM usage_logs ul`+cond+`
GROUP BY 1, 2`, b.args...)
		if err != nil {
			return err
		}
		c := newSQLArgs(w.Start, w.effectiveEnd())
		list = c.param(pq.Array(ids))
		tz := c.param(w.Location().String())
		cond = businessWhere(businessWindowCond, `ul.user_id = ANY(`+list+`::bigint[])`, bs.usageCond(c.param))
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				uid  int64
				days int
			)
			if err := rows.Scan(&uid, &days); err != nil {
				return err
			}
			for i := range users {
				if users[i].uid == uid {
					users[i].activeDays = days
				}
			}
			return nil
		}, `SELECT ul.user_id, COUNT(DISTINCT (ul.created_at AT TIME ZONE `+tz+`)::date)
FROM usage_logs ul`+cond+`
GROUP BY 1`, c.args...)
		if err != nil {
			return err
		}
	}
	for _, u := range users {
		res.Users.Items = append(res.Users.Items, BusinessUser{
			NativeUserID: u.uid, MemberID: u.memberID, DisplayName: u.display, Email: u.email,
			TeamID: u.teamID, TeamName: u.teamName, IsFallback: !u.listed,
			ActiveDays: u.activeDays, ModelCount: len(u.models),
			Requests: u.requests, TotalTokens: u.tokens,
			AvgTokensPerRequest: businessRatio(u.tokens, u.requests),
			Cost:                u.cost,
			ModelBreakdown:      businessFoldModels(u.models, res.ModelPaletteOrder),
		})
	}

	// The concentration: the heaviest accounts of the window, whatever the
	// keyword.
	d := newSQLArgs(w.Start, w.effectiveEnd())
	cond := businessWhere(businessWindowCond, bs.usageCond(d.param))
	query = `WITH peruser AS (
  SELECT ul.user_id AS uid, ` + businessTokenSum + ` AS tokens
  FROM usage_logs ul` + cond + `
  GROUP BY 1
), ranked AS (
  SELECT tokens, row_number() OVER (ORDER BY tokens DESC, uid ASC) AS rn FROM peruser
)
SELECT COALESCE(SUM(tokens) FILTER (WHERE rn <= 5), 0), COALESCE(SUM(tokens) FILTER (WHERE rn <= 10), 0)
FROM ranked`
	var top5, top10 int64
	if err := tx.QueryRowContext(ctx, query, d.args...).Scan(&top5, &top10); err != nil {
		return err
	}
	whole := res.Departments.Totals.TotalTokens
	res.Users.Top5TokenShare = businessShare(top5, whole)
	res.Users.Top10TokenShare = businessShare(top10, whole)
	return nil
}
