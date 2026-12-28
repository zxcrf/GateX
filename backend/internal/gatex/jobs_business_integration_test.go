//go:build integration

package gatex_test

// The business schedules of #140: subplans.downgrade and reqlog.retention are
// declared by jobs_wiring.go and dispatched through gatex/jobs, not by a
// hand-written ticker. Two modules share the database here, like two replicas
// of a rolling deployment: exactly one window is inserted per trigger, and a
// latest_only window missed over several days is caught up once.

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// fastJobs is an enabled queue that reacts in milliseconds instead of the
// production scan periods.
func fastJobs() gatex.Options {
	return gatex.Options{Jobs: jobs.Options{
		Enabled:            true,
		WorkerEnabled:      true,
		PollOnly:           true,
		DispatcherInterval: 100 * time.Millisecond,
		FetchPollInterval:  50 * time.Millisecond,
		CompletedRetention: time.Hour,
		DiscardedRetention: time.Hour,
		CancelledRetention: time.Hour,
	}}
}

// TestJobsSchedulePlanDowngrade: the due downgrade is applied by the
// subplans.downgrade schedule, declared with the #140 cadence, even while two
// replicas compete for its windows.
func TestJobsSchedulePlanDowngrade(t *testing.T) {
	k := newGrantsEnvOpts(t, envOpts{plans: true, opt: fastJobs()})
	plus := k.createPlan("Plus", map[string]any{"daily_limit": 30})
	pro := k.createPlan("Pro", map[string]any{"daily_limit": 100})
	bob := k.bob.NativeUserID

	res := k.assign(pro.ID, 1, bob)
	require.Equal(t, "assigned", res[0].Action, res[0].Error)
	proSub := res[0].SubscriptionID
	// Downgrading waits for the end of the Pro term.
	res = k.assign(plus.ID, 7, bob)
	require.Equal(t, "scheduled", res[0].Action, res[0].Error)
	changeID := k.planChanges(proSub)[0].ID

	// The other replica starts before the change is due, so both dispatchers
	// live when the window fires.
	_ = k.replica(fastJobs())

	var interval, grace int
	var queue, policy, scheduleType string
	require.NoError(t, k.db.QueryRow(`SELECT interval_seconds, queue, catchup_policy, misfire_grace_seconds, schedule_type
FROM gatex_job_schedules WHERE id = 'subplans.downgrade'`).Scan(&interval, &queue, &policy, &grace, &scheduleType))
	require.Equal(t, []any{15, "default", "skip", "interval"}, []any{interval, queue, policy, scheduleType})
	require.GreaterOrEqual(t, grace, 60)

	// The term ends now: the next interval window must apply the downgrade.
	_, err := k.db.Exec(`UPDATE user_subscriptions SET expires_at = NOW() + interval '1 second' WHERE id = $1`, proSub)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var status string
		if err := k.db.QueryRow(`SELECT status FROM gatex_subscription_changes WHERE id = $1`, changeID).Scan(&status); err != nil {
			return false
		}
		return status == "applied"
	}, 90*time.Second, 200*time.Millisecond, "the gatex/jobs schedule applies the due downgrade")

	// One change, and neither replica ever inserted a window twice: the
	// (schedule_id, window_start) unique key is the cross-replica guard.
	var applied int
	require.NoError(t, k.db.QueryRow(`SELECT COUNT(*) FROM gatex_subscription_changes
WHERE id = $1 AND status = 'applied' AND to_subscription_id IS NOT NULL`, changeID).Scan(&applied))
	require.Equal(t, 1, applied)
	var duplicates int
	require.NoError(t, k.db.QueryRow(`SELECT COUNT(*) FROM (
SELECT args->>'schedule_id' AS sid, args->>'window_start' AS win, COUNT(*) AS n
FROM river_job WHERE kind = 'gatex_schedule_window' AND args->>'schedule_id' = 'subplans.downgrade'
GROUP BY 1, 2 HAVING COUNT(*) > 1) dup`).Scan(&duplicates))
	require.Zero(t, duplicates, "two replicas must never insert the same schedule window twice")
}

// retentionES is the Elasticsearch surface a retention round talks to: one
// monthly index, a date mapping for @timestamp, and an asynchronous deletion
// that completes on the first poll.
type retentionES struct {
	srv     *httptest.Server
	deletes atomic.Int32
}

