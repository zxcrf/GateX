//go:build unit

package providers

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeAccounts is upstream's admin service holding one account.
type fakeAccounts struct {
	acc     *service.Account
	updates []*service.UpdateAccountInput
	failAt  int // 1-based UpdateAccount call that fails; 0 none
}

func (f *fakeAccounts) CreateAccount(context.Context, *service.CreateAccountInput) (*service.Account, error) {
	return nil, errors.New("not used")
}

func (f *fakeAccounts) UpdateAccount(_ context.Context, id int64, in *service.UpdateAccountInput) (*service.Account, error) {
	f.updates = append(f.updates, in)
	if f.failAt == len(f.updates) {
		return nil, errors.New("upstream down")
	}
	return f.acc, nil
}

func (f *fakeAccounts) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	if f.acc == nil || f.acc.ID != id {
		return nil, service.ErrAccountNotFound
	}
	return f.acc, nil
}

func (f *fakeAccounts) GetAccountsByIDs(context.Context, []int64) ([]*service.Account, error) {
	return nil, errors.New("not used")
}

func (f *fakeAccounts) ListAccountsForSchedulerScoreFilter(context.Context, string, string, string, string, int64, string) ([]service.Account, error) {
	return nil, errors.New("not used")
}

func (f *fakeAccounts) DeleteAccount(context.Context, int64) error { return errors.New("not used") }

func (f *fakeAccounts) ClearAccountError(context.Context, int64) (*service.Account, error) {
	return f.acc, nil
}

func (f *fakeAccounts) SetAccountSchedulable(context.Context, int64, bool) (*service.Account, error) {
	return f.acc, nil
}

// fakeCatalog stands in for catalog.LockPublish and
// catalog.PublishedCodesOnAccount: it records the lock and what the codes
// were read through.
type fakeCatalog struct {
	db        *sql.DB
	published map[string]string
	locks     int
	inLock    bool
	readInTx  []bool
}

func (f *fakeCatalog) WithPublishLock(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	f.locks++
	f.inLock = true
	defer func() { f.inLock = false }()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (f *fakeCatalog) PublishedCodesOnAccount(_ context.Context, q catalog.Querier, _ int64) (map[string]string, error) {
	_, isTx := q.(*sql.Tx)
	f.readInTx = append(f.readInTx, isTx && f.inLock)
	return f.published, nil
}

var rowColumns = []string{"account_id", "kind", "vendor", "vendor_name", "models", "metrics_url", "region", "performance_tier", "ttft_p99_threshold_ms", "max_data_level", "created_at", "updated_at"}

const (
	selectRow       = `SELECT account_id, kind, vendor, vendor_name, models, metrics_url, region, performance_tier, ttft_p99_threshold_ms, max_data_level, created_at, updated_at FROM gatex_providers WHERE account_id = \$1$`
	selectRowLocked = `SELECT account_id, kind, vendor, vendor_name, models, metrics_url, region, performance_tier, ttft_p99_threshold_ms, max_data_level, created_at, updated_at FROM gatex_providers WHERE account_id = \$1 FOR UPDATE$`
	updateRowSQL    = `UPDATE gatex_providers SET vendor`
)

type editFixture struct {
	t       *testing.T
	mock    sqlmock.Sqlmock
	svc     *Service
	accs    *fakeAccounts
	cat     *fakeCatalog
	version time.Time
}

func newEditFixture(t *testing.T, published map[string]string) *editFixture {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	accs := &fakeAccounts{acc: &service.Account{ID: 7, Name: "ds", Platform: "deepseek", Type: service.AccountTypeAPIKey, Status: service.StatusActive,
		Credentials: map[string]any{"base_url": "https://api.deepseek.com", "api_key": "sk-old", "account_mode": "payg",
			"model_mapping": map[string]any{"deepseek-chat": "deepseek-chat"}}}}
	cat := &fakeCatalog{db: db, published: published}
	svc, err := New(db, accs, nil, cat, nil)
	require.NoError(t, err)
	return &editFixture{t: t, mock: mock, svc: svc, accs: accs, cat: cat, version: time.Date(2026, 11, 26, 10, 0, 0, 123456000, time.UTC)}
}

func (f *editFixture) row(updated time.Time) *sqlmock.Rows {
	return sqlmock.NewRows(rowColumns).AddRow(int64(7), KindVendor, "deepseek", "DeepSeek",
		[]byte(`[{"code":"deepseek-chat","model_type":"chat","context_window":0}]`), "",
		RegionInternal, TierNormal, 0, 0, f.version, updated)
}

func (f *editFixture) input(models ...ModelInput) UpdateInput {
	return UpdateInput{Credentials: true, Version: versionOf(f.version), Name: "ds2", Vendor: "deepseek", VendorName: "DeepSeek",
		BaseURL: "https://api.deepseek.com", Models: models}
}

var (
	chat     = ModelInput{Code: "deepseek-chat", Upstream: "deepseek-chat"}
	reasoner = ModelInput{Code: "deepseek-r1", Upstream: "deepseek-reasoner"}
)

// A full edit locks the row and reads the published codes inside the
// publication lock's transaction, writes the account without the stored key,
// then the row, and commits.
func TestUpdateInPublishLock(t *testing.T) {
	f := newEditFixture(t, map[string]string{"deepseek-chat": "deepseek-chat"})
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version.Add(time.Second)))

	p, err := f.svc.Update(context.Background(), 1, 7, f.input(chat, reasoner))
	require.NoError(t, err)
	require.NoError(t, f.mock.ExpectationsWereMet())
	require.Equal(t, 1, f.cat.locks)
	require.Equal(t, []bool{true, false}, f.cat.readInTx, "the edit reads in the lock's tx, the reply outside it")
	require.Len(t, f.accs.updates, 1)
	creds := f.accs.updates[0].Credentials
	require.NotContains(t, creds, "api_key", "no new key: none is sent")
	require.Equal(t, map[string]any{"deepseek-chat": "deepseek-chat", "deepseek-r1": "deepseek-reasoner"}, creds["model_mapping"])
	require.Equal(t, "payg", creds["account_mode"], "the stored mode stays")
	require.Equal(t, versionOf(f.version.Add(time.Second)), p.Version())
}

