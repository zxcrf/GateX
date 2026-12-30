package rollup

import "strings"

// additiveColumnNames are the 18 fully additive atomic columns, in the one order
// both fact tables, the source aggregation and the compaction use.
var additiveColumnNames = []string{
	"requests",
	"input_tokens",
	"cache_creation_tokens",
	"cache_read_tokens",
	"output_tokens",
	"actual_cost",
	"total_cost",
	"account_cost",
	"usage_requests",
	"decode_tokens",
	"decode_ms",
	"ttft_sum_ms",
	"ttft_samples",
	"ttft_censored",
	"ttft_le_1000_count",
	"ttft_gt_3000_count",
	"duration_sum_ms",
	"duration_samples",
}

// additiveColumns is the INSERT column list.
var additiveColumns = strings.Join(additiveColumnNames, ", ")

// additiveList prefixes every column with a relation alias (h.requests, …).
func additiveList(prefix string) string {
	parts := make([]string, len(additiveColumnNames))
	for i, c := range additiveColumnNames {
		parts[i] = prefix + "." + c
	}
	return strings.Join(parts, ", ")
}

// additiveRow is the ROW(...) constructor of the additive columns of a relation
// alias, the left side of the differential comparison.
func additiveRow(prefix string) string { return "ROW(" + additiveList(prefix) + ")" }

// changedRow is the differential predicate of one row group: the stored figures
// differ from the new ones. IS DISTINCT FROM (not <>) so a NULL can never make a
// changed row look unchanged.
func changedRow(target, other string) string {
	return additiveRow(target) + " IS DISTINCT FROM " + additiveRow(other)
}

// additiveAssignments is the SET list of the upsert.
func additiveAssignments() string {
	parts := make([]string, len(additiveColumnNames))
	for i, c := range additiveColumnNames {
		parts[i] = c + " = EXCLUDED." + c
	}
	return strings.Join(parts, ",\n         ")
}

// beforeCTE reports how many of the new row groups already exist and how
// many of those the upsert will actually rewrite. It reads the target table in
// the same snapshot the upsert sees (a plain CTE beside a data-modifying one),
// so the counts are exactly what the write does — no post-hoc statistics.
func beforeCTE(target, keyColumns string) string {
	return `before AS (
  SELECT COUNT(*) AS existing, COUNT(*) FILTER (WHERE changed) AS updated
    FROM (SELECT ` + changedRow("a", "h") + ` AS changed
            FROM agg a JOIN ` + target + ` h USING (` + keyColumns + `)) s
), `
}
