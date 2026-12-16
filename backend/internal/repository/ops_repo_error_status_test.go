//go:build unit

package repository

import (
	"context"
	"database/sql/driver"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// The error list shows, sorts by and filters on the status the client got;
// only a provider-health list with recovered upstream rows goes by the
// upstream status first.
func TestOpsErrorListStatusExpr(t *testing.T) {
	const client = "COALESCE(e.status_code, 0)"
	const upstream = "COALESCE(e.upstream_status_code, e.status_code, 0)"
	for _, tc := range []struct {
		name   string
		filter *service.OpsErrorLogFilter
		want   string
	}{
		{name: "nil filter", filter: nil, want: client},
		{name: "default", filter: &service.OpsErrorLogFilter{}, want: client},
		{name: "upstream phase without recovered rows", filter: &service.OpsErrorLogFilter{Phase: "upstream"}, want: client},
		{name: "recovered flag on a non-provider phase", filter: &service.OpsErrorLogFilter{Phase: "request", IncludeRecoveredUpstream: true}, want: client},
		{name: "recovered flag with a mixed phase set", filter: &service.OpsErrorLogFilter{ErrorPhasesAny: []string{"upstream", "request"}, IncludeRecoveredUpstream: true}, want: client},
		{name: "recovered upstream phase", filter: &service.OpsErrorLogFilter{Phase: "upstream", IncludeRecoveredUpstream: true}, want: upstream},
		{name: "recovered provider-health phases", filter: &service.OpsErrorLogFilter{ErrorPhasesAny: []string{"upstream", "account_auth"}, IncludeRecoveredUpstream: true}, want: upstream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, opsErrorListStatusExpr(tc.filter))
		})
	}
}

func TestBuildOpsErrorLogsWhere_StatusCodesUseListStatusExpr(t *testing.T) {
	where, _ := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{StatusCodes: []int{502}})
	require.Contains(t, where, "COALESCE(e.status_code, 0) = ANY($")
	require.NotContains(t, where, "upstream_status_code")

	whereOther, _ := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{StatusCodesOther: true})
	require.Contains(t, whereOther, "NOT (COALESCE(e.status_code, 0) = ANY($")
	require.NotContains(t, whereOther, "upstream_status_code")

	recovered := &service.OpsErrorLogFilter{
		ErrorPhasesAny:           []string{"upstream", "account_auth"},
		IncludeRecoveredUpstream: true,
		StatusCodes:              []int{400},
	}
	whereRecovered, _ := buildOpsErrorLogsWhere(recovered)
	require.Contains(t, whereRecovered, "COALESCE(e.upstream_status_code, e.status_code, 0) = ANY($")

	recovered.StatusCodes = nil
	recovered.StatusCodesOther = true
	whereRecoveredOther, _ := buildOpsErrorLogsWhere(recovered)
	require.Contains(t, whereRecoveredOther, "NOT (COALESCE(e.upstream_status_code, e.status_code, 0) = ANY($")
}

func TestOpsErrorLogsOrderBy_StatusCodeUsesListStatusExpr(t *testing.T) {
	require.Equal(t, "COALESCE(e.status_code, 0) ASC, e.id ASC",
		opsErrorLogsOrderBy(&service.OpsErrorLogFilter{SortBy: "status_code", SortOrder: "asc"}))
	require.Equal(t, "COALESCE(e.upstream_status_code, e.status_code, 0) DESC, e.id DESC",
		opsErrorLogsOrderBy(&service.OpsErrorLogFilter{SortBy: "status_code", Phase: "upstream", IncludeRecoveredUpstream: true}))
}

var opsErrorListColumns = []string{
	"id", "created_at", "error_phase", "error_type", "error_owner", "error_source", "severity",
	"status_code", "upstream_status_code", "platform", "model", "resolved", "resolved_at", "resolved_by_user_id",
	"resolved_by_email", "client_request_id", "request_id", "error_message", "user_id", "user_email",
	"api_key_id", "account_id", "account_name", "group_id", "group_name", "client_ip", "request_path",
	"stream", "inbound_endpoint", "upstream_endpoint", "requested_model", "upstream_model", "user_agent",
	"request_type", "api_key_name", "api_key_deleted_at",
}

func opsErrorListRow(id int64, createdAt time.Time, statusCode, upstreamStatusCode int) []driver.Value {
	return []driver.Value{
		id, createdAt, "upstream", "upstream_error", "provider", "upstream_http", "P1",
		statusCode, upstreamStatusCode, "openai", "gpt-5", false, nil, nil,
		"", "", "req-1", "upstream failed", nil, "",
		nil, int64(7), "acc", nil, "", nil, "/v1/chat/completions",
		false, "/v1/chat/completions", "/v1/responses", "gpt-5", "gpt-5", "ua",
		int64(1), "", nil,
	}
}

