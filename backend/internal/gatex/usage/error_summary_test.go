//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// erow is one ops_error_logs row of the error-summary fixture; nil-able fields
// are any (nil = NULL).
type erow struct {
	at                  time.Time
	status, upstream    any
	phase, typ          string
	owner               any
	limited, countToken bool
	group, platform     any
	model               string
	msg, upstreamMsg    string
	n                   int
}

func (e *env) eput(r erow) {
	e.t.Helper()
	if r.n == 0 {
		r.n = 1
	}
	for i := 0; i < r.n; i++ {
		_, err := e.db.Exec(`INSERT INTO ops_error_logs (created_at, status_code, upstream_status_code, error_phase, error_type, error_owner,
  is_business_limited, is_count_tokens, group_id, platform, model, requested_model, error_message, upstream_error_message)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11,''),NULLIF($11,''),$12,NULLIF($13,''))`,
			r.at.Add(time.Duration(i)*time.Second), r.status, r.upstream, r.phase, r.typ, r.owner, r.limited, r.countToken, r.group, r.platform, r.model, r.msg, r.upstreamMsg)
		require.NoError(e.t, err)
	}
}

// seedErrorSummary writes, in [mpStart, mpEnd):
//
//	day 1 (mpT1), model m-a, no group or platform:
//	  upstream: 3 x 502 (upstream 500), 2 x 429, 1 x 503 (upstream 529), 1 x 502 timeout (no upstream status), 1 x 502 (upstream 401)
//	  platform: 1 no available accounts (routing), 1 internal, 1 x 499 context canceled
//	  client:   2 x 400 bad body
//	  business-limited: 2 user concurrency, 1 routing capacity, 1 balance, 1 upstream-owned GateX rate limit
//	  stream_blocked: 1 cyber_policy with status 200
//	  recovered: 2 (upstream 502), 1 (upstream 429)
//	  stream_failed (status 200, failed inside a started stream): every account
//	    failed (upstream 500), an upstream 429, the queue full (client, limited),
//	    no available accounts (platform, limited)
//	  counted nowhere: a count_tokens 500
//	day 2 (mpT2), model m-b:
//	  group 7 / openai: 1 upstream 502 (upstream 500), 1 client 400, 1 recovered (upstream 529)
//	  group 8 / anthropic: 1 business-limited 429 (model m-a)
//	outside: one row before mpStart, one at mpEnd
func seedErrorSummary(e *env) {
	t1, t2 := mpT1, mpT2
	up := func(status int, upstream any, typ string, n int, msg, upMsg string) erow {
		return erow{at: t1, status: status, upstream: upstream, phase: "upstream", typ: typ, owner: "provider", model: "m-a", msg: msg, upstreamMsg: upMsg, n: n}
	}
	e.eput(up(502, 500, "upstream_error", 3, "Upstream service temporarily unavailable", "internal server error"))
	e.eput(up(429, 429, "rate_limit_error", 2, "Upstream rate limit exceeded, please retry later", ""))
	e.eput(up(503, 529, "overloaded_error", 1, "Upstream service overloaded, please retry later", ""))
	e.eput(up(502, nil, "upstream_error", 1, "Upstream request failed", "stream data interval timeout"))
	e.eput(up(502, 401, "upstream_error", 1, "Upstream authentication failed, please contact administrator", ""))

	e.eput(erow{at: t1, status: 503, phase: "routing", typ: "api_error", owner: "platform", model: "m-a", msg: "No available accounts"})
	e.eput(erow{at: t1, status: 500, phase: "internal", typ: "api_error", owner: "platform", model: "m-a", msg: "Internal server error"})
	e.eput(erow{at: t1, status: 499, phase: "internal", typ: "api_error", owner: "platform", model: "m-a", msg: "context canceled"})
	e.eput(erow{at: t1, status: 400, phase: "request", typ: "invalid_request_error", owner: "client", model: "m-a", msg: "Failed to parse request body", n: 2})

	e.eput(erow{at: t1, status: 429, phase: "request", typ: "rate_limit_error", owner: "client", limited: true, model: "m-a", msg: "Concurrency limit exceeded for user, please retry later", n: 2})
	e.eput(erow{at: t1, status: 503, phase: "routing", typ: "api_error", owner: "platform", limited: true, model: "m-a", msg: "Service temporarily unavailable"})
	e.eput(erow{at: t1, status: 403, phase: "request", typ: "billing_error", owner: "client", limited: true, model: "m-a", msg: "Insufficient account balance"})
	e.eput(erow{at: t1, status: 429, phase: "upstream", typ: "rate_limit_error", owner: "provider", limited: true, upstream: 429, model: "m-a", msg: "rate limit policy exceeded: user requests, 60 per 60s"})
	e.eput(erow{at: t1, status: 200, phase: "request", typ: "cyber_policy", owner: "provider", limited: true, model: "m-a", msg: "cyber_policy: flagged"})

	e.eput(erow{at: t1, status: 200, upstream: 502, phase: "upstream", typ: "upstream_error", owner: "provider", model: "m-a", msg: "Recovered upstream error 502", n: 2})
	e.eput(erow{at: t1, status: 200, upstream: 429, phase: "upstream", typ: "upstream_error", owner: "provider", model: "m-a", msg: "Recovered upstream error 429"})

	e.eput(erow{at: t1, status: 200, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", model: "m-a", msg: "Upstream service temporarily unavailable"})
	e.eput(erow{at: t1, status: 200, upstream: 429, phase: "upstream", typ: "rate_limit_error", owner: "provider", model: "m-a", msg: "Upstream rate limit exceeded, please retry later"})
	e.eput(erow{at: t1, status: 200, phase: "request", typ: "rate_limit_error", owner: "client", limited: true, model: "m-a", msg: "Too many pending requests, please retry later"})
	e.eput(erow{at: t1, status: 200, phase: "routing", typ: "api_error", owner: "platform", limited: true, model: "m-a", msg: "No available accounts"})

	e.eput(erow{at: t1, status: 500, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", countToken: true, model: "m-a", msg: "count tokens failed"})

	e.eput(erow{at: t2, status: 502, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", group: 7, platform: "openai", model: "m-b", msg: "Upstream service temporarily unavailable"})
	e.eput(erow{at: t2, status: 400, phase: "request", typ: "invalid_request_error", owner: "client", group: 7, platform: "openai", model: "m-b", msg: "model is required"})
	e.eput(erow{at: t2, status: 200, upstream: 529, phase: "upstream", typ: "upstream_error", owner: "provider", group: 7, platform: "openai", model: "m-b", msg: "Recovered upstream error 529"})
	e.eput(erow{at: t2, status: 429, phase: "request", typ: "rate_limit_error", owner: "client", limited: true, group: 8, platform: "anthropic", model: "m-a", msg: "Too many pending requests, please retry later"})

	e.eput(erow{at: mpStart.Add(-time.Minute), status: 500, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", model: "m-a"})
	e.eput(erow{at: mpEnd, status: 500, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", model: "m-a"})
}

func reasonOf(t *testing.T, res *usage.ErrorSummaryResult, key string) usage.ErrorReasonStat {
	t.Helper()
	for _, r := range res.Reasons {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no reason %s in %+v", key, res.Reasons)
	return usage.ErrorReasonStat{}
}

func bucketOf(t *testing.T, res *usage.ErrorSummaryResult, key string) usage.ErrorSummaryBucket {
	t.Helper()
	for _, b := range res.Trend {
		if b.Start == key {
			return b
		}
	}
	t.Fatalf("no bucket %s in %+v", key, res.Trend)
	return usage.ErrorSummaryBucket{}
}

func TestErrorSummaryClassesAndReasons(t *testing.T) {
	e := newEnv(t)
	seedErrorSummary(e)
	ctx := context.Background()

	res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.True(t, res.Errors.Available, res.Errors.Reason)
	require.Equal(t, usage.ErrorClassCounts{Upstream: 6, Upstream429: 2, Upstream529: 1, Platform: 3, Client: 3, BusinessLimited: 6, StreamFailed: 4, StreamBlocked: 1}, *res.Classes)
	require.EqualValues(t, 26, *res.Total)
	require.EqualValues(t, 15, *res.SLA)
	require.Equal(t, usage.RecoveredCounts{Total: 4, Upstream: 2, Upstream429: 1, Upstream529: 1}, *res.Recovered)
	require.Equal(t, usage.RecoveredCounts{Total: 2, Upstream: 1, Upstream429: 1}, usage.StreamFailedUpstreamForTest(res))

	// One reason per error: they add up to the total.
	var sum int64
	for _, r := range res.Reasons {
		sum += r.Count
		require.Equal(t, r.Classes.Total(), r.Count, r.Key)
		require.Equal(t, r.Classes.SLA(), r.SLA, r.Key)
	}
	require.EqualValues(t, 26, sum)
	for i := 1; i < len(res.Reasons); i++ {
		require.GreaterOrEqual(t, res.Reasons[i-1].Count, res.Reasons[i].Count)
	}

	// (an error answered 200 inside a started stream adds its upstream's failing code only)
	for key, want := range map[string]struct {
		count, sla, streamFailed int64
		codes                    []int
	}{
		usage.ReasonUpstreamServerError: {5, 4, 1, []int{500}},
		usage.ReasonUpstreamRateLimited: {3, 2, 1, []int{429}},
		usage.ReasonUpstreamOverloaded:  {1, 1, 0, []int{529}},
		usage.ReasonUpstreamTimeout:     {1, 1, 0, []int{502}},
		usage.ReasonUpstreamAuth:        {1, 1, 0, []int{401}},
		usage.ReasonNoAvailableAccount:  {3, 1, 1, []int{503}},
		usage.ReasonPlatformInternal:    {1, 1, 0, []int{500}},
		usage.ReasonClientClosed:        {1, 1, 0, []int{499}},
		usage.ReasonInvalidRequest:      {3, 3, 0, []int{400}},
		usage.ReasonUserLimit:           {5, 0, 1, []int{429}},
		usage.ReasonBalance:             {1, 0, 0, []int{403}},
		usage.ReasonContentBlocked:      {1, 0, 0, []int{}},
	} {
		r := reasonOf(t, res, key)
		require.Equal(t, want.count, r.Count, key)
		require.Equal(t, want.sla, r.SLA, key)
		require.Equal(t, want.streamFailed, r.Classes.StreamFailed, key)
		require.Equal(t, want.codes, r.Codes, key)
	}
	require.Len(t, res.Reasons, 12)

	// Every day of the window, in order, adding up.
	loc := e.sessionLocation()
	k1, k2 := mpT1.In(loc).Format("2006-01-02"), mpT2.In(loc).Format("2006-01-02")
	require.NotEqual(t, k1, k2)
	var total, recovered int64
	for i, b := range res.Trend {
		total += b.Total
		recovered += b.Recovered
		require.Equal(t, b.Classes.Total(), b.Total)
		if i > 0 {
			require.Less(t, res.Trend[i-1].Start, b.Start)
		}
	}
	require.EqualValues(t, 26, total)
	require.EqualValues(t, 4, recovered)
	d2 := bucketOf(t, res, k2)
	require.Equal(t, usage.ErrorClassCounts{Upstream: 1, Client: 1, BusinessLimited: 1}, d2.Classes)
	require.EqualValues(t, 1, d2.Recovered)
}

func TestErrorSummaryHours(t *testing.T) {
	e := newEnv(t)
	seedErrorSummary(e)
	loc := e.sessionLocation()
	res, err := e.svc.ErrorSummary(context.Background(), mpStart, mpEnd, usage.GranularityHour, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.Equal(t, usage.GranularityHour, res.Granularity)
	// every hour of the 48; the busy one holds day 1's 23 errors and 3 recovered failures
	require.GreaterOrEqual(t, len(res.Trend), 48)
	h1 := bucketOf(t, res, mpT1.In(loc).Format("2006-01-02 15:00"))
	require.EqualValues(t, 23, h1.Total)
	require.EqualValues(t, 3, h1.Recovered)
	require.EqualValues(t, 3, bucketOf(t, res, mpT2.In(loc).Format("2006-01-02 15:00")).Total)
	require.EqualValues(t, 0, bucketOf(t, res, mpStart.In(loc).Format("2006-01-02 15:00")).Total)

	// by the minute: every minute of the window, the busy hour's errors in their own minute
	start, end := mpT1.Add(-30*time.Minute), mpT1.Add(30*time.Minute)
	res, err = e.svc.ErrorSummary(context.Background(), start, end, usage.GranularityMinute, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.Equal(t, usage.GranularityMinute, res.Granularity)
	keys := make([]string, 0, len(res.Trend))
	for _, b := range res.Trend {
		keys = append(keys, b.Start)
	}
	require.Equal(t, usage.BucketKeysIn(loc, start, end, usage.GranularityMinute), keys)
	require.Len(t, keys, 60)
	m1 := bucketOf(t, res, mpT1.In(loc).Format(minuteLayout))
	require.EqualValues(t, 23, m1.Total)
	require.EqualValues(t, 3, m1.Recovered)
	require.EqualValues(t, 23, *res.Total)

	_, err = e.svc.ErrorSummary(context.Background(), mpStart, mpStart.Add(usage.MaxHourlyRange+time.Second), usage.GranularityHour, usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrHourlyRangeTooLarge)
	_, err = e.svc.ErrorSummary(context.Background(), mpStart, mpEnd, "week", usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrInvalidGranularity)
}

func TestErrorSummaryFilters(t *testing.T) {
	e := newEnv(t)
	seedErrorSummary(e)
	ctx := context.Background()
	run := func(f usage.ErrorSummaryFilter) *usage.ErrorSummaryResult {
		t.Helper()
		res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, f)
		require.NoError(t, err)
		require.True(t, res.Errors.Available)
		return res
	}
	for name, f := range map[string]usage.ErrorSummaryFilter{
		"group":          {GroupID: 7},
		"platform":       {Platform: "openai"},
		"platform, case": {Platform: " OpenAI "},
		"both":           {GroupID: 7, Platform: "openai"},
		"model":          {Model: "m-b"},
	} {
		res := run(f)
		require.Equal(t, usage.ErrorClassCounts{Upstream: 1, Client: 1}, *res.Classes, name)
		require.Equal(t, usage.RecoveredCounts{Total: 1, Upstream529: 1}, *res.Recovered, name)
	}
	// the model filter is the raw model column: m-a has every day-1 row and the group 8 one
	ma := run(usage.ErrorSummaryFilter{Model: "m-a"})
	require.EqualValues(t, 24, *ma.Total)
	require.EqualValues(t, 6, ma.Classes.BusinessLimited)

	// A filter that matches nothing is an empty, available answer: zeros, not nulls.
	none := run(usage.ErrorSummaryFilter{GroupID: 99})
	require.EqualValues(t, 0, *none.Total)
	require.Empty(t, none.Reasons)
	require.NotNil(t, none.Reasons)
	require.NotEmpty(t, none.Trend)
}

// The classes add up to upstream's own ops overview, window for window and
// filter for filter (repository/ops_repo_dashboard.go, raw mode).
func TestErrorSummaryMatchesOpsOverview(t *testing.T) {
	e := newEnv(t)
	seedErrorSummary(e)
	ctx := context.Background()
	ops := repository.NewOpsRepository(e.db.DB)
	g7, g8 := int64(7), int64(8)
	for name, c := range map[string]struct {
		f   usage.ErrorSummaryFilter
		ovf service.OpsDashboardFilter
	}{
		"all":                 {usage.ErrorSummaryFilter{}, service.OpsDashboardFilter{}},
		"platform":            {usage.ErrorSummaryFilter{Platform: "openai"}, service.OpsDashboardFilter{Platform: "openai"}},
		"group":               {usage.ErrorSummaryFilter{GroupID: 8}, service.OpsDashboardFilter{GroupID: &g8}},
		"group and platform":  {usage.ErrorSummaryFilter{GroupID: 7, Platform: "openai"}, service.OpsDashboardFilter{GroupID: &g7, Platform: "openai"}},
		"nothing of anything": {usage.ErrorSummaryFilter{Platform: "gemini"}, service.OpsDashboardFilter{Platform: "gemini"}},
	} {
		for _, w := range [][2]time.Time{{mpStart, mpEnd}, {mpT1, mpT1.Add(time.Hour)}, {mpT2.Add(-time.Hour), mpEnd}} {
			requireOverview(t, e, ops, w[0], w[1], c.f, c.ovf, name)
		}
	}
	// (the fixture is not trivial: every figure of the whole window is non-zero)
	f := service.OpsDashboardFilter{StartTime: mpStart, EndTime: mpEnd, QueryMode: service.OpsQueryModeRaw}
	ov, err := ops.GetDashboardOverview(ctx, &f)
	require.NoError(t, err)
	for _, n := range []int64{ov.BusinessLimitedCount, ov.ErrorCountSLA, ov.UpstreamErrorCountExcl429529, ov.Upstream429Count, ov.Upstream529Count} {
		require.Positive(t, n)
	}
}

// requireOverview: the summary of [start, end) for f adds up to upstream's
// overview for ovf (raw mode).
func requireOverview(t *testing.T, e *env, ops service.OpsRepository, start, end time.Time, f usage.ErrorSummaryFilter, ovf service.OpsDashboardFilter, name string) {
	t.Helper()
	ctx := context.Background()
	res, err := e.svc.ErrorSummary(ctx, start, end, usage.GranularityHour, f)
	require.NoError(t, err, name)
	ovf.StartTime, ovf.EndTime, ovf.QueryMode = start, end, service.OpsQueryModeRaw
	ov, err := ops.GetDashboardOverview(ctx, &ovf)
	require.NoError(t, err, name)
	cl, rc, sf := res.Classes, res.Recovered, usage.StreamFailedUpstreamForTest(res)
	require.Equal(t, ov.BusinessLimitedCount, cl.BusinessLimited, name+": business_limited")
	require.Equal(t, ov.ErrorCountSLA, cl.SLA(), name+": error_sla")
	require.Equal(t, ov.ErrorCountTotal, *res.Total-cl.StreamFailed-cl.StreamBlocked, name+": error_total")
	require.Equal(t, ov.UpstreamErrorCountExcl429529, cl.Upstream+rc.Upstream+sf.Upstream, name+": upstream_excl")
	require.Equal(t, ov.Upstream429Count, cl.Upstream429+rc.Upstream429+sf.Upstream429, name+": upstream_429")
	require.Equal(t, ov.Upstream529Count, cl.Upstream529+rc.Upstream529+sf.Upstream529, name+": upstream_529")
}

// Rows as the gateway writes them (handler/ops_error_logger.go: classifyOpsErrorLog
// with a MarkOpsClientBusinessLimited rejection, logOpsStreamError,
// logOpsRecoveredUpstream), and rows with a null status or owner: the class and
// the reason of each (one model each), and together they still add up to
// upstream's overview.
func TestErrorSummaryRealRows(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	type want struct{ class, reason string }
	cases := []struct {
		name string
		r    erow
		want want
	}{
		// marked rejections: phase auth whatever the type (routes/gateway.go:102, :181;
		// gateway_handler.go:1006; api_key_auth.go:149, :414)
		{"images api off", erow{status: 404, phase: "auth", typ: "not_found_error", owner: "client", limited: true, msg: "Images API is not supported for this platform"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"responses subpath", erow{status: 404, phase: "auth", typ: "not_found_error", owner: "client", limited: true, msg: "Unsupported responses subpath"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"beta policy", erow{status: 400, phase: "auth", typ: "invalid_request_error", owner: "client", limited: true, msg: "beta feature interleaved-thinking-2025-05-14 is not allowed"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"admin's policy", erow{status: 400, phase: "auth", typ: "invalid_request_error", owner: "client", limited: true, msg: "custom admin policy message"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"ip restriction", erow{status: 403, phase: "auth", typ: "api_error", owner: "client", limited: true, msg: "Access denied. Your IP is 203.0.113.7"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"group disabled", erow{status: 403, phase: "auth", typ: "api_error", owner: "client", limited: true, msg: "API Key 所属分组已停用"}, want{usage.ClassBusinessLimited, usage.ReasonAPIKey}},
		// local model configuration: phase routing, owner platform (openai_images.go:193, routes/gateway.go:611)
		{"image size", erow{status: 400, phase: "routing", typ: "invalid_request_error", owner: "platform", limited: true, msg: `Image size "1024x1536" (large tier) is not supported by any account in this group`}, want{usage.ClassBusinessLimited, usage.ReasonInvalidRequest}},
		{"composite ambiguous", erow{status: 400, phase: "routing", typ: "invalid_request_error", owner: "platform", limited: true, msg: `Model "m" is mapped on multiple provider platforms in this group; configure an explicit composite route`}, want{usage.ClassBusinessLimited, usage.ReasonInvalidRequest}},
		// the group's allowlist, OpenAI form (group_model_allowlist.go:84)
		{"model not in allowlist", erow{status: 404, phase: "request", typ: "invalid_request_error", owner: "client", limited: true, msg: `Model "gpt-x" is not available for this group`}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		// the public group's refusals (gatex_model_grants.go GatexRefuseRoute, gatexUnservedEndpoint): local
		// model configuration + IngressRejectModelNotAllowed, so the phase stays the type's (ops_error_logger.go
		// classifyOpsErrorLog); 404 in the protocol's shape: a model the caller does not hold, never a bad key or no account
		{"public group, route refused (anthropic)", erow{status: 404, phase: "request", typ: "not_found_error", owner: "client", limited: true, msg: `Model "glm-5.3" is not available for this group`}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"public group, route refused (openai)", erow{status: 404, phase: "request", typ: "invalid_request_error", owner: "client", limited: true, msg: `Model "GLM-5.3" is not available for this group`}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"public group, cachedContents (gemini)", erow{status: 404, phase: "internal", typ: "api_error", owner: "platform", limited: true, msg: "Model is not available for this group"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		{"public group, antigravity (anthropic)", erow{status: 404, phase: "request", typ: "not_found_error", owner: "client", limited: true, msg: "Model is not available for this group"}, want{usage.ClassBusinessLimited, usage.ReasonAccessDenied}},
		// failed inside a started stream: the wire status (gateway_handler.go:253, :423, :435, :1984)
		{"every account failed, in a stream", erow{status: 200, upstream: 500, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream service temporarily unavailable"}, want{usage.ClassStreamFailed, usage.ReasonUpstreamServerError}},
		{"queue full, in a stream", erow{status: 200, phase: "request", typ: "rate_limit_error", owner: "client", limited: true, msg: "Too many pending requests, please retry later"}, want{usage.ClassStreamFailed, usage.ReasonUserLimit}},
		{"no account, in a stream", erow{status: 200, phase: "routing", typ: "api_error", owner: "platform", limited: true, msg: "No available accounts"}, want{usage.ClassStreamFailed, usage.ReasonNoAvailableAccount}},
		// logOpsRecoveredUpstream's two messages
		{"recovered", erow{status: 200, upstream: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Recovered upstream error 502: bad gateway"}, want{"recovered", ""}},
		{"recovered account", erow{status: 200, upstream: 401, phase: "account_auth", typ: "upstream_error", owner: "provider", msg: "Recovered account authentication failure"}, want{"recovered", ""}},
		// nulls
		{"no owner", erow{status: 500, phase: "internal", typ: "api_error", owner: nil, msg: "Internal server error"}, want{usage.ClassPlatform, usage.ReasonPlatformInternal}},
		{"no status, no owner", erow{status: nil, phase: "internal", typ: "api_error", owner: nil, msg: "Internal server error"}, want{usage.ClassStreamFailed, usage.ReasonPlatformInternal}},
		{"no status, provider", erow{status: nil, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed"}, want{usage.ClassStreamFailed, usage.ReasonUpstreamTimeout}},
	}
	for i, c := range cases {
		c.r.at, c.r.model = mpT1, fmt.Sprintf("real-%d", i)
		e.eput(c.r)
	}
	for i, c := range cases {
		res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{Model: fmt.Sprintf("real-%d", i)})
		require.NoError(t, err, c.name)
		if c.want.class == "recovered" {
			require.EqualValues(t, 1, res.Recovered.Total, c.name)
			require.EqualValues(t, 0, *res.Total, c.name)
			continue
		}
		require.EqualValues(t, 1, *res.Total, c.name)
		require.Len(t, res.Reasons, 1, c.name)
		r := res.Reasons[0]
		require.Equal(t, c.want.reason, r.Key, c.name)
		require.EqualValues(t, 1, classCount(r.Classes, c.want.class), "%s: %+v", c.name, r.Classes)
	}
	requireOverview(t, e, repository.NewOpsRepository(e.db.DB), mpStart, mpEnd, usage.ErrorSummaryFilter{}, service.OpsDashboardFilter{}, "real rows")
}

// classCount is the count of a class key.
func classCount(c usage.ErrorClassCounts, class string) int64 {
	return map[string]int64{
		usage.ClassUpstream: c.Upstream, usage.ClassUpstream429: c.Upstream429, usage.ClassUpstream529: c.Upstream529,
		usage.ClassPlatform: c.Platform, usage.ClassClient: c.Client, usage.ClassBusinessLimited: c.BusinessLimited,
		usage.ClassStreamFailed: c.StreamFailed, usage.ClassStreamBlocked: c.StreamBlocked,
	}[class]
}

// The words of the messages reach the reasons through SQL (markerSQL).
func TestErrorSummaryMessageMarkers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	limited := func(status int, phase, typ, owner, msg string) erow {
		return erow{at: mpT1, status: status, phase: phase, typ: typ, owner: owner, limited: true, msg: msg}
	}
	for _, r := range []erow{
		limited(429, "request", "rate_limit_error", "client", "Concurrency limit exceeded for account, please retry later"),
		limited(404, "request", "api_error", "client", `Model "x" is not supported by any configured account in this group`),
		limited(403, "request", "api_error", "client", "this group is restricted to claude code clients"),
		limited(429, "request", "api_error", "client", "API key 日限额已用完"),
		limited(400, "request", "api_error", "client", "Request payload is too large"),
		limited(401, "request", "api_error", "client", "Invalid API key"),
		// LIKE wildcards in a word are literal: "client_disconnected" does not match "clientXdisconnected"
		limited(400, "request", "api_error", "client", "clientXdisconnected"),
		{at: mpT1, status: 400, upstream: 400, phase: "upstream", typ: "invalid_request_error", owner: "provider", msg: "Upstream request failed", upstreamMsg: "prompt is too long: 250000 tokens"},
		{at: mpT1, status: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed", upstreamMsg: "dial tcp: connection refused"},
		// a 502 without an upstream status: Go's transport error, or nothing at all
		{at: mpT1, status: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed", upstreamMsg: `Post "http://10.0.0.5:8080/v1/messages": EOF`},
		{at: mpT1, status: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed", upstreamMsg: "read tcp 10.0.0.2:51234->10.0.0.5:443: use of closed network connection"},
		{at: mpT1, status: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed"},
		// with one, the same words are the upstream's own error
		{at: mpT1, status: 502, upstream: 502, phase: "upstream", typ: "upstream_error", owner: "provider", msg: "Upstream request failed"},
	} {
		e.eput(r)
	}
	res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	got := map[string]int64{}
	for _, r := range res.Reasons {
		got[r.Key] = r.Count
	}
	require.Equal(t, map[string]int64{
		usage.ReasonNoAvailableAccount:  1,
		usage.ReasonModelNotFound:       1,
		usage.ReasonAccessDenied:        1,
		usage.ReasonBalance:             1,
		usage.ReasonRequestTooLarge:     2,
		usage.ReasonAPIKey:              1,
		usage.ReasonOther:               1,
		usage.ReasonUpstreamTimeout:     4,
		usage.ReasonUpstreamServerError: 1,
	}, got)
}

func TestErrorSummaryUnavailable(t *testing.T) {
	e := newEnv(t)
	seedErrorSummary(e)
	ctx := context.Background()
	check := func(name, reason string) {
		t.Helper()
		res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
		require.NoError(t, err, name)
		require.False(t, res.Errors.Available, name)
		require.Equal(t, reason, res.Errors.Reason, name)
		require.Nil(t, res.Total, name+": null, never a zero that reads as no errors")
		require.Nil(t, res.SLA, name)
		require.Nil(t, res.Classes, name)
		require.Nil(t, res.Recovered, name)
		require.NotNil(t, res.Reasons, name)
		require.Empty(t, res.Reasons, name)
		require.NotNil(t, res.Trend, name)
		require.Empty(t, res.Trend, name)
	}
	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: false})
	check("config disabled", usage.ErrorsReasonOpsDisabled)

	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true})
	_, err := e.db.Exec(`INSERT INTO settings (key, value) VALUES ('ops_monitoring_enabled', 'false') ON CONFLICT (key) DO UPDATE SET value = 'false'`)
	require.NoError(t, err)
	check("runtime setting off", usage.ErrorsReasonOpsDisabled)
	_, err = e.db.Exec(`UPDATE settings SET value = 'true' WHERE key = 'ops_monitoring_enabled'`)
	require.NoError(t, err)

	e.svc.SetOpsPolicy(usage.OpsPolicy{HardEnabled: true, CleanupEnabled: true, RetentionDays: 30})
	e.svc.SetNowForTest(func() time.Time { return mpStart.Add(40 * 24 * time.Hour) })
	check("before retention", usage.ErrorsReasonBeforeRetention)

	e.svc.SetNowForTest(func() time.Time { return mpStart.Add(10 * 24 * time.Hour) })
	res, err := e.svc.ErrorSummary(ctx, mpStart, mpEnd, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	require.True(t, res.Errors.Available, "inside the retention")
	require.EqualValues(t, 26, *res.Total)
}

// The granularities and their range caps are the dashboard trend's: for every
// granularity of the shared bucketFormat (and two it does not have), on windows
// up to the longest, the summary fails exactly when LatencyTrend fails, with the
// same error. A granularity added there without its cap here fails this test.
func TestErrorSummaryGranularitiesFollowTheTrend(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	grans := usage.GranularitiesForTest()
	require.Contains(t, grans, usage.GranularityHour)
	require.Contains(t, grans, usage.GranularityMinute)
	failed := 0
	for _, g := range append(grans, "week", "") {
		for _, d := range []time.Duration{time.Hour, usage.MaxMinuteRange, usage.MaxMinuteRange + time.Second, 25 * time.Hour, usage.MaxHourlyRange, usage.MaxHourlyRange + time.Hour, usage.MaxRange} {
			name := fmt.Sprintf("%q over %s", g, d)
			_, lerr := e.svc.LatencyTrend(ctx, mpStart, mpStart.Add(d), g, usage.DashboardFilter{})
			_, serr := e.svc.ErrorSummary(ctx, mpStart, mpStart.Add(d), g, usage.ErrorSummaryFilter{})
			if lerr == nil {
				require.NoError(t, serr, name)
				continue
			}
			failed++
			require.Error(t, serr, name)
			require.Equal(t, lerr.Error(), serr.Error(), name)
		}
	}
	// (the caps are reached: an hour a column over 93 days, an unknown granularity)
	require.Positive(t, failed)
	_, err := e.svc.ErrorSummary(ctx, mpStart, mpStart.Add(usage.MaxRange), usage.GranularityHour, usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrHourlyRangeTooLarge)
	// minutes: at most 24 hours, as every trend (TestMinuteRangeLimit)
	_, err = e.svc.ErrorSummary(ctx, mpStart, mpStart.Add(usage.MaxMinuteRange), usage.GranularityMinute, usage.ErrorSummaryFilter{})
	require.NoError(t, err)
	_, err = e.svc.ErrorSummary(ctx, mpStart, mpStart.Add(25*time.Hour), usage.GranularityMinute, usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
}

func TestErrorSummaryInvalidRange(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.ErrorSummary(context.Background(), mpEnd, mpStart, usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.ErrorSummary(context.Background(), mpStart, mpStart.Add(usage.MaxRange+time.Hour), usage.GranularityDay, usage.ErrorSummaryFilter{})
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
}
