package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// Usage ranking (docs/gatex/design/usage-ranking.md): every member row or
// every API key of a scope, with its usage of a window, sortable on any column
// in both directions and paged on the server. It starts from the members (or
// their keys), not from usage_logs, so the rows without usage are listed too.

// Ranking dimensions.
const (
	RankDimUser = "user"
	RankDimKey  = "key"
)

// Usage filters.
const (
	RankUsageAll    = "all"
	RankUsageActive = "active"
	RankUsageIdle   = "idle"
)

// Ranking defaults and bounds. The page the cards show is at most
// MaxRankViewPageSize rows; MaxRankPageSize is the CSV export, which reads its
// rows in one page: every request aggregates the whole window whatever its
// page size, so one page of 5,000 costs what one of 10 does, and is one
// snapshot.
const (
	DefaultRankSortBy   = "total_tokens"
	DefaultRankPageSize = 10
	MaxRankViewPageSize = 100
	MaxRankPageSize     = 5000
)

// ErrInvalidRanking: dim, usage, sort_by, sort_order, page or page_size is
// outside its accepted values.
var ErrInvalidRanking = errors.New("gatex usage: invalid ranking query")

// RankingQuery is what the caller asks of a ranking. Zero values take the
// defaults: dim user, usage all, total_tokens descending, page 1 of 10.
type RankingQuery struct {
	Dim string
	// Q is a case-insensitive substring of the person's email or display name
	// and, for keys, of the key name (never of the key value).
	Q         string
	Usage     string
	SortBy    string
	SortOrder string
	Page      int
	PageSize  int
}

// RankingTotals are the sums over a set of ranking rows. Cost follows
// upstream's success filter (actual_cost > 0), like TeamUsage.
type RankingTotals struct {
	Metrics
	Cost float64 `json:"cost"`
}

