//go:build integration

package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// userRoutes indexes the routes by model and account.
func userRoutes(rs []usage.UserPerfRoute) map[string]usage.UserPerfRoute {
	out := map[string]usage.UserPerfRoute{}
	for _, r := range rs {
		out[r.Model+"|"+r.Name] = r
	}
	return out
}

// newUserPerfEnv is newMPEnv with its failed requests made the user's own
// (ops_error_logs.user_id and api_key_id, as upstream writes them).
func newUserPerfEnv(t *testing.T) *mpEnv {
	e := newMPEnv(t)
	_, err := e.db.Exec(`UPDATE ops_error_logs SET user_id = $1, api_key_id = $2`, e.user, e.apiKey)
	require.NoError(t, err)
	return e
}

// A user's routes carry exactly the provider distribution's figures when the
// user is the only one on them; the routes that only failed are listed; the
// availability counts the user's own final failures.
func TestUserPerformanceMirrorsProviders(t *testing.T) {
	e := newUserPerfEnv(t)
	ctx := context.Background()
	prov, err := e.svc.ModelProviders(ctx, mpStart, mpEnd, "m-x", usage.GranularityHour)
	require.NoError(t, err)
	pa, pb := byAccount(prov.Providers)[e.a], byAccount(prov.Providers)[e.b]

	res, err := e.svc.UserPerformance(ctx, e.user, mpStart, mpEnd, usage.UserPerfFilter{})
	require.NoError(t, err)
	require.True(t, res.Errors.Available, res.Errors.Reason)
	require.Len(t, res.Routes, 4)
	require.Equal(t, []string{"m-x|acct-a", "m-x|acct-b", "m-other|acct-a", "m-x|acct-c"},
		[]string{res.Routes[0].Model + "|" + res.Routes[0].Name, res.Routes[1].Model + "|" + res.Routes[1].Name,
			res.Routes[2].Model + "|" + res.Routes[2].Name, res.Routes[3].Model + "|" + res.Routes[3].Name},
		"most tokens first, the route that only failed last")
	by := userRoutes(res.Routes)
	a, b, other, c := by["m-x|acct-a"], by["m-x|acct-b"], by["m-other|acct-a"], by["m-x|acct-c"]

	// The provider's figures, one for one.
	for _, x := range []struct {
		route usage.UserPerfRoute
		prov  usage.ProviderStat
	}{{a, pa}, {b, pb}} {
		r, p := x.route, x.prov
		require.Equal(t, p.AccountID, r.AccountID)
		require.Equal(t, []any{p.Name, p.Platform, p.Deleted}, []any{r.Name, r.Platform, r.Deleted})
		require.Equal(t, []int64{p.Requests, p.InputTokens, p.OutputTokens, p.CacheCreationTokens, p.CacheReadTokens, p.PromptTokens, p.TotalTokens},
			[]int64{r.Requests, r.InputTokens, r.OutputTokens, r.CacheCreationTokens, r.CacheReadTokens, r.PromptTokens, r.TotalTokens})
		require.Equal(t, []int64{p.StreamRequests, p.TTFTCensored, p.Incomplete, p.UsageRequests}, []int64{r.StreamRequests, r.TTFTCensored, r.Incomplete, r.UsageRequests})
		require.Equal(t, p.TTFT, r.TTFT)
		require.Equal(t, p.TPOT, r.TPOT)
		require.Equal(t, p.Rate, r.Rate)
		require.Equal(t, p.Duration, r.Duration)
		require.Equal(t, p.ISL, r.ISL)
		require.Equal(t, p.OSL, r.OSL)
		require.Equal(t, p.CacheHitRate, r.CacheHitRate)
		require.InDelta(t, p.ActualCost, r.ActualCost, 1e-9)
		require.Equal(t, p.UpstreamModel, r.UpstreamModel)
		require.Equal(t, p.OtherUpstreamModels, r.OtherUpstreamModels)
		require.Equal(t, *p.FailedAttempts, *r.FailedAttempts)
		require.Equal(t, *p.SuccessRate, *r.SuccessRate)
	}

	// The request shape of A on m-x: input 100 each, cache reads 20, 20, 0, 0; output 50, 50, 30, 100.
	fp(t, 100, a.PrefillISL, "a prefill isl: the cache reads left out")
	requireDist(t, "a prefill isl", a.PrefillISLDist, 4, 100, [5]float64{100, 100, 100, 100, 100})
	requireDist(t, "a isl", a.ISLDist, 4, 110, [5]float64{110, 120, 120, 120, 120})
	requireDist(t, "a osl", a.OSLDist, 4, 57.5, [5]float64{50, 62.5, 85, 92.5, 98.5})
	require.EqualValues(t, 400, a.PrefillTokens)

	// m-other on A: one streamed request (tpot (500-50)/10), and E5's failed attempt.
	require.EqualValues(t, 1, other.Requests)
	requireDist(t, "other tpot", other.TPOT, 1, 45, [5]float64{45, 45, 45, 45, 45})
	require.EqualValues(t, 1, *other.FailedAttempts)
	fp(t, 0.5, other.SuccessRate, "other success")

	// C served nothing: three failed attempts (E1, E2 twice), success 0, no figures.
	require.EqualValues(t, []any{int64(0), int64(3), "acct-c"}, []any{c.Requests, *c.FailedAttempts, c.Name})
	fp(t, 0, c.SuccessRate, "c success")
	require.Nil(t, c.ISL)
	require.Zero(t, c.TTFT.Samples)

	// Overall: 7 served (A 4 + B 2 + m-other 1), prompt 550, prefill 510, output 265.
	o := res.Overall
	require.EqualValues(t, []int64{7, 7, 6}, []int64{o.Requests, o.UsageRequests, o.StreamRequests})
	fp(t, 550.0/7, o.ISL, "overall isl")
	fp(t, 510.0/7, o.PrefillISL, "overall prefill isl")
	fp(t, 265.0/7, o.OSL, "overall osl")
	requireDist(t, "overall ttft", o.TTFT, 6, 1650.0/6, [5]float64{250, 375, 500, 550, 590})
	require.EqualValues(t, 7, o.ISLDist.Samples)

	// After failover: E1, E3 and E5 ended in an error, E2 recovered, E4 was business-limited.
	require.EqualValues(t, 7, res.Availability.Requests)
	require.EqualValues(t, []int64{3, 1}, []int64{*res.Availability.FinalFailed, *res.Availability.Recovered})
	fp(t, 7.0/10, res.Availability.Rate, "availability")

	// The model filter narrows both sides: the provider distribution's availability.
	mx, err := e.svc.UserPerformance(ctx, e.user, mpStart, mpEnd, usage.UserPerfFilter{Model: "m-x"})
	require.NoError(t, err)
	require.Len(t, mx.Routes, 3)
	require.Equal(t, prov.Availability.Requests, mx.Availability.Requests)
	require.Equal(t, *prov.Availability.FinalFailed, *mx.Availability.FinalFailed)
	require.Equal(t, *prov.Availability.Recovered, *mx.Availability.Recovered)
}

