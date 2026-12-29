package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
)

// Multi-level tree pivot of the business usage board (#152): one read per
// expanded level instead of one GROUP BY over all 4-5 dimensions, which at
// work_mem=4MB spilled to disk on the 600k-row baseline. The caller picks 1..5
// distinct dimensions (dept, user, api_key, model, day) and the level being
// expanded; the parents are given as exact filters and the children of that
// level are returned with their totals, sorted and limited.
//
// A level may also be crossed with one optional column dimension (#161,
// ColDim): every row then carries its non-zero cells per column, and the answer
// carries the columns' own totals. The matrix is read by
// businessPivotMatrixRead; without a ColDim that code never runs.
//
// The figures follow the board's single source of truth: the same window
// (BusinessWindow), the same onboarded predicate (businessListed) and the same
// team roll-up as the department ranking. A department node is a direct child
// team of the view root with its subtree rolled up, the root's own members
// (is_self) or the usage no onboarded member row owns (is_fallback).
//
// One scan per request. The SQL groups by the target dimension AND the usage
// row's user, so active_users is an exact count in Go without COUNT(DISTINCT)
// (which a small work_mem sorts to disk). The department level groups by user
// only and rolls the buckets up by team path in this pass.

// Business pivot dimensions.
const (
	BusinessPivotDimDept   = "dept"
	BusinessPivotDimUser   = "user"
	BusinessPivotDimAPIKey = "api_key"
	BusinessPivotDimModel  = "model"
	BusinessPivotDimDay    = "day"
)

// DefaultBusinessPivotLimit is the rows one level carries when limit is absent;
// MaxBusinessPivotLimit is its upper bound.
const (
	DefaultBusinessPivotLimit = 50
	MaxBusinessPivotLimit     = 200
	// MaxBusinessPivotDims is the deepest row hierarchy the pivot expands.
	MaxBusinessPivotDims = 5
	// MaxBusinessPivotModelLen bounds the model filter, as the dashboard's.
	MaxBusinessPivotModelLen = 200
	// MaxBusinessPivotColKeys bounds the pinned columns of a matrix, one per
	// day of MaxRange.
	MaxBusinessPivotColKeys = 93
	// MaxBusinessPivotColKeyLen bounds one pinned column key.
	MaxBusinessPivotColKeyLen = MaxBusinessPivotModelLen

	// businessPivotFallbackKey is the key of the bucket holding the usage no
	// onboarded member row owns; it can never be a team path (no trailing
	// slash), and it is passed to SQL as a plain UTF-8 parameter.
	businessPivotFallbackKey = "fallback:"
	// businessPivotColOther is the rightmost synthetic column of the model and
	// dept matrices: every column past the limit folded into one.
	businessPivotColOther = "__other__"
	// businessPivotColEarlier is the leftmost synthetic column of the day
	// matrix: the days before the kept range folded into one.
	businessPivotColEarlier = "__earlier__"
)

// businessPivotColBounds is the default and the upper bound of col_limit for one
// column dimension: a day matrix is bounded by MaxRange, a model or dept one by
// what a screen can read.
func businessPivotColBounds(dim string) (def, max int) {
	if dim == BusinessPivotDimDay {
		return 31, MaxBusinessPivotColKeys
	}
	return 8, 20
}

// businessPivotKnownDims and businessPivotKnownSorts are the accepted values;
// the spliced text is picked from these lists, never from the request.
var businessPivotKnownDims = map[string]bool{
	BusinessPivotDimDept:   true,
	BusinessPivotDimUser:   true,
	BusinessPivotDimAPIKey: true,
	BusinessPivotDimModel:  true,
	BusinessPivotDimDay:    true,
}

var businessPivotKnownSorts = map[string]bool{
	"total_tokens":           true,
	"requests":               true,
	"cost":                   true,
	"context_reuse_rate":     true,
	"avg_tokens_per_request": true,
	"active_users":           true,
	"label":                  true,
}

// businessPivotKnownCols are the dimensions a level can be crossed with. user
// and api_key are absent on purpose: a matrix of them is a spreadsheet, not a
// screen.
var businessPivotKnownCols = map[string]bool{
	BusinessPivotDimModel: true,
	BusinessPivotDimDay:   true,
	BusinessPivotDimDept:  true,
}

// BusinessPivotFilter is the exact filter of the levels already expanded: a
// field belongs to the dimension named by it and may only be set when that
// dimension is one of dims[0:level]. Zero fields do not filter.
type BusinessPivotFilter struct {
	// DeptID is a direct child team of the view root; DeptSelf is the root's
	// own members and DeptFallback the usage no onboarded member row owns. The
	// three are mutually exclusive.
	DeptID       int64
	DeptSelf     bool
	DeptFallback bool

	// UserID is the usage row's native user id (usage_logs.user_id).
	UserID int64

	// APIKeyID is a key id; APIKeyNone picks the rows with no key (0). They are
	// mutually exclusive.
	APIKeyID   int64
	APIKeyNone bool

	// Model is the raw usage_logs.model value.
	Model string
	// Day is a natural day (YYYY-MM-DD) in the window's zone.
	Day string
}

