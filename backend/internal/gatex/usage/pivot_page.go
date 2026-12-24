package usage

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// The pivot's answers are aggregated once (pivot.go) and then shaped here: a
// snapshot of the whole slice is ordered, ranked, filtered and paged in memory,
// while a wider slice or an export page arrives already ordered and paged. Both
// put their rows through the same derivation, so a row's shares, deltas and
// ratios never depend on which path served it.

// pivotRow is one joined row of a pivot statement: its usage in both windows and
// its display labels, before the shares and ratios are derived.
type pivotRow struct {
	hasCur, hasPrev bool
	cur             Metrics
	curCost         float64
	prevReq         int64
	prevTokens      int64
	prevCost        float64
	id              int64
	name, detail    string
	deleted         bool
	ownerUserID     int64
	ownerEmail      string
	teamID          int64
	teamName        string
	memberID        int64
	appName         string
	rank            int64
	prevRank        int64
}

// pivotRows is one statement's answer: the slice aggregates (the same on every
// row, and present even when the statement matched nothing) and the rows.
type pivotRows struct {
	totals        RankingTotals
	prevTotals    RankingTotals
	droppedCount  int64
	droppedTotals RankingTotals
	total         int64
	items         []pivotRow
}

// readPivotRows reads a pivot statement; its SELECT list is the one
// pivotSummaryCols and pivotRowCols build.
func readPivotRows(ctx context.Context, tx *sql.Tx, query string, args ...any) (*pivotRows, error) {
	out := &pivotRows{items: []pivotRow{}}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var (
			r   pivotRow
			has sql.NullBool
		)
		t, pt, dt := &out.totals, &out.prevTotals, &out.droppedTotals
		if err := rows.Scan(
			&t.Requests, &t.InputTokens, &t.OutputTokens, &t.CacheCreationTokens, &t.CacheReadTokens, &t.TotalTokens, &t.Cost,
			&pt.Requests, &pt.InputTokens, &pt.OutputTokens, &pt.CacheCreationTokens, &pt.CacheReadTokens, &pt.TotalTokens, &pt.Cost,
			&out.droppedCount,
			&dt.Requests, &dt.InputTokens, &dt.OutputTokens, &dt.CacheCreationTokens, &dt.CacheReadTokens, &dt.TotalTokens, &dt.Cost,
			&out.total,
			&has, &r.hasPrev,
			&r.cur.Requests, &r.cur.InputTokens, &r.cur.OutputTokens, &r.cur.CacheCreationTokens, &r.cur.CacheReadTokens, &r.cur.TotalTokens,
			&r.curCost, &r.prevReq, &r.prevTokens, &r.prevCost,
			&r.id, &r.name, &r.detail, &r.deleted, &r.ownerUserID, &r.ownerEmail, &r.teamID, &r.teamName, &r.memberID, &r.appName,
			&r.rank, &r.prevRank,
		); err != nil {
			return err
		}
		if has.Valid {
			r.hasCur = has.Bool
			out.items = append(out.items, r)
		}
		return nil
	}, query, args...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// shapeSnapshot orders, ranks, filters and pages a whole slice held in memory.
func shapeSnapshot(res *Pivot, snap *PivotSnapshot, q PivotQuery) {
	items := make([]PivotItem, 0, len(snap.rows))
	for _, r := range snap.rows {
		items = append(items, pivotItem(r, q.Dim))
	}
	fillPivotDerived(items, &res.Totals, &res.PrevTotals)
	sortPivotItems(items, q.SortBy, q.SortOrder)
	// The rank counts only the rows with usage now, and it is assigned before the
	// presence and the keyword narrow what is listed: a row's place in the
	// window never depends on the view it is read through.
	var n int64
	for i := range items {
		if items[i].Dropped {
			continue
		}
		n++
		items[i].Rank = n
	}
	rankPrev(items, q.SortBy, q.SortOrder)

	kept := make([]PivotItem, 0, len(items))
	for _, it := range items {
		if !pivotPresenceKeeps(q.Presence, it.Dropped) || !pivotMatchesKeyword(q.Q, it, q.Dim) {
			continue
		}
		kept = append(kept, it)
	}
	res.Total = int64(len(kept))
	res.Items = pivotPage(kept, q.Page, q.PageSize)
}

