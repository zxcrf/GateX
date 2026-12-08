package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// North-bound model -> south-bound provider distribution, platform admin only
// (see usage/model_providers.go for the data and its limits).

// Both endpoints take start_time, end_time, timezone, model (required, the raw
// usage_logs.model column) and granularity (day|hour|minute, default day). All
// percentiles are returned, so the page switches them without refetching.
//
// The list also takes bar_cells (optional, a positive integer): every provider's
// bar in at most that many cells (usage.MergeBar), so a day by the minute is not
// 1440 cells per row; buckets stays the full grid.

func (a *API) modelProviders(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	model, gran, ok := providerParams(c)
	if !ok {
		return
	}
	cells, ok := queryID(c, "bar_cells")
	if !ok {
		return
	}
	f := usage.DashboardFilter{Model: model}
	a.dashboardServe(c, dashboardKey("providers", start, end, loc, f, gran, cells), func(ctx context.Context) (any, error) {
		res, err := a.d.Usage.ModelProviders(ctx, start, end, model, gran)
		if err != nil {
			return nil, err
		}
		for i := range res.Providers {
			res.Providers[i].Bar = usage.MergeBar(res.Providers[i].Bar, int(cells))
		}
		return res, nil
	})
}

func (a *API) modelProviderDetail(c *gin.Context) {
	id, ok := pathID(c, "account_id")
	if !ok {
		return
	}
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	model, gran, ok := providerParams(c)
	if !ok {
		return
	}
	f := usage.DashboardFilter{Model: model}
	a.dashboardServe(c, dashboardKey("provider-detail", start, end, loc, f, gran, id), func(ctx context.Context) (any, error) {
		return a.d.Usage.ProviderDetail(ctx, start, end, model, gran, id)
	})
}

// userPerformance: one upstream user's experience (usage.UserPerformance), the
// provider distribution's figures over the user's requests. start_time,
// end_time, timezone (at most 31 days), and the optional api_key_id and model
// (the raw usage_logs.model column). Every percentile is returned.
func (a *API) userPerformance(c *gin.Context) {
	id, ok := pathID(c, "user_id")
	if !ok {
		return
	}
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	var f usage.UserPerfFilter
	if f.APIKeyID, ok = queryID(c, "api_key_id"); !ok {
		return
	}
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return
	}
	f.Model = strings.TrimSpace(f.Model)
	key := dashboardKey("user-performance", start, end, loc, usage.DashboardFilter{UserID: id, APIKeyID: f.APIKeyID, Model: f.Model})
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.UserPerformance(ctx, id, start, end, f)
	})
}

func providerParams(c *gin.Context) (model, gran string, ok bool) {
	model, ok = queryText(c, "model", 200)
	if !ok {
		return "", "", false
	}
	if strings.TrimSpace(model) == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "model is required")
		return "", "", false
	}
	if gran, ok = queryGranularity(c); !ok {
		return "", "", false
	}
	return model, gran, true
}

// errorSummary: start_time, end_time, timezone, granularity (queryGranularity:
// default day, hour or minute; the range caps are the service's), and the
// optional group_id, platform (the ops page's filters) and model (the
// dashboard's, the raw ops_error_logs.model column).
func (a *API) errorSummary(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	gran, ok := queryGranularity(c)
	if !ok {
		return
	}
	var f usage.ErrorSummaryFilter
	if f.GroupID, ok = queryID(c, "group_id"); !ok {
		return
	}
	if f.Platform, ok = queryText(c, "platform", 50); !ok {
		return
	}
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return
	}
	f.Platform, f.Model = strings.ToLower(strings.TrimSpace(f.Platform)), strings.TrimSpace(f.Model)
	key := dashboardKey("error-summary", start, end, loc, usage.DashboardFilter{GroupID: f.GroupID, Model: f.Model}, gran, f.Platform)
	a.dashboardServe(c, key, func(ctx context.Context) (any, error) {
		return a.d.Usage.ErrorSummary(ctx, start, end, gran, f)
	})
}

func (a *API) activeMembers(c *gin.Context) {
	a.dashboardServe(c, "active-members", func(ctx context.Context) (any, error) {
		return a.d.Usage.ActiveMembers(ctx)
	})
}
