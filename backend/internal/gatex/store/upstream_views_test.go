//go:build unit

package store_test

import (
	"context"
	"database/sql/driver"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// The two constants below mirror the production ones. They are duplicated on
// purpose: these tests assert the whole statement, so a change to the column list
// or to the masking rule has to be acknowledged here.
const (
	testMaskedKeyExpr = `CASE WHEN length(btrim(k.key)) >= 24 THEN left(btrim(k.key), 4) || '****' || right(btrim(k.key), 4)
     WHEN length(btrim(k.key)) >= 12 THEN left(btrim(k.key), 4) || '****'
     ELSE '****' END`
	testKeySummaryCols = `k.id, k.name, ` + testMaskedKeyExpr + `, k.user_id, k.group_id, k.deleted_at IS NOT NULL`
)

// newMockStore is the DAO over a sqlmock pool: the SQL is asserted, no database
// is needed.
func newMockStore(t *testing.T) (*store.Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return store.New(db), mock
}

// expectQuery asserts the statement verbatim: the $N numbering of SearchKeys is
// computed from len(args), so a shifted placeholder must fail here rather than at
// runtime.
func expectQuery(mock sqlmock.Sqlmock, q string, args ...driver.Value) *sqlmock.ExpectedQuery {
	return mock.ExpectQuery(regexp.QuoteMeta(q)).WithArgs(args...)
}

// A query with no owner filter numbers the name, the masked value and the limit
// $1, $2, $3.
func TestSearchKeysQueryOnly(t *testing.T) {
	st, mock := newMockStore(t)
	expectQuery(mock,
		`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.deleted_at IS NULL AND (k.name ILIKE $1 ESCAPE '\' OR `+
			testMaskedKeyExpr+` LIKE $2 ESCAPE '\') ORDER BY k.id DESC LIMIT $3`,
		"%q%", "q%", 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "key_prefix", "user_id", "group_id", "deleted"}).
			AddRow(4, "prod", "sk-l****cdef", 11, nil, false))

	keys, err := st.SearchKeys(context.Background(), store.KeySearchFilter{Query: "q"}, 20)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, "sk-l****cdef", keys[0].KeyPrefix)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The owner filter takes the next placeholder, so the limit moves to $4.
func TestSearchKeysQueryAndOwners(t *testing.T) {
	st, mock := newMockStore(t)
	expectQuery(mock,
		`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.deleted_at IS NULL AND (k.name ILIKE $1 ESCAPE '\' OR `+
			testMaskedKeyExpr+` LIKE $2 ESCAPE '\') AND k.user_id = ANY($3::bigint[]) ORDER BY k.id DESC LIMIT $4`,
		"%q%", "q%", sqlmock.AnyArg(), 20).
		WillReturnRows(sqlmock.NewRows(nil))

	_, err := st.SearchKeys(context.Background(), store.KeySearchFilter{Query: "q", NativeUserIDs: []int64{7, 8}}, 20)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// An all-digit query adds the id condition as $3 and pushes the limit to $4.
func TestSearchKeysNumericQueryAddsID(t *testing.T) {
	st, mock := newMockStore(t)
	expectQuery(mock,
		`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.deleted_at IS NULL AND (k.name ILIKE $1 ESCAPE '\' OR `+
			testMaskedKeyExpr+` LIKE $2 ESCAPE '\' OR k.id = $3) ORDER BY k.id DESC LIMIT $4`,
		"%42%", "42%", int64(42), 20).
		WillReturnRows(sqlmock.NewRows(nil))

	_, err := st.SearchKeys(context.Background(), store.KeySearchFilter{Query: "42"}, 20)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// An explicit KeyID matches that one id and, unlike every other search, also a
// soft-deleted row: the audit filter has to confirm a key the audit rows still
// reference. The predicate is the first one, so the limit is $2.
func TestSearchKeysKeyIDIncludesDeleted(t *testing.T) {
	st, mock := newMockStore(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.id = $1 ORDER BY k.id DESC LIMIT $2`)).
		WithArgs(int64(42), 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "key_prefix", "user_id", "group_id", "deleted"}).
			AddRow(42, "gone", "sk-g****done", 11, nil, true))

	keys, err := st.SearchKeys(context.Background(), store.KeySearchFilter{KeyID: 42}, 20)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.True(t, keys[0].Deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The exact id is ANDed with a search and an owner filter, and still drops the
// deleted_at condition.
func TestSearchKeysKeyIDAndOwnersOmitsDeletedFilter(t *testing.T) {
	st, mock := newMockStore(t)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.id = $1 AND (k.name ILIKE $2 ESCAPE '\' OR `+
		testMaskedKeyExpr+` LIKE $3 ESCAPE '\') AND k.user_id = ANY($4::bigint[]) ORDER BY k.id DESC LIMIT $5`)).
		WithArgs(int64(42), "%q%", "q%", sqlmock.AnyArg(), 20).
		WillReturnRows(sqlmock.NewRows(nil))

	_, err := st.SearchKeys(context.Background(), store.KeySearchFilter{KeyID: 42, Query: "q", NativeUserIDs: []int64{7, 8}}, 20)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// An empty id list is answered without a statement: an ANY(...) over nothing
// would be a wasted round trip.
func TestKeySummariesByIDsEmptySendsNoQuery(t *testing.T) {
	st, mock := newMockStore(t)

	got, err := st.KeySummariesByIDs(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, got)
	require.NotNil(t, got, "an empty result is an empty map, not nil")
	require.NoError(t, mock.ExpectationsWereMet())
}

// A non-empty id list is one ANY(...) parameter.
func TestKeySummariesByIDsUsesAny(t *testing.T) {
	st, mock := newMockStore(t)
	expectQuery(mock,
		`SELECT `+testKeySummaryCols+` FROM api_keys k WHERE k.id = ANY($1::bigint[])`,
		sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "key_prefix", "user_id", "group_id", "deleted"}).
			AddRow(4, "prod", "sk-l****cdef", 11, nil, false).
			AddRow(3, "old", "sk-o****gone", 11, nil, true))

	got, err := st.KeySummariesByIDs(context.Background(), []int64{4, 3})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.True(t, got[3].Deleted)
	require.Equal(t, "sk-l****cdef", got[4].KeyPrefix)
	require.NoError(t, mock.ExpectationsWereMet())
}
