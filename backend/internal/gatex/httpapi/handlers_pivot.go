package httpapi

import (
	"context"
	"errors"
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
// The window is either a calendar period, period=day|week|month with the date it
// holds (date=YYYY-MM-DD, default today) in timezone, or a custom
// [start_time, end_time) like the dashboard's; it is compared with the period
// before it (the stretch of the same length for a custom window). A window still
// running is cut at the snapshot instant and compared with the same elapsed
// stretch of the period before it (usage.BusinessWindowOf), so an early month is
// never measured against a whole one.

// pivotCachePrefix names the slices the 30 s cache holds. It is a prefix of its
// own so that a key's application name, which renames every application row of
// the pivot, can clear it together with the business board's.
const pivotCachePrefix = "pivot:"

// pivotWindow reads the window of a pivot, cut to the snapshot instant when it
// is still running.
func pivotWindow(c *gin.Context) (usage.BusinessWindow, *time.Location, bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return usage.BusinessWindow{}, nil, false
	}
	bounds, ok := pivotBounds(c, loc)
	if !ok {
		return usage.BusinessWindow{}, nil, false
	}
	w, err := usage.BusinessWindowOf(bounds.Period, bounds.Start, bounds.End, bounds.PrevStart, bounds.PrevEnd, time.Now(), loc)
	if err != nil {
		fail(c, err, nil)
		return usage.BusinessWindow{}, nil, false
	}
	return w, loc, true
}

// pivotBounds reads the calendar bounds of the window, before the in-progress
// cut.
func pivotBounds(c *gin.Context, loc *time.Location) (usage.PivotWindow, bool) {
	period := strings.TrimSpace(c.Query("period"))
	switch period {
	case "", usage.PivotPeriodCustom:
		start, end, _, ok := dashboardRange(c)
		if !ok {
			return usage.PivotWindow{}, false
		}
		w, err := usage.CustomWindow(start, end)
		if err != nil {
			fail(c, err, nil)
			return usage.PivotWindow{}, false
		}
		return w, true
	case usage.PivotPeriodDay, usage.PivotPeriodWeek, usage.PivotPeriodMonth:
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid period")
		return usage.PivotWindow{}, false
	}
	anchor := time.Now()
	if raw := strings.TrimSpace(c.Query("date")); raw != "" {
		var err error
		if anchor, err = time.ParseInLocation("2006-01-02", raw, loc); err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid date")
			return usage.PivotWindow{}, false
		}
	}
	w, err := usage.PeriodWindow(period, anchor, loc)
	if err != nil {
		fail(c, err, nil)
		return usage.PivotWindow{}, false
	}
	return w, true
}