// RankingItem is one ranking row: a member row (dim user) or an API key with
// the member row that owns it (dim key). The key fields are empty for dim
// user.
type RankingItem struct {
	// Rank is the row's 1-based position in the whole sorted result.
	Rank int64 `json:"rank"`
	// Known is false for an upstream user (or a key of one) with usage that no
	// listed member row owns (platform ranking only). When the user is a
	// soft-deleted member row, or a member of a soft-deleted team, the member,
	// person and team fields are still that row's (MemberPurged, TeamDeleted
	// say which), like ResolveNativeUsers; otherwise MemberID is 0 and Email and
	// DisplayName are the upstream user's address and name.
	Known        bool   `json:"known"`
	MemberID     int64  `json:"member_id"`
	NativeUserID int64  `json:"native_user_id"`
	GatexUserID  int64  `json:"gatex_user_id"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	MemberStatus string `json:"member_status"`
	MemberPurged bool   `json:"member_purged"`
	TeamID       int64  `json:"team_id"`
	TeamCode     string `json:"team_code"`
	TeamName     string `json:"team_name"`
	TeamDeleted  bool   `json:"team_deleted"`

	KeyID        int64      `json:"key_id,omitempty"`
	KeyName      string     `json:"key_name,omitempty"`
	MaskedKey    string     `json:"masked_key,omitempty"`
	KeyStatus    string     `json:"key_status,omitempty"`
	KeyDeleted   bool       `json:"key_deleted,omitempty"`
	GroupID      *int64     `json:"group_id,omitempty"`
	GroupName    string     `json:"group_name,omitempty"`
	KeyCreatedAt *time.Time `json:"key_created_at,omitempty"`

	Metrics
	Cost float64 `json:"cost"`
	// CacheHitRate is cache reads over the whole input (input, cache writes and
	// cache reads); null without input.
	CacheHitRate *float64 `json:"cache_hit_rate"`
	// LastUsedAt is upstream's api_keys.last_used_at (for a member, the latest
	// of their keys'), not limited to the window.
	LastUsedAt *time.Time  `json:"last_used_at"`
	Latency    UserLatency `json:"latency"`
	// UsageRequests are the requests that reported usage (a stream cut before
	// its final chunk has none). ISL, PrefillISL and OSL are the mean input
	// (cache included), prefill input (uncached input plus cache writes: what
	// the model processes before its first token, a cache hit is not
	// prefilled again) and output tokens per such request; null without one.
	// ISL and OSL are the provider distribution's (ProviderStat).
	UsageRequests int64    `json:"usage_requests"`
	ISL           *float64 `json:"isl"`
	PrefillISL    *float64 `json:"prefill_isl"`
	OSL           *float64 `json:"osl"`
}

// Ranking is the answer of TeamRanking.
type Ranking struct {
	Dim   string        `json:"dim"`
	Items []RankingItem `json:"items"`
	// Total counts the rows that match every filter (what the pages hold).
	Total int64 `json:"total"`
	// All and Active count the rows, and those with usage, that match the
	// search; the usage filter does not apply to them.
	All       int64  `json:"all"`
	Active    int64  `json:"active"`
	Page      int    `json:"page"`
	PageSize  int    `json:"page_size"`
	SortBy    string `json:"sort_by"`
	SortOrder string `json:"sort_order"`
	// Totals sum every row that matches the filters, not only the page.
	Totals RankingTotals `json:"totals"`
	// Unlisted is the usage of the scope's member rows that have no ranking
	// row (soft-deleted members, members of soft-deleted teams): TeamUsage's
	// UnlistedCost and UnlistedUsage. The filters do not apply to it.
	Unlisted RankingTotals `json:"unlisted"`
}

// rankCol is one sortable column: its expression over the ranking rows and
// whether it can be null (nulls go last in both directions).
type rankCol struct {
	expr     string
	nullable bool
}

var rankColsCommon = map[string]rankCol{
	"requests":              {expr: "requests"},
	"input_tokens":          {expr: "input_tokens"},
	"total_input_tokens":    {expr: "input_tokens + cache_creation_tokens + cache_read_tokens"},
	"output_tokens":         {expr: "output_tokens"},
	"cache_creation_tokens": {expr: "cache_creation_tokens"},
	"cache_read_tokens":     {expr: "cache_read_tokens"},
	"total_tokens":          {expr: "total_tokens"},
	"cost":                  {expr: "cost"},
	"cache_hit_rate":        {expr: "cache_hit_rate", nullable: true},
	"last_used_at":          {expr: "last_used_at", nullable: true},
	"isl":                   {expr: "isl", nullable: true},
	"prefill_isl":           {expr: "prefill_isl", nullable: true},
	"osl":                   {expr: "osl", nullable: true},
	"member":                {expr: "lower(COALESCE(NULLIF(display_name, ''), email))"}, // what the cell shows
	"team":                  {expr: "NULLIF(team_code, '')", nullable: true},
}

// The latency columns: ttft_p50 ... ttft_p99 and tpot_p50 ... tpot_p99.
func init() {
	for _, m := range []string{"ttft", "tpot"} {
		for _, p := range latencyPercentiles {
			rankColsCommon[m+"_"+p] = rankCol{expr: m + "_" + p, nullable: true}
		}
	}
}

var rankColsKey = map[string]rankCol{
	"key":            {expr: "lower(key_name)"},
	"group":          {expr: "NULLIF(group_name, '')", nullable: true},
	"key_status":     {expr: "key_status"},
	"key_created_at": {expr: "key_created_at", nullable: true},
}

// rankSortAlias keeps the old dashboard addresses (sort_by=tokens|ttft) valid.
var rankSortAlias = map[string]string{"tokens": "total_tokens", "ttft": "ttft_p90", "actual_cost": "cost"}

// Normalize fills the defaults in, resolves the sort aliases and checks every
// field (ErrInvalidRanking). Normalizing twice changes nothing.
func (q *RankingQuery) Normalize() error {
	_, err := q.normalize()
	return err
}

// normalize fills the defaults in and checks every field; it returns the
// ORDER BY of the ranking rows.
func (q *RankingQuery) normalize() (string, error) {
	if q.Dim == "" {
		q.Dim = RankDimUser
	}
	if q.Usage == "" {
		q.Usage = RankUsageAll
	}
	if q.SortBy == "" {
		q.SortBy = DefaultRankSortBy
	}
	if a, ok := rankSortAlias[q.SortBy]; ok {
		q.SortBy = a
	}
	if q.SortOrder == "" {
		q.SortOrder = "desc"
	}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.PageSize == 0 {
		q.PageSize = DefaultRankPageSize
	}
	q.Q = strings.TrimSpace(q.Q)
	switch {
	case q.Dim != RankDimUser && q.Dim != RankDimKey,
		q.Usage != RankUsageAll && q.Usage != RankUsageActive && q.Usage != RankUsageIdle,
		q.SortOrder != "asc" && q.SortOrder != "desc",
		q.Page < 1, q.PageSize < 1, q.PageSize > MaxRankPageSize:
		return "", ErrInvalidRanking
	}
	col, ok := rankColsCommon[q.SortBy]
	if !ok && q.Dim == RankDimKey {
		col, ok = rankColsKey[q.SortBy]
	}
	if !ok {
		return "", ErrInvalidRanking
	}
	order := col.expr + " " + strings.ToUpper(q.SortOrder)
	if col.nullable {
		order += " NULLS LAST"
	}
	return order + ", total_tokens DESC, requests DESC, rid ASC", nil
}

// rankAgg are the per-row sums and latency of the window's usage_logs rows
// (aliased ul), named for the ranking rows.
var rankAgg = `COUNT(*) AS requests,
         COALESCE(SUM(ul.input_tokens), 0) AS input_tokens,
         COALESCE(SUM(ul.output_tokens), 0) AS output_tokens,
         COALESCE(SUM(ul.cache_creation_tokens), 0) AS cache_creation_tokens,
         COALESCE(SUM(ul.cache_read_tokens), 0) AS cache_read_tokens,
         COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0) AS cost,
         COUNT(*) FILTER (WHERE ` + hasUsage + `) AS usage_requests,
         ` + userLatencyColsNamed

// rankRowCols are the columns of the ranking rows r (base LEFT JOIN agg).
// The sums of agg cover its rows without usage too, whose tokens are all 0,
// so over usage_requests they are the means of the rows with usage.
var rankRowCols = `base.*,
         COALESCE(agg.requests, 0) AS requests,
         COALESCE(agg.input_tokens, 0) AS input_tokens,
         COALESCE(agg.output_tokens, 0) AS output_tokens,
         COALESCE(agg.cache_creation_tokens, 0) AS cache_creation_tokens,
         COALESCE(agg.cache_read_tokens, 0) AS cache_read_tokens,
         COALESCE(agg.input_tokens + agg.output_tokens + agg.cache_creation_tokens + agg.cache_read_tokens, 0) AS total_tokens,
         COALESCE(agg.cost, 0) AS cost,
         CASE WHEN agg.input_tokens + agg.cache_creation_tokens + agg.cache_read_tokens > 0
              THEN agg.cache_read_tokens::float8 / (agg.input_tokens + agg.cache_creation_tokens + agg.cache_read_tokens) END AS cache_hit_rate,
         COALESCE(agg.usage_requests, 0) AS usage_requests,
         CASE WHEN agg.usage_requests > 0 THEN (agg.input_tokens + agg.cache_creation_tokens + agg.cache_read_tokens)::float8 / agg.usage_requests END AS isl,
         CASE WHEN agg.usage_requests > 0 THEN (agg.input_tokens + agg.cache_creation_tokens)::float8 / agg.usage_requests END AS prefill_isl,
         CASE WHEN agg.usage_requests > 0 THEN agg.output_tokens::float8 / agg.usage_requests END AS osl,
         ` + userLatencyColsOfNamed("agg")

// rankPageCols are the page columns of the final select. The page is LEFT
// JOINed to the totals so an empty page still returns the totals; the columns
// that cannot be null in a page row are COALESCEd for the empty case.
var rankPageCols = `p.rid IS NOT NULL, COALESCE(p.ord, 0), COALESCE(p.known, false),
       COALESCE(p.member_id, 0), COALESCE(p.native_user_id, 0), COALESCE(p.gatex_user_id, 0),
       COALESCE(p.email, ''), COALESCE(p.display_name, ''), COALESCE(p.member_status, ''), COALESCE(p.member_purged, false),
       COALESCE(p.team_id, 0), COALESCE(p.team_code, ''), COALESCE(p.team_name, ''), COALESCE(p.team_deleted, false),
       COALESCE(p.key_id, 0), COALESCE(p.key_name, ''), COALESCE(p.masked_key, ''), COALESCE(p.key_status, ''),
       COALESCE(p.key_deleted, false), p.group_id, COALESCE(p.group_name, ''), p.key_created_at,
       COALESCE(p.requests, 0), COALESCE(p.input_tokens, 0), COALESCE(p.output_tokens, 0),
       COALESCE(p.cache_creation_tokens, 0), COALESCE(p.cache_read_tokens, 0), COALESCE(p.total_tokens, 0),
       COALESCE(p.cost, 0), p.cache_hit_rate, p.last_used_at,
       ` + userLatencyColsOf("p") + `,
       COALESCE(p.usage_requests, 0), p.isl, p.prefill_isl, p.osl`

func (it *RankingItem) dest() []any {
	return append([]any{&it.Rank, &it.Known,
		&it.MemberID, &it.NativeUserID, &it.GatexUserID,
		&it.Email, &it.DisplayName, &it.MemberStatus, &it.MemberPurged,
		&it.TeamID, &it.TeamCode, &it.TeamName, &it.TeamDeleted,
		&it.KeyID, &it.KeyName, &it.MaskedKey, &it.KeyStatus,
		&it.KeyDeleted, &it.GroupID, &it.GroupName, &it.KeyCreatedAt,
		&it.Requests, &it.InputTokens, &it.OutputTokens,
		&it.CacheCreationTokens, &it.CacheReadTokens, &it.TotalTokens,
		&it.Cost, &it.CacheHitRate, &it.LastUsedAt},
		append(it.Latency.dest(), &it.UsageRequests, &it.ISL, &it.PrefillISL, &it.OSL)...)
}

// rankTotalCols count the ranking rows r (all, with usage, matching the usage
// filter uf) and sum those matching uf. tot.* scans into Total, All, Active
// and RankingTotals.dest.
const rankTotalCols = `COUNT(*) FILTER (WHERE uf), COUNT(*), COUNT(*) FILTER (WHERE requests > 0),
         COALESCE(SUM(requests) FILTER (WHERE uf), 0), COALESCE(SUM(input_tokens) FILTER (WHERE uf), 0),
         COALESCE(SUM(output_tokens) FILTER (WHERE uf), 0), COALESCE(SUM(cache_creation_tokens) FILTER (WHERE uf), 0),
         COALESCE(SUM(cache_read_tokens) FILTER (WHERE uf), 0), COALESCE(SUM(total_tokens) FILTER (WHERE uf), 0),
         COALESCE(SUM(cost) FILTER (WHERE uf), 0)`

func (t *RankingTotals) dest() []any {
	return []any{&t.Requests, &t.InputTokens, &t.OutputTokens, &t.CacheCreationTokens, &t.CacheReadTokens, &t.TotalTokens, &t.Cost}
}

// rankScope returns the predicate over gatex_members m and gatex_teams t that
// picks the member rows a ranking covers; it binds each of its values through
// param, which appends the value and returns its placeholder.
type rankScope func(param func(any) string) string

// sqlArgs numbers the parameters of one statement: $1 and $2 are the window.
type sqlArgs struct{ args []any }

func newSQLArgs(start, end time.Time) *sqlArgs { return &sqlArgs{args: []any{start, end}} }

func (a *sqlArgs) param(v any) string {
	a.args = append(a.args, v)
	return "$" + strconv.Itoa(len(a.args))
}

// rankSpec is what a ranking covers.
type rankSpec struct {
	scope rankScope
	// filter narrows the usage rows (model, group); the team ranking has none.
	filter DashboardFilter
	// wide: every upstream user (or key) with usage in the window is a row as
	// well, known=false when no listed member row owns it (the platform view).
	wide bool
}

// rankNoKeyCols are the key columns of a dim-user row.
const rankNoKeyCols = `NULL::bigint AS key_id, ''::text AS key_name, ''::text AS masked_key, ''::text AS key_status,
         false AS key_deleted, NULL::bigint AS group_id, ''::text AS group_name, NULL::timestamptz AS key_created_at`

// rankKeyCols are the key columns of a dim-key row (api_keys k, groups g).
// Upstream overwrites a deleted key's value with a tombstone: nothing to mask.
var rankKeyCols = `k.id AS key_id, k.name AS key_name,
         CASE WHEN k.deleted_at IS NULL THEN ` + store.MaskedKeyExpr + ` ELSE '' END AS masked_key, k.status AS key_status,
         (k.deleted_at IS NOT NULL) AS key_deleted, k.group_id, COALESCE(g.name, '') AS group_name, k.created_at AS key_created_at,
         k.last_used_at`

// rankUnknownCols are the member columns (mem's, in order) of a row no listed
// member row owns, the upstream user us: its soft-deleted member row fm, with
// person fu and team ft, when it has one, else its own address and name.
const rankUnknownCols = `COALESCE(fm.id, 0), us.id, COALESCE(fm.gatex_user_id, 0), COALESCE(fm.status, ''),
         COALESCE(fm.deleted_at IS NOT NULL, false), COALESCE(fu.email, us.email, ''), COALESCE(fu.display_name, us.username, ''),
         COALESCE(ft.id, 0), COALESCE(ft.code, ''), COALESCE(ft.name, ''), COALESCE(ft.deleted_at IS NOT NULL, false)`

// rankUnknownJoins join the member row, person and team of the upstream user
// us. native_user_id is unique in gatex_members: at most one row.
const rankUnknownJoins = `
  LEFT JOIN gatex_members fm ON fm.native_user_id = us.id
  LEFT JOIN gatex_users fu ON fu.id = fm.gatex_user_id
  LEFT JOIN gatex_teams ft ON ft.id = fm.team_id`

// rankingSQL builds the ranking statement over the scope's live member rows
// (all statuses, live teams), each member row or each of its keys one row,
// and with sp.wide the unknown users or keys with usage. Every value is a
// parameter; the only spliced text is the scope predicate and the ORDER BY,
// both picked from fixed lists.
func rankingSQL(sp rankSpec, q RankingQuery, order string, start, end time.Time) (string, []any) {
	a := newSQLArgs(start, end)
	param := a.param
	cond := sp.scope(param)
	f := sp.filter
	f.UserID, f.APIKeyID = 0, 0
	var filter string
	filter, a.args = f.where(a.args, "ul.model")
	mem := `mem AS (
  SELECT m.id AS member_id, m.native_user_id, m.gatex_user_id, m.status AS member_status, false AS member_purged,
         u.email, u.display_name, t.id AS team_id, t.code AS team_code, t.name AS team_name, false AS team_deleted
  FROM gatex_members m
  JOIN gatex_teams t ON t.id = m.team_id
  JOIN gatex_users u ON u.id = m.gatex_user_id
  WHERE ` + cond + ` AND m.deleted_at IS NULL AND t.deleted_at IS NULL
)`
	var pattern string
	if q.Q != "" {
		pattern = param("%" + likeEscape(q.Q) + "%")
	}
	// search: the keyword over the given columns ("" without a keyword).
	search := func(cols ...string) string {
		if pattern == "" {
			return ""
		}
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = c + ` ILIKE ` + pattern + ` ESCAPE '\'`
		}
		return "(" + strings.Join(parts, " OR ") + ")"
	}
	where := func(conds ...string) string {
		var keep []string
		for _, c := range conds {
			if c != "" {
				keep = append(keep, c)
			}
		}
		if len(keep) == 0 {
			return ""
		}
		return "\n  WHERE " + strings.Join(keep, " AND ")
	}
	// rows: the usage rows of [start, end) matching the filter, of the upstream
	// users listed in rel; with sp.wide of every user.
	rows := func(rel string) string {
		w := `ul.created_at >= $1 AND ul.created_at < $2` + filter
		if !sp.wide {
			w += ` AND ul.user_id IN (SELECT native_user_id FROM ` + rel + `)`
		}
		return w
	}
	// notListed: the upstream user col owns no listed member row.
	notListed := func(col string) string {
		return `NOT EXISTS (SELECT 1 FROM mem WHERE mem.native_user_id = ` + col + `)`
	}
	lastUsed := func(col string) string {
		return `(SELECT MAX(k.last_used_at) FROM api_keys k WHERE k.user_id = ` + col + `) AS last_used_at`
	}
	var base, agg, join string
	keep := ""
	if q.Dim == RankDimUser {
		base = `base AS (
  SELECT mem.native_user_id AS rid, true AS known, mem.*, ` + rankNoKeyCols + `,
         ` + lastUsed("mem.native_user_id") + `
  FROM mem` + where(search("mem.email", "mem.display_name"))
		if sp.wide {
			base += `
  UNION ALL
  SELECT agg.gid, false, ` + rankUnknownCols + `, ` + rankNoKeyCols + `,
         ` + lastUsed("agg.gid") + `
  FROM agg JOIN gatex_gateway_users us ON us.id = agg.gid` + rankUnknownJoins + where(notListed("agg.gid"), search("fu.email", "fu.display_name", "us.email", "us.username"))
		}
		base += `
)`
		// Without sp.wide only the searched members' usage is read.
		agg = `agg AS (
  SELECT ul.user_id AS gid, ` + rankAgg + `
  FROM usage_logs ul
  WHERE ` + rows("base") + `
  GROUP BY ul.user_id
)`
		join = `agg.gid = base.native_user_id`
	} else {
		base = `base AS (
  SELECT k.id AS rid, true AS known, mem.*, ` + rankKeyCols + `
  FROM mem
  JOIN api_keys k ON k.user_id = mem.native_user_id
  LEFT JOIN groups g ON g.id = k.group_id` + where(search("mem.email", "mem.display_name", "k.name"))
		if sp.wide {
			base += `
  UNION ALL
  SELECT k.id, false, ` + rankUnknownCols + `, ` + rankKeyCols + `
  FROM agg
  JOIN api_keys k ON k.id = agg.gid
  JOIN gatex_gateway_users us ON us.id = k.user_id` + rankUnknownJoins + `
  LEFT JOIN groups g ON g.id = k.group_id` + where(notListed("k.user_id"), search("fu.email", "fu.display_name", "us.email", "us.username", "k.name"))
		}
		base += `
)`
		agg = `agg AS (
  SELECT ul.api_key_id AS gid, ` + rankAgg + `
  FROM usage_logs ul
  WHERE ` + rows("mem") + ` AND ul.api_key_id IS NOT NULL
  GROUP BY ul.api_key_id
)`
		join = `agg.gid = base.key_id`
		// A deleted key is listed only while the window has its usage.
		keep = `(NOT base.key_deleted OR agg.gid IS NOT NULL)`
	}
	// A CTE reads only the ones before it: the wide base reads agg, the narrow
	// agg reads base.
	ctes := base + `,
` + agg
	if sp.wide {
		ctes = agg + `,
` + base
	}
	// uf: the row matches the usage filter. All and Active ignore it.
	usage := `true`
	switch q.Usage {
	case RankUsageActive:
		usage = `agg.gid IS NOT NULL`
	case RankUsageIdle:
		usage = `agg.gid IS NULL`
	}
	limit := param(q.PageSize)
	offset := param((q.Page - 1) * q.PageSize)
	query := `WITH ` + mem + `,
` + ctes + `,
r AS (
  SELECT ` + rankRowCols + `, (` + usage + `) AS uf
  FROM base LEFT JOIN agg ON ` + join + where(keep) + `
), tot AS (
  SELECT ` + rankTotalCols + ` FROM r
)
SELECT tot.*, ` + rankPageCols + `
FROM tot LEFT JOIN LATERAL (
  SELECT r.*, row_number() OVER (ORDER BY ` + order + `) AS ord FROM r WHERE uf ORDER BY ord LIMIT ` + limit + ` OFFSET ` + offset + `
) p ON true
ORDER BY p.ord`
	return query, a.args
}

