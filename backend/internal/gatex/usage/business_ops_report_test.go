//go:build integration

// The operations report's six-dimension pivot (#167): the business category
// (tasktag's taxonomy, with unknown and unlabelled kept apart), the lazy
// join, the date filter that links the trend chart to the table, the default
// day order and the additivity of the shared metric layer.
package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// bizReportRow seeds one usage row with the experience columns the report reads:
// the request id (the task label's join key), the first token time, the stream
// flag and the duration. A nil requestID or firstTokenMs is SQL NULL.
func (e *env) bizReportRow(native, key int64, model string, requestID, firstTokenMs any, tok [4]int, cost float64, durationMs int, stream bool, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, request_id,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost,
  duration_ms, first_token_ms, stream, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10,$11,$12,$13,$14)`,
		native, key, e.acct, model, requestID, tok[0], tok[1], tok[2], tok[3], cost, durationMs, firstTokenMs, stream, at)
	require.NoError(e.t, err)
}

// bizTask records the task label of one request (gatex_response_ids), the way
// the gateway's tagger does.
func (e *env) bizTask(requestID string, key int64, macro, tag string, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro, task_tag, task_version)
VALUES ($1,$2,200,$3,$4,$5,2)`, requestID, key, at, macro, tag)
	require.NoError(e.t, err)
}

// reportEnv is the two-person, one-team fixture of the report tests.
type reportEnv struct {
	e      *env
	w      usage.BusinessWindow
	at     time.Time
	ann    int64
	annKey int64
	bob    int64
	bobKey int64
}

func newReportEnv(t *testing.T) *reportEnv {
	t.Helper()
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 3, 4, 0, 0, 0, 0, loc)
	return &reportEnv{
		e: e, w: bizWindow(loc, start, end), at: start.Add(10 * time.Hour),
		ann: ann.NativeUserID, annKey: annKey,
		bob: bob.NativeUserID, bobKey: bobKey,
	}
}

// seed mixes the three task buckets: a labelled request, an unknown one and two
// with no response row at all (one without a request id).
func (r *reportEnv) seed() {
	r.e.bizReportRow(r.ann, r.annKey, "m-a", "req-sw", 100, [4]int{100, 20, 0, 0}, 1, 1100, true, r.at)
	r.e.bizReportRow(r.bob, r.bobKey, "m-b", "req-unk", 200, [4]int{50, 10, 0, 0}, 0.5, 1200, true, r.at)
	r.e.bizReportRow(r.ann, r.annKey, "m-a", "req-norow", nil, [4]int{30, 5, 0, 0}, 0, 500, false, r.at)
	r.e.bizReportRow(r.bob, r.bobKey, "m-b", nil, nil, [4]int{20, 0, 0, 0}, 0, 400, false, r.at)
	r.e.bizTask("req-sw", r.annKey, "software", "software:debugging", r.at)
	r.e.bizTask("req-unk", r.bobKey, "unknown", "unknown:unknown", r.at)
}

func TestBusinessPivotTaskCategoryBuckets(t *testing.T) {
	r := newReportEnv(t)
	r.seed()

	byTask := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{Dims: []string{"task_category", "model"}})
	require.Equal(t, "task_category", byTask.Dim)
	require.EqualValues(t, 4, byTask.Totals.Requests)
	require.EqualValues(t, 200, byTask.Totals.PromptTokens)
	require.EqualValues(t, 35, byTask.Totals.OutputTokens)
	require.EqualValues(t, 235, byTask.Totals.TotalTokens)
	require.InDelta(t, 1.5, byTask.Totals.Cost, 1e-9)
	require.EqualValues(t, 2, byTask.Totals.ActiveUsers)
	require.EqualValues(t, 2, byTask.Totals.TTFTSamples, "the two streamed requests with a first token")
	require.NotNil(t, byTask.Totals.TTFTMs)
	require.InDelta(t, 150, *byTask.Totals.TTFTMs, 1e-9)
	require.NotNil(t, byTask.Totals.OutputTPS)
	require.InDelta(t, 15, *byTask.Totals.OutputTPS, 1e-9, "(20+10) tokens over (1000+1000) decode ms")
	require.InDelta(t, 50, *byTask.Totals.ISL, 1e-9)
	require.InDelta(t, 8.75, *byTask.Totals.OSL, 1e-9)

	software := pivotItem(t, byTask, "software")
	require.EqualValues(t, 1, software.Requests)
	require.EqualValues(t, 120, software.TotalTokens)
	require.EqualValues(t, 1, software.ActiveUsers)
	require.InDelta(t, 100, *software.ISL, 1e-9)
	require.InDelta(t, 20, *software.OSL, 1e-9)
	require.InDelta(t, 100, *software.TTFTMs, 1e-9)
	require.EqualValues(t, 1, software.TTFTSamples)
	require.InDelta(t, 20, *software.OutputTPS, 1e-9)
	require.Equal(t, map[string]string{"task_category": "software"}, software.Filter)

	// unknown: the rules answered nothing; it is not the same bucket as the rows
	// the tagger never saw.
	unknown := pivotItem(t, byTask, "unknown")
	require.EqualValues(t, 1, unknown.Requests)
	require.EqualValues(t, 60, unknown.TotalTokens)

	unlabelled := pivotItem(t, byTask, "unlabelled")
	require.EqualValues(t, 2, unlabelled.Requests, "the row without a response row and the one without a request id")
	require.EqualValues(t, 55, unlabelled.TotalTokens)
	require.Zero(t, unlabelled.TTFTSamples)
	require.Nil(t, unlabelled.TTFTMs)
	require.Nil(t, unlabelled.OutputTPS, "no latency sample")

	require.Len(t, byTask.Items, 3)
	require.EqualValues(t, byTask.Totals.TotalTokens, mustSum(byTask, func(it *usage.BusinessPivotItem) int64 { return it.TotalTokens }))

	// Drilling into software keeps its exact filter and reads the same rows.
	models := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{
		Dims: []string{"task_category", "model"}, Level: 1,
		Filter: usage.BusinessPivotFilter{TaskCategory: "software"},
	})
	require.Equal(t, "model", models.Dim)
	require.EqualValues(t, software.Requests, models.Totals.Requests)
	require.EqualValues(t, software.TotalTokens, models.Totals.TotalTokens)
	require.InDelta(t, *software.TTFTMs, *models.Totals.TTFTMs, 1e-9)
	require.Len(t, models.Items, 1)
	require.Equal(t, "m-a", models.Items[0].Model)
	require.Equal(t, map[string]string{"task_category": "software", "model": "m-a"}, models.Items[0].Filter)
}

