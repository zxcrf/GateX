//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// The error distribution groups by the status the client got (as 调用明细 and
// the error trend do) and splits each group by the upstream status behind it.
func TestOpsRepositoryGetErrorDistribution_GroupsByClientStatus(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	start := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta("COALESCE(status_code, 0) AS status_code,\n  COALESCE(upstream_status_code, 0) AS upstream_status_code,") +
		`(?s).*` + regexp.QuoteMeta("GROUP BY 1, 2")).
		WillReturnRows(sqlmock.NewRows([]string{"status_code", "upstream_status_code", "total", "sla", "business_limited"}).
			AddRow(502, 400, int64(3), int64(3), int64(0)).
			AddRow(429, 0, int64(4), int64(1), int64(3)).
			AddRow(502, 503, int64(2), int64(2), int64(0)).
			AddRow(502, 0, int64(1), int64(1), int64(0)))

	out, err := repo.GetErrorDistribution(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, int64(10), out.Total)
	require.Len(t, out.Items, 2)

	first := out.Items[0]
	require.Equal(t, 502, first.StatusCode)
	require.Equal(t, int64(6), first.Total)
	require.Equal(t, int64(6), first.SLA)
	require.Equal(t, int64(0), first.BusinessLimited)
	require.Len(t, first.UpstreamStatusCodes, 3)
	require.Equal(t, 400, first.UpstreamStatusCodes[0].UpstreamStatusCode)
	require.Equal(t, int64(3), first.UpstreamStatusCodes[0].Total)
	require.Equal(t, 503, first.UpstreamStatusCodes[1].UpstreamStatusCode)
	require.Equal(t, int64(2), first.UpstreamStatusCodes[1].Total)
	require.Equal(t, 0, first.UpstreamStatusCodes[2].UpstreamStatusCode)

	second := out.Items[1]
	require.Equal(t, 429, second.StatusCode)
	require.Equal(t, int64(4), second.Total)
	require.Equal(t, int64(1), second.SLA)
	require.Equal(t, int64(3), second.BusinessLimited)
	require.Len(t, second.UpstreamStatusCodes, 1)
	require.Equal(t, 0, second.UpstreamStatusCodes[0].UpstreamStatusCode)
}

func TestOpsRepositoryGetErrorDistribution_KeepsTopTwentyClientStatuses(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	start := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)

	rows := sqlmock.NewRows([]string{"status_code", "upstream_status_code", "total", "sla", "business_limited"})
	for code := 400; code < 425; code++ {
		rows.AddRow(code, 0, int64(code), int64(code), int64(0))
	}
	mock.ExpectQuery(regexp.QuoteMeta("GROUP BY 1, 2")).WillReturnRows(rows)

	out, err := repo.GetErrorDistribution(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: start.Add(time.Hour)})
	require.NoError(t, err)
	require.Len(t, out.Items, 20)
	require.Equal(t, 424, out.Items[0].StatusCode)
	require.Equal(t, 405, out.Items[19].StatusCode)
	var sum int64
	for _, item := range out.Items {
		sum += item.Total
	}
	require.Equal(t, sum, out.Total)
}
