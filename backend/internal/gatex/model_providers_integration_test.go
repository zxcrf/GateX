//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// The south-bound provider endpoints and the active-member counts over HTTP:
// platform admin only, parameters, shapes, cache.
func TestModelProvidersOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	var acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('prov-1','openai','apikey') RETURNING id`).Scan(&acct))
	at := time.Now().UTC().Add(-time.Hour)
	insert := func(i int, ttft, dur, out int) {
		_, err := k.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at)
VALUES ($1,$2,$3,$4,'m-http',10,$5,0,0,0,0,0.5,0.5,1,0,0,TRUE,$6,$7,$8)`,
			k.bob.NativeUserID, k.bobKey, acct, fmt.Sprintf("prov-%d", i), out, dur, ttft, at)
		require.NoError(t, err)
	}
	insert(1, 100, 1100, 20)
	insert(2, 300, 3300, 30)
	_, err := k.db.Exec(`INSERT INTO ops_error_logs (created_at, model, requested_model, status_code, error_phase, error_type, error_owner, is_business_limited, account_id, upstream_errors)
VALUES ($1,'m-http','m-http',200,'upstream','upstream_error','provider',false,$2,$3::jsonb)`, at, acct, fmt.Sprintf(`[{"account_id":%d,"kind":"failover","upstream_status_code":502}]`, acct))
	require.NoError(t, err)

	win := fmt.Sprintf("start_time=%s&end_time=%s", at.Add(-24*time.Hour).Format(time.RFC3339), at.Add(24*time.Hour).Format(time.RFC3339))
	list := "/admin/dashboard/model-providers?" + win + "&model=m-http"
	detail := fmt.Sprintf("/admin/dashboard/model-providers/%d?%s&model=m-http", acct, win)
	active := "/admin/dashboard/active-members"

	for _, p := range []string{list, detail, active} {
		require.Equal(t, 200, k.call("GET", p, k.adm, nil).Status, p)
		for name, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
			require.Equal(t, 403, k.call("GET", p, s, nil).Status, name+" "+p)
		}
		require.Equal(t, 401, k.call("GET", p, nil, nil).Status, p)
	}

	// Shape and numbers of the list.
	r := k.call("GET", list+"&granularity=hour", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var out map[string]any
	require.NoError(t, json.Unmarshal(r.Data, &out))
	require.Equal(t, []string{"buckets", "end", "errors", "granularity", "model", "model_availability", "providers", "start", "total_tokens"}, jsonKeys(out))
	require.Equal(t, []string{"available", "dropped_attempts", "reason", "retention_days"}, jsonKeys(out["errors"].(map[string]any)))
	require.Equal(t, []string{"final_failed", "rate", "recovered", "requests"}, jsonKeys(out["model_availability"].(map[string]any)))
	provs := out["providers"].([]any)
	require.Len(t, provs, 1)
	p := provs[0].(map[string]any)
	require.Equal(t, []string{"account_cost", "account_id", "actual_cost", "bar", "cache_creation_tokens", "cache_hit_rate", "cache_read_tokens", "cost", "deleted", "duration",
		"failed_attempts", "incomplete", "input_tokens", "isl", "name", "osl", "other_upstream_models", "output_rate", "output_tokens", "platform", "prompt_tokens", "requests",
		"stream_requests", "success_rate", "token_share", "total_tokens", "tpot", "ttft", "ttft_censored", "upstream_model", "upstream_model_requests", "usage_requests"}, jsonKeys(p))
	require.Equal(t, []string{"avg", "p50", "p75", "p90", "p95", "p99", "samples"}, jsonKeys(p["ttft"].(map[string]any)))
	require.EqualValues(t, 2, p["requests"])
	require.EqualValues(t, 1, p["failed_attempts"])
	require.InDelta(t, 2.0/3, p["success_rate"], 1e-9)
	require.InDelta(t, 200, p["ttft"].(map[string]any)["avg"], 1e-9)
	require.Equal(t, "prov-1", p["name"])
	require.Equal(t, []string{"errors", "requests", "start", "ttft_ms", "ttft_samples"}, jsonKeys(p["bar"].([]any)[0].(map[string]any)))
	require.Len(t, p["bar"], len(out["buckets"].([]any)))
	// a recovered failover is not a failed request: 2 served, 0 failed, 1 recovered
	av := out["model_availability"].(map[string]any)
	require.EqualValues(t, []any{float64(2), float64(0), float64(1), float64(1)}, []any{av["requests"], av["final_failed"], av["recovered"], av["rate"]})

	// The drawer.
	var d map[string]any
	k.call("GET", detail, k.adm, nil).into(t, &d)
	require.Equal(t, []string{"buckets", "end", "errors", "granularity", "mapping_chains", "model", "provider", "start", "trend"}, jsonKeys(d))
	require.Equal(t, []string{"duration_avg", "errors", "output_rate_p50", "output_rate_p90", "requests", "start", "ttft_p50", "ttft_p90"}, jsonKeys(d["trend"].([]any)[0].(map[string]any)))

	// bar_cells: a day by the minute in at most that many cells per row (the grid stays whole), every request kept.
	mid := at.Truncate(time.Minute)
	day := fmt.Sprintf("start_time=%s&end_time=%s", mid.Add(-12*time.Hour).Format(time.RFC3339), mid.Add(12*time.Hour).Format(time.RFC3339))
	var m map[string]any
	k.call("GET", "/admin/dashboard/model-providers?"+day+"&model=m-http&granularity=minute&bar_cells=360", k.adm, nil).into(t, &m)
	require.Len(t, m["buckets"], 1440)
	bar := m["providers"].([]any)[0].(map[string]any)["bar"].([]any)
	require.Len(t, bar, 360)
	var served float64
	for _, cell := range bar {
		served += cell.(map[string]any)["requests"].(float64)
	}
	require.EqualValues(t, 2, served)
	first := bar[0].(map[string]any)
	require.Equal(t, m["buckets"].([]any)[0], first["start"])
	require.Equal(t, m["buckets"].([]any)[3], first["end"])
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/model-providers?"+day+"&model=m-http&granularity=minute&bar_cells=180", k.adm, nil).Header.Get("X-Dashboard-Cache"), "the cells are part of the key")
	bad := k.call("GET", list+"&bar_cells=abc", k.adm, nil)
	require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{bad.Status, bad.Reason}, bad.raw)

	// Cache: the same request is a hit; a new parameter is not.
	require.Equal(t, "hit", k.call("GET", list+"&granularity=hour", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", list, k.adm, nil).Header.Get("X-Dashboard-Cache"), "day is the default granularity")
	require.Equal(t, "miss", k.call("GET", list+"&granularity=hour&timezone=Europe/Berlin", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/model-providers?"+win+"&model=m-other&granularity=hour", k.adm, nil).Header.Get("X-Dashboard-Cache"))

	// The drawer's cache key includes the account: another account is a miss of its own.
	var acct2 int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('prov-2','openai','apikey') RETURNING id`).Scan(&acct2))
	detail2 := fmt.Sprintf("/admin/dashboard/model-providers/%d?%s&model=m-http", acct2, win)
	require.Equal(t, "hit", k.call("GET", detail, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "miss", k.call("GET", detail2, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", detail2, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	var d2 map[string]any
	k.call("GET", detail2, k.adm, nil).into(t, &d2)
	require.EqualValues(t, acct2, d2["provider"].(map[string]any)["account_id"])
	require.EqualValues(t, 0, d2["provider"].(map[string]any)["requests"])

	// Active members: the unit of upstream's active_users.
	var am map[string]any
	k.call("GET", active, k.adm, nil).into(t, &am)
	require.Equal(t, []string{"month_active", "month_start", "timezone", "today", "today_active", "yesterday_active"}, jsonKeys(am))
	require.GreaterOrEqual(t, am["month_active"], float64(1))

	// Bad input.
	for name, path := range map[string]string{
		"no model":           "/admin/dashboard/model-providers?" + win,
		"blank model":        "/admin/dashboard/model-providers?" + win + "&model=%20",
		"granularity":        list + "&granularity=week",
		"no range":           "/admin/dashboard/model-providers?model=m-http",
		"timezone":           list + "&timezone=Mars/Base",
		"detail no model":    fmt.Sprintf("/admin/dashboard/model-providers/%d?%s", acct, win),
		"detail account id":  "/admin/dashboard/model-providers/abc?" + win + "&model=m-http",
		"detail zero id":     "/admin/dashboard/model-providers/0?" + win + "&model=m-http",
		"detail granularity": detail + "&granularity=year",
	} {
		got := k.call("GET", path, k.adm, nil)
		require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, "%s: %s", name, got.raw)
	}
	big := k.call("GET", "/admin/dashboard/model-providers?start_time=2025-03-01&end_time=2025-03-20&model=m-http&granularity=hour", k.adm, nil)
	require.Equal(t, []any{400, "GATEX_HOURLY_RANGE_TOO_LARGE"}, []any{big.Status, big.Reason}, big.raw)
	// The provider endpoints take at most 31 days, with their own reason.
	for _, p := range []string{
		"/admin/dashboard/model-providers?start_time=2025-03-01&end_time=2025-04-05&model=m-http",
		fmt.Sprintf("/admin/dashboard/model-providers/%d?start_time=2025-03-01&end_time=2025-04-05&model=m-http", acct),
	} {
		got := k.call("GET", p, k.adm, nil)
		require.Equal(t, []any{400, "GATEX_PROVIDERS_RANGE_TOO_LARGE"}, []any{got.Status, got.Reason}, got.raw)
	}
	require.Equal(t, 200, k.call("GET", "/admin/dashboard/model-providers?start_time=2025-03-01&end_time=2025-04-01&model=m-http", k.adm, nil).Status, "31 days is allowed")
	require.Equal(t, 404, k.call("GET", "/admin/dashboard/model-providers/"+strconv.Itoa(999999)+"?"+win+"&model=m-http", k.adm, nil).Status)
	empty := k.call("GET", "/admin/dashboard/model-providers?"+win+"&model=nothing", k.adm, nil)
	require.Equal(t, 200, empty.Status)
	require.Contains(t, empty.raw, `"providers":[]`)
}

// The error-summary endpoint over HTTP: platform admin only, parameters, shape, cache.
func TestErrorSummaryOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	at := time.Now().UTC().Add(-time.Hour)
	for i, code := range []int{500, 500, 429} {
		_, err := k.db.Exec(`INSERT INTO ops_error_logs (created_at, status_code, upstream_status_code, error_phase, error_type, error_owner, is_business_limited, group_id, platform, model)
VALUES ($1,$2,$2,'upstream','upstream_error','provider',false,$3,'openai','m-http')`, at.Add(time.Duration(i)*time.Second), code, 5)
		require.NoError(t, err)
	}
	win := fmt.Sprintf("start_time=%s&end_time=%s", at.Add(-24*time.Hour).Format(time.RFC3339), at.Add(24*time.Hour).Format(time.RFC3339))
	path := "/admin/dashboard/error-summary?" + win

	require.Equal(t, 200, k.call("GET", path, k.adm, nil).Status)
	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
		require.Equal(t, 403, k.call("GET", path, s, nil).Status, name)
	}
	require.Equal(t, 401, k.call("GET", path, nil, nil).Status)

	var out map[string]any
	r := k.call("GET", path+"&granularity=hour", k.adm, nil)
	require.NoError(t, json.Unmarshal(r.Data, &out), r.raw)
	require.Equal(t, []string{"classes", "end", "errors", "granularity", "reasons", "recovered", "sla", "start", "total", "trend"}, jsonKeys(out))
	require.Equal(t, []string{"available", "dropped_attempts", "reason", "retention_days"}, jsonKeys(out["errors"].(map[string]any)))
	classKeys := []string{"business_limited", "client", "platform", "stream_blocked", "stream_failed", "upstream", "upstream_429", "upstream_529"}
	require.Equal(t, classKeys, jsonKeys(out["classes"].(map[string]any)))
	require.Equal(t, []string{"total", "upstream", "upstream_429", "upstream_529"}, jsonKeys(out["recovered"].(map[string]any)))
	require.Equal(t, "hour", out["granularity"])
	require.EqualValues(t, 3, out["total"])
	require.EqualValues(t, 3, out["sla"])
	require.EqualValues(t, 2, out["classes"].(map[string]any)["upstream"])
	require.EqualValues(t, 1, out["classes"].(map[string]any)["upstream_429"])
	reasons := out["reasons"].([]any)
	require.Len(t, reasons, 2)
	first := reasons[0].(map[string]any)
	require.Equal(t, []string{"classes", "codes", "count", "key", "sla"}, jsonKeys(first))
	require.Equal(t, "upstream_server_error", first["key"])
	require.Equal(t, []any{float64(500)}, first["codes"])
	trend := out["trend"].([]any)
	require.GreaterOrEqual(t, len(trend), 48, "every hour of the two days")
	require.Equal(t, []string{"classes", "recovered", "start", "total"}, jsonKeys(trend[0].(map[string]any)))
	require.Regexp(t, `^\d{4}-\d{2}-\d{2} \d{2}:00$`, trend[0].(map[string]any)["start"])
	var sum float64
	for _, b := range trend {
		sum += b.(map[string]any)["total"].(float64)
	}
	require.EqualValues(t, 3, sum)

	// By day (the default).
	var days map[string]any
	k.call("GET", path, k.adm, nil).into(t, &days)
	require.Equal(t, "day", days["granularity"])
	require.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, days["trend"].([]any)[0].(map[string]any)["start"])

	// Filters, and a cache keyed by them.
	var f map[string]any
	k.call("GET", path+"&group_id=5&platform=openai&model=m-http", k.adm, nil).into(t, &f)
	require.EqualValues(t, 3, f["total"])
	k.call("GET", path+"&group_id=6", k.adm, nil).into(t, &f)
	require.EqualValues(t, 0, f["total"])
	k.call("GET", path+"&model=m-other", k.adm, nil).into(t, &f)
	require.EqualValues(t, 0, f["total"])
	require.Equal(t, "hit", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", path+"&granularity=day", k.adm, nil).Header.Get("X-Dashboard-Cache"), "day is the default granularity")
	require.Equal(t, "miss", k.call("GET", path+"&platform=anthropic", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "miss", k.call("GET", path+"&model=m-third", k.adm, nil).Header.Get("X-Dashboard-Cache"))

	for name, p := range map[string]string{
		"no range":    "/admin/dashboard/error-summary",
		"timezone":    path + "&timezone=Mars/Base",
		"group id":    path + "&group_id=abc",
		"granularity": path + "&granularity=week",
		"too large":   "/admin/dashboard/error-summary?start_time=2024-01-01&end_time=2025-03-20",
	} {
		got := k.call("GET", p, k.adm, nil)
		require.Equal(t, 400, got.Status, "%s: %s", name, got.raw)
	}
	big := k.call("GET", "/admin/dashboard/error-summary?start_time=2025-03-01&end_time=2025-03-20&granularity=hour", k.adm, nil)
	require.Equal(t, []any{400, "GATEX_HOURLY_RANGE_TOO_LARGE"}, []any{big.Status, big.Reason}, big.raw)
	big = k.call("GET", path+"&granularity=minute", k.adm, nil)
	require.Equal(t, []any{400, "GATEX_MINUTE_RANGE_TOO_LARGE"}, []any{big.Status, big.Reason}, big.raw)

	// By the minute, over at most 24 hours.
	var mins map[string]any
	mid := at.Truncate(time.Minute)
	day := fmt.Sprintf("start_time=%s&end_time=%s", mid.Add(-12*time.Hour).Format(time.RFC3339), mid.Add(12*time.Hour).Format(time.RFC3339))
	k.call("GET", "/admin/dashboard/error-summary?"+day+"&granularity=minute", k.adm, nil).into(t, &mins)
	require.Equal(t, "minute", mins["granularity"])
	require.EqualValues(t, 3, mins["total"])
	require.Len(t, mins["trend"].([]any), 1440)
	require.Regexp(t, `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`, mins["trend"].([]any)[0].(map[string]any)["start"])

	// Error logging switched off: unavailable, null counts, no lists.
	_, err := k.db.Exec(`INSERT INTO settings (key, value) VALUES ('ops_monitoring_enabled', 'false') ON CONFLICT (key) DO UPDATE SET value = 'false'`)
	require.NoError(t, err)
	k.call("GET", path+"&platform=off", k.adm, nil).into(t, &out)
	require.Equal(t, false, out["errors"].(map[string]any)["available"])
	require.Equal(t, "ops_disabled", out["errors"].(map[string]any)["reason"])
	for _, key := range []string{"total", "sla", "classes", "recovered"} {
		require.Nil(t, out[key], key)
	}
	require.Equal(t, []any{}, out["reasons"])
	require.Equal(t, []any{}, out["trend"])
}
