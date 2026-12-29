package usage

import (
	"context"
	"database/sql"
	"sort"
	"strconv"

	"github.com/lib/pq"
)

// The optional column dimension of a pivot level (#161): every row of the tree
// is crossed with one more dimension and carries its cells, and the answer
// carries the columns' own totals. The matrix is read as two narrow
// aggregations of the same scan — the sums per (row, column) and the distinct
// users per (row, column) — because one GROUP BY carrying both the sums and the
// user widens every group of a day matrix past work_mem=4MB.
//
// A department axis is the bucket its user rolls up into, mapped by the join of
// the scope's onboarded members (businessPivotBucketSet), so a dept×day level
// groups a few hundred rows instead of (day, user): the same narrowing the tree
// level applies to a day level, kept inside SQL because the cells need the
// bucket key itself.

// businessPivotCell is one matrix cell while it is built: the additive sums of
// the (row, column) pair and the native user ids behind them. The ids are kept,
// not only their count, because folding several columns into one asks for the
// union of the accounts, never the sum of the counts.
type businessPivotCell struct {
	sums  businessPivotSums
	users []int64
}

// businessPivotColumn is one real column of the matrix while it is built: the
// grouping key the cells are stored under (raw), the key the answer names it by,
// its labels and its totals.
type businessPivotColumn struct {
	raw      string
	key      string
	label    string
	subLabel string
	sums     businessPivotSums
}

// businessPivotBucketSet is the department bucket inventory of a level: the
// direct child team of the view root every team rolls up into, the team that
// names a bucket, the onboarded members each bucket holds, and the user → bucket
// mapping the SQL joins a department axis to.
type businessPivotBucketSet struct {
	ofTeam  map[int64]string
	team    map[string]*businessTeam
	members map[string]int64
	users   []int64
	buckets []string
	root    *businessTeam
}

// businessPivotBuckets builds the bucket inventory of a level the same way the
// tree level does: every team of the view rolls up into the direct child of the
// root, a listed member counts in its team's bucket, and a listed member whose
// team lies outside the view has no bucket (the fallback of the axis).
func businessPivotBuckets(teams []businessTeam, memberList []*businessMember, members map[int64]*businessMember, root *businessTeam) *businessPivotBucketSet {
	b := &businessPivotBucketSet{
		ofTeam:  make(map[int64]string, len(teams)),
		team:    make(map[string]*businessTeam, len(teams)),
		members: make(map[string]int64, len(teams)),
		root:    root,
	}
	if root == nil {
		return b
	}
	for i := range teams {
		bucket := businessDeptBucket(root.Path, teams[i].Path)
		b.ofTeam[teams[i].ID] = bucket
		if _, ok := b.team[bucket]; !ok {
			b.team[bucket] = &teams[i]
		}
	}
	for _, m := range memberList {
		if m.listed {
			b.members[b.ofTeam[m.teamID]]++
		}
	}
	for uid, m := range members {
		if !m.listed {
			continue
		}
		if bucket, ok := b.ofTeam[m.teamID]; ok {
			b.users = append(b.users, uid)
			b.buckets = append(b.buckets, bucket)
		}
	}
	return b
}

// keyOf is the key the answer names a bucket by: the root's own members are
// "self", the usage no onboarded member row owns is "fallback" and a department
// is its team id.
func (b *businessPivotBucketSet) keyOf(bucket string) string {
	if bucket == businessPivotFallbackKey {
		return "fallback"
	}
	t := b.team[bucket]
	switch {
	case t == nil:
		return "fallback"
	case b.root != nil && bucket == b.root.Path:
		return "self"
	}
	return strconv.FormatInt(t.ID, 10)
}

// labelsOf is the name and the code of a bucket's team; the fallback has none.
func (b *businessPivotBucketSet) labelsOf(bucket string) (label, subLabel string) {
	if t := b.team[bucket]; t != nil && bucket != businessPivotFallbackKey {
		return t.Name, t.Code
	}
	return "", ""
}