// shapeStoredPage takes a page the store already ordered, filtered and numbered.
func shapeStoredPage(res *Pivot, snap *PivotSnapshot, q PivotQuery) {
	res.Total = snap.total
	res.Items = make([]PivotItem, 0, len(snap.rows))
	for _, r := range snap.rows {
		res.Items = append(res.Items, pivotItem(r, q.Dim))
	}
	fillPivotDerived(res.Items, &res.Totals, &res.PrevTotals)
}

// pivotItem turns a joined row into the row the client reads.
func pivotItem(r pivotRow, dim string) PivotItem {
	it := PivotItem{
		Rank: r.rank, ID: r.id, Name: r.name, Detail: r.detail, Deleted: r.deleted,
		OwnerUserID: r.ownerUserID, OwnerEmail: r.ownerEmail, TeamID: r.teamID, TeamName: r.teamName,
		MemberID: r.memberID, AppName: r.appName,
		Metrics:          r.cur,
		TotalInputTokens: r.cur.InputTokens + r.cur.CacheCreationTokens + r.cur.CacheReadTokens,
		Cost:             r.curCost,
		Dropped:          !r.hasCur,
		Prev:             PivotPrev{Requests: r.prevReq, TotalTokens: r.prevTokens, Cost: r.prevCost},
	}
	it.Key = pivotRowKey(r, dim)
	if r.prevRank > 0 {
		rank := r.prevRank
		it.Prev.Rank = &rank
	}
	return it
}

// pivotRowKey is what a drill-down filters the row by: the model or application
// name, or the id as text. The application dimension's unnamed bucket and the
// group dimension's ungrouped one are "0", like the team dimension's team 0.
func pivotRowKey(r pivotRow, dim string) string {
	var key string
	switch dim {
	case PivotDimModel:
		key = r.name
	case PivotDimApp:
		key = r.name
	default:
		key = strconv.FormatInt(r.id, 10)
	}
	if key == "" && dim == PivotDimApp {
		return "0"
	}
	return key
}

// fillPivotDerived fills the shares, the ratios, the deltas and the
// contributions of every row against the slice's own totals.
func fillPivotDerived(items []PivotItem, totals, prevTotals *RankingTotals) {
	tokenDelta := totals.TotalTokens - prevTotals.TotalTokens
	costDelta := totals.Cost - prevTotals.Cost
	for i := range items {
		it := &items[i]
		it.TokenShare = share(float64(it.TotalTokens), float64(totals.TotalTokens))
		it.RequestShare = share(float64(it.Requests), float64(totals.Requests))
		it.CostShare = share(it.Cost, totals.Cost)
		it.ContextReuseRate = ratio(float64(it.CacheReadTokens), float64(it.TotalInputTokens))
		it.AvgTokensPerRequest = ratio(float64(it.TotalTokens), float64(it.Requests))
		it.CostPerMillionTokens = ratio(it.Cost*1000000, float64(it.TotalTokens))
		it.DeltaRequests = it.Requests - it.Prev.Requests
		it.DeltaTokens = it.TotalTokens - it.Prev.TotalTokens
		it.DeltaCost = it.Cost - it.Prev.Cost
		it.TokenContribution = ratio(float64(it.DeltaTokens), float64(tokenDelta))
		it.CostContribution = ratio(it.DeltaCost, costDelta)
	}
}

// share is a row's part of the slice's total, 0 without a total.
func share(v float64, total float64) float64 {
	if total <= 0 {
		return 0
	}
	return v / total
}

// ratio is a row's ratio, null without a denominator: an empty ratio is never
// mistaken for 0% and is ordered last in both directions.
func ratio(numerator, denominator float64) *float64 {
	if denominator == 0 {
		return nil
	}
	v := numerator / denominator
	return &v
}

