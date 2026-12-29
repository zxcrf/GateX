package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Business usage board (docs/gatex/design/business-token-board.md):
// GET /admin/dashboard/business/{summary,activity,rankings} for the whole
// platform, GET /team/teams/:id/usage/business/{summary,activity,rankings} for
// one team (and, by default, its subtree).
//
// The window is a calendar month (the default), a calendar week, or a custom
// [start_time, end_time). A period that is still running is cut at the snapshot
// instant (effective_end) and compared with the same elapsed stretch of the
// period before it, so a month read on the 3rd is compared with the first 3 days
// of the previous month.
//
// The platform and team answers go through the dashboard's 30 s cache
// (dashboardServe, every key prefixed "biz:"), so a renamed application is
// dropped from both the moment it is saved (teamsvc.SetKeyApp, which any write
// path goes through). The rankings cache one snapshot of the scope and window and
// shape it per request (ShapeBusinessRankings), so switching the department
// order, the key/application rows, the keyword or a limit reads no SQL. Team
// routes verify scope via CheckBusinessScope before looking up the cache so an
// out-of-scope caller never reads another team's cached answer.

const (
	// businessCachePrefix prefixes every key of the board in the dashboard
	// cache; they are dropped when an application name changes
	// (API.InvalidateKeyAppCache, called from teamsvc.SetKeyApp).
	businessCachePrefix = "biz:"

	businessPeriodMonth  = usage.PivotPeriodMonth
	businessPeriodWeek   = usage.PivotPeriodWeek
	businessPeriodCustom = usage.PivotPeriodCustom
)

// businessWindow reads the window of a board read and the stretch it is compared
// with: period (month by default, never day), the date that period holds, or
// start_time/end_time for a custom window, in timezone. The calendar bounds are
// computed here, the cut of a running period in usage.BusinessWindowOf.
func businessWindow(c *gin.Context) (usage.BusinessWindow, bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return usage.BusinessWindow{}, false
	}
	period := strings.TrimSpace(c.Query("period"))
	switch period {
	case "":
		period = businessPeriodMonth
	case businessPeriodMonth, businessPeriodWeek, businessPeriodCustom:
	default:
		// day is refused on purpose, unlike the pivot: this board answers a
		// period and the same stretch of the one before it.
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid period")
		return usage.BusinessWindow{}, false
	}
	var w usage.PivotWindow
	if period == businessPeriodCustom {
		start, end, _, ok := dashboardRange(c)
		if !ok {
			return usage.BusinessWindow{}, false
		}
		custom, err := usage.CustomWindow(start, end)
		if err != nil {
			fail(c, err, nil)
			return usage.BusinessWindow{}, false
		}
		w = custom
	} else {
		anchor := time.Now()
		if raw := strings.TrimSpace(c.Query("date")); raw != "" {
			var err error
			if anchor, err = time.ParseInLocation("2006-01-02", raw, loc); err != nil {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid date")
				return usage.BusinessWindow{}, false
			}
		}
		calendar, err := usage.PeriodWindow(period, anchor, loc)
		if err != nil {
			fail(c, err, nil)
			return usage.BusinessWindow{}, false
		}
		w = calendar
	}
	bw, err := usage.BusinessWindowOf(w.Period, w.Start, w.End, w.PrevStart, w.PrevEnd, time.Now(), loc)
	if err != nil {
		fail(c, err, nil)
		return usage.BusinessWindow{}, false
	}
	return bw, true
}

// businessCacheKey is the cache key of a board answer: every input of the read
// behind it, the window's own instant included. A rankings snapshot is keyed
// without the query, whose shapings are applied to the cached snapshot.
func businessCacheKey(section string, w usage.BusinessWindow, extra ...any) string {
	return fmt.Sprintf("%s%s|%s|%d|%d|%d|%d|%d|%t|%s|%v", businessCachePrefix, section, w.Period,
		w.Start.UnixNano(), w.End.UnixNano(), w.EffectiveEnd.UnixNano(), w.PrevStart.UnixNano(),
		w.PrevEnd.UnixNano(), w.IsPartial, w.Location().String(), extra)
}

// businessSubtree reads subtree: 1 (the default) covers the team's descendants,
// only an explicit 0 narrows the read to the team itself.
func businessSubtree(c *gin.Context) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(c.Query("subtree"))) {
	case "", "1", "true":
		return true, true
	case "0", "false":
		return false, true
	}
	failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid subtree")
	return false, false
}

