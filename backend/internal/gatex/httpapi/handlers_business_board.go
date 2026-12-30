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
// GET /admin/dashboard/business/{summary,activity,pivot} for the whole
// platform, GET /team/teams/:id/usage/business/{summary,activity,pivot} for
// one team (and, by default, its subtree). Both pivots also answer .../export:
// a streamed .zip of the flat rows, which never goes through the cache.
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
// path goes through). The pivot caches one snapshot of the scope and window and
// shapes it per request (ShapeBusinessPivot), so switching the sort, the keyword
// or a limit reads no SQL. Team routes verify scope via CheckBusinessScope
// before looking up the cache so an out-of-scope caller never reads another
// team's cached answer.

const (
	// businessCachePrefix prefixes every key of the board in the dashboard
	// cache; they are dropped when an application name changes
	// (API.InvalidateKeyAppCache, called from teamsvc.SetKeyApp).
	businessCachePrefix = "biz:"

	businessPeriodMonth  = usage.PivotPeriodMonth
	businessPeriodWeek   = usage.PivotPeriodWeek
	businessPeriodCustom = usage.PivotPeriodCustom

	// businessCacheTTL is how long a board answer is reused. The window is cut at
	// the hourly Event-Time Watermark, so its cache key only changes when a new
	// hour rolls up; a longer lifetime keeps that hour warm without ever serving
	// a window other than the key's own.
	businessCacheTTL = 5 * time.Minute
)

// businessWindow reads the window of a board read and the stretch it is compared
// with: period (month by default, never day), the date that period holds, or
// start_time/end_time for a custom window, in timezone. The calendar bounds are
// computed here, the cut of a running period in usage.BusinessWindowOf.
//
// When the rollup read is on (#197) the running period is cut at the Event-Time
// Watermark instead (usage.CutBusinessRollupWindow), so every figure comes from
// the summaries and the cut stays on the hour: the window — and its cache key —
// changes once per rollup, not once per minute.
func (a *API) businessWindow(c *gin.Context) (usage.BusinessWindow, bool) {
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
	now := time.Now()
	bw, err := usage.BusinessWindowOf(w.Period, w.Start, w.End, w.PrevStart, w.PrevEnd, now, loc)
	if err != nil {
		fail(c, err, nil)
		return usage.BusinessWindow{}, false
	}
	if a.d.Usage.RollupOnly() {
		// Only a running period needs the watermark: a finished one already ends
		// on a closed slice and keeps its bounds.
		var watermark time.Time
		if bw.IsPartial {
			watermark, err = a.d.Usage.RollupWatermark(c.Request.Context(), bw.Start, now)
			if err != nil {
				fail(c, err, nil)
				return usage.BusinessWindow{}, false
			}
		}
		bw = usage.CutBusinessRollupWindow(bw, watermark)
	}
	return bw, true
}

// businessCacheKey is the cache key of a board answer: every input of the read
// behind it, the window's own instant included.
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

func (a *API) businessSummary(c *gin.Context) {
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServeTTL(c, businessCacheKey("summary", w), businessCacheTTL, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessSummary(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) businessActivity(c *gin.Context) {
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServeTTL(c, businessCacheKey("activity", w), businessCacheTTL, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessActivity(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) teamBusinessSummary(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-summary", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.dashboardServeTTL(c, key, businessCacheTTL, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessSummary(ctx, sc, w)
	})
}

// businessCoverage is GET /admin/dashboard/business/coverage: the settled hours
// of the window without a complete summary (issue 198). It reads the coverage
// and schedule tables only and is not cached: a schedule's state changes
// between two reads of the same window.
func (a *API) businessCoverage(c *gin.Context) {
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	cov, err := a.d.Usage.BusinessCoverage(c.Request.Context(), usage.BusinessScope{Platform: true}, w)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, cov)
}

// teamBusinessCoverage is GET /team/teams/:id/usage/business/coverage: the same
// report inside one team, redacted for a team administrator (no gaps, schedule
// state or operator message).
func (a *API) teamBusinessCoverage(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	cov, err := a.d.Usage.BusinessCoverage(c.Request.Context(), sc, w)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, cov)
}

