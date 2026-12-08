//go:build integration

package usage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// opsRaw writes an ops_error_logs row with every column the failure rules look at.
func (e *mpEnv) opsRaw(at time.Time, model, requested string, status int, owner string, countTokens bool, account int64, events []any) {
	e.t.Helper()
	var ev any
	if events != nil {
		raw, err := json.Marshal(events)
		require.NoError(e.t, err)
		ev = string(raw)
	}
	_, err := e.db.Exec(`INSERT INTO ops_error_logs (created_at, model, requested_model, status_code, error_phase, error_type, error_owner,
  is_business_limited, is_count_tokens, account_id, upstream_errors) VALUES ($1,$2,$3,$4,'upstream','upstream_error',$5,false,$6,$7,$8::jsonb)`,
		at, model, requested, status, owner, countTokens, account, ev)
	require.NoError(e.t, err)
}

// The model m-y on account A, built to isolate one rule per row:
//
//	S1 stream ttft 100 dur 1100 in 100 out 50 cache creation 40 cache read 10 -> tpot 20, rate 50
//	S2 stream ttft 200 dur 700  in 100 out 5                                   -> fails ONLY the 10-output-token rule: ttft and duration samples, no tpot or rate
//	S3 stream ttft 300 dur 2300 in 100 out 20                                  -> tpot 100, rate 10
//
// ops rows of the failure rules (T1 hour):
//
//	O1 provider 502, events [A failover, an event WITHOUT account_id]            -> 1 attempt on A
//	O2 client 400, events [A]                                                    -> a client failure: nothing
//	O3 provider 502 but a count_tokens request, events [A]                       -> nothing
//	O4 model m-z whose requested_model is m-y, events [A]                        -> another model: nothing
//	O5 model m-y whose requested_model is m-z, provider 503, events [A]          -> 1 attempt (the model column decides)
//	O6 provider 502, one event [A] that says 3 earlier attempts were dropped    -> 1 attempt, dropped 3
func newRulesEnv(t *testing.T) *mpEnv {
	e := newMPEnv(t)
	mk := func(at time.Time, out int, cc, cr int64, ttft, dur int) {
		e.lput(lrow{user: e.user, key: e.apiKey, account: e.a, model: "m-y", stream: true, in: 100, out: out, cc: cc, cr: cr, cost: 1, duration: dur, ttft: ttft, at: at})
	}
	mk(mpT1, 50, 40, 10, 100, 1100)
	mk(mpT1.Add(time.Minute), 5, 0, 0, 200, 700)
	mk(mpT1.Add(2*time.Minute), 20, 0, 0, 300, 2300)

	at := mpT1.Add(20 * time.Minute)
	e.opsRaw(at, "m-y", "m-y", 502, "provider", false, e.a, []any{attempt(e.a, "failover", 502), map[string]any{"kind": "retry", "upstream_status_code": 500}})
	e.opsRaw(at, "m-y", "m-y", 400, "client", false, e.a, []any{attempt(e.a, "http_error", 400)})
	e.opsRaw(at, "m-y", "m-y", 502, "provider", true, e.a, []any{attempt(e.a, "http_error", 502)})
	e.opsRaw(at, "m-z", "m-y", 502, "provider", false, e.a, []any{attempt(e.a, "http_error", 502)})
	e.opsRaw(at, "m-y", "m-z", 503, "provider", false, e.a, []any{attempt(e.a, "http_error", 503)})
	e.opsRaw(at, "m-y", "m-y", 502, "provider", false, e.a, []any{map[string]any{"account_id": e.a, "kind": "failover", "upstream_status_code": 502, "dropped_earlier_attempts": 3}})
	return e
}

