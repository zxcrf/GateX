//go:build integration

package higressimport

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// The staging table as the migration creates it, through every statement of
// keyStore: merge keeps what was decided, the list filters and hides the
// value, a decision closes with the sync's outcome.
func TestKeyStoreOnPostgres(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	st := keyStore{db: db.DB}

	keys := Analyze([]Row{
		{Model: "qwen3", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001", Consumer: "c-a", Creator: "admin"},
		{Model: "deepseek-v3", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001", Consumer: "c-a", Creator: "admin"},
		{Model: "qwen3", App: "客服助手", Key: keyB, User: "李四", Phone: "13800000002"},
		{Model: "qwen3", App: "报表助手", Key: keyC, User: "李四", Phone: "13800000002"},
		{Model: "deepseek-v3", App: "报表助手", Key: keyC, User: "李四", Phone: "13800000002"},
		{Model: "qwen3", App: "老系统", Key: keyD},
	}, "")
	res, err := st.merge(ctx, keys)
	require.NoError(t, err)
	require.Equal(t, ExtractResult{Keys: 4, New: 4}, res)

	sum, err := st.summary(ctx)
	require.NoError(t, err)
	require.Equal(t, 4, sum.Total)
	// 李四's two keys reach different models: said (scope_differs), not held.
	require.Equal(t, map[string]int{StatusReady: 3, StatusHold: 1, StatusSkip: 0, StatusDone: 0, StatusFailed: 0}, sum.ByStatus)
	require.Equal(t, map[string]int{IssueNoUser: 1}, sum.ByIssue, "only the keys still waiting count")
	require.NotNil(t, sum.LastExtractAt)
	require.Nil(t, sum.LastSyncAt)

	all, total, err := st.list(ctx, ListFilter{Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 4, total)
	byKey := map[string]KeyRow{}
	for _, r := range all {
		byKey[r.key] = r
		require.Equal(t, MaskKey(r.key), r.KeyMasked)
	}
	a := byKey[keyA]
	require.Equal(t, []string{"deepseek-v3", "qwen3"}, a.Models)
	require.Equal(t, []string{}, a.Issues)
	require.Equal(t, "13800000001@139.com", a.Email)
	require.Equal(t, "c-a", a.ConsumerName)
	require.Nil(t, a.MemberID)

	differ, total, err := st.list(ctx, ListFilter{Issue: IssueScopeDiffers, Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, differ, 2)
	require.Equal(t, StatusReady, differ[0].Status)
	hold, total, err := st.list(ctx, ListFilter{Status: StatusHold, Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, keyD, hold[0].key)
	found, total, err := st.list(ctx, ListFilter{Query: "报表", Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, keyC, found[0].key)
	// % and _ in the search are text, not wildcards.
	_, total, err = st.list(ctx, ListFilter{Query: "%", Limit: 50})
	require.NoError(t, err)
	require.Zero(t, total)
	_, total, err = st.list(ctx, ListFilter{Limit: 1, Offset: 3})
	require.NoError(t, err)
	require.Equal(t, 4, total)

	// A decision; then the next extraction leaves it alone and refreshes the rest.
	c := byKey[keyC]
	row, err := st.resolve(ctx, c.ID, StatusReady, c.KeyName, "13800000002-2@139.com", "李四（报表）", "客户确认拆分", c.Models)
	require.NoError(t, err)
	require.True(t, row.Edited)
	require.Equal(t, StatusReady, row.Status)
	_, err = st.resolve(ctx, 999999, StatusSkip, "", "", "", "", nil)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = st.get(ctx, 999999)
	require.ErrorIs(t, err, ErrNotFound)

	res, err = st.merge(ctx, keys)
	require.NoError(t, err)
	require.Equal(t, ExtractResult{Keys: 4, Refreshed: 3, Kept: 1}, res)
	got, err := st.get(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, "13800000002-2@139.com", got.Email)

	// The sync takes people in the order of their emails, a batch at a time.
	batch, err := st.readyBatch(ctx, 1)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	require.Equal(t, keyA, batch[0].key)
	all3, err := st.readyBatch(ctx, 5)
	require.NoError(t, err)
	require.Len(t, all3, 3)
	require.Equal(t, keyC, all3[1].key, "13800000002-2@ sorts before 13800000002@")
	n, err := st.countReady(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, n)

	// Bulk decisions: ready only takes what needs no correction, skip takes all.
	n, err = st.resolveBulk(ctx, IssueNoUser, StatusReady, "bulk", BulkAcceptable)
	require.NoError(t, err)
	require.Zero(t, n, "a key without an owner is not acceptable as it is")
	n, err = st.resolveBulk(ctx, IssueScopeDiffers, StatusReady, "客户确认", BulkAcceptable)
	require.NoError(t, err)
	require.Zero(t, n, "scope_differs holds nothing: there is nothing to accept")
	n, err = st.resolveBulk(ctx, IssueNoUser, StatusSkip, "不迁移", BulkAcceptable)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	sum, err = st.summary(ctx)
	require.NoError(t, err)
	require.Empty(t, sum.ByIssue, "nothing waits any more")
}

// The connection settings live in upstream's settings table.
func TestConfigStoreOnPostgres(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	st := configStore{db: db.DB}
	c, ok, err := st.load(ctx)
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, DefaultQuery, c.Query)

	c.Host, c.Password, c.TeamID, c.ModelMap = "10.0.0.8", "secret", 4, map[string]string{"a": "b"}
	require.NoError(t, st.save(ctx, c))
	require.NoError(t, st.save(ctx, c))
	got, ok, err := st.load(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, c, got)
}

// The whole service on PostgreSQL with the fakes of the team and the grants:
// the sync writes its outcome back, a retry reopens what failed.
func TestServiceOnPostgres(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	f := newFixture()
	f.svc.cfg, f.svc.keys = configStore{db: db.DB}, keyStore{db: db.DB}
	f.configure(t)
	f.source.rows = sampleRows
	_, err := f.svc.Extract(ctx)
	require.NoError(t, err)
	f.team.refuseKey[keyA] = sql.ErrConnDone
	res := f.syncAll(t)
	require.Equal(t, 1, res.KeysFailed)
	rows, _, err := f.svc.List(ctx, ListFilter{Status: StatusFailed})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "key: sql: connection is already closed", rows[0].Error)
	require.NotNil(t, rows[0].SyncedAt)

	delete(f.team.refuseKey, keyA)
	n, err := f.svc.RetryFailed(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	f.syncAll(t)
	rows, _, err = f.svc.List(ctx, ListFilter{Status: StatusDone})
	require.NoError(t, err)
	require.Len(t, rows, 3, "张三's key and 李四's two")
	for _, r := range rows {
		require.NotNil(t, r.KeyID)
		if r.key == keyA {
			require.Equal(t, f.team.members["13800000001@139.com"].Member.ID, *r.MemberID)
		}
	}
	v, err := f.svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, v.Summary.ByStatus[StatusDone])
	require.NotNil(t, v.Summary.LastSyncAt)
	require.True(t, v.Config.HasPassword)
}

// TestMySQLSourceReadOnly runs the shipped query against a MySQL that already
// holds the Higress data (a copy of the site's, or testdata/local_higress.sql)
// and logs what the import would make of it. It only reads. Needs
// HIGRESS_IMPORT_READ_MYSQL_HOST / _PORT / _USER / _PASSWORD / _DATABASE.
func TestMySQLSourceReadOnly(t *testing.T) {
	host := os.Getenv("HIGRESS_IMPORT_READ_MYSQL_HOST")
	if host == "" {
		t.Skip("HIGRESS_IMPORT_READ_MYSQL_HOST is not set")
	}
	port, err := strconv.Atoi(os.Getenv("HIGRESS_IMPORT_READ_MYSQL_PORT"))
	require.NoError(t, err)
	c := defaultConfig()
	c.Host, c.Port, c.Username = host, port, os.Getenv("HIGRESS_IMPORT_READ_MYSQL_USER")
	c.Password, c.Database = os.Getenv("HIGRESS_IMPORT_READ_MYSQL_PASSWORD"), os.Getenv("HIGRESS_IMPORT_READ_MYSQL_DATABASE")
	ctx := context.Background()
	src := MySQLSource{}
	require.NoError(t, src.Check(ctx, c))
	rows, err := src.Fetch(ctx, c)
	require.NoError(t, err)
	keys := Analyze(rows, "")
	byStatus, byIssue := map[string]int{}, map[string]int{}
	for _, k := range keys {
		byStatus[k.Status]++
		for _, i := range k.Issues {
			byIssue[i]++
		}
		t.Logf("%-10s %-5s %-24s %-22s %-10s %v %v", MaskKey(k.Key), k.Status, k.KeyName, k.Email, k.DisplayName, k.Models, k.Issues)
	}
	t.Logf("rows %d, keys %d, by status %v, by issue %v", len(rows), len(keys), byStatus, byIssue)
	require.NotEmpty(t, keys)
}

// MySQLSource against a real MySQL with Higress-like tables. Needs
// HIGRESS_IMPORT_TEST_MYSQL_HOST / _PORT / _USER / _PASSWORD / _DATABASE.
func TestMySQLSource(t *testing.T) {
	host := os.Getenv("HIGRESS_IMPORT_TEST_MYSQL_HOST")
	if host == "" {
		t.Skip("HIGRESS_IMPORT_TEST_MYSQL_HOST is not set")
	}
	port, err := strconv.Atoi(os.Getenv("HIGRESS_IMPORT_TEST_MYSQL_PORT"))
	require.NoError(t, err)
	c := defaultConfig()
	c.Host, c.Port, c.Username = host, port, os.Getenv("HIGRESS_IMPORT_TEST_MYSQL_USER")
	c.Password, c.Database = os.Getenv("HIGRESS_IMPORT_TEST_MYSQL_PASSWORD"), os.Getenv("HIGRESS_IMPORT_TEST_MYSQL_DATABASE")
	ctx := context.Background()

	src := MySQLSource{}
	admin, err := src.open(c)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	var se *SourceError

	// Before the schemas exist the shipped query fails, and MySQL's own
	// message is what the administrator reads.
	err = src.Check(ctx, c)
	require.ErrorAs(t, err, &se)
	require.Contains(t, se.Message, "MySQL error")
	require.NotContains(t, se.Message, c.Password)

	// The shipped query reads the schemas higress and maas. They are created
	// without IF NOT EXISTS on purpose: on a server that already has them the
	// test stops here and touches nothing.
	for _, stmt := range []string{
		`CREATE DATABASE higress DEFAULT CHARSET utf8mb4`,
		`CREATE DATABASE maas DEFAULT CHARSET utf8mb4`,
	} {
		_, err := admin.ExecContext(ctx, stmt)
		require.NoError(t, err, "this test needs a throw-away MySQL without the schemas higress and maas: %s", stmt)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP DATABASE higress`)
		_, _ = admin.ExecContext(context.Background(), `DROP DATABASE maas`)
	})
	const (
		routeQwen = "34ad3846-8d6d-404d-8dd4-f5005e5d5310"
		routeMini = "7c1e0f52-1b3a-4c55-9a10-0d2f6b7e8a91"
		routeOld  = "00000000-0000-0000-0000-00000000dead"
		keySong   = "Qw36-27b00000000000000000zwg32"
		keyZhang  = "Qw36-27b00000000000000000yset09"
		keyMini   = "sk-m-00000000minimaxm25test0000publ0073"
		keyGone   = "Qw36-27b00000000000000000gone01"
	)
	for _, stmt := range []string{
		`CREATE TABLE higress.higress_route_tbl (id VARCHAR(64) PRIMARY KEY, model_name VARCHAR(128), deleted TINYINT DEFAULT 0)`,
		`CREATE TABLE higress.higress_plugin_key_auth (id INT AUTO_INCREMENT PRIMARY KEY, h_id VARCHAR(64), route_id VARCHAR(64), name VARCHAR(128), credential VARCHAR(256), deleted TINYINT DEFAULT 0)`,
		`CREATE TABLE higress.higress_plugin_auth_consumer (id INT AUTO_INCREMENT PRIMARY KEY, h_id VARCHAR(64), name VARCHAR(128), app_name VARCHAR(128), user_name VARCHAR(128), is_admin TINYINT DEFAULT 0, deleted TINYINT DEFAULT 0)`,
		`CREATE TABLE maas.external_apikey_user_relation (id INT AUTO_INCREMENT PRIMARY KEY, apikey_name VARCHAR(128), user_name VARCHAR(128), phone_number VARCHAR(32), deleted TINYINT DEFAULT 0)`,
		`INSERT INTO higress.higress_route_tbl VALUES ('` + routeQwen + `','qwen36-27b',0),('` + routeMini + `','minimax-m25',0),('` + routeOld + `','retired',1)`,
		// One consumer per person and model, as on the site; 钱二 also holds a key on a second model.
		`INSERT INTO higress.higress_plugin_key_auth (h_id, route_id, name, credential, deleted) VALUES
			('h1','` + routeQwen + `','qwen36-27b-zhaoyi','` + keySong + `',0),
			('h1','` + routeQwen + `','qwen36-27b-vqianer','` + keyZhang + `',0),
			('h1','` + routeMini + `','minimax-vqianer','` + keyMini + `',0),
			('h1','` + routeOld + `','qwen36-27b-zhaoyi','` + keySong + `',0),
			('h1','` + routeQwen + `','qwen36-27b-gone','` + keyGone + `',1)`,
		`INSERT INTO higress.higress_plugin_auth_consumer (h_id, name, app_name, user_name) VALUES
			('h1','qwen36-27b-zhaoyi','zhaoyi','opsadmin'),('h1','qwen36-27b-vqianer','vqianer','opsadmin'),
			('h1','minimax-vqianer','vqianer','opsadmin')`,
		`INSERT INTO maas.external_apikey_user_relation (apikey_name, user_name, phone_number, deleted) VALUES
			('qwen36-27b-zhaoyi','赵一','13900000009',0),('qwen36-27b-vqianer','钱二','18700000176',0),
			('minimax-vqianer','钱二','18700000176',0),('qwen36-27b-vqianer','旧记录','13000000000',1)`,
	} {
		_, err := admin.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// The query as shipped (with its extra route_id column), unchanged.
	require.Equal(t, DefaultQuery, c.Query)
	require.NoError(t, src.Check(ctx, c))
	rows, err := src.Fetch(ctx, c)
	require.NoError(t, err)
	require.ElementsMatch(t, []Row{
		{Model: "qwen36-27b", Consumer: "qwen36-27b-zhaoyi", App: "zhaoyi", Key: keySong, User: "赵一", Phone: "13900000009", Creator: "opsadmin"},
		{Model: "qwen36-27b", Consumer: "qwen36-27b-vqianer", App: "vqianer", Key: keyZhang, User: "钱二", Phone: "18700000176", Creator: "opsadmin"},
		{Model: "minimax-m25", Consumer: "minimax-vqianer", App: "vqianer", Key: keyMini, User: "钱二", Phone: "18700000176", Creator: "opsadmin"},
	}, rows)

	// What the import makes of it: 赵一 is ready; 钱二's two keys reach
	// different models, so both wait for a decision.
	staged := map[string]StagedKey{}
	for _, k := range Analyze(rows, "") {
		staged[k.Key] = k
	}
	require.Len(t, staged, 3)
	require.Equal(t, StatusReady, staged[keySong].Status)
	require.Equal(t, "13900000009@139.com", staged[keySong].Email)
	require.Equal(t, "赵一", staged[keySong].DisplayName)
	require.Equal(t, "zhaoyi", staged[keySong].KeyName)
	require.Equal(t, []string{IssueScopeDiffers}, staged[keyZhang].Issues)
	require.Equal(t, []string{IssueScopeDiffers}, staged[keyMini].Issues)

	// A wrong password is a source error that does not repeat the password.
	c.Password = "wrong-password-xyz"
	err = src.Check(ctx, c)
	require.ErrorAs(t, err, &se)
	require.NotContains(t, se.Message, "wrong-password-xyz")

	// An unreachable host fails within the connect timeout, as a source error.
	c.Host, c.Port = "127.0.0.1", 1
	err = src.Check(ctx, c)
	require.ErrorAs(t, err, &se)
}
