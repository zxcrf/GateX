package migrations

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPortalMenuMigrationSeedsEverything(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0034_portal_menu_items.sql")
	require.NoError(t, err)
	sql := string(raw)
	for _, fragment := range []string{
		"CREATE TABLE IF NOT EXISTS portal_menu_items",
		"parent_id BIGINT",
		"icon VARCHAR(64) NOT NULL",
		"description TEXT NOT NULL DEFAULT ''",
		"ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT ''",
		"DROP COLUMN IF EXISTS label_key",
		"(parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)",
		"ON DELETE RESTRICT",
		"jsonb_typeof(labels) = 'object'",
		"jsonb_typeof(path_for) = 'object'",
		"jsonb_typeof(roles) = 'array'",
		"jsonb_typeof(active_for) = 'array'",
		"ON CONFLICT (key) DO NOTHING",
		"'p-portal-menus'",
		`"菜单管理"`,
		`"Menu Management"`,
	} {
		require.Contains(t, sql, fragment)
	}
	// The consolidated migration must not keep the legacy i18n column or deployment prefixes.
	require.NotContains(t, sql, "label_key,")
	require.NotContains(t, sql, "/app/gatex/")
	require.NotContains(t, sql, "/app/aistack/")

	legacy, err := os.ReadFile("../internal/gatex/httpapi/portal_menu.json")
	require.NoError(t, err)
	var entries []struct {
		Key      string `json:"key"`
		Icon     string `json:"icon"`
		Children []struct {
			Key  string `json:"key"`
			Icon string `json:"icon"`
		} `json:"children"`
	}
	require.NoError(t, json.Unmarshal(legacy, &entries))

	raw0036, err := FS.ReadFile("gatex_0036_add_playground_menu.sql")
	require.NoError(t, err)
	raw0039, err := FS.ReadFile("gatex_0039_portal_menu_billing_additions.sql")
	require.NoError(t, err)
	raw0040, err := FS.ReadFile("gatex_0040_portal_menu_usage_pivot.sql")
	require.NoError(t, err)
	raw0041, err := FS.ReadFile("gatex_0041_portal_menu_aistack_feat.sql")
	require.NoError(t, err)
	raw0046, err := FS.ReadFile("gatex_0046_portal_menu_business_board.sql")
	require.NoError(t, err)
	raw0052, err := FS.ReadFile("gatex_0052_portal_menu_jobs.sql")
	require.NoError(t, err)
	raw0059, err := FS.ReadFile("gatex_0059_portal_menu_ops_agent.sql")
	require.NoError(t, err)
	seedSQL := sql + "\n" + string(raw0036) + "\n" + string(raw0039) + "\n" + string(raw0040) + "\n" + string(raw0041) + "\n" + string(raw0046) + "\n" + string(raw0052) + "\n" + string(raw0059)

	statements := strings.Split(seedSQL, "ON CONFLICT (key) DO NOTHING")
	requireSeed := func(key, icon string) {
		t.Helper()
		if seeded, ok := iconsChangedBy0041[key]; ok {
			require.Contains(t, string(raw0041), "icon = '"+icon+"'", key)
			icon = seeded
		}
		for _, statement := range statements {
			if strings.Contains(statement, ",'"+key+"',") {
				require.Contains(t, statement, ",'"+icon+"',", key)
				require.Contains(t, statement, `"en"`, key)
				require.Contains(t, statement, `"zh-CN"`, key)
				return
			}
		}
		t.Fatalf("missing seed %s", key)
	}
	count := 1 // the menu-management page
	requireSeed("p-portal-menus", "gear")
	for _, group := range entries {
		count++
		requireSeed(group.Key, group.Icon)
		for _, page := range group.Children {
			count++
			requireSeed(page.Key, page.Icon)
		}
	}
	// Seeds that 0041 deletes again are in the SQL but no longer in the fixture.
	require.Equal(t, count+len(removedBy0041), strings.Count(seedSQL, "ON CONFLICT (key) DO NOTHING"))
	for _, key := range removedBy0041 {
		require.NotContains(t, string(legacy), `"`+key+`"`, key)
	}
}