func TestBusinessPivotDayFilterAndDefaultOrder(t *testing.T) {
	r := newReportEnv(t)
	r.seed()
	// A second day, so the day level has two nodes.
	later := r.at.Add(24 * time.Hour)
	r.e.bizReportRow(r.ann, r.annKey, "m-a", "req-sw-2", 300, [4]int{10, 1, 0, 0}, 0, 900, true, later)

	days := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{Dims: []string{"day", "model"}})
	require.Len(t, days.Items, 2)
	require.Equal(t, "2026-03-02", days.Items[0].Date, "the day level defaults to newest first")
	require.Equal(t, "2026-03-01", days.Items[1].Date)

	// The day filter links a click on the trend chart to the table below.
	drill := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{
		Dims: []string{"day", "task_category"}, Level: 1,
		Filter: usage.BusinessPivotFilter{Day: "2026-03-01"},
	})
	require.EqualValues(t, 4, drill.Totals.Requests)
	require.Len(t, drill.Items, 3)

	// A day outside the window is an empty answer, not an error.
	outside := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{
		Dims: []string{"day", "model"}, Level: 1,
		Filter: usage.BusinessPivotFilter{Day: "2026-02-28"},
	})
	require.Zero(t, outside.Totals.Requests)
	require.Empty(t, outside.Items)
}

func TestBusinessPivotMetricsAreAdditive(t *testing.T) {
	r := newReportEnv(t)
	r.seed()

	models := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{Dims: []string{"model", "task_category"}})
	// Every additive primitive of the children sums to the level's totals.
	require.EqualValues(t, models.Totals.Requests, mustSum(models, func(it *usage.BusinessPivotItem) int64 { return it.Requests }))
	require.EqualValues(t, models.Totals.PromptTokens, mustSum(models, func(it *usage.BusinessPivotItem) int64 { return it.PromptTokens }))
	require.EqualValues(t, models.Totals.OutputTokens, mustSum(models, func(it *usage.BusinessPivotItem) int64 { return it.OutputTokens }))
	require.EqualValues(t, models.Totals.TTFTSamples, mustSum(models, func(it *usage.BusinessPivotItem) int64 { return it.TTFTSamples }))

	// A parent's ISL is its summed prompt over its summed usage requests, never
	// the mean of its children's ISLs.
	mA := pivotItem(t, models, "m-a")
	children := pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{
		Dims: []string{"model", "task_category"}, Level: 1,
		Filter: usage.BusinessPivotFilter{Model: "m-a"},
	})
	var prompt, usageRequests int64
	for i := range children.Items {
		it := &children.Items[i]
		prompt += it.PromptTokens
		// ISL is prompt / requests with usage; every seeded row reports usage.
		usageRequests += it.Requests
	}
	require.EqualValues(t, mA.PromptTokens, prompt)
	require.InDelta(t, float64(prompt)/float64(usageRequests), *mA.ISL, 1e-9)

	// The totals of a level equal the sum of its own items' components.
	require.InDelta(t, float64(models.Totals.PromptTokens)/float64(models.Totals.Requests), *models.Totals.ISL, 1e-9)
}

