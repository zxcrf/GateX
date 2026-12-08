package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// North-bound model -> south-bound provider distribution (platform dashboard):
// for one model and a window, which upstream accounts served it and how each did.
//
// Sources and their honesty:
//   - Served requests, tokens, cost and latency come from usage_logs (only
//     requests that were served and billed are written there).
//   - FAILED attempts exist only in ops_error_logs: one row per request that
//     failed, plus one "Recovered upstream error" row (status < 400) per request
//     that failed over and then succeeded. Each row carries the per-attempt
//     events in upstream_errors (JSON, with the account id of every attempt).
//     So the attempt success rate of an account is
//     served / (served + failed attempts attributed to it). It is an
//     approximation: the per-request event queue is bounded (earlier attempts can
//     be dropped, reported as DroppedAttempts), retries on the same account count
//     as attempts, failures before an account was chosen belong to nobody, and
//     the data does not exist at all while ops logging is off or past the error
//     log retention. In those cases ErrorsInfo.Available is false and every rate
//     is null: never a misleading 100%.
//   - The model is the raw usage_logs.model column, the same basis as the model
//     split and its drill-down. ops_error_logs.model is the model the client
//     asked for (handler/ops_error_logger.go sets requested_model = model on
//     every path), and usage_logs.model is the forward result's model, which is
//     the client's original model too (service/gateway_forward_as_*.go
//     "Model: originalModel", service/gateway_usage_billing.go:1354-1360), so the
//     ops rows are matched on model alone.
//
// Rules of the failure counts (see also docs/gatex/followups.md):
//   - Rows with error_owner = 'client' (a bad request, an invalid key...) are
//     nobody's provider failure: neither their events nor the row count as failed
//     attempts, and the row is not a final failure of the model's availability.
//   - Business-limited rows (quota, concurrency, billing) are ignored, as in
//     upstream's SLA.
//   - A "recovered" row (status < 400) with no events is counted as recovered
//     and attributes no attempt to any account.
//   - Whether ops logging was off for a part of the window is not detectable:
//     only the current switches and the effective cleanup retention are checked,
//     so a window in which logging was off for a while shows rates that are too
//     high.

var (
	// ErrModelRequired: the model filter is missing.
	ErrModelRequired = errors.New("gatex usage: model is required")
	// ErrProvidersRangeTooLarge: the provider endpoints read the model's whole
	// window in one pass, so they take at most MaxProvidersRange.
	ErrProvidersRangeTooLarge = errors.New("gatex usage: provider distribution range too large")
)

// MaxProvidersRange is the longest window of the provider endpoints.
const MaxProvidersRange = 31 * 24 * time.Hour

// providersRangeSlack lets a whole calendar month through when a clock change
// makes it 31 days and one hour long (1 October to 1 November in a DST zone).
const providersRangeSlack = time.Hour

// defaultErrorLogRetentionDays is upstream's default of the runtime
// data_retention.error_log_retention_days (service/ops_settings.go).
const defaultErrorLogRetentionDays = 30

// Reasons of ErrorsInfo.Reason.
const (
	// ErrorsReasonOpsDisabled: ops logging is off (config ops.enabled, or the
	// runtime setting ops_monitoring_enabled), so failed attempts were not recorded.
	ErrorsReasonOpsDisabled = "ops_disabled"
	// ErrorsReasonBeforeRetention: the window starts before the error log
	// retention cutoff (ops.cleanup), so old failed attempts are gone.
	ErrorsReasonBeforeRetention = "before_retention"
)

// OpsPolicy is what decides whether ops_error_logs can be trusted for a window.
type OpsPolicy struct {
	// HardEnabled is config ops.enabled.
	HardEnabled bool
	// CleanupEnabled is ops.cleanup.enabled; RetentionDays is
	// ops.cleanup.error_log_retention_days (0 = the cleanup empties the table,
	// < 0 = no cleanup of the error log). The runtime setting
	// ops_advanced_settings.data_retention overrides both (errorsInfo).
	CleanupEnabled bool
	RetentionDays  int
}

// SetOpsPolicy tells the service how the ops error log is configured.
func (s *Service) SetOpsPolicy(p OpsPolicy) { s.opsPolicy = p }

// Dist is the distribution of one latency or rate metric. Percentiles are null
// without samples. Units: milliseconds (ttft, tpot, duration), tokens per
// second (rate, whose percentiles are taken faster-is-better, so P90 is the
// rate 90% of the requests reach) or tokens (the request shape of
// UserPerformance).
type Dist struct {
	Samples int64    `json:"samples"`
	Avg     *float64 `json:"avg"`
	P50     *float64 `json:"p50"`
	P75     *float64 `json:"p75"`
	P90     *float64 `json:"p90"`
	P95     *float64 `json:"p95"`
	P99     *float64 `json:"p99"`
}

