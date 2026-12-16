//go:build unit

package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// opsDashboardCaptureRepo answers the dashboard reads with empty results and keeps the filters they were asked with.
type opsDashboardCaptureRepo struct {
	service.OpsRepository
	mu      sync.Mutex
	filters []service.OpsDashboardFilter
	models  []*service.OpsDashboardModel
}

func (r *opsDashboardCaptureRepo) keep(f *service.OpsDashboardFilter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filters = append(r.filters, *f)
}

func (r *opsDashboardCaptureRepo) GetDashboardOverview(_ context.Context, f *service.OpsDashboardFilter) (*service.OpsDashboardOverview, error) {
	r.keep(f)
	return &service.OpsDashboardOverview{StartTime: f.StartTime, EndTime: f.EndTime, Platform: f.Platform}, nil
}

func (r *opsDashboardCaptureRepo) GetThroughputTrend(_ context.Context, f *service.OpsDashboardFilter, _ int) (*service.OpsThroughputTrendResponse, error) {
	r.keep(f)
	return &service.OpsThroughputTrendResponse{Bucket: "1m", Points: []*service.OpsThroughputTrendPoint{}}, nil
}

func (r *opsDashboardCaptureRepo) GetLatencyHistogram(_ context.Context, f *service.OpsDashboardFilter) (*service.OpsLatencyHistogramResponse, error) {
	r.keep(f)
	return &service.OpsLatencyHistogramResponse{StartTime: f.StartTime, EndTime: f.EndTime, Buckets: []*service.OpsLatencyHistogramBucket{}}, nil
}

func (r *opsDashboardCaptureRepo) GetErrorTrend(_ context.Context, f *service.OpsDashboardFilter, _ int) (*service.OpsErrorTrendResponse, error) {
	r.keep(f)
	return &service.OpsErrorTrendResponse{Bucket: "1m", Points: []*service.OpsErrorTrendPoint{}}, nil
}

func (r *opsDashboardCaptureRepo) GetErrorDistribution(_ context.Context, f *service.OpsDashboardFilter) (*service.OpsErrorDistributionResponse, error) {
	r.keep(f)
	return &service.OpsErrorDistributionResponse{Items: []*service.OpsErrorDistributionItem{}}, nil
}

func (r *opsDashboardCaptureRepo) ListDashboardModels(_ context.Context, f *service.OpsDashboardFilter, _ int) ([]*service.OpsDashboardModel, error) {
	r.keep(f)
	return r.models, nil
}

func (r *opsDashboardCaptureRepo) GetLatestSystemMetrics(context.Context, int) (*service.OpsSystemMetricsSnapshot, error) {
	return nil, sql.ErrNoRows
}

func (r *opsDashboardCaptureRepo) ListJobHeartbeats(context.Context) ([]*service.OpsJobHeartbeat, error) {
	return nil, nil
}

func newOpsDashboardModelFilterRouter(repo service.OpsRepository) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewOpsHandler(service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/dashboard/snapshot-v2", h.GetDashboardSnapshotV2)
	r.GET("/dashboard/overview", h.GetDashboardOverview)
	r.GET("/dashboard/throughput-trend", h.GetDashboardThroughputTrend)
	r.GET("/dashboard/latency-histogram", h.GetDashboardLatencyHistogram)
	r.GET("/dashboard/error-trend", h.GetDashboardErrorTrend)
	r.GET("/dashboard/error-distribution", h.GetDashboardErrorDistribution)
	r.GET("/dashboard/models", h.GetDashboardModels)
	return r
}

var opsModelFilterEndpoints = []string{
	"/dashboard/snapshot-v2",
	"/dashboard/overview",
	"/dashboard/throughput-trend",
	"/dashboard/latency-histogram",
	"/dashboard/error-trend",
	"/dashboard/error-distribution",
}

func getOpsJSON(t *testing.T, r *gin.Engine, url string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Data
}

func TestOpsDashboardEndpoints_ModelFilter(t *testing.T) {
	for _, ep := range opsModelFilterEndpoints {
		t.Run(ep, func(t *testing.T) {
			repo := &opsDashboardCaptureRepo{}
			r := newOpsDashboardModelFilterRouter(repo)
			// The platform makes the snapshot cache key of this case its own.
			data := getOpsJSON(t, r, ep+"?time_range=1h&mode=preagg&platform=mf-"+ep+"&model=%20gpt-4o%20")

			require.NotEmpty(t, repo.filters)
			for _, f := range repo.filters {
				require.Equal(t, "gpt-4o", f.Model)
				require.Equal(t, service.OpsQueryModeRaw, f.QueryMode, "a model filter reads the raw logs")
			}
			applied, ok := data["filter_applied"].(map[string]any)
			require.True(t, ok, "filter_applied missing: %v", data)
			require.Equal(t, "gpt-4o", applied["model"])
			require.Equal(t, "raw", applied["query_mode"])
		})
	}
}

// Without a model (or with a blank one) the answers carry no filter_applied and the mode asked for stands.
func TestOpsDashboardEndpoints_NoModelUnchanged(t *testing.T) {
	for _, ep := range opsModelFilterEndpoints {
		t.Run(ep, func(t *testing.T) {
			for i, q := range []string{"", "&model=", "&model=%20%20"} {
				repo := &opsDashboardCaptureRepo{}
				r := newOpsDashboardModelFilterRouter(repo)
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, ep+"?time_range=1h&mode=preagg&platform=nm"+string(rune('a'+i))+q, nil))
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.NotContains(t, w.Body.String(), "filter_applied")
				require.NotEmpty(t, repo.filters)
				for _, f := range repo.filters {
					require.Equal(t, service.OpsQueryModePreagg, f.QueryMode)
					require.False(t, f.HasModelFilter())
				}
			}
		})
	}
}

func TestOpsDashboardModels_Endpoint(t *testing.T) {
	repo := &opsDashboardCaptureRepo{models: []*service.OpsDashboardModel{{Model: "gpt-4o", RequestCount: 9}}}
	r := newOpsDashboardModelFilterRouter(repo)

	data := getOpsJSON(t, r, "/dashboard/models?time_range=1h&platform=openai&group_id=3&model=ignored")
	require.Equal(t, []any{map[string]any{"model": "gpt-4o", "request_count": float64(9)}}, data["models"])
	require.Len(t, repo.filters, 1)
	require.Equal(t, "", repo.filters[0].Model)
	require.Equal(t, "openai", repo.filters[0].Platform)
	require.NotNil(t, repo.filters[0].GroupID)
	require.Equal(t, int64(3), *repo.filters[0].GroupID)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/dashboard/models?time_range=1h&group_id=x", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
}
