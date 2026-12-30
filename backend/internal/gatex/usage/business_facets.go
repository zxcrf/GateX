package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
)

// Faceted filter candidates of the operations report (#200, #201): the models,
// task categories, departments, accounts and keys the window actually holds, so
// the slicers offer what can be selected instead of a free-text guess.
//
// The read comes from whichever source the pivot itself reads (#197): the src
// CTE over the summaries, or — with the rollup read switched off — the raw
// table. usage_logs is only ever touched when the pivot touches it too, so
// wiping the truth table cannot change a rollup-mode answer.
//
// The organisation and identity candidates are the window's usage narrowed by the
// scope's own user condition, then labelled from the member, team and key tables:
// an account or a team outside the caller's path never appears, and a key is only
// ever named by its mask (store.MaskedKeyExpr).
type BusinessFacets struct {
	Models         []string `json:"models"`
	TaskCategories []string `json:"task_categories"`
	// Depts are the departments the window's accounts belong to now (SCD Type 1):
	// a direct child team of the view root, "self" for the root's own members and
	// "fallback" for the usage no onboarded member row owns.
	Depts []BusinessFacetOption `json:"depts"`
	// Users are the accounts with usage in the window.
	Users []BusinessFacetOption `json:"users"`
	// APIKeys are the keys with usage in the window, plus "none" for the rows
	// without one. The mask is the only form of the value that leaves the query.
	APIKeys []BusinessFacetOption `json:"api_keys"`
}

// BusinessFacetOption is one candidate of a slicer: the value the query carries
// back, and the two lines the picker shows.
type BusinessFacetOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Sub   string `json:"sub"`
}

// businessFacetCandidateLimit bounds one candidate list: a picker is a menu, not
// a data dump, and the panel offers its own search past a dozen entries.
const businessFacetCandidateLimit = 5000

// emptyBusinessFacets answers lists, never null, for a window that holds nothing.
func emptyBusinessFacets() BusinessFacets {
	return BusinessFacets{
		Models: []string{}, TaskCategories: []string{},
		Depts: []BusinessFacetOption{}, Users: []BusinessFacetOption{}, APIKeys: []BusinessFacetOption{},
	}
}

// BusinessFacets reads the candidates of one scope and window. A scope outside
// the actor's path is domain.ErrNotFound, a bad window its window error.
func (s *Service) BusinessFacets(ctx context.Context, sc BusinessScope, w BusinessWindow) (BusinessFacets, error) {
	facets := emptyBusinessFacets()
	if err := w.validate(); err != nil {
		return facets, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return facets, err
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		members, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		scopeUserIDs := businessScopeUserIDs(bs, memberList)

		// The source of the pivot: `src` when the summaries answer, the raw table
		// otherwise. Each branch names its own expressions, predicates and
		// argument list; the candidate reads below share them.
		var (
			with  string
			from  string
			conds []string
			args  []any
			model string
			task  string
			user  string
			key   string
		)
		if s.usageRollupEnabled() {
			segs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true)
			if err != nil {
				return err
			}
			a := &sqlArgs{}
			with, from = businessSrcCTE(a, segs, w.Location()), "\nFROM src"
			if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
				conds = append(conds, c)
			}
			args = a.args
			model, task, user, key = "src.model", "src.task_macro", "src.user_id", "src.api_key_id"
		} else {
			a := newSQLArgs(w.Start, w.effectiveEnd())
			with, from = "", "\nFROM usage_logs ul"+businessPivotTaskJoin
			conds = append(conds, businessWindowCond)
			if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
				conds = append(conds, c)
			}
			args = a.args
			// The raw row's model is COALESCEd like the pivot's key, so an empty
			// value is dropped below instead of offered as a choice; the key's 0
			// is the same "no key" the pivot's key dimension reads.
			model, task = `COALESCE(ul.model, '')`, businessPivotTaskKey
			user, key = "ul.user_id", `COALESCE(ul.api_key_id, 0)`
		}
		candidate := func(expr string) string {
			return with + `SELECT DISTINCT ` + expr + from + businessWhere(conds...) +
				` ORDER BY 1 LIMIT ` + strconv.Itoa(businessFacetCandidateLimit)
		}

		values := func(expr string) ([]string, error) {
			out := []string{}
			err := eachRow(ctx, tx, func(rows *sql.Rows) error {
				var v string
				if err := rows.Scan(&v); err != nil {
					return err
				}
				// An empty model is not a selectable slicer: the comma-joined
				// query parameter cannot express it.
				if v != "" {
					out = append(out, v)
				}
				return nil
			}, candidate(expr), args...)
			return out, err
		}
		// ids is values for an integer column: the accounts and the keys the
		// window holds, each list capped like the text ones.
		ids := func(expr string) ([]int64, error) {
			out := []int64{}
			err := eachRow(ctx, tx, func(rows *sql.Rows) error {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return err
				}
				out = append(out, id)
				return nil
			}, candidate(expr), args...)
			return out, err
		}
		if facets.Models, err = values(model); err != nil {
			return err
		}
		if facets.TaskCategories, err = values(task); err != nil {
			return err
		}
		userIDs, err := ids(user)
		if err != nil {
			return err
		}
		keyIDs, err := ids(key)
		if err != nil {
			return err
		}
		if facets.Depts, err = businessDeptFacets(ctx, tx, bs, memberList, userIDs); err != nil {
			return err
		}
		if facets.Users, err = businessUserFacets(ctx, tx, members, userIDs); err != nil {
			return err
		}
		facets.APIKeys, err = businessKeyFacets(ctx, tx, bs, keyIDs)
		return err
	})
	if err != nil {
		return emptyBusinessFacets(), fmt.Errorf("gatex usage: business facets: %w", err)
	}
	return facets, nil
}

