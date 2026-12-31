//go:build unit

package opsagent_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

/* ---------------- fake PostgreSQL driver for unit tests ---------------- */

var (
	sqlTestDriverOnce sync.Once
	sqlTestStates     sync.Map
)

const sqlTestDriverName = "opsagent_sql_unit_test_driver"

type sqlTestDriver struct{}

func (sqlTestDriver) Open(dsn string) (driver.Conn, error) {
	v, ok := sqlTestStates.Load(dsn)
	if !ok {
		return nil, errors.New("unknown sql test dsn")
	}
	return &sqlTestConn{state: v.(*sqlTestState)}, nil
}

type sqlTestState struct {
	mu         sync.Mutex
	target     string
	columns    []string
	rows       [][]driver.Value
	queryErr   error
	queries    []string
	txQueries  []string
	txExecs    []string
	beginCount int
	readOnly   int
	activeRO   int
	rollbacks  int
}

func (s *sqlTestState) recordBegin(readOnly bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beginCount++
	if readOnly {
		s.readOnly++
		s.activeRO++
	}
}

func (s *sqlTestState) inReadOnlyTx() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRO > 0
}

func (s *sqlTestState) recordExec(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.txExecs = append(s.txExecs, query)
}

func (s *sqlTestState) recordRollback() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rollbacks++
	if s.activeRO > 0 {
		s.activeRO--
	}
}

func (s *sqlTestState) handleQuery(query string) ([]string, [][]driver.Value, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, query)
	if query == s.target {
		return s.columns, s.rows, s.queryErr
	}
	return []string{"id"}, nil, nil
}

func (s *sqlTestState) recordTxQuery(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.txQueries = append(s.txQueries, query)
}

func (s *sqlTestState) snapshot() (txQueries, txExecs []string, begins, readOnly, rollbacks int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.txQueries...), append([]string(nil), s.txExecs...), s.beginCount, s.readOnly, s.rollbacks
}

type sqlTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *sqlTestRows) Columns() []string { return r.cols }
func (r *sqlTestRows) Close() error      { return nil }

func (r *sqlTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type sqlTestConn struct{ state *sqlTestState }

func (c *sqlTestConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}
func (c *sqlTestConn) Close() error { return nil }
func (c *sqlTestConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *sqlTestConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.state.recordBegin(opts.ReadOnly)
	return &sqlTestTx{state: c.state}, nil
}
func (c *sqlTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.recordExec(query)
	return driver.RowsAffected(0), nil
}
func (c *sqlTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.state.inReadOnlyTx() {
		c.state.recordTxQuery(query)
	}
	cols, rows, err := c.state.handleQuery(query)
	if err != nil {
		return nil, err
	}
	return &sqlTestRows{cols: cols, rows: rows}, nil
}

type sqlTestTx struct{ state *sqlTestState }

func (t *sqlTestTx) Commit() error { return nil }
func (t *sqlTestTx) Rollback() error {
	t.state.recordRollback()
	return nil
}
func (t *sqlTestTx) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	t.state.recordExec(query)
	return driver.RowsAffected(0), nil
}
func (t *sqlTestTx) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	t.state.recordTxQuery(query)
	cols, rows, err := t.state.handleQuery(query)
	if err != nil {
		return nil, err
	}
	return &sqlTestRows{cols: cols, rows: rows}, nil
}

func newSQLTestDB(t *testing.T, st *sqlTestState) *sql.DB {
	t.Helper()
	sqlTestDriverOnce.Do(func() { sql.Register(sqlTestDriverName, sqlTestDriver{}) })
	dsn := fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
	sqlTestStates.Store(dsn, st)
	db, err := sql.Open(sqlTestDriverName, dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		sqlTestStates.Delete(dsn)
	})
	return db
}

/* ---------------- HTTP seam helpers ---------------- */

func sqlToolCall(id, query string) fakeToolCall {
	raw, _ := json.Marshal(map[string]string{"query": query})
	return toolCall(id, "gatex_sql_query", string(raw))
}

func newTestServiceWithDB(t *testing.T, gw *fakeGateway, db *sql.DB, tweak func(*opsagent.Config)) (*opsagent.Service, *gin.Engine) {
	t.Helper()
	wsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("hello ops world\n"), 0o600))

	cfg := opsagent.DefaultConfig()
	cfg.WorkspaceDir = wsDir
	if tweak != nil {
		tweak(&cfg)
	}
	require.NoError(t, cfg.Validate())

	deps := opsagent.Deps{
		AppConfig: &config.Config{RunMode: "standard", Timezone: "Asia/Shanghai"},
		DB:        db,
		Auth:      newAuthFixture(),
		Catalog:   &fakeCatalog{models: chatModels(), members: map[int64]int64{1: 10, 6: 16}},
		Grants:    &fakeGrants{public: 10, hasPub: true, subs: []int64{11}, hasSubs: true},
		APIKeys: &fakeKeyStore{keys: map[int64][]service.APIKey{
			1: {testKey(11, 1, "sk-user1-public-aaaaaaaaaaaaaaaa", 10, "gatex-public")},
		}},
		Now: func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}
	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })

	engine := newTestEngine(gw)
	svc.RegisterRoutes(engine)
	return svc, engine
}