// A request the gateway answered 502 after the upstream said 400: the default
// list shows 502, finds it by status 502 and sorts by 502, and still carries the
// upstream 400 alongside.
func TestOpsRepositoryListErrorLogs_ClientStatusByDefault(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	created := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM ops_error_logs e WHERE .*` + regexp.QuoteMeta("COALESCE(e.status_code, 0) = ANY($")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("e.severity,\n  COALESCE(e.status_code, 0),\n  e.upstream_status_code,") +
		`(?s).*` + regexp.QuoteMeta("COALESCE(e.status_code, 0) = ANY($") +
		`.*` + regexp.QuoteMeta("ORDER BY COALESCE(e.status_code, 0) DESC, e.id DESC")).
		WillReturnRows(sqlmock.NewRows(opsErrorListColumns).AddRow(opsErrorListRow(1, created, 502, 400)...))

	out, err := repo.ListErrorLogs(context.Background(), &service.OpsErrorLogFilter{
		StatusCodes: []int{502},
		SortBy:      "status_code",
	})
	require.NoError(t, err)
	require.Equal(t, 1, out.Total)
	require.Len(t, out.Errors, 1)
	require.Equal(t, 502, out.Errors[0].StatusCode)
	require.NotNil(t, out.Errors[0].UpstreamStatusCode)
	require.Equal(t, 400, *out.Errors[0].UpstreamStatusCode)
	require.NoError(t, mock.ExpectationsWereMet())
}

// With the recovered-upstream filter (provider health) the list goes by the
// upstream status: the same request shows 400 and is found by 400.
func TestOpsRepositoryListErrorLogs_RecoveredUpstreamUsesUpstreamStatus(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	created := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	const upstreamExpr = "COALESCE(e.upstream_status_code, e.status_code, 0)"

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM ops_error_logs e WHERE .*` + regexp.QuoteMeta(upstreamExpr+" = ANY($")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("e.severity,\n  "+upstreamExpr+",\n  e.upstream_status_code,") +
		`(?s).*` + regexp.QuoteMeta(upstreamExpr+" = ANY($")).
		WillReturnRows(sqlmock.NewRows(opsErrorListColumns).AddRow(opsErrorListRow(1, created, 400, 400)...))

	out, err := repo.ListErrorLogs(context.Background(), &service.OpsErrorLogFilter{
		ErrorPhasesAny:           []string{"upstream", "account_auth"},
		IncludeRecoveredUpstream: true,
		StatusCodes:              []int{400},
	})
	require.NoError(t, err)
	require.Len(t, out.Errors, 1)
	require.Equal(t, 400, out.Errors[0].StatusCode)
	require.Equal(t, 400, *out.Errors[0].UpstreamStatusCode)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The detail's status_code is the client's; the upstream's is its own field.
func TestOpsRepositoryGetErrorLogByID_ClientAndUpstreamStatus(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &opsRepository{db: db}
	created := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)

	columns := []string{
		"id", "created_at", "error_phase", "error_type", "error_owner", "error_source", "severity",
		"status_code", "platform", "model", "resolved", "resolved_at", "resolved_by_user_id",
		"client_request_id", "request_id", "error_message", "error_body", "upstream_status_code",
		"upstream_error_message", "upstream_error_detail", "upstream_errors", "is_business_limited",
		"user_id", "user_email", "api_key_id", "account_id", "account_name", "group_id", "group_name",
		"client_ip", "request_path", "stream", "inbound_endpoint", "upstream_endpoint", "requested_model",
		"upstream_model", "request_type", "user_agent", "auth_latency_ms", "routing_latency_ms",
		"upstream_latency_ms", "response_latency_ms", "time_to_first_token_ms", "api_key_prefix",
		"api_key_name", "api_key_deleted_at",
	}
	row := []driver.Value{
		int64(9), created, "upstream", "upstream_error", "provider", "upstream_http", "P1",
		502, "openai", "gpt-5", false, nil, nil,
		"", "req-1", "upstream failed", "{}", 400,
		"bad request", "", "", false,
		nil, "", nil, int64(7), "acc", nil, "",
		nil, "/v1/chat/completions", false, "/v1/chat/completions", "/v1/responses", "gpt-5",
		"gpt-5", int64(1), "ua", nil, nil,
		nil, nil, nil, "",
		"", nil,
	}
	mock.ExpectQuery(regexp.QuoteMeta("e.severity,\n  COALESCE(e.status_code, 0),\n  COALESCE(e.platform, ''),")).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(row...))

	out, err := repo.GetErrorLogByID(context.Background(), 9)
	require.NoError(t, err)
	require.Equal(t, 502, out.StatusCode)
	require.NotNil(t, out.UpstreamStatusCode)
	require.Equal(t, 400, *out.UpstreamStatusCode)
	require.NoError(t, mock.ExpectationsWereMet())
}
