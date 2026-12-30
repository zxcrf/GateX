package usage

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
)

// Streaming export of the operations report (#167): the same flat figures the
// pivot aggregates, written as one .zip of a UTF-8 CSV plus a METRICS.md that
// states exactly how every derived column is recomputed from the base columns,
// so the file can be handed to Excel or a model without averaging rates twice.
//
// One flat GROUP BY in PG, streamed row by row into archive/zip + encoding/csv:
// constant memory in Go whatever the row count (the label maps are bounded by
// the scope's members and keys). The export never goes through the 30 s
// dashboard cache and never sorts: it is a dump, not a screen.
//
// The row ceiling is MaxBusinessPivotExportRows; the query asks for one row more
// so truncated is exact. The CSV is written first and METRICS.md after it, so the
// manifest can report the rows actually written.
const (
	// MaxBusinessPivotExportRows bounds one export, before the keyword filter.
	MaxBusinessPivotExportRows = 500_000
	// BusinessExportTimeout bounds the whole export: the 500k-row aggregate plus
	// the streaming writes, so it gets far more room than a screen read.
	BusinessExportTimeout = 2 * time.Minute

	// businessExportCostColumn is the base column that only a billing deployment
	// carries.
	businessExportCostColumn = "cost"
	// businessExportActiveUsersColumn is the derived column a level without the
	// user dimension adds: a distinct count, never additive across rows.
	businessExportActiveUsersColumn = "active_users"
)

// businessExportDefaultDims is the full hierarchy an export without dims dumps.
var businessExportDefaultDims = []string{
	BusinessPivotDimDay, BusinessPivotDimDept, BusinessPivotDimUser,
	BusinessPivotDimAPIKey, BusinessPivotDimModel, BusinessPivotDimTaskCategory,
}

// BusinessPivotExportQuery is what the caller asks of the flat export: the row
// dimensions, the optional date slice and the keyword that filters the dimension
// labels. There is no sort: a dump has no order of its own.
type BusinessPivotExportQuery struct {
	// Dims is the flat row key, 1..MaxBusinessPivotDims distinct dimensions;
	// empty takes the full six.
	Dims []string
	// Slicers narrow the dumped rows exactly as the pivot's do (#200).
	businessPivotSlicers
	// Day is a natural day (YYYY-MM-DD) in the window's zone, or "".
	Day string
	// Q filters the rows by their dimension labels (case-insensitive), or "".
	Q string
	// MaxRows bounds the export; 0 takes MaxBusinessPivotExportRows. Only the
	// tests set it.
	MaxRows int
}

// Normalize fills the defaults in and checks every field
// (ErrInvalidBusinessQuery). Normalizing twice changes nothing.
func (q *BusinessPivotExportQuery) Normalize() error {
	dims := make([]string, 0, len(q.Dims))
	seen := make(map[string]bool, len(q.Dims))
	for _, raw := range q.Dims {
		d := strings.ToLower(strings.TrimSpace(raw))
		if d == "" {
			continue
		}
		if !businessPivotKnownDims[d] || seen[d] {
			return ErrInvalidBusinessQuery
		}
		seen[d] = true
		dims = append(dims, d)
	}
	if len(dims) == 0 {
		dims = append(dims, businessExportDefaultDims...)
	}
	if len(dims) > MaxBusinessPivotDims {
		return ErrInvalidBusinessQuery
	}
	q.Dims = dims
	if err := q.normalizeSlicers(); err != nil {
		return err
	}
	q.Day = strings.TrimSpace(q.Day)
	if q.Day != "" {
		if _, err := time.Parse("2006-01-02", q.Day); err != nil {
			return ErrInvalidBusinessQuery
		}
	}
	q.Q = strings.TrimSpace(q.Q)
	if utf8.RuneCountInString(q.Q) > MaxBusinessQueryLen || !utf8.ValidString(q.Q) || strings.ContainsRune(q.Q, 0) {
		return ErrInvalidBusinessQuery
	}
	if q.MaxRows < 0 {
		return ErrInvalidBusinessQuery
	}
	if q.MaxRows == 0 {
		q.MaxRows = MaxBusinessPivotExportRows
	}
	return nil
}

