package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// rankingQuery reads the ranking parameters shared by the team and platform
// rankings. The values themselves are checked by the usage service; a page
// size above usage.MaxRankPageSize (the CSV export's one page) is capped like
// parsePage caps, and the answer's page_size says the size used.
func rankingQuery(c *gin.Context) (usage.RankingQuery, bool) {
	q := usage.RankingQuery{
		Dim:       strings.TrimSpace(c.Query("dim")),
		Usage:     strings.TrimSpace(c.Query("usage")),
		SortBy:    strings.TrimSpace(c.Query("sort_by")),
		SortOrder: strings.ToLower(strings.TrimSpace(c.Query("sort_order"))),
	}
	var ok bool
	// The same bound and checks as the member search (NUL or invalid UTF-8
	// would otherwise reach the database and answer 500).
	if q.Q, ok = queryText(c, "q", teamsvc.MaxMemberQueryLen); !ok {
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
	return q, true
}

// dashboardRanking is GET /admin/dashboard/ranking: the platform ranking, with
// the dashboard's window (start_time, end_time, timezone), its model and group
// filters (user_id and api_key_id mean nothing for a ranking and are ignored)
// and its 30 s cache.
func (a *API) dashboardRanking(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	f.UserID, f.APIKeyID = 0, 0
	q, ok := rankingQuery(c)
	if !ok {
		return
	}
	// Normalized first: an invalid query is not single-flighted with a valid
	// one, and sort_by=tokens shares the entry of total_tokens.
	if err := q.Normalize(); err != nil {
		fail(c, err, nil)
		return
	}
	// An export (a page bigger than the cards show) is read on the request's
	// own context, bypassing the cache: a cached read runs on when the caller
	// cancels, and an entry of thousands of rows would sit in the cache past its
	// 30 s until the next sweep.
	if q.PageSize > usage.MaxRankViewPageSize {
		res, err := a.d.Usage.PlatformRanking(c.Request.Context(), start, end, f, q)
		if err != nil {
			fail(c, err, nil)
			return
		}
		response.Success(c, res)
		return
	}
	rk := fmt.Sprintf("%q|%q|%q|%q|%q|%d|%d", q.Dim, q.Q, q.Usage, q.SortBy, q.SortOrder, q.Page, q.PageSize)
	a.dashboardServe(c, dashboardKey("rank", start, end, loc, f, rk), func(ctx context.Context) (any, error) {
		return a.d.Usage.PlatformRanking(ctx, start, end, f, q)
	})
}

// teamRanking is GET /teams/:id/usage/ranking.
func (a *API) teamRanking(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	loc, ok := strictLocation(c)
	if !ok {
		return
	}
	start, end, ok := usageRange(c, false, loc)
	if !ok {
		return
	}
	q, ok := rankingQuery(c)
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.TeamRanking(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, sub, start, end, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}