// mustSum sums one additive field of the items.
func mustSum(res *usage.BusinessPivotResult, f func(*usage.BusinessPivotItem) int64) int64 {
	var total int64
	for i := range res.Items {
		total += f(&res.Items[i])
	}
	return total
}

func TestBusinessSummaryAndActivityExperience(t *testing.T) {
	r := newReportEnv(t)
	r.seed()

	// The summary can afford the percentiles (#166): P50/P90 of the censored
	// TTFT over the whole window, plus its mean and the additive figures.
	sum, err := r.e.svc.BusinessSummary(context.Background(), bizPlatform(), r.w)
	require.NoError(t, err)
	totals := sum.Totals
	require.EqualValues(t, 2, totals.TTFTSamples)
	require.EqualValues(t, 0, totals.TTFTCensored)
	require.InDelta(t, 150, *totals.TTFTMs, 1e-9)
	require.InDelta(t, 150, *totals.TTFTP50Ms, 1e-9)
	require.InDelta(t, 190, *totals.TTFTP90Ms, 1e-9, "percentile_cont interpolates between 100 and 200")
	require.InDelta(t, 15, *totals.OutputTPS, 1e-9)
	require.InDelta(t, 1.5e6/235, *totals.CostPerMillionToken, 1e-9, "1.5 over 235 tokens")
	require.InDelta(t, 50, *totals.ISL, 1e-9)
	require.InDelta(t, 8.75, *totals.OSL, 1e-9)

	// An empty comparison window has no sample: the nulls stay null, never zero.
	require.Zero(t, sum.PrevTotals.TTFTSamples)
	require.Nil(t, sum.PrevTotals.TTFTMs)
	require.Nil(t, sum.PrevTotals.TTFTP50Ms)
	require.Nil(t, sum.PrevTotals.OutputTPS)

	// The activity series gives each day the P50 of its own samples (a percentile
	// is not additive, so the hour buckets cannot supply it) and the day's
	// token-weighted decode rate.
	act, err := r.e.svc.BusinessActivity(context.Background(), bizPlatform(), r.w)
	require.NoError(t, err)
	require.Len(t, act.Daily, 3, "the window's three natural days, zero-filled")
	day := act.Daily[0]
	require.Equal(t, "2026-03-01", day.Date)
	require.EqualValues(t, 4, day.Requests)
	require.EqualValues(t, 200, day.PromptTokens)
	require.EqualValues(t, 35, day.OutputTokens)
	require.EqualValues(t, 235, day.TotalTokens)
	require.InDelta(t, 1.5, day.Cost, 1e-9)
	require.EqualValues(t, 2, day.TTFTSamples)
	require.InDelta(t, 150, *day.TTFTMs, 1e-9)
	require.InDelta(t, 15, *day.OutputTPS, 1e-9)

	// A day without usage is filled, and has no sample rather than a zero.
	for _, empty := range act.Daily[1:] {
		require.Zero(t, empty.Requests)
		require.Zero(t, empty.TTFTSamples)
		require.Nil(t, empty.TTFTMs)
		require.Nil(t, empty.OutputTPS)
	}
}

func TestBusinessPivotPagination(t *testing.T) {
	r := newReportEnv(t)
	r.seed()

	// Two models: m-a (155 tokens) before m-b (80) in the default order.
	page := func(limit, offset int) *usage.BusinessPivotResult {
		t.Helper()
		return pivotRead(t, r.e, bizPlatform(), r.w, usage.BusinessPivotQuery{
			Dims: []string{"model"}, Limit: limit, Offset: offset,
		})
	}

	first := page(1, 0)
	require.Len(t, first.Items, 1)
	require.Equal(t, "m-a", first.Items[0].Model)
	require.Equal(t, 2, first.TotalRows)
	require.Equal(t, 0, first.Offset)
	require.True(t, first.HasMore)
	require.True(t, first.Truncated)
	require.EqualValues(t, 235, first.Totals.TotalTokens, "paging never narrows the parent totals")

	second := page(1, 1)
	require.Len(t, second.Items, 1)
	require.Equal(t, "m-b", second.Items[0].Model)
	require.False(t, second.HasMore)
	require.EqualValues(t, 235, second.Totals.TotalTokens)

	// An offset at or past the end answers an empty page with the same totals.
	for _, offset := range []int{2, 5} {
		empty := page(1, offset)
		require.Empty(t, empty.Items, "offset %d", offset)
		require.False(t, empty.HasMore, "offset %d", offset)
		require.Equal(t, 2, empty.TotalRows, "offset %d", offset)
	}

	// A negative offset is refused by the service too.
	_, err := r.e.svc.BusinessPivotSnapshot(context.Background(), bizPlatform(), r.w, usage.BusinessPivotQuery{
		Dims: []string{"model"}, Offset: -1,
	})
	require.ErrorIs(t, err, usage.ErrInvalidBusinessQuery)
}