// BusinessPivotExportStats is what the streamed export wrote, for the manifest
// and the handler's log line.
type BusinessPivotExportStats struct {
	CSVName   string
	Rows      int
	Truncated bool
}

// BusinessExportFilename is the download name of one export:
// ops-report-<scope>-<start>_<end>.zip, the bounds as dates in the window's zone.
func BusinessExportFilename(scope string, w BusinessWindow) string {
	loc := w.Location()
	return fmt.Sprintf("ops-report-%s-%s_%s.zip", scope,
		w.Start.In(loc).Format("2006-01-02"), w.End.In(loc).Format("2006-01-02"))
}

// BusinessExportScopeName is the <scope> part of the file name: platform, or the
// team id.
func BusinessExportScopeName(sc BusinessScope) string {
	if sc.TeamID > 0 {
		return "team-" + strconv.FormatInt(sc.TeamID, 10)
	}
	return "platform"
}

// WriteBusinessPivotExport streams the export into out (the HTTP response). A
// scope outside the actor's path is domain.ErrNotFound, a bad query
// ErrInvalidBusinessQuery, a bad window its window error — all before a byte is
// written. A failure during the stream aborts the connection: the caller can no
// longer answer with JSON.
func (s *Service) WriteBusinessPivotExport(ctx context.Context, sc BusinessScope, w BusinessWindow, q BusinessPivotExportQuery, out io.Writer) (BusinessPivotExportStats, error) {
	var stats BusinessPivotExportStats
	if err := w.validate(); err != nil {
		return stats, err
	}
	if err := q.Normalize(); err != nil {
		return stats, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return stats, err
	}
	scope := BusinessExportScopeName(sc)
	if bs.team != nil {
		scope = BusinessExportScopeName(BusinessScope{TeamID: bs.team.ID})
	}
	csvName := strings.TrimSuffix(BusinessExportFilename(scope, w), ".zip") + ".csv"
	stats.CSVName = csvName
	err = s.readTx(ctx, BusinessExportTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return businessExportWrite(ctx, tx, bs, w, q, scope, csvName, out, &stats, s)
	})
	return stats, err
}

// businessExportLabels are the display values of the dimension keys, read once
// before the stream: the scope's members, the upstream addresses of the accounts
// without one, the key names and masks, and the department buckets.
type businessExportLabels struct {
	members  map[int64]*businessMember
	upstream map[int64]string
	keys     map[int64]*businessKeyMeta
	deptName map[string]string
	deptCode map[string]string
}

