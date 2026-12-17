package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// Usage pivot (docs/gatex/design/usage-pivot.md): the usage_logs rows of a
// window grouped by one dimension (model, API key, user or team) and narrowed
// by any combination of the others, each row with its place in the previous
// window of the same kind. A drill-down is the same read with the clicked row
// moved into the filter and another dimension picked.
//
// Unlike the ranking it starts from usage_logs: only rows with usage in the
// window are listed. The team of a usage row is its user's CURRENT member row
// (gatex_members.native_user_id is unique): usage_logs keeps no team, so the
// usage of someone who moved teams counts for their new team. A user without
// a member row is in team 0 (unassigned).

// Pivot dimensions.
const (
	PivotDimModel = "model"
	PivotDimKey   = "api_key"
	PivotDimUser  = "user"
	PivotDimTeam  = "team"
)

// Pivot periods: a calendar day, week (Monday first) or month in the
// caller's zone, or a custom [start, end).
const (
	PivotPeriodDay    = "day"
	PivotPeriodWeek   = "week"
	PivotPeriodMonth  = "month"
	PivotPeriodCustom = "custom"
)

// Pivot defaults and bounds: the page the table shows is at most
// MaxRankViewPageSize rows, an export at most MaxRankPageSize (one page).
const (
	DefaultPivotSortBy   = "total_tokens"
	DefaultPivotPageSize = 20
)

// ErrInvalidPivot: dim, sort_by, sort_order, page, page_size or period is
// outside its accepted values.
var ErrInvalidPivot = errors.New("gatex usage: invalid pivot query")

// PivotFilter narrows the usage rows; zero fields do not filter. Model is the
// raw usage_logs.model column, as every dashboard read; TeamID is the user's
// current team, exactly that team (a sub-team is a row of its own).
type PivotFilter struct {
	Model    string
	APIKeyID int64
	UserID   int64
	TeamID   int64
	// Unassigned picks the rows of users with no member row (team 0 of the
	// team dimension). It cannot go with TeamID.
	Unassigned bool
	GroupID    int64
}

// PivotQuery is what the caller asks of a pivot. Zero values take the
// defaults: dim model, total_tokens descending, page 1 of 20.
type PivotQuery struct {
	Dim       string
	Filter    PivotFilter
	SortBy    string
	SortOrder string
	Page      int
	PageSize  int
}

// PivotWindow is the window of a pivot and the one it is compared with: the
// calendar period before it, or for a custom window the stretch of the same
// length right before it.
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
// the model name, or the key, user or team id (0: no team). Name and Detail
// are what the cell shows:
//
//	model    name = the model
//	api_key  name = the key's name, detail = its masked value; owner fields
//	user     name = display name (else email), detail = email; team fields
//	team     name = team name, detail = team code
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

	Metrics
	Cost float64 `json:"cost"`
	// TokenShare and CostShare are the row's part of the window's totals
	// (0..1); 0 when the total is 0.
	TokenShare float64   `json:"token_share"`
	CostShare  float64   `json:"cost_share"`
	Prev       PivotPrev `json:"prev"`
}

// Pivot is the answer of PlatformPivot and TeamPivot.
type Pivot struct {
	Dim       string      `json:"dim"`
	Window    PivotWindow `json:"window"`
	Items     []PivotItem `json:"items"`
	Total     int64       `json:"total"`
	Page      int         `json:"page"`
	PageSize  int         `json:"page_size"`
	SortBy    string      `json:"sort_by"`
	SortOrder string      `json:"sort_order"`
	// Totals sum every row of the window that matches the filter, PrevTotals
	// those of the previous window.
	Totals     RankingTotals `json:"totals"`
	PrevTotals RankingTotals `json:"prev_totals"`
}

var pivotCols = map[string]string{
	"requests":              "requests",
	"input_tokens":          "input_tokens",
	"output_tokens":         "output_tokens",
	"cache_creation_tokens": "cache_creation_tokens",
	"cache_read_tokens":     "cache_read_tokens",
	"total_tokens":          "total_tokens",
	"cost":                  "cost",
}

