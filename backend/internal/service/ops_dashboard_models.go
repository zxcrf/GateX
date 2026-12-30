package service

import (
	"strings"
	"time"
)

type OpsDashboardFilter struct {
	StartTime time.Time
	EndTime   time.Time

	Platform string
	GroupID  *int64

	// Model narrows the dashboard to one model. It is matched against the model the caller asked for, falling
	// back to the actual model when the request did not name one (usage side: the usage endpoints' "requested"
	// basis; error side: COALESCE(requested_model, model, '')). Blank means "no model filter".
	//
	// The hourly pre-aggregated tables have no model dimension, so a model-filtered query always reads the raw
	// logs (see HasModelFilter and EffectiveQueryMode).
	Model string

	// QueryMode controls whether dashboard queries should use raw logs or pre-aggregated tables.
	// Expected values: auto/raw/preagg (see OpsQueryMode).
	QueryMode OpsQueryMode
}

// HasModelFilter reports whether the filter narrows to one model (a blank model is no filter).
func (f *OpsDashboardFilter) HasModelFilter() bool {
	return f != nil && strings.TrimSpace(f.Model) != ""
}

// ModelFilter returns the trimmed model of the filter ("" when there is none).
func (f *OpsDashboardFilter) ModelFilter() string {
	if f == nil {
		return ""
	}
	return strings.TrimSpace(f.Model)
}

// EffectiveQueryMode returns the query mode the filter can be answered with: a model filter forces the raw
// logs, because the pre-aggregated tables would silently answer for every model.
func (f *OpsDashboardFilter) EffectiveQueryMode(mode OpsQueryMode) OpsQueryMode {
	if f.HasModelFilter() {
		return OpsQueryModeRaw
	}
	return mode
}

// OpsDashboardFilterApplied echoes the filter a dashboard answer was actually computed with, so a client can
// tell "the server ignored my parameter" from "there is no data". It is only attached to an answer when a
// model filter is asked for: without one every answer stays exactly as it was.
type OpsDashboardFilterApplied struct {
	Platform  string       `json:"platform,omitempty"`
	GroupID   *int64       `json:"group_id,omitempty"`
	Model     string       `json:"model,omitempty"`
	QueryMode OpsQueryMode `json:"query_mode,omitempty"`
}

// FilterAppliedOf returns the echo of f, or nil when f has no model filter (see OpsDashboardFilterApplied).
func FilterAppliedOf(f *OpsDashboardFilter) *OpsDashboardFilterApplied {
	if !f.HasModelFilter() {
		return nil
	}
	return &OpsDashboardFilterApplied{
		Platform:  strings.TrimSpace(strings.ToLower(f.Platform)),
		GroupID:   f.GroupID,
		Model:     f.ModelFilter(),
		QueryMode: f.EffectiveQueryMode(f.QueryMode),
	}
}

// OpsDashboardModel is one model with traffic in a dashboard window (successful requests plus errors).
type OpsDashboardModel struct {
	Model        string `json:"model"`
	RequestCount int64  `json:"request_count"`
}

// OpsDashboardModelsResponse lists the models with traffic in a window, most requests first.
type OpsDashboardModelsResponse struct {
	Models []*OpsDashboardModel `json:"models"`
}

type OpsRateSummary struct {
	Current float64 `json:"current"`
	Peak    float64 `json:"peak"`
	Avg     float64 `json:"avg"`
}

type OpsPercentiles struct {
	P50 *int `json:"p50_ms"`
	P90 *int `json:"p90_ms"`
	P95 *int `json:"p95_ms"`
	P99 *int `json:"p99_ms"`
	Avg *int `json:"avg_ms"`
	Max *int `json:"max_ms"`
}

// OpsOutputTPS describes per-request output rates, not aggregate token throughput.
type OpsOutputTPS struct {
	P5          *float64 `json:"p5"`
	P10         *float64 `json:"p10"`
	P50         *float64 `json:"p50"`
	Avg         *float64 `json:"avg"`
	SampleCount int64    `json:"sample_count"`
}

type OpsDashboardOverview struct {
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Platform  string    `json:"platform"`
	GroupID   *int64    `json:"group_id"`

	// HealthScore is a backend-computed overall health score (0-100).
	// It is derived from the monitored metrics in this overview, plus best-effort system metrics/job heartbeats.
	HealthScore int `json:"health_score"`

	// Latest system-level snapshot (window=1m, global).
	SystemMetrics *OpsSystemMetricsSnapshot `json:"system_metrics"`

	// Background jobs health (heartbeats).
	JobHeartbeats []*OpsJobHeartbeat `json:"job_heartbeats"`

	SuccessCount         int64 `json:"success_count"`
	ErrorCountTotal      int64 `json:"error_count_total"`
	BusinessLimitedCount int64 `json:"business_limited_count"`

	ErrorCountSLA     int64 `json:"error_count_sla"`
	RequestCountTotal int64 `json:"request_count_total"`
	RequestCountSLA   int64 `json:"request_count_sla"`

	TokenConsumed int64 `json:"token_consumed"`

	SLA                          float64 `json:"sla"`
	ErrorRate                    float64 `json:"error_rate"`
	UpstreamErrorRate            float64 `json:"upstream_error_rate"`
	UpstreamErrorCountExcl429529 int64   `json:"upstream_error_count_excl_429_529"`
	Upstream429Count             int64   `json:"upstream_429_count"`
	Upstream529Count             int64   `json:"upstream_529_count"`

	QPS       OpsRateSummary `json:"qps"`
	TPS       OpsRateSummary `json:"tps"`
	OutputTPS *OpsOutputTPS  `json:"output_tps"`

	Duration OpsPercentiles `json:"duration"`
	TTFT     OpsPercentiles `json:"ttft"`

	// FilterApplied is set only for a model-filtered answer (see OpsDashboardFilterApplied).
	FilterApplied *OpsDashboardFilterApplied `json:"filter_applied,omitempty"`
}

type OpsLatencyHistogramBucket struct {
	Range string `json:"range"`
	Count int64  `json:"count"`
}

// OpsLatencyHistogramResponse is a coarse latency distribution histogram (success requests only).
// It is used by the Ops dashboard to quickly identify tail latency regressions.
type OpsLatencyHistogramResponse struct {
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Platform  string    `json:"platform"`
	GroupID   *int64    `json:"group_id"`

	TotalRequests int64                        `json:"total_requests"`
	Buckets       []*OpsLatencyHistogramBucket `json:"buckets"`

	// FilterApplied is set only for a model-filtered answer (see OpsDashboardFilterApplied).
	FilterApplied *OpsDashboardFilterApplied `json:"filter_applied,omitempty"`
}
