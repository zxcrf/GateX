package usage

// Shared metric semantics of the operations report (#167). One definition per
// figure, used by the summary, the activity series and the six-dimension tree
// pivot, so a token, a rate or a latency reads the same in every answer. The
// expressions reuse the dashboard's latency predicates (censoredTTFT,
// latencySample, hasUsage) and the surfaces' existing SQL fragments
// (businessCostSum):
//
//	prompt_tokens        = input_tokens + cache_creation_tokens + cache_read_tokens
//	total_tokens         = prompt_tokens + output_tokens
//	context_reuse_rate   = cache_read_tokens / prompt_tokens
//	isl                  = prompt_tokens / requests with usage
//	osl                  = output_tokens / requests with usage
//	ttft                 = censoredTTFT (right-censored lower bound)
//	output_tps           = output_tokens * 1000 / decode milliseconds (latencySample)
//	cost_per_million     = actual cost * 1e6 / total_tokens
//
// Kimball additivity: everything here is derived from summed components, never
// from a mean of means, so a parent equals the sum of its children.

const (
	// businessPromptTokens is the whole input: uncached input, cache writes and
	// cache reads.
	businessPromptTokens = `(ul.input_tokens + ul.cache_creation_tokens + ul.cache_read_tokens)`
)

// businessMetricSumCols are the additive primitives of one row group, in the
// order businessMetrics.dest scans them: requests, the four token kinds, cost,
// the usage samples (the ISL/OSL denominator), the decode sample (output tokens
// and decode milliseconds over latencySample rows), the censored TTFT sum and
// sample count, and the censored ones. A variable, not a constant: latencySample
// is one (dashboard.go builds it with fmt).
var businessMetricSumCols = `COUNT(*),
       COALESCE(SUM(ul.input_tokens), 0),
       COALESCE(SUM(ul.cache_creation_tokens), 0),
       COALESCE(SUM(ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.output_tokens), 0),
       ` + businessCostSum + `,
       COUNT(*) FILTER (WHERE ` + hasUsage + `),
       COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + latencySample + `), 0),
       COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + latencySample + `), 0),
       COALESCE(SUM(` + censoredTTFT + `), 0),
       COUNT(` + censoredTTFT + `),
       COUNT(*) FILTER (WHERE ` + ttftCensoredRow + `)`

// businessTTFTPercentileCols are the P50, P90 and the mean of the censored TTFT
// samples, in that order. They are read only where a grouped percentile is
// affordable (one row of the summary, one day of the activity series): a
// percentile over many groups sorts every sample, which the pivot avoids by
// reporting the additive mean (businessPivot's ttft_ms).
const businessTTFTPercentileCols = `percentile_cont(0.50) WITHIN GROUP (ORDER BY ` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       percentile_cont(0.90) WITHIN GROUP (ORDER BY ` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `),
       AVG(` + censoredTTFT + `) FILTER (WHERE ` + ttftSample + `)`

// businessMetrics are the additive primitives of one row group and the figures
// derived from them. Every field is summed; the methods divide the sums, so a
// group's figures and its parent's stay consistent.
type businessMetrics struct {
	requests      int64
	input         int64
	cacheCreation int64
	cacheRead     int64
	output        int64
	cost          float64

	usageRequests int64
	decodeTokens  int64
	decodeMs      int64
	ttftSumMs     float64
	ttftSamples   int64
	ttftCensored  int64
}

// dest is the scan destination of businessMetricSumCols, in its order.
func (m *businessMetrics) dest() []any {
	return []any{
		&m.requests, &m.input, &m.cacheCreation, &m.cacheRead, &m.output, &m.cost,
		&m.usageRequests, &m.decodeTokens, &m.decodeMs,
		&m.ttftSumMs, &m.ttftSamples, &m.ttftCensored,
	}
}

// add folds another group in; the sums are the only state, so the order of the
// additions never changes a figure.
func (m *businessMetrics) add(o businessMetrics) {
	m.requests += o.requests
	m.input += o.input
	m.cacheCreation += o.cacheCreation
	m.cacheRead += o.cacheRead
	m.output += o.output
	m.cost += o.cost
	m.usageRequests += o.usageRequests
	m.decodeTokens += o.decodeTokens
	m.decodeMs += o.decodeMs
	m.ttftSumMs += o.ttftSumMs
	m.ttftSamples += o.ttftSamples
	m.ttftCensored += o.ttftCensored
}

// promptTokens is the whole input.
func (m businessMetrics) promptTokens() int64 { return m.input + m.cacheCreation + m.cacheRead }

// totalTokens is prompt plus generation.
func (m businessMetrics) totalTokens() int64 { return m.promptTokens() + m.output }

// newInputTokens is the input the model had to read: uncached input and cache
// writes.
func (m businessMetrics) newInputTokens() int64 { return m.input + m.cacheCreation }

// contextReuseRate is cache reads over the whole input, null without input.
func (m businessMetrics) contextReuseRate() *float64 {
	return businessRatio(m.cacheRead, m.promptTokens())
}

// isl is the mean prompt tokens per request that reported usage.
func (m businessMetrics) isl() *float64 { return businessRatio(m.promptTokens(), m.usageRequests) }

// osl is the mean output tokens per request that reported usage.
func (m businessMetrics) osl() *float64 { return businessRatio(m.output, m.usageRequests) }

// ttftMs is the mean censored TTFT of the samples, null without one.
func (m businessMetrics) ttftMs() *float64 {
	if m.ttftSamples <= 0 {
		return nil
	}
	v := m.ttftSumMs / float64(m.ttftSamples)
	return &v
}

// outputTPS is the token-weighted output rate: output tokens per second of
// decoding, over the latencySample rows, null without a decode millisecond.
func (m businessMetrics) outputTPS() *float64 {
	if m.decodeMs <= 0 {
		return nil
	}
	v := float64(m.decodeTokens) * 1000 / float64(m.decodeMs)
	return &v
}

// costPerMillionTokens is the mean price of a million tokens, null without
// tokens.
func (m businessMetrics) costPerMillionTokens() *float64 {
	if t := m.totalTokens(); t > 0 {
		v := m.cost * 1e6 / float64(t)
		return &v
	}
	return nil
}
