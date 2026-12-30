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

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// Multi-level tree pivot of the operations report (#167, ex-#152): one read per
// expanded level instead of one GROUP BY over all six dimensions, which at
// work_mem=4MB spilled to disk on the 600k-row baseline. The caller picks 1..6
// distinct dimensions (day, dept, user, api_key, model, task_category) and the
// level being expanded; the parents are given as exact filters and the children
// of that level are returned with their totals, sorted and limited.
//
// The figures are the shared semantics of business_metrics.go: every node and
// the level's totals carry the same metric set, derived from summed components
// (Kimball additivity), so a parent equals the sum of its children and no column
// is an average of averages. The experience figures follow #166: the pivot
// reports the additive mean of the censored TTFT (ttft_ms over ttft_samples) and
// the token-weighted output rate, keeping the aggregation a pure HashAggregate;
// the P50/P90 of the summary and the activity series would make it a sorted
// aggregate (30-34MB spill, +0.4-0.5s at 30-93 days).
//
// A department node is a direct child team of the view root with its subtree
// rolled up, the root's own members (is_self) or the usage no onboarded member
// row owns (is_fallback). The business category is a left join to
// gatex_response_ids.task_macro, read only when the hierarchy, the filters or
// the expanded level name it: unknown (no rule matched) and unlabelled (no
// response row at all) stay two distinct nodes.
//
// One scan per request. The SQL groups by the target dimension AND the usage
// row's user, so active_users is an exact count in Go without COUNT(DISTINCT)
// (which a small work_mem sorts to disk). The day level groups its sums by the
// day alone and counts the distinct users in a second, narrow pass: (day, user)
// with the sums attached overflows work_mem=4MB at 93d and spills, while the
// day-only sum and the (day, user) distinct count both fit.

// Business pivot dimensions.
const (
	BusinessPivotDimDept         = "dept"
	BusinessPivotDimUser         = "user"
	BusinessPivotDimAPIKey       = "api_key"
	BusinessPivotDimModel        = "model"
	BusinessPivotDimTaskCategory = "task_category"
	BusinessPivotDimDay          = "day"
)

// DefaultBusinessPivotLimit is the rows one level carries when limit is absent;
// MaxBusinessPivotLimit is its upper bound.
const (
	DefaultBusinessPivotLimit = 50
	MaxBusinessPivotLimit     = 200
	// MaxBusinessPivotDims is the deepest row hierarchy the pivot expands.
	MaxBusinessPivotDims = 6
	// MaxBusinessPivotSnapshotRows bounds the rows one cached level holds: a
	// level of tens of thousands of users or keys is a spreadsheet, and the 30s
	// cache keeps every row it read. Past this cap the level keeps its first
	// rows and the answer reports truncated.
	MaxBusinessPivotSnapshotRows = 5000
	// MaxBusinessPivotModelLen bounds the model filter, as the dashboard's.
	MaxBusinessPivotModelLen = 200
	// MaxBusinessPivotTaskLen bounds the task category filter (a macro key).
	MaxBusinessPivotTaskLen = 32
	// MaxBusinessPivotSlicers bounds each of the three slicer lists (#200).
	MaxBusinessPivotSlicers = 50

	// businessPivotFallbackKey is the key of the bucket holding the usage no
	// onboarded member row owns; it can never be a team path (no trailing
	// slash), and it is passed to SQL as a plain UTF-8 parameter.
	businessPivotFallbackKey = "fallback:"
	// businessPivotUnlabelled is the task category of the usage rows with no
	// gatex_response_ids row (the labeler never saw them); it is distinct from
	// tasktag.MacroUnknown, a row the rules could not classify.
	businessPivotUnlabelled = "unlabelled"

	// The two words a slicer list accepts beside a positive id (#201):
	// businessPivotPickSelf is the view root's own members, and
	// businessPivotPickFallback the usage no onboarded member row owns.
	// businessPivotPickNone is an api_key pick: the rows without a key.
	businessPivotPickSelf     = "self"
	businessPivotPickFallback = "fallback"
	businessPivotPickNone     = "none"

	// businessPivotTaskJoin resolves one usage row's macro category. It is
	// added only when a level or filter reads task_category (businessPivotJoin),
	// so the other five dimensions keep their index-only scans.
	businessPivotTaskJoin = "\nLEFT JOIN gatex_response_ids x ON x.request_id = ul.request_id"
)

// businessPivotTaskKey is the task category of a usage row: its macro label, or
// the unlabelled bucket when the response row is missing.
const businessPivotTaskKey = `COALESCE(x.task_macro, '` + businessPivotUnlabelled + `')`