// BarBucket is one time bucket of the TTFT bar. Start is the same bucket key as
// the dashboard trend ("YYYY-MM-DD", "YYYY-MM-DD HH:00" or "YYYY-MM-DD HH:mm"
// in the database session time zone). TTFTMs is the mean first-token time of the bucket's
// TTFTSamples samples (null without a sample: buckets are merged weighting it by them);
// Errors is null while errors are unavailable. End is set on a cell of several buckets
// (MergeBar): the key of its last one.
type BarBucket struct {
	Start       string   `json:"start"`
	End         string   `json:"end,omitempty"`
	Requests    int64    `json:"requests"`
	Errors      *int64   `json:"errors"`
	TTFTMs      *float64 `json:"ttft_ms"`
	TTFTSamples int64    `json:"ttft_samples"`
}

// MergeBar returns bar in at most cells cells. Up to cells buckets each is its
// own cell; past it a cell is the same number of buckets in a row (the last cell
// fewer): requests, errors and first-token samples summed (errors nil only where
// every bucket's is), the first token the mean of all their samples, Start the
// first bucket's key and End the last one's. cells < 1 leaves the bar as it is.
func MergeBar(bar []BarBucket, cells int) []BarBucket {
	if cells < 1 || len(bar) <= cells {
		return bar
	}
	size := (len(bar) + cells - 1) / cells
	out := make([]BarBucket, 0, (len(bar)+size-1)/size)
	for i := 0; i < len(bar); i += size {
		group := bar[i:min(i+size, len(bar))]
		last := group[len(group)-1]
		cell := BarBucket{Start: group[0].Start, End: last.End}
		if len(group) > 1 && cell.End == "" {
			cell.End = last.Start
		}
		var weighted float64
		for _, b := range group {
			cell.Requests += b.Requests
			if b.Errors != nil {
				n := *b.Errors
				if cell.Errors != nil {
					n += *cell.Errors
				}
				cell.Errors = &n
			}
			if b.TTFTMs != nil && b.TTFTSamples > 0 {
				weighted += *b.TTFTMs * float64(b.TTFTSamples)
				cell.TTFTSamples += b.TTFTSamples
			}
		}
		if cell.TTFTSamples > 0 {
			v := weighted / float64(cell.TTFTSamples)
			cell.TTFTMs = &v
		}
		out = append(out, cell)
	}
	return out
}