func newRetentionES(t *testing.T) *retentionES {
	t.Helper()
	e := &retentionES{}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/_cat/indices/"):
			writeRetentionJSON(t, w, []map[string]any{{"index": "gatex-body-log-2026.12", "status": "open"}})
		case strings.Contains(r.URL.Path, "_field_caps"):
			writeRetentionJSON(t, w, map[string]any{"fields": map[string]any{
				"@timestamp": map[string]any{"date": map[string]any{}},
			}})
		case strings.HasSuffix(r.URL.Path, "_count"):
			writeRetentionJSON(t, w, map[string]any{"count": 0, "_shards": map[string]any{"failed": 0}})
		case strings.HasSuffix(r.URL.Path, "_delete_by_query"):
			e.deletes.Add(1)
			writeRetentionJSON(t, w, map[string]any{"task": "node1:5"})
		case strings.HasPrefix(r.URL.Path, "/_tasks/"):
			writeRetentionJSON(t, w, map[string]any{"completed": true, "response": map[string]any{
				"deleted": 3, "version_conflicts": 0, "timed_out": false, "failures": []any{},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func writeRetentionJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("fake elasticsearch: encode: %v", err)
	}
}

// TestJobsScheduleRetentionLatestOnly: the daily round is a gatex/jobs cron
// schedule; after several missed 02:00 boundaries the latest_only catch-up runs
// it exactly once, and the running Elasticsearch task is observed by the
// asynchronous poll job rather than a second daily round.
func TestJobsScheduleRetentionLatestOnly(t *testing.T) {
	es := newRetentionES(t)
	opt := fastJobs()
	opt.RequestLog = reqlog.Config{
		Enabled:      true,
		ES:           reqlog.ESConfig{URL: es.srv.URL},
		IndexPattern: "gatex-body-log-{yyyy.mm}",
	}
	e := newEnv(t, envOpts{opt: opt})
	_ = e.replica(opt)

	var cron, tz, queue, policy string
	require.NoError(t, e.db.QueryRow(`SELECT cron_expr, timezone, queue, catchup_policy
FROM gatex_job_schedules WHERE id = 'reqlog.retention'`).Scan(&cron, &tz, &queue, &policy))
	require.Equal(t, []any{"0 2 * * *", "Asia/Shanghai", "maintenance", "latest_only"}, []any{cron, tz, queue, policy})

	// Rewind the watermark over three missed 02:00 windows: the next dispatch
	// must collapse them into the latest one.
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Now().In(loc)
	missed := time.Date(now.Year(), now.Month(), now.Day(), 2, 0, 0, 0, loc).AddDate(0, 0, -3)
	_, err = e.db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $1, last_dispatched_window = NULL,
last_completed_window = NULL, last_status = 'idle', last_warning = '' WHERE id = 'reqlog.retention'`, missed.UTC())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		var running bool
		var finished sql.NullTime
		if err := e.db.QueryRow(`SELECT running, finished_at FROM gatex_request_log_retention WHERE id = 1`).Scan(&running, &finished); err != nil {
			return false
		}
		return !running && finished.Valid
	}, 90*time.Second, 250*time.Millisecond, "the scheduled round and its asynchronous poll finish")

	// One latest_only window, one deletion submission, one stored result: the
	// poll observed the in-flight task instead of starting a second round.
	var windows int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM river_job
WHERE kind = 'gatex_schedule_window' AND args->>'schedule_id' = 'reqlog.retention'`).Scan(&windows))
	require.Equal(t, 1, windows, "latest_only catches up the latest missed window only")
	var polls int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM river_job WHERE kind = 'reqlog.retention.poll'`).Scan(&polls))
	require.Equal(t, 1, polls, "the asynchronous observer checked the in-flight deletion once")
	var deleted int64
	var errMsg string
	require.NoError(t, e.db.QueryRow(`SELECT deleted, error FROM gatex_request_log_retention WHERE id = 1`).Scan(&deleted, &errMsg))
	require.EqualValues(t, 3, deleted)
	require.Empty(t, errMsg)
	require.EqualValues(t, 1, es.deletes.Load(), "one round submits one deletion")

	// The schedule advanced past the caught-up window, so the round does not
	// run again until the next 02:00.
	var next time.Time
	var status string
	require.NoError(t, e.db.QueryRow(`SELECT next_run_at, last_status FROM gatex_job_schedules WHERE id = 'reqlog.retention'`).Scan(&next, &status))
	require.True(t, next.After(missed), "the missed windows are consumed, not replayed")
	require.Equal(t, "succeeded", status)
}
