//go:build integration

package gatex_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// The migrations of #95 run again on a database that has them (and
// gatex_0035) without error or change.
func TestTaskSamplingMigrationsRerun(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	_, err := db.ExecContext(ctx, `INSERT INTO gatex_api_key_apps (api_key_id, app_name) VALUES (7, '知识库助手')`)
	require.NoError(t, err)
	for _, f := range []string{"gatex_0036_api_key_apps.sql", "gatex_0037_response_app_declared.sql", "gatex_0038_task_samples.sql"} {
		sqlText, err := os.ReadFile("../../migrations/" + f)
		require.NoError(t, err)
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, string(sqlText))
		require.NoError(t, err, f)
		require.NoError(t, tx.Commit())
	}
	var name string
	require.NoError(t, db.QueryRow(`SELECT app_name FROM gatex_api_key_apps WHERE api_key_id = 7`).Scan(&name))
	require.Equal(t, "知识库助手", name)
}

// A classified sample is written once, with the application name composed
// at that time: the key's name over the declared title over the referer's
// host over the client.
func TestSQLSampleStore(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	st := tasktag.NewSQLSampleStore(db.DB)
	at := time.Now().UTC().Truncate(time.Second)
	_, err := db.ExecContext(ctx, `INSERT INTO gatex_api_key_apps (api_key_id, app_name) VALUES (1, '工单系统')`)
	require.NoError(t, err)
	rec := func(id string, key int64, title, referer, client string) tasktag.SampleRecord {
		return tasktag.SampleRecord{Sample: tasktag.Sample{RequestID: id, APIKeyID: key, At: at, RuleTag: "unknown:unknown",
			ClientName: client, App: tasktag.Attribution{Title: title, Referer: referer}, Model: "m"},
			LLMTag: "writing:translation", LLMConf: 0.8}
	}
	require.NoError(t, st.SaveSample(ctx, rec("client:a", 1, "ignored", "", "")))
	require.NoError(t, st.SaveSample(ctx, rec("client:b", 2, "标题", "https://x.example.com", "Cline")))
	require.NoError(t, st.SaveSample(ctx, rec("client:c", 2, "", "https://x.example.com", "Cline")))
	require.NoError(t, st.SaveSample(ctx, rec("client:d", 2, "", "", "Cline")))
	require.NoError(t, st.SaveSample(ctx, rec("client:e", 2, "", "", "")))
	// Written once: a second write of the same request keeps the first.
	again := rec("client:a", 1, "", "", "")
	again.LLMTag = "software:debugging"
	require.NoError(t, st.SaveSample(ctx, again))

	want := map[string]sql.NullString{
		"client:a": {String: "工单系统", Valid: true}, "client:b": {String: "标题", Valid: true},
		"client:c": {String: "x.example.com", Valid: true}, "client:d": {String: "Cline", Valid: true}, "client:e": {},
	}
	for id, w := range want {
		var app sql.NullString
		var tag string
		require.NoError(t, db.QueryRow(`SELECT app_name, llm_tag FROM gatex_task_samples WHERE request_id = $1`, id).Scan(&app, &tag))
		require.Equal(t, w, app, id)
		require.Equal(t, "writing:translation", tag, id)
	}
}

// The runtime settings live in the settings row gatex_task_tag; another
// instance reads them.
func TestTaskTagSettingsRow(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	a := tasktag.NewSettings(tasktag.DefaultConfig(), tasktag.NewSQLStore(db.DB), nil)
	b := tasktag.NewSettings(tasktag.DefaultConfig(), tasktag.NewSQLStore(db.DB), nil)
	b.SetPollInterval(20 * time.Millisecond)
	b.Start(ctx)
	defer b.Stop()
	rate := 0.01
	_, err := a.Update(ctx, tasktag.Runtime{SampleRate: &rate})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return b.Current().Sample.Rate == 0.01 }, 2*time.Second, 10*time.Millisecond)
	var raw string
	require.NoError(t, db.QueryRow(`SELECT value FROM settings WHERE key = $1`, tasktag.SettingKey).Scan(&raw))
	require.JSONEq(t, `{"sample_rate":0.01}`, raw)
	_, err = a.Reset(ctx)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return b.Current().Sample.Rate == tasktag.DefaultSampleRate }, 2*time.Second, 10*time.Millisecond)
}