// teamBusinessScope is the scope of a team board read: the path of the team,
// which the service checks against the caller's own (an out-of-scope team is a
// 404, like a missing one), the caller's platform flag (it hides the upstream
// administrators' usage) and whether the subtree is covered.
func teamBusinessScope(c *gin.Context) (usage.BusinessScope, bool) {
	id, ok := pathID(c, "id")
	if !ok {
		return usage.BusinessScope{}, false
	}
	subtree, ok := businessSubtree(c)
	if !ok {
		return usage.BusinessScope{}, false
	}
	sc := scopeOf(c)
	return usage.BusinessScope{
		ActorScopePath: sc.Actor.Scope(),
		Platform:       sc.Platform,
		TeamID:         id,
		Subtree:        subtree,
	}, true
}

// businessRankingsQuery reads the rankings' own parameters. Their values are
// the service's to accept (usage.BusinessRankingsQuery.normalize: dept_sort
// tokens|low_penetration, key_mode key|app, three limits of 1..100 defaulting
// to 20, a keyword of at most 100 characters): an unaccepted one is
// usage.ErrInvalidBusinessQuery, a 400 GATEX_INVALID_REQUEST.
func businessRankingsQuery(c *gin.Context) (usage.BusinessRankingsQuery, bool) {
	q := usage.BusinessRankingsQuery{
		DeptSort: strings.TrimSpace(c.Query("dept_sort")),
		KeyMode:  strings.TrimSpace(c.Query("key_mode")),
	}
	var ok bool
	if q.DeptLimit, ok = businessLimit(c, "dept_limit"); !ok {
		return q, false
	}
	if q.KeyLimit, ok = businessLimit(c, "key_limit"); !ok {
		return q, false
	}
	if q.UserLimit, ok = businessLimit(c, "user_limit"); !ok {
		return q, false
	}
	q.Q, ok = queryText(c, "q", usage.MaxBusinessQueryLen)
	return q, ok
}

// businessLimit reads one optional row limit; absent is 0 and leaves the
// service's default, a value above usage.MaxBusinessLimit is its refusal
// (ErrInvalidBusinessQuery).
func businessLimit(c *gin.Context, name string) (int, bool) {
	v, ok := queryID(c, name)
	if !ok {
		return 0, false
	}
	return int(v), true
}

