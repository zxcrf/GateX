//go:build integration

// The coverage banner of the operations report over HTTP (issue 198): the five
// states the page must tell apart — fully summarized, a historical gap while a
// backfill runs, a paused/failed schedule, the hour still in flight and the
// redacted team view — all read from the coverage and schedule tables, never
// from usage_logs.
package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

// coverageRouter mounts the platform and (optionally scoped) team coverage
// routes over the board env's service.
func (e *bizHTTPEnv) coverageRouter(sc *Scope) *gin.Engine {
	r := gin.New()
	api := &API{d: Deps{Usage: e.svc}}
	r.Group("/x").GET("/coverage", api.businessCoverage)
	team := r.Group("/team")
	if sc != nil {
		team.Use(func(c *gin.Context) { c.Set(string(keyScope), *sc) })
	}
	team.GET("/teams/:id/usage/business/coverage", api.teamBusinessCoverage)
	return r
}

// coverageGet answers one coverage route.
func (e *bizHTTPEnv) coverageGet(t *testing.T, sc *Scope, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.coverageRouter(sc).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// gapHours removes the coverage of n hours from start, so the summaries report
// a real hole.
func (e *bizHTTPEnv) gapHours(t *testing.T, start time.Time, n int) {
	t.Helper()
	_, err := e.db.Exec(`DELETE FROM gatex_usage_rollup_coverage
		WHERE granularity = 'hour' AND bucket_start >= $1 AND bucket_start < $2`,
		start, start.Add(time.Duration(n)*time.Hour))
	require.NoError(t, err)
}

// setSchedule writes one rollup schedule row with the state under test.
func (e *bizHTTPEnv) setSchedule(t *testing.T, id string, enabled bool, status, lastError string) {
	t.Helper()
	_, err := e.db.Exec(`INSERT INTO gatex_job_schedules
		(id, kind, schedule_type, cron_expr, timezone, enabled, next_run_at, last_status, last_error)
		VALUES ($1, $1, 'cron', '0 * * * *', 'UTC', $2, now() + interval '7 minutes', $3, $4)
		ON CONFLICT (id) DO UPDATE
		SET enabled = EXCLUDED.enabled, last_status = EXCLUDED.last_status, last_error = EXCLUDED.last_error,
		    next_run_at = EXCLUDED.next_run_at`, id, enabled, status, lastError)
	require.NoError(t, err)
}

func TestBusinessCoverageHTTPComplete(t *testing.T) {
	e := newBizHTTPEnv(t)
	// The truth table is gone: the report must answer from the summaries alone.
	_, err := e.db.Exec(`ALTER TABLE usage_logs RENAME TO usage_logs_probe`)
	require.NoError(t, err)

	rec := e.coverageGet(t, nil, "/x/coverage?"+e.windowQuery())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	data := decodeSuccess(t, rec)
	require.Equal(t, "complete", data["status"])
	require.Equal(t, true, data["complete"])
	require.Empty(t, data["gaps"])
	require.Empty(t, data["days"])
	require.Equal(t, true, data["rollup_only"])
}

func TestBusinessCoverageHTTPHistoricalGapCatchingUp(t *testing.T) {
	e := newBizHTTPEnv(t)
	e.gapHours(t, e.from, 1)
	e.setSchedule(t, "usage.rollup.hourly", true, "running", "")

	rec := e.coverageGet(t, nil, "/x/coverage?"+e.windowQuery())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	data := decodeSuccess(t, rec)
	require.Equal(t, "catching_up", data["status"])
	require.Equal(t, false, data["complete"])
	require.Equal(t, "run_in_flight", data["reason"])
	gaps := data["gaps"].([]any)
	require.Len(t, gaps, 1)
	gap := gaps[0].(map[string]any)
	require.Equal(t, float64(1), gap["hours"])
	require.Equal(t, float64(1), gap["missing_hours"])
	require.NotEmpty(t, data["days"])
	require.NotEmpty(t, data["schedules"])
	require.NotNil(t, data["next_run_at"])
}

func TestBusinessCoverageHTTPScheduleStalled(t *testing.T) {
	e := newBizHTTPEnv(t)
	e.gapHours(t, e.from, 1)

	e.setSchedule(t, "usage.rollup.hourly", true, "failed", "panic: operator-only stack")
	rec := e.coverageGet(t, nil, "/x/coverage?"+e.windowQuery())
	data := decodeSuccess(t, rec)
	require.Equal(t, "stalled", data["status"])
	require.Equal(t, "schedule_failed", data["reason"])
	require.Contains(t, rec.Body.String(), "operator-only stack", "the platform view keeps the operator message")

	e.setSchedule(t, "usage.rollup.hourly", false, "idle", "")
	rec = e.coverageGet(t, nil, "/x/coverage?"+e.windowQuery())
	data = decodeSuccess(t, rec)
	require.Equal(t, "stalled", data["status"])
	require.Equal(t, "schedule_paused", data["reason"])
}

func TestBusinessCoverageHTTPCurrentHourIsNotAGap(t *testing.T) {
	e := newBizHTTPEnv(t)
	_, err := e.db.Exec(`ALTER TABLE usage_logs RENAME TO usage_logs_probe`)
	require.NoError(t, err)
	// The window starts in the current, still-open hour: nothing in it is due
	// yet, so it is an empty-but-complete answer, never a gap.
	hour := time.Now().UTC().Truncate(time.Hour)
	query := fmt.Sprintf("period=custom&timezone=UTC&start_time=%s&end_time=%s",
		hour.Add(-time.Minute).Format(time.RFC3339), hour.Add(3*time.Hour).Format(time.RFC3339))
	rec := e.coverageGet(t, nil, "/x/coverage?"+query)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	data := decodeSuccess(t, rec)
	require.Equal(t, "complete", data["status"])
	require.Equal(t, true, data["complete"])
	require.Empty(t, data["gaps"])
}

func TestBusinessCoverageHTTPTeamViewIsRedacted(t *testing.T) {
	e := newBizHTTPEnv(t)
	e.gapHours(t, e.from, 1)
	e.setSchedule(t, "usage.rollup.hourly", false, "failed", "panic: operator-only stack")

	sc := &Scope{Actor: teamsvc.PlatformActor(e.root.Path, 0), Platform: false}
	path := fmt.Sprintf("/team/teams/%d/usage/business/coverage?%s", e.root.ID, e.windowQuery())
	rec := e.coverageGet(t, sc, path)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	require.NotContains(t, body, "usage.rollup.hourly")
	require.NotContains(t, body, "operator-only stack")
	require.NotContains(t, body, "last_error")
	require.NotContains(t, body, "schedules")
	require.NotContains(t, body, "next_run_at")
	require.NotContains(t, body, "reason")

	data := decodeSuccess(t, rec)
	require.Equal(t, "stalled", data["status"])
	require.Equal(t, false, data["complete"])
	require.NotEmpty(t, data["days"])
}
