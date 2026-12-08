package repository

import (
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// GateX-owned: the model filter predicate of the usage_logs queries
// (appendUsageLogModelWhereCondition / appendUsageLogModelQueryFilter, two
// GATEX-HOOK lines), placeholder $n.
//
// For usagestats.ModelSourceGatexAnyName it matches the requested name, or a
// call on the GateX public group served as that model (usage_logs.model there
// is the standard model a catalog alias rewrote the call to). Other groups keep
// the requested name only: their stored model is the channel-mapped one, which
// the user's own usage view does not show. Every other source is upstream's
// `dimension = $n`. Columns are unqualified, as in the queries it is spliced
// into (FROM usage_logs without an alias).
func usageLogModelFilterPredicate(source string, n int) string {
	if source == usagestats.ModelSourceGatexAnyName {
		return fmt.Sprintf("(%s = $%d OR (%s = $%d AND group_id = (SELECT pg.group_id FROM gatex_public_gateway pg WHERE pg.id = 1)))",
			resolveModelDimensionExpression(usagestats.ModelSourceRequested), n, rawUsageLogModelColumn, n)
	}
	return fmt.Sprintf("%s = $%d", resolveModelDimensionExpression(source), n)
}
