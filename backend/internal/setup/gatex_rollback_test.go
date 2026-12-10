//go:build unit

package setup

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// When the GateX step fails, the transaction is rolled back and never committed.
func TestGatexBootstrapAdminRollsBackWhenGatexStepFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	expectAdminBootstrapCounts(mock, 0, 0)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO gatex_gateway_users")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), service.RoleAdmin, sqlmock.AnyArg(),
			sqlmock.AnyArg(), service.StatusActive, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT 1 FROM gatex_users")).WillReturnRows(sqlmock.NewRows([]string{"x"}))
	mock.ExpectQuery(regexp.QuoteMeta("nextval(pg_get_serial_sequence('teams'")).
		WillReturnError(errors.New("boom"))
	mock.ExpectRollback()

	created, _, err := bootstrapAdminUser(context.Background(), db, &SetupConfig{})
	if err == nil || created {
		t.Fatalf("bootstrapAdminUser() = (%v, %v), want error and not created", created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expected rollback and no commit: %v", err)
	}
}