// ProviderStat is one upstream account's share of a model.
type ProviderStat struct {
	AccountID int64  `json:"account_id"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Deleted   bool   `json:"deleted"`

	// UpstreamModel is the upstream model served most often by this account
	// (after its mapping), UpstreamModelRequests its requests, OtherUpstreamModels
	// how many other upstream models it served.
	UpstreamModel         string `json:"upstream_model"`
	UpstreamModelRequests int64  `json:"upstream_model_requests"`
	OtherUpstreamModels   int    `json:"other_upstream_models"`

	Requests int64 `json:"requests"`
	// FailedAttempts and SuccessRate are null while errors are unavailable.
	// SuccessRate = Requests / (Requests + FailedAttempts), 0..1.
	FailedAttempts *int64   `json:"failed_attempts"`
	SuccessRate    *float64 `json:"success_rate"`

	InputTokens         int64 `json:"input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	// PromptTokens is the input side as a whole: input + cache creation + cache read.
	PromptTokens int64 `json:"prompt_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
	// TokenShare is this account's part of the model's tokens in the window, 0..1.
	TokenShare float64 `json:"token_share"`
	// CacheHitRate = cache read / (input + cache creation + cache read), 0..1
	// (null without input): the formula of the dashboard cards.
	CacheHitRate *float64 `json:"cache_hit_rate"`
	// ISL and OSL are the mean input (prompt) and output tokens per request
	// that reported usage (UsageRequests): a stream cut before its final chunk
	// has no usage, and counting it as a request of 0 tokens would shrink both.
	ISL *float64 `json:"isl"`
	OSL *float64 `json:"osl"`

	// The population behind the latency figures: the streamed requests (the
	// TPOT coverage is TPOT.Samples / StreamRequests), the streams that never
	// got a first token (their TTFT is their duration, a lower bound), the
	// streams that ended without usage, and the requests with usage.
	StreamRequests int64 `json:"stream_requests"`
	TTFTCensored   int64 `json:"ttft_censored"`
	Incomplete     int64 `json:"incomplete"`
	UsageRequests  int64 `json:"usage_requests"`

	Cost        float64 `json:"cost"`
	ActualCost  float64 `json:"actual_cost"`
	AccountCost float64 `json:"account_cost"`

	TTFT     Dist `json:"ttft"`
	TPOT     Dist `json:"tpot"`
	Rate     Dist `json:"output_rate"`
	Duration Dist `json:"duration"`

	Bar []BarBucket `json:"bar"`
}

// ErrorsInfo says whether failed-attempt data can be trusted for the window.
type ErrorsInfo struct {
	Available bool `json:"available"`
	// Reason is "" when available, else ErrorsReasonOpsDisabled or ErrorsReasonBeforeRetention.
	Reason string `json:"reason"`
	// RetentionDays is the effective error log retention (null without a cleanup).
	RetentionDays *int `json:"retention_days"`
	// DroppedAttempts counts earlier attempts the per-request event queue had to
	// discard in the window: the attempt success rates are then upper bounds.
	DroppedAttempts int64 `json:"dropped_attempts"`
}

// Availability is the model-level result after failover. Null counts and rate
// while errors are unavailable.
type Availability struct {
	// Requests were served (usage_logs).
	Requests int64 `json:"requests"`
	// FinalFailed ended in an error (status >= 400, not business-limited, not
	// caused by the client).
	FinalFailed *int64 `json:"final_failed"`
	// Recovered failed on some account and then succeeded on another or the same one.
	Recovered *int64 `json:"recovered"`
	// Rate = Requests / (Requests + FinalFailed), 0..1.
	Rate *float64 `json:"rate"`
}

// ModelProvidersResult is the answer of ModelProviders.
type ModelProvidersResult struct {
	Model        string         `json:"model"`
	Granularity  string         `json:"granularity"`
	Start        time.Time      `json:"start"`
	End          time.Time      `json:"end"`
	Buckets      []string       `json:"buckets"`
	Errors       ErrorsInfo     `json:"errors"`
	Availability Availability   `json:"model_availability"`
	TotalTokens  int64          `json:"total_tokens"`
	Providers    []ProviderStat `json:"providers"`
}

// MappingChain is one model mapping chain an account served, with its requests.
type MappingChain struct {
	Chain    string `json:"chain"`
	Requests int64  `json:"requests"`
}

// TrendPoint is one bucket of the drawer trends.
type TrendPoint struct {
	Start    string `json:"start"`
	Requests int64  `json:"requests"`
	// Errors is null while errors are unavailable.
	Errors      *int64   `json:"errors"`
	TTFTP50     *float64 `json:"ttft_p50"`
	TTFTP90     *float64 `json:"ttft_p90"`
	RateP50     *float64 `json:"output_rate_p50"`
	RateP90     *float64 `json:"output_rate_p90"`
	DurationAvg *float64 `json:"duration_avg"`
}

// ProviderDetailResult is the answer of ProviderDetail.
type ProviderDetailResult struct {
	Model         string         `json:"model"`
	Granularity   string         `json:"granularity"`
	Start         time.Time      `json:"start"`
	End           time.Time      `json:"end"`
	Buckets       []string       `json:"buckets"`
	Errors        ErrorsInfo     `json:"errors"`
	Provider      ProviderStat   `json:"provider"`
	MappingChains []MappingChain `json:"mapping_chains"`
	Trend         []TrendPoint   `json:"trend"`
}

var percentileList = "ARRAY[0.5,0.75,0.9,0.95,0.99]"

// distCols is the aggregate columns of one metric over the sample relation:
// count, mean, and the five percentiles of the metric's positive values.
func distCols(metric, order string) string {
	filter := "FILTER (WHERE " + metric + " > 0)"
	return "COUNT(*) " + filter + ", AVG(" + metric + ") " + filter + ", " +
		"percentile_cont(" + percentileList + ") WITHIN GROUP (ORDER BY " + metric + " " + order + ") " + filter
}

// sampleSelect is the per-request relation: every served request of the model in
// the window, with the metrics of the sample. The provider endpoints read it once
// (windowQuery) and derive everything from that single pass.
func sampleSelect(format string) string {
	return `SELECT TO_CHAR(ul.created_at, '` + format + `') AS bucket, ` + sampleCols + `
FROM usage_logs ul
WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.model = $3`
}

// sampleCols are the per-request columns of sampleSelect but the bucket.
var sampleCols = `ul.account_id,
       ul.input_tokens, ul.output_tokens, ul.cache_creation_tokens, ul.cache_read_tokens,
       ul.total_cost, ul.actual_cost, COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1) AS account_cost,
       ` + censoredTTFT + ` AS ttft, ul.duration_ms::float8 AS duration,
       ul.stream, ` + ttftCensoredRow + ` AS ttft_censored, ` + incompleteStream + ` AS incomplete, ` + hasUsage + ` AS has_usage,
       CASE WHEN ` + latencySample + ` THEN (ul.duration_ms - ul.first_token_ms)::float8 / ul.output_tokens END AS tpot,
       CASE WHEN ` + latencySample + ` THEN ul.output_tokens::float8 * 1000 / (ul.duration_ms - ul.first_token_ms) END AS tps,
       COALESCE(NULLIF(BTRIM(ul.upstream_model), ''), ul.model) AS um,
       COALESCE(NULLIF(BTRIM(ul.model_mapping_chain), ''), '') AS chain`

const (
	// nullSums fills the sums and the population counts of the non-provider kinds.
	nullSums = "NULL::bigint, NULL::bigint, NULL::bigint, NULL::bigint, NULL::float8, NULL::float8, NULL::float8, " +
		"NULL::bigint, NULL::bigint, NULL::bigint, NULL::bigint"
	nullDist = "NULL::bigint, NULL::float8, NULL::float8[]"
)

// windowQuery reads the model's window ONCE (one MATERIALIZED CTE over
// usage_logs) and returns every aggregate as rows of one uniform layout:
//
//	kind, account_id, bucket, k2, n, input, output, cache_creation, cache_read,
//	cost, actual_cost, account_cost, streams, ttft_censored, incomplete,
//	with_usage, then ttft, tpot, rate, duration each as (count, avg, percentiles)
//
// Kinds: p provider totals, b bar bucket (n, ttft samples and mean), u upstream model (k2, n);
// detail only: c mapping chain (k2, n), t trend bucket (n, ttft, rate, duration),
// m the model's total tokens over all accounts (n). In detail mode (accountArg > 0)
// every kind but m is of that account only.
func windowQuery(format string, accountArg int, detail bool) string {
	where := ""
	if accountArg > 0 {
		where = fmt.Sprintf(" WHERE account_id = $%d", accountArg)
	}
	nulls4 := nullDist + ", " + nullDist + ", " + nullDist + ", " + nullDist
	q := "WITH s AS MATERIALIZED (" + sampleSelect(format) + ")\n" +
		`SELECT 'p', account_id, NULL::text, NULL::text, COUNT(*),
  COALESCE(SUM(input_tokens),0)::bigint, COALESCE(SUM(output_tokens),0)::bigint, COALESCE(SUM(cache_creation_tokens),0)::bigint, COALESCE(SUM(cache_read_tokens),0)::bigint,
  COALESCE(SUM(total_cost),0)::float8, COALESCE(SUM(actual_cost),0)::float8, COALESCE(SUM(account_cost),0)::float8,
  COUNT(*) FILTER (WHERE stream), COUNT(*) FILTER (WHERE ttft_censored), COUNT(*) FILTER (WHERE incomplete), COUNT(*) FILTER (WHERE has_usage),
  ` + distCols("ttft", "ASC") + `, ` + distCols("tpot", "ASC") + `, ` + distCols("tps", "DESC") + `, ` + distCols("duration", "ASC") + `