func TestModelProvidersLatencySampleRulesAndCacheCreation(t *testing.T) {
	e := newRulesEnv(t)
	res, err := e.svc.ModelProviders(context.Background(), mpStart, mpEnd, "m-y", usage.GranularityHour)
	require.NoError(t, err)
	require.Len(t, res.Providers, 1)
	p := res.Providers[0]
	require.Equal(t, e.a, p.AccountID)
	require.EqualValues(t, 3, p.Requests)

	// cache creation reaches the totals, the prompt side and the hit rate (cr / (in + cc + cr))
	require.EqualValues(t, []int64{300, 75, 40, 10}, []int64{p.InputTokens, p.OutputTokens, p.CacheCreationTokens, p.CacheReadTokens})
	require.EqualValues(t, 350, p.PromptTokens)
	require.EqualValues(t, 425, p.TotalTokens)
	fp(t, 10.0/350, p.CacheHitRate, "cache hit rate")
	fp(t, 350.0/3, p.ISL, "isl")

	// S2 has a first token and a duration but fails only the output-token rule.
	require.EqualValues(t, 3, p.TTFT.Samples)
	require.EqualValues(t, 3, p.Duration.Samples)
	require.EqualValues(t, 2, p.TPOT.Samples, "S2 (5 output tokens) is no tpot sample")
	require.EqualValues(t, 2, p.Rate.Samples, "S2 (5 output tokens) is no rate sample")
	fp(t, 60, p.TPOT.P50, "tpot p50 of 20 and 100")
	fp(t, 30, p.Rate.Avg, "rate avg of 50 and 10")
}

func TestModelProvidersFailureRules(t *testing.T) {
	e := newRulesEnv(t)
	ctx := context.Background()
	res, err := e.svc.ModelProviders(ctx, mpStart, mpEnd, "m-y", usage.GranularityHour)
	require.NoError(t, err)
	require.True(t, res.Errors.Available, res.Errors.Reason)
	p := res.Providers[0]
	// O1 (the event without an account is dropped), O5 (the model column decides) and O6;
	// not O2 (client), O3 (count_tokens), O4 (another model).
	require.NotNil(t, p.FailedAttempts)
	require.EqualValues(t, 3, *p.FailedAttempts)
	fp(t, 0.5, p.SuccessRate, "3 served of 6 attempts")
	require.EqualValues(t, 3, res.Errors.DroppedAttempts, "dropped_earlier_attempts of the events")
	require.EqualValues(t, 3, *barAt(t, p, e.keyT1).Errors)

	// final failures of the model: O1, O5, O6 (not the client's O2, count_tokens O3, other model O4)
	require.EqualValues(t, 3, *res.Availability.FinalFailed)
	require.EqualValues(t, 0, *res.Availability.Recovered)
	fp(t, 0.5, res.Availability.Rate, "model availability")

	// the drawer agrees
	d, err := e.svc.ProviderDetail(ctx, mpStart, mpEnd, "m-y", usage.GranularityHour, e.a)
	require.NoError(t, err)
	require.EqualValues(t, 3, *d.Provider.FailedAttempts)
	require.EqualValues(t, 3, d.Errors.DroppedAttempts)
	require.InDelta(t, 1.0, d.Provider.TokenShare, 1e-9, "the only provider holds the whole model")
	require.EqualValues(t, 3, d.Provider.Requests)
	var trendErrors int64
	for _, tp := range d.Trend {
		trendErrors += *tp.Errors
	}
	require.EqualValues(t, 3, trendErrors)

	// A recovered row with no events is counted as recovered and blames nobody.
	e.opsRaw(mpT1.Add(30*time.Minute), "m-y", "m-y", 200, "provider", false, 0, nil)
	res, err = e.svc.ModelProviders(ctx, mpStart, mpEnd, "m-y", usage.GranularityHour)
	require.NoError(t, err)
	require.EqualValues(t, 1, *res.Availability.Recovered)
	require.EqualValues(t, 3, *res.Providers[0].FailedAttempts)
}

