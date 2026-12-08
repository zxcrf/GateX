package handler

// GateX (correctness re-review N2): a standard model's filter finds its alias
// calls (usagestats.ModelSourceGatexAnyName) on the 调用明细 list (GET /usage)
// only. The 「我的」 dashboard keeps upstream's requested-name basis, like the
// team and platform dashboards, so its cards, trend and breakdowns count the
// same calls: GET /usage/stats feeds the dashboard's cards (and the billing
// panel), not the records page. GateX-owned file.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// usageScopeRepo records the filters of the readers that take them whole.
type usageScopeRepo struct {
	userUsageRepoCapture
	trend  *usagestats.UsageLogFilters
	models *usagestats.UsageLogFilters
}

func (r *usageScopeRepo) GetUsageTrendWithUsageFilters(_ context.Context, _, _ time.Time, _ string, f usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	r.trend = &f
	return []usagestats.TrendDataPoint{}, nil
}

func (r *usageScopeRepo) GetModelStatsWithUsageFiltersBySource(_ context.Context, _, _ time.Time, f usagestats.UsageLogFilters, _ string) ([]usagestats.ModelStat, error) {
	r.models = &f
	return []usagestats.ModelStat{}, nil
}

func TestGatexAliasFilterIsTheRecordsListOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &usageScopeRepo{}
	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Next()
	})
	r.GET("/usage", h.List)
	r.GET("/usage/stats", h.Stats)
	r.GET("/usage/dashboard/trend", h.DashboardTrend)
	r.GET("/usage/dashboard/models", h.DashboardModels)
	r.GET("/usage/dashboard/snapshot-v2", h.DashboardSnapshotV2)
	get := func(path string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?model=glm-5.3&start_date=2026-03-01&end_date=2026-03-02", nil))
		require.Equal(t, http.StatusOK, w.Code, path+": "+w.Body.String())
	}

	get("/usage")
	get("/usage/stats")
	require.Equal(t, usagestats.ModelSourceGatexAnyName, repo.listFilters.ModelFilterSource, "调用明细")
	require.Equal(t, usagestats.ModelSourceRequested, repo.statsFilters.ModelFilterSource, "the dashboard's cards")

	get("/usage/dashboard/snapshot-v2")
	require.NotNil(t, repo.trend)
	require.NotNil(t, repo.models)
	require.Equal(t, "glm-5.3", repo.trend.Model)
	require.Equal(t, usagestats.ModelSourceRequested, repo.trend.ModelFilterSource, "dashboard trend")
	require.Equal(t, usagestats.ModelSourceRequested, repo.models.ModelFilterSource, "dashboard model breakdown")
	repo.trend, repo.models = nil, nil
	get("/usage/dashboard/trend")
	require.Equal(t, usagestats.ModelSourceRequested, repo.trend.ModelFilterSource)
	get("/usage/dashboard/models")
	require.Equal(t, usagestats.ModelSourceRequested, repo.models.ModelFilterSource)
}
