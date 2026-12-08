//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDashboardLiveOverHTTP: /admin/dashboard/live merges what another
// instance published, phases its requests, names their accounts, and folds the
// in-flight lower bounds into the last minutes' latency. Platform admin only.
func TestDashboardLiveOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	var acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('ds-south-1','openai','apikey') RETURNING id`).Scan(&acct))

	now := time.Now()
	// Two requests finished a minute ago: TTFT 100 and 200.
	for i, ttft := range []int{100, 200} {
		_, err := k.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at)
VALUES ($1,$2,$3,$4,'deepseek-v4',10,20,0,0,0,0,1,1,1,0,0,TRUE,1100,$5,$6)`,
			k.bob.NativeUserID, k.bobKey, acct, fmt.Sprintf("live-%d", i), ttft, now.Add(-time.Minute))
		require.NoError(t, err)
	}
	// Another instance has three in flight: one waiting 31 minutes on the
	// account without a token, one queued, one of another model.
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	pub, err := json.Marshal(map[string]any{"at": now.UnixMilli(), "n": 3, "r": []map[string]any{
		{"id": 1, "s": ms(31 * time.Minute), "m": "deepseek-v4", "st": true, "a": acct, "p": "/v1/chat/completions"},
		{"id": 2, "s": ms(2 * time.Minute), "m": "deepseek-v4", "st": true},
		{"id": 3, "s": ms(time.Second), "m": "other"},
	}})
	require.NoError(t, err)
	require.NoError(t, k.mr.Set("gatex:live:i:other-instance", string(pub)))
	_, err = k.mr.ZAdd("gatex:live:instances", float64(now.UnixMilli()), "other-instance")
	require.NoError(t, err)

	path := "/admin/dashboard/live?model=deepseek-v4"
	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs} {
		require.Equal(t, 403, k.call("GET", path, s, nil).Status, name)
	}
	require.Equal(t, 401, k.call("GET", path, nil, nil).Status)
	for _, bad := range []string{"window_minutes=0", "window_minutes=61", "window_minutes=x"} {
		require.Equal(t, 400, k.call("GET", "/admin/dashboard/live?"+bad, k.adm, nil).Status, bad)
	}

	var out struct {
		Scope         string `json:"scope"`
		Instances     int    `json:"instances"`
		StallAfterMs  int64  `json:"stall_after_ms"`
		WindowMinutes int    `json:"window_minutes"`
		Totals        struct {
			InFlight int64 `json:"in_flight"`
			Queued   int64 `json:"queued"`
			Waiting  int64 `json:"waiting"`
			Silent   int64 `json:"silent"`
			Over30m  int64 `json:"over_30m"`
		} `json:"totals"`
		Models []struct {
			Model    string `json:"model"`
			Accounts []struct {
				AccountID int64  `json:"account_id"`
				Name      string `json:"name"`
			} `json:"accounts"`
		} `json:"models"`
		Oldest []struct {
			Instance    string `json:"instance"`
			AccountName string `json:"account_name"`
			Phase       string `json:"phase"`
		} `json:"oldest"`
		Latency struct {
			CompletedRequests    int64 `json:"completed_requests"`
			InFlightTTFTCensored int   `json:"in_flight_ttft_censored"`
			Completed            struct {
				TTFT struct {
					Count int64    `json:"sample_count"`
					P99   *float64 `json:"p99_ms"`
				} `json:"ttft"`
			} `json:"completed"`
			WithInFlight struct {
				TTFT struct {
					Count int64    `json:"sample_count"`
					P99   *float64 `json:"p99_ms"`
				} `json:"ttft"`
			} `json:"with_in_flight"`
		} `json:"latency"`
	}
	r := k.call("GET", path, k.adm, nil)
	require.Equal(t, 200, r.Status)
	r.into(t, &out)
	require.Equal(t, "cluster", out.Scope)
	require.Equal(t, 2, out.Instances, "this instance and the other one")
	require.EqualValues(t, 60_000, out.StallAfterMs)
	require.Equal(t, 5, out.WindowMinutes)
	require.EqualValues(t, 2, out.Totals.InFlight, "the model filter applies")
	require.EqualValues(t, []int64{1, 1, 2, 1}, []int64{out.Totals.Queued, out.Totals.Waiting, out.Totals.Silent, out.Totals.Over30m})
	require.Len(t, out.Models, 1)
	require.Equal(t, "deepseek-v4", out.Models[0].Model)
	names := map[int64]string{}
	for _, a := range out.Models[0].Accounts {
		names[a.AccountID] = a.Name
	}
	require.Equal(t, map[int64]string{acct: "ds-south-1", 0: ""}, names)
	require.Len(t, out.Oldest, 2)
	require.Equal(t, "other-instance", out.Oldest[0].Instance)
	require.Equal(t, "ds-south-1", out.Oldest[0].AccountName)
	require.Equal(t, "waiting", out.Oldest[0].Phase)

	// Finished only: TTFT 100 and 200. With the two waiting streams (≥ 2 and
	// ≥ 31 minutes without a token) the P99 is above half an hour.
	lat := out.Latency
	require.EqualValues(t, 2, lat.CompletedRequests)
	require.Equal(t, 2, lat.InFlightTTFTCensored)
	require.EqualValues(t, 2, lat.Completed.TTFT.Count)
	require.InDelta(t, 199, *lat.Completed.TTFT.P99, 1e-9)
	require.EqualValues(t, 4, lat.WithInFlight.TTFT.Count)
	require.Greater(t, *lat.WithInFlight.TTFT.P99, float64((30 * time.Minute).Milliseconds()))

	// No model: every model's requests.
	k.call("GET", "/admin/dashboard/live?window_minutes="+strconv.Itoa(10), k.adm, nil).into(t, &out)
	require.EqualValues(t, 3, out.Totals.InFlight)
	require.Equal(t, 10, out.WindowMinutes)
}