// businessExportWrite builds and streams one export inside one read
// transaction: labels, the billing probe, the flat aggregate, then the CSV and
// its manifest.
func businessExportWrite(ctx context.Context, tx *sql.Tx, bs *businessScope, w BusinessWindow, q BusinessPivotExportQuery, scope, csvName string, out io.Writer, stats *BusinessPivotExportStats, s *Service) error {
	members, memberList, err := businessMemberRows(ctx, tx, bs)
	if err != nil {
		return err
	}
	scopeUserIDs := businessScopeUserIDs(bs, memberList)

	// Ask the planner once: the label probes and the flat aggregate must read
	// the same layers of the same snapshot.
	var segs []businessSegment
	useRollup := false
	if s.usageRollupEnabled() {
		if segs, err = s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true); err != nil {
			return err
		}
		useRollup = true
	}

	has := func(dim string) bool {
		for _, d := range q.Dims {
			if d == dim {
				return true
			}
		}
		return false
	}
	hasUser, hasDept, hasKey := has(BusinessPivotDimUser), has(BusinessPivotDimDept), has(BusinessPivotDimAPIKey)

	labels := &businessExportLabels{members: members, deptName: map[string]string{}, deptCode: map[string]string{}}
	var teams []businessTeam
	var root *businessTeam
	// The department row key and a dept slicer both read the tree (#201): the
	// key labels a team, the slicer resolves a pick to its current members.
	if hasDept || len(q.DeptIDs) > 0 {
		if teams, root, err = businessTeams(ctx, tx, bs); err != nil {
			return err
		}
		labels.deptName, labels.deptCode = businessExportDeptLabels(teams, root)
	}
	if hasUser {
		ids, err := businessExportUserIDs(ctx, tx, bs, scopeUserIDs, w, segs, useRollup)
		if err != nil {
			return err
		}
		missing := make([]int64, 0)
		for _, id := range ids {
			if members[id] == nil {
				missing = append(missing, id)
			}
		}
		if labels.upstream, err = businessPivotUpstreamEmails(ctx, tx, missing); err != nil {
			return err
		}
	}
	if hasKey {
		ids, err := businessExportKeyIDs(ctx, tx, bs, scopeUserIDs, w, segs, useRollup)
		if err != nil {
			return err
		}
		if labels.keys, err = businessKeyMetaRows(ctx, tx, bs, ids); err != nil {
			return err
		}
	}

	// The billing column exists when the window's rows carry a cost at all.
	billed, err := businessExportBilled(ctx, tx, bs, scopeUserIDs, w, q.Day, segs, useRollup)
	if err != nil {
		return err
	}

	query, args := businessExportQuery(bs, scopeUserIDs, w, q, root, memberList, teams, segs, useRollup)

	zw := zip.NewWriter(out)
	csvFile, err := zw.Create(csvName)
	if err != nil {
		return err
	}
	if _, err = csvFile.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil { // UTF-8 BOM, Excel's cue
		return err
	}
	cw := csv.NewWriter(csvFile)
	if err = cw.Write(businessExportHeader(q.Dims, billed)); err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	scanned := 0
	for rows.Next() {
		scanned++
		if scanned > q.MaxRows {
			stats.Truncated = true
			break
		}
		dims := make([]string, len(q.Dims))
		var m businessMetrics
		active := int64(0)
		dest := make([]any, 0, len(q.Dims)+len(m.dest())+1)
		for i := range dims {
			dest = append(dest, &dims[i])
		}
		dest = append(dest, m.dest()...)
		if !hasUser {
			dest = append(dest, &active)
		}
		if err = rows.Scan(dest...); err != nil {
			_ = rows.Close()
			return err
		}
		record, match := businessExportRecord(q.Dims, dims, m, active, labels, billed)
		if q.Q != "" && !strings.Contains(strings.ToLower(match), strings.ToLower(q.Q)) {
			continue
		}
		if err = cw.Write(record); err != nil {
			_ = rows.Close()
			return err
		}
		stats.Rows++
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	cw.Flush()
	if err = cw.Error(); err != nil {
		return err
	}

	// The manifest is written after the CSV, so its counts are the real ones.
	manifest, err := zw.Create("METRICS.md")
	if err != nil {
		return err
	}
	if _, err = io.WriteString(manifest, businessExportManifest(scope, w, q, csvName, *stats, billed)); err != nil {
		return err
	}
	return zw.Close()
}

// businessExportUserIDs reads the accounts with usage in the window (a narrow
// index-only scan of the cover index), so their labels are read once instead of
// once per row.
func businessExportUserIDs(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, segs []businessSegment, useRollup bool) ([]int64, error) {
	if useRollup {
		a := &sqlArgs{}
		with := businessSrcCTE(a, segs, w.Location())
		cond := businessWhere(bs.srcUsageCond(a, scopeUserIDs))
		return businessExportScanIDs(ctx, tx, with+`SELECT DISTINCT src.user_id FROM src`+cond, a.args)
	}
	query, args := businessExportIDQuery(bs, scopeUserIDs, w, `SELECT DISTINCT ul.user_id FROM usage_logs ul`, "")
	return businessExportScanIDs(ctx, tx, query, args)
}

// businessExportKeyIDs reads the keys with usage in the window, the labels
// businessKeyMetaRows resolves.
func businessExportKeyIDs(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, segs []businessSegment, useRollup bool) ([]int64, error) {
	if useRollup {
		a := &sqlArgs{}
		with := businessSrcCTE(a, segs, w.Location())
		conds := []string{`src.api_key_id > 0`}
		if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
			conds = append(conds, c)
		}
		return businessExportScanIDs(ctx, tx, with+`SELECT DISTINCT src.api_key_id FROM src`+businessWhere(conds...), a.args)
	}
	query, args := businessExportIDQuery(bs, scopeUserIDs, w, `SELECT DISTINCT ul.api_key_id FROM usage_logs ul`, `ul.api_key_id IS NOT NULL`)
	return businessExportScanIDs(ctx, tx, query, args)
}