FROM s` + where + ` GROUP BY account_id
UNION ALL
SELECT 'b', account_id, bucket, NULL::text, COUNT(*), ` + nullSums + `, COUNT(*) FILTER (WHERE ttft > 0), AVG(ttft) FILTER (WHERE ttft > 0), NULL::float8[], ` +
		nullDist + ", " + nullDist + ", " + nullDist + `
FROM s` + where + ` GROUP BY account_id, bucket
UNION ALL
SELECT 'u', account_id, NULL::text, um, COUNT(*), ` + nullSums + ", " + nulls4 + `
FROM s` + where + ` GROUP BY account_id, um`
	if detail {
		q += `
UNION ALL
(SELECT 'c', account_id, NULL::text, chain, COUNT(*), ` + nullSums + ", " + nulls4 + `
FROM s` + where + ` GROUP BY account_id, chain ORDER BY COUNT(*) DESC, chain LIMIT 10)
UNION ALL
SELECT 't', account_id, bucket, NULL::text, COUNT(*), ` + nullSums + `, ` + distCols("ttft", "ASC") + ", " + nullDist + ", " + distCols("tps", "DESC") + ", " + distCols("duration", "ASC") + `
FROM s` + where + ` GROUP BY account_id, bucket
UNION ALL
SELECT 'm', NULL::bigint, NULL::text, NULL::text, COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint, ` + nullSums + ", " + nulls4 + `
FROM s`
	}
	return q
}

func scanDist(count sql.NullInt64, avg sql.NullFloat64, pct pq.Float64Array) Dist {
	d := Dist{Samples: count.Int64}
	if avg.Valid {
		v := avg.Float64
		d.Avg = &v
	}
	at := func(i int) *float64 {
		if i < len(pct) {
			v := pct[i]
			return &v
		}
		return nil
	}
	d.P50, d.P75, d.P90, d.P95, d.P99 = at(0), at(1), at(2), at(3), at(4)
	return d
}

type distScan struct {
	count sql.NullInt64
	avg   sql.NullFloat64
	pct   pq.Float64Array
}

func (d *distScan) dests() []any { return []any{&d.count, &d.avg, &d.pct} }
func (d *distScan) dist() Dist   { return scanDist(d.count, d.avg, d.pct) }

type barCell struct {
	requests int64
	ttft     *float64
	samples  int64
}

type trendCell struct {
	requests int64
	ttft     pq.Float64Array
	rate     pq.Float64Array
	duration sql.NullFloat64
}

type upstreamCount struct {
	model string
	n     int64
}

// window is what the one pass over the model's served requests yields.
type window struct {
	providers []ProviderStat // most tokens first
	bars      map[int64]map[string]barCell
	upstream  map[int64][]upstreamCount
	chains    []MappingChain
	trend     map[string]trendCell
	total     int64 // the model's tokens over all accounts
}

func loadWindow(ctx context.Context, tx *sql.Tx, start, end time.Time, model, format string, accountID int64) (*window, error) {
	w := &window{bars: map[int64]map[string]barCell{}, upstream: map[int64][]upstreamCount{}, chains: []MappingChain{}, trend: map[string]trendCell{}}
	args := []any{start, end, model}
	arg := 0
	if accountID > 0 {
		args = append(args, accountID)
		arg = len(args)
	}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var kind string
		var acct sql.NullInt64
		var bucket, k2 sql.NullString
		var n int64
		var in, out, cc, cr sql.NullInt64
		var cost, actual, acctCost sql.NullFloat64
		var streams, censored, incomplete, withUsage sql.NullInt64
		var ttft, tpot, rate, dur distScan
		dest := []any{&kind, &acct, &bucket, &k2, &n, &in, &out, &cc, &cr, &cost, &actual, &acctCost,
			&streams, &censored, &incomplete, &withUsage}
		for _, d := range []*distScan{&ttft, &tpot, &rate, &dur} {
			dest = append(dest, d.dests()...)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		switch kind {
		case "p":
			p := ProviderStat{
				AccountID: acct.Int64, Requests: n, InputTokens: in.Int64, OutputTokens: out.Int64,
				CacheCreationTokens: cc.Int64, CacheReadTokens: cr.Int64,
				Cost: cost.Float64, ActualCost: actual.Float64, AccountCost: acctCost.Float64,
				StreamRequests: streams.Int64, TTFTCensored: censored.Int64, Incomplete: incomplete.Int64, UsageRequests: withUsage.Int64,
				TTFT: ttft.dist(), TPOT: tpot.dist(), Rate: rate.dist(), Duration: dur.dist(), Bar: []BarBucket{},
			}
			p.PromptTokens = p.InputTokens + p.CacheCreationTokens + p.CacheReadTokens
			p.TotalTokens = p.PromptTokens + p.OutputTokens
			if p.PromptTokens > 0 {
				v := float64(p.CacheReadTokens) / float64(p.PromptTokens)
				p.CacheHitRate = &v
			}
			if p.UsageRequests > 0 {
				isl, osl := float64(p.PromptTokens)/float64(p.UsageRequests), float64(p.OutputTokens)/float64(p.UsageRequests)
				p.ISL, p.OSL = &isl, &osl
			}
			w.providers = append(w.providers, p)
			if accountID == 0 {
				w.total += p.TotalTokens
			}
		case "b":
			if w.bars[acct.Int64] == nil {
				w.bars[acct.Int64] = map[string]barCell{}
			}
			cell := barCell{requests: n, samples: ttft.count.Int64}
			if ttft.avg.Valid {
				v := ttft.avg.Float64
				cell.ttft = &v
			}
			w.bars[acct.Int64][bucket.String] = cell
		case "u":
			w.upstream[acct.Int64] = append(w.upstream[acct.Int64], upstreamCount{model: k2.String, n: n})
		case "c":
			w.chains = append(w.chains, MappingChain{Chain: k2.String, Requests: n})
		case "t":
			w.trend[bucket.String] = trendCell{requests: n, ttft: ttft.pct, rate: rate.pct, duration: dur.avg}
		case "m":
			w.total = n
		}
		return nil
	}, windowQuery(format, arg, accountID > 0), args...)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(w.providers, func(i, j int) bool {
		if w.providers[i].TotalTokens != w.providers[j].TotalTokens {
			return w.providers[i].TotalTokens > w.providers[j].TotalTokens
		}
		return w.providers[i].AccountID < w.providers[j].AccountID
	})
	sort.SliceStable(w.chains, func(i, j int) bool {
		if w.chains[i].Requests != w.chains[j].Requests {
			return w.chains[i].Requests > w.chains[j].Requests
		}
		return w.chains[i].Chain < w.chains[j].Chain
	})
	return w, nil
}

// fillUpstream sets the most used upstream model of the provider (the smaller
// name on a tie) and how many others it served.
func (w *window) fillUpstream(p *ProviderStat) {
	list := w.upstream[p.AccountID]
	if len(list) == 0 {
		return
	}
	best := 0
	for i, u := range list {
		if u.n > list[best].n || (u.n == list[best].n && u.model < list[best].model) {
			best = i
		}
	}
	p.UpstreamModel, p.UpstreamModelRequests, p.OtherUpstreamModels = list[best].model, list[best].n, len(list)-1
}

// fillBar gives the provider one cell per bucket key (zero where nothing was served).
func (w *window) fillBar(p *ProviderStat, keys []string) {
	p.Bar = make([]BarBucket, len(keys))
	for j, k := range keys {
		cell := w.bars[p.AccountID][k]
		p.Bar[j] = BarBucket{Start: k, Requests: cell.requests, TTFTMs: cell.ttft, TTFTSamples: cell.samples}
	}
}

// ModelProviders returns the providers of model over [start, end), most tokens
// first, with the model-level availability and the TTFT bar of every provider.
func (s *Service) ModelProviders(ctx context.Context, start, end time.Time, model, granularity string) (*ModelProvidersResult, error) {
	model, format, err := s.checkProviderQuery(start, end, model, granularity)
	if err != nil {
		return nil, err
	}
	res := &ModelProvidersResult{Model: model, Granularity: granularity, Start: start, End: end, Providers: []ProviderStat{}}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		res.Availability = Availability{}
		var err error
		if res.Buckets, err = bucketKeys(ctx, tx, start, end, granularity); err != nil {
			return err
		}
		if res.Errors, err = s.errorsInfo(ctx, tx, start); err != nil {
			return err
		}
		w, err := loadWindow(ctx, tx, start, end, model, format, 0)
		if err != nil {
			return err
		}
		res.Providers, res.TotalTokens = w.providers, w.total
		if res.Providers == nil {
			res.Providers = []ProviderStat{}
		}
		// Failed attempts: an account that failed every attempt served nothing,
		// and is exactly the row that must not be missing.
		var ops *opsWindow
		if res.Errors.Available {
			if ops, err = loadOps(ctx, tx, start, end, model, format, 0, true); err != nil {
				return err
			}
			res.Errors.DroppedAttempts = ops.errs.dropped
			for _, id := range ops.errs.accountIDs() {
				if !hasProvider(res.Providers, id) {
					res.Providers = append(res.Providers, ProviderStat{AccountID: id, Bar: []BarBucket{}})
				}
			}
		}
		if err := loadAccounts(ctx, tx, res.Providers); err != nil {
			return err
		}
		for i := range res.Providers {
			w.fillUpstream(&res.Providers[i])
			w.fillBar(&res.Providers[i], res.Buckets)
			res.Availability.Requests += res.Providers[i].Requests
		}
		if ops != nil {
			ops.errs.apply(res.Providers)
			res.Availability.FinalFailed, res.Availability.Recovered = &ops.finalFailed, &ops.recovered
			if total := res.Availability.Requests + ops.finalFailed; total > 0 {
				r := float64(res.Availability.Requests) / float64(total)
				res.Availability.Rate = &r
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: model providers: %w", err)
	}
	finishShares(res.Providers, res.TotalTokens)
	return res, nil
}

// ProviderDetail returns one account's drawer data for the model and window.
// An account that served nothing in the window still answers (all zero); an
// unknown account is domain.ErrNotFound.
func (s *Service) ProviderDetail(ctx context.Context, start, end time.Time, model, granularity string, accountID int64) (*ProviderDetailResult, error) {
	model, format, err := s.checkProviderQuery(start, end, model, granularity)
	if err != nil {
		return nil, err
	}
	res := &ProviderDetailResult{Model: model, Granularity: granularity, Start: start, End: end, MappingChains: []MappingChain{}, Trend: []TrendPoint{}}
	err = s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		if res.Buckets, err = bucketKeys(ctx, tx, start, end, granularity); err != nil {
			return err
		}
		if res.Errors, err = s.errorsInfo(ctx, tx, start); err != nil {
			return err
		}
		w, err := loadWindow(ctx, tx, start, end, model, format, accountID)
		if err != nil {
			return err
		}
		one := []ProviderStat{{AccountID: accountID, Bar: []BarBucket{}}}
		if len(w.providers) > 0 {
			one = w.providers[:1]
		}
		if err := loadAccounts(ctx, tx, one); err != nil {
			return err
		}
		if one[0].Name == "" && !one[0].Deleted && one[0].Platform == "" {
			return domain.ErrNotFound
		}
		w.fillUpstream(&one[0])
		w.fillBar(&one[0], res.Buckets)
		if res.Errors.Available {
			ops, err := loadOps(ctx, tx, start, end, model, format, accountID, false)
			if err != nil {
				return err
			}
			res.Errors.DroppedAttempts = ops.errs.dropped
			ops.errs.apply(one)
		}
		finishShares(one, w.total)
		res.Provider = one[0]
		if w.chains != nil {
			res.MappingChains = w.chains
		}
		res.Trend = buildTrend(res.Buckets, res.Provider.Bar, w, res.Errors.Available)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: provider detail: %w", err)
	}
	return res, nil
}

// buildTrend lays the drawer trends out over the bucket keys. Errors per bucket
// come from the provider's bar (already attributed).
func buildTrend(keys []string, bar []BarBucket, w *window, errorsAvailable bool) []TrendPoint {
	out := make([]TrendPoint, len(keys))
	pick := func(a pq.Float64Array, i int) *float64 {
		if i < len(a) {
			v := a[i]
			return &v
		}
		return nil
	}
	for j, k := range keys {
		t := TrendPoint{Start: k}
		if errorsAvailable && j < len(bar) {
			t.Errors = bar[j].Errors
		}
		if c, ok := w.trend[k]; ok {
			t.Requests = c.requests
			// the percentile list is 0.5, 0.75, 0.9, 0.95, 0.99
			t.TTFTP50, t.TTFTP90 = pick(c.ttft, 0), pick(c.ttft, 2)
			t.RateP50, t.RateP90 = pick(c.rate, 0), pick(c.rate, 2)
			if c.duration.Valid {
				v := c.duration.Float64
				t.DurationAvg = &v
			}
		}
		out[j] = t
	}
	return out
}

func (s *Service) checkProviderQuery(start, end time.Time, model, granularity string) (string, string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", "", ErrModelRequired
	}
	if err := checkRange(start, end); err != nil {
		return "", "", err
	}
	if end.Sub(start) > MaxProvidersRange+providersRangeSlack {
		return "", "", ErrProvidersRangeTooLarge
	}
	format, err := granularityFormat(granularity, start, end)
	if err != nil {
		return "", "", err
	}
	return model, format, nil
}

// bucketKeys lists the bucket keys of the window in order (day, hour or
// minute), in the database session time zone (the zone of TO_CHAR in the
// queries and of upstream's trend). See BucketKeysIn.
func bucketKeys(ctx context.Context, tx *sql.Tx, start, end time.Time, granularity string) ([]string, error) {
	loc, err := sessionLocation(ctx, tx)
	if err != nil {
		return nil, err
	}
	return BucketKeysIn(loc, start, end, granularity), nil
}

// effectiveCleanup is the error log cleanup that really runs. Upstream re-reads
// settings.ops_advanced_settings.data_retention on every cleanup run and it wins
// over the config (service/ops_cleanup_service.go:232-245): it is unmarshalled
// onto defaults (cleanup_enabled = the config's, error_log_retention_days = 30),
// cleanup_enabled replaces the config's, and the days replace the config's only
// when >= 0. An unreadable value falls back to the config. days < 0 means the
// error log is never cleaned (service/ops_cleanup_executor.go:57).
func (s *Service) effectiveCleanup(ctx context.Context, tx *sql.Tx) (enabled bool, days int, err error) {
	enabled, days = s.opsPolicy.CleanupEnabled, s.opsPolicy.RetentionDays
	var raw sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'ops_advanced_settings'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return enabled, days, nil
	}
	if err != nil {
		return enabled, days, err
	}
	// The whole settings document is decoded, onto the same defaults, so a field
	// of any section that does not parse makes this fall back to the config
	// exactly as it does for upstream's cleanup.
	adv := service.OpsAdvancedSettings{DataRetention: service.OpsDataRetentionSettings{
		CleanupEnabled:        enabled,
		ErrorLogRetentionDays: defaultErrorLogRetentionDays,
	}}
	if json.Unmarshal([]byte(raw.String), &adv) != nil {
		return enabled, days, nil
	}
	enabled = adv.DataRetention.CleanupEnabled
	if adv.DataRetention.ErrorLogRetentionDays >= 0 {
		days = adv.DataRetention.ErrorLogRetentionDays
	}
	return enabled, days, nil
}

// errorsInfo decides whether ops_error_logs can be trusted from start on: ops
// logging is on now, and the effective cleanup has not removed rows of the window.
func (s *Service) errorsInfo(ctx context.Context, tx *sql.Tx, start time.Time) (ErrorsInfo, error) {
	info := ErrorsInfo{}
	cleanup, days, err := s.effectiveCleanup(ctx, tx)
	if err != nil {
		return info, err
	}
	cleans := cleanup && days >= 0
	if cleans {
		d := days
		info.RetentionDays = &d
	}
	if !s.opsPolicy.HardEnabled {
		info.Reason = ErrorsReasonOpsDisabled
		return info, nil
	}
	var setting sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'ops_monitoring_enabled'`).Scan(&setting)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return info, err
	}
	switch strings.ToLower(strings.TrimSpace(setting.String)) {
	case "false", "0", "off", "disabled":
		info.Reason = ErrorsReasonOpsDisabled
		return info, nil
	}
	if cleans && (days == 0 || start.Before(s.now().Add(-time.Duration(days)*24*time.Hour))) {
		info.Reason = ErrorsReasonBeforeRetention
		return info, nil
	}
	info.Available = true
	return info, nil
}

