//go:build integration

// The operations report's six-dimension pivot (#167): the business category
// (tasktag's taxonomy, with unknown and unlabelled kept apart), the lazy
// join, the date filter that links the trend chart to the table, the default
// day order and the additivity of the shared metric layer.
package usage_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"strconv"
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

// exportZip streams one export into a buffer and reads the archive back.
func exportZip(t *testing.T, e *env, sc usage.BusinessScope, w usage.BusinessWindow, q usage.BusinessPivotExportQuery) (map[string][]byte, usage.BusinessPivotExportStats) {
	t.Helper()
	var buf bytes.Buffer
	stats, err := e.svc.WriteBusinessPivotExport(context.Background(), sc, w, q, &buf)
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		files[f.Name] = body
	}
	return files, stats
}

// exportCSV parses the CSV entry: the UTF-8 BOM is checked and stripped.
func exportCSV(t *testing.T, files map[string][]byte, name string) ([][]string, []string, map[string]int) {
	t.Helper()
	body, ok := files[name]
	require.True(t, ok, "the archive holds %s", name)
	require.True(t, bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}), "the CSV starts with the UTF-8 BOM")
	rows, err := csv.NewReader(bytes.NewReader(body[3:])).ReadAll()
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	header := rows[0]
	cols := map[string]int{}
	for i, name := range header {
		cols[name] = i
	}
	return rows[1:], header, cols
}

// exportRow finds the row whose column equals value.
func exportRow(t *testing.T, rows [][]string, cols map[string]int, column, value string) []string {
	t.Helper()
	for _, row := range rows {
		if row[cols[column]] == value {
			return row
		}
	}
	t.Fatalf("no row with %s=%q in %v", column, value, rows)
	return nil
}