// businessPivotKnownDims and businessPivotKnownSorts are the accepted values;
// the spliced text is picked from these lists, never from the request.
var businessPivotKnownDims = map[string]bool{
	BusinessPivotDimDept:         true,
	BusinessPivotDimUser:         true,
	BusinessPivotDimAPIKey:       true,
	BusinessPivotDimModel:        true,
	BusinessPivotDimTaskCategory: true,
	BusinessPivotDimDay:          true,
}

var businessPivotKnownSorts = map[string]bool{
	"total_tokens":       true,
	"prompt_tokens":      true,
	"output_tokens":      true,
	"requests":           true,
	"cost":               true,
	"context_reuse_rate": true,
	"active_users":       true,
	"isl":                true,
	"osl":                true,
	"ttft_ms":            true,
	"ttft_samples":       true,
	"output_tps":         true,
	"label":              true,
}

// businessPivotTaskMacros is the taxonomy of the business category, for the
// filter validation: a macro key of tasktag.Taxonomy, or the unlabelled bucket.
var businessPivotTaskMacros = func() map[string]bool {
	out := map[string]bool{businessPivotUnlabelled: true}
	for _, macro := range tasktag.Taxonomy {
		out[macro.Macro] = true
	}
	return out
}()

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
	// TaskCategory is a macro key of tasktag.Taxonomy, or "unlabelled".
	TaskCategory string
	// Day is a natural day (YYYY-MM-DD) in the window's zone.
	Day string
}

// businessPivotSlicers narrows the scan whatever the row hierarchy is (#200): a
// model can be sliced out even when `model` is not a dimension, which is the
// whole point of keeping the three lists apart from Dims/Level/Filter. The pivot
// and the export carry the same struct, so businessPivotSlicerConds builds the
// WHERE once.
type businessPivotSlicers struct {
	// Models are raw usage_logs.model values.
	Models []string
	// TaskCategories are macro keys of tasktag.Taxonomy, or "unlabelled".
	TaskCategories []string
	// Days are natural days (YYYY-MM-DD) in the window's zone.
	Days []string

	// DeptIDs pick departments: a positive team id (its subtree, by the current
	// membership — SCD Type 1), "self" (the view root's own members) or
	// "fallback" (the usage no onboarded member row owns). The picks are a union.
	DeptIDs []string
	// UserIDs are positive native user ids (usage_logs.user_id).
	UserIDs []string
	// APIKeyIDs are positive key ids, or "none" for the rows without a key.
	APIKeyIDs []string
}

// normalizeSlicers trims, drops the empties, dedupes preserving order and
// validates each list (ErrInvalidBusinessQuery). Normalizing twice changes
// nothing. Named apart from the queries' own normalize — not because the name
// would clash (it does not), but because the slicers are embedded, and a
// promoted q.normalize() would read as the query's own method.
func (s *businessPivotSlicers) normalizeSlicers() error {
	models, ok := normalizeBusinessSlicerValues(s.Models, func(v string) (string, bool) {
		valid := utf8.ValidString(v) && !strings.ContainsRune(v, 0) &&
			utf8.RuneCountInString(v) <= MaxBusinessPivotModelLen
		return v, valid
	})
	if !ok {
		return ErrInvalidBusinessQuery
	}
	tasks, ok := normalizeBusinessSlicerValues(s.TaskCategories, func(v string) (string, bool) {
		v = strings.ToLower(v)
		return v, utf8.RuneCountInString(v) <= MaxBusinessPivotTaskLen && businessPivotTaskMacros[v]
	})
	if !ok {
		return ErrInvalidBusinessQuery
	}
	days, ok := normalizeBusinessSlicerValues(s.Days, func(v string) (string, bool) {
		_, err := time.Parse("2006-01-02", v)
		return v, err == nil
	})
	if !ok {
		return ErrInvalidBusinessQuery
	}
	depts, ok := normalizeBusinessSlicerPicks(s.DeptIDs, businessPivotPickSelf, businessPivotPickFallback)
	if !ok {
		return ErrInvalidBusinessQuery
	}
	users, ok := normalizeBusinessSlicerPicks(s.UserIDs)
	if !ok {
		return ErrInvalidBusinessQuery
	}
	keys, ok := normalizeBusinessSlicerPicks(s.APIKeyIDs, businessPivotPickNone)
	if !ok {
		return ErrInvalidBusinessQuery
	}
	s.Models, s.TaskCategories, s.Days = models, tasks, days
	s.DeptIDs, s.UserIDs, s.APIKeyIDs = depts, users, keys
	return nil
}