// A published code cannot be removed: refused in the lock, nothing written.
func TestUpdatePublishedCodeRefused(t *testing.T) {
	f := newEditFixture(t, map[string]string{"deepseek-chat": "deepseek-chat"})
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectRollback()

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(reasoner))
	var pe *PublishedError
	require.ErrorAs(t, err, &pe)
	require.Equal(t, []string{"deepseek-chat"}, pe.Codes)
	require.Empty(t, f.accs.updates)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// A stale version is refused before anything is read or written.
func TestUpdateStaleVersion(t *testing.T) {
	f := newEditFixture(t, nil)
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version.Add(time.Microsecond)))
	f.mock.ExpectRollback()

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(chat))
	require.ErrorIs(t, err, ErrChanged)
	require.Empty(t, f.accs.updates)
	require.Empty(t, f.cat.readInTx)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// When the row cannot be written, the account write is undone while the lock
// is held, then the transaction rolls back.
func TestUpdateRowFailureUndone(t *testing.T) {
	f := newEditFixture(t, nil)
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnError(errors.New("row write failed"))
	f.mock.ExpectRollback()

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(chat, reasoner))
	require.ErrorContains(t, err, "row write failed")
	require.NoError(t, f.mock.ExpectationsWereMet())
	require.Len(t, f.accs.updates, 2, "the write and its undo")
	back := f.accs.updates[1]
	require.Equal(t, "ds", back.Name)
	require.Equal(t, map[string]any{"deepseek-chat": "deepseek-chat"}, back.Credentials["model_mapping"])
	require.NotContains(t, back.Credentials, "api_key", "the key was not replaced: the undo does not send it")
}

// When the commit fails after the account write, the write is undone.
func TestUpdateCommitFailureUndone(t *testing.T) {
	f := newEditFixture(t, nil)
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit().WillReturnError(errors.New("commit lost"))

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(chat))
	require.ErrorContains(t, err, "commit lost")
	require.NoError(t, f.mock.ExpectationsWereMet())
	require.Len(t, f.accs.updates, 2, "the write and its undo")
}

// An undo that fails too is reported as an incomplete edit.
func TestUpdateUndoFailure(t *testing.T) {
	f := newEditFixture(t, nil)
	f.accs.failAt = 2
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnError(errors.New("row write failed"))
	f.mock.ExpectRollback()

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(chat))
	require.ErrorIs(t, err, ErrEditIncomplete)
}