// businessExportIDQuery is one of the two fixed label probes above, restricted
// to the export's window and scope.
func businessExportIDQuery(bs *businessScope, scopeUserIDs []int64, w BusinessWindow, head, extra string) (string, []any) {
	a := newSQLArgs(w.Start, w.effectiveEnd())
	conds := []string{businessWindowCond}
	if extra != "" {
		conds = append(conds, extra)
	}
	if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	return head + businessWhere(conds...), a.args
}

func businessExportScanIDs(ctx context.Context, tx *sql.Tx, query string, args []any) ([]int64, error) {
	ids := make([]int64, 0)
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	}, query, args...)
	return ids, err
}

// businessExportDeptLabels maps each department bucket of the view to the team
// that names it (the bucket's root team, which is the first of its subtree in
// depth order).
func businessExportDeptLabels(teams []businessTeam, root *businessTeam) (map[string]string, map[string]string) {
	names, codes, _ := businessExportDeptBuckets(teams, root)
	return names, codes
}

// businessExportDeptBuckets is businessExportDeptLabels plus the id of the team
// that names each bucket, so a picker offers the department it shows.
func businessExportDeptBuckets(teams []businessTeam, root *businessTeam) (map[string]string, map[string]string, map[string]int64) {
	names, codes, ids := map[string]string{}, map[string]string{}, map[string]int64{}
	if root == nil {
		return names, codes, ids
	}
	for i := range teams {
		bucket := businessDeptBucket(root.Path, teams[i].Path)
		if _, ok := names[bucket]; ok {
			continue
		}
		names[bucket], codes[bucket], ids[bucket] = teams[i].Name, teams[i].Code, teams[i].ID
	}
	return names, codes, ids
}

