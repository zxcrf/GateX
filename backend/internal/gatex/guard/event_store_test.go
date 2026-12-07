//go:build unit

package guard_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// newMockStore is the DAO over a sqlmock pool: the SQL is asserted, no database
// is needed.
func newMockStore(t *testing.T) (*guard.Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return guard.New(db), mock
}

// The user-id set is one ANY(...) parameter, and it replaces the single-value
// condition instead of narrowing it: the WHERE clause is matched exactly, so a
// stray "user_id = $N" beside it would fail the expectation.
func TestListEventsUserIDsUseAny(t *testing.T) {
	st, mock := newMockStore(t)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM gatex_guard_events WHERE user_id = ANY\(\$1\)`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT .* FROM gatex_guard_events WHERE user_id = ANY\(\$1\) ORDER BY created_at DESC, id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs(sqlmock.AnyArg(), 20, 0).
		WillReturnRows(sqlmock.NewRows(nil))

	_, _, err := st.ListEvents(context.Background(), guard.EventFilter{UserIDs: []int64{3, 4}}, guard.Page{Limit: 20})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Without UserIDs the single-value condition is unchanged.
func TestListEventsUserIDStaysSingle(t *testing.T) {
	st, mock := newMockStore(t)
	userID := int64(7)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM gatex_guard_events WHERE user_id = \$1`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT .* FROM gatex_guard_events WHERE user_id = \$1 ORDER BY created_at DESC, id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs(userID, 20, 0).
		WillReturnRows(sqlmock.NewRows(nil))

	_, _, err := st.ListEvents(context.Background(), guard.EventFilter{UserID: &userID}, guard.Page{Limit: 20})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