// An account without a provider row is no provider.
func TestNoRowIsNotFound(t *testing.T) {
	f := newEditFixture(t, nil)
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns))
	_, err := f.svc.Get(context.Background(), 7)
	require.ErrorIs(t, err, ErrNotFound)

	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns))
	_, err = f.svc.Recover(context.Background(), 7)
	require.ErrorIs(t, err, ErrNotFound)

	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns))
	_, err = f.svc.Update(context.Background(), 1, 7, UpdateInput{Schedule: Schedule{Priority: ip(2)}})
	require.ErrorIs(t, err, ErrNotFound)

	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(rowColumns))
	f.mock.ExpectRollback()
	_, err = f.svc.Update(context.Background(), 1, 7, f.input(chat))
	require.ErrorIs(t, err, ErrNotFound)
	require.Empty(t, f.accs.updates)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// Without a catalog an edit runs in a plain transaction and nothing is published.
func TestUpdateWithoutCatalog(t *testing.T) {
	f := newEditFixture(t, nil)
	f.svc.catalog = nil
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version.Add(time.Second)))

	_, err := f.svc.Update(context.Background(), 1, 7, f.input(reasoner))
	require.NoError(t, err)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func sp(v string) *string { return &v }

func TestUpdateRoutingAttrsOnlyAndChangeHook(t *testing.T) {
	f := newEditFixture(t, nil)
	hookCalls := 0
	f.svc.SetChangeHook(func(context.Context) { hookCalls++ })

	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(`UPDATE gatex_providers SET region`).
		WithArgs(int64(7), RegionExternal, TierFast, 850, 3, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(
		sqlmock.NewRows(rowColumns).AddRow(int64(7), KindVendor, "deepseek", "DeepSeek",
			[]byte(`[{"code":"deepseek-chat","model_type":"chat","context_window":0}]`), "",
			RegionExternal, TierFast, 850, 3, f.version, f.version.Add(time.Second)),
	)

	p, err := f.svc.Update(context.Background(), 1, 7, UpdateInput{
		Region:             sp(RegionExternal),
		PerformanceTier:    sp(TierFast),
		TTFTP99ThresholdMs: ip(850),
		MaxDataLevel:       ip(3),
	})
	require.NoError(t, err)
	require.Empty(t, f.accs.updates, "routing-only edit should not touch upstream account scheduling")
	require.Equal(t, 1, hookCalls)
	require.Equal(t, RegionExternal, p.Row.Region)
	require.Equal(t, TierFast, p.Row.PerformanceTier)
	require.Equal(t, 850, p.Row.TTFTP99ThresholdMs)
	require.Equal(t, 3, p.Row.MaxDataLevel)
	require.NoError(t, f.mock.ExpectationsWereMet())

	// Invalid routing field returns ErrInvalidInput with field name before writing DB.
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	_, err = f.svc.Update(context.Background(), 1, 7, UpdateInput{Region: sp("moon")})
	var ie *InputError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "region", ie.Field)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestUpdateReasoningMappings_SetKeepClearAndPassthrough(t *testing.T) {
	f := newEditFixture(t, nil)
	rm := map[string]reasoning.Config{
		"deepseek-chat": {
			Rules: map[string]reasoning.Rule{
				reasoning.ConditionDisabled: {Mode: reasoning.ModeStrip},
			},
		},
	}

	// Set mapping on DeepSeek (non-OpenAI platform!)
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version.Add(time.Second)))

	in := f.input(chat)
	in.ReasoningMappings = &rm
	_, err := f.svc.Update(context.Background(), 1, 7, in)
	require.NoError(t, err)
	require.Len(t, f.accs.updates, 1)
	require.NotNil(t, f.accs.updates[0].Extra)
	require.Contains(t, f.accs.updates[0].Extra, reasoning.ExtraKey)

	// Clearing with non-nil empty map sends non-nil Extra without reasoning_mappings
	f.accs.acc.Extra = f.accs.updates[0].Extra
	empty := map[string]reasoning.Config{}
	f.mock.ExpectBegin()
	f.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
	f.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version.Add(2 * time.Second)))

	clearIn := f.input(chat)
	clearIn.ReasoningMappings = &empty
	_, err = f.svc.Update(context.Background(), 1, 7, clearIn)
	require.NoError(t, err)
	require.Len(t, f.accs.updates, 2)
	require.NotNil(t, f.accs.updates[1].Extra)
	require.NotContains(t, f.accs.updates[1].Extra, reasoning.ExtraKey)

	// Switching an OpenAI account to passthrough clears stored reasoning_mappings
	f2 := newEditFixture(t, nil)
	f2.accs.acc.Platform = service.PlatformOpenAI
	f2.accs.acc.Credentials = map[string]any{
		"base_url":      "http://10.0.0.5:8000/v1",
		"api_key":       "sk-old",
		"model_mapping": map[string]any{"qwen3": "Qwen/Qwen3-32B"},
	}
	f2.accs.acc.Extra = map[string]any{
		extraResponsesMode: modeChatOnly,
		reasoning.ExtraKey: map[string]any{
			"Qwen/Qwen3-32B": map[string]any{
				"schema_version": 1,
				"rules":          map[string]any{"disabled": map[string]any{"mode": "strip"}},
			},
		},
	}
	rowWithQwen := sqlmock.NewRows(rowColumns).AddRow(int64(7), KindSelfHosted, "", "",
		[]byte(`[{"code":"qwen3","model_type":"chat","context_window":32768}]`), "",
		RegionInternal, TierNormal, 0, 0, f2.version, f2.version)
	f2.mock.ExpectBegin()
	f2.mock.ExpectQuery(selectRowLocked).WithArgs(int64(7)).WillReturnRows(rowWithQwen)
	f2.mock.ExpectExec(updateRowSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	f2.mock.ExpectCommit()
	f2.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(
		sqlmock.NewRows(rowColumns).AddRow(int64(7), KindSelfHosted, "", "",
			[]byte(`[{"code":"qwen3","model_type":"chat","context_window":32768}]`), "",
			RegionInternal, TierNormal, 0, 0, f2.version, f2.version.Add(time.Second)),
	)

	_, err = f2.svc.Update(context.Background(), 1, 7, UpdateInput{
		Credentials:    true,
		Version:        versionOf(f2.version),
		Name:           "qwen3",
		OpenAIProtocol: ProtocolPassthrough,
		BaseURL:        "http://10.0.0.5:8000/v1",
		Models:         []ModelInput{{Code: "qwen3", Upstream: "Qwen/Qwen3-32B", ModelType: "chat", ContextWindow: 32768}},
	})
	require.NoError(t, err)
	require.Len(t, f2.accs.updates, 1)
	require.NotNil(t, f2.accs.updates[0].Extra)
	require.NotContains(t, f2.accs.updates[0].Extra, reasoning.ExtraKey)
	require.NoError(t, f2.mock.ExpectationsWereMet())
}

