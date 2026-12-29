package usage

// The usage_logs predicates the rollup engine (#179) shares with the dashboard
// and the operations report. They live here, not in the engine, so a token, a
// latency sample or a cost cannot be counted one way in the summary and another
// way in the raw report. Every fragment refers to a usage_logs row aliased `ul`,
// exactly as dashboard.go writes it.

const (
	// RollupHasUsage is hasUsage: the upstream reported usage for the request.
	RollupHasUsage = hasUsage
	// RollupCensoredTTFT is censoredTTFT: the row's right-censored first-token
	// time (duration when a stream ended without a first token).
	RollupCensoredTTFT = censoredTTFT
	// RollupTTFTCensoredRow marks a row whose TTFT is its duration.
	RollupTTFTCensoredRow = ttftCensoredRow
	// RollupActualCost is businessCostSum: the actual cost of the rows that
	// paid one.
	RollupActualCost = businessCostSum
)

// RollupLatencySample is latencySample (a variable, it embeds the TPOT minimum
// output): the rows that carry a decode sample.
var RollupLatencySample = latencySample

// RollupAccountCost is the account-rate cost the dashboard model stats read:
// SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)).
const RollupAccountCost = `COALESCE(SUM(COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)), 0)`
