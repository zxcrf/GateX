package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// Usage pivot (docs/gatex/design/usage-pivot.md): the usage_logs rows of a
// window grouped by one of six conformed dimensions (model, team, application,
// user, API key, group) and narrowed by any combination of the others, each row
// with its place in the window before, its absolute deltas, its contribution to
// the slice's change and its efficiency ratios. A drill-down is the same read
// with the clicked row moved into the filter and another dimension picked.
//
// Unlike the ranking it starts from usage_logs, but it lists the rows with usage
// in EITHER window: a row that fell to zero is dropped, never hidden, so the
// previous window's totals stay explainable. Both windows are summed by ONE scan
// of the usage rows, as conditional aggregates.
//
// The team of a usage row is its user's CURRENT member row
// (gatex_members.native_user_id is unique): usage_logs keeps no team, so the
// usage of someone who moved teams counts for their new team. A user without a
// member row is in team 0 (unassigned). The application of a usage row is the
// application name of its API key (gatex_api_key_apps), '' when unnamed; the
// group is usage_logs.group_id, 0 when ungrouped.

// Pivot dimensions.
const (
	PivotDimModel = "model"
	PivotDimTeam  = "team"
	PivotDimApp   = "app"
	PivotDimUser  = "user"
	PivotDimKey   = "api_key"
	PivotDimGroup = "group"
)

// Pivot presence: which rows of the slice are listed.
const (
	// PivotPresenceActive lists the rows with usage in the current window.
	PivotPresenceActive = "active"
	// PivotPresenceAll lists them with the rows that fell to zero.
	PivotPresenceAll = "all"
	// PivotPresenceDropped lists only the rows that fell to zero.
	PivotPresenceDropped = "dropped"
)

// Pivot periods: a calendar day, week (Monday first) or month in the caller's
// zone, or a custom [start, end).
const (
	PivotPeriodDay    = "day"
	PivotPeriodWeek   = "week"
	PivotPeriodMonth  = "month"
	PivotPeriodCustom = "custom"
)

// Pivot defaults and bounds: the page the table shows is at most
// MaxRankViewPageSize rows, an export at most MaxRankPageSize (one page), and
// the in-memory snapshot of a slice at most MaxPivotSliceRows rows.
const (
	DefaultPivotSortBy   = "total_tokens"
	DefaultPivotPageSize = 20
	// MaxPivotKeyword is the longest keyword the search takes, in characters.
	MaxPivotKeyword = 100
	// MaxPivotAppNameLen is the longest application name a filter takes, in
	// characters: the longest one gatex_api_key_apps stores.
	MaxPivotAppNameLen = 64
	// MaxPivotSliceRows is the most rows one cached slice snapshot holds. A
	// wider slice is ordered, filtered and paged by the store instead.
	MaxPivotSliceRows = MaxRankPageSize
)

// ErrInvalidPivot: dim, sort_by, sort_order, page, page_size, presence, q or
// period is outside its accepted values, or two filters that exclude each other
// are both set.
var ErrInvalidPivot = errors.New("gatex usage: invalid pivot query")

// PivotFilter narrows the usage rows; zero fields do not filter. Model is the
// raw usage_logs.model column, as every dashboard read; TeamID is the user's
// current team, exactly that team (a sub-team is a row of its own). App is the
// API key's application name; GroupID is usage_logs.group_id.
type PivotFilter struct {
	Model    string
	APIKeyID int64
	UserID   int64
	TeamID   int64
	// Unassigned picks the rows of users with no member row (team 0 of the
	// team dimension). It cannot go with TeamID.
	Unassigned bool
	GroupID    int64
	// NoGroup picks the calls with no group (the group dimension's 0). It
	// cannot go with GroupID.
	NoGroup bool
	// App picks the calls of the API keys labelled with that application. It
	// cannot go with AppUnnamed.
	App string
	// AppUnnamed picks the calls of the API keys with no application name
	// (the application dimension's 0). It cannot go with App.
	AppUnnamed bool
}

// PivotQuery is what the caller asks of a pivot. Zero values take the
// defaults: dim model, the rows with usage now, total_tokens descending, page 1
// of 20.
type PivotQuery struct {
	Dim       string
	Filter    PivotFilter
	Presence  string
	Q         string
	SortBy    string
	SortOrder string
	Page      int
	PageSize  int
}