// TestDashboardLiveByGroupOverHTTP: group_id keeps the requests of one group
// (the caller's API key's), in flight and finished: the same model through
// another group is not counted.
func TestDashboardLiveByGroupOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	var pub, other, acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO groups (name) VALUES ('live-public') RETURNING id`).Scan(&pub))
	require.NoError(t, k.db.QueryRow(`INSERT INTO groups (name) VALUES ('live-other') RETURNING id`).Scan(&other))
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('glm-pool','openai','apikey') RETURNING id`).Scan(&acct))

	now := time.Now()
	// Finished a minute ago: one through each group.
	for i, g := range []int64{pub, other} {
		_, err := k.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, group_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at)
VALUES ($1,$2,$3,$4,$5,'glm-5.3',10,20,0,0,0,0,1,1,1,0,0,TRUE,1100,100,$6)`,
			k.bob.NativeUserID, k.bobKey, acct, g, fmt.Sprintf("live-group-%d", i), now.Add(-time.Minute))
		require.NoError(t, err)
	}
	// In flight on another instance: glm-5.3 twice through the public group
	// (one on the account, one waiting for one), once through the other group
	// on the same account; another model through the public group; one request
	// whose key has no group.
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	body, err := json.Marshal(map[string]any{"at": now.UnixMilli(), "n": 5, "r": []map[string]any{
		{"id": 1, "s": ms(time.Minute), "m": "glm-5.3", "st": true, "a": acct, "g": pub},
		{"id": 2, "s": ms(time.Second), "m": "glm-5.3", "st": true, "g": pub},
		{"id": 3, "s": ms(time.Minute), "m": "glm-5.3", "st": true, "a": acct, "g": other},
		{"id": 4, "s": ms(time.Second), "m": "gpt-5", "g": pub},
		{"id": 5, "s": ms(time.Second), "m": "glm-5.3"},
	}})
	require.NoError(t, err)
	require.NoError(t, k.mr.Set("gatex:live:i:other-instance", string(body)))
	_, err = k.mr.ZAdd("gatex:live:instances", float64(now.UnixMilli()), "other-instance")
	require.NoError(t, err)

	type counts struct {
		InFlight int64 `json:"in_flight"`
		Queued   int64 `json:"queued"`
	}
	var out struct {
		GroupID int64  `json:"group_id"`
		Totals  counts `json:"totals"`
		Models  []struct {
			Model    string `json:"model"`
			Counts   counts `json:"counts"`
			Accounts []struct {
				AccountID int64  `json:"account_id"`
				Counts    counts `json:"counts"`
			} `json:"accounts"`
		} `json:"models"`
		Latency struct {
			CompletedRequests int64 `json:"completed_requests"`
		} `json:"latency"`
	}
	k.call("GET", fmt.Sprintf("/admin/dashboard/live?group_id=%d", pub), k.adm, nil).into(t, &out)
	require.Equal(t, pub, out.GroupID)
	require.EqualValues(t, 3, out.Totals.InFlight, "the public group's requests only")
	require.Len(t, out.Models, 2)
	glm := out.Models[0]
	require.Equal(t, "glm-5.3", glm.Model)
	require.Equal(t, counts{InFlight: 2, Queued: 1}, glm.Counts)
	on := map[int64]int64{}
	for _, a := range glm.Accounts {
		on[a.AccountID] = a.Counts.InFlight
	}
	require.Equal(t, map[int64]int64{acct: 1, 0: 1}, on, "the other group's request on the same account is not counted")
	require.EqualValues(t, 1, out.Latency.CompletedRequests, "the finished requests of the group too")

	k.call("GET", fmt.Sprintf("/admin/dashboard/live?model=glm-5.3&group_id=%d", other), k.adm, nil).into(t, &out)
	require.EqualValues(t, 1, out.Totals.InFlight)
	require.EqualValues(t, 1, out.Latency.CompletedRequests)

	// Without a group: every request, the one whose key has none included.
	k.call("GET", "/admin/dashboard/live?model=glm-5.3", k.adm, nil).into(t, &out)
	require.Zero(t, out.GroupID)
	require.EqualValues(t, 4, out.Totals.InFlight)

	for _, bad := range []string{"group_id=0", "group_id=-1", "group_id=x", "latency=x"} {
		require.Equal(t, 400, k.call("GET", "/admin/dashboard/live?"+bad, k.adm, nil).Status, bad)
	}

	// latency=0: the in-flight requests alone, no finished ones read (latency null, and no error for it).
	r := k.call("GET", fmt.Sprintf("/admin/dashboard/live?group_id=%d&latency=0", pub), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var bare map[string]any
	r.into(t, &bare)
	require.Nil(t, bare["latency"])
	require.NotContains(t, bare, "latency_error")
	require.EqualValues(t, 3, bare["totals"].(map[string]any)["in_flight"])
	k.call("GET", fmt.Sprintf("/admin/dashboard/live?group_id=%d&latency=1", pub), k.adm, nil).into(t, &out)
	require.EqualValues(t, 1, out.Latency.CompletedRequests)
}
