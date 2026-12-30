//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func modelFilterServiceFilter(model string, mode OpsQueryMode) *OpsDashboardFilter {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return &OpsDashboardFilter{StartTime: start, EndTime: start.Add(time.Hour), Platform: "OpenAI", Model: model, QueryMode: mode}
}

func TestOpsDashboardFilter_ModelHelpers(t *testing.T) {
	var nilFilter *OpsDashboardFilter
	require.False(t, nilFilter.HasModelFilter())
	require.Equal(t, "", nilFilter.ModelFilter())
	require.Nil(t, FilterAppliedOf(nilFilter))

	blank := modelFilterServiceFilter("  ", OpsQueryModePreagg)
	require.False(t, blank.HasModelFilter())
	require.Equal(t, OpsQueryModePreagg, blank.EffectiveQueryMode(OpsQueryModePreagg))
	require.Nil(t, FilterAppliedOf(blank))

	f := modelFilterServiceFilter(" gpt-4o ", OpsQueryModePreagg)
	require.True(t, f.HasModelFilter())
	require.Equal(t, "gpt-4o", f.ModelFilter())
	require.Equal(t, OpsQueryModeRaw, f.EffectiveQueryMode(OpsQueryModePreagg))
	require.Equal(t, &OpsDashboardFilterApplied{Platform: "openai", Model: "gpt-4o", QueryMode: OpsQueryModeRaw}, FilterAppliedOf(f))
}

// Every dashboard read with a model reaches the repository in raw mode and echoes the filter; without one the mode
// asked for is kept and nothing is added to the answer.
func TestOpsService_DashboardReadsModelFilter(t *testing.T) {
	var seen []*OpsDashboardFilter
	capture := func(f *OpsDashboardFilter) { c := *f; seen = append(seen, &c) }
	repo := &opsRepoMock{
		GetDashboardOverviewFn: func(_ context.Context, f *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			capture(f)
			return &OpsDashboardOverview{}, nil
		},
		GetThroughputTrendFn: func(_ context.Context, f *OpsDashboardFilter, _ int) (*OpsThroughputTrendResponse, error) {
			capture(f)
			return &OpsThroughputTrendResponse{}, nil
		},
		GetLatencyHistogramFn: func(_ context.Context, f *OpsDashboardFilter) (*OpsLatencyHistogramResponse, error) {
			capture(f)
			return &OpsLatencyHistogramResponse{}, nil
		},
		GetErrorTrendFn: func(_ context.Context, f *OpsDashboardFilter, _ int) (*OpsErrorTrendResponse, error) {
			capture(f)
			return &OpsErrorTrendResponse{}, nil
		},
		GetErrorDistributionFn: func(_ context.Context, f *OpsDashboardFilter) (*OpsErrorDistributionResponse, error) {
			capture(f)
			return &OpsErrorDistributionResponse{}, nil
		},
	}
	svc := &OpsService{opsRepo: repo}
	ctx := context.Background()

	type read func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied)
	reads := map[string]read{
		"overview": func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied) {
			r, err := svc.GetDashboardOverview(ctx, f)
			require.NoError(t, err)
			return r, r.FilterApplied
		},
		"throughput": func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied) {
			r, err := svc.GetThroughputTrend(ctx, f, 60)
			require.NoError(t, err)
			return r, r.FilterApplied
		},
		"latency": func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied) {
			r, err := svc.GetLatencyHistogram(ctx, f)
			require.NoError(t, err)
			return r, r.FilterApplied
		},
		"error-trend": func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied) {
			r, err := svc.GetErrorTrend(ctx, f, 60)
			require.NoError(t, err)
			return r, r.FilterApplied
		},
		"error-distribution": func(f *OpsDashboardFilter) (any, *OpsDashboardFilterApplied) {
			r, err := svc.GetErrorDistribution(ctx, f)
			require.NoError(t, err)
			return r, r.FilterApplied
		},
	}

	for name, rd := range reads {
		t.Run(name, func(t *testing.T) {
			seen = nil
			_, applied := rd(modelFilterServiceFilter("gpt-4o", OpsQueryModePreagg))
			require.Len(t, seen, 1)
			require.Equal(t, "gpt-4o", seen[0].Model)
			require.Equal(t, OpsQueryModeRaw, seen[0].QueryMode)
			require.NotNil(t, applied)
			require.Equal(t, "gpt-4o", applied.Model)
			require.Equal(t, OpsQueryModeRaw, applied.QueryMode)

			seen = nil
			resp, applied := rd(modelFilterServiceFilter("", OpsQueryModePreagg))
			require.Len(t, seen, 1)
			require.Equal(t, OpsQueryModePreagg, seen[0].QueryMode)
			require.Nil(t, applied)
			raw, err := json.Marshal(resp)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "filter_applied")
		})
	}
}

func TestOpsService_GetDashboardModels(t *testing.T) {
	var got *OpsDashboardFilter
	var gotLimit int
	repo := &opsRepoMock{
		ListDashboardModelsFn: func(_ context.Context, f *OpsDashboardFilter, limit int) ([]*OpsDashboardModel, error) {
			got, gotLimit = f, limit
			return nil, nil
		},
	}
	svc := &OpsService{opsRepo: repo}
	in := modelFilterServiceFilter("gpt-4o", OpsQueryModePreagg)

	resp, err := svc.GetDashboardModels(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "", got.Model)
	require.Equal(t, OpsQueryModeRaw, got.QueryMode)
	require.Equal(t, "OpenAI", got.Platform)
	require.Equal(t, opsDashboardModelsLimit, gotLimit)
	require.Equal(t, "gpt-4o", in.Model, "the caller's filter is not changed")
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	require.JSONEq(t, `{"models":[]}`, string(raw))
}