func (a *API) businessSummary(c *gin.Context) {
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServe(c, businessCacheKey("summary", w), func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessSummary(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) businessActivity(c *gin.Context) {
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServe(c, businessCacheKey("activity", w), func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessActivity(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) businessRankings(c *gin.Context) {
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessRankingsQuery(c)
	if !ok {
		return
	}
	// The query is validated here (a 400 before any read) and applied after the
	// cached snapshot: it is not part of the key.
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("rankings", w)
	a.businessRankingsServe(c, key, q, func(ctx context.Context) (*usage.BusinessRankingsSnapshot, error) {
		return a.d.Usage.BusinessRankingsSnapshot(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

// businessRankingsServe answers a rankings read from the cached snapshot of its
// scope and window: the request's own shaping (department order, key or
// application rows, keyword, limits) is applied to the snapshot, so switching
// any of them reads no SQL. A key's application rename drops the snapshot with
// the rest of the "biz:" answers (InvalidateKeyAppCache).
func (a *API) businessRankingsServe(c *gin.Context, key string, q usage.BusinessRankingsQuery, load func(ctx context.Context) (*usage.BusinessRankingsSnapshot, error)) {
	v, hit, err := a.dash.get(key, func() (any, error) {
		return load(context.WithoutCancel(c.Request.Context()))
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	snap, ok := v.(*usage.BusinessRankingsSnapshot)
	if !ok {
		fail(c, errors.New("gatex httpapi: business rankings cache answered no snapshot"), nil)
		return
	}
	if hit {
		c.Header("X-Dashboard-Cache", "hit")
	} else {
		c.Header("X-Dashboard-Cache", "miss")
	}
	response.Success(c, usage.ShapeBusinessRankings(snap, q))
}

func (a *API) teamBusinessSummary(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-summary", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessSummary(ctx, sc, w)
	})
}

func (a *API) teamBusinessActivity(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-activity", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessActivity(ctx, sc, w)
	})
}

// businessPivotQuery reads the level to expand and the exact filters of the
// levels above. The whole query is validated by the service
// (usage.BusinessPivotQuery.Normalize): an unaccepted dims, level or filter is
// usage.ErrInvalidBusinessQuery, a 400.
func businessPivotQuery(c *gin.Context) (usage.BusinessPivotQuery, bool) {
	q := usage.BusinessPivotQuery{
		Dims:      strings.Split(strings.TrimSpace(c.Query("dims")), ","),
		SortBy:    strings.TrimSpace(c.Query("sort_by")),
		SortOrder: strings.ToLower(strings.TrimSpace(c.Query("sort_order"))),
		ColDim:    strings.TrimSpace(c.Query("col_dim")),
	}
	// The matrix's own parameters: col_dim crosses the level's rows with one
	// more dimension, col_limit and col_keys shape that matrix in Go (they are
	// not part of the cached level's key). The list is bounded by the service.
	if keys, ok := queryText(c, "col_keys", usage.MaxBusinessPivotColKeys*(usage.MaxBusinessPivotColKeyLen+1)); !ok {
		return q, false
	} else if keys != "" {
		q.ColKeys = strings.Split(keys, ",")
	}
	if raw := strings.TrimSpace(c.Query("col_limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid col_limit")
			return q, false
		}
		q.ColLimit = v
	}
	if raw := strings.TrimSpace(c.Query("level")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid level")
			return q, false
		}
		q.Level = v
	}
	f := &q.Filter
	var ok bool
	if f.DeptID, ok = queryID(c, "dept_id"); !ok {
		return q, false
	}
	if f.DeptSelf, ok = queryBool(c, "dept_self"); !ok {
		return q, false
	}
	if f.DeptFallback, ok = queryBool(c, "dept_fallback"); !ok {
		return q, false
	}
	if f.UserID, ok = queryID(c, "user_id"); !ok {
		return q, false
	}
	if f.APIKeyID, ok = queryID(c, "api_key_id"); !ok {
		return q, false
	}
	if f.APIKeyNone, ok = queryBool(c, "api_key_none"); !ok {
		return q, false
	}
	if f.Model, ok = queryText(c, "model", usage.MaxBusinessPivotModelLen); !ok {
		return q, false
	}
	if f.Day, ok = queryText(c, "day", 10); !ok {
		return q, false
	}
	var limit int64
	if limit, ok = queryID(c, "limit"); !ok {
		return q, false
	}
	q.Limit = int(limit)
	if q.Q, ok = queryText(c, "q", usage.MaxBusinessQueryLen); !ok {
		return q, false
	}
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return q, false
	}
	return q, true
}

// businessPivotCacheExtra is everything the level's aggregation reads: the
// hierarchy, the level, the parent filters and the matrix's column dimension.
// The request's own sort, keyword, limit, col_limit and col_keys are not part of
// it and shape the cached level.
func businessPivotCacheExtra(q usage.BusinessPivotQuery) []any {
	f := q.Filter
	return []any{
		strings.Join(q.Dims, ","), q.Level,
		f.DeptID, f.DeptSelf, f.DeptFallback, f.UserID, f.APIKeyID, f.APIKeyNone, f.Model, f.Day,
		q.ColDim,
	}
}

// businessPivotServe answers a level from the cached read of its scope, window,
// hierarchy and parent filters, applying the request's own sort, keyword and
// limit to it.
func (a *API) businessPivotServe(c *gin.Context, key string, q usage.BusinessPivotQuery, load func(ctx context.Context) (*usage.BusinessPivotSnapshot, error)) {
	v, hit, err := a.dash.get(key, func() (any, error) {
		return load(context.WithoutCancel(c.Request.Context()))
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	snap, ok := v.(*usage.BusinessPivotSnapshot)
	if !ok {
		fail(c, errors.New("gatex httpapi: business pivot cache answered no snapshot"), nil)
		return
	}
	if hit {
		c.Header("X-Dashboard-Cache", "hit")
	} else {
		c.Header("X-Dashboard-Cache", "miss")
	}
	response.Success(c, usage.ShapeBusinessPivot(snap, q))
}

// businessPivot is GET /admin/dashboard/business/pivot: one level of the
// platform's multi-level tree pivot.
func (a *API) businessPivot(c *gin.Context) {
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessPivotQuery(c)
	if !ok {
		return
	}
	key := businessCacheKey("pivot", w, businessPivotCacheExtra(q)...)
	a.businessPivotServe(c, key, q, func(ctx context.Context) (*usage.BusinessPivotSnapshot, error) {
		return a.d.Usage.BusinessPivotSnapshot(ctx, usage.BusinessScope{Platform: true}, w, q)
	})
}

// teamBusinessPivot is GET /team/teams/:id/usage/business/pivot: the same level
// inside one team (and, by default, its subtree). The scope is checked before
// the cache, so an out-of-scope caller never reads another team's warm level.
func (a *API) teamBusinessPivot(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessPivotQuery(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-pivot", w, append([]any{sc.TeamID, sc.Subtree, sc.Platform}, businessPivotCacheExtra(q)...)...)
	a.businessPivotServe(c, key, q, func(ctx context.Context) (*usage.BusinessPivotSnapshot, error) {
		return a.d.Usage.BusinessPivotSnapshot(ctx, sc, w, q)
	})
}

func (a *API) teamBusinessRankings(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessRankingsQuery(c)
	if !ok {
		return
	}
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-rankings", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.businessRankingsServe(c, key, q, func(ctx context.Context) (*usage.BusinessRankingsSnapshot, error) {
		return a.d.Usage.BusinessRankingsSnapshot(ctx, sc, w)
	})
}