// normalizeBusinessSlicerPicks is the shape of an organisation or identity
// picker: a positive id in its canonical decimal form, or one of the words the
// dimension accepts. Anything else is not a selectable value.
func normalizeBusinessSlicerPicks(raw []string, words ...string) ([]string, bool) {
	allowed := make(map[string]bool, len(words))
	for _, w := range words {
		allowed[w] = true
	}
	return normalizeBusinessSlicerValues(raw, func(v string) (string, bool) {
		v = strings.ToLower(v)
		if allowed[v] {
			return v, true
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return v, false
		}
		return strconv.FormatInt(id, 10), true
	})
}

// businessPivotPickedIDs parses the canonical ids of one picker; the words a
// picker also accepts are skipped (normalizeSlicers already validated every
// value, so a parse never fails).
func businessPivotPickedIDs(values []string) []int64 {
	out := make([]int64, 0, len(values))
	for _, v := range values {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

// businessPivotPickedKeyIDs is businessPivotPickedIDs for an api_key picker,
// where "none" is the 0 bucket of the rows without a key.
func businessPivotPickedKeyIDs(values []string) []int64 {
	out := make([]int64, 0, len(values))
	for _, v := range values {
		if v == businessPivotPickNone {
			out = append(out, 0)
			continue
		}
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

// narrowsIdentity reports whether the pickers already name the accounts (or
// their keys) of the level.
func (s *businessPivotSlicers) narrowsIdentity() bool {
	return len(s.DeptIDs) > 0 || len(s.UserIDs) > 0 || len(s.APIKeyIDs) > 0
}

// normalizeBusinessSlicerValues is the shared shape of one slicer list: the
// empties dropped, the values normalized and validated by norm, the duplicates
// removed in first-seen order, and at most MaxBusinessPivotSlicers kept.
func normalizeBusinessSlicerValues(raw []string, norm func(string) (string, bool)) ([]string, bool) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, entry := range raw {
		v := strings.TrimSpace(entry)
		if v == "" {
			continue
		}
		v, ok := norm(v)
		if !ok {
			return nil, false
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out, len(out) <= MaxBusinessPivotSlicers
}

// BusinessPivotQuery is what the caller asks of one level of the tree.
type BusinessPivotQuery struct {
	// Dims is the row hierarchy, 1..MaxBusinessPivotDims distinct dimensions.
	Dims []string
	// Level is the index of Dims being expanded, 0..len(Dims)-1.
	Level  int
	Filter BusinessPivotFilter
	// Slicers narrow the scan whatever the hierarchy is, independently of Dims,
	// Level and Filter (they are never restricted to the ancestors).
	businessPivotSlicers
	// SortBy is one of businessPivotKnownSorts; "" sorts the day level by date
	// (newest first) and every other level by total tokens.
	SortBy string
	// SortOrder is asc or desc; the default is desc.
	SortOrder string
	// Limit is 1..MaxBusinessPivotLimit; 0 takes the default.
	Limit int
	// Offset skips that many rows of the shaped level (0 is the first page). It
	// slices the cached level in memory, so it is never part of the cache key.
	Offset int
	Q      string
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
	q.SortBy = strings.ToLower(strings.TrimSpace(q.SortBy))
	if q.SortBy != "" && !businessPivotKnownSorts[q.SortBy] {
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
	if q.Offset < 0 {
		return ErrInvalidBusinessQuery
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
	f.TaskCategory = strings.ToLower(strings.TrimSpace(f.TaskCategory))
	if f.TaskCategory != "" {
		if utf8.RuneCountInString(f.TaskCategory) > MaxBusinessPivotTaskLen || !businessPivotTaskMacros[f.TaskCategory] {
			return ErrInvalidBusinessQuery
		}
	}
	f.Day = strings.TrimSpace(f.Day)
	if f.Day != "" {
		if _, err := time.Parse("2006-01-02", f.Day); err != nil {
			return ErrInvalidBusinessQuery
		}
	}
	if err := q.normalizeSlicers(); err != nil {
		return err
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
	if f.TaskCategory != "" {
		set[BusinessPivotDimTaskCategory] = true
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

// BusinessPivotTotals are the metrics of the current parent filter: the whole
// scope of the level, never narrowed by limit or q, so a child's share stays
// anchored to its parent. NewInputTokens is the uncached and cache-written
// input, ContextReuseTokens the cache reads.
type BusinessPivotTotals struct {
	Requests            int64    `json:"requests"`
	PromptTokens        int64    `json:"prompt_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	NewInputTokens      int64    `json:"new_input_tokens"`
	ContextReuseTokens  int64    `json:"context_reuse_tokens"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	ActiveUsers         int64    `json:"active_users"`
	Cost                float64  `json:"cost"`
	ISL                 *float64 `json:"isl"`
	OSL                 *float64 `json:"osl"`
	TTFTMs              *float64 `json:"ttft_ms"`
	TTFTSamples         int64    `json:"ttft_samples"`
	OutputTPS           *float64 `json:"output_tps"`
	CostPerMillionToken *float64 `json:"cost_per_million_tokens"`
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
	PromptTokens        int64    `json:"prompt_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	InputTokens         int64    `json:"input_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	Cost                float64  `json:"cost"`
	TokenShare          float64  `json:"token_share"`
	ContextReuseRate    *float64 `json:"context_reuse_rate"`
	ActiveUsers         int64    `json:"active_users"`
	ISL                 *float64 `json:"isl"`
	OSL                 *float64 `json:"osl"`
	TTFTMs              *float64 `json:"ttft_ms"`
	TTFTSamples         int64    `json:"ttft_samples"`
	OutputTPS           *float64 `json:"output_tps"`
	CostPerMillionToken *float64 `json:"cost_per_million_tokens"`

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
	// Task category rows.
	TaskCategory string `json:"task_category"`
	// Day rows.
	Date string `json:"date"`
}

// BusinessPivotResult is the answer of one level. Offset and HasMore page it:
// Offset is the requested skip, HasMore reports that the level holds rows after
// the returned page (offset + len(items) < total_rows). Truncated keeps its
// meaning: the level had more rows than the limit (or than the snapshot cap).
type BusinessPivotResult struct {
	Window    BusinessWindow      `json:"window"`
	Timezone  string              `json:"timezone"`
	Dims      []string            `json:"dims"`
	Level     int                 `json:"level"`
	Dim       string              `json:"dim"`
	Totals    BusinessPivotTotals `json:"totals"`
	TotalRows int                 `json:"total_rows"`
	Offset    int                 `json:"offset"`
	Truncated bool                `json:"truncated"`
	HasMore   bool                `json:"has_more"`
	Items     []BusinessPivotItem `json:"items"`
}

// businessPivotNode is one child of a level while it is built: its key and
// labels, its additive metrics and its exact distinct-user count.
type businessPivotNode struct {
	key      string
	label    string
	subLabel string
	match    string
	filter   map[string]string
	sums     businessMetrics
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

	model        string
	taskCategory string
	date         string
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
	// truncated reports that the level held more rows than
	// MaxBusinessPivotSnapshotRows and only the first ones were kept.
	truncated bool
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
		return businessPivotRead(ctx, tx, bs, w, q, snap, s)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: business pivot: %w", err)
	}
	return snap, nil
}

// businessPivotRead reads one level in one transaction.
func businessPivotRead(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessPivotQuery, snap *BusinessPivotSnapshot, s *Service) error {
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

	source, err := businessPivotSource(ctx, tx, bs, w, q, scopeUserIDs, memberList, teams, root, s)
	if err != nil {
		return err
	}
	nodes, active, totals, err := businessPivotScan(ctx, tx, source, q, w, members, memberList, teams, root)
	if err != nil {
		return err
	}
	// The cached level is bounded: labels are resolved only for the rows kept.
	nodes, snap.truncated = businessPivotCapSnapshot(nodes)
	if err = businessPivotLabels(ctx, tx, members, snap.Dim, nodes); err != nil {
		return err
	}
	totals.ActiveUsers = int64(len(active))
	snap.nodes = nodes
	snap.Totals = totals
	return nil
}

// pivotSource is the SQL shape of one level: the untouched raw usage_logs query,
// or the three-layer src CTE of #180 when the rollup covers part of the window.
// The node building of businessPivotScan is identical for both.
type pivotSource struct {
	// with is the leading WITH clause ("" for raw).
	with  string
	from  string
	where string
	// metrics is businessMetricSumCols or businessSrcMetricSumCols.
	metrics string
	keyExpr func(dim string) string
	// userExpr is the usage row's user id column (ul.user_id or src.user_id).
	userExpr string
	args     *sqlArgs
}

// businessPivotSource builds the read shape of one level: the src CTE when the
// switch is on and a summary covers part of the window, the raw query otherwise.
func businessPivotSource(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessPivotQuery, scopeUserIDs []int64, memberList []*businessMember, teams []businessTeam, root *businessTeam, s *Service) (pivotSource, error) {
	if s.usageRollupEnabled() {
		segs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true)
		if err != nil {
			return pivotSource{}, err
		}
		a := &sqlArgs{}
		with := businessSrcCTE(a, segs, w.Location())
		var conds []string
		if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
			conds = append(conds, c)
		}
		conds = businessPivotSrcParentConds(conds, a, q.Filter, memberList, teams, root)
		conds = businessPivotSlicerConds(conds, a, q.businessPivotSlicers, true, w, businessPivotDeptPickOf(q.businessPivotSlicers, memberList, teams, root))
		return pivotSource{
			with: with, from: "\nFROM src", where: businessWhere(conds...),
			metrics: businessSrcMetricSumCols, keyExpr: businessSrcDimExpr,
			userExpr: "src.user_id", args: a,
		}, nil
	}

	a := newSQLArgs(w.Start, w.effectiveEnd())
	conds := []string{businessWindowCond}
	if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	conds = businessPivotParentConds(conds, a, q.Filter, memberList, teams, root, w)
	conds = businessPivotSlicerConds(conds, a, q.businessPivotSlicers, false, w, businessPivotDeptPickOf(q.businessPivotSlicers, memberList, teams, root))
	return pivotSource{
		from: "\nFROM usage_logs ul" + businessPivotJoin(q), where: businessWhere(conds...),
		metrics:  businessMetricSumCols,
		keyExpr:  func(dim string) string { return businessPivotKeyExpr(dim, a, w) },
		userExpr: "ul.user_id", args: a,
	}, nil
}

// businessPivotNeedsTeams reports whether this level reads the team tree: the
// department is the expanded dimension or one of its ancestors, or a dept
// slicer has to resolve its picks to the current members (#201).
func businessPivotNeedsTeams(q BusinessPivotQuery) bool {
	if len(q.DeptIDs) > 0 {
		return true
	}
	for i := 0; i <= q.Level && i < len(q.Dims); i++ {
		if q.Dims[i] == BusinessPivotDimDept {
			return true
		}
	}
	return false
}

// businessPivotJoin is the task category's left join, or "" when neither the
// expanded level, a parent filter nor a slicer reads it.
func businessPivotJoin(q BusinessPivotQuery) string {
	if q.Filter.TaskCategory != "" || len(q.TaskCategories) > 0 {
		return businessPivotTaskJoin
	}
	for i := 0; i <= q.Level && i < len(q.Dims); i++ {
		if q.Dims[i] == BusinessPivotDimTaskCategory {
			return businessPivotTaskJoin
		}
	}
	return ""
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
	if f.TaskCategory != "" {
		conds = append(conds, businessPivotTaskKey+` = `+a.param(f.TaskCategory))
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

// businessPivotDeptPick is `dept_ids` resolved against the scope: the union of
// the picked departments' currently onboarded members, plus — when `fallback`
// is among the picks — the usage no onboarded member row owns.
type businessPivotDeptPick struct {
	ids      []int64
	listed   []int64
	fallback bool
}

// businessPivotDeptPickOf resolves the department picks with the same helpers the
// department dimension and its drill filters use, so a slicer and a drill of the
// same team always read the same accounts (SCD Type 1: the current membership).
// A picked team outside the view root contributes no id.
func businessPivotDeptPickOf(sl businessPivotSlicers, memberList []*businessMember, teams []businessTeam, root *businessTeam) businessPivotDeptPick {
	var pick businessPivotDeptPick
	if len(sl.DeptIDs) == 0 {
		return pick
	}
	seen := map[int64]bool{}
	add := func(ids []int64) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				pick.ids = append(pick.ids, id)
			}
		}
	}
	for _, raw := range sl.DeptIDs {
		switch raw {
		case businessPivotPickFallback:
			pick.fallback = true
		case businessPivotPickSelf:
			if root != nil {
				add(businessPivotListedOfTeam(memberList, root.ID))
			}
		default:
			id, _ := strconv.ParseInt(raw, 10, 64)
			add(businessPivotListedUnder(teams, memberList, id))
		}
	}
	if pick.fallback {
		pick.listed = businessPivotListedIDs(memberList)
	}
	return pick
}

// businessPivotSlicerConds appends the slicer predicates (#200, #201). They live
// in the WHERE, so the level's totals, active_users, token_share and every deeper
// level inherit them with no post-aggregation filtering. src picks the
// pre-aggregated columns of the src CTE. A picker is a union inside itself and an
// intersection with the other pickers.
func businessPivotSlicerConds(conds []string, a *sqlArgs, sl businessPivotSlicers, src bool, w BusinessWindow, dept businessPivotDeptPick) []string {
	if len(sl.Models) > 0 {
		col := "ul.model"
		if src {
			col = "src.model"
		}
		conds = append(conds, col+` = ANY(`+a.param(pq.Array(sl.Models))+`::text[])`)
	}
	if len(sl.TaskCategories) > 0 {
		col := businessPivotTaskKey // the raw row needs the task join
		if src {
			col = "src.task_macro"
		}
		conds = append(conds, col+` = ANY(`+a.param(pq.Array(sl.TaskCategories))+`::text[])`)
	}
	if len(sl.Days) > 0 {
		if src {
			// The bucket already is a local timestamp, so its date is the day.
			conds = append(conds, `(src.bucket_ts::date)::text = ANY(`+a.param(pq.Array(sl.Days))+`::text[])`)
		} else {
			// The raw row has no local date column: the OR of the per-day window
			// bounds, the same [day, day+1) the day filter uses.
			spans := make([]string, 0, len(sl.Days))
			for _, day := range sl.Days {
				start, end := businessPivotDayBounds(day, w)
				if !start.Before(end) {
					continue
				}
				spans = append(spans, `(ul.created_at >= `+a.param(start)+` AND ul.created_at < `+a.param(end)+`)`)
			}
			if len(spans) == 0 {
				conds = append(conds, "FALSE")
			} else {
				conds = append(conds, "("+strings.Join(spans, " OR ")+")")
			}
		}
	}
	// The identity pickers: the department resolves to the accounts its subtree
	// holds now, the other two are the ids themselves. Every predicate is added
	// beside the scope's own user condition, so an id outside it matches nothing.
	userCol, keyCol := "ul.user_id", `COALESCE(ul.api_key_id, 0)`
	if src {
		userCol, keyCol = "src.user_id", "src.api_key_id"
	}
	if len(sl.DeptIDs) > 0 {
		listed := func() string { return `NOT (` + userCol + ` = ANY(` + a.param(pq.Array(dept.listed)) + `::bigint[]))` }
		switch {
		case dept.fallback && len(dept.listed) == 0:
			// Every account is unlisted: the fallback pick narrows nothing.
		case dept.fallback && len(dept.ids) == 0:
			conds = append(conds, listed())
		case dept.fallback:
			conds = append(conds, `(`+userCol+` = ANY(`+a.param(pq.Array(dept.ids))+`::bigint[]) OR `+listed()+`)`)
		default:
			conds = appendBusinessPivotPickIDs(conds, userCol, a, dept.ids)
		}
	}
	if len(sl.UserIDs) > 0 {
		conds = appendBusinessPivotPickIDs(conds, userCol, a, businessPivotPickedIDs(sl.UserIDs))
	}
	if len(sl.APIKeyIDs) > 0 {
		// `none` is the bucket of the rows without a key, exactly the 0 the
		// department filter's api_key_none reads.
		conds = appendBusinessPivotPickIDs(conds, keyCol, a, businessPivotPickedKeyIDs(sl.APIKeyIDs))
	}
	return conds
}

// appendBusinessPivotPickIDs limits the scan to the given ids on col; an empty
// set matches nothing.
func appendBusinessPivotPickIDs(conds []string, col string, a *sqlArgs, ids []int64) []string {
	if len(ids) == 0 {
		return append(conds, "FALSE")
	}
	return append(conds, col+` = ANY(`+a.param(pq.Array(ids))+`::bigint[])`)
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

// businessPivotCapSnapshot bounds one level's rows: past
// MaxBusinessPivotSnapshotRows the cached level keeps its first rows and the
// answer reports truncated.
func businessPivotCapSnapshot(nodes []businessPivotNode) ([]businessPivotNode, bool) {
	if len(nodes) <= MaxBusinessPivotSnapshotRows {
		return nodes, false
	}
	return nodes[:MaxBusinessPivotSnapshotRows], true
}

// businessPivotScan is the one scan of a level: the target dimension and the
// usage row's user, summed. The totals and the exact distinct-user set come from
// the same rows. The day level groups its sums by the day alone and counts the
// distinct users in a second, narrow pass: (day, user) with the sums attached
// overflows work_mem=4MB at 93d and spills, while the day-only sum and the
// (day, user) distinct count both fit.
func businessPivotScan(ctx context.Context, tx *sql.Tx, source pivotSource, q BusinessPivotQuery, w BusinessWindow, members map[int64]*businessMember, memberList []*businessMember, teams []businessTeam, root *businessTeam) ([]businessPivotNode, map[int64]struct{}, BusinessPivotTotals, error) {
	dim := q.Dims[q.Level]
	const fallbackKey = businessPivotFallbackKey
	from := source.from
	where := source.where
	active := map[int64]struct{}{}
	var totals businessMetrics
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

	// Department nodes are seeded from the team tree when no parent filter and no
	// identity picker narrows the level, so a staffed team with no usage yet is
	// listed too (the low-penetration view the board already shows). Under a
	// drilled parent or a dept/user/key picker only the departments that appear
	// in the sliced usage are nodes (#201): a team the picker did not match is
	// not a zero row.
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
		if len(businessPivotBaseFilter(q.Filter)) == 0 && !q.narrowsIdentity() {
			for bucket := range teamByBucket {
				seedDept(bucket)
			}
		}
	}

	if dim == BusinessPivotDimDay {
		keyExpr := source.keyExpr(dim)
		sums := source.with + `SELECT ` + keyExpr + `, ` + source.metrics + from + where + `
GROUP BY 1`
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var (
				key string
				m   businessMetrics
			)
			if err := rows.Scan(append([]any{&key}, m.dest()...)...); err != nil {
				return err
			}
			totals.add(m)
			n := ensure(key)
			n.date = key
			n.sums.add(m)
			return nil
		}, sums, source.args.args...)
		if err != nil {
			return nil, nil, BusinessPivotTotals{}, err
		}
		// The distinct users of each day: (day, user) without the sums.
		users := source.with + `SELECT ` + keyExpr + `, ` + source.userExpr + from + where + `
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
		}, users, source.args.args...)
		if err != nil {
			return nil, nil, BusinessPivotTotals{}, err
		}
		return businessPivotFinish(dim, nodes, order, totals, active, q)
	}

	query := source.with + `SELECT ` + source.keyExpr(dim) + `, ` + source.userExpr + `, ` + source.metrics + from + where + `
GROUP BY 1, 2`
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			key string
			uid int64
			m   businessMetrics
		)
		if err := rows.Scan(append([]any{&key, &uid}, m.dest()...)...); err != nil {
			return err
		}
		totals.add(m)
		active[uid] = struct{}{}

		var n *businessPivotNode
		if dim == BusinessPivotDimDept {
			if mb := members[uid]; mb != nil && mb.listed {
				if bucket, ok := bucketOfTeam[mb.teamID]; ok {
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
			case BusinessPivotDimTaskCategory:
				n.taskCategory = key
			}
		}
		n.sums.add(m)
		n.active++
		return nil
	}, query, source.args.args...)
	if err != nil {
		return nil, nil, BusinessPivotTotals{}, err
	}
	return businessPivotFinish(dim, nodes, order, totals, active, q)
}

// businessPivotFinish keeps the used nodes, attaches the exact parent filter of
// each and derives the totals: the department level drops staffed-but-unused
// rows only when they carry neither a member nor usage.
func businessPivotFinish(dim string, nodes map[string]*businessPivotNode, order []string, totals businessMetrics, active map[int64]struct{}, q BusinessPivotQuery) ([]businessPivotNode, map[int64]struct{}, BusinessPivotTotals, error) {
	out := make([]businessPivotNode, 0, len(nodes))
	for _, key := range order {
		n := nodes[key]
		if n == nil {
			continue
		}
		if dim == BusinessPivotDimDept {
			if n.isFallback {
				if n.sums.requests == 0 && n.sums.totalTokens() == 0 {
					continue
				}
			} else if n.totalMembers == 0 && n.sums.requests == 0 && n.sums.totalTokens() == 0 {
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
		PromptTokens:        totals.promptTokens(),
		OutputTokens:        totals.output,
		TotalTokens:         totals.totalTokens(),
		NewInputTokens:      totals.newInputTokens(),
		ContextReuseTokens:  totals.cacheRead,
		Cost:                totals.cost,
		ContextReuseRate:    totals.contextReuseRate(),
		ISL:                 totals.isl(),
		OSL:                 totals.osl(),
		TTFTMs:              totals.ttftMs(),
		TTFTSamples:         totals.ttftSamples,
		OutputTPS:           totals.outputTPS(),
		CostPerMillionToken: totals.costPerMillionTokens(),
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
	case BusinessPivotDimTaskCategory:
		return businessPivotTaskKey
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
	if f.TaskCategory != "" {
		out["task_category"] = f.TaskCategory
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
	case BusinessPivotDimTaskCategory:
		return map[string]string{"task_category": n.taskCategory}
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
	case BusinessPivotDimTaskCategory:
		for i := range nodes {
			nodes[i].label = nodes[i].taskCategory
			nodes[i].match = nodes[i].taskCategory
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
		Offset:   q.Offset,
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
	businessPivotSort(nodes, snap.Dim, q.SortBy, q.SortOrder)
	res.TotalRows = len(nodes)
	res.Truncated = snap.truncated || res.TotalRows > q.Limit
	// The page is a slice of the cached level, never another read: offset is not
	// part of the cache key (limit, sort, keyword and q are not either).
	start := q.Offset
	if start > len(nodes) {
		start = len(nodes)
	}
	end := start + q.Limit
	if end > len(nodes) {
		end = len(nodes)
	}
	nodes = nodes[start:end]
	res.HasMore = end < res.TotalRows
	hasChildren := snap.Level < len(snap.Dims)-1
	for i := range nodes {
		res.Items = append(res.Items, businessPivotItem(snap.Dim, &nodes[i], snap.Totals.TotalTokens, hasChildren))
	}
	return res
}

// businessPivotItem is the DTO of one node.
func businessPivotItem(dim string, n *businessPivotNode, whole int64, hasChildren bool) BusinessPivotItem {
	out := BusinessPivotItem{
		Key:                 n.key,
		Label:               n.label,
		SubLabel:            n.subLabel,
		Dim:                 dim,
		HasChildren:         hasChildren,
		Filter:              n.filter,
		Requests:            n.sums.requests,
		PromptTokens:        n.sums.promptTokens(),
		OutputTokens:        n.sums.output,
		TotalTokens:         n.sums.totalTokens(),
		InputTokens:         n.sums.input,
		CacheCreationTokens: n.sums.cacheCreation,
		CacheReadTokens:     n.sums.cacheRead,
		Cost:                n.sums.cost,
		TokenShare:          businessShare(n.sums.totalTokens(), whole),
		ContextReuseRate:    n.sums.contextReuseRate(),
		ActiveUsers:         n.active,
		ISL:                 n.sums.isl(),
		OSL:                 n.sums.osl(),
		TTFTMs:              n.sums.ttftMs(),
		TTFTSamples:         n.sums.ttftSamples,
		OutputTPS:           n.sums.outputTPS(),
		CostPerMillionToken: n.sums.costPerMillionTokens(),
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
	case BusinessPivotDimTaskCategory:
		out.TaskCategory = n.taskCategory
	case BusinessPivotDimDay:
		out.Date = n.date
	}
	return out
}

// businessPivotSort orders one level: nulls last in both directions for the
// ratios, with a stable tiebreak so two nodes never swap places. Without an
// explicit sort the day level is newest first (the trend chart reads top-down)
// and every other level by total tokens.
func businessPivotSort(nodes []businessPivotNode, dim, sortBy, order string) {
	if sortBy == "" && dim == BusinessPivotDimDay {
		sort.SliceStable(nodes, func(i, j int) bool {
			if nodes[i].date != nodes[j].date {
				return nodes[i].date > nodes[j].date
			}
			return nodes[i].key < nodes[j].key
		})
		return
	}
	asc := order == "asc"
	less := func(a, b *businessPivotNode) bool {
		switch sortBy {
		case "requests":
			if a.sums.requests != b.sums.requests {
				return pickInt(asc, a.sums.requests, b.sums.requests)
			}
		case "prompt_tokens":
			if a.sums.promptTokens() != b.sums.promptTokens() {
				return pickInt(asc, a.sums.promptTokens(), b.sums.promptTokens())
			}
		case "output_tokens":
			if a.sums.output != b.sums.output {
				return pickInt(asc, a.sums.output, b.sums.output)
			}
		case "cost":
			if a.sums.cost != b.sums.cost {
				return pickFloat(asc, a.sums.cost, b.sums.cost)
			}
		case "context_reuse_rate":
			if c, ok := pickRatio(asc, a.sums.contextReuseRate(), b.sums.contextReuseRate()); ok {
				return c
			}
		case "isl":
			if c, ok := pickRatio(asc, a.sums.isl(), b.sums.isl()); ok {
				return c
			}
		case "osl":
			if c, ok := pickRatio(asc, a.sums.osl(), b.sums.osl()); ok {
				return c
			}
		case "ttft_ms":
			if c, ok := pickRatio(asc, a.sums.ttftMs(), b.sums.ttftMs()); ok {
				return c
			}
		case "ttft_samples":
			if a.sums.ttftSamples != b.sums.ttftSamples {
				return pickInt(asc, a.sums.ttftSamples, b.sums.ttftSamples)
			}
		case "output_tps":
			if c, ok := pickRatio(asc, a.sums.outputTPS(), b.sums.outputTPS()); ok {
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
			if a.sums.totalTokens() != b.sums.totalTokens() {
				return pickInt(asc, a.sums.totalTokens(), b.sums.totalTokens())
			}
		}
		if a.sums.totalTokens() != b.sums.totalTokens() {
			return a.sums.totalTokens() > b.sums.totalTokens()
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