// node seeds the department row of a bucket: its key and labels, its team, its
// onboarded members and whether it is the view root's own row or the fallback.
func (b *businessPivotBucketSet) node(bucket string) *businessPivotNode {
	n := &businessPivotNode{
		key:          b.keyOf(bucket),
		label:        "",
		filter:       map[string]string{},
		totalMembers: b.members[bucket],
	}
	if bucket == businessPivotFallbackKey {
		n.isFallback = true
		return n
	}
	if b.team[bucket] == nil {
		n.isFallback = true
		return n
	}
	n.label, n.subLabel = b.labelsOf(bucket)
	n.teamID, n.teamCode = b.team[bucket].ID, b.team[bucket].Code
	n.isSelf = b.root != nil && bucket == b.root.Path
	return n
}

// businessPivotMatrixKey is the grouping expression of one axis of the matrix.
// A department axis is the bucket the user is joined to; every other axis is the
// dimension's own expression from the tree level.
func businessPivotMatrixKey(dim string, a *sqlArgs, w BusinessWindow) (expr string, dept bool) {
	if dim == BusinessPivotDimDept {
		return `COALESCE(b.bucket, ` + a.param(businessPivotFallbackKey) + `)`, true
	}
	return businessPivotKeyExpr(dim, a, w), false
}

