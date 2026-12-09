//go:build integration

package gatex_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

func (e *env) settingValue(key string) (string, bool) {
	e.t.Helper()
	var v string
	err := e.db.QueryRow(`SELECT value FROM settings WHERE key = $1`, key).Scan(&v)
	if err != nil {
		return "", false
	}
	return v, true
}

type countingOps struct{ n atomic.Int32 }

func (c *countingOps) RefreshRuntimeSettings(context.Context) error {
	c.n.Add(1)
	return nil
}

// The migrations leave the OpenAI advanced scheduler on (upstream's 111 seeds
// 'false'; gatex_0007 switches that seed once), and upstream parses it as on.
func TestAdvancedSchedulerOnAfterMigrations(t *testing.T) {
	e := newEnv(t, envOpts{})
	v, ok := e.settingValue("openai_advanced_scheduler_enabled")
	require.True(t, ok)
	require.Equal(t, "true", v)
	all, err := e.settingSvc.GetAllSettings(context.Background())
	require.NoError(t, err)
	require.True(t, all.OpenAIAdvancedSchedulerEnabled)
	var applied bool
	require.NoError(t, e.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE filename = 'gatex_0007_sys_openai_scheduler_default.sql')`).Scan(&applied))
	require.True(t, applied)
}

func TestSystemSettingsEndpoints(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ops := &countingOps{}
	e.module.UseOpsRuntime(ops)

	_, err := e.db.Exec(`INSERT INTO settings (key, value) VALUES ('site_name', 'Sentinel') ON CONFLICT (key) DO UPDATE SET value = 'Sentinel'`)
	require.NoError(t, err)

	type view struct {
		Values map[string]bool `json:"values"`
		Locked []string        `json:"locked"`
	}
	answer := func(r *reply) map[string]bool {
		t.Helper()
		require.Equal(t, 200, r.Status, r.raw)
		var v view
		r.into(t, &v)
		// The test config leaves ops.enabled on: nothing is locked (an empty list, not null).
		require.NotNil(t, v.Locked, r.raw)
		require.Empty(t, v.Locked)
		return v.Values
	}
	get := func() map[string]bool {
		t.Helper()
		return answer(e.do("GET", base+"/admin/settings", adm.jwt, nil))
	}
	initial := get()
	require.Len(t, initial, 4)
	require.Contains(t, initial, "model_plaza_enabled")
	require.Contains(t, initial, "ops_monitoring_enabled")
	require.Contains(t, initial, "allow_user_view_error_requests")
	// 平台托管模式 (#59): not stored means off.
	require.Contains(t, initial, "gatex_managed_mode")
	require.False(t, initial["gatex_managed_mode"])
	_, stored := e.settingValue("gatex_managed_mode")
	require.False(t, stored)

	// One key written; the answer is every switch; nothing else changes.
	after := answer(e.do("PATCH", base+"/admin/settings", adm.jwt, gin.H{"model_plaza_enabled": !initial["model_plaza_enabled"]}))
	require.Equal(t, !initial["model_plaza_enabled"], after["model_plaza_enabled"])
	require.Equal(t, initial["ops_monitoring_enabled"], after["ops_monitoring_enabled"])
	require.Equal(t, initial["allow_user_view_error_requests"], after["allow_user_view_error_requests"])
	site, _ := e.settingValue("site_name")
	require.Equal(t, "Sentinel", site)
	require.Zero(t, ops.n.Load())

	// Public settings see the new value at once (no stale cache).
	pub, err := e.settingSvc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, after["model_plaza_enabled"], pub.ModelPlazaEnabled)

	// Two keys at once; the ops snapshot is reloaded for ops_monitoring_enabled.
	after = answer(e.do("PATCH", base+"/admin/settings", adm.jwt, gin.H{"ops_monitoring_enabled": false, "allow_user_view_error_requests": true}))
	require.False(t, after["ops_monitoring_enabled"])
	require.True(t, after["allow_user_view_error_requests"])
	require.EqualValues(t, 1, ops.n.Load())
	v, _ := e.settingValue("ops_monitoring_enabled")
	require.Equal(t, "false", v)
	require.Equal(t, after, get())

	// 平台托管模式 is stored in the same table, as upstream stores a bool; the ops
	// snapshot is not reloaded for it.
	after = answer(e.do("PATCH", base+"/admin/settings", adm.jwt, gin.H{"gatex_managed_mode": true}))
	require.True(t, after["gatex_managed_mode"])
	require.False(t, after["ops_monitoring_enabled"])
	v, _ = e.settingValue("gatex_managed_mode")
	require.Equal(t, "true", v)
	require.EqualValues(t, 1, ops.n.Load())
	require.Equal(t, after, get())

	// Refused writes change nothing.
	for _, body := range []any{
		gin.H{},
		gin.H{"backend_mode_enabled": true},
		gin.H{"openai_advanced_scheduler_enabled": false},
		gin.H{"model_plaza_enabled": nil},
		gin.H{"model_plaza_enabled": "true"},
		gin.H{"model_plaza_enabled": 1},
		gin.H{"gatex_managed_mode": "false"},
		`[]`,
		`not json`,
	} {
		r := e.do("PATCH", base+"/admin/settings", adm.jwt, body)
		require.Equal(t, 400, r.Status, "%v: %s", body, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason)
	}
	require.Equal(t, after, get())
	sched, _ := e.settingValue("openai_advanced_scheduler_enabled")
	require.Equal(t, "true", sched)
}

func TestSystemSettingsPlatformAdminOnly(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	as := e.firstLogin(e.createMember(adm, ta, "alice@example.com", "team_admin"))
	bs := e.firstLogin(e.createMember(adm, ta, "bob@example.com", "team_member"))

	for _, tok := range []string{as.jwt, bs.jwt} {
		require.Equal(t, 403, e.do("GET", base+"/admin/settings", tok, nil).Status)
		require.Equal(t, 403, e.do("PATCH", base+"/admin/settings", tok, gin.H{"model_plaza_enabled": true}).Status)
		require.Equal(t, 403, e.do("PATCH", base+"/admin/settings", tok, gin.H{"gatex_managed_mode": true}).Status)
	}
	_, stored := e.settingValue("gatex_managed_mode")
	require.False(t, stored, "a team administrator cannot turn 平台托管模式 on")
	require.Equal(t, 401, e.do("PATCH", base+"/admin/settings", "", gin.H{"model_plaza_enabled": true}).Status)
	// The GateX session token is not an upstream JWT.
	require.Equal(t, 401, e.do("PATCH", base+"/admin/settings", adm.gxs, gin.H{"model_plaza_enabled": true}).Status)
	v, ok := e.settingValue("model_plaza_enabled")
	require.True(t, !ok || v != "true", "refused writes leave the value alone")
}