// The user is the only scope: another user's requests and failures on the same
// routes count for nothing; the key filter narrows usage and failures; a user
// without requests answers zeros.
func TestUserPerformanceScope(t *testing.T) {
	e := newUserPerfEnv(t)
	ctx := context.Background()
	someone := e.native(ctx, "someone@x.co")
	sk := e.key(someone, "theirs")
	e.lput(lrow{user: someone, key: sk, account: e.a, model: "m-x", stream: true, in: 5000, out: 5000, duration: 9000, ttft: 8000, at: mpT1})
	e.ops(mpT1.Add(20*time.Minute), "m-x", 502, "provider", false, e.a, []any{attempt(e.a, "http_error", 502)})
	_, err := e.db.Exec(`UPDATE ops_error_logs SET user_id = $1, api_key_id = $2 WHERE user_id IS NULL`, someone, sk)
	require.NoError(t, err)

	res, err := e.svc.UserPerformance(ctx, e.user, mpStart, mpEnd, usage.UserPerfFilter{})
	require.NoError(t, err)
	a := userRoutes(res.Routes)["m-x|acct-a"]
	require.EqualValues(t, 4, a.Requests)
	require.EqualValues(t, 1, *a.FailedAttempts)
	require.EqualValues(t, 3, *res.Availability.FinalFailed)

	// Another key of the user: its own request only, and none of the failures (all on the first key).
	k2 := e.key(e.user, "second")
	e.lput(lrow{user: e.user, key: k2, account: e.b, model: "m-y", stream: true, in: 7, cc: 3, cr: 90, out: 11, duration: 1000, ttft: 300, at: mpT2})
	one, err := e.svc.UserPerformance(ctx, e.user, mpStart, mpEnd, usage.UserPerfFilter{APIKeyID: k2})
	require.NoError(t, err)
	require.Len(t, one.Routes, 1)
	r := one.Routes[0]
	require.Equal(t, []any{"m-y", e.b, int64(1)}, []any{r.Model, r.AccountID, r.Requests})
	fp(t, 100, r.ISL, "isl: everything")
	fp(t, 10, r.PrefillISL, "prefill isl: the cache read left out")
	fp(t, 0.9, r.CacheHitRate, "cache hit")
	require.EqualValues(t, 0, *r.FailedAttempts)
	require.EqualValues(t, []int64{1, 0, 0}, []int64{one.Availability.Requests, *one.Availability.FinalFailed, *one.Availability.Recovered})

	// Nobody's requests.
	nobody := e.native(ctx, "nobody@x.co")
	empty, err := e.svc.UserPerformance(ctx, nobody, mpStart, mpEnd, usage.UserPerfFilter{})
	require.NoError(t, err)
	require.NotNil(t, empty.Routes)
	require.Empty(t, empty.Routes)
	require.Zero(t, empty.Overall.Requests)
	require.Nil(t, empty.Overall.ISL)
	require.Nil(t, empty.Overall.TTFT.P50)
	require.Nil(t, empty.Availability.Rate)
}

// Without trustworthy failure data every rate and failure count is null, never
// a misleading 100%; the window is the provider distribution's 31 days.
func TestUserPerformanceErrorsUnavailableAndRange(t *testing.T) {
	e := newUserPerfEnv(t)
	ctx := context.Background()
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: false})
	res, err := e.svc.UserPerformance(ctx, e.user, mpStart, mpEnd, usage.UserPerfFilter{})
	require.NoError(t, err)
	require.False(t, res.Errors.Available)
	require.Equal(t, usage.ErrorsReasonOpsDisabled, res.Errors.Reason)
	require.Len(t, res.Routes, 3, "only the routes that served")
	for _, r := range res.Routes {
		require.Nil(t, r.FailedAttempts)
		require.Nil(t, r.SuccessRate)
	}
	require.Nil(t, res.Availability.FinalFailed)
	require.Nil(t, res.Availability.Rate)
	require.EqualValues(t, 7, res.Availability.Requests)

	_, err = e.svc.UserPerformance(ctx, e.user, mpStart, mpStart.Add(32*24*time.Hour), usage.UserPerfFilter{})
	require.ErrorIs(t, err, usage.ErrProvidersRangeTooLarge)
	_, err = e.svc.UserPerformance(ctx, e.user, mpEnd, mpStart, usage.UserPerfFilter{})
	require.Error(t, err)
}
