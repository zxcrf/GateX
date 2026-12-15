package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Usage pivot (docs/gatex/design/usage-pivot.md): GET /admin/dashboard/pivot
// for the platform, GET /teams/:id/usage/pivot for a team (and its subtree).
//
// The window is either a calendar period, period=day|week|month with the
// date it holds (date=YYYY-MM-DD, default today) in timezone, or a custom
// [start_time, end_time) like the dashboard's; it is compared with the period
// before it (the stretch of the same length for a custom window).

// pivotWindow reads the window of a pivot.
func pivotWindow(c *gin.Context) (usage.PivotWindow, *time.Location, bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return usage.PivotWindow{}, nil, false
	}
	period := strings.TrimSpace(c.Query("period"))
	switch period {
	case "", usage.PivotPeriodCustom:
		start, end, _, ok := dashboardRange(c)
		if !ok {
			return usage.PivotWindow{}, nil, false
		}
		w, err := usage.CustomWindow(start, end)
		if err != nil {
			fail(c, err, nil)
			return w, nil, false
		}
		return w, loc, true
	case usage.PivotPeriodDay, usage.PivotPeriodWeek, usage.PivotPeriodMonth:
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid period")
		return usage.PivotWindow{}, nil, false
	}
	anchor := time.Now()
	if raw := strings.TrimSpace(c.Query("date")); raw != "" {
		var err error
		if anchor, err = time.ParseInLocation("2006-01-02", raw, loc); err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid date")
			return usage.PivotWindow{}, nil, false
		}
	}
	w, err := usage.PeriodWindow(period, anchor, loc)
	if err != nil {
		fail(c, err, nil)
		return w, nil, false
	}
	return w, loc, true
}

// pivotQuery reads the dimension, the filters, the order and the page. A
// page size above usage.MaxRankPageSize (the CSV export's one page) is
// capped; the answer's page_size says the size used.
func pivotQuery(c *gin.Context) (usage.PivotQuery, bool) {
	q := usage.PivotQuery{
		Dim:       strings.TrimSpace(c.Query("dim")),
		SortBy:    strings.TrimSpace(c.Query("sort_by")),
		SortOrder: strings.ToLower(strings.TrimSpace(c.Query("sort_order"))),
	}
	f := &q.Filter
	var ok bool
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return q, false
	}
	for _, p := range []struct {
		name string
		dst  *int64
	}{{"api_key_id", &f.APIKeyID}, {"user_id", &f.UserID}, {"team_id", &f.TeamID}, {"group_id", &f.GroupID}} {
		if *p.dst, ok = queryID(c, p.name); !ok {
			return q, false
		}
	}
	if f.Unassigned, ok = queryBool(c, "unassigned"); !ok {
		return q, false
	}
	if raw := c.Query("page"); raw != "" {
		v, ok := parseID(raw)
		if !ok || v > math.MaxInt32 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid page")
			return q, false
		}
		q.Page = int(v)
	}
	if raw := c.Query("page_size"); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid page_size")
			return q, false
		}
		q.PageSize = int(min(v, usage.MaxRankPageSize))
	}
	// Checked here so a bad query is never single-flighted with a good one.
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return q, false
	}
	return q, true
}

// dashboardPivot is GET /admin/dashboard/pivot, with the dashboard's 30 s
// cache for the pages the table shows (an export reads on its own context).
func (a *API) dashboardPivot(c *gin.Context) {
	w, loc, ok := pivotWindow(c)
	if !ok {
		return
	}
	q, ok := pivotQuery(c)
	if !ok {
		return
	}
	if q.PageSize > usage.MaxRankViewPageSize {
		res, err := a.d.Usage.PlatformPivot(c.Request.Context(), w, q)
		if err != nil {
			fail(c, err, nil)
			return
		}
		response.Success(c, res)
		return
	}
	f := q.Filter
	key := fmt.Sprintf("pivot|%s|%d|%d|%d|%d|%s|%q|%d|%d|%d|%t|%d|%q|%q|%d|%d", w.Period,
		w.Start.UnixNano(), w.End.UnixNano(), w.PrevStart.UnixNano(), w.PrevEnd.UnixNano(), loc.String(),
		f.Model, f.APIKeyID, f.UserID, f.TeamID, f.Unassigned, f.GroupID,
		q.Dim, q.SortBy+" "+q.SortOrder, q.Page, q.PageSize)
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.PlatformPivot(ctx, w, q)
	})
}

// teamPivot is GET /teams/:id/usage/pivot (subtree=1: the team's subtree).
// The scope is the caller's: a team admin never reads outside their teams,
// nor the upstream admins' usage.
func (a *API) teamPivot(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	w, _, ok := pivotWindow(c)
	if !ok {
		return
	}
	q, ok := pivotQuery(c)
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.TeamPivot(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, sub, w, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}