func TestBusinessPivotExportZip(t *testing.T) {
	r := newReportEnv(t)
	r.seed()

	files, stats := exportZip(t, r.e, bizPlatform(), r.w, usage.BusinessPivotExportQuery{})
	require.Equal(t, "ops-report-platform-2026-03-01_2026-03-04.csv", stats.CSVName)
	require.Len(t, files, 2)
	require.Contains(t, files, stats.CSVName)
	require.Contains(t, files, "METRICS.md")

	rows, header, cols := exportCSV(t, files, stats.CSVName)
	// The full six dimensions, in that order: day, dept, user, api_key, model,
	// task_category.
	require.Equal(t, []string{"day", "dept", "dept_code", "user_name", "user_email",
		"api_key_name", "api_key_masked", "model", "task_category"}, header[0:9])
	require.Equal(t, 4, stats.Rows, "one flat row per full dimension key")
	require.False(t, stats.Truncated)

	software := exportRow(t, rows, cols, "task_category", "software")
	require.Equal(t, "alpha", software[cols["dept"]])
	require.Equal(t, "Ann", software[cols["user_name"]])
	require.Equal(t, "ann@x.co", software[cols["user_email"]])
	require.Equal(t, "m-a", software[cols["model"]])
	require.Equal(t, "100", software[cols["prompt_tokens"]])
	require.Equal(t, "120", software[cols["total_tokens"]])
	require.Equal(t, "1", software[cols["ttft_samples"]])
	require.Equal(t, "100", software[cols["ttft_sum_ms"]])
	// The key is masked in the export, never the raw value.
	require.NotEmpty(t, software[cols["api_key_masked"]])
	require.NotEqual(t, "sk-ann-abcdefghijklmnopqrstuvwxyz", software[cols["api_key_masked"]])
	require.Contains(t, software[cols["api_key_masked"]], "****")
	// Derived columns come from the base ones, not from a second average.
	require.InDelta(t, 100, parseCSVFloat(t, software[cols["isl"]]), 1e-9)
	require.InDelta(t, 20, parseCSVFloat(t, software[cols["osl"]]), 1e-9)
	require.InDelta(t, 100, parseCSVFloat(t, software[cols["ttft_ms"]]), 1e-9)
	require.InDelta(t, 20, parseCSVFloat(t, software[cols["output_tps"]]), 1e-9)
	require.Equal(t, "0", software[cols["context_reuse_rate"]], "no cache read over a non-empty prompt is 0")
	require.NotContains(t, cols, "active_users", "a user-keyed export has no distinct count")
	require.Contains(t, cols, "cost", "the window bills")

	// unknown and unlabelled stay two buckets.
	require.NotEmpty(t, exportRow(t, rows, cols, "task_category", "unknown"))
	require.NotEmpty(t, exportRow(t, rows, cols, "task_category", "unlabelled"))

	manifest := string(files["METRICS.md"])
	require.Contains(t, manifest, "exported_rows: 4")
	require.Contains(t, manifest, "truncated: false")
	require.Contains(t, manifest, "max_rows: 500000")
	require.Contains(t, manifest, "SUM(cache_read_tokens) / SUM(prompt_tokens)")

	// Without the user dimension the distinct accounts are counted per row, and
	// the base/derived columns still agree.
	byModel, byModelStats := exportZip(t, r.e, bizPlatform(), r.w, usage.BusinessPivotExportQuery{Dims: []string{"model"}})
	modelRows, _, modelCols := exportCSV(t, byModel, byModelStats.CSVName)
	require.Len(t, modelRows, 2)
	mA := exportRow(t, modelRows, modelCols, "model", "m-a")
	require.Equal(t, "2", mA[modelCols["requests"]])
	require.Equal(t, "130", mA[modelCols["prompt_tokens"]], "100 + 30")
	require.Equal(t, "155", mA[modelCols["total_tokens"]], "130 prompt + 25 output")
	require.Equal(t, "1", mA[modelCols["active_users"]])
	require.Equal(t, "1", mA[modelCols["ttft_samples"]])
	require.Equal(t, "0", mA[modelCols["context_reuse_rate"]])
	require.Contains(t, string(byModel["METRICS.md"]), "不可跨行相加")

	// The department bucket, the day expression and the date filter together: the
	// members' team map joins as arrays, the day is local and the filter slices
	// the window.
	byDept, deptStats := exportZip(t, r.e, bizPlatform(), r.w, usage.BusinessPivotExportQuery{
		Dims: []string{"dept", "day", "task_category"}, Day: "2026-03-01",
	})
	deptRows, deptHeader, deptCols := exportCSV(t, byDept, deptStats.CSVName)
	require.Equal(t, []string{"dept", "dept_code", "day", "task_category"}, deptHeader[0:4])
	require.Len(t, deptRows, 3, "three task buckets of the one day")
	softwareDay := exportRow(t, deptRows, deptCols, "task_category", "software")
	require.Equal(t, "alpha", softwareDay[deptCols["dept"]])
	require.Equal(t, "2026-03-01", softwareDay[deptCols["day"]])

	// A keyword narrows the exported rows; the manifest reports what was written.
	searched, searchedStats := exportZip(t, r.e, bizPlatform(), r.w, usage.BusinessPivotExportQuery{Dims: []string{"model"}, Q: "m-b"})
	require.Equal(t, 1, searchedStats.Rows)
	searchRows, _, searchCols := exportCSV(t, searched, searchedStats.CSVName)
	require.Equal(t, "m-b", searchRows[0][searchCols["model"]])

	// The row cap: one row kept, the extra row read proves the cut.
	capped, cappedStats := exportZip(t, r.e, bizPlatform(), r.w, usage.BusinessPivotExportQuery{Dims: []string{"model"}, MaxRows: 1})
	require.Equal(t, 1, cappedStats.Rows)
	require.True(t, cappedStats.Truncated)
	capRows, _, _ := exportCSV(t, capped, cappedStats.CSVName)
	require.Len(t, capRows, 1)
	capManifest := string(capped["METRICS.md"])
	require.Contains(t, capManifest, "exported_rows: 1")
	require.Contains(t, capManifest, "truncated: true")
}

// A zero-billing window leaves the cost column and its formula out.
func TestBusinessPivotExportZeroBilling(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 2))
	e.bizReportRow(ann.NativeUserID, key, "m-a", "req-zero", 100, [4]int{10, 1, 0, 0}, 0, 500, true, start.Add(time.Hour))

	files, stats := exportZip(t, e, bizPlatform(), w, usage.BusinessPivotExportQuery{Dims: []string{"model"}})
	rows, _, cols := exportCSV(t, files, stats.CSVName)
	require.Len(t, rows, 1)
	require.NotContains(t, cols, "cost")
	manifest := string(files["METRICS.md"])
	require.Contains(t, manifest, "the cost column is absent")
	require.NotContains(t, manifest, "| cost |")
}

func parseCSVFloat(t *testing.T, cell string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(cell, 64)
	require.NoError(t, err)
	return v
}
