package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Platform dashboard reads (/admin/dashboard/*): admin only, platform-wide.
//
// Time parameters: start_time and end_time are a half-open range [start, end).
// This differs from upstream's snapshot-v2, whose end_date includes that whole
// day; the caller converts (end_date + 1 day). start_date/end_date are not
// accepted. The model filter is the raw usage_logs.model column on all three
// reads, as in upstream's trend. Answers are cached for dashboardCacheTTL per
// full parameter set; the X-Dashboard-Cache header says hit or miss.

// dashboardTime reads one instant: RFC 3339, or a wall-clock time to the minute
// ("2006-01-02 15:04", "2006-01-02T15:04") or date ("2006-01-02") in loc.
func dashboardTime(raw string, loc *time.Location) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// dashboardRange reads the required start_time and end_time ([start, end)) and
// timezone.
func dashboardRange(c *gin.Context) (start, end time.Time, loc *time.Location, ok bool) {
	loc, ok = strictLocation(c)
	if !ok {
		return start, end, loc, false
	}
	rs, re := strings.TrimSpace(c.Query("start_time")), strings.TrimSpace(c.Query("end_time"))
	if rs == "" || re == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "start_time and end_time are required")
		return start, end, loc, false
	}
	if start, ok = dashboardTime(rs, loc); !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid start_time")
		return start, end, loc, false
	}
	if end, ok = dashboardTime(re, loc); !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid end_time")
		return start, end, loc, false
	}
	return start, end, loc, true
}

func dashboardFilter(c *gin.Context) (f usage.DashboardFilter, ok bool) {
	if f.UserID, ok = queryID(c, "user_id"); !ok {
		return f, false
	}
	if f.APIKeyID, ok = queryID(c, "api_key_id"); !ok {
		return f, false
	}
	if f.GroupID, ok = queryID(c, "group_id"); !ok {
		return f, false
	}
	f.Model, ok = queryText(c, "model", 200)
	return f, ok
}

// dashboardKey is the cache key: every input of the answer.
func dashboardKey(kind string, start, end time.Time, loc *time.Location, f usage.DashboardFilter, extra ...any) string {
	return fmt.Sprintf("%s|%d|%d|%s|%d|%d|%d|%q|%v", kind, start.UnixNano(), end.UnixNano(), loc.String(),
		f.UserID, f.APIKeyID, f.GroupID, f.Model, extra)
}

// dashboardServe answers from the cache or loads, and sets the cache header.
// The load runs on a context that outlives this request's cancellation: it is
// shared by every concurrent caller of the key (single flight), so the first
// caller going away must not fail the others. The query's own time bound
// (usage.DashboardQueryTimeout) still applies.
func (a *API) dashboardServe(c *gin.Context, key string, load func(ctx context.Context) (any, error)) {
	a.dashboardServeTTL(c, key, dashboardCacheTTL, load)
}

// dashboardServeTTL is dashboardServe with an explicit cache lifetime.
func (a *API) dashboardServeTTL(c *gin.Context, key string, ttl time.Duration, load func(ctx context.Context) (any, error)) {
	v, hit, err := a.dash.getTTL(key, ttl, func() (any, error) {
		return load(context.WithoutCancel(c.Request.Context()))
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	if hit {
		c.Header("X-Dashboard-Cache", "hit")
	} else {
		c.Header("X-Dashboard-Cache", "miss")
	}
	response.Success(c, v)
}

func (a *API) dashboardLatency(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	a.dashboardServe(c, dashboardKey("summary", start, end, loc, f), func(ctx context.Context) (any, error) {
		return a.d.Usage.LatencySummary(ctx, start, end, f)
	})
}

// modelsResp is upstream's models payload (start_date/end_date are the first and
// the last day of the range in the request's zone).
type modelsResp struct {
	Models    []usage.DashboardModelStat `json:"models"`
	StartDate string                     `json:"start_date"`
	EndDate   string                     `json:"end_date"`
}

func (a *API) dashboardModels(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	a.dashboardServe(c, dashboardKey("models", start, end, loc, f), func(ctx context.Context) (any, error) {
		models, err := a.d.Usage.ModelStats(ctx, start, end, f)
		if err != nil {
			return nil, err
		}
		return modelsResp{Models: models, StartDate: start.In(loc).Format("2006-01-02"),
			EndDate: end.Add(-time.Nanosecond).In(loc).Format("2006-01-02")}, nil
	})
}

// dashboardTasks answers the task split of the window (usage.TaskStats): the
// task labels of the calls (tasktag), their models, and the unknown share.
func (a *API) dashboardTasks(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	a.dashboardServe(c, dashboardKey("tasks", start, end, loc, f), func(ctx context.Context) (any, error) {
		return a.d.Usage.TaskStats(ctx, start, end, f)
	})
}

// taskTagPattern is a task label, "macro:sub" (package tasktag).
var taskTagPattern = regexp.MustCompile(`^[a-z_]{1,31}:[a-z_]{1,32}$`)

// dashboardTaskBreakdown answers one task split by model, caller or team
// (usage.TaskBreakdown): tag (required), by (model, user or team; default
// model) and, for teams, level (0 to 8: roll the teams up to that depth).
func (a *API) dashboardTaskBreakdown(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	q := usage.TaskBreakdownQuery{Tag: c.Query("tag"), By: c.DefaultQuery("by", usage.TaskByModel)}
	if !taskTagPattern.MatchString(q.Tag) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid tag")
		return
	}
	switch q.By {
	case usage.TaskByModel, usage.TaskByUser:
	case usage.TaskByTeam:
		if raw := c.Query("level"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > usage.TaskMaxTeamLevel {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid level")
				return
			}
			q.Level = n
		}
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid by")
		return
	}
	a.dashboardServe(c, dashboardKey("task-breakdown", start, end, loc, f, q.Tag, q.By, q.Level), func(ctx context.Context) (any, error) {
		return a.d.Usage.TaskBreakdown(ctx, start, end, f, q)
	})
}

// queryGranularity reads the optional granularity of a trend read: day (the
// default), hour or minute; anything else is a 400. Whether the range allows it
// (hours at most 7 days, minutes at most 24 hours) is the service's
// (usage.CheckGranularity: GATEX_HOURLY_RANGE_TOO_LARGE,
// GATEX_MINUTE_RANGE_TOO_LARGE).
func queryGranularity(c *gin.Context) (string, bool) {
	switch gran := c.Query("granularity"); gran {
	case "":
		return usage.GranularityDay, true
	case usage.GranularityDay, usage.GranularityHour, usage.GranularityMinute:
		return gran, true
	}
	failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid granularity")
	return "", false
}

func (a *API) dashboardLatencyTrend(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	gran, ok := queryGranularity(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	a.dashboardServe(c, dashboardKey("trend", start, end, loc, f, gran), func(ctx context.Context) (any, error) {
		return a.d.Usage.LatencyTrend(ctx, start, end, gran, f)
	})
}

// dashboardUsageTrend is upstream's dashboard trend (requests, tokens, cost per
// bucket) read to the minute, by day, hour or minute.
func (a *API) dashboardUsageTrend(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	gran, ok := queryGranularity(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	a.dashboardServe(c, dashboardKey("usage-trend", start, end, loc, f, gran), func(ctx context.Context) (any, error) {
		return a.d.Usage.UsageTrend(ctx, start, end, gran, f)
	})
}