// pivotPresenceKeeps says whether a row of the slice is listed.
func pivotPresenceKeeps(presence string, dropped bool) bool {
	switch presence {
	case PivotPresenceDropped:
		return dropped
	case PivotPresenceAll:
		return true
	default:
		return !dropped
	}
}

// pivotMatchesKeyword matches the keyword against the text that identifies the
// row in its dimension — the label plus the detail a call list can be narrowed
// by (a team's code, a user's e-mail, a key's application and owner) — case
// insensitively, as the store's statement does with lower() and strpos().
func pivotMatchesKeyword(q string, it PivotItem, dim string) bool {
	if q == "" {
		return true
	}
	k := strings.ToLower(q)
	return strings.Contains(strings.ToLower(pivotMatchText(it, dim)), k)
}

// pivotMatchText is the text pivotMatchesKeyword searches: the same columns the
// store's lmatch concatenates, read off the shaped row.
func pivotMatchText(it PivotItem, dim string) string {
	switch dim {
	case PivotDimTeam:
		return it.Name + " " + it.Detail
	case PivotDimUser:
		return it.Name + " " + it.Detail
	case PivotDimKey:
		return it.Name + " " + it.AppName + " " + it.OwnerEmail
	default: // model, app, group
		return it.Name
	}
}

// sortPivotItems orders the slice the way the store's ORDER BY would: the sort
// key's direction, nulls last in both directions, then the same tiebreak.
func sortPivotItems(items []PivotItem, sortBy, order string) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		av, aNull := pivotSortValue(a, sortBy)
		bv, bNull := pivotSortValue(b, sortBy)
		switch {
		case aNull && bNull:
		case aNull:
			return false
		case bNull:
			return true
		case av != bv:
			if order == "asc" {
				return av < bv
			}
			return av > bv
		}
		return pivotTiebreak(a, b)
	})
}

// pivotTiebreak is the total_tokens desc, requests desc, key asc tiebreak of
// every pivot order.
func pivotTiebreak(a, b *PivotItem) bool {
	if a.TotalTokens != b.TotalTokens {
		return a.TotalTokens > b.TotalTokens
	}
	if a.Requests != b.Requests {
		return a.Requests > b.Requests
	}
	if a.ID != b.ID {
		return a.ID < b.ID
	}
	return a.Name < b.Name
}

// pivotSortValue is the value of a sortable metric, and whether it is null.
func pivotSortValue(it *PivotItem, sortBy string) (float64, bool) {
	switch sortBy {
	case "requests":
		return float64(it.Requests), false
	case "input_tokens":
		return float64(it.InputTokens), false
	case "output_tokens":
		return float64(it.OutputTokens), false
	case "cache_creation_tokens":
		return float64(it.CacheCreationTokens), false
	case "cache_read_tokens":
		return float64(it.CacheReadTokens), false
	case "total_tokens":
		return float64(it.TotalTokens), false
	case "total_input_tokens":
		return float64(it.TotalInputTokens), false
	case "cost":
		return it.Cost, false
	case "delta_requests":
		return float64(it.DeltaRequests), false
	case "delta_tokens":
		return float64(it.DeltaTokens), false
	case "delta_cost":
		return it.DeltaCost, false
	case "context_reuse_rate":
		return deref(it.ContextReuseRate)
	case "avg_tokens_per_request":
		return deref(it.AvgTokensPerRequest)
	default: // cost_per_million_tokens
		return deref(it.CostPerMillionTokens)
	}
}

func deref(v *float64) (float64, bool) {
	if v == nil {
		return 0, true
	}
	return *v, false
}