// pivotKeyExpr: the grouping columns (kid, kname) of each dimension over the
// usage rows ul and the member row gm of their user.
var pivotKeyExpr = map[string]string{
	PivotDimModel: `0::bigint, ul.model`,
	PivotDimKey:   `COALESCE(ul.api_key_id, 0), ''::text`,
	PivotDimUser:  `ul.user_id, ''::text`,
	PivotDimTeam:  `COALESCE(gm.team_id, 0), ''::text`,
}

// Normalize fills the defaults in and checks every field (ErrInvalidPivot).
// Normalizing twice changes nothing.
func (q *PivotQuery) Normalize() error {
	_, err := q.normalize()
	return err
}

func (q *PivotQuery) normalize() (string, error) {
	if q.Dim == "" {
		q.Dim = PivotDimModel
	}
	if q.SortBy == "" {
		q.SortBy = DefaultPivotSortBy
	}
	if q.SortOrder == "" {
		q.SortOrder = "desc"
	}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.PageSize == 0 {
		q.PageSize = DefaultPivotPageSize
	}
	q.Filter.Model = strings.TrimSpace(q.Filter.Model)
	col, ok := pivotCols[q.SortBy]
	_, dimOK := pivotKeyExpr[q.Dim]
	switch {
	case !ok, !dimOK,
		q.SortOrder != "asc" && q.SortOrder != "desc",
		q.Page < 1, q.PageSize < 1, q.PageSize > MaxRankPageSize,
		q.Filter.Unassigned && q.Filter.TeamID > 0:
		return "", ErrInvalidPivot
	}
	return col + " " + strings.ToUpper(q.SortOrder) + ", total_tokens DESC, requests DESC, kid ASC, kname ASC", nil
}

// pivotScope is the predicate over the usage rows ul and their user's member
// row gm that a pivot covers ("" for every row); it binds its values through
// param.
type pivotScope func(param func(any) string) string

// pivotAgg sums the usage rows of one window, named for the pivot rows.
const pivotAgg = `COUNT(*) AS requests,
    COALESCE(SUM(ul.input_tokens), 0) AS input_tokens,
    COALESCE(SUM(ul.output_tokens), 0) AS output_tokens,
    COALESCE(SUM(ul.cache_creation_tokens), 0) AS cache_creation_tokens,
    COALESCE(SUM(ul.cache_read_tokens), 0) AS cache_read_tokens,
    COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) AS total_tokens,
    COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0) AS cost`

// pivotLabels: the label columns (id, name, detail, deleted, owner user id,
// owner email, team id, team name) of a page row p, and their joins.
var pivotLabels = map[string]struct{ cols, joins string }{
	PivotDimModel: {cols: `0::bigint, COALESCE(p.kname, ''), ''::text, false, 0::bigint, ''::text, 0::bigint, ''::text`},
	PivotDimKey: {
		cols: `COALESCE(p.kid, 0), COALESCE(k.name, ''),
       CASE WHEN k.deleted_at IS NULL THEN COALESCE(` + store.MaskedKeyExpr + `, '') ELSE '' END,
       COALESCE(k.deleted_at IS NOT NULL, false), COALESCE(k.user_id, 0), COALESCE(ku.email, kus.email, ''),
       COALESCE(km.team_id, 0), COALESCE(kt.name, '')`,
		joins: `
LEFT JOIN api_keys k ON k.id = p.kid
LEFT JOIN gatex_gateway_users kus ON kus.id = k.user_id
LEFT JOIN gatex_members km ON km.native_user_id = k.user_id
LEFT JOIN gatex_users ku ON ku.id = km.gatex_user_id
LEFT JOIN gatex_teams kt ON kt.id = km.team_id`,
	},
	PivotDimUser: {
		cols: `COALESCE(p.kid, 0), COALESCE(NULLIF(uu.display_name, ''), NULLIF(uu.email, ''), NULLIF(us.username, ''), us.email, ''),
       COALESCE(uu.email, us.email, ''), COALESCE(um.deleted_at IS NOT NULL OR us.deleted_at IS NOT NULL, false),
       0::bigint, ''::text, COALESCE(um.team_id, 0), COALESCE(ut.name, '')`,
		joins: `
LEFT JOIN gatex_gateway_users us ON us.id = p.kid
LEFT JOIN gatex_members um ON um.native_user_id = p.kid
LEFT JOIN gatex_users uu ON uu.id = um.gatex_user_id
LEFT JOIN gatex_teams ut ON ut.id = um.team_id`,
	},
	PivotDimTeam: {
		cols: `COALESCE(p.kid, 0), COALESCE(tt.name, ''), COALESCE(tt.code, ''), COALESCE(tt.deleted_at IS NOT NULL, false),
       0::bigint, ''::text, 0::bigint, ''::text`,
		joins: `
LEFT JOIN gatex_teams tt ON tt.id = p.kid`,
	},
}