func hasProvider(ps []ProviderStat, id int64) bool {
	for i := range ps {
		if ps[i].AccountID == id {
			return true
		}
	}
	return false
}

func finishShares(ps []ProviderStat, total int64) {
	for i := range ps {
		if total > 0 {
			ps[i].TokenShare = float64(ps[i].TotalTokens) / float64(total)
		}
	}
}

// loadAccounts fills name, platform and deleted. An unknown id keeps them empty.
func loadAccounts(ctx context.Context, tx *sql.Tx, ps []ProviderStat) error {
	ids := make([]int64, len(ps))
	for i := range ps {
		ids[i] = ps[i].AccountID
	}
	byID, err := accountInfos(ctx, tx, ids)
	if err != nil {
		return err
	}
	for i := range ps {
		a := byID[ps[i].AccountID]
		ps[i].Name, ps[i].Platform, ps[i].Deleted = a.name, a.platform, a.deleted
	}
	return nil
}

// accountInfo is what a row of the provider tables says of its account.
type accountInfo struct {
	name, platform string
	deleted        bool
}

// accountInfos reads the accounts of ids; an unknown id is absent.
func accountInfos(ctx context.Context, tx *sql.Tx, ids []int64) (map[int64]accountInfo, error) {
	byID := map[int64]accountInfo{}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var id int64
		var a accountInfo
		if err := rows.Scan(&id, &a.name, &a.platform, &a.deleted); err != nil {
			return err
		}
		byID[id] = a
		return nil
	}, `SELECT id, name, platform, deleted_at IS NOT NULL FROM accounts WHERE id = ANY($1::bigint[])`, pq.Array(ids))
	return byID, err
}