// businessPivotMatrixRead reads one level as a row × column matrix: the sums per
// (row, column) in one aggregation, the distinct users per (row, column) in a
// second. Every figure of the level — the rows, the columns and the totals — is
// folded from those cells, so the parts add up to the whole by construction.
func businessPivotMatrixRead(ctx context.Context, tx *sql.Tx, w BusinessWindow, q BusinessPivotQuery, snap *BusinessPivotSnapshot, members map[int64]*businessMember, memberList []*businessMember, teams []businessTeam, root *businessTeam, where string, a *sqlArgs) error {
	// The two aggregations of the matrix are narrow (a few hundred groups), but
	// a department axis joins the scope's members to every scanned row: at
	// work_mem=4MB PostgreSQL builds that hash table in 8 batches on the
	// 500k-row baseline and spills ~23MB per read, while the groups themselves
	// stay under a megabyte. The join is the board's only wide step, so this
	// statement asks for its own budget instead of the database default.
	if _, err := tx.ExecContext(ctx, `SET LOCAL work_mem = '32MB'`); err != nil {
		return err
	}
	rowDim, colDim := q.Dims[q.Level], q.ColDim
	rowExpr, rowDept := businessPivotMatrixKey(rowDim, a, w)
	colExpr, colDept := businessPivotMatrixKey(colDim, a, w)

	var buckets *businessPivotBucketSet
	join := ""
	if rowDept || colDept {
		buckets = businessPivotBuckets(teams, memberList, members, root)
		// An empty scope still joins: the unnest yields no row, the COALESCE
		// sends every usage row to the fallback bucket.
		join = ` LEFT JOIN (SELECT unnest(` + a.param(pq.Array(buckets.users)) + `::bigint[]) AS uid,
       unnest(` + a.param(pq.Array(buckets.buckets)) + `::text[]) AS bucket) b ON b.uid = ul.user_id`
	}
	from := `FROM usage_logs ul` + join + where

	cells := map[string]map[string]*businessPivotCell{}
	rowOrder := make([]string, 0)
	colSums := map[string]*businessPivotSums{}
	colOrder := make([]string, 0)
	var totals businessPivotSums

	ensure := func(rowKey, colKey string) *businessPivotCell {
		row := cells[rowKey]
		if row == nil {
			row = map[string]*businessPivotCell{}
			cells[rowKey] = row
			rowOrder = append(rowOrder, rowKey)
		}
		c := row[colKey]
		if c == nil {
			c = &businessPivotCell{}
			row[colKey] = c
			if _, ok := colSums[colKey]; !ok {
				colSums[colKey] = &businessPivotSums{}
				colOrder = append(colOrder, colKey)
			}
		}
		return c
	}

	sumsQuery := `SELECT ` + rowExpr + `, ` + colExpr + `, ` + businessPivotSumCols + `
` + from + `
GROUP BY 1, 2`
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			rowKey, colKey  string
			requests        int64
			in, cc, cr, out int64
			cost            float64
		)
		if err := rows.Scan(&rowKey, &colKey, &requests, &in, &cc, &cr, &out, &cost); err != nil {
			return err
		}
		sum := businessPivotSums{requests: requests, input: in, cacheCreation: cc, cacheRead: cr, output: out, cost: cost}
		totals.add(sum)
		ensure(rowKey, colKey).sums.add(sum)
		colSums[colKey].add(sum)
		return nil
	}, sumsQuery, a.args...)
	if err != nil {
		return err
	}

	usersQuery := `SELECT ` + rowExpr + `, ` + colExpr + `, ul.user_id
` + from + `
GROUP BY 1, 2, 3`
	active := map[int64]struct{}{}
	err = eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			rowKey, colKey string
			uid            int64
		)
		if err := rows.Scan(&rowKey, &colKey, &uid); err != nil {
			return err
		}
		c := ensure(rowKey, colKey)
		c.users = append(c.users, uid)
		active[uid] = struct{}{}
		return nil
	}, usersQuery, a.args...)
	if err != nil {
		return err
	}

	// The rows: one node per row key, its sums and its exact account count.
	nodes := make(map[string]*businessPivotNode, len(rowOrder))
	order := make([]string, 0, len(rowOrder))
	addNode := func(key string, n *businessPivotNode) {
		n.cells = cells[key]
		for _, c := range n.cells {
			n.sums.add(c.sums)
		}
		n.active = businessPivotUnionUsers(businessPivotRowCells(n.cells))
		nodes[key] = n
		order = append(order, key)
	}
	for _, rowKey := range rowOrder {
		if rowDept {
			addNode(rowKey, buckets.node(rowKey))
			continue
		}
		n := &businessPivotNode{key: rowKey, filter: map[string]string{}}
		switch rowDim {
		case BusinessPivotDimUser:
			n.nativeUserID, _ = strconv.ParseInt(rowKey, 10, 64)
		case BusinessPivotDimAPIKey:
			n.keyID, _ = strconv.ParseInt(rowKey, 10, 64)
		case BusinessPivotDimModel:
			n.model = rowKey
		case BusinessPivotDimDay:
			n.date = rowKey
		}
		addNode(rowKey, n)
	}
	// A staffed team with no usage yet is listed too, as the tree level lists
	// it: the low-penetration view the board already shows.
	if rowDept && root != nil && len(businessPivotBaseFilter(q.Filter)) == 0 {
		for i := range teams {
			bucket := businessDeptBucket(root.Path, teams[i].Path)
			if _, ok := nodes[bucket]; !ok {
				addNode(bucket, buckets.node(bucket))
			}
		}
	}

	cols := make([]businessPivotColumn, 0, len(colOrder))
	for _, raw := range colOrder {
		c := businessPivotColumn{raw: raw, key: raw, label: raw, sums: *colSums[raw]}
		if colDept {
			c.key = buckets.keyOf(raw)
			c.label, c.subLabel = buckets.labelsOf(raw)
		}
		cols = append(cols, c)
	}

	out, kept, done, err := businessPivotFinish(rowDim, nodes, order, totals, active, q)
	if err != nil {
		return err
	}
	if err = businessPivotLabels(ctx, tx, members, rowDim, out); err != nil {
		return err
	}
	done.ActiveUsers = int64(len(kept))
	snap.nodes = out
	snap.Totals = done
	snap.ColDim = q.ColDim
	snap.cols = cols
	return nil
}

// businessPivotShapeCol is one column of the answer: the column key it is named
// by and the level's real columns whose cells it sums.
type businessPivotShapeCol struct {
	key      string
	label    string
	subLabel string
	keys     []string
}