// pivotQuery reads the dimension, the filters, the presence, the keyword, the
// order and the page. A page size above usage.MaxRankPageSize (the CSV export's
// one page) is capped; the answer's page_size says the size used.
func pivotQuery(c *gin.Context) (usage.PivotQuery, bool) {
	q := usage.PivotQuery{
		Dim:       strings.TrimSpace(c.Query("dim")),
		Presence:  strings.TrimSpace(c.Query("presence")),
		SortBy:    strings.TrimSpace(c.Query("sort_by")),
		SortOrder: strings.ToLower(strings.TrimSpace(c.Query("sort_order"))),
	}
	f := &q.Filter
	var ok bool
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return q, false
	}
	if q.Q, ok = queryText(c, "q", usage.MaxPivotKeyword); !ok {
		return q, false
	}
	if f.App, ok = queryText(c, "app", usage.MaxPivotAppNameLen); !ok {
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
	for _, p := range []struct {
		name string
		dst  *bool
	}{{"unassigned", &f.Unassigned}, {"no_group", &f.NoGroup}, {"app_unnamed", &f.AppUnnamed}} {
		if *p.dst, ok = queryBool(c, p.name); !ok {
			return q, false
		}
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

// pivotSliceKey names one slice of a pivot: everything the aggregation reads and
// nothing the shaping does, so re-sorting, re-paging, searching and switching
// presence all read the same cached slice.
func pivotSliceKey(scopeKey string, w usage.BusinessWindow, q usage.PivotQuery) string {
	f := q.Filter
	return fmt.Sprintf("%s%s|%s|%d|%d|%d|%d|%d|%d|%s|%d|%d|%d|%d|%t|%t|%q|%q|%t",
		pivotCachePrefix, scopeKey, w.Period,
		w.Start.UnixNano(), w.End.UnixNano(), w.EffectiveEnd.UnixNano(),
		w.PrevStart.UnixNano(), w.PrevEnd.UnixNano(), w.PrevEffectiveEnd.UnixNano(),
		q.Dim, f.APIKeyID, f.UserID, f.TeamID, f.GroupID, f.Unassigned, f.NoGroup, f.Model, f.App, f.AppUnnamed)
}

// pivotShapeKey names the shaping of one request: everything the slice cache
// does not hold. It is only needed for a slice too wide to hold, where the store
// already applied it.
func pivotShapeKey(q usage.PivotQuery) string {
	return fmt.Sprintf("%s|%s|%d|%d|%s|%q", q.SortBy, strings.ToUpper(q.SortOrder), q.Page, q.PageSize, q.Presence, q.Q)
}

// pivotLoader reads one slice of a pivot; wide says the slice is too big to
// hold, so the answer already carries one shaping.
type pivotLoader func(ctx context.Context) (*usage.PivotSnapshot, bool, error)

// pivotWideMarker stands in the slice cache for a slice too wide to hold. The
// answer of each shaping of it is cached under its own shape key, and the marker
// keeps a repeat request from reading the slice — a full scan of the window —
// just to find out it is still too wide.
type pivotWideMarker struct{}

// pivotRead reads the slice of a pivot through the dashboard's 30 s cache. A
// slice small enough to hold is cached once and answers every shaping; a slice
// too wide to hold answers one shaping, cached under the shape key, and leaves
// the marker behind so the next request of any shaping reads no SQL at all.
func (a *API) pivotRead(ctx context.Context, key, shapeKey string, load pivotLoader) (*usage.PivotSnapshot, bool, error) {
	var wide *usage.PivotSnapshot
	v, hit, err := a.dash.get(key, func() (any, error) {
		snap, isWide, err := load(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		if isWide {
			wide = snap
			return pivotWideMarker{}, nil
		}
		return snap, nil
	})
	if err != nil {
		return nil, false, err
	}
	if snap, ok := v.(*usage.PivotSnapshot); ok {
		return snap, hit, nil
	}
	if _, ok := v.(pivotWideMarker); !ok {
		return nil, false, errors.New("gatex httpapi: pivot cache answered an unknown entry")
	}
	wideKey := key + "|wide|" + shapeKey
	if wide != nil {
		// This request read the slice that found it too wide: keep its answer
		// for this shaping instead of reading it a second time.
		if _, _, err := a.dash.get(wideKey, func() (any, error) { return wide, nil }); err != nil {
			return wide, false, nil
		}
		return wide, false, nil
	}
	v, hit, err = a.dash.get(wideKey, func() (any, error) {
		snap, _, err := load(ctx)
		return snap, err
	})
	if err != nil {
		return nil, false, err
	}
	snap, _ := v.(*usage.PivotSnapshot)
	if snap == nil {
		return nil, false, errors.New("gatex httpapi: pivot cache answered no snapshot")
	}
	return snap, hit, nil
}

// dashboardPivot is GET /admin/dashboard/pivot, with the dashboard's 30 s cache
// for every page the aggregation can answer (an export reads on its own
// context).
func (a *API) dashboardPivot(c *gin.Context) {
	w, _, ok := pivotWindow(c)
	if !ok {
		return
	}
	q, ok := pivotQuery(c)
	if !ok {
		return
	}
	pivotServe(c, a, pivotSliceKey("all", w, q), w, q, func(ctx context.Context) (*usage.PivotSnapshot, bool, error) {
		return pivotSnapshotOf(a.d.Usage.PlatformPivotSnapshot(ctx, w, q))
	})
}

// teamPivot is GET /teams/:id/usage/pivot (subtree=1: the team's subtree). The
// scope is the caller's: a team admin never reads outside their teams, nor the
// upstream admins' usage. It is checked before the cache, so an out-of-scope
// caller can never read another team's warm slice.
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
	if err := a.d.Usage.CheckPivotScope(c.Request.Context(), sc.Actor.Scope(), id); err != nil {
		fail(c, err, nil)
		return
	}
	scopeKey := fmt.Sprintf("team|%d|%t|%t|%s", id, sub, sc.Platform, sc.Actor.Scope())
	pivotServe(c, a, pivotSliceKey(scopeKey, w, q), w, q, func(ctx context.Context) (*usage.PivotSnapshot, bool, error) {
		return pivotSnapshotOf(a.d.Usage.TeamPivotSnapshot(ctx, sc.Actor.Scope(), sc.Platform, id, sub, w, q))
	})
}

// pivotServe answers a pivot read: an export page (a page above the table's)
// reads on its own context and is never cached, so a caller that cancels
// cancels its read and one download never pins a cache slot; every other page
// is shaped from the cached slice.
func pivotServe(c *gin.Context, a *API, key string, w usage.BusinessWindow, q usage.PivotQuery, load pivotLoader) {
	if q.PageSize > usage.MaxRankViewPageSize {
		snap, _, err := load(c.Request.Context())
		if err != nil {
			fail(c, err, nil)
			return
		}
		response.Success(c, usage.ShapePivot(w, snap, q))
		return
	}
	snap, hit, err := a.pivotRead(c.Request.Context(), key, pivotShapeKey(q), load)
	if err != nil {
		fail(c, err, nil)
		return
	}
	if hit {
		c.Header("X-Dashboard-Cache", "hit")
	} else {
		c.Header("X-Dashboard-Cache", "miss")
	}
	response.Success(c, usage.ShapePivot(w, snap, q))
}

// pivotSnapshotOf adapts a service read to a pivotLoader: the snapshot says
// whether it already carries one shaping.
func pivotSnapshotOf(snap *usage.PivotSnapshot, err error) (*usage.PivotSnapshot, bool, error) {
	if err != nil {
		return nil, false, err
	}
	return snap, snap.Paged(), nil
}