// unlistedSQL sums the window's usage of the scope's member rows that have no
// ranking row: soft-deleted members and members of soft-deleted teams.
func unlistedSQL(sc rankScope, start, end time.Time) (string, []any) {
	a := newSQLArgs(start, end)
	cond := sc(a.param)
	return `SELECT COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.output_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0), COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.user_id IN (
  SELECT m.native_user_id FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
  WHERE ` + cond + ` AND (m.deleted_at IS NOT NULL OR t.deleted_at IS NOT NULL))`, a.args
}

// teamRankScope is the member rows of a team (or its subtree) that a caller
// sees: upstream-admin rows only for the platform, as TeamUsage.
func teamRankScope(team *domain.Team, subtree, platform bool) rankScope {
	return func(param func(any) string) string {
		var cond string
		if subtree {
			cond = `t.path LIKE ` + param(team.Path) + ` || '%'`
		} else {
			cond = `m.team_id = ` + param(team.ID)
		}
		return cond + ` AND (` + param(platform) + ` OR NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin'))`
	}
}

// TeamRanking ranks the member rows (or their API keys) of teamID, and of its
// descendants when subtree, by their usage in [start, end). The team must lie
// inside actorScopePath, otherwise domain.ErrNotFound, exactly like TeamUsage;
// it lists the same member rows as TeamUsage's ByMember, so with no filter its
// Totals plus Unlisted equal TeamUsage's totals.
func (s *Service) TeamRanking(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool, start, end time.Time, q RankingQuery) (*Ranking, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	order, err := q.normalize()
	if err != nil {
		return nil, err
	}
	team, err := s.st.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if !domain.InScope(actorScopePath, team.Path) {
		return nil, domain.ErrNotFound
	}
	return s.ranking(ctx, rankSpec{scope: teamRankScope(team, subtree, platform)}, q, order, start, end, true)
}