// pivotSQL builds the pivot statement: $1 $2 the window, $3 $4 the previous
// one. Every value is a parameter; the only spliced text is picked from fixed
// lists (the dimension's columns, the ORDER BY) or is the scope predicate.
// The var indirection lets the equivalence test run the legacy two-window
// builder against the merged-window one.
var pivotSQL = pivotSQLMerged

// pivotRowCols are the aggregate columns of one window, shared by the cur and
// prev CTEs (and the raw CTE of the merged form).
const pivotRowCols = `kid, kname, requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, total_tokens, cost`

// pivotParts builds the shared pieces of a pivot statement: the args (the
// window bounds, then the filter values), the FROM clause (with the member
// join when the scope needs it) and the filter conditions. The merged builder
// passes withPrevEnd=false: its one scan does not need PrevEnd (it equals
// Start, which pivot()'s checkRange guarantees), so the statement only binds
// the three bounds it references.
func pivotParts(scope pivotScope, q PivotQuery, w PivotWindow, withPrevEnd bool) (from, filter string, a *sqlArgs) {
	args := []any{w.Start, w.End, w.PrevStart}
	if withPrevEnd {
		args = append(args, w.PrevEnd)
	}
	a = &sqlArgs{args: args}
	param := a.param
	var conds []string
	needMember := q.Dim == PivotDimTeam
	add := func(expr string, v any) { conds = append(conds, expr+" = "+param(v)) }
	f := q.Filter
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
	if f.TeamID > 0 {
		add("gm.team_id", f.TeamID)
		needMember = true
	}
	if f.Unassigned {
		conds = append(conds, "gm.id IS NULL")
		needMember = true
	}
	if scope != nil {
		if s := scope(param); s != "" {
			conds = append(conds, s)
			needMember = true
		}
	}
	from = `usage_logs ul`
	if needMember {
		from += ` LEFT JOIN gatex_members gm ON gm.native_user_id = ul.user_id`
	}
	if len(conds) > 0 {
		filter = " AND " + strings.Join(conds, " AND ")
	}
	return from, filter, a
}

