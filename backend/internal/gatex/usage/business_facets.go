package usage

import (
	"context"
	"database/sql"
	"fmt"
)

// Faceted filter candidates of the operations report (#200): the models and the
// task categories the window actually holds, so the slicers offer what can be
// selected instead of a free-text guess.
//
// The read comes from whichever source the pivot itself reads (#197): the src
// CTE over the summaries, or — with the rollup read switched off — the raw
// table. usage_logs is only ever touched when the pivot touches it too, so
// wiping the truth table cannot change a rollup-mode answer.
type BusinessFacets struct {
	Models         []string `json:"models"`
	TaskCategories []string `json:"task_categories"`
}

// BusinessFacets reads the candidates of one scope and window. A scope outside
// the actor's path is domain.ErrNotFound, a bad window its window error.
func (s *Service) BusinessFacets(ctx context.Context, sc BusinessScope, w BusinessWindow) (BusinessFacets, error) {
	// Never nil: an empty window answers [] so the JSON is a list, not null.
	facets := BusinessFacets{Models: []string{}, TaskCategories: []string{}}
	if err := w.validate(); err != nil {
		return facets, err
	}
	bs, err := s.businessScope(ctx, sc)
	if err != nil {
		return facets, err
	}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		_, memberList, err := businessMemberRows(ctx, tx, bs)
		if err != nil {
			return err
		}
		scopeUserIDs := businessScopeUserIDs(bs, memberList)

		// The source of the pivot: `src` when the summaries answer, the raw table
		// otherwise. Each branch names its own expressions and argument list.
		var (
			with  string
			from  string
			where string
			args  []any
			model string
			task  string
		)
		if s.usageRollupEnabled() {
			segs, err := s.businessPlanSegments(ctx, tx, w.Start, w.effectiveEnd(), w.Location(), true)
			if err != nil {
				return err
			}
			a := &sqlArgs{}
			with = businessSrcCTE(a, segs, w.Location())
			from = "\nFROM src"
			var conds []string
			if c := bs.srcUsageCond(a, scopeUserIDs); c != "" {
				conds = append(conds, c)
			}
			where, args = businessWhere(conds...), a.args
			model, task = "src.model", "src.task_macro"
		} else {
			a := newSQLArgs(w.Start, w.effectiveEnd())
			from = "\nFROM usage_logs ul" + businessPivotTaskJoin
			conds := []string{businessWindowCond}
			if c := bs.usageCondFor(a.param, scopeUserIDs); c != "" {
				conds = append(conds, c)
			}
			where, args = businessWhere(conds...), a.args
			// The raw row's model is COALESCEd like the pivot's key, so an empty
			// value is dropped below instead of offered as a choice.
			model, task = `COALESCE(ul.model, '')`, businessPivotTaskKey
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
			}, with+`SELECT DISTINCT `+expr+from+where+` ORDER BY 1`, args...)
			return out, err
		}
		if facets.Models, err = values(model); err != nil {
			return err
		}
		facets.TaskCategories, err = values(task)
		return err
	})
	if err != nil {
		return BusinessFacets{Models: []string{}, TaskCategories: []string{}},
			fmt.Errorf("gatex usage: business facets: %w", err)
	}
	return facets, nil
}