// BusinessPivotQuery is what the caller asks of one level of the tree.
type BusinessPivotQuery struct {
	// Dims is the row hierarchy, 1..MaxBusinessPivotDims distinct dimensions.
	Dims []string
	// Level is the index of Dims being expanded, 0..len(Dims)-1.
	Level  int
	Filter BusinessPivotFilter
	SortBy string
	// SortOrder is asc or desc; the default is desc.
	SortOrder string
	// Limit is 1..MaxBusinessPivotLimit; 0 takes the default.
	Limit int
	Q     string

	// ColDim is the optional column dimension crossed with the rows: "" (no
	// matrix), model, day or dept, never one of Dims.
	ColDim string
	// ColLimit caps the matrix's columns; 0 takes ColDim's default. It shapes
	// the cached level and is never part of its cache key.
	ColLimit int
	// ColKeys pins the matrix's columns in this order (at most
	// MaxBusinessPivotColKeys, deduplicated); it shapes the cached level too.
	ColKeys []string
}

// Normalize fills the defaults in and checks every field
// (ErrInvalidBusinessQuery). Normalizing twice changes nothing.
func (q *BusinessPivotQuery) Normalize() error { return q.normalize() }

func (q *BusinessPivotQuery) normalize() error {
	dims := make([]string, 0, len(q.Dims))
	seen := make(map[string]bool, len(q.Dims))
	for _, raw := range q.Dims {
		d := strings.ToLower(strings.TrimSpace(raw))
		if !businessPivotKnownDims[d] || seen[d] {
			return ErrInvalidBusinessQuery
		}
		seen[d] = true
		dims = append(dims, d)
	}
	if len(dims) == 0 || len(dims) > MaxBusinessPivotDims {
		return ErrInvalidBusinessQuery
	}
	q.Dims = dims
	if q.Level < 0 || q.Level >= len(dims) {
		return ErrInvalidBusinessQuery
	}
	if q.SortBy == "" {
		q.SortBy = "total_tokens"
	}
	if !businessPivotKnownSorts[q.SortBy] {
		return ErrInvalidBusinessQuery
	}
	q.SortOrder = strings.ToLower(strings.TrimSpace(q.SortOrder))
	if q.SortOrder == "" {
		q.SortOrder = "desc"
	}
	if q.SortOrder != "asc" && q.SortOrder != "desc" {
		return ErrInvalidBusinessQuery
	}
	if q.Limit == 0 {
		q.Limit = DefaultBusinessPivotLimit
	}
	if q.Limit < 1 || q.Limit > MaxBusinessPivotLimit {
		return ErrInvalidBusinessQuery
	}
	q.ColDim = strings.ToLower(strings.TrimSpace(q.ColDim))
	switch q.ColDim {
	case "":
		// No matrix: its shaping parameters are dropped, so one level's answer
		// is exactly the tree it always was.
		q.ColLimit, q.ColKeys = 0, nil
	default:
		if !businessPivotKnownCols[q.ColDim] || seen[q.ColDim] {
			return ErrInvalidBusinessQuery
		}
		def, max := businessPivotColBounds(q.ColDim)
		if q.ColLimit == 0 {
			q.ColLimit = def
		}
		if q.ColLimit < 1 || q.ColLimit > max {
			return ErrInvalidBusinessQuery
		}
		keys, err := businessPivotColKeyList(q.ColDim, q.ColKeys)
		if err != nil {
			return err
		}
		q.ColKeys = keys
	}
	q.Q = strings.TrimSpace(q.Q)
	if utf8.RuneCountInString(q.Q) > MaxBusinessQueryLen || !utf8.ValidString(q.Q) || strings.ContainsRune(q.Q, 0) {
		return ErrInvalidBusinessQuery
	}
	f := &q.Filter
	f.Model = strings.TrimSpace(f.Model)
	if utf8.RuneCountInString(f.Model) > MaxBusinessPivotModelLen {
		return ErrInvalidBusinessQuery
	}
	f.Day = strings.TrimSpace(f.Day)
	if f.Day != "" {
		if _, err := time.Parse("2006-01-02", f.Day); err != nil {
			return ErrInvalidBusinessQuery
		}
	}
	deptFilters := 0
	if f.DeptID > 0 {
		deptFilters++
	}
	if f.DeptSelf {
		deptFilters++
	}
	if f.DeptFallback {
		deptFilters++
	}
	if deptFilters > 1 || (f.APIKeyID > 0 && f.APIKeyNone) {
		return ErrInvalidBusinessQuery
	}
	// A filter is only meaningful for a dimension already expanded.
	ancestors := make(map[string]bool, q.Level)
	for i := 0; i < q.Level; i++ {
		ancestors[dims[i]] = true
	}
	set := map[string]bool{}
	if deptFilters > 0 {
		set[BusinessPivotDimDept] = true
	}
	if f.UserID > 0 {
		set[BusinessPivotDimUser] = true
	}
	if f.APIKeyID > 0 || f.APIKeyNone {
		set[BusinessPivotDimAPIKey] = true
	}
	if f.Model != "" {
		set[BusinessPivotDimModel] = true
	}
	if f.Day != "" {
		set[BusinessPivotDimDay] = true
	}
	for d := range set {
		if !ancestors[d] {
			return ErrInvalidBusinessQuery
		}
	}
	return nil
}

