package repository

import (
	"context"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListDashboardModels returns the models with traffic in the filter's window and scope (platform, group): the
// successful requests of usage_logs and the failed requests of ops_error_logs, each keyed by the same model the
// dashboard's model filter matches (opsUsageModelExpr / opsErrorModelExpr), so that every option, once picked,
// selects the rows it was counted from. A model that only failed in the window is listed too.
// The filter's own Model is not applied.
func (r *opsRepository) ListDashboardModels(ctx context.Context, filter *service.OpsDashboardFilter, limit int) ([]*service.OpsDashboardModel, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if filter == nil {
		return nil, fmt.Errorf("nil filter")
	}
	if filter.StartTime.IsZero() || filter.EndTime.IsZero() {
		return nil, fmt.Errorf("start_time/end_time required")
	}
	if limit <= 0 {
		limit = 200
	}

	scope := *filter
	scope.Model = ""
	q, args := buildDashboardModelsQuery(&scope, limit)

	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	models := make([]*service.OpsDashboardModel, 0, 16)
	for rows.Next() {
		var item service.OpsDashboardModel
		if err := rows.Scan(&item.Model, &item.RequestCount); err != nil {
			return nil, err
		}
		models = append(models, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return models, nil
}

func buildDashboardModelsQuery(filter *service.OpsDashboardFilter, limit int) (string, []any) {
	start := filter.StartTime.UTC()
	end := filter.EndTime.UTC()
	usageJoin, usageWhere, usageArgs, next := buildUsageWhere(filter, start, end, 1)
	errorWhere, errorArgs, next := buildErrorWhere(filter, start, end, next)

	q := `
SELECT model, SUM(request_count)::bigint AS request_count
FROM (
  SELECT ` + opsUsageModelExpr + ` AS model, COUNT(*) AS request_count
  FROM usage_logs ul
  ` + usageJoin + `
  ` + usageWhere + `
  GROUP BY 1
  UNION ALL
  SELECT ` + opsErrorModelExpr + ` AS model, COUNT(*) AS request_count
  FROM ops_error_logs
  ` + errorWhere + `
    AND COALESCE(status_code, 0) >= 400
  GROUP BY 1
) t
WHERE COALESCE(model, '') <> ''
GROUP BY model
ORDER BY request_count DESC, model ASC
LIMIT ` + fmt.Sprintf("$%d", next)

	args := append(usageArgs, errorArgs...)
	args = append(args, limit)
	return q, args
}