// businessPivotShapeCols turns the level's real columns into the matrix header:
// the pinned col_keys in their order, or the col_dim's own order with the
// overflow folded into one synthetic column. colsTruncated reports that a real
// column was folded, so the row's own total is larger than the sum of the named
// columns and the caller must show the folded one.
func businessPivotShapeCols(snap *BusinessPivotSnapshot, q BusinessPivotQuery) ([]businessPivotShapeCol, bool) {
	if snap.ColDim == "" {
		return nil, false
	}
	ordered := make([]businessPivotColumn, len(snap.cols))
	copy(ordered, snap.cols)
	if snap.ColDim == BusinessPivotDimDay {
		sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].key < ordered[j].key })
	} else {
		sort.SliceStable(ordered, func(i, j int) bool {
			a, b := ordered[i], ordered[j]
			switch {
			case a.sums.tokens() != b.sums.tokens():
				return a.sums.tokens() > b.sums.tokens()
			case a.sums.requests != b.sums.requests:
				return a.sums.requests > b.sums.requests
			case a.label != b.label:
				return a.label < b.label
			}
			return a.key < b.key
		})
	}
	bucket := businessPivotColOther
	if snap.ColDim == BusinessPivotDimDay {
		bucket = businessPivotColEarlier
	}
	if len(q.ColKeys) > 0 {
		return businessPivotPinnedCols(ordered, q.ColKeys, bucket)
	}
	if len(ordered) <= q.ColLimit {
		out := make([]businessPivotShapeCol, 0, len(ordered))
		for _, c := range ordered {
			out = append(out, businessPivotShapeCol{key: c.key, label: c.label, subLabel: c.subLabel, keys: []string{c.raw}})
		}
		return out, false
	}
	// Keep the most recent days, or the heaviest models and departments; the
	// rest folds into one column so the row still adds up to its total.
	var keep, fold []businessPivotColumn
	if snap.ColDim == BusinessPivotDimDay {
		keep, fold = ordered[len(ordered)-q.ColLimit:], ordered[:len(ordered)-q.ColLimit]
	} else {
		keep, fold = ordered[:q.ColLimit], ordered[q.ColLimit:]
	}
	out := make([]businessPivotShapeCol, 0, len(keep)+1)
	rest := make([]string, 0, len(fold))
	for _, c := range fold {
		rest = append(rest, c.raw)
	}
	if bucket == businessPivotColEarlier {
		out = append(out, businessPivotShapeCol{key: bucket, keys: rest})
	}
	for _, c := range keep {
		out = append(out, businessPivotShapeCol{key: c.key, label: c.label, subLabel: c.subLabel, keys: []string{c.raw}})
	}
	if bucket == businessPivotColOther {
		out = append(out, businessPivotShapeCol{key: bucket, keys: rest})
	}
	return out, true
}

// businessPivotPinnedCols is the header a child row reuses: exactly the columns
// the root printed, in their order. A pinned column the window does not have is
// kept as a zero column, so the children stay aligned with the header; a real
// column outside the pinned list folds into the col_dim's synthetic column,
// added when the list does not name it.
func businessPivotPinnedCols(ordered []businessPivotColumn, keys []string, bucket string) ([]businessPivotShapeCol, bool) {
	real := make(map[string]businessPivotColumn, len(ordered))
	for _, c := range ordered {
		real[c.key] = c
	}
	out := make([]businessPivotShapeCol, 0, len(keys)+1)
	pinned := make(map[string]bool, len(keys))
	bucketAt := -1
	for _, k := range keys {
		pinned[k] = true
		if k == bucket {
			bucketAt = len(out)
			out = append(out, businessPivotShapeCol{key: k})
			continue
		}
		if c, ok := real[k]; ok {
			out = append(out, businessPivotShapeCol{key: k, label: c.label, subLabel: c.subLabel, keys: []string{c.raw}})
			continue
		}
		out = append(out, businessPivotShapeCol{key: k})
	}
	var rest []string
	for _, c := range ordered {
		if !pinned[c.key] {
			rest = append(rest, c.raw)
		}
	}
	if len(rest) == 0 {
		return out, false
	}
	if bucketAt >= 0 {
		out[bucketAt].keys = rest
		return out, true
	}
	if bucket == businessPivotColEarlier {
		return append([]businessPivotShapeCol{{key: bucket, keys: rest}}, out...), true
	}
	return append(out, businessPivotShapeCol{key: bucket, keys: rest}), true
}