// The fixture holds the icon after 0041; the seed still has the one before.
var iconsChangedBy0041 = map[string]string{
	"aistack-tokenizers":     "appstore",
	"aistack-test-templates": "appstore",
}

var removedBy0041 = []string{
	"aistack-inference-pools",
	"aistack-inference-tuning",
	"aistack-gpustack-chat",
	"aistack-model-evaluations",
	"aistack-host-checks",
	"aistack-operator-tracing",
}

func TestPortalMenuAIStackFeatMigration(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0041_portal_menu_aistack_feat.sql")
	require.NoError(t, err)
	sql := string(raw)
	deleteStmt := sql[strings.Index(sql, "DELETE FROM portal_menu_items"):strings.Index(sql, "INSERT INTO")]
	for _, key := range removedBy0041 {
		require.Contains(t, deleteStmt, "'"+key+"'", key)
	}
	require.Equal(t, len(removedBy0041), strings.Count(deleteStmt, "'aistack-"))
	for _, fragment := range []string{
		"'aistack-ops-dashboard'",
		`"运维看板"`,
		`"Ops Dashboard"`,
		"'/admin/ops-dashboard'",
		"WHERE key = 'aistack-resources'",
		`'"推理基准"'`,
		`'"分词器"'`,
		"icon = 'routingTable'",
		"icon = 'inbox'",
	} {
		require.Contains(t, sql, fragment)
	}
	require.NotContains(t, sql, "/app/aistack/")
}

func TestSplitModelPlazaMenuMigration(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0035_split_model_plaza_menu.sql")
	require.NoError(t, err)
	sql := string(raw)
	for _, fragment := range []string{
		"UPDATE portal_menu_items",
		`"模型广场"`,
		`"Model Plaza"`,
		`"platform_admin", "team_admin", "team_member"`,
		`"模型管理"`,
		`"Model Management"`,
	} {
		require.Contains(t, sql, fragment)
	}
}

func TestAddPlaygroundMenuMigration(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0036_add_playground_menu.sql")
	require.NoError(t, err)
	sql := string(raw)
	for _, fragment := range []string{
		"UPDATE portal_menu_items",
		`active_for = '["/catalog"]'::jsonb`,
		"'playground'",
		`"模型体验"`,
		`"Model Playground"`,
		"'message2'",
		"'/playground'",
		"ON CONFLICT (key) DO NOTHING",
	} {
		require.Contains(t, sql, fragment)
	}
}

func TestPortalMenuOpsAgentMigration(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0059_portal_menu_ops_agent.sql")
	require.NoError(t, err)
	sql := string(raw)
	for _, fragment := range []string{
		"INSERT INTO portal_menu_items",
		"WHERE key = 'system'",
		"'p-ops-agent'",
		`"运维智能体"`,
		`"Ops Agent"`,
		"'message2'",
		"'/platform/ops-agent'",
		"'[\"platform_admin\"]'",
		"48,TRUE",
		"ON CONFLICT (key) DO NOTHING",
	} {
		require.Contains(t, sql, fragment)
	}
	require.NotContains(t, sql, "/app/gatex/")
}

func TestPortalMenuJobsMigration(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0052_portal_menu_jobs.sql")
	require.NoError(t, err)
	sql := string(raw)
	for _, fragment := range []string{
		"INSERT INTO portal_menu_items",
		"WHERE key = 'system'",
		"'p-jobs'",
		`"后台任务与调度"`,
		`"Jobs & Schedules"`,
		"'calendarClock'",
		"'/platform/jobs'",
		"'[\"platform_admin\"]'",
		"45,TRUE",
		"ON CONFLICT (key) DO NOTHING",
	} {
		require.Contains(t, sql, fragment)
	}
	require.NotContains(t, sql, "/app/gatex/")
}