// attemptErrors are the failed attempts of the window: per account and bucket
// key (the model, for a user's routes: opsSQL), and how many earlier attempts
// the event queue dropped.
type attemptErrors struct {
	byAccount map[int64]map[string]int64
	dropped   int64
}

func (a *attemptErrors) accountIDs() []int64 {
	ids := make([]int64, 0, len(a.byAccount))
	for id := range a.byAccount {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// apply sets the failed attempts, success rate and per-bucket errors of every
// provider (providers without any failed attempt get zeros).
func (a *attemptErrors) apply(ps []ProviderStat) {
	for i := range ps {
		perBucket := a.byAccount[ps[i].AccountID]
		for j := range ps[i].Bar {
			n := perBucket[ps[i].Bar[j].Start]
			ps[i].Bar[j].Errors = &n
		}
		var failed int64
		for _, n := range perBucket {
			failed += n // attempts of a bucket outside the window's keys count too
		}
		ps[i].FailedAttempts = &failed
		if all := ps[i].Requests + failed; all > 0 {
			r := float64(ps[i].Requests) / float64(all)
			ps[i].SuccessRate = &r
		}
	}
}

// opsWindow is what the one pass over the model's ops_error_logs yields.
type opsWindow struct {
	errs        *attemptErrors
	finalFailed int64
	recovered   int64
}

// opsQuery reads the model's ops_error_logs rows ONCE (one MATERIALIZED CTE) and
// returns rows (kind, account_id, bucket, n, dropped): kind e = failed attempts of
// an account in a bucket (n, dropped earlier attempts), kind f = one row with the
// final failures (n) and the recovered failovers (dropped column).
//
// Failed attempts are the events of the rows (the final failures and the
// recovered failovers); a failed row with no events but an account of its own and
// a provider owner counts as one attempt. Rows of the client's own making
// (error_owner = 'client') and business-limited rows count for nothing.
func opsQuery(format string, accountArg int, withAvailability bool) string {
	return opsSQL("e.model = $3", "TO_CHAR(r.created_at, '"+format+"')", accountArg, withAvailability)
}

// opsSQL is opsQuery over the ops_error_logs rows of the window that meet scope
// (a predicate over e), the failed attempts keyed by account and key (an
// expression over r: the bucket, or the model).
func opsSQL(scope, key string, accountArg int, withAvailability bool) string {
	acc := ""
	if accountArg > 0 {
		acc = fmt.Sprintf(" AND account_id = $%d", accountArg)
	}
	q := `WITH r AS MATERIALIZED (
  SELECT e.created_at, COALESCE(e.model, '') AS model, e.status_code, e.error_type, COALESCE(e.error_owner, '') AS owner, e.is_business_limited, e.account_id, e.upstream_errors
  FROM ops_error_logs e
  WHERE e.created_at >= $1 AND e.created_at < $2 AND ` + scope + ` AND NOT e.is_count_tokens
), ev AS (
  SELECT ` + key + ` AS k, (x->>'account_id')::bigint AS account_id, COALESCE((x->>'dropped_earlier_attempts')::int, 0) AS dropped
  FROM r
  CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(r.upstream_errors) = 'array' THEN r.upstream_errors ELSE '[]'::jsonb END) x
  WHERE NOT r.is_business_limited AND r.owner <> 'client' AND x->>'account_id' IS NOT NULL
  UNION ALL
  SELECT ` + key + `, r.account_id, 0
  FROM r
  WHERE NOT r.is_business_limited AND r.account_id > 0 AND COALESCE(r.status_code, 0) >= 400 AND r.owner = 'provider'
    AND (jsonb_typeof(r.upstream_errors) IS DISTINCT FROM 'array' OR jsonb_array_length(r.upstream_errors) = 0)
)
SELECT 'e', account_id, k, COUNT(*), COALESCE(SUM(dropped), 0)::bigint
FROM ev WHERE account_id > 0` + acc + ` GROUP BY account_id, k`
	if withAvailability {
		q += `
UNION ALL
SELECT 'f', NULL::bigint, NULL::text,
  COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND owner <> 'client'),
  COUNT(*) FILTER (WHERE COALESCE(status_code, 0) < 400 AND error_type = 'upstream_error')
FROM r`
	}
	return q
}

func loadOps(ctx context.Context, tx *sql.Tx, start, end time.Time, model, format string, accountID int64, withAvailability bool) (*opsWindow, error) {
	args := []any{start, end, model}
	arg := 0
	if accountID > 0 {
		args = append(args, accountID)
		arg = len(args)
	}
	return scanOps(ctx, tx, opsQuery(format, arg, withAvailability), args...)
}

// scanOps runs an opsSQL statement.
func scanOps(ctx context.Context, tx *sql.Tx, query string, args ...any) (*opsWindow, error) {
	out := &opsWindow{errs: &attemptErrors{byAccount: map[int64]map[string]int64{}}}
	err := eachRow(ctx, tx, func(rows *sql.Rows) error {
		var kind string
		var id sql.NullInt64
		var bucket sql.NullString
		var n, extra int64
		if err := rows.Scan(&kind, &id, &bucket, &n, &extra); err != nil {
			return err
		}
		switch kind {
		case "e":
			out.errs.dropped += extra
			if out.errs.byAccount[id.Int64] == nil {
				out.errs.byAccount[id.Int64] = map[string]int64{}
			}
			out.errs.byAccount[id.Int64][bucket.String] += n
		case "f":
			out.finalFailed, out.recovered = n, extra
		}
		return nil
	}, query, args...)
	return out, err
}