// pivotFrame is the common tail of the two statement builders: the previous
// ranks, the totals, and the page of the current window's rows.
func pivotFrame(order string, lbCols, lbJoins, limit, offset string) string {
	return `, prevr AS (
  SELECT prev.*, row_number() OVER (ORDER BY ` + order + `) AS ord FROM prev
), tot AS (
  SELECT COUNT(*) AS n, COALESCE(SUM(requests), 0), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
         COALESCE(SUM(cache_creation_tokens), 0), COALESCE(SUM(cache_read_tokens), 0), COALESCE(SUM(total_tokens), 0),
         COALESCE(SUM(cost), 0)
  FROM cur
), ptot AS (
  SELECT COALESCE(SUM(requests), 0), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
         COALESCE(SUM(cache_creation_tokens), 0), COALESCE(SUM(cache_read_tokens), 0), COALESCE(SUM(total_tokens), 0),
         COALESCE(SUM(cost), 0)
  FROM prev
)
SELECT tot.*, ptot.*, p.kid IS NOT NULL, COALESCE(p.ord, 0), COALESCE(p.kid, 0), COALESCE(p.kname, ''),
       ` + lbCols + `,
       COALESCE(p.requests, 0), COALESCE(p.input_tokens, 0), COALESCE(p.output_tokens, 0),
       COALESCE(p.cache_creation_tokens, 0), COALESCE(p.cache_read_tokens, 0), COALESCE(p.total_tokens, 0),
       COALESCE(p.cost, 0), pr.ord, COALESCE(pr.requests, 0), COALESCE(pr.total_tokens, 0), COALESCE(pr.cost, 0)
FROM tot CROSS JOIN ptot
LEFT JOIN LATERAL (
  SELECT cur.*, row_number() OVER (ORDER BY ` + order + `) AS ord FROM cur ORDER BY ord LIMIT ` + limit + ` OFFSET ` + offset + `
) p ON true` + lbJoins + `
LEFT JOIN prevr pr ON pr.kid = p.kid AND pr.kname = p.kname
ORDER BY p.ord`
}

// pivotSQLLegacy scans the usage rows of the current window and of the previous
// one in two separate passes. Kept for the equivalence test that proves the
// merged-window form below answers the same Pivot.
func pivotSQLLegacy(scope pivotScope, q PivotQuery, order string, w PivotWindow) (string, []any) {
	from, filter, a := pivotParts(scope, q, w, true)
	param := a.param
	win := func(s, e string) string {
		return `SELECT ` + pivotKeyExpr[q.Dim] + `, ` + pivotAgg + `
  FROM ` + from + `
  WHERE ul.created_at >= ` + s + ` AND ul.created_at < ` + e + filter + `
  GROUP BY 1, 2`
	}
	lb := pivotLabels[q.Dim]
	limit := param(q.PageSize)
	offset := param((q.Page - 1) * q.PageSize)
	query := `WITH cur(` + pivotRowCols + `) AS (
  ` + win("$1", "$2") + `
), prev(` + pivotRowCols + `) AS (
  ` + win("$3", "$4") + `
)` + pivotFrame(order, lb.cols, lb.joins, limit, offset)
	return query, a.args
}

// pivotSQLMerged reads the usage rows of both windows in ONE scan (the two
// windows are contiguous: PrevEnd == Start) and splits the aggregate by the
// window each row belongs to, halving the usage_logs pass of a pivot. A window
// that is not contiguous (never built by PeriodWindow or CustomWindow, which
// both set PrevEnd = Start) falls back to the exact two-window form.
func pivotSQLMerged(scope pivotScope, q PivotQuery, order string, w PivotWindow) (string, []any) {
	if !w.PrevEnd.Equal(w.Start) {
		return pivotSQLLegacy(scope, q, order, w)
	}
	from, filter, a := pivotParts(scope, q, w, false)
	param := a.param
	lb := pivotLabels[q.Dim]
	limit := param(q.PageSize)
	offset := param((q.Page - 1) * q.PageSize)
	query := `WITH raw(wnd, ` + pivotRowCols + `) AS (
  SELECT CASE WHEN ul.created_at >= $1 THEN 'cur' ELSE 'prev' END, ` + pivotKeyExpr[q.Dim] + `, ` + pivotAgg + `
  FROM ` + from + `
  WHERE ul.created_at >= $3 AND ul.created_at < $2` + filter + `
  GROUP BY 1, 2, 3
), cur(` + pivotRowCols + `) AS (
  SELECT ` + pivotRowCols + ` FROM raw WHERE wnd = 'cur'
), prev(` + pivotRowCols + `) AS (
  SELECT ` + pivotRowCols + ` FROM raw WHERE wnd = 'prev'
)` + pivotFrame(order, lb.cols, lb.joins, limit, offset)
	return query, a.args
}