// businessDeptFacets maps the window's accounts to the department they belong to
// now and names it from the team tree: the root's own bucket is "self", a direct
// child team of the root is that team's id (its subtree rolls up into it), and an
// account no onboarded member row owns adds the "fallback" pick.
func businessDeptFacets(ctx context.Context, tx *sql.Tx, bs *businessScope, memberList []*businessMember, userIDs []int64) ([]BusinessFacetOption, error) {
	out := []BusinessFacetOption{}
	if len(userIDs) == 0 {
		return out, nil
	}
	teams, root, err := businessTeams(ctx, tx, bs)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return out, nil
	}
	names, codes, ids := businessExportDeptBuckets(teams, root)
	listed := make(map[int64]*businessMember, len(memberList))
	for _, m := range memberList {
		if m.listed {
			listed[m.nativeUserID] = m
		}
	}
	seen := map[string]bool{}
	fallback := false
	for _, id := range userIDs {
		m := listed[id]
		if m == nil {
			fallback = true
			continue
		}
		bucket := businessDeptBucket(root.Path, m.path)
		if seen[bucket] {
			continue
		}
		seen[bucket] = true
		opt := BusinessFacetOption{Label: names[bucket], Sub: codes[bucket]}
		if bucket == root.Path {
			opt.Value = businessPivotPickSelf
		} else {
			// The pick is the bucket's own team: a member of a grandchild team
			// still picks the direct child the board shows it under (#201).
			opt.Value = strconv.FormatInt(ids[bucket], 10)
		}
		if opt.Label == "" {
			opt.Label = opt.Value
		}
		out = append(out, opt)
	}
	if fallback {
		out = append(out, BusinessFacetOption{Value: businessPivotPickFallback, Label: "无主账号"})
	}
	sortFacetOptions(out)
	return out, nil
}

// businessUserFacets names the window's accounts from their member row, else from
// the upstream account: never a figure, only who they are.
func businessUserFacets(ctx context.Context, tx *sql.Tx, members map[int64]*businessMember, userIDs []int64) ([]BusinessFacetOption, error) {
	out := make([]BusinessFacetOption, 0, len(userIDs))
	missing := make([]int64, 0)
	for _, id := range userIDs {
		opt := BusinessFacetOption{Value: strconv.FormatInt(id, 10), Label: strconv.FormatInt(id, 10)}
		if m := members[id]; m != nil {
			if name := m.name(); name != "" {
				opt.Label = name
			}
			opt.Sub = m.email()
		} else {
			missing = append(missing, id)
		}
		out = append(out, opt)
	}
	upstream, err := businessPivotUpstreamEmails(ctx, tx, missing)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Sub != "" {
			continue
		}
		if id, err := strconv.ParseInt(out[i].Value, 10, 64); err == nil {
			if email := upstream[id]; email != "" {
				out[i].Label, out[i].Sub = email, email
			}
		}
	}
	sortFacetOptions(out)
	return out, nil
}

// businessKeyFacets names the window's keys with the database's mask; the value
// itself never leaves the query. The 0 bucket adds the "none" pick, the rows
// without a key.
func businessKeyFacets(ctx context.Context, tx *sql.Tx, bs *businessScope, keyIDs []int64) ([]BusinessFacetOption, error) {
	out := make([]BusinessFacetOption, 0, len(keyIDs)+1)
	ids := make([]int64, 0, len(keyIDs))
	for _, id := range keyIDs {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	metas, err := businessKeyMetaRows(ctx, tx, bs, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		opt := BusinessFacetOption{Value: strconv.FormatInt(id, 10), Label: strconv.FormatInt(id, 10)}
		if m := metas[id]; m != nil {
			if m.name != "" {
				opt.Label = m.name
			}
			opt.Sub = m.masked
			if opt.Sub == "" {
				opt.Sub = m.ownerName
			}
		}
		out = append(out, opt)
	}
	if len(ids) < len(keyIDs) {
		out = append(out, BusinessFacetOption{Value: businessPivotPickNone, Label: "无 Key"})
	}
	sortFacetOptions(out)
	return out, nil
}

// sortFacetOptions orders a picker by the label it shows, then by value.
func sortFacetOptions(opts []BusinessFacetOption) {
	sort.Slice(opts, func(i, j int) bool {
		if opts[i].Label != opts[j].Label {
			return opts[i].Label < opts[j].Label
		}
		return opts[i].Value < opts[j].Value
	})
}
