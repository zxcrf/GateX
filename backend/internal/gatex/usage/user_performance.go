package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// One upstream user's experience over a window (docs/gatex/design/user-performance.md):
// the figures of the south-bound provider distribution (ModelProviders), but
// over the user's own requests instead of a model's, overall and per route (a
// model and the upstream account that served it).
//
// The sources and their rules are the provider distribution's: served
// requests, tokens and latency from usage_logs, failed attempts and final
// failures from ops_error_logs (one row per failed request, the attempts in its
// events), with the same limits: unavailable while ops logging is off or past
// the error log retention (ErrorsInfo), upper bounds when the event queue
// dropped attempts. ops_error_logs.user_id is the upstream user of the request
// (the key's owner), like usage_logs.user_id; the model is the raw column on
// both sides.
//
// Besides the means of ModelProviders (ISL, OSL) the request shape comes as
// distributions, and with the prefill input: uncached input plus cache writes,
// what the model processes before its first token (a cache hit is not
// prefilled again). It is what the first token waits on, so a slow TTFT reads
// against it: both up, the requests grew; the prefill steady and the TTFT up,
// queueing or a slower upstream.

// UserPerfFilter narrows a user's requests (usage and failures alike).
type UserPerfFilter struct {
	// APIKeyID: one of the user's keys (0 = all).
	APIKeyID int64
	// Model: the raw model column ("" = all).
	Model string
}

// PerfStat is the experience of a set of served requests.
type PerfStat struct {
	Requests int64 `json:"requests"`

	InputTokens         int64 `json:"input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	// PromptTokens is the whole input (input + cache creation + cache read);
	// PrefillTokens its part the model processes (input + cache creation).
	PromptTokens  int64 `json:"prompt_tokens"`
	PrefillTokens int64 `json:"prefill_tokens"`
	TotalTokens   int64 `json:"total_tokens"`
	// CacheHitRate = cache read / prompt, 0..1 (null without input).
	CacheHitRate *float64 `json:"cache_hit_rate"`
	ActualCost   float64  `json:"actual_cost"`

	// ISL, PrefillISL and OSL are the mean prompt, prefill and output tokens per
	// request that reported usage (UsageRequests), null without one; the *Dist
	// fields are their distributions over the same requests (tokens).
	ISL            *float64 `json:"isl"`
	PrefillISL     *float64 `json:"prefill_isl"`
	OSL            *float64 `json:"osl"`
	ISLDist        Dist     `json:"isl_dist"`
	PrefillISLDist Dist     `json:"prefill_isl_dist"`
	OSLDist        Dist     `json:"osl_dist"`

	// The population behind the latency, as in ProviderStat.
	StreamRequests int64 `json:"stream_requests"`
	TTFTCensored   int64 `json:"ttft_censored"`
	Incomplete     int64 `json:"incomplete"`
	UsageRequests  int64 `json:"usage_requests"`

	TTFT     Dist `json:"ttft"`
	TPOT     Dist `json:"tpot"`
	Rate     Dist `json:"output_rate"`
	Duration Dist `json:"duration"`
}

// UserPerfRoute is one route of the user's requests: a model and the upstream
// account that served it.
type UserPerfRoute struct {
	Model     string `json:"model"`
	AccountID int64  `json:"account_id"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Deleted   bool   `json:"deleted"`
	// UpstreamModel is the upstream model served most often on the route (the
	// smaller name on a tie), OtherUpstreamModels how many others it served.
	UpstreamModel       string `json:"upstream_model"`
	OtherUpstreamModels int    `json:"other_upstream_models"`
	// FailedAttempts and SuccessRate are null while errors are unavailable;
	// SuccessRate = Requests / (Requests + FailedAttempts), 0..1.
	FailedAttempts *int64   `json:"failed_attempts"`
	SuccessRate    *float64 `json:"success_rate"`
	PerfStat
}

// UserPerformanceResult is the answer of UserPerformance.
type UserPerformanceResult struct {
	UserID int64      `json:"user_id"`
	Start  time.Time  `json:"start"`
	End    time.Time  `json:"end"`
	Errors ErrorsInfo `json:"errors"`
	// Availability is the user's result after failover.
	Availability Availability `json:"availability"`
	Overall      PerfStat     `json:"overall"`
	// Routes are most tokens first; a route that only failed is there too.
	Routes []UserPerfRoute `json:"routes"`
}

// tokenDistCols is the distribution columns of a token count of the sample
// relation over its rows with usage (zeros included: a request of no output is
// a request of no output).
func tokenDistCols(metric string) string {
	filter := "FILTER (WHERE has_usage)"
	return "COUNT(*) " + filter + ", AVG(" + metric + ") " + filter + ", " +
		"percentile_cont(" + percentileList + ") WITHIN GROUP (ORDER BY " + metric + ") " + filter
}