type fakeRecoveryCleaner struct {
	cleared []int64
}

func (c *fakeRecoveryCleaner) GatexClearRecoveredCaches(_ context.Context, accountID int64) {
	c.cleared = append(c.cleared, accountID)
}

func TestRecover_ClearsRecoveryCaches(t *testing.T) {
	t.Run("temp_unschedulable", func(t *testing.T) {
		f := newEditFixture(t, nil)
		cleaner := &fakeRecoveryCleaner{}
		f.svc.SetRecoveryCacheCleaner(cleaner)
		until := time.Now().Add(5 * time.Minute)
		f.accs.acc.Status = service.StatusActive
		f.accs.acc.Schedulable = true
		f.accs.acc.TempUnschedulableUntil = &until
		f.accs.acc.TempUnschedulableReason = service.GatexOpenAI403CooldownReasonPrefix + "1/3): Access forbidden (403): blip"

		f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
		f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))

		_, err := f.svc.Recover(context.Background(), 7)
		require.NoError(t, err)
		require.Equal(t, []int64{7}, cleaner.cleared)
		require.NoError(t, f.mock.ExpectationsWereMet())
	})

	t.Run("status_error", func(t *testing.T) {
		f := newEditFixture(t, nil)
		cleaner := &fakeRecoveryCleaner{}
		f.svc.SetRecoveryCacheCleaner(cleaner)
		f.accs.acc.Status = service.StatusError
		f.accs.acc.Schedulable = false

		f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))
		f.mock.ExpectQuery(selectRow).WithArgs(int64(7)).WillReturnRows(f.row(f.version))

		_, err := f.svc.Recover(context.Background(), 7)
		require.NoError(t, err)
		require.Equal(t, []int64{7}, cleaner.cleared)
		require.NoError(t, f.mock.ExpectationsWereMet())
	})
}