// businessPivotColumnItems is the header of the answer: each column's totals,
// folded from its cells and its real columns' sums.
func businessPivotColumnItems(snap *BusinessPivotSnapshot, cols []businessPivotShapeCol) []BusinessPivotColumn {
	real := make(map[string]*businessPivotColumn, len(snap.cols))
	for i := range snap.cols {
		real[snap.cols[i].raw] = &snap.cols[i]
	}
	out := make([]BusinessPivotColumn, 0, len(cols))
	for _, c := range cols {
		var sums businessPivotSums
		var cells []*businessPivotCell
		for _, key := range c.keys {
			if col := real[key]; col != nil {
				sums.add(col.sums)
			}
			for i := range snap.nodes {
				if cell := snap.nodes[i].cells[key]; cell != nil {
					cells = append(cells, cell)
				}
			}
		}
		out = append(out, BusinessPivotColumn{
			Key:                 c.key,
			Label:               c.label,
			SubLabel:            c.subLabel,
			IsOther:             c.key == businessPivotColOther || c.key == businessPivotColEarlier,
			Requests:            sums.requests,
			TotalTokens:         sums.tokens(),
			Cost:                sums.cost,
			ContextReuseRate:    businessRatio(sums.cacheRead, sums.input+sums.cacheCreation+sums.cacheRead),
			AvgTokensPerRequest: businessRatio(sums.tokens(), sums.requests),
			ActiveUsers:         businessPivotUnionUsers(cells),
		})
	}
	return out
}

// businessPivotItemCells is one row's matrix: its non-zero cells, keyed by
// column key, the folded columns keeping the union of their accounts.
func businessPivotItemCells(n *businessPivotNode, cols []businessPivotShapeCol) map[string]BusinessPivotCell {
	out := make(map[string]BusinessPivotCell, len(cols))
	for _, c := range cols {
		var sums businessPivotSums
		cells := make([]*businessPivotCell, 0, len(c.keys))
		for _, key := range c.keys {
			if cell := n.cells[key]; cell != nil {
				sums.add(cell.sums)
				cells = append(cells, cell)
			}
		}
		if sums.requests == 0 {
			continue
		}
		out[c.key] = BusinessPivotCell{
			Requests:            sums.requests,
			TotalTokens:         sums.tokens(),
			Cost:                sums.cost,
			ContextReuseRate:    businessRatio(sums.cacheRead, sums.input+sums.cacheCreation+sums.cacheRead),
			AvgTokensPerRequest: businessRatio(sums.tokens(), sums.requests),
			ActiveUsers:         businessPivotUnionUsers(cells),
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// businessPivotRowCells is every cell of one row.
func businessPivotRowCells(cells map[string]*businessPivotCell) []*businessPivotCell {
	out := make([]*businessPivotCell, 0, len(cells))
	for _, c := range cells {
		out = append(out, c)
	}
	return out
}

// businessPivotUnionUsers counts the distinct accounts of the given cells: the
// union of their users, never the sum of their counts.
func businessPivotUnionUsers(cells []*businessPivotCell) int64 {
	if len(cells) == 1 {
		return int64(len(cells[0].users))
	}
	seen := make(map[int64]struct{}, len(cells)*4)
	for _, c := range cells {
		for _, uid := range c.users {
			seen[uid] = struct{}{}
		}
	}
	return int64(len(seen))
}