// PivotWindow is the calendar window of a pivot and the one it is compared
// with, before the in-progress cut: the calendar period before it, or for a
// custom window the stretch of the same length right before it. The read itself
// takes a BusinessWindow, which adds EffectiveEnd, PrevEffectiveEnd, IsPartial
// and ElapsedDays.
type PivotWindow struct {
	Period    string    `json:"period"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	PrevStart time.Time `json:"prev_start"`
	PrevEnd   time.Time `json:"prev_end"`
}

// PeriodWindow is the calendar day, week (from Monday) or month of loc that
// holds anchor, and the one before it.
func PeriodWindow(period string, anchor time.Time, loc *time.Location) (PivotWindow, error) {
	a := anchor.In(loc)
	day := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc)
	w := PivotWindow{Period: period}
	switch period {
	case PivotPeriodDay:
		w.Start, w.End, w.PrevStart = day, day.AddDate(0, 0, 1), day.AddDate(0, 0, -1)
	case PivotPeriodWeek:
		back := (int(day.Weekday()) + 6) % 7 // days since Monday
		w.Start = day.AddDate(0, 0, -back)
		w.End, w.PrevStart = w.Start.AddDate(0, 0, 7), w.Start.AddDate(0, 0, -7)
	case PivotPeriodMonth:
		w.Start = time.Date(a.Year(), a.Month(), 1, 0, 0, 0, 0, loc)
		w.End, w.PrevStart = w.Start.AddDate(0, 1, 0), w.Start.AddDate(0, -1, 0)
	default:
		return w, ErrInvalidPivot
	}
	w.PrevEnd = w.Start
	return w, nil
}

// CustomWindow is [start, end) compared with the stretch of the same length
// right before it.
func CustomWindow(start, end time.Time) (PivotWindow, error) {
	if err := checkRange(start, end); err != nil {
		return PivotWindow{}, err
	}
	return PivotWindow{Period: PivotPeriodCustom, Start: start, End: end, PrevStart: start.Add(-end.Sub(start)), PrevEnd: start}, nil
}

// PivotPrev is a row's usage in the previous window. Rank is its place there
// under the same sort, among the rows with usage there; null without usage.
type PivotPrev struct {
	Rank        *int64  `json:"rank"`
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
}

// PivotItem is one row of a pivot. Key identifies the row for a drill-down:
// the model or application name, or the key, user, team or group id (0: no
// team, no group; the application dimension's 0: unnamed). Name and Detail are
// what the cell shows:
//
//	model    name = the model
//	team     name = team name, detail = team code
//	app      name = the application name
//	user     name = display name (else email), detail = email
//	api_key  name = the key's name, detail = its masked value; owner fields
//	group    name = the group name
type PivotItem struct {
	Rank    int64  `json:"rank"`
	Key     string `json:"key"`
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Detail  string `json:"detail"`
	Deleted bool   `json:"deleted"`

	OwnerUserID int64  `json:"owner_user_id,omitempty"`
	OwnerEmail  string `json:"owner_email,omitempty"`
	TeamID      int64  `json:"team_id,omitempty"`
	TeamName    string `json:"team_name,omitempty"`
	// MemberID is the GateX member id of the row's user (the key's owner in the
	// key dimension): the team call list's `member`.
	MemberID int64 `json:"member_id,omitempty"`
	// AppName is the key's application name (the key dimension's own extra).
	AppName string `json:"app_name,omitempty"`

	Metrics
	// TotalInputTokens is the default "input" column: the uncached input, the
	// cache creation and the cache read tokens, as the dashboard's ranking.
	TotalInputTokens int64   `json:"total_input_tokens"`
	Cost             float64 `json:"cost"`
	// TokenShare, RequestShare and CostShare are the row's part of the window's
	// totals (0..1); 0 when the total is 0.
	TokenShare   float64 `json:"token_share"`
	RequestShare float64 `json:"request_share"`
	CostShare    float64 `json:"cost_share"`
	// The non-additive ratios; null when the denominator is 0.
	ContextReuseRate     *float64 `json:"context_reuse_rate"`
	AvgTokensPerRequest  *float64 `json:"avg_tokens_per_request"`
	CostPerMillionTokens *float64 `json:"cost_per_million_tokens"`
	// DeltaRequests, DeltaTokens and DeltaCost are now minus before.
	DeltaRequests int64   `json:"delta_requests"`
	DeltaTokens   int64   `json:"delta_tokens"`
	DeltaCost     float64 `json:"delta_cost"`
	// TokenContribution and CostContribution are the row's part of the slice's
	// change ((now - before) / (the slice's now - the slice's before)); null
	// when the slice did not change. Positive pulls the total up, negative
	// pushes against it.
	TokenContribution *float64 `json:"token_contribution"`
	CostContribution  *float64 `json:"cost_contribution"`
	// Dropped is set on a row that had usage in the previous window and none
	// now: its rank is 0 and its current metrics are 0.
	Dropped bool      `json:"dropped"`
	Prev    PivotPrev `json:"prev"`
}

// Pivot is the answer of PlatformPivot and TeamPivot.
type Pivot struct {
	Dim       string         `json:"dim"`
	Window    BusinessWindow `json:"window"`
	Items     []PivotItem    `json:"items"`
	Total     int64          `json:"total"`
	Page      int            `json:"page"`
	PageSize  int            `json:"page_size"`
	SortBy    string         `json:"sort_by"`
	SortOrder string         `json:"sort_order"`
	// Totals sum every row of the slice matching the filter, PrevTotals those of
	// the previous window; neither is narrowed by Presence or Q, so a row's
	// share stays anchored to the slice while the table is searched.
	Totals     RankingTotals `json:"totals"`
	PrevTotals RankingTotals `json:"prev_totals"`
	// DroppedCount and DroppedPrevTotals are the rows that had usage in the
	// previous window and none now, whatever Presence shows.
	DroppedCount      int64         `json:"dropped_count"`
	DroppedPrevTotals RankingTotals `json:"dropped_prev_totals"`
	// FilterLabels are the display labels of the numeric filters in force, as
	// the server has them now: never another team's.
	FilterLabels map[string]string `json:"filter_labels"`
}

// pivotSumNames are the summed columns of a window, in the order every
// aggregate and every row read selects them.
var pivotSumNames = []string{"requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost"}

// pivotKeyExpr: the grouping columns (kid, kname) of each dimension over the
// usage rows ul, the member row gm of their user and the application row ka of
// their key. The application's blank names are one bucket, so a name of only
// spaces never becomes a dimension of its own.
var pivotKeyExpr = map[string]string{
	PivotDimModel: `0::bigint, ul.model`,
	PivotDimTeam:  `COALESCE(gm.team_id, 0), ''::text`,
	PivotDimApp:   `0::bigint, COALESCE(NULLIF(btrim(ka.app_name), ''), '')`,
	PivotDimUser:  `ul.user_id, ''::text`,
	PivotDimKey:   `COALESCE(ul.api_key_id, 0), ''::text`,
	PivotDimGroup: `COALESCE(ul.group_id, 0), ''::text`,
}

// pivotSortCols: the SQL expression of each sortable metric over the window's
// joined row, %[1]s standing for its alias. A ratio is a numeric so the
// comparison is exact; NULLIF makes a 0 denominator null, and every order puts
// nulls last in both directions.
var pivotSortCols = map[string]string{
	"requests":                `%[1]s.cur_requests`,
	"input_tokens":            `%[1]s.cur_input_tokens`,
	"output_tokens":           `%[1]s.cur_output_tokens`,
	"cache_creation_tokens":   `%[1]s.cur_cache_creation_tokens`,
	"cache_read_tokens":       `%[1]s.cur_cache_read_tokens`,
	"total_tokens":            `%[1]s.cur_total_tokens`,
	"total_input_tokens":      `(%[1]s.cur_input_tokens + %[1]s.cur_cache_creation_tokens + %[1]s.cur_cache_read_tokens)`,
	"cost":                    `%[1]s.cur_cost`,
	"delta_requests":          `(%[1]s.cur_requests - %[1]s.prev_requests)`,
	"delta_tokens":            `(%[1]s.cur_total_tokens - %[1]s.prev_total_tokens)`,
	"delta_cost":              `(%[1]s.cur_cost - %[1]s.prev_cost)`,
	"context_reuse_rate":      `(%[1]s.cur_cache_read_tokens::numeric / NULLIF(%[1]s.cur_input_tokens + %[1]s.cur_cache_creation_tokens + %[1]s.cur_cache_read_tokens, 0))`,
	"avg_tokens_per_request":  `(%[1]s.cur_total_tokens::numeric / NULLIF(%[1]s.cur_requests, 0))`,
	"cost_per_million_tokens": `(%[1]s.cur_cost * 1000000 / NULLIF(%[1]s.cur_total_tokens, 0))`,
}

// pivotLabels: the display columns of a dimension over the joined row, aliased
// lid..lmatch, and the joins they need. lmatch is the text the keyword searches:
// the label plus what identifies the row in the call lists (a team's code, a
// user's e-mail, a key's application and owner), as the row's own record has it.
var pivotLabels = map[string]struct{ cols, joins string }{
	PivotDimModel: {
		cols: `0::bigint AS lid, COALESCE(p.kname, '') AS lname, ''::text AS ldetail, false AS ldeleted,
       0::bigint AS lowner_user_id, ''::text AS lowner_email, 0::bigint AS lteam_id, ''::text AS lteam_name,
       0::bigint AS lmember_id, ''::text AS lapp_name, COALESCE(p.kname, '') AS lmatch`,
	},
	PivotDimTeam: {
		cols: `COALESCE(p.kid, 0) AS lid, COALESCE(tt.name, '') AS lname, COALESCE(tt.code, '') AS ldetail,
       COALESCE(tt.deleted_at IS NOT NULL, false) AS ldeleted, 0::bigint AS lowner_user_id, ''::text AS lowner_email,
       0::bigint AS lteam_id, ''::text AS lteam_name, 0::bigint AS lmember_id, ''::text AS lapp_name,
       COALESCE(tt.name, '') || ' ' || COALESCE(tt.code, '') AS lmatch`,
		joins: `LEFT JOIN gatex_teams tt ON tt.id = p.kid`,
	},
	PivotDimApp: {
		cols: `0::bigint AS lid, COALESCE(p.kname, '') AS lname, ''::text AS ldetail, false AS ldeleted,
       0::bigint AS lowner_user_id, ''::text AS lowner_email, 0::bigint AS lteam_id, ''::text AS lteam_name,
       0::bigint AS lmember_id, ''::text AS lapp_name, COALESCE(p.kname, '') AS lmatch`,
	},
	PivotDimKey: {
		cols: `COALESCE(p.kid, 0) AS lid, COALESCE(k.name, '') AS lname,
       CASE WHEN k.deleted_at IS NULL THEN COALESCE(` + store.MaskedKeyExpr + `, '') ELSE '' END AS ldetail,
       COALESCE(k.deleted_at IS NOT NULL, false) AS ldeleted, COALESCE(k.user_id, 0) AS lowner_user_id,
       COALESCE(ku.email, kus.email, '') AS lowner_email, COALESCE(km.team_id, 0) AS lteam_id,
       COALESCE(kt.name, '') AS lteam_name, COALESCE(km.id, 0) AS lmember_id,
       COALESCE(kap.app_name, '') AS lapp_name,
       COALESCE(k.name, '') || ' ' || COALESCE(kap.app_name, '') || ' ' || COALESCE(ku.email, kus.email, '') AS lmatch`,
		joins: `
LEFT JOIN api_keys k ON k.id = p.kid
LEFT JOIN gatex_gateway_users kus ON kus.id = k.user_id
LEFT JOIN gatex_members km ON km.native_user_id = k.user_id
LEFT JOIN gatex_users ku ON ku.id = km.gatex_user_id
LEFT JOIN gatex_teams kt ON kt.id = km.team_id
LEFT JOIN gatex_api_key_apps kap ON kap.api_key_id = k.id`,
	},
	PivotDimUser: {
		cols: `COALESCE(p.kid, 0) AS lid,
       COALESCE(NULLIF(uu.display_name, ''), NULLIF(uu.email, ''), NULLIF(us.username, ''), us.email, '') AS lname,
       COALESCE(uu.email, us.email, '') AS ldetail,
       COALESCE(um.deleted_at IS NOT NULL OR us.deleted_at IS NOT NULL, false) AS ldeleted,
       0::bigint AS lowner_user_id, ''::text AS lowner_email, COALESCE(um.team_id, 0) AS lteam_id,
       COALESCE(ut.name, '') AS lteam_name, COALESCE(um.id, 0) AS lmember_id, ''::text AS lapp_name,
       COALESCE(uu.display_name, '') || ' ' || COALESCE(uu.email, '') || ' ' ||
       COALESCE(us.username, '') || ' ' || COALESCE(us.email, '') AS lmatch`,
		joins: `
LEFT JOIN gatex_gateway_users us ON us.id = p.kid
LEFT JOIN gatex_members um ON um.native_user_id = p.kid
LEFT JOIN gatex_users uu ON uu.id = um.gatex_user_id
LEFT JOIN gatex_teams ut ON ut.id = um.team_id`,
	},
	PivotDimGroup: {
		cols: `COALESCE(p.kid, 0) AS lid, COALESCE(g.name, '') AS lname, ''::text AS ldetail,
       COALESCE(g.deleted_at IS NOT NULL, false) AS ldeleted, 0::bigint AS lowner_user_id, ''::text AS lowner_email,
       0::bigint AS lteam_id, ''::text AS lteam_name, 0::bigint AS lmember_id, ''::text AS lapp_name,
       COALESCE(g.name, '') AS lmatch`,
		joins: `LEFT JOIN groups g ON g.id = p.kid`,
	},
}

// Normalize fills the defaults in and checks every field (ErrInvalidPivot).
// Normalizing twice changes nothing.
func (q *PivotQuery) Normalize() error { return q.normalize() }

func (q *PivotQuery) normalize() error {
	if q.Dim == "" {
		q.Dim = PivotDimModel
	}
	if q.SortBy == "" {
		q.SortBy = DefaultPivotSortBy
	}
	if q.Presence == "" {
		q.Presence = PivotPresenceActive
	}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.PageSize == 0 {
		q.PageSize = DefaultPivotPageSize
	}
	f := &q.Filter
	f.Model = strings.TrimSpace(f.Model)
	f.App = strings.TrimSpace(f.App)
	q.Q = strings.TrimSpace(q.Q)
	q.SortOrder = strings.ToLower(strings.TrimSpace(q.SortOrder))
	if q.SortOrder == "" {
		q.SortOrder = "desc"
	}
	// A keyword the table can match: no NUL byte (PostgreSQL refuses one in a
	// text value) and no broken UTF-8, which would make lower() disagree with
	// the in-memory match. The bounds are in characters, not bytes: a search
	// term is a name, and names are not ASCII.
	if utf8.RuneCountInString(q.Q) > MaxPivotKeyword || !utf8.ValidString(q.Q) || strings.ContainsRune(q.Q, 0) {
		return ErrInvalidPivot
	}
	if utf8.RuneCountInString(f.App) > MaxPivotAppNameLen {
		return ErrInvalidPivot
	}
	_, dimOK := pivotKeyExpr[q.Dim]
	_, sortOK := pivotSortCols[q.SortBy]
	switch {
	case !dimOK, !sortOK,
		q.SortOrder != "asc" && q.SortOrder != "desc",
		q.Presence != PivotPresenceActive && q.Presence != PivotPresenceAll && q.Presence != PivotPresenceDropped,
		q.Page < 1, q.PageSize < 1, q.PageSize > MaxRankPageSize,
		f.Unassigned && f.TeamID > 0,
		f.NoGroup && f.GroupID > 0,
		f.AppUnnamed && f.App != "":
		return ErrInvalidPivot
	}
	return nil
}

// orderOf is the ORDER BY of a sort key over alias: nulls last in both
// directions and with the same tiebreak everywhere, so two rows never swap
// places between the store's order and the in-memory one.
func orderOf(sortBy, dir, alias string) string {
	return fmt.Sprintf(pivotSortCols[sortBy], alias) + " " + strings.ToUpper(dir) + ` NULLS LAST,
    ` + alias + `.cur_total_tokens DESC, ` + alias + `.cur_requests DESC, ` + alias + `.kid ASC, ` + alias + `.kname ASC`
}

// prevOrderOf is the same order over the previous window's figures: the only
// ones a dropped row has.
func prevOrderOf(sortBy, dir, alias string) string {
	col := alias + `.prev_total_tokens`
	switch sortBy {
	case "requests", "delta_requests":
		col = alias + `.prev_requests`
	case "cost", "delta_cost":
		col = alias + `.prev_cost`
	}
	return col + " " + strings.ToUpper(dir) + ` NULLS LAST,
    ` + alias + `.prev_total_tokens DESC, ` + alias + `.prev_requests DESC, ` + alias + `.kid ASC, ` + alias + `.kname ASC`
}

// pivotScope is the predicate over the usage rows ul that a pivot covers ("" for
// every row); it binds its values through param.
type pivotScope func(param func(any) string) string

// pivotPlan is what one pivot statement needs besides the window and the query:
// the FROM of the aggregation and its filter.
type pivotPlan struct {
	from   string
	filter string
}

// planPivot resolves the FROM and the filter of the aggregation: the joins the
// dimension and the filters need, and one predicate per filter in force. Its
// values are appended to a, which already holds the window's four.
func planPivot(scope pivotScope, q PivotQuery, a *sqlArgs) pivotPlan {
	param := a.param
	f := q.Filter
	var conds []string
	// The member row is only joined when the answer reads a team out of it. A
	// team pivot's scope is a member-id array (ul.user_id = ANY(...)) resolved
	// before the statement, so it never needs the join for the scope alone.
	needMember := q.Dim == PivotDimTeam
	needApp := q.Dim == PivotDimApp
	add := func(expr string, v any) { conds = append(conds, expr+" = "+param(v)) }
	if f.Model != "" {
		add("ul.model", f.Model)
	}
	if f.APIKeyID > 0 {
		add("ul.api_key_id", f.APIKeyID)
	}
	if f.UserID > 0 {
		add("ul.user_id", f.UserID)
	}
	if f.GroupID > 0 {
		add("ul.group_id", f.GroupID)
	}
	if f.NoGroup {
		conds = append(conds, "COALESCE(ul.group_id, 0) = 0")
	}
	if f.TeamID > 0 {
		add("gm.team_id", f.TeamID)
		needMember = true
	}
	if f.Unassigned {
		conds = append(conds, "gm.id IS NULL")
		needMember = true
	}
	if f.App != "" {
		add("NULLIF(btrim(ka.app_name), '')", f.App)
		needApp = true
	}
	if f.AppUnnamed {
		conds = append(conds, "NULLIF(btrim(ka.app_name), '') IS NULL")
		needApp = true
	}
	if scope != nil {
		if s := scope(param); s != "" {
			conds = append(conds, s)
		}
	}
	from := `usage_logs ul`
	if needMember {
		from += ` LEFT JOIN gatex_members gm ON gm.native_user_id = ul.user_id`
	}
	if needApp {
		from += ` LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = ul.api_key_id`
	}
	filter := ""
	if len(conds) > 0 {
		filter = "\n  AND " + strings.Join(conds, "\n  AND ")
	}
	return pivotPlan{from: from, filter: filter}
}

// pivotRange is the one predicate both windows are read through: a single range
// when the previous window ends where the current one begins (a completed
// period), and two narrow ranges with the gap between them left out when the
// current window is still running.
func pivotRange(w BusinessWindow) string {
	if !w.prevEffectiveEnd().Before(w.Start) {
		return `ul.created_at >= $3 AND ul.created_at < $2`
	}
	return `((ul.created_at >= $3 AND ul.created_at < $4) OR (ul.created_at >= $1 AND ul.created_at < $2))`
}

// pivotAggCols sums both windows in one pass: the same rows are aggregated once
// and the FILTER splits each figure between the two windows, so the scan reads
// the usage rows a single time (no COUNT(DISTINCT), which a small work_mem would
// spill to disk).
func pivotAggCols() string {
	parts := make([]string, 0, 2*len(pivotSumNames))
	sum := func(prefix, cond string) {
		parts = append(parts,
			"COUNT(*) FILTER (WHERE "+cond+") AS "+prefix+"requests",
			"COALESCE(SUM(ul.input_tokens) FILTER (WHERE "+cond+"), 0) AS "+prefix+"input_tokens",
			"COALESCE(SUM(ul.output_tokens) FILTER (WHERE "+cond+"), 0) AS "+prefix+"output_tokens",
			"COALESCE(SUM(ul.cache_creation_tokens) FILTER (WHERE "+cond+"), 0) AS "+prefix+"cache_creation_tokens",
			"COALESCE(SUM(ul.cache_read_tokens) FILTER (WHERE "+cond+"), 0) AS "+prefix+"cache_read_tokens",
			"COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens) FILTER (WHERE "+cond+"), 0) AS "+prefix+"total_tokens",
			"COALESCE(SUM(ul.actual_cost) FILTER (WHERE "+cond+" AND ul.actual_cost > 0), 0) AS "+prefix+"cost",
		)
	}
	sum("cur_", "ul.created_at >= $1 AND ul.created_at < $2")
	sum("prev_", "ul.created_at >= $3 AND ul.created_at < $4")
	return strings.Join(parts, ",\n    ")
}

// pivotAggNames are the columns of the aggregate CTE, in order.
var pivotAggNames = func() []string {
	out := make([]string, 0, 2*len(pivotSumNames))
	for _, prefix := range []string{"cur_", "prev_"} {
		for _, c := range pivotSumNames {
			out = append(out, prefix+c)
		}
	}
	return out
}()

// pivotSelectSums reads a slice aggregate named by pivotCTEs.
func pivotSelectSums(alias string) string {
	parts := make([]string, 0, len(pivotSumNames))
	for _, c := range pivotSumNames {
		parts = append(parts, alias+"."+c)
	}
	return strings.Join(parts, ", ")
}

// pivotCTEs is the common part of both statements: one conditional aggregation
// over both windows, and the three slice aggregates derived from it.
func pivotCTEs(plan pivotPlan, q PivotQuery, rng string) string {
	sums := func(prefix string) string {
		parts := make([]string, 0, len(pivotSumNames))
		for _, c := range pivotSumNames {
			parts = append(parts, "COALESCE(SUM("+prefix+c+"), 0)")
		}
		return strings.Join(parts, ", ")
	}
	sumCols := strings.Join(pivotSumNames, ", ")
	return `WITH agg(kid, kname, ` + strings.Join(pivotAggNames, ", ") + `) AS (
  SELECT ` + pivotKeyExpr[q.Dim] + `,
    ` + pivotAggCols() + `
  FROM ` + plan.from + `
  WHERE ` + rng + plan.filter + `
  GROUP BY 1, 2
), tot(` + sumCols + `) AS (
  SELECT ` + sums("cur_") + ` FROM agg
), ptot(` + sumCols + `) AS (
  SELECT ` + sums("prev_") + ` FROM agg
), drp(n, ` + sumCols + `) AS (
  SELECT COUNT(*), ` + sums("prev_") + ` FROM agg
  WHERE cur_requests = 0 AND prev_requests > 0
)`
}

// pivotSummaryCols is the head of every pivot row: the three slice aggregates
// and the number of rows the presence and the keyword leave.
func pivotSummaryCols(total string) string {
	return pivotSelectSums("tot") + `,
       ` + pivotSelectSums("ptot") + `,
       drp.n, ` + pivotSelectSums("drp") + `,
       ` + total
}

// pivotRowCols is the rest of a pivot row: the aggregated row itself, coalesced
// so a statement that matched nothing still yields one row carrying the summary,
// and every column in the order scanPivotRow reads it. has_cur stays nullable:
// the statement's LEFT JOIN LATERAL yields one row with no joined row at all
// when it matched none, and that is how the reader tells "the slice is empty"
// from "this row is dropped".
func pivotRowCols(alias, rank, prevRank string) string {
	parts := []string{alias + `.cur_requests > 0`, `COALESCE(` + alias + `.prev_requests > 0, FALSE)`}
	for _, c := range pivotSumNames {
		parts = append(parts, "COALESCE("+alias+".cur_"+c+", 0)")
	}
	parts = append(parts, "COALESCE("+alias+".prev_requests, 0)", "COALESCE("+alias+".prev_total_tokens, 0)", "COALESCE("+alias+".prev_cost, 0)")
	parts = append(parts,
		"COALESCE("+alias+".lid, 0)", "COALESCE("+alias+".lname, '')", "COALESCE("+alias+".ldetail, '')",
		"COALESCE("+alias+".ldeleted, FALSE)", "COALESCE("+alias+".lowner_user_id, 0)", "COALESCE("+alias+".lowner_email, '')",
		"COALESCE("+alias+".lteam_id, 0)", "COALESCE("+alias+".lteam_name, '')", "COALESCE("+alias+".lmember_id, 0)",
		"COALESCE("+alias+".lapp_name, '')",
	)
	parts = append(parts, rank, prevRank)
	return strings.Join(parts, ",\n       ")
}

// pivotSnapshotSQL is the statement of a cached snapshot: the whole slice (up to
// limit rows) in no particular order, with the three aggregates; the caller
// orders, filters and pages it. Every value is a parameter and the only spliced
// text is picked from fixed lists.
func pivotSnapshotSQL(scope pivotScope, q PivotQuery, w BusinessWindow, limit int) (string, []any) {
	args := &sqlArgs{args: []any{w.Start, w.effectiveEnd(), w.PrevStart, w.prevEffectiveEnd()}}
	plan := planPivot(scope, q, args)
	lb := pivotLabels[q.Dim]
	lim := args.param(limit)
	return pivotCTEs(plan, q, pivotRange(w)) + `
SELECT ` + pivotSummaryCols(`0::bigint`) + `,
       ` + pivotRowCols("r", `0::bigint`, `0::bigint`) + `
FROM tot CROSS JOIN ptot CROSS JOIN drp
LEFT JOIN LATERAL (
  SELECT p.*, ` + lb.cols + `
  FROM agg p ` + strings.TrimSpace(lb.joins) + `
  LIMIT ` + lim + `
) r ON TRUE`, args.args
}

// pivotPageSQL is the statement of one page ordered and filtered by the store:
// the presence and the keyword apply here, the slice aggregates do not.
func pivotPageSQL(scope pivotScope, q PivotQuery, w BusinessWindow) (string, []any) {
	args := &sqlArgs{args: []any{w.Start, w.effectiveEnd(), w.PrevStart, w.prevEffectiveEnd()}}
	plan := planPivot(scope, q, args)
	lb := pivotLabels[q.Dim]
	param := args.param
	presence := `TRUE`
	switch q.Presence {
	case PivotPresenceActive:
		presence = `has_cur`
	case PivotPresenceDropped:
		presence = `NOT has_cur`
	}
	keyword := `TRUE`
	if q.Q != "" {
		k := param(strings.ToLower(q.Q))
		keyword = `strpos(lower(lmatch), ` + k + `) > 0`
	}
	limit := param(q.PageSize)
	offset := param((q.Page - 1) * q.PageSize)
	return pivotCTEs(plan, q, pivotRange(w)) + `, ranked AS (
  SELECT p.*, ` + lb.cols + `,
         p.cur_requests > 0 AS has_cur, p.prev_requests > 0 AS has_prev,
         CASE WHEN p.cur_requests > 0 THEN row_number() OVER (PARTITION BY (p.cur_requests > 0) ORDER BY ` + orderOf(q.SortBy, q.SortOrder, "p") + `) END AS rnk,
         CASE WHEN p.prev_requests > 0 THEN row_number() OVER (PARTITION BY (p.prev_requests > 0) ORDER BY ` + prevOrderOf(q.SortBy, q.SortOrder, "p") + `) END AS prnk
  FROM agg p ` + strings.TrimSpace(lb.joins) + `
), vis(n) AS (
  SELECT COUNT(*) FROM ranked WHERE ` + presence + ` AND ` + keyword + `
)
SELECT ` + pivotSummaryCols(`vis.n`) + `,
       ` + pivotRowCols("r", `COALESCE(r.rnk, 0)`, `COALESCE(r.prnk, 0)`) + `
FROM tot CROSS JOIN ptot CROSS JOIN drp CROSS JOIN vis
LEFT JOIN LATERAL (
  SELECT * FROM ranked WHERE ` + presence + ` AND ` + keyword + `
  ORDER BY ` + orderOf(q.SortBy, q.SortOrder, "ranked") + `
  LIMIT ` + limit + ` OFFSET ` + offset + `
) r ON TRUE
ORDER BY ` + orderOf(q.SortBy, q.SortOrder, "r"), args.args
}

// PlatformPivot pivots every usage row of the window (and the previous one)
// matching q.Filter.
func (s *Service) PlatformPivot(ctx context.Context, w BusinessWindow, q PivotQuery) (*Pivot, error) {
	if err := q.normalize(); err != nil {
		return nil, err
	}
	snap, err := s.PlatformPivotSnapshot(ctx, w, q)
	if err != nil {
		return nil, err
	}
	return ShapePivot(w, snap, q), nil
}

// PivotSnapshot is one slice read: the aggregates of both windows (and of the
// rows that dropped) and the rows they were aggregated with, before any
// ordering, keyword or presence is applied. It is what the 30 s cache holds, so
// re-sorting, re-paging, searching and switching presence cost no SQL.
//
// A slice too wide to hold in memory — and an export page — comes back already
// ordered, filtered and paged (Paged), so it can only be shaped for the request
// that read it.
type PivotSnapshot struct {
	Totals            RankingTotals
	PrevTotals        RankingTotals
	DroppedCount      int64
	DroppedPrevTotals RankingTotals
	FilterLabels      map[string]string

	rows  []pivotRow
	paged bool
	total int64
}

// Paged reports whether the snapshot already is one shaped page.
func (s *PivotSnapshot) Paged() bool { return s != nil && s.paged }

// PlatformPivotSnapshot reads the slice of a platform pivot.
func (s *Service) PlatformPivotSnapshot(ctx context.Context, w BusinessWindow, q PivotQuery) (*PivotSnapshot, error) {
	return s.pivotSnapshot(ctx, nil, "", true, nil, w, q)
}

// CheckPivotScope verifies that teamID exists and lies inside the actor's scope
// path (domain.ErrNotFound otherwise). Handlers call this before looking up the
// shared dashboard cache, so a warm entry is never read on behalf of a caller
// who could not have loaded it.
func (s *Service) CheckPivotScope(ctx context.Context, actorScopePath string, teamID int64) error {
	team, err := s.st.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return err
	}
	if !domain.InScope(actorScopePath, team.Path) {
		return domain.ErrNotFound
	}
	return nil
}

// TeamPivot pivots the usage rows of the members of teamID (or of its subtree
// when subtree), like the business board's team reads: the member native user
// ids are resolved once and the usage rows are filtered by them, so
// idx_usage_logs_user_created is used instead of a subquery, and upstream
// admins' rows are kept only for the platform. The team must lie inside
// actorScopePath, otherwise domain.ErrNotFound.
func (s *Service) TeamPivot(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, w BusinessWindow, q PivotQuery) (*Pivot, error) {
	if err := q.normalize(); err != nil {
		return nil, err
	}
	snap, err := s.TeamPivotSnapshot(ctx, actorScopePath, platform, teamID, subtree, w, q)
	if err != nil {
		return nil, err
	}
	return ShapePivot(w, snap, q), nil
}

// TeamPivotSnapshot reads the slice of a team pivot.
func (s *Service) TeamPivotSnapshot(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, w BusinessWindow, q PivotQuery) (*PivotSnapshot, error) {
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, subtree)
	if err != nil {
		return nil, err
	}
	scope := func(param func(any) string) string {
		if len(ids) == 0 {
			// A team without members has no usage to pivot: an empty answer,
			// without scanning usage_logs.
			return `FALSE`
		}
		return `ul.user_id = ANY(` + param(pq.Array(ids)) + `::bigint[])`
	}
	return s.pivotSnapshot(ctx, scope, actorScopePath, platform, ids, w, q)
}

// pivotSnapshot reads the slice of a pivot, choosing between the in-memory
// snapshot of the whole slice and a store-ordered page.
func (s *Service) pivotSnapshot(ctx context.Context, scope pivotScope, actorScopePath string, platform bool, memberIDs []int64, w BusinessWindow, q PivotQuery) (*PivotSnapshot, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	if err := q.normalize(); err != nil {
		return nil, err
	}
	out := &PivotSnapshot{FilterLabels: map[string]string{}, rows: []pivotRow{}}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		labels, err := pivotFilterLabels(ctx, tx, q.Filter, actorScopePath, platform, memberIDs)
		if err != nil {
			return err
		}
		out.FilterLabels = labels
		// A table page is served from a snapshot of the whole slice when it is
		// small enough to hold; an export (a page above the table's) and a wider
		// slice are ordered, filtered and paged by the store.
		if q.PageSize <= MaxRankViewPageSize {
			query, args := pivotSnapshotSQL(scope, q, w, MaxPivotSliceRows+1)
			rows, err := readPivotRows(ctx, tx, query, args...)
			if err != nil {
				return err
			}
			if len(rows.items) <= MaxPivotSliceRows {
				out.Totals, out.PrevTotals = rows.totals, rows.prevTotals
				out.DroppedCount, out.DroppedPrevTotals = rows.droppedCount, rows.droppedTotals
				out.rows = rows.items
				return nil
			}
		}
		query, args := pivotPageSQL(scope, q, w)
		rows, err := readPivotRows(ctx, tx, query, args...)
		if err != nil {
			return err
		}
		out.Totals, out.PrevTotals = rows.totals, rows.prevTotals
		out.DroppedCount, out.DroppedPrevTotals = rows.droppedCount, rows.droppedTotals
		out.rows, out.total, out.paged = rows.items, rows.total, true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: pivot: %w", err)
	}
	return out, nil
}

// ShapePivot turns a slice read into the answer of one request: the ordering,
// the keyword, the presence and the page. It reads the snapshot without
// changing it, so one cached slice can answer many requests. q must be
// normalized (PivotQuery.Normalize).
func ShapePivot(w BusinessWindow, snap *PivotSnapshot, q PivotQuery) *Pivot {
	res := &Pivot{
		Dim: q.Dim, Window: w, Items: []PivotItem{}, Page: q.Page, PageSize: q.PageSize,
		SortBy: q.SortBy, SortOrder: q.SortOrder,
		Totals: snap.Totals, PrevTotals: snap.PrevTotals,
		DroppedCount: snap.DroppedCount, DroppedPrevTotals: snap.DroppedPrevTotals,
		FilterLabels: snap.FilterLabels,
	}
	if snap.paged {
		shapeStoredPage(res, snap, q)
		return res
	}
	shapeSnapshot(res, snap, q)
	return res
}