func (a *API) teamBusinessActivity(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-activity", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.dashboardServeTTL(c, key, businessCacheTTL, func(ctx context.Context) (any, error) {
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
	}
	// The slicers (#200, #201) are comma-joined lists like dims; the service drops
	// the empties and validates every value.
	q.Models = strings.Split(strings.TrimSpace(c.Query("models")), ",")
	q.TaskCategories = strings.Split(strings.TrimSpace(c.Query("task_categories")), ",")
	q.Days = strings.Split(strings.TrimSpace(c.Query("days")), ",")
	q.DeptIDs = strings.Split(strings.TrimSpace(c.Query("dept_ids")), ",")
	q.UserIDs = strings.Split(strings.TrimSpace(c.Query("user_ids")), ",")
	q.APIKeyIDs = strings.Split(strings.TrimSpace(c.Query("api_key_ids")), ",")
	if raw := strings.TrimSpace(c.Query("level")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid level")
			return q, false
		}
		q.Level = v
	}
	// The page start shapes the cached level in memory, like the limit: it is
	// never part of the cache key, and a negative or non-numeric value is refused.
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid offset")
			return q, false
		}
		q.Offset = v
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
	if f.TaskCategory, ok = queryText(c, "task_category", usage.MaxBusinessPivotTaskLen); !ok {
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
// hierarchy, the level, the parent filters and the slicers. The request's own
// sort, keyword, limit and offset are not part of it and shape the cached level.
func businessPivotCacheExtra(q usage.BusinessPivotQuery) []any {
	f := q.Filter
	return []any{
		strings.Join(q.Dims, ","), q.Level,
		f.DeptID, f.DeptSelf, f.DeptFallback, f.UserID, f.APIKeyID, f.APIKeyNone, f.Model, f.TaskCategory, f.Day,
		strings.Join(q.Models, ","), strings.Join(q.TaskCategories, ","), strings.Join(q.Days, ","),
		strings.Join(q.DeptIDs, ","), strings.Join(q.UserIDs, ","), strings.Join(q.APIKeyIDs, ","),
	}
}

// businessPivotServe answers a level from the cached read of its scope, window,
// hierarchy and parent filters, applying the request's own sort, keyword and
// limit to it.
func (a *API) businessPivotServe(c *gin.Context, key string, q usage.BusinessPivotQuery, load func(ctx context.Context) (*usage.BusinessPivotSnapshot, error)) {
	v, hit, err := a.dash.getTTL(key, businessCacheTTL, func() (any, error) {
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
	w, ok := a.businessWindow(c)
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
	w, ok := a.businessWindow(c)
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

// businessPivotExportQuery reads the flat export's parameters: the row
// dimensions (all six when absent), the optional date slice and the keyword.
// The service validates them (usage.BusinessPivotExportQuery.Normalize).
func businessPivotExportQuery(c *gin.Context) (usage.BusinessPivotExportQuery, bool) {
	q := usage.BusinessPivotExportQuery{
		Dims: strings.Split(strings.TrimSpace(c.Query("dims")), ","),
	}
	q.Models = strings.Split(strings.TrimSpace(c.Query("models")), ",")
	q.TaskCategories = strings.Split(strings.TrimSpace(c.Query("task_categories")), ",")
	q.Days = strings.Split(strings.TrimSpace(c.Query("days")), ",")
	q.DeptIDs = strings.Split(strings.TrimSpace(c.Query("dept_ids")), ",")
	q.UserIDs = strings.Split(strings.TrimSpace(c.Query("user_ids")), ",")
	q.APIKeyIDs = strings.Split(strings.TrimSpace(c.Query("api_key_ids")), ",")
	var ok bool
	if q.Day, ok = queryText(c, "day", 10); !ok {
		return q, false
	}
	if q.Q, ok = queryText(c, "q", usage.MaxBusinessQueryLen); !ok {
		return q, false
	}
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return q, false
	}
	return q, true
}

// businessPivotExport streams the export: the headers are set before the first
// byte, so a failure past that point aborts the stream instead of answering a
// JSON body inside a zip.
func (a *API) businessPivotExportServe(c *gin.Context, sc usage.BusinessScope, w usage.BusinessWindow, q usage.BusinessPivotExportQuery, scope string) {
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="`+usage.BusinessExportFilename(scope, w)+`"`)
	if _, err := a.d.Usage.WriteBusinessPivotExport(c.Request.Context(), sc, w, q, c.Writer); err != nil {
		_ = c.Error(fmt.Errorf("gatex httpapi: business pivot export: %w", err))
		c.Abort()
	}
}

// businessFacets is GET /admin/dashboard/business/facets: the models and task
// categories the window holds, the candidates of the slicers (#200).
func (a *API) businessFacets(c *gin.Context) {
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServeTTL(c, businessCacheKey("facets", w), businessCacheTTL, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessFacets(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

// teamBusinessFacets is GET /team/teams/:id/usage/business/facets. The scope is
// checked before the cache, exactly like teamBusinessPivot.
func (a *API) teamBusinessFacets(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	key := businessCacheKey("team-facets", w, sc.TeamID, sc.Subtree, sc.Platform)
	a.dashboardServeTTL(c, key, businessCacheTTL, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessFacets(ctx, sc, w)
	})
}

// businessPivotExport is GET /admin/dashboard/business/pivot/export: the whole
// platform's flat rows as one .zip.
func (a *API) businessPivotExport(c *gin.Context) {
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessPivotExportQuery(c)
	if !ok {
		return
	}
	a.businessPivotExportServe(c, usage.BusinessScope{Platform: true}, w, q, "platform")
}

// teamBusinessPivotExport is GET /team/teams/:id/usage/business/pivot/export:
// the same export inside one team (and, by default, its subtree). The scope is
// checked before the headers, so an out-of-scope caller gets a JSON 404.
func (a *API) teamBusinessPivotExport(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, ok := a.businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessPivotExportQuery(c)
	if !ok {
		return
	}
	if err := a.d.Usage.CheckBusinessScope(c.Request.Context(), sc); err != nil {
		fail(c, err, nil)
		return
	}
	a.businessPivotExportServe(c, sc, w, q, usage.BusinessExportScopeName(sc))
}
