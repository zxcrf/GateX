package repository

// Tests of the GateX model filter predicate (GateX-owned file): the user's own
// usage list and stats with usagestats.ModelSourceGatexAnyName.

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// gatexAnyName is the predicate for placeholder $n, as a regular expression.
func gatexAnyName(n string) string {
	return `\(COALESCE\(NULLIF\(TRIM\(requested_model\), ''\), model\) = \$` + n +
		` OR \(model = \$` + n + ` AND group_id = \(SELECT pg\.group_id FROM gatex_public_gateway pg WHERE pg\.id = 1\)\)\)`
}

func TestGatexModelFilterPredicate(t *testing.T) {
	require.Equal(t, "COALESCE(NULLIF(TRIM(requested_model), ''), model) = $4", usageLogModelFilterPredicate(usagestats.ModelSourceRequested, 4),
		"upstream's sources are unchanged")
	require.Equal(t, "COALESCE(NULLIF(TRIM(upstream_model), ''), model) = $1", usageLogModelFilterPredicate(usagestats.ModelSourceUpstream, 1))
	require.Regexp(t, "^"+gatexAnyName("2")+"$", usageLogModelFilterPredicate(usagestats.ModelSourceGatexAnyName, 2))
	require.Equal(t, usagestats.ModelSourceRequested, usagestats.NormalizeModelSource(usagestats.ModelSourceGatexAnyName),
		"a filter source only: grouping reads the requested model")
}

func TestGatexUsageListWithAnyNameModelFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	// A user's own list: the exact total first, then the page.
	filters := usagestats.UsageLogFilters{UserID: 42, Model: "glm-5.3", ModelFilterSource: usagestats.ModelSourceGatexAnyName}
	where := "FROM usage_logs WHERE user_id = \\$1 AND " + gatexAnyName("2")
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) "+where+"$").
		WithArgs(int64(42), "glm-5.3").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("SELECT .* "+where+" ORDER BY id DESC LIMIT \\$3 OFFSET \\$4").
		WithArgs(int64(42), "glm-5.3", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, page, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.NotNil(t, page)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGatexUsageStatsWithAnyNameModelFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	filters := usagestats.UsageLogFilters{UserID: 42, Model: "GLM-5.3", ModelFilterSource: usagestats.ModelSourceGatexAnyName}
	mock.ExpectQuery("(?s)FROM usage_logs\\s+WHERE user_id = \\$1 AND "+gatexAnyName("2")+".*GROUP BY GROUPING SETS").
		WithArgs(int64(42), "GLM-5.3").
		WillReturnRows(sqlmock.NewRows([]string{
			"inbound_grouped", "upstream_grouped", "inbound_endpoint", "upstream_endpoint", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "cost", "actual_cost", "account_cost", "avg_duration_ms",
		}).AddRow(1, 1, nil, nil, int64(3), int64(2), int64(3), int64(1), int64(3), 1.2, 1.0, 1.2, 20.0))

	stats, err := repo.GetStatsWithFilters(context.Background(), filters)
	require.NoError(t, err)
	require.Equal(t, int64(3), stats.TotalRequests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGatexUsageTrendWithAnyNameModelFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	filters := usagestats.UsageLogFilters{Model: "glm-5.3", ModelFilterSource: usagestats.ModelSourceGatexAnyName}
	mock.ExpectQuery("AND "+gatexAnyName("3")).
		WithArgs(start, end, "glm-5.3").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}))

	trend, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "day", filters)
	require.NoError(t, err)
	require.Empty(t, trend)
	require.NoError(t, mock.ExpectationsWereMet())
}