// userPerfQuery reads the user's requests of the window ONCE and returns the
// overall row (route false) and one row per route, in one layout:
//
//	route, model, account_id, n, input, output, cache_creation, cache_read,
//	actual_cost, streams, ttft_censored, incomplete, with_usage, then ttft, tpot,
//	rate, duration, isl, prefill isl, osl each as (count, avg, percentiles),
//	then the most served upstream model and the number of upstream models.
//
// $1, $2 are the window and $3 the user; keyArg and modelArg, when > 0, the
// parameters of the key and the model.
func userPerfQuery(keyArg, modelArg int) string {
	where := ""
	if keyArg > 0 {
		where += fmt.Sprintf(" AND ul.api_key_id = $%d", keyArg)
	}
	if modelArg > 0 {
		where += fmt.Sprintf(" AND ul.model = $%d", modelArg)
	}
	return `WITH s AS MATERIALIZED (
SELECT ul.model, ` + sampleCols + `,
       (ul.input_tokens + ul.cache_creation_tokens + ul.cache_read_tokens)::float8 AS isl,
       (ul.input_tokens + ul.cache_creation_tokens)::float8 AS pisl,
       ul.output_tokens::float8 AS osl
FROM usage_logs ul
WHERE ul.user_id = $3 AND ul.created_at >= $1 AND ul.created_at < $2` + where + `
)
SELECT GROUPING(model, account_id) = 0, model, account_id, COUNT(*),
  COALESCE(SUM(input_tokens),0)::bigint, COALESCE(SUM(output_tokens),0)::bigint, COALESCE(SUM(cache_creation_tokens),0)::bigint, COALESCE(SUM(cache_read_tokens),0)::bigint,
  COALESCE(SUM(actual_cost),0)::float8,
  COUNT(*) FILTER (WHERE stream), COUNT(*) FILTER (WHERE ttft_censored), COUNT(*) FILTER (WHERE incomplete), COUNT(*) FILTER (WHERE has_usage),
  ` + distCols("ttft", "ASC") + `, ` + distCols("tpot", "ASC") + `, ` + distCols("tps", "DESC") + `, ` + distCols("duration", "ASC") + `,
  ` + tokenDistCols("isl") + `, ` + tokenDistCols("pisl") + `, ` + tokenDistCols("osl") + `,
  mode() WITHIN GROUP (ORDER BY um), COUNT(DISTINCT um)
FROM s GROUP BY GROUPING SETS ((), (model, account_id))`
}

// userOpsQuery is opsSQL over the user's failed requests, the attempts keyed
// by account and model; its parameters are userPerfQuery's.
func userOpsQuery(keyArg, modelArg int) string {
	scope := "e.user_id = $3"
	if keyArg > 0 {
		scope += fmt.Sprintf(" AND e.api_key_id = $%d", keyArg)
	}
	if modelArg > 0 {
		scope += fmt.Sprintf(" AND e.model = $%d", modelArg)
	}
	return opsSQL(scope, "r.model", 0, true)
}

// finish derives the figures of the sums.
func (p *PerfStat) finish() {
	p.PromptTokens = p.InputTokens + p.CacheCreationTokens + p.CacheReadTokens
	p.PrefillTokens = p.InputTokens + p.CacheCreationTokens
	p.TotalTokens = p.PromptTokens + p.OutputTokens
	if p.PromptTokens > 0 {
		v := float64(p.CacheReadTokens) / float64(p.PromptTokens)
		p.CacheHitRate = &v
	}
	if p.UsageRequests > 0 {
		n := float64(p.UsageRequests)
		isl, pisl, osl := float64(p.PromptTokens)/n, float64(p.PrefillTokens)/n, float64(p.OutputTokens)/n
		p.ISL, p.PrefillISL, p.OSL = &isl, &pisl, &osl
	}
}

