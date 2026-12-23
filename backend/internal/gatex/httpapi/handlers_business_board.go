package httpapi

import (
	"context"
	"fmt"
	"net/http"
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
// The platform answers go through the dashboard's 30 s cache (dashboardServe,
// every key prefixed "biz:"), so a renamed application is dropped from it the
// moment it is saved (putKeyApp). The team answers are not cached: they are read
// in the caller's own scope.

const (
	// businessCachePrefix prefixes every key of the board in the dashboard
	// cache; putKeyApp drops them all when an application name changes.
	businessCachePrefix = "biz:"

	businessPeriodMonth  = usage.PivotPeriodMonth
	businessPeriodWeek   = usage.PivotPeriodWeek
	businessPeriodCustom = usage.PivotPeriodCustom
)

// businessWindow reads the window of a board read and the stretch it is compared
// with (usage.BusinessWindow): period (month by default, never day), the date
// that period holds, or start_time/end_time for a custom window, in timezone.
//
// The snapshot instant is cut to the minute: a running period is aggregated to
// it and the answer states it (window.effective_end), so two reads of the same
// window share one cache entry instead of differing by the microsecond.
func businessWindow(c *gin.Context) (usage.BusinessWindow, *time.Location, bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return usage.BusinessWindow{}, nil, false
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
		return usage.BusinessWindow{}, nil, false
	}
	var w usage.PivotWindow
	if period == businessPeriodCustom {
		start, end, _, ok := dashboardRange(c)
		if !ok {
			return usage.BusinessWindow{}, nil, false
		}
		custom, err := usage.CustomWindow(start, end)
		if err != nil {
			fail(c, err, nil)
			return usage.BusinessWindow{}, nil, false
		}
		w = custom
	} else {
		anchor := time.Now()
		if raw := strings.TrimSpace(c.Query("date")); raw != "" {
			var err error
			if anchor, err = time.ParseInLocation("2006-01-02", raw, loc); err != nil {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid date")
				return usage.BusinessWindow{}, nil, false
			}
		}
		calendar, err := usage.PeriodWindow(period, anchor, loc)
		if err != nil {
			fail(c, err, nil)
			return usage.BusinessWindow{}, nil, false
		}
		w = calendar
	}
	now := time.Now().In(loc)
	// A window that has not begun has nothing to compare: the board never
	// guesses, it refuses.
	if !now.After(w.Start) {
		fail(c, usage.ErrInvalidRange, nil)
		return usage.BusinessWindow{}, nil, false
	}
	if w.End.Sub(w.Start) > usage.MaxRange || w.PrevEnd.Sub(w.PrevStart) > usage.MaxRange {
		fail(c, usage.ErrRangeTooLarge, nil)
		return usage.BusinessWindow{}, nil, false
	}
	// A running period is cut to the minute, not to the microsecond: the
	// snapshot instant is part of the window and of its cache key, and two reads
	// of the same window must share one answer.
	snapshot := now.Truncate(time.Minute)
	if !snapshot.After(w.Start) { // the window began within this minute
		snapshot = now
	}
	bw := usage.BusinessWindow{
		Period: w.Period, Start: w.Start, End: w.End,
		PrevStart: w.PrevStart, PrevEnd: w.PrevEnd, Loc: loc,
		IsPartial: w.End.After(now),
	}
	bw.EffectiveEnd, bw.PrevEffectiveEnd = w.End, w.PrevEnd
	if bw.IsPartial {
		bw.EffectiveEnd = snapshot
		// The comparison is the elapsed stretch, not the whole period; the
		// previous period may be shorter (28 days against the 30th day).
		if cut := w.PrevStart.Add(bw.EffectiveEnd.Sub(w.Start)); cut.Before(w.PrevEnd) {
			bw.PrevEffectiveEnd = cut
		}
	}
	bw.ElapsedDays = businessElapsedDays(bw.Start, bw.EffectiveEnd, loc)
	return bw, loc, true
}

// businessElapsedDays counts the natural days of loc that [start, end) has
// begun, the day of start included: the denominator of the daily average, and
// the number of daily buckets the activity answer fills.
func businessElapsedDays(start, end time.Time, loc *time.Location) int {
	year, month, day := start.In(loc).Date()
	days := 0
	for d := time.Date(year, month, day, 0, 0, 0, 0, loc); d.Before(end.In(loc)); d = d.AddDate(0, 0, 1) {
		days++
	}
	return days
}

// businessCacheKey is the cache key of a platform answer: every input of it,
// the window's own instant included.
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
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServe(c, businessCacheKey("summary", w), func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessSummary(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) businessActivity(c *gin.Context) {
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	a.dashboardServe(c, businessCacheKey("activity", w), func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessActivity(ctx, usage.BusinessScope{Platform: true}, w)
	})
}

func (a *API) businessRankings(c *gin.Context) {
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessRankingsQuery(c)
	if !ok {
		return
	}
	key := businessCacheKey("rankings", w, q.DeptSort, q.KeyMode, q.DeptLimit, q.KeyLimit, q.UserLimit, q.Q)
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.BusinessRankings(ctx, usage.BusinessScope{Platform: true}, w, q)
	})
}

func (a *API) teamBusinessSummary(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	res, err := a.d.Usage.BusinessSummary(c.Request.Context(), sc, w)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) teamBusinessActivity(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	res, err := a.d.Usage.BusinessActivity(c.Request.Context(), sc, w)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) teamBusinessRankings(c *gin.Context) {
	sc, ok := teamBusinessScope(c)
	if !ok {
		return
	}
	w, _, ok := businessWindow(c)
	if !ok {
		return
	}
	q, ok := businessRankingsQuery(c)
	if !ok {
		return
	}
	res, err := a.d.Usage.BusinessRankings(c.Request.Context(), sc, w, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}
