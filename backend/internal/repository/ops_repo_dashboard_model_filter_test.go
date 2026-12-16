//go:build unit

package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var modelFilterTestStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func modelFilterTestFilter(model string) *service.OpsDashboardFilter {
	gid := int64(7)
	return &service.OpsDashboardFilter{
		StartTime: modelFilterTestStart,
		EndTime:   modelFilterTestStart.Add(time.Hour),
		Platform:  "OpenAI",
		GroupID:   &gid,
		Model:     model,
	}
}

// Without a model (blank included) the WHERE clauses are exactly what they were before the model filter existed.
func TestOpsBuildWhere_NoModelUnchanged(t *testing.T) {
	for _, model := range []string{"", "   "} {
		f := modelFilterTestFilter(model)
		start, end := f.StartTime, f.EndTime

		join, where, args, next := buildUsageWhere(f, start, end, 1)
		require.Equal(t, "LEFT JOIN groups g ON g.id = ul.group_id LEFT JOIN accounts a ON a.id = ul.account_id", join)
		require.Equal(t, "WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.group_id = $3 AND COALESCE(NULLIF(g.platform,''), a.platform) = $4", where)
		require.Equal(t, []any{start, end, int64(7), "openai"}, args)
		require.Equal(t, 5, next)

		errWhere, errArgs, errNext := buildErrorWhere(f, start, end, next)
		require.Equal(t, "WHERE created_at >= $5 AND created_at < $6 AND is_count_tokens = FALSE AND group_id = $7 AND platform = $8", errWhere)
		require.Equal(t, []any{start, end, int64(7), "openai"}, errArgs)
		require.Equal(t, 9, errNext)
	}
}

func TestOpsBuildWhere_ModelFilter(t *testing.T) {
	f := modelFilterTestFilter("  gpt-4o  ")
	start, end := f.StartTime, f.EndTime

	_, where, args, next := buildUsageWhere(f, start, end, 1)
	require.Contains(t, where, " AND COALESCE(NULLIF(TRIM(ul.requested_model), ''), ul.model) = $5")
	require.Equal(t, "gpt-4o", args[len(args)-1])
	require.Equal(t, 6, next)

	errWhere, errArgs, errNext := buildErrorWhere(f, start, end, next)
	require.Contains(t, errWhere, " AND COALESCE(requested_model, model, '') = $10")
	require.Equal(t, "gpt-4o", errArgs[len(errArgs)-1])
	require.Equal(t, 11, errNext)
}

// The pre-aggregated tables have no model: a model-filtered overview reads the raw logs whatever mode is asked.
func TestOpsGetDashboardOverview_ModelFilterForcesRaw(t *testing.T) {
	for _, mode := range []service.OpsQueryMode{service.OpsQueryModePreagg, service.OpsQueryModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := &opsRepository{db: db}
			f := modelFilterTestFilter("gpt-4o")
			// A window with full hours, so preagg would read ops_metrics_hourly first.
			f.StartTime = modelFilterTestStart
			f.EndTime = modelFilterTestStart.Add(6 * time.Hour)
			f.QueryMode = mode

			stop := errors.New("stop after the first query")
			mock.ExpectQuery(`FROM usage_logs ul[\s\S]*COALESCE\(NULLIF\(TRIM\(ul\.requested_model\), ''\), ul\.model\) = \$5`).
				WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", "gpt-4o").
				WillReturnError(stop)

			_, err := repo.GetDashboardOverview(context.Background(), f)
			require.ErrorIs(t, err, stop)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A model-filtered throughput trend leaves out the platform / group drilldowns, which are not narrowed by model.
func TestOpsGetThroughputTrend_ModelFilterSkipsDrilldown(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	f := modelFilterTestFilter("gpt-4o")
	f.GroupID = nil

	mock.ExpectQuery(`WITH usage_buckets AS`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "openai", "gpt-4o", sqlmock.AnyArg(), sqlmock.AnyArg(), "openai", "gpt-4o").
		WillReturnRows(sqlmock.NewRows([]string{"bucket", "request_count", "token_consumed", "switch_count"}))

	resp, err := repo.GetThroughputTrend(context.Background(), f, 60)
	require.NoError(t, err)
	require.Nil(t, resp.TopGroups)
	require.Nil(t, resp.ByPlatform)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsGetErrorTrendAndDistribution_ModelFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	f := modelFilterTestFilter("gpt-4o")

	mock.ExpectQuery(regexp.QuoteMeta("COALESCE(requested_model, model, '') = $5")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", "gpt-4o").
		WillReturnRows(sqlmock.NewRows([]string{"bucket", "a", "b", "c", "d", "e", "f"}))
	_, err := repo.GetErrorTrend(context.Background(), f, 60)
	require.NoError(t, err)

	mock.ExpectQuery(regexp.QuoteMeta("COALESCE(requested_model, model, '') = $5")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", "gpt-4o").
		WillReturnRows(sqlmock.NewRows([]string{"status_code", "total", "sla", "business_limited"}))
	_, err = repo.GetErrorDistribution(context.Background(), f)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsGetLatencyHistogram_ModelFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}

	mock.ExpectQuery(regexp.QuoteMeta("COALESCE(NULLIF(TRIM(ul.requested_model), ''), ul.model) = $5")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", "gpt-4o").
		WillReturnRows(sqlmock.NewRows([]string{"range", "count", "ord"}))
	_, err := repo.GetLatencyHistogram(context.Background(), modelFilterTestFilter("gpt-4o"))
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The model options: both sides keyed by the filter's own basis, the filter's model ignored, the limit bound last.
func TestOpsListDashboardModels(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}

	mock.ExpectQuery(`SELECT COALESCE\(NULLIF\(TRIM\(ul\.requested_model\), ''\), ul\.model\) AS model[\s\S]*SELECT COALESCE\(requested_model, model, ''\) AS model[\s\S]*LIMIT \$9`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", sqlmock.AnyArg(), sqlmock.AnyArg(), int64(7), "openai", 50).
		WillReturnRows(sqlmock.NewRows([]string{"model", "request_count"}).AddRow("gpt-4o", int64(12)).AddRow("claude-x", int64(3)))

	models, err := repo.ListDashboardModels(context.Background(), modelFilterTestFilter("ignored"), 50)
	require.NoError(t, err)
	require.Equal(t, []*service.OpsDashboardModel{{Model: "gpt-4o", RequestCount: 12}, {Model: "claude-x", RequestCount: 3}}, models)
	require.NoError(t, mock.ExpectationsWereMet())
}