// rankPrev assigns each row its place among the rows with usage in the previous
// window. Only the three figures the previous window keeps are known, so a sort
// on a metric it does not keep ranks it by the tokens it does keep.
func rankPrev(items []PivotItem, sortBy, order string) {
	idx := make([]int, 0, len(items))
	for i := range items {
		if items[i].Prev.Requests > 0 {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(x, y int) bool {
		a, b := &items[idx[x]], &items[idx[y]]
		av, bv := pivotPrevValue(a, sortBy), pivotPrevValue(b, sortBy)
		if av != bv {
			if order == "asc" {
				return av < bv
			}
			return av > bv
		}
		if a.Prev.TotalTokens != b.Prev.TotalTokens {
			return a.Prev.TotalTokens > b.Prev.TotalTokens
		}
		if a.Prev.Requests != b.Prev.Requests {
			return a.Prev.Requests > b.Prev.Requests
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Name < b.Name
	})
	for n, i := range idx {
		rank := int64(n + 1)
		items[i].Prev.Rank = &rank
	}
}

// pivotPrevValue is pivotSortValue's previous-window counterpart.
func pivotPrevValue(it *PivotItem, sortBy string) float64 {
	switch sortBy {
	case "requests", "delta_requests":
		return float64(it.Prev.Requests)
	case "cost", "delta_cost":
		return it.Prev.Cost
	}
	return float64(it.Prev.TotalTokens)
}

// pivotPage cuts one page out of the kept rows.
func pivotPage(items []PivotItem, page, pageSize int) []PivotItem {
	start := (page - 1) * pageSize
	if start >= len(items) || start < 0 {
		return []PivotItem{}
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

// pivotFilterLabels resolves the display labels of the filters in force, in the
// transaction that read the slice, without trusting any text the caller sent:
// the labels are read by primary key, and a caller who is not the platform
// administrator only sees the teams inside their own scope.
func pivotFilterLabels(ctx context.Context, tx *sql.Tx, f PivotFilter, actorScopePath string, platform bool, memberIDs []int64) (map[string]string, error) {
	out := map[string]string{}
	if f.Model != "" {
		out["model"] = f.Model
	}
	if f.App != "" {
		out["app"] = f.App
	}
	lookup := func(query string, id int64) (string, bool, error) {
		var name sql.NullString
		err := tx.QueryRowContext(ctx, query, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return name.String, name.Valid, nil
	}
	if f.TeamID > 0 {
		var name, path string
		err := tx.QueryRowContext(ctx, `SELECT name, path FROM gatex_teams WHERE id = $1`, f.TeamID).Scan(&name, &path)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, err
		case platform || domain.InScope(actorScopePath, path):
			out["team_id"] = name
		}
	}
	// A team administrator's key and user filters are only labelled for the
	// members of their own teams; anything else would name another team's
	// entities.
	inMembers := func(id int64) bool {
		if platform {
			return true
		}
		for _, m := range memberIDs {
			if m == id {
				return true
			}
		}
		return false
	}
	if f.UserID > 0 && inMembers(f.UserID) {
		name, ok, err := lookup(`SELECT COALESCE(NULLIF(uu.display_name, ''), NULLIF(uu.email, ''),
  NULLIF(us.username, ''), us.email, '') AS name
  FROM gatex_gateway_users us
  LEFT JOIN gatex_members um ON um.native_user_id = us.id
  LEFT JOIN gatex_users uu ON uu.id = um.gatex_user_id
  WHERE us.id = $1`, f.UserID)
		if err != nil {
			return nil, err
		}
		if ok {
			out["user_id"] = name
		}
	}
	if f.APIKeyID > 0 {
		owner, ok, err := lookup(`SELECT user_id::text AS name FROM api_keys WHERE id = $1`, f.APIKeyID)
		if err != nil {
			return nil, err
		}
		if ok {
			if native, err := strconv.ParseInt(owner, 10, 64); err == nil && inMembers(native) {
				if name, ok, err := lookup(`SELECT name AS name FROM api_keys WHERE id = $1`, f.APIKeyID); err != nil {
					return nil, err
				} else if ok {
					out["api_key_id"] = name
				}
			}
		}
	}
	// A group is not another team's secret: a team administrator drills into one
	// and shares the link, so its name is resolved for them too.
	if f.GroupID > 0 {
		name, ok, err := lookup(`SELECT name FROM groups WHERE id = $1`, f.GroupID)
		if err != nil {
			return nil, err
		}
		if ok {
			out["group_id"] = name
		}
	}
	return out, nil
}