// businessPivotColKeyList normalizes the pinned columns of a matrix: trimmed,
// without blanks or duplicates, at most MaxBusinessPivotColKeys of them; a day
// column must be a date (or one of the two synthetic keys). An empty list is
// nil, the col_dim's own order.
func businessPivotColKeyList(dim string, raw []string) ([]string, error) {
	keys := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, k := range raw {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		if utf8.RuneCountInString(k) > MaxBusinessPivotColKeyLen || !utf8.ValidString(k) || strings.ContainsRune(k, 0) {
			return nil, ErrInvalidBusinessQuery
		}
		switch {
		case k == businessPivotColOther, k == businessPivotColEarlier:
		case dim == BusinessPivotDimDay:
			if _, err := time.Parse("2006-01-02", k); err != nil {
				return nil, ErrInvalidBusinessQuery
			}
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if len(keys) > MaxBusinessPivotColKeys {
		return nil, ErrInvalidBusinessQuery
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return keys, nil
}

// BusinessPivotTotals are the sums of the current parent filter: the whole
// scope of the level, never narrowed by limit or q, so a child's share stays
// anchored to its parent. NewInputTokens is the uncached and cache-written
// input, ContextReuseTokens the cache reads.
type BusinessPivotTotals struct {
	Requests            int64    `json:"requests"`
	TotalTokens         int64    `json:"total_tokens"`
	NewInputTokens      int64    `json:"new_input_tokens"`
	ContextReuseTokens  int64    `json:"context_reuse_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	Cost                float64  `json:"cost"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	AvgTokensPerRequest *float64 `json:"avg_tokens_per_request"`
	ActiveUsers         int64    `json:"active_users"`
}

// BusinessPivotItem is one node of a level. Filter is the exact parent filter
// the next level is read with: ancestors' filters plus this node's own.
type BusinessPivotItem struct {
	Key         string            `json:"key"`
	Label       string            `json:"label"`
	SubLabel    string            `json:"sub_label"`
	Dim         string            `json:"dim"`
	HasChildren bool              `json:"has_children"`
	Filter      map[string]string `json:"filter"`

	Requests            int64    `json:"requests"`
	TotalTokens         int64    `json:"total_tokens"`
	InputTokens         int64    `json:"input_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	Cost                float64  `json:"cost"`
	TokenShare          float64  `json:"token_share"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	AvgTokensPerRequest *float64 `json:"avg_tokens_per_request"`
	ActiveUsers         int64    `json:"active_users"`

	// Department rows.
	TeamID       int64    `json:"team_id"`
	TeamCode     string   `json:"team_code"`
	TotalMembers int64    `json:"total_members"`
	Penetration  *float64 `json:"penetration"`
	IsSelf       bool     `json:"is_self"`
	IsFallback   bool     `json:"is_fallback"`

	// User rows.
	NativeUserID int64  `json:"native_user_id"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	TeamName     string `json:"team_name"`

	// Key rows.
	KeyID     int64  `json:"key_id"`
	KeyName   string `json:"key_name"`
	AppName   string `json:"app_name"`
	MaskedKey string `json:"masked_key"`
	OwnerName string `json:"owner_name"`

	// Model rows.
	Model string `json:"model"`
	// Day rows.
	Date string `json:"date"`

	// Cells is the matrix row: the non-zero column cells, keyed by column key.
	// Absent without a col_dim.
	Cells map[string]BusinessPivotCell `json:"cells,omitempty"`
}

// BusinessPivotCell is one column's part of a row: the additive sums of that
// (row, column) pair and the figures derived from them. ActiveUsers is the exact
// number of accounts, never the count of requests.
type BusinessPivotCell struct {
	Requests            int64    `json:"requests"`
	TotalTokens         int64    `json:"total_tokens"`
	Cost                float64  `json:"cost"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	AvgTokensPerRequest *float64 `json:"avg_tokens_per_request"`
	ActiveUsers         int64    `json:"active_users"`
}

// BusinessPivotColumn is one column of the matrix: its key, its labels and the
// totals of the whole column, folded into it when the column is synthetic.
type BusinessPivotColumn struct {
	Key                 string   `json:"key"`
	Label               string   `json:"label"`
	SubLabel            string   `json:"sub_label"`
	IsOther             bool     `json:"is_other"`
	Requests            int64    `json:"requests"`
	TotalTokens         int64    `json:"total_tokens"`
	Cost                float64  `json:"cost"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	AvgTokensPerRequest *float64 `json:"avg_tokens_per_request"`
	ActiveUsers         int64    `json:"active_users"`
}

// BusinessPivotResult is the answer of one level.
type BusinessPivotResult struct {
	Window    BusinessWindow      `json:"window"`
	Timezone  string              `json:"timezone"`
	Dims      []string            `json:"dims"`
	Level     int                 `json:"level"`
	Dim       string              `json:"dim"`
	Totals    BusinessPivotTotals `json:"totals"`
	TotalRows int                 `json:"total_rows"`
	Truncated bool                `json:"truncated"`
	Items     []BusinessPivotItem `json:"items"`

	// The matrix: absent when the level has no col_dim.
	ColDim        string                `json:"col_dim,omitempty"`
	Columns       []BusinessPivotColumn `json:"columns,omitempty"`
	ColsTruncated bool                  `json:"cols_truncated,omitempty"`
	TotalCols     int                   `json:"total_cols,omitempty"`
}

// businessPivotSums are the additive primitives one node (or the totals) sums.
type businessPivotSums struct {
	requests      int64
	input         int64
	cacheCreation int64
	cacheRead     int64
	output        int64
	cost          float64
}

func (s *businessPivotSums) add(o businessPivotSums) {
	s.requests += o.requests
	s.input += o.input
	s.cacheCreation += o.cacheCreation
	s.cacheRead += o.cacheRead
	s.output += o.output
	s.cost += o.cost
}

func (s businessPivotSums) tokens() int64 {
	return s.input + s.cacheCreation + s.cacheRead + s.output
}

// businessPivotSumCols are the summed columns of a level, in the order the scan
// reads them.
const businessPivotSumCols = `COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0),
       COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.output_tokens), 0),
       ` + businessCostSum

// businessPivotNode is one child of a level while it is built: its key and
// labels, its additive sums and its exact distinct-user count.
type businessPivotNode struct {
	key      string
	label    string
	subLabel string
	match    string
	filter   map[string]string
	sums     businessPivotSums
	active   int64

	teamID       int64
	teamCode     string
	totalMembers int64
	isSelf       bool
	isFallback   bool

	nativeUserID int64
	displayName  string
	email        string
	teamName     string

	keyID     int64
	keyName   string
	appName   string
	maskedKey string
	ownerName string

	model string
	date  string

	// cells is the matrix row of a level read with a col_dim, keyed by the
	// column key; nil otherwise.
	cells map[string]*businessPivotCell
}

// BusinessPivotSnapshot is one level read before the request's sort, keyword and
// limit: what the 30 s dashboard cache holds under the "biz:" prefix, so
// re-sorting, searching and paging cost no SQL.
type BusinessPivotSnapshot struct {
	Window BusinessWindow
	Dims   []string
	Level  int
	Dim    string
	Totals BusinessPivotTotals

	nodes []businessPivotNode

	// The matrix of a level read with a col_dim, empty otherwise: every real
	// column before col_limit and col_keys fold it, and the nodes' cells.
	ColDim string
	cols   []businessPivotColumn
}

// BusinessPivotSnapshot reads one level of the tree: a team scope is verified
// first (domain.ErrNotFound outside the actor's path) and every read is one
// transaction under DashboardQueryTimeout.
func (s *Service) BusinessPivotSnapshot(ctx context.Context, sc BusinessScope, w BusinessWindow, q BusinessPivotQuery) (*BusinessPivotSnapshot, error) {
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
	snap := &BusinessPivotSnapshot{
		Window: w,
		Dims:   append([]string(nil), q.Dims...),
		Level:  q.Level,
		Dim:    q.Dims[q.Level],
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return businessPivotRead(ctx, tx, bs, w, q, snap)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business pivot: %w", err)
	}
	return snap, nil
}

// businessPivotRead reads one level in one transaction.
func businessPivotRead(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessPivotQuery, snap *BusinessPivotSnapshot) error {
	members, memberList, err := businessMemberRows(ctx, tx, bs)
	if err != nil {
		return err
	}
	scopeUserIDs := businessScopeUserIDs(bs, memberList)

	var teams []businessTeam
	var root *businessTeam
	if businessPivotNeedsTeams(q) {
		if teams, root, err = businessTeams(ctx, tx, bs); err != nil {
			return err
		}
	}

	a := newSQLArgs(w.Start, w.effectiveEnd())
	conds := []string{businessWindowCond}
	if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	conds = businessPivotParentConds(conds, a, q.Filter, memberList, teams, root, w)

	if q.ColDim != "" {
		return businessPivotMatrixRead(ctx, tx, w, q, snap, members, memberList, teams, root, businessWhere(conds...), a)
	}

	nodes, active, totals, err := businessPivotScan(ctx, tx, a, businessWhere(conds...), q, w, members, memberList, teams, root)
	if err != nil {
		return err
	}
	if err = businessPivotLabels(ctx, tx, members, snap.Dim, nodes); err != nil {
		return err
	}
	totals.ActiveUsers = int64(len(active))
	snap.nodes = nodes
	snap.Totals = totals
	return nil
}

// businessPivotNeedsTeams reports whether this level reads the team tree: the
// department is the expanded dimension, one of its ancestors, or the matrix's
// column dimension.
func businessPivotNeedsTeams(q BusinessPivotQuery) bool {
	if q.ColDim == BusinessPivotDimDept {
		return true
	}
	for i := 0; i <= q.Level && i < len(q.Dims); i++ {
		if q.Dims[i] == BusinessPivotDimDept {
			return true
		}
	}
	return false
}

// businessPivotParentConds appends the SQL predicates of the filters already
// chosen (the levels above). A department filter resolves to the listed members
// of that bucket; a team outside the view root matches nothing.
func businessPivotParentConds(conds []string, a *sqlArgs, f BusinessPivotFilter, memberList []*businessMember, teams []businessTeam, root *businessTeam, w BusinessWindow) []string {
	switch {
	case f.DeptID > 0:
		conds = appendBusinessPivotUserIDs(conds, a, businessPivotListedUnder(teams, memberList, f.DeptID))
	case f.DeptSelf:
		if root == nil {
			conds = append(conds, "FALSE")
		} else {
			conds = appendBusinessPivotUserIDs(conds, a, businessPivotListedOfTeam(memberList, root.ID))
		}
	case f.DeptFallback:
		listed := businessPivotListedIDs(memberList)
		if len(listed) > 0 {
			conds = append(conds, `NOT (ul.user_id = ANY(`+a.param(pq.Array(listed))+`::bigint[]))`)
		}
	}
	if f.UserID > 0 {
		conds = append(conds, `ul.user_id = `+a.param(f.UserID))
	}
	switch {
	case f.APIKeyID > 0:
		conds = append(conds, `COALESCE(ul.api_key_id, 0) = `+a.param(f.APIKeyID))
	case f.APIKeyNone:
		conds = append(conds, `COALESCE(ul.api_key_id, 0) = 0`)
	}
	if f.Model != "" {
		conds = append(conds, `ul.model = `+a.param(f.Model))
	}
	if f.Day != "" {
		start, end := businessPivotDayBounds(f.Day, w)
		if !start.Before(end) {
			conds = append(conds, "FALSE")
		} else {
			conds = append(conds, `ul.created_at >= `+a.param(start)+` AND ul.created_at < `+a.param(end))
		}
	}
	return conds
}

// appendBusinessPivotUserIDs limits the scan to the given native user ids;
// an empty set matches nothing.
func appendBusinessPivotUserIDs(conds []string, a *sqlArgs, ids []int64) []string {
	if len(ids) == 0 {
		return append(conds, "FALSE")
	}
	return append(conds, `ul.user_id = ANY(`+a.param(pq.Array(ids))+`::bigint[])`)
}

// businessPivotListedIDs are the native user ids of every onboarded member of
// the scope, the complement of the department fallback.
func businessPivotListedIDs(memberList []*businessMember) []int64 {
	ids := make([]int64, 0, len(memberList))
	for _, m := range memberList {
		if m.listed {
			ids = append(ids, m.nativeUserID)
		}
	}
	return ids
}

// businessPivotListedOfTeam is the onboarded member ids of one team.
func businessPivotListedOfTeam(memberList []*businessMember, teamID int64) []int64 {
	ids := make([]int64, 0, len(memberList))
	for _, m := range memberList {
		if m.listed && m.teamID == teamID {
			ids = append(ids, m.nativeUserID)
		}
	}
	return ids
}

// businessPivotListedUnder is the onboarded member ids of a team's subtree; a
// team outside the view root yields no id.
func businessPivotListedUnder(teams []businessTeam, memberList []*businessMember, teamID int64) []int64 {
	var path string
	for i := range teams {
		if teams[i].ID == teamID {
			path = teams[i].Path
			break
		}
	}
	if path == "" {
		return nil
	}
	ids := make([]int64, 0, len(memberList))
	for _, m := range memberList {
		if m.listed && strings.HasPrefix(m.path, path) {
			ids = append(ids, m.nativeUserID)
		}
	}
	return ids
}

// businessPivotDayBounds is [day, day+1) in the window's zone intersected with
// the window's effective end; an empty range matches nothing.
func businessPivotDayBounds(day string, w BusinessWindow) (time.Time, time.Time) {
	loc := w.Location()
	start, err := time.ParseInLocation("2006-01-02", day, loc)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	end := start.AddDate(0, 0, 1)
	if start.Before(w.Start) {
		start = w.Start
	}
	if end.After(w.effectiveEnd()) {
		end = w.effectiveEnd()
	}
	return start, end
}

// businessPivotScan is the one scan of a level: the target dimension and the
// usage row's user, summed. The totals and the exact distinct-user set come from
// the same rows. The day level groups its sums by the day alone and counts the
// distinct users in a second, narrow pass: (day, user) with the sums attached
// overflows work_mem=4MB at 93d and spills, while the day-only sum and the
// (day, user) distinct count both fit.
func businessPivotScan(ctx context.Context, tx *sql.Tx, a *sqlArgs, where string, q BusinessPivotQuery, w BusinessWindow, members map[int64]*businessMember, memberList []*businessMember, teams []businessTeam, root *businessTeam) ([]businessPivotNode, map[int64]struct{}, BusinessPivotTotals, error) {
	dim := q.Dims[q.Level]
	const fallbackKey = businessPivotFallbackKey
	active := map[int64]struct{}{}
	var totals businessPivotSums
	nodes := map[string]*businessPivotNode{}
	order := make([]string, 0)

	ensure := func(key string) *businessPivotNode {
		if n := nodes[key]; n != nil {
			return n
		}
		n := &businessPivotNode{key: key, filter: map[string]string{}}
		nodes[key] = n
		order = append(order, key)
		return n
	}

	// Department nodes are seeded from the team tree when no parent filter
	// narrows the level, so a staffed team with no usage yet is listed too (the
	// low-penetration view the board already shows). Under a drilled parent only
	// the departments that appear in its usage are nodes.
	bucketOfTeam := map[int64]string{}
	membersByBucket := map[string]int64{}
	teamByBucket := map[string]*businessTeam{}
	var seedDept func(bucket string) *businessPivotNode
	if dim == BusinessPivotDimDept && root != nil {
		for i := range teams {
			bucket := businessDeptBucket(root.Path, teams[i].Path)
			bucketOfTeam[teams[i].ID] = bucket
			if _, ok := teamByBucket[bucket]; !ok {
				teamByBucket[bucket] = &teams[i]
			}
		}
		for _, m := range memberList {
			if m.listed {
				membersByBucket[bucketOfTeam[m.teamID]]++
			}
		}
		seedDept = func(bucket string) *businessPivotNode {
			n := ensure(bucket)
			if t := teamByBucket[bucket]; t != nil {
				n.teamID, n.teamCode = t.ID, t.Code
				n.label, n.subLabel = t.Name, t.Code
				if bucket == root.Path {
					n.isSelf = true
					n.key = "self"
				} else {
					n.key = strconv.FormatInt(t.ID, 10)
				}
			}
			n.totalMembers = membersByBucket[bucket]
			return n
		}
		if len(businessPivotBaseFilter(q.Filter)) == 0 {
			for bucket := range teamByBucket {
				seedDept(bucket)
			}
		}
	}

	if dim == BusinessPivotDimDay {
		keyExpr := businessPivotKeyExpr(dim, a, w)
		sums := `SELECT ` + keyExpr + `, ` + businessPivotSumCols + `
FROM usage_logs ul` + where + `
GROUP BY 1`
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				key             string
				requests        int64
				in, cc, cr, out int64
				cost            float64
			)
			if err := rows.Scan(&key, &requests, &in, &cc, &cr, &out, &cost); err != nil {
				return err
			}
			row := businessPivotSums{requests: requests, input: in, cacheCreation: cc, cacheRead: cr, output: out, cost: cost}
			totals.add(row)
			n := ensure(key)
			n.date = key
			n.sums.add(row)
			return nil
		}, sums, a.args...)
		if err != nil {
			return nil, nil, BusinessPivotTotals{}, err
		}
		// The distinct users of each day: (day, user) without the sums.
		users := `SELECT ` + keyExpr + `, ul.user_id
FROM usage_logs ul` + where + `
GROUP BY 1, 2`
		err = eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				key string
				uid int64
			)
			if err := rows.Scan(&key, &uid); err != nil {
				return err
			}
			active[uid] = struct{}{}
			if n := nodes[key]; n != nil {
				n.active++
			}
			return nil
		}, users, a.args...)
		if err != nil {
			return nil, nil, BusinessPivotTotals{}, err
		}
		return businessPivotFinish(dim, nodes, order, totals, active, q)
	}

	query := `SELECT ` + businessPivotKeyExpr(dim, a, w) + `, ul.user_id,
       ` + businessPivotSumCols + `
FROM usage_logs ul` + where + `
GROUP BY 1, 2`
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			key             string
			uid             int64
			requests        int64
			in, cc, cr, out int64
			cost            float64
		)
		if err := rows.Scan(&key, &uid, &requests, &in, &cc, &cr, &out, &cost); err != nil {
			return err
		}
		row := businessPivotSums{requests: requests, input: in, cacheCreation: cc, cacheRead: cr, output: out, cost: cost}
		totals.add(row)
		active[uid] = struct{}{}

		var n *businessPivotNode
		if dim == BusinessPivotDimDept {
			if m := members[uid]; m != nil && m.listed {
				if bucket, ok := bucketOfTeam[m.teamID]; ok {
					if n = nodes[bucket]; n == nil && seedDept != nil {
						n = seedDept(bucket)
					}
				}
			}
			if n == nil {
				n = ensure(fallbackKey)
				n.isFallback = true
				n.key = "fallback"
			}
		} else {
			n = ensure(key)
			switch dim {
			case BusinessPivotDimUser:
				n.nativeUserID = uid
			case BusinessPivotDimAPIKey:
				n.keyID, _ = strconv.ParseInt(key, 10, 64)
			case BusinessPivotDimModel:
				n.model = key
			}
		}
		n.sums.add(row)
		n.active++
		return nil
	}, query, a.args...)
	if err != nil {
		return nil, nil, BusinessPivotTotals{}, err
	}
	return businessPivotFinish(dim, nodes, order, totals, active, q)
}

// businessPivotFinish keeps the used nodes, attaches the exact parent filter of
// each and derives the totals: the department level drops staffed-but-unused
// rows only when they carry neither a member nor usage.
func businessPivotFinish(dim string, nodes map[string]*businessPivotNode, order []string, totals businessPivotSums, active map[int64]struct{}, q BusinessPivotQuery) ([]businessPivotNode, map[int64]struct{}, BusinessPivotTotals, error) {
	out := make([]businessPivotNode, 0, len(nodes))
	for _, key := range order {
		n := nodes[key]
		if n == nil {
			continue
		}
		if dim == BusinessPivotDimDept {
			if n.isFallback {
				if n.sums.requests == 0 && n.sums.tokens() == 0 {
					continue
				}
			} else if n.totalMembers == 0 && n.sums.requests == 0 && n.sums.tokens() == 0 {
				continue
			}
		}
		out = append(out, *n)
	}

	// The parent filters in force, copied into every node so the next level is
	// read with the exact path the caller clicked.
	base := businessPivotBaseFilter(q.Filter)
	for i := range out {
		n := &out[i]
		if n.filter == nil {
			n.filter = map[string]string{}
		}
		for k, v := range base {
			if _, ok := n.filter[k]; !ok {
				n.filter[k] = v
			}
		}
		for k, v := range businessPivotNodeFilter(dim, n) {
			n.filter[k] = v
		}
	}

	t := BusinessPivotTotals{
		Requests:            totals.requests,
		TotalTokens:         totals.tokens(),
		NewInputTokens:      totals.input + totals.cacheCreation,
		ContextReuseTokens:  totals.cacheRead,
		OutputTokens:        totals.output,
		Cost:                totals.cost,
		ContextReuseRate:    businessRatio(totals.cacheRead, totals.input+totals.cacheCreation+totals.cacheRead),
		AvgTokensPerRequest: businessRatio(totals.tokens(), totals.requests),
	}
	return out, active, t, nil
}

// businessPivotKeyExpr is the target dimension's grouping expression, always a
// text. The department level groups by the user alone (its rows are rolled up by
// team path in Go).
func businessPivotKeyExpr(dim string, a *sqlArgs, w BusinessWindow) string {
	switch dim {
	case BusinessPivotDimUser:
		return `ul.user_id::text`
	case BusinessPivotDimAPIKey:
		return `COALESCE(ul.api_key_id, 0)::text`
	case BusinessPivotDimModel:
		return `COALESCE(ul.model, '')`
	case BusinessPivotDimDay:
		return `((ul.created_at AT TIME ZONE ` + a.param(w.Location().String()) + `)::date)::text`
	}
	return `'0'`
}

// businessPivotBaseFilter is the exact filter of the levels already expanded,
// as the parent filter object of a node.
func businessPivotBaseFilter(f BusinessPivotFilter) map[string]string {
	out := map[string]string{}
	switch {
	case f.DeptID > 0:
		out["dept_id"] = strconv.FormatInt(f.DeptID, 10)
	case f.DeptSelf:
		out["dept_self"] = "1"
	case f.DeptFallback:
		out["dept_fallback"] = "1"
	}
	if f.UserID > 0 {
		out["user_id"] = strconv.FormatInt(f.UserID, 10)
	}
	switch {
	case f.APIKeyID > 0:
		out["api_key_id"] = strconv.FormatInt(f.APIKeyID, 10)
	case f.APIKeyNone:
		out["api_key_none"] = "1"
	}
	if f.Model != "" {
		out["model"] = f.Model
	}
	if f.Day != "" {
		out["day"] = f.Day
	}
	return out
}

// businessPivotNodeFilter is a node's own filter parameter.
func businessPivotNodeFilter(dim string, n *businessPivotNode) map[string]string {
	switch dim {
	case BusinessPivotDimDept:
		switch {
		case n.isFallback:
			return map[string]string{"dept_fallback": "1"}
		case n.isSelf:
			return map[string]string{"dept_self": "1"}
		}
		return map[string]string{"dept_id": strconv.FormatInt(n.teamID, 10)}
	case BusinessPivotDimUser:
		return map[string]string{"user_id": strconv.FormatInt(n.nativeUserID, 10)}
	case BusinessPivotDimAPIKey:
		if n.keyID > 0 {
			return map[string]string{"api_key_id": strconv.FormatInt(n.keyID, 10)}
		}
		return map[string]string{"api_key_none": "1"}
	case BusinessPivotDimModel:
		return map[string]string{"model": n.model}
	case BusinessPivotDimDay:
		return map[string]string{"day": n.date}
	}
	return nil
}

// businessPivotLabels resolves the display fields of the scanned nodes from the
// member rows, the key labels and the upstream addresses: small reads, never of
// usage_logs.
func businessPivotLabels(ctx context.Context, tx *sql.Tx, members map[int64]*businessMember, dim string, nodes []businessPivotNode) error {
	switch dim {
	case BusinessPivotDimDept:
		for i := range nodes {
			n := &nodes[i]
			if n.isFallback {
				n.label, n.subLabel, n.match = "", "", ""
				continue
			}
			n.match = n.label + " " + n.subLabel
		}
	case BusinessPivotDimUser:
		var missing []int64
		for i := range nodes {
			n := &nodes[i]
			if m := members[n.nativeUserID]; m != nil {
				n.displayName = m.name()
				n.email = m.email()
				n.teamName = m.teamName
				n.isFallback = !m.listed
				continue
			}
			n.isFallback = true
			missing = append(missing, n.nativeUserID)
		}
		upstream, err := businessPivotUpstreamEmails(ctx, tx, missing)
		if err != nil {
			return err
		}
		for i := range nodes {
			n := &nodes[i]
			if n.email == "" {
				n.email = upstream[n.nativeUserID]
			}
			n.label = n.displayName
			if n.label == "" {
				n.label = n.email
			}
			n.subLabel = n.email
			n.match = n.displayName + " " + n.email + " " + n.teamName
		}
	case BusinessPivotDimAPIKey:
		keyIDs := make([]int64, 0, len(nodes))
		for i := range nodes {
			if nodes[i].keyID > 0 {
				keyIDs = append(keyIDs, nodes[i].keyID)
			}
		}
		metas, err := businessKeyMetaRows(ctx, tx, &businessScope{platform: true}, keyIDs)
		if err != nil {
			return err
		}
		for i := range nodes {
			n := &nodes[i]
			if m := metas[n.keyID]; m != nil {
				n.keyName, n.appName, n.maskedKey = m.name, m.appName, m.masked
				n.ownerName = m.ownerName
				if n.ownerName == "" {
					n.ownerName = m.ownerEmail
				}
				n.teamName = m.teamName
			}
			n.label = n.keyName
			n.subLabel = n.maskedKey
			n.match = n.keyName + " " + n.appName + " " + n.ownerName
		}
	case BusinessPivotDimModel:
		for i := range nodes {
			nodes[i].label = nodes[i].model
			nodes[i].match = nodes[i].model
		}
	case BusinessPivotDimDay:
		for i := range nodes {
			nodes[i].label = nodes[i].date
			nodes[i].match = nodes[i].date
		}
	}
	return nil
}

// businessPivotUpstreamEmails reads the upstream addresses of the accounts that
// hold no member row, the label the user level shows for them.
func businessPivotUpstreamEmails(ctx context.Context, tx *sql.Tx, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	a := &sqlArgs{}
	list := a.param(pq.Array(ids))
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			id    int64
			email string
		)
		if err := rows.Scan(&id, &email); err != nil {
			return err
		}
		out[id] = email
		return nil
	}, `SELECT id, COALESCE(email, '') FROM gatex_gateway_users WHERE id = ANY(`+list+`::bigint[])`, a.args...)
	return out, err
}

// ShapeBusinessPivot turns one cached level into the answer of one request:
// the keyword, the order and the limit. It reads the snapshot without changing
// it, so one cached level answers many requests. q must be normalized.
func ShapeBusinessPivot(snap *BusinessPivotSnapshot, q BusinessPivotQuery) *BusinessPivotResult {
	res := &BusinessPivotResult{
		Window:   snap.Window,
		Timezone: snap.Window.Location().String(),
		Dims:     append([]string(nil), snap.Dims...),
		Level:    snap.Level,
		Dim:      snap.Dim,
		Totals:   snap.Totals,
		Items:    []BusinessPivotItem{},
	}
	nodes := make([]businessPivotNode, len(snap.nodes))
	copy(nodes, snap.nodes)
	if q.Q != "" {
		keyword := strings.ToLower(q.Q)
		kept := nodes[:0]
		for _, n := range nodes {
			if strings.Contains(strings.ToLower(n.match), keyword) {
				kept = append(kept, n)
			}
		}
		nodes = kept
	}
	businessPivotSort(nodes, q.SortBy, q.SortOrder)
	res.TotalRows = len(nodes)
	if res.TotalRows > q.Limit {
		res.Truncated = true
		nodes = nodes[:q.Limit]
	}
	cols, colsTruncated := businessPivotShapeCols(snap, q)
	res.ColDim = snap.ColDim
	if len(cols) > 0 {
		res.Columns = businessPivotColumnItems(snap, cols)
		res.ColsTruncated = colsTruncated
		res.TotalCols = len(snap.cols)
	}
	hasChildren := snap.Level < len(snap.Dims)-1
	for i := range nodes {
		item := businessPivotItem(snap.Dim, &nodes[i], snap.Totals.TotalTokens, hasChildren)
		if len(cols) > 0 {
			item.Cells = businessPivotItemCells(&nodes[i], cols)
		}
		res.Items = append(res.Items, item)
	}
	return res
}

// businessPivotItem is the DTO of one node.
func businessPivotItem(dim string, n *businessPivotNode, whole int64, hasChildren bool) BusinessPivotItem {
	total := n.sums.tokens()
	out := BusinessPivotItem{
		Key:                 n.key,
		Label:               n.label,
		SubLabel:            n.subLabel,
		Dim:                 dim,
		HasChildren:         hasChildren,
		Filter:              n.filter,
		Requests:            n.sums.requests,
		TotalTokens:         total,
		InputTokens:         n.sums.input,
		CacheCreationTokens: n.sums.cacheCreation,
		CacheReadTokens:     n.sums.cacheRead,
		OutputTokens:        n.sums.output,
		Cost:                n.sums.cost,
		TokenShare:          businessShare(total, whole),
		ContextReuseRate:    businessRatio(n.sums.cacheRead, n.sums.input+n.sums.cacheCreation+n.sums.cacheRead),
		AvgTokensPerRequest: businessRatio(total, n.sums.requests),
		ActiveUsers:         n.active,
	}
	switch dim {
	case BusinessPivotDimDept:
		out.TeamID = n.teamID
		out.TeamCode = n.teamCode
		out.TotalMembers = n.totalMembers
		out.Penetration = businessRatio(n.active, n.totalMembers)
		out.IsSelf = n.isSelf
		out.IsFallback = n.isFallback
	case BusinessPivotDimUser:
		out.NativeUserID = n.nativeUserID
		out.DisplayName = n.displayName
		out.Email = n.email
		out.TeamName = n.teamName
		out.IsFallback = n.isFallback
	case BusinessPivotDimAPIKey:
		out.KeyID = n.keyID
		out.KeyName = n.keyName
		out.AppName = n.appName
		out.MaskedKey = n.maskedKey
		out.OwnerName = n.ownerName
		out.TeamName = n.teamName
	case BusinessPivotDimModel:
		out.Model = n.model
	case BusinessPivotDimDay:
		out.Date = n.date
	}
	return out
}

// businessPivotSort orders one level: nulls last in both directions for the
// ratios, with a stable tiebreak so two nodes never swap places.
func businessPivotSort(nodes []businessPivotNode, sortBy, order string) {
	asc := order == "asc"
	less := func(a, b *businessPivotNode) bool {
		switch sortBy {
		case "requests":
			if a.sums.requests != b.sums.requests {
				return pickInt(asc, a.sums.requests, b.sums.requests)
			}
		case "cost":
			if a.sums.cost != b.sums.cost {
				return pickFloat(asc, a.sums.cost, b.sums.cost)
			}
		case "context_reuse_rate":
			if c, ok := pickRatio(asc, businessRatio(a.sums.cacheRead, a.sums.input+a.sums.cacheCreation+a.sums.cacheRead),
				businessRatio(b.sums.cacheRead, b.sums.input+b.sums.cacheCreation+b.sums.cacheRead)); ok {
				return c
			}
		case "avg_tokens_per_request":
			if c, ok := pickRatio(asc, businessRatio(a.sums.tokens(), a.sums.requests), businessRatio(b.sums.tokens(), b.sums.requests)); ok {
				return c
			}
		case "active_users":
			if a.active != b.active {
				return pickInt(asc, a.active, b.active)
			}
		case "label":
			if la, lb := strings.ToLower(a.label), strings.ToLower(b.label); la != lb {
				if asc {
					return la < lb
				}
				return la > lb
			}
		default: // total_tokens
			if a.sums.tokens() != b.sums.tokens() {
				return pickInt(asc, a.sums.tokens(), b.sums.tokens())
			}
		}
		if a.sums.tokens() != b.sums.tokens() {
			return a.sums.tokens() > b.sums.tokens()
		}
		if a.sums.requests != b.sums.requests {
			return a.sums.requests > b.sums.requests
		}
		return a.key < b.key
	}
	sort.SliceStable(nodes, func(i, j int) bool { return less(&nodes[i], &nodes[j]) })
}

// pickInt is a strict ordering; equal values fall through to the tiebreak.
func pickInt(asc bool, a, b int64) bool {
	if asc {
		return a < b
	}
	return a > b
}

func pickFloat(asc bool, a, b float64) bool {
	if asc {
		return a < b
	}
	return a > b
}

// pickRatio orders two nullable ratios with nulls last in both directions; ok
// is false when they are equal (the tiebreak follows).
func pickRatio(asc bool, a, b *float64) (bool, bool) {
	switch {
	case a == nil && b == nil:
		return false, false
	case a == nil:
		return false, true
	case b == nil:
		return true, true
	case *a == *b:
		return false, false
	case asc:
		return *a < *b, true
	}
	return *a > *b, true
}