// everyMember is the platform's scope: every member row.
func everyMember(func(any) string) string { return "TRUE" }

// PlatformRanking ranks every live member row (or every key of one) of the
// platform by its usage in [start, end), upstream admins included, plus every
// upstream user (or key) with usage in the window that no live member row owns
// (Known false: soft-deleted members and members of soft-deleted teams, under
// their own names, and accounts outside GateX). f narrows the
// usage rows by model (the raw column) and group; its UserID
// and APIKeyID are ignored. Every usage row of the window is in some row, so
// Unlisted stays zero.
func (s *Service) PlatformRanking(ctx context.Context, start, end time.Time, f DashboardFilter, q RankingQuery) (*Ranking, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	order, err := q.normalize()
	if err != nil {
		return nil, err
	}
	return s.ranking(ctx, rankSpec{scope: everyMember, filter: f, wide: true}, q, order, start, end, false)
}

// ranking runs the ranking statement of a normalized query and, with
// unlisted, the unlisted sums, in one snapshot.
func (s *Service) ranking(ctx context.Context, sp rankSpec, q RankingQuery, order string, start, end time.Time, unlisted bool) (*Ranking, error) {
	query, args := rankingSQL(sp, q, order, start, end)
	res := &Ranking{Dim: q.Dim, Items: []RankingItem{}, Page: q.Page, PageSize: q.PageSize, SortBy: q.SortBy, SortOrder: q.SortOrder}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		if unlisted {
			uq, uargs := unlistedSQL(sp.scope, start, end)
			u := &res.Unlisted
			if err := tx.QueryRowContext(ctx, uq, uargs...).Scan(&u.Requests, &u.InputTokens, &u.OutputTokens,
				&u.CacheCreationTokens, &u.CacheReadTokens, &u.Cost); err != nil {
				return err
			}
			u.TotalTokens = u.InputTokens + u.OutputTokens + u.CacheCreationTokens + u.CacheReadTokens
		}
		return eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				it  RankingItem
				has bool
			)
			dest := append([]any{&res.Total, &res.All, &res.Active}, res.Totals.dest()...)
			dest = append(dest, &has)
			if err := rows.Scan(append(dest, it.dest()...)...); err != nil {
				return err
			}
			if has {
				res.Items = append(res.Items, it)
			}
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: ranking: %w", err)
	}
	return res, nil
}