// UserPerformance returns the experience of upstream user userID over
// [start, end), narrowed by f: overall and per route, with the availability.
// The window is at most MaxProvidersRange (ErrProvidersRangeTooLarge), like
// the provider distribution it mirrors. A user without requests answers zeros.
func (s *Service) UserPerformance(ctx context.Context, userID int64, start, end time.Time, f UserPerfFilter) (*UserPerformanceResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	if end.Sub(start) > MaxProvidersRange+providersRangeSlack {
		return nil, ErrProvidersRangeTooLarge
	}
	args := []any{start, end, userID}
	keyArg, modelArg := 0, 0
	if f.APIKeyID > 0 {
		args = append(args, f.APIKeyID)
		keyArg = len(args)
	}
	if f.Model != "" {
		args = append(args, f.Model)
		modelArg = len(args)
	}
	res := &UserPerformanceResult{UserID: userID, Start: start, End: end, Routes: []UserPerfRoute{}}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		if res.Errors, err = s.errorsInfo(ctx, tx, start); err != nil {
			return err
		}
		if err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var route bool
			var model sql.NullString
			var acct sql.NullInt64
			var p PerfStat
			var ttft, tpot, rate, dur, isl, pisl, osl distScan
			var um sql.NullString
			var ums int
			dest := []any{&route, &model, &acct, &p.Requests, &p.InputTokens, &p.OutputTokens, &p.CacheCreationTokens, &p.CacheReadTokens,
				&p.ActualCost, &p.StreamRequests, &p.TTFTCensored, &p.Incomplete, &p.UsageRequests}
			for _, d := range []*distScan{&ttft, &tpot, &rate, &dur, &isl, &pisl, &osl} {
				dest = append(dest, d.dests()...)
			}
			if err := rows.Scan(append(dest, &um, &ums)...); err != nil {
				return err
			}
			p.TTFT, p.TPOT, p.Rate, p.Duration = ttft.dist(), tpot.dist(), rate.dist(), dur.dist()
			p.ISLDist, p.PrefillISLDist, p.OSLDist = isl.dist(), pisl.dist(), osl.dist()
			p.finish()
			if !route {
				res.Overall = p
				return nil
			}
			res.Routes = append(res.Routes, UserPerfRoute{Model: model.String, AccountID: acct.Int64,
				UpstreamModel: um.String, OtherUpstreamModels: max(ums-1, 0), PerfStat: p})
			return nil
		}, userPerfQuery(keyArg, modelArg), args...); err != nil {
			return err
		}
		res.Availability = Availability{Requests: res.Overall.Requests}
		if res.Errors.Available {
			ops, err := scanOps(ctx, tx, userOpsQuery(keyArg, modelArg), args...)
			if err != nil {
				return err
			}
			res.Errors.DroppedAttempts = ops.errs.dropped
			res.Routes = applyRouteErrors(res.Routes, ops.errs)
			res.Availability.FinalFailed, res.Availability.Recovered = &ops.finalFailed, &ops.recovered
			if total := res.Availability.Requests + ops.finalFailed; total > 0 {
				r := float64(res.Availability.Requests) / float64(total)
				res.Availability.Rate = &r
			}
		}
		ids := make([]int64, len(res.Routes))
		for i := range res.Routes {
			ids[i] = res.Routes[i].AccountID
		}
		accts, err := accountInfos(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range res.Routes {
			a := accts[res.Routes[i].AccountID]
			res.Routes[i].Name, res.Routes[i].Platform, res.Routes[i].Deleted = a.name, a.platform, a.deleted
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: user performance: %w", err)
	}
	sort.SliceStable(res.Routes, func(i, j int) bool {
		a, b := res.Routes[i], res.Routes[j]
		switch {
		case a.TotalTokens != b.TotalTokens:
			return a.TotalTokens > b.TotalTokens
		case a.Requests != b.Requests:
			return a.Requests > b.Requests
		case a.Model != b.Model:
			return a.Model < b.Model
		}
		return a.AccountID < b.AccountID
	})
	return res, nil
}

// applyRouteErrors sets the failed attempts and success rate of every route
// (keyed by account and model) and adds the routes that only failed: an
// account that failed every attempt of the user served nothing, and is exactly
// the route that must not be missing.
func applyRouteErrors(routes []UserPerfRoute, errs *attemptErrors) []UserPerfRoute {
	seen := map[int64]map[string]bool{}
	for i := range routes {
		r := &routes[i]
		if seen[r.AccountID] == nil {
			seen[r.AccountID] = map[string]bool{}
		}
		seen[r.AccountID][r.Model] = true
	}
	for _, id := range errs.accountIDs() {
		models := make([]string, 0, len(errs.byAccount[id]))
		for m := range errs.byAccount[id] {
			if !seen[id][m] {
				models = append(models, m)
			}
		}
		sort.Strings(models)
		for _, m := range models {
			routes = append(routes, UserPerfRoute{Model: m, AccountID: id})
		}
	}
	for i := range routes {
		r := &routes[i]
		failed := errs.byAccount[r.AccountID][r.Model]
		r.FailedAttempts = &failed
		if all := r.Requests + failed; all > 0 {
			v := float64(r.Requests) / float64(all)
			r.SuccessRate = &v
		}
	}
	return routes
}