// The runtime setting ops_advanced_settings.data_retention overrides the config
// (the cleanup re-reads it on every run), and a negative number of days means
// the error log is never cleaned.
func TestModelProvidersEffectiveRetention(t *testing.T) {
	e := newMPEnv(t)
	ctx := context.Background()
	now := mpStart.Add(10 * 24 * time.Hour) // the window starts 10 days ago
	e.svc.SetNowForTest(func() time.Time { return now })
	setting := func(v string) {
		t.Helper()
		_, err := e.db.Exec(`INSERT INTO settings (key, value) VALUES ('ops_advanced_settings', $1) ON CONFLICT (key) DO UPDATE SET value = $1`, v)
		require.NoError(t, err)
	}
	check := func(name string, available bool, reason string, days *int) {
		t.Helper()
		res, err := e.svc.ModelProviders(ctx, mpStart, mpEnd, "m-x", usage.GranularityHour)
		require.NoError(t, err, name)
		require.Equal(t, available, res.Errors.Available, name+" "+res.Errors.Reason)
		require.Equal(t, reason, res.Errors.Reason, name)
		if days == nil {
			require.Nil(t, res.Errors.RetentionDays, name)
		} else {
			require.NotNil(t, res.Errors.RetentionDays, name)
			require.Equal(t, *days, *res.Errors.RetentionDays, name)
		}
		d, err := e.svc.ProviderDetail(ctx, mpStart, mpEnd, "m-x", usage.GranularityHour, e.a)
		require.NoError(t, err, name)
		require.Equal(t, available, d.Errors.Available, name+" (detail)")
	}
	n := func(v int) *int { return &v }

	// config: cleanup on, 30 days: the 10-day-old window is inside
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: 30})
	check("config only", true, "", n(30))

	// the runtime setting shortens it to 5 days: the window is gone
	setting(`{"data_retention":{"cleanup_enabled":true,"error_log_retention_days":5}}`)
	check("runtime shorter than config", false, usage.ErrorsReasonBeforeRetention, n(5))

	// the runtime setting turns the cleanup off while the config has it on
	setting(`{"data_retention":{"cleanup_enabled":false,"error_log_retention_days":5}}`)
	check("runtime disables cleanup", true, "", nil)

	// the config has the cleanup off, the runtime setting turns it on
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: false, RetentionDays: 30})
	setting(`{"data_retention":{"cleanup_enabled":true,"error_log_retention_days":5}}`)
	check("runtime enables cleanup", false, usage.ErrorsReasonBeforeRetention, n(5))

	// a setting without the days uses upstream's default of 30: inside
	setting(`{"data_retention":{"cleanup_enabled":true}}`)
	check("runtime default days", true, "", n(30))

	// a negative runtime value falls back to the config's days
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: 5})
	setting(`{"data_retention":{"cleanup_enabled":true,"error_log_retention_days":-1}}`)
	check("negative runtime keeps config days", false, usage.ErrorsReasonBeforeRetention, n(5))

	// an unreadable setting falls back to the config
	setting(`not json`)
	check("unreadable setting", false, usage.ErrorsReasonBeforeRetention, n(5))

	// a field of ANOTHER section that does not parse spoils the whole document for
	// upstream's cleanup too, which then runs on the config
	setting(`{"data_retention":{"cleanup_enabled":false},"ignore_count_tokens_errors":"yes"}`)
	check("unrelated corrupt field", false, usage.ErrorsReasonBeforeRetention, n(5))

	// negative days in the config: the error log is never cleaned, any window is available
	_, err := e.db.Exec(`DELETE FROM settings WHERE key = 'ops_advanced_settings'`)
	require.NoError(t, err)
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: -1})
	e.svc.SetNowForTest(func() time.Time { return mpStart.Add(400 * 24 * time.Hour) })
	check("negative config days", true, "", nil)

	// zero days empties the table at every run: never available
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: 0})
	check("zero days", false, usage.ErrorsReasonBeforeRetention, n(0))

	// the error summary follows the same rule
	res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.False(t, res.Errors.Available)
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: -1})
	res, err = e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.True(t, res.Errors.Available)
}

// The provider endpoints read the model's window once: one scan of usage_logs
// (a MATERIALIZED CTE the aggregates share) and one of ops_error_logs.
func TestModelProvidersOnePass(t *testing.T) {
	e := newMPEnv(t)
	count := func(query string, args ...any) map[string]int {
		t.Helper()
		rows, err := e.db.Query("EXPLAIN (COSTS OFF) "+query, args...)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string]int{}
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			for _, table := range []string{"usage_logs", "ops_error_logs"} {
				if strings.Contains(line, " on "+table) {
					out[table]++
				}
			}
		}
		require.NoError(t, rows.Err())
		return out
	}
	const format = "YYYY-MM-DD HH24:00"
	base := []any{mpStart, mpEnd, "m-x"}
	require.Equal(t, 1, count(usage.WindowQueryForTest(format, 0, false), base...)["usage_logs"], "list")
	require.Equal(t, 1, count(usage.WindowQueryForTest(format, 4, true), append(base, e.a)...)["usage_logs"], "detail")
	require.Equal(t, 1, count(usage.OpsQueryForTest(format, 0, true), base...)["ops_error_logs"], "ops, list")
	require.Equal(t, 1, count(usage.OpsQueryForTest(format, 4, false), append(base, e.a)...)["ops_error_logs"], "ops, detail")
}