// PlatformPivot pivots every usage row of the window (and the previous one)
// matching q.Filter.
func (s *Service) PlatformPivot(ctx context.Context, w PivotWindow, q PivotQuery) (*Pivot, error) {
	return s.pivot(ctx, nil, w, q)
}

// TeamPivot pivots the usage rows of the users whose member row (soft-deleted
// ones included) is in teamID, or in its subtree when subtree, like
// TeamUsage's totals: upstream admins' rows only for the platform. The team
// must lie inside actorScopePath, otherwise domain.ErrNotFound.
func (s *Service) TeamPivot(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, w PivotWindow, q PivotQuery) (*Pivot, error) {
	team, err := s.st.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if !domain.InScope(actorScopePath, team.Path) {
		return nil, domain.ErrNotFound
	}
	scope := func(param func(any) string) string {
		var cond string
		if subtree {
			cond = `gm.team_id IN (SELECT st.id FROM gatex_teams st WHERE st.path LIKE ` + param(likeEscape(team.Path)) + ` || '%')`
		} else {
			cond = `gm.team_id = ` + param(team.ID)
		}
		if !platform {
			cond += ` AND NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = ul.user_id AND ua.role = 'admin')`
		}
		return cond
	}
	return s.pivot(ctx, scope, w, q)
}

func (s *Service) pivot(ctx context.Context, scope pivotScope, w PivotWindow, q PivotQuery) (*Pivot, error) {
	if err := checkRange(w.Start, w.End); err != nil {
		return nil, err
	}
	if err := checkRange(w.PrevStart, w.PrevEnd); err != nil {
		return nil, err
	}
	order, err := q.normalize()
	if err != nil {
		return nil, err
	}
	query, args := pivotSQL(scope, q, order, w)
	res := &Pivot{Dim: q.Dim, Window: w, Items: []PivotItem{}, Page: q.Page, PageSize: q.PageSize, SortBy: q.SortBy, SortOrder: q.SortOrder}
	t, pt := &res.Totals, &res.PrevTotals
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				it    PivotItem
				has   bool
				kid   int64
				kname string
			)
			if err := rows.Scan(&res.Total, &t.Requests, &t.InputTokens, &t.OutputTokens, &t.CacheCreationTokens, &t.CacheReadTokens, &t.TotalTokens, &t.Cost,
				&pt.Requests, &pt.InputTokens, &pt.OutputTokens, &pt.CacheCreationTokens, &pt.CacheReadTokens, &pt.TotalTokens, &pt.Cost,
				&has, &it.Rank, &kid, &kname,
				&it.ID, &it.Name, &it.Detail, &it.Deleted, &it.OwnerUserID, &it.OwnerEmail, &it.TeamID, &it.TeamName,
				&it.Requests, &it.InputTokens, &it.OutputTokens, &it.CacheCreationTokens, &it.CacheReadTokens, &it.TotalTokens,
				&it.Cost, &it.Prev.Rank, &it.Prev.Requests, &it.Prev.TotalTokens, &it.Prev.Cost); err != nil {
				return err
			}
			if !has {
				return nil
			}
			if q.Dim == PivotDimModel {
				it.Key = kname
			} else {
				it.Key = fmt.Sprint(it.ID)
			}
			res.Items = append(res.Items, it)
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: pivot: %w", err)
	}
	for i := range res.Items {
		it := &res.Items[i]
		if t.TotalTokens > 0 {
			it.TokenShare = float64(it.TotalTokens) / float64(t.TotalTokens)
		}
		if t.Cost > 0 {
			it.CostShare = it.Cost / t.Cost
		}
	}
	return res, nil
}