// businessExportBilled reports whether the window carries any cost, so a
// zero-billing deployment's CSV leaves the column out instead of printing zeros.
// It is window-wide on purpose: the cost column is a property of the window, not
// of the slice (#200), so a slicer never hides a priced window.
func businessExportBilled(ctx context.Context, tx *sql.Tx, bs *businessScope, scopeUserIDs []int64, w BusinessWindow, day string, segs []businessSegment, useRollup bool) (bool, error) {
	if useRollup {
		a := &sqlArgs{}
		with := businessSrcCTE(a, segs, w.Location())
		var conds []string
		if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
			conds = append(conds, c)
		}
		if day != "" {
			conds = append(conds, `(src.bucket_ts::date)::text = `+a.param(day))
		}
		conds = append(conds, `src.actual_cost > 0`)
		var billed bool
		err := tx.QueryRowContext(ctx,
			with+`SELECT EXISTS (SELECT 1 FROM src`+businessWhere(conds...)+`)`, a.args...).Scan(&billed)
		return billed, err
	}
	a := newSQLArgs(w.Start, w.effectiveEnd())
	conds := []string{businessWindowCond}
	if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	if day != "" {
		start, end := businessPivotDayBounds(day, w)
		if !start.Before(end) {
			return false, nil
		}
		conds = append(conds, `ul.created_at >= `+a.param(start)+` AND ul.created_at < `+a.param(end))
	}
	conds = append(conds, `ul.actual_cost > 0`)
	var billed bool
	err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM usage_logs ul`+businessWhere(conds...)+`)`, a.args...).Scan(&billed)
	return billed, err
}

// businessExportQuery is the one flat aggregate of the export: the dimensions in
// order, the shared additive columns and, without the user dimension, the exact
// distinct-account count. The department dimension is a map of the scope's
// listed members to their bucket, joined as arrays (never one SQL CASE per team);
// the task category joins gatex_response_ids only when it is a row key.
func businessExportQuery(bs *businessScope, scopeUserIDs []int64, w BusinessWindow, q BusinessPivotExportQuery, root *businessTeam, memberList []*businessMember, teams []businessTeam, segs []businessSegment, useRollup bool) (string, []any) {
	if useRollup {
		return businessExportQuerySrc(bs, scopeUserIDs, w, q, root, memberList, teams, segs)
	}
	a := newSQLArgs(w.Start, w.effectiveEnd())
	has := func(dim string) bool {
		for _, d := range q.Dims {
			if d == dim {
				return true
			}
		}
		return false
	}

	selects := make([]string, 0, len(q.Dims)+2)
	for _, dim := range q.Dims {
		selects = append(selects, businessExportDimExpr(dim, a, w))
	}
	selects = append(selects, businessMetricSumCols)
	hasUser := has(BusinessPivotDimUser)
	if !hasUser {
		selects = append(selects, "COUNT(DISTINCT ul.user_id)")
	}

	from := "\nFROM usage_logs ul"
	if has(BusinessPivotDimTaskCategory) || len(q.TaskCategories) > 0 {
		from += businessPivotTaskJoin
	}
	if has(BusinessPivotDimDept) {
		ids, buckets := businessExportDeptMembers(memberList, root)
		from += "\nLEFT JOIN (SELECT unnest(" + a.param(pq.Array(ids)) + "::bigint[]) AS uid, unnest(" +
			a.param(pq.Array(buckets)) + "::text[]) AS bucket) b ON b.uid = ul.user_id"
	}

	conds := []string{businessWindowCond}
	if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	if q.Day != "" {
		start, end := businessPivotDayBounds(q.Day, w)
		if !start.Before(end) {
			conds = append(conds, "FALSE")
		} else {
			conds = append(conds, `ul.created_at >= `+a.param(start)+` AND ul.created_at < `+a.param(end))
		}
	}
	conds = businessPivotSlicerConds(conds, a, q.businessPivotSlicers, false, w, businessPivotDeptPickOf(q.businessPivotSlicers, memberList, teams, root))

	groupBy := make([]string, 0, len(q.Dims))
	for i := range q.Dims {
		groupBy = append(groupBy, strconv.Itoa(i+1))
	}
	limit := a.param(q.MaxRows + 1)
	query := "SELECT " + strings.Join(selects, ",\n       ") + from + businessWhere(conds...) +
		"\nGROUP BY " + strings.Join(groupBy, ", ") + "\nLIMIT " + limit
	return query, a.args
}

// businessExportDimExpr is one row-key expression, always text.
func businessExportDimExpr(dim string, a *sqlArgs, w BusinessWindow) string {
	switch dim {
	case BusinessPivotDimDept:
		return `COALESCE(b.bucket, '` + businessPivotFallbackKey + `')`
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

// businessExportQuerySrc is the flat aggregate of the export over src. The row
// keys read the pre-aggregated columns; the department bucket still maps the
// current members (SCD Type 1), joined by user id; the task category needs no
// join because the src CTE resolved it.
func businessExportQuerySrc(bs *businessScope, scopeUserIDs []int64, w BusinessWindow, q BusinessPivotExportQuery, root *businessTeam, memberList []*businessMember, teams []businessTeam, segs []businessSegment) (string, []any) {
	has := func(dim string) bool {
		for _, d := range q.Dims {
			if d == dim {
				return true
			}
		}
		return false
	}
	a := &sqlArgs{}
	with := businessSrcCTE(a, segs, w.Location())

	selects := make([]string, 0, len(q.Dims)+2)
	for _, dim := range q.Dims {
		selects = append(selects, businessSrcExportDimExpr(dim))
	}
	selects = append(selects, businessSrcMetricSumCols)
	hasUser := has(BusinessPivotDimUser)
	if !hasUser {
		selects = append(selects, "COUNT(DISTINCT src.user_id)")
	}

	from := "\nFROM src"
	if has(BusinessPivotDimDept) {
		ids, buckets := businessExportDeptMembers(memberList, root)
		from += "\nLEFT JOIN (SELECT unnest(" + a.param(pq.Array(ids)) + "::bigint[]) AS uid, unnest(" +
			a.param(pq.Array(buckets)) + "::text[]) AS bucket) b ON b.uid = src.user_id"
	}

	var conds []string
	if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
		conds = append(conds, c)
	}
	if q.Day != "" {
		conds = append(conds, `(src.bucket_ts::date)::text = `+a.param(q.Day))
	}
	conds = businessPivotSlicerConds(conds, a, q.businessPivotSlicers, true, w, businessPivotDeptPickOf(q.businessPivotSlicers, memberList, teams, root))

	groupBy := make([]string, 0, len(q.Dims))
	for i := range q.Dims {
		groupBy = append(groupBy, strconv.Itoa(i+1))
	}
	limit := a.param(q.MaxRows + 1)
	query := with + "SELECT " + strings.Join(selects, ",\n       ") + from + businessWhere(conds...) +
		"\nGROUP BY " + strings.Join(groupBy, ", ") + "\nLIMIT " + limit
	return query, a.args
}

// businessSrcExportDimExpr is one row-key expression over src.
func businessSrcExportDimExpr(dim string) string {
	switch dim {
	case BusinessPivotDimDept:
		return `COALESCE(b.bucket, '` + businessPivotFallbackKey + `')`
	case BusinessPivotDimUser:
		return `src.user_id::text`
	case BusinessPivotDimAPIKey:
		return `src.api_key_id::text`
	case BusinessPivotDimModel:
		return `src.model`
	case BusinessPivotDimTaskCategory:
		return `src.task_macro`
	case BusinessPivotDimDay:
		return `(src.bucket_ts::date)::text`
	}
	return `'0'`
}

// businessExportDeptMembers is the (user id, bucket) map of the scope's onboarded
// members: the only accounts that have a department. Everyone else is the
// fallback bucket.
func businessExportDeptMembers(memberList []*businessMember, root *businessTeam) ([]int64, []string) {
	if root == nil {
		return nil, nil
	}
	ids := make([]int64, 0, len(memberList))
	buckets := make([]string, 0, len(memberList))
	for _, m := range memberList {
		if !m.listed {
			continue
		}
		ids = append(ids, m.nativeUserID)
		buckets = append(buckets, businessDeptBucket(root.Path, m.path))
	}
	return ids, buckets
}

// businessExportHeader is the CSV header: the dimension columns in the query's
// order, the additive base columns, then the derived ones. A base column is
// priced only when the window bills; the distinct-account column appears only
// without the user dimension.
func businessExportHeader(dims []string, billed bool) []string {
	out := make([]string, 0, 2*len(dims)+24)
	for _, dim := range dims {
		switch dim {
		case BusinessPivotDimDept:
			out = append(out, "dept", "dept_code")
		case BusinessPivotDimUser:
			out = append(out, "user_name", "user_email")
		case BusinessPivotDimAPIKey:
			out = append(out, "api_key_name", "api_key_masked")
		default:
			out = append(out, dim)
		}
	}
	out = append(out,
		"requests", "usage_requests",
		"input_tokens", "cache_creation_tokens", "cache_read_tokens", "output_tokens",
		"ttft_samples", "ttft_sum_ms", "decode_output_tokens", "decode_duration_ms")
	if billed {
		out = append(out, businessExportCostColumn)
	}
	out = append(out,
		"prompt_tokens", "total_tokens", "context_reuse_rate", "isl", "osl", "ttft_ms", "output_tps")
	if !businessExportHasUser(dims) {
		out = append(out, businessExportActiveUsersColumn)
	}
	return out
}

// businessExportHasUser reports whether the user dimension is a row key; then
// active_users would always be 1 and the column is left out.
func businessExportHasUser(dims []string) bool {
	for _, d := range dims {
		if d == BusinessPivotDimUser {
			return true
		}
	}
	return false
}

// businessExportRecord is one CSV row and the text the keyword searches: the
// base columns as summed, the derived ones from those sums (never an average of
// averages). An empty derived cell means "no sample", not zero.
func businessExportRecord(dims, keys []string, m businessMetrics, active int64, labels *businessExportLabels, billed bool) ([]string, string) {
	record := make([]string, 0, 2*len(dims)+24)
	match := make([]string, 0, 2*len(dims))
	add := func(cell string) {
		record = append(record, cell)
		match = append(match, cell)
	}
	for i, dim := range dims {
		key := keys[i]
		switch dim {
		case BusinessPivotDimDept:
			name, code := "", ""
			if key != businessPivotFallbackKey {
				name, code = labels.deptName[key], labels.deptCode[key]
			}
			add(businessCSVSafe(name))
			add(businessCSVSafe(code))
		case BusinessPivotDimUser:
			uid, _ := strconv.ParseInt(key, 10, 64)
			name, email := "", labels.upstream[uid]
			if mb := labels.members[uid]; mb != nil {
				name, email = mb.name(), mb.email()
			}
			if name == "" {
				name = email
			}
			add(businessCSVSafe(name))
			add(businessCSVSafe(email))
		case BusinessPivotDimAPIKey:
			kid, _ := strconv.ParseInt(key, 10, 64)
			name, masked := "", ""
			if meta := labels.keys[kid]; meta != nil {
				name, masked = meta.name, meta.masked
			}
			add(businessCSVSafe(name))
			add(businessCSVSafe(masked))
		default:
			add(businessCSVSafe(key))
		}
	}
	record = append(record,
		strconv.FormatInt(m.requests, 10), strconv.FormatInt(m.usageRequests, 10),
		strconv.FormatInt(m.input, 10), strconv.FormatInt(m.cacheCreation, 10),
		strconv.FormatInt(m.cacheRead, 10), strconv.FormatInt(m.output, 10),
		strconv.FormatInt(m.ttftSamples, 10), businessCellFloat(m.ttftSumMs),
		strconv.FormatInt(m.decodeTokens, 10), strconv.FormatInt(m.decodeMs, 10))
	if billed {
		record = append(record, businessCellFloat(m.cost))
	}
	record = append(record,
		strconv.FormatInt(m.promptTokens(), 10), strconv.FormatInt(m.totalTokens(), 10),
		businessCellOpt(m.contextReuseRate()), businessCellOpt(m.isl()), businessCellOpt(m.osl()),
		businessCellOpt(m.ttftMs()), businessCellOpt(m.outputTPS()))
	if !businessExportHasUser(dims) {
		record = append(record, strconv.FormatInt(active, 10))
	}
	return record, strings.Join(match, " ")
}

// businessCellFloat formats a sum without exponent and without a rounding that
// would lose the digits a spreadsheet needs.
func businessCellFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// businessCellOpt is a derived figure: empty without a sample.
func businessCellOpt(v *float64) string {
	if v == nil {
		return ""
	}
	return businessCellFloat(*v)
}

// businessCSVSafe neutralises the spreadsheet formula trigger: a text cell
// starting with =, +, -, @, a tab or a carriage return gets a leading quote, so
// Excel and Sheets show the name instead of evaluating it.
func businessCSVSafe(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

// businessExportManifest is METRICS.md: the export's metadata and the exact
// additive formula of every derived column, so nothing is averaged twice.
func businessExportManifest(scope string, w BusinessWindow, q BusinessPivotExportQuery, csvName string, stats BusinessPivotExportStats, billed bool) string {
	loc := w.Location()
	var b strings.Builder
	write := func(text string) { _, _ = b.WriteString(text) }
	write("# 运营报表导出说明（Operations report export）\n\n")
	write("## 元数据\n\n")
	fmt.Fprintf(&b, "- scope: `%s`\n", scope)
	fmt.Fprintf(&b, "- timezone: `%s`\n", loc.String())
	fmt.Fprintf(&b, "- window: `%s` .. `%s` (effective end `%s`)\n",
		w.Start.In(loc).Format(time.RFC3339), w.End.In(loc).Format(time.RFC3339),
		w.effectiveEnd().In(loc).Format(time.RFC3339))
	fmt.Fprintf(&b, "- dims: `%s`\n", strings.Join(q.Dims, ","))
	var slicers []string
	if len(q.Models) > 0 {
		slicers = append(slicers, "models=`"+strings.Join(q.Models, ",")+"`")
	}
	if len(q.TaskCategories) > 0 {
		slicers = append(slicers, "task_categories=`"+strings.Join(q.TaskCategories, ",")+"`")
	}
	if len(q.Days) > 0 {
		slicers = append(slicers, "days=`"+strings.Join(q.Days, ",")+"`")
	}
	if len(q.DeptIDs) > 0 {
		slicers = append(slicers, "dept_ids=`"+strings.Join(q.DeptIDs, ",")+"`")
	}
	if len(q.UserIDs) > 0 {
		slicers = append(slicers, "user_ids=`"+strings.Join(q.UserIDs, ",")+"`")
	}
	if len(q.APIKeyIDs) > 0 {
		slicers = append(slicers, "api_key_ids=`"+strings.Join(q.APIKeyIDs, ",")+"`")
	}
	if len(slicers) > 0 {
		fmt.Fprintf(&b, "- slicers: %s\n", strings.Join(slicers, "; "))
	}
	if q.Day != "" {
		fmt.Fprintf(&b, "- day filter: `%s`\n", q.Day)
	}
	if q.Q != "" {
		fmt.Fprintf(&b, "- keyword: `%s` (matches the dimension labels; applied after the row cap)\n", q.Q)
	}
	fmt.Fprintf(&b, "- csv: `%s`\n", csvName)
	fmt.Fprintf(&b, "- exported_rows: %d\n", stats.Rows)
	fmt.Fprintf(&b, "- max_rows: %d\n", q.MaxRows)
	fmt.Fprintf(&b, "- truncated: %t\n", stats.Truncated)
	costState := "absent (zero-billing deployment)"
	if billed {
		costState = "present"
	}
	fmt.Fprintf(&b, "- billed: %t (the cost column is %s)\n\n", billed, costState)

	write("## 列口径\n\n")
	write("所有 `_tokens`、`requests`、`usage_requests`、`ttft_samples`、`decode_*` 与 `cost` 都是可加底数：\n")
	write("跨行求和后再套下面的公式，**不要对折算列取平均**。\n\n")
	write("| 列 | 公式 |\n|---|---|\n")
	write("| requests | `COUNT(*)` |\n")
	write("| usage_requests | `COUNT(*) FILTER (WHERE input_tokens + cache_creation_tokens + cache_read_tokens + output_tokens > 0)` |\n")
	write("| input_tokens / cache_creation_tokens / cache_read_tokens / output_tokens | 直接求和 |\n")
	if billed {
		write("| cost | `SUM(actual_cost) FILTER (WHERE actual_cost > 0)` |\n")
	}
	write("| prompt_tokens | `SUM(input_tokens + cache_creation_tokens + cache_read_tokens)` |\n")
	write("| total_tokens | `SUM(prompt_tokens + output_tokens)`（= prompt_tokens + output_tokens） |\n")
	write("| context_reuse_rate | `SUM(cache_read_tokens) / SUM(prompt_tokens)`（无 prompt 为空） |\n")
	write("| isl | `SUM(prompt_tokens) / SUM(usage_requests)`（无 usage 请求为空） |\n")
	write("| osl | `SUM(output_tokens) / SUM(usage_requests)`（无 usage 请求为空） |\n")
	write("| ttft_samples | 有截尾首字时间的请求数 |\n")
	write("| ttft_sum_ms | `SUM(censoredTTFT)`：`first_token_ms > 0` 取 first_token_ms，否则流式且 `duration_ms > 0` 取 duration_ms（右删失下界） |\n")
	write("| ttft_ms | `SUM(ttft_sum_ms) / SUM(ttft_samples)`（经验值均值，非 P50） |\n")
	write("| decode_output_tokens / decode_duration_ms | 仅统计流式、首字已到、输出 ≥ 10 tokens、`duration_ms > first_token_ms` 的样本：输出 token 与 `duration_ms - first_token_ms` 的和 |\n")
	write("| output_tps | `SUM(decode_output_tokens) * 1000 / SUM(decode_duration_ms)`（Token 加权） |\n")
	if !businessExportHasUser(q.Dims) {
		write("| active_users | 每组 `COUNT(DISTINCT user_id)`；**不可跨行相加**，也不要对各行求平均 |\n")
	}
	write("\n空单元格表示该组没有样本（比率为空），不是 0。\n")
	write("\n## 维度取值\n\n")
	write("- `dept` / `dept_code`：视图根团队的直接下级团队；空 dept 表示该用量不属于任何在册成员（fallback）。\n")
	write("- `user_name` / `user_email`：成员实名与邮箱；无成员行的账号用上游邮箱填充。\n")
	write("- `api_key_name` / `api_key_masked`：Key 名称与服务端安全掩码，完整 Key 不会出现在导出中。\n")
	write("- `task_category`：tasktag 宏类目；`unknown` = 规则未命中，`unlabelled` = 没有 `gatex_response_ids` 行。\n")
	write("- 文本单元格若以 `= + - @` 开头会加前导单引号，防止表格公式注入。\n")
	return b.String()
}