/* ---------------- tests ---------------- */

func TestSQLQueryToolConfigNoDBAndGuardBlocks(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 64
		c.RateLimitPerMinute = 1000
	})

	cfg := apiConfigPayload(t, engine, "jwt-platform", "")
	var sqlTool *struct {
		desc     string
		readOnly bool
		confirm  bool
	}
	for _, tl := range cfg.Tools {
		if tl.Name == "gatex_sql_query" {
			sqlTool = &struct {
				desc     string
				readOnly bool
				confirm  bool
			}{tl.Description, tl.ReadOnly, tl.RequireConfirm}
		}
	}
	require.NotNil(t, sqlTool, "config must expose gatex_sql_query")
	require.True(t, sqlTool.readOnly)
	require.False(t, sqlTool.confirm)
	require.Contains(t, sqlTool.desc, "只读")
	require.Contains(t, sqlTool.desc, "200")

	blocked := []string{
		"SELECT 1; SELECT 2",
		"SELECT 1; DROP TABLE accounts",
		"INSERT INTO settings (key, value) VALUES ('a', 'b')",
		"UPDATE accounts SET status = 'disabled'",
		"DELETE FROM settings",
		"CREATE TABLE evil (id int)",
		"ALTER TABLE users ADD COLUMN x text",
		"DROP TABLE users",
		"TRUNCATE usage_logs",
		"GRANT ALL ON settings TO public",
		"SET statement_timeout = 0",
		"COPY settings TO '/tmp/x'",
		"EXPLAIN ANALYZE SELECT 1",
		"SELECT pg_read_file('/etc/passwd')",
		"SELECT pg_ls_dir('/')",
		"SELECT lo_export(1, '/tmp/x')",
		"SELECT pg_sleep(10)",
		"SELECT set_config('x', 'y', false)",
		"SELECT dblink('host=x', 'SELECT 1')",
		"SELECT query_to_xml('SELECT password_hash FROM users', true, true, '')",
		"SELECT password_hash FROM users",
		"SELECT \"password_hash\" FROM gatex_users",
		"SELECT credentials FROM accounts",
		"SELECT key FROM api_keys",
		"SELECT * FROM accounts",
		"SELECT a.* FROM accounts a",
		"SELECT totp_secret_encrypted FROM gatex_gateway_users",
		"SELECT credential_data FROM passkey_credentials",
		"SELECT password FROM proxies",
		"SELECT value FROM security_secrets",
	}
	allowed := []string{
		"SELECT 1;",
		"EXPLAIN SELECT 1",
		"SELECT 'DROP TABLE users' AS note",
		"SELECT 1 /* DELETE FROM settings */",
		"SELECT 1 -- ; DROP TABLE users",
		"WITH x AS (SELECT 1 AS n) SELECT n FROM x",
		"SELECT count(*) FROM settings",
	}

	calls := make([]fakeToolCall, 0, len(blocked)+len(allowed))
	for i, q := range blocked {
		calls = append(calls, sqlToolCall(fmt.Sprintf("b%d", i), q))
	}
	for i, q := range allowed {
		calls = append(calls, sqlToolCall(fmt.Sprintf("a%d", i), q))
	}
	gw.handler = scriptedGateway(calls, "SQL_GUARD_DONE")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-sql-guard", "m1", 11, "probe sql guard"))
	require.Equal(t, http.StatusOK, w.Code)

	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, len(calls))
	for i := range blocked {
		require.Contains(t, results[i], `"ok":false`, "blocked query %d must fail closed: %s", i, blocked[i])
		require.Contains(t, results[i], "拒绝", "blocked query %d must explain rejection: %s", i, blocked[i])
	}
	for j := range allowed {
		res := results[len(blocked)+j]
		require.NotContains(t, res, "拒绝", "allowed query must pass guard: %s", allowed[j])
		require.Contains(t, res, `"reason":"DATABASE_NOT_CONFIGURED"`, "no-DB service must degrade gracefully: %s", allowed[j])
		require.Contains(t, res, `"available":false`)
	}
}

