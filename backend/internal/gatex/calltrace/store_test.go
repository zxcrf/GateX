package calltrace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestStoreIsNativeUserInScopeSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = db.Close() }()

	st := NewStore(db)
	ctx := context.Background()

	// Invalid scope without leading '/' rejects without querying DB.
	ok, err := st.IsNativeUserInScope(ctx, 10, "1/5/")
	if err != nil || ok {
		t.Fatalf("expected (false, nil) for invalid scope, got (%v, %v)", ok, err)
	}

	// Trailing slash is normalized; deleted_at is NOT filtered; upstream admin exclusion is enforced.
	mock.ExpectQuery(`SELECT EXISTS`).
		WithArgs(int64(42), "/1/5/").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	ok, err = st.IsNativeUserInScope(ctx, 42, "/1/5")
	if err != nil || !ok {
		t.Fatalf("expected (true, nil), got (%v, %v)", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations failed: %v", err)
	}
}

func TestStoreGetByRequestIDStripsClientPrefixAndSettings(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = db.Close() }()

	st := NewStore(db)
	ctx := context.Background()

	rec := TraceRecord{RequestID: "abc-123", NativeUserID: 7, StatusCode: 200}
	raw, _ := json.Marshal(rec)
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT trace_json, created_at FROM gatex_call_traces WHERE request_id = \$1`).
		WithArgs("abc-123").
		WillReturnRows(sqlmock.NewRows([]string{"trace_json", "created_at"}).AddRow(raw, now))

	got, err := st.GetByRequestID(ctx, "client:abc-123")
	if err != nil || got.RequestID != "abc-123" {
		t.Fatalf("expected decoded trace abc-123, got %+v err=%v", got, err)
	}

	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs(SamplingSettingKey).
		WillReturnError(sql.ErrNoRows)

	mode, found, err := st.GetSamplingMode(ctx)
	if err != nil || found || mode != "" {
		t.Fatalf("expected ('', false, nil) on missing row, got (%q, %v, %v)", mode, found, err)
	}

	mock.ExpectExec(`INSERT INTO settings`).
		WithArgs(SamplingSettingKey, "all").
		WillReturnResult(sqlmock.NewResult(1, 1))

	if err := st.SetSamplingMode(ctx, SamplingAll); err != nil {
		t.Fatalf("SetSamplingMode failed: %v", err)
	}

	mock.ExpectQuery(`SELECT trace_json, created_at FROM gatex_call_traces WHERE request_id = \$1`).
		WithArgs("missing").
		WillReturnError(sql.ErrNoRows)

	if _, err := st.GetByRequestID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations failed: %v", err)
	}
}
