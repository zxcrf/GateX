//go:build integration

package gatex_test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestPlatformDashboardOverHTTP: the three /admin/dashboard reads answer the
// platform admin and nobody else, and refuse bad input with 400.
func TestPlatformDashboardOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	at := time.Date(2025, 3, 10, 6, 10, 0, 0, time.UTC)
	var acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('dash','anthropic','oauth') RETURNING id`).Scan(&acct))
	seq := 0
	put := func(native, key int64, out, dur, ttft int, cost float64) {
		seq++
		_, err := k.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at)
VALUES ($1,$2,$3,$4,'m-a',10,$5,0,0,0,0,$8,$8,1,0,0,TRUE,$6,$7,$9)`,
			native, key, acct, fmt.Sprintf("dash-http-%d", seq), out, dur, ttft, cost, at)
		require.NoError(t, err)
	}
	put(k.bob.NativeUserID, k.bobKey, 20, 1100, 100, 1)
	put(k.bob.NativeUserID, k.bobKey, 50, 2200, 200, 1)
	put(k.erin.NativeUserID, k.erinKey, 30, 3300, 300, 5)

	rng := "start_time=2025-03-10T00:00:00Z&end_time=2025-03-11T00:00:00Z"
	paths := []string{
		"/admin/dashboard/latency-summary?" + rng,
		"/admin/dashboard/latency-trend?" + rng + "&granularity=hour",
		"/admin/dashboard/ranking?" + rng + "&sort_by=requests&usage=active",
		"/admin/dashboard/models?" + rng,
		"/admin/dashboard/usage-trend?" + rng + "&granularity=minute",
		"/admin/dashboard/ranking?" + rng + "&dim=key",
		"/admin/dashboard/users/" + strconv.FormatInt(k.bob.NativeUserID, 10) + "/performance?" + rng,
		"/admin/dashboard/tasks?" + rng,
		"/admin/dashboard/tasks/breakdown?" + rng + "&tag=software:debugging&by=team&level=1",
		"/admin/dashboard/tasks/apps?" + rng,
		"/admin/task-tag",
	}
	for _, p := range paths {
		require.Equal(t, 200, k.call("GET", p, k.adm, nil).Status, p)
		for name, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
			require.Equal(t, 403, k.call("GET", p, s, nil).Status, name+" "+p)
		}
		require.Equal(t, 401, k.call("GET", p, nil, nil).Status, p)
	}

	// The task split: nothing labelled yet, every row unlabelled.
	var tasks map[string]any
	k.call("GET", "/admin/dashboard/tasks?"+rng, k.adm, nil).into(t, &tasks)
	require.Equal(t, []string{"labelled", "macros", "since_tagging", "tagging_since", "tags", "total", "unknown", "unlabelled"}, jsonKeys(tasks))
	require.Nil(t, tasks["tagging_since"], "nothing labelled: tagging has not started")
	// By application: nothing labelled, no application.
	var apps map[string]any
	k.call("GET", "/admin/dashboard/tasks/apps?"+rng, k.adm, nil).into(t, &apps)
	require.Equal(t, []string{"apps", "min_samples", "other_apps", "other_samples", "others", "samples", "total"}, jsonKeys(apps))
	require.Empty(t, apps["apps"])
	require.EqualValues(t, 3, tasks["unlabelled"].(map[string]any)["requests"])
	// A task's breakdown: no calls carry the label yet.
	var split map[string]any
	k.call("GET", "/admin/dashboard/tasks/breakdown?"+rng+"&tag=software:debugging&by=user", k.adm, nil).into(t, &split)
	require.Equal(t, []string{"by", "groups", "level", "other_groups", "others", "tag", "total"}, jsonKeys(split))
	require.Equal(t, "user", split["by"])
	require.Empty(t, split["groups"])
	for _, q := range []string{"", "&tag=software", "&tag=Software:x", "&tag=software:debugging&by=key", "&tag=software:debugging&by=team&level=9", "&tag=software:debugging&by=team&level=x"} {
		require.Equal(t, 400, k.call("GET", "/admin/dashboard/tasks/breakdown?"+rng+q, k.adm, nil).Status, q)
	}

	var sum map[string]any
	obj := func(key string) map[string]any { return sum[key].(map[string]any) }
	r := k.call("GET", paths[0], k.adm, nil)
	r.into(t, &sum)
	require.Equal(t, []string{"duration", "incomplete", "requests", "stream_requests", "tokens_per_second", "tpot", "ttft", "ttft_censored"}, jsonKeys(sum))
	require.EqualValues(t, 3, obj("ttft")["sample_count"])
	require.InDelta(t, 200, obj("ttft")["avg_ms"], 1e-9)
	require.EqualValues(t, []any{3.0, 3.0, 0.0, 0.0}, []any{sum["requests"], sum["stream_requests"], sum["ttft_censored"], sum["incomplete"]})
	require.Equal(t, []string{"avg_ms", "p50_ms", "p90_ms", "p95_ms", "p99_ms", "sample_count"}, jsonKeys(obj("ttft")))
	require.Equal(t, []string{"avg", "p50", "p90", "p95", "p99", "sample_count"}, jsonKeys(obj("tokens_per_second")))
	// A filter reaches the query: only erin's key.
	r = k.call("GET", paths[0]+"&api_key_id="+strconv.FormatInt(k.erinKey, 10), k.adm, nil)
	r.into(t, &sum)
	require.EqualValues(t, 1, obj("ttft")["sample_count"])
	require.InDelta(t, 300, obj("ttft")["avg_ms"], 1e-9)

	var tr struct {
		Granularity string           `json:"granularity"`
		Buckets     []map[string]any `json:"buckets"`
	}
	k.call("GET", paths[1], k.adm, nil).into(t, &tr)
	require.Equal(t, "hour", tr.Granularity)
	require.Len(t, tr.Buckets, 1)
	require.Equal(t, []string{"average_duration_ms", "average_ttft_ms", "date", "prefill_input_avg", "ttft_p50_ms", "ttft_p90_ms", "ttft_sample_count"}, jsonKeys(tr.Buckets[0]))
	require.EqualValues(t, 3, tr.Buckets[0]["ttft_sample_count"])
	// By the minute: one bucket, 06:10 in the database session zone, keyed as the latency trend is.
	k.call("GET", "/admin/dashboard/latency-trend?"+rng+"&granularity=minute", k.adm, nil).into(t, &tr)
	require.Equal(t, "minute", tr.Granularity)
	require.Len(t, tr.Buckets, 1)
	minuteKey := tr.Buckets[0]["date"]
	var zone string
	require.NoError(t, k.db.QueryRow(`SHOW TimeZone`).Scan(&zone))
	sessionLoc, err := time.LoadLocation(zone)
	require.NoError(t, err)
	require.Equal(t, at.In(sessionLoc).Format("2006-01-02 15:04"), minuteKey)

	// The usage trend: upstream's points, field for field, by the same key.
	var ut struct {
		Granularity string           `json:"granularity"`
		Trend       []map[string]any `json:"trend"`
	}
	k.call("GET", paths[4], k.adm, nil).into(t, &ut)
	require.Equal(t, "minute", ut.Granularity)
	require.Len(t, ut.Trend, 1)
	require.Equal(t, []string{"actual_cost", "cache_creation_tokens", "cache_read_tokens", "cost", "date", "input_tokens", "output_tokens", "requests", "total_tokens"}, jsonKeys(ut.Trend[0]))
	require.Equal(t, []any{minuteKey, 3.0, 30.0, 100.0, 130.0, 7.0}, []any{ut.Trend[0]["date"], ut.Trend[0]["requests"], ut.Trend[0]["input_tokens"], ut.Trend[0]["output_tokens"], ut.Trend[0]["total_tokens"], ut.Trend[0]["cost"]})
	k.call("GET", paths[4]+"&api_key_id="+strconv.FormatInt(k.erinKey, 10), k.adm, nil).into(t, &ut)
	require.EqualValues(t, 1, ut.Trend[0]["requests"], "the filter reaches the query")

	type rankPage struct {
		Total int64            `json:"total"`
		Items []map[string]any `json:"items"`
	}
	var rk rankPage
	k.call("GET", paths[2], k.adm, nil).into(t, &rk)
	require.Len(t, rk.Items, 2)
	require.EqualValues(t, 2, rk.Total)
	require.EqualValues(t, k.bob.NativeUserID, rk.Items[0]["native_user_id"], "by requests: bob has two")
	// The field names the page reads (gatex-web/src/api/usageRanking.ts).
	require.Equal(t, []string{"cache_creation_tokens", "cache_hit_rate", "cache_read_tokens", "cost", "display_name", "email",
		"gatex_user_id", "input_tokens", "isl", "known", "last_used_at", "latency", "member_id", "member_purged", "member_status",
		"native_user_id", "osl", "output_tokens", "prefill_isl", "rank", "requests", "team_code", "team_deleted", "team_id", "team_name",
		"total_tokens", "usage_requests"}, jsonKeys(rk.Items[0]))
	require.Equal(t, []string{"incomplete", "stream_requests", "tpot_p50_ms", "tpot_p75_ms", "tpot_p90_ms", "tpot_p95_ms", "tpot_p99_ms", "tpot_samples",
		"ttft_censored", "ttft_p50_ms", "ttft_p75_ms", "ttft_p90_ms", "ttft_p95_ms", "ttft_p99_ms", "ttft_samples"}, jsonKeys(rk.Items[0]["latency"].(map[string]any)))
	var whole map[string]any
	k.call("GET", paths[2], k.adm, nil).into(t, &whole)
	require.Equal(t, []string{"active", "all", "dim", "items", "page", "page_size", "sort_by", "sort_order", "total", "totals", "unlisted"}, jsonKeys(whole))
	totalKeys := []string{"cache_creation_tokens", "cache_read_tokens", "cost", "input_tokens", "output_tokens", "requests", "total_tokens"}
	require.Equal(t, totalKeys, jsonKeys(whole["totals"].(map[string]any)))
	require.Equal(t, totalKeys, jsonKeys(whole["unlisted"].(map[string]any)))
	// A page further on: the same order, the total unchanged.
	var page rankPage
	k.call("GET", paths[2]+"&page=2&page_size=1", k.adm, nil).into(t, &page)
	require.Len(t, page.Items, 1)
	require.EqualValues(t, 2, page.Total)
	require.Equal(t, rk.Items[1]["native_user_id"], page.Items[0]["native_user_id"])
	// One user's experience: the provider distribution's figures over bob's two requests.
	var up map[string]any
	k.call("GET", paths[6], k.adm, nil).into(t, &up)
	require.Equal(t, []string{"availability", "end", "errors", "overall", "routes", "start", "user_id"}, jsonKeys(up))
	require.EqualValues(t, k.bob.NativeUserID, up["user_id"])
	routes := up["routes"].([]any)
	require.Len(t, routes, 1)
	route := routes[0].(map[string]any)
	require.Equal(t, []any{"m-a", "dash", 2.0}, []any{route["model"], route["name"], route["requests"]})
	// The field names the page reads (gatex-web/src/api/dashboardAdmin.ts).
	perfKeys := []string{"actual_cost", "cache_creation_tokens", "cache_hit_rate", "cache_read_tokens", "duration", "incomplete",
		"input_tokens", "isl", "isl_dist", "osl", "osl_dist", "output_rate", "output_tokens", "prefill_isl", "prefill_isl_dist",
		"prefill_tokens", "prompt_tokens", "requests", "stream_requests", "total_tokens", "tpot", "ttft", "ttft_censored", "usage_requests"}
	require.Equal(t, perfKeys, jsonKeys(up["overall"].(map[string]any)))
	require.Equal(t, []string{"account_id", "actual_cost", "cache_creation_tokens", "cache_hit_rate", "cache_read_tokens", "deleted", "duration",
		"failed_attempts", "incomplete", "input_tokens", "isl", "isl_dist", "model", "name", "osl", "osl_dist", "other_upstream_models", "output_rate",
		"output_tokens", "platform", "prefill_isl", "prefill_isl_dist", "prefill_tokens", "prompt_tokens", "requests", "stream_requests", "success_rate",
		"total_tokens", "tpot", "ttft", "ttft_censored", "upstream_model", "usage_requests"}, jsonKeys(route))
	require.Equal(t, []string{"avg", "p50", "p75", "p90", "p95", "p99", "samples"}, jsonKeys(route["ttft"].(map[string]any)))
	require.Equal(t, []string{"final_failed", "rate", "recovered", "requests"}, jsonKeys(up["availability"].(map[string]any)))
	require.EqualValues(t, 2, route["ttft"].(map[string]any)["samples"])
	// The key filter reaches the query: erin's key has none of bob's requests.
	k.call("GET", paths[6]+"&api_key_id="+strconv.FormatInt(k.erinKey, 10), k.adm, nil).into(t, &up)
	require.Empty(t, up["routes"])
	// 31 days at most, like the provider distribution; a user id must be one.
	long := k.call("GET", "/admin/dashboard/users/"+strconv.FormatInt(k.bob.NativeUserID, 10)+"/performance?start_time=2025-01-01T00:00:00Z&end_time=2025-03-11T00:00:00Z", k.adm, nil)
	require.Equal(t, 400, long.Status)
	require.Equal(t, "GATEX_PROVIDERS_RANGE_TOO_LARGE", long.Reason)
	for _, id := range []string{"0", "-1", "abc"} {
		require.Equal(t, 400, k.call("GET", "/admin/dashboard/users/"+id+"/performance?"+rng, k.adm, nil).Status, id)
	}

	// The older users-ranking is gone; /dashboard/ranking replaced it.
	require.Equal(t, 404, k.call("GET", "/admin/dashboard/users-ranking?"+rng, k.adm, nil).Status)
	var md struct {
		Models    []map[string]any `json:"models"`
		StartDate string           `json:"start_date"`
		EndDate   string           `json:"end_date"`
	}
	k.call("GET", paths[3], k.adm, nil).into(t, &md)
	require.Len(t, md.Models, 1)
	require.Equal(t, []string{"account_cost", "actual_cost", "cache_creation_tokens", "cache_read_tokens", "cost", "input_tokens", "model", "output_tokens", "requests", "total_tokens"}, jsonKeys(md.Models[0]))
	require.Equal(t, []any{"m-a", float64(3), float64(30), float64(100), float64(130)},
		[]any{md.Models[0]["model"], md.Models[0]["requests"], md.Models[0]["input_tokens"], md.Models[0]["output_tokens"], md.Models[0]["total_tokens"]})
	require.Equal(t, []any{"2025-03-10", "2025-03-10"}, []any{md.StartDate, md.EndDate})
	k.call("GET", paths[3]+"&api_key_id="+strconv.FormatInt(k.erinKey, 10), k.adm, nil).into(t, &md)
	require.Len(t, md.Models, 1, "the filter reaches the query")
	require.EqualValues(t, 1, md.Models[0]["requests"])

	// The ranking: every member row, zero usage included; the dashboard's model filter.
	var rank struct {
		Total, Active int64
		Items         []map[string]any
		Totals        map[string]any
	}
	rr := k.call("GET", "/admin/dashboard/ranking?"+rng+"&sort_by=cost", k.adm, nil)
	require.Equal(t, 200, rr.Status, rr.raw)
	rr.into(t, &rank)
	require.Greater(t, rank.Total, int64(2), "members without usage are rows too")
	require.EqualValues(t, 2, rank.Active)
	require.EqualValues(t, k.erin.NativeUserID, rank.Items[0]["native_user_id"])
	require.Equal(t, true, rank.Items[0]["known"])
	require.EqualValues(t, 3, rank.Totals["requests"])
	rr = k.call("GET", "/admin/dashboard/ranking?"+rng+"&model=m-b&usage=active", k.adm, nil)
	rr.into(t, &rank)
	require.Zero(t, rank.Total)
	keyRank := k.call("GET", "/admin/dashboard/ranking?"+rng+"&dim=key&usage=active", k.adm, nil)
	require.Equal(t, 200, keyRank.Status, keyRank.raw)
	keyRank.into(t, &rank)
	require.EqualValues(t, 2, rank.Total)
	// A key row adds the key fields (the empty ones are left out).
	require.Subset(t, jsonKeys(rank.Items[0]), []string{"key_id", "key_name", "masked_key", "key_status", "key_created_at", "native_user_id", "known"})
	// Only masked keys: no key value of the listed rows is in the body.
	for _, id := range []int64{k.bobKey, k.erinKey} {
		var value string
		require.NoError(t, k.db.QueryRow(`SELECT key FROM api_keys WHERE id = $1`, id).Scan(&value))
		require.NotContains(t, keyRank.raw, value)
	}
	noForbidden(t, keyRank.raw, "the platform key ranking")
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7&q=bob", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	// The key is built after normalizing: the defaults and the old sort names
	// share an entry, and the values cannot run into each other.
	require.Equal(t, "hit", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7&dim=user&sort_by=tokens&sort_order=DESC", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7&q=bob+x", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, 400, k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=7&dim=user+x&q=bob", k.adm, nil).Status)
	// The CSV export's one page (bigger than the cards show) bypasses the
	// cache, twice alike; a size above the cap is read at the cap, and said.
	// The boundary: the cards' largest page (100) is cached, 101 is not.
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=100", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=100", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	for range 2 {
		require.Empty(t, k.call("GET", "/admin/dashboard/ranking?"+rng+"&page_size=101", k.adm, nil).Header.Get("X-Dashboard-Cache"))
	}
	for range 2 {
		ex := k.call("GET", "/admin/dashboard/ranking?"+rng+"&sort_by=cost&page_size=9999", k.adm, nil)
		require.Equal(t, 200, ex.Status, ex.raw)
		require.Empty(t, ex.Header.Get("X-Dashboard-Cache"))
		var all struct {
			Total    int64 `json:"total"`
			PageSize int   `json:"page_size"`
			Items    []map[string]any
		}
		ex.into(t, &all)
		require.Equal(t, usage.MaxRankPageSize, all.PageSize)
		require.Len(t, all.Items, int(all.Total))
		require.EqualValues(t, k.erin.NativeUserID, all.Items[0]["native_user_id"])
	}

	bad := []string{
		"/admin/dashboard/latency-summary",
		"/admin/dashboard/latency-summary?start_time=2025-03-10T00:00:00Z",
		"/admin/dashboard/latency-summary?start_time=yesterday&end_time=2025-03-11",
		"/admin/dashboard/latency-summary?" + rng + "&timezone=Mars/Base",
		"/admin/dashboard/latency-summary?" + rng + "&user_id=x",
		"/admin/dashboard/latency-summary?" + rng + "&group_id=0x1",
		"/admin/dashboard/latency-trend?" + rng + "&granularity=week",
		"/admin/dashboard/latency-trend?" + rng + "&granularity=second",
		"/admin/dashboard/usage-trend?" + rng + "&granularity=week",
		"/admin/dashboard/ranking",
		"/admin/dashboard/ranking?" + rng + "&sort_by=price",
		"/admin/dashboard/ranking?" + rng + "&dim=team",
		"/admin/dashboard/ranking?" + rng + "&page=0",
		"/admin/dashboard/ranking?" + rng + "&q=%00",
		"/admin/dashboard/ranking?" + rng + "&group_id=x",
	}
	for _, p := range bad {
		got := k.call("GET", p, k.adm, nil)
		require.Equal(t, 400, got.Status, "%s: %s", p, got.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, got.Reason, p)
	}
	for p, reason := range map[string]string{
		"/admin/dashboard/latency-summary?start_time=2025-03-11&end_time=2025-03-10":                              "GATEX_INVALID_RANGE",
		"/admin/dashboard/latency-trend?start_time=2025-01-01&end_time=2025-12-31":                                "GATEX_RANGE_TOO_LARGE",
		"/admin/dashboard/ranking?start_time=2025-01-01&end_time=2025-12-31":                                      "GATEX_RANGE_TOO_LARGE",
		"/admin/dashboard/ranking?start_time=2025-03-10&end_time=2025-03-10+00:00":                                "GATEX_INVALID_RANGE",
		"/admin/dashboard/latency-trend?start_time=2025-03-01&end_time=2025-03-09&granularity=hour":               "GATEX_HOURLY_RANGE_TOO_LARGE",
		"/admin/dashboard/latency-trend?start_time=2025-03-10T00:00&end_time=2025-03-11T00:01&granularity=minute": "GATEX_MINUTE_RANGE_TOO_LARGE",
		"/admin/dashboard/usage-trend?start_time=2025-03-10T00:00&end_time=2025-03-11T00:01&granularity=minute":   "GATEX_MINUTE_RANGE_TOO_LARGE",
		"/admin/dashboard/usage-trend?start_time=2025-03-01&end_time=2025-03-09&granularity=hour":                 "GATEX_HOURLY_RANGE_TOO_LARGE",
	} {
		got := k.call("GET", p, k.adm, nil)
		require.Equal(t, []any{400, reason}, []any{got.Status, got.Reason}, "%s: %s", p, got.raw)
	}
	// Wall-clock minutes in the request's zone: 08:00 +08:00 is 00:00 UTC.
	zoned := k.call("GET", "/admin/dashboard/latency-summary?start_time=2025-03-10+08:00&end_time=2025-03-11+08:00&timezone=Asia/Shanghai", k.adm, nil)
	require.Equal(t, 200, zoned.Status, zoned.raw)
	zoned.into(t, &sum)
	require.EqualValues(t, 3, obj("ttft")["sample_count"], "06:10 UTC is inside 08:00-08:00 Shanghai")
	zoned = k.call("GET", "/admin/dashboard/latency-summary?start_time=2025-03-10T06:11&end_time=2025-03-11T06:11&timezone=UTC", k.adm, nil)
	zoned.into(t, &sum)
	require.EqualValues(t, 0, obj("ttft")["sample_count"], "one minute after the rows")

	// The answer is cached per full parameter set: with the rows gone, the same
	// request is answered from the cache (no query), any changed parameter is not.
	first := k.call("GET", paths[0], k.adm, nil)
	require.Equal(t, "hit", first.Header.Get("X-Dashboard-Cache"), "paths[0] was asked before")
	_, err = k.db.Exec(`DELETE FROM usage_logs`)
	require.NoError(t, err)
	again := k.call("GET", paths[0], k.adm, nil)
	require.Equal(t, "hit", again.Header.Get("X-Dashboard-Cache"))
	require.JSONEq(t, string(first.Data), string(again.Data))
	changed := k.call("GET", paths[0]+"&user_id="+strconv.FormatInt(k.bob.NativeUserID, 10), k.adm, nil)
	require.Equal(t, "miss", changed.Header.Get("X-Dashboard-Cache"))
	changed.into(t, &sum)
	require.EqualValues(t, 0, obj("ttft")["sample_count"], "a new parameter set queries the database")
	tz := k.call("GET", paths[0]+"&timezone=Europe/Berlin", k.adm, nil)
	require.Equal(t, "miss", tz.Header.Get("X-Dashboard-Cache"), "timezone is part of the key")
	// The new parameters are part of the key (the rows are gone: a miss is empty).
	require.Equal(t, "hit", k.call("GET", paths[3], k.adm, nil).Header.Get("X-Dashboard-Cache"))
	for _, p := range []string{
		paths[3] + "&api_key_id=" + strconv.FormatInt(k.bobKey, 10),
		paths[3] + "&model=m-a",
		paths[3] + "&group_id=" + strconv.FormatInt(k.group, 10),
		paths[2] + "&model=m-b",
		paths[2] + "&group_id=" + strconv.FormatInt(k.group, 10),
		paths[2] + "&page_size=6",
	} {
		require.Equal(t, "miss", k.call("GET", p, k.adm, nil).Header.Get("X-Dashboard-Cache"), p)
	}
	rank2 := k.call("GET", paths[2], k.adm, nil)
	require.Equal(t, "hit", rank2.Header.Get("X-Dashboard-Cache"))
	// api_key_id means nothing for a ranking: dropped, so the same entry.
	require.Equal(t, "hit", k.call("GET", paths[2]+"&api_key_id="+strconv.FormatInt(k.erinKey, 10), k.adm, nil).Header.Get("X-Dashboard-Cache"))
}