func TestSQLQueryReadOnlyTxRollbackRedactionAndTruncation(t *testing.T) {
	runQuery := func(t *testing.T, st *sqlTestState, query string) string {
		t.Helper()
		st.target = query
		db := newSQLTestDB(t, st)
		gw := &fakeGateway{}
		_, engine := newTestServiceWithDB(t, gw, db, func(c *opsagent.Config) {
			c.MaxSteps = 8
		})
		gw.handler = scriptedGateway([]fakeToolCall{sqlToolCall("q1", query)}, "SQL_DONE")
		w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
			chatPayload("sess-sql-"+t.Name(), "m1", 11, "run sql"))
		require.Equal(t, http.StatusOK, w.Code)
		results := gatewayToolContents(lastChatCall(t, gw).Body)
		require.Len(t, results, 1)

		txQueries, txExecs, begins, readOnly, rollbacks := st.snapshot()
		require.GreaterOrEqual(t, begins, 1)
		require.Equal(t, 1, readOnly, "tool transaction must be opened READ ONLY")
		require.GreaterOrEqual(t, rollbacks, 1, "tool transaction must always be rolled back")
		foundTimeout := false
		for _, e := range txExecs {
			if strings.Contains(e, "statement_timeout") && strings.Contains(e, "5000") {
				foundTimeout = true
			}
		}
		require.True(t, foundTimeout, "statement timeout must be set inside the transaction")
		foundQuery := false
		for _, q := range txQueries {
			if q == query {
				foundQuery = true
			}
		}
		require.True(t, foundQuery, "guard-approved query must run inside the read-only transaction")
		return results[0]
	}

	t.Run("settings secret values are redacted", func(t *testing.T) {
		st := &sqlTestState{
			columns: []string{"key", "value"},
			rows: [][]driver.Value{
				{"jwt_secret", "super-secret-value-123"},
				{"site_name", "GateX"},
			},
		}
		res := runQuery(t, st, "SELECT key, value FROM settings WHERE key IN ('site_name', 'jwt_secret')")
		require.Contains(t, res, `"ok":true`)
		require.Contains(t, res, "[REDACTED]")
		require.NotContains(t, res, "super-secret-value-123")
		require.Contains(t, res, "GateX")
	})

	t.Run("settings secret alias value is redacted", func(t *testing.T) {
		st := &sqlTestState{
			columns: []string{"v"},
			rows:    [][]driver.Value{{"hunter2-smtp"}},
		}
		res := runQuery(t, st, "SELECT value AS v FROM settings WHERE key = 'smtp_password'")
		require.Contains(t, res, "[REDACTED]")
		require.NotContains(t, res, "hunter2-smtp")
	})

	t.Run("rows are capped at 200 and marked truncated", func(t *testing.T) {
		rows := make([][]driver.Value, 0, 205)
		for i := 1; i <= 205; i++ {
			rows = append(rows, []driver.Value{int64(i)})
		}
		st := &sqlTestState{columns: []string{"id"}, rows: rows}
		res := runQuery(t, st, "SELECT id FROM ops_error_logs WHERE created_at >= now() - interval '1 hour' LIMIT 500")
		var payload struct {
			OK        bool  `json:"ok"`
			RowCount  int   `json:"row_count"`
			Truncated bool  `json:"truncated"`
			Rows      []any `json:"rows"`
		}
		require.NoError(t, json.Unmarshal([]byte(res), &payload))
		require.True(t, payload.OK)
		require.Equal(t, 200, payload.RowCount)
		require.Len(t, payload.Rows, 200)
		require.True(t, payload.Truncated)
		require.NotContains(t, res, "201")
	})

	t.Run("long field and total output are truncated", func(t *testing.T) {
		rows := make([][]driver.Value, 0, 60)
		for i := 0; i < 60; i++ {
			rows = append(rows, []driver.Value{int64(i), strings.Repeat("x", 1500)})
		}
		st := &sqlTestState{columns: []string{"id", "payload"}, rows: rows}
		res := runQuery(t, st, "SELECT id, payload FROM ops_error_logs WHERE created_at >= now() - interval '1 hour' LIMIT 100")
		var payload struct {
			OK        bool `json:"ok"`
			RowCount  int  `json:"row_count"`
			Truncated bool `json:"truncated"`
		}
		require.NoError(t, json.Unmarshal([]byte(res), &payload))
		require.True(t, payload.OK)
		require.True(t, payload.Truncated)
		require.Less(t, payload.RowCount, 60, "total output budget must cut rows")
		require.LessOrEqual(t, len(res), 48*1024)
	})

	t.Run("single field is truncated", func(t *testing.T) {
		st := &sqlTestState{
			columns: []string{"payload"},
			rows:    [][]driver.Value{{strings.Repeat("y", 5000)}},
		}
		res := runQuery(t, st, "SELECT payload FROM ops_error_logs WHERE created_at >= now() - interval '1 hour' LIMIT 1")
		require.Contains(t, res, "...(truncated)")
		require.Contains(t, res, `"truncated":true`)
		require.Less(t, len(res), 4096)
	})

	t.Run("database error rolls back and fails closed", func(t *testing.T) {
		st := &sqlTestState{queryErr: errors.New("boom")}
		res := runQuery(t, st, "SELECT 1")
		require.Contains(t, res, `"ok":false`)
		require.Contains(t, res, "执行失败")
	})
}
