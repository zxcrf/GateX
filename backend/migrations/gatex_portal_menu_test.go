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
	seedSQL := sql + "\n" + string(raw0036) + "\n" + string(raw0039) + "\n" + string(raw0040)

	statements := strings.Split(seedSQL, "ON CONFLICT (key) DO NOTHING")
	requireSeed := func(key, icon string) {
		t.Helper()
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
	require.Equal(t, count, strings.Count(seedSQL, "ON CONFLICT (key) DO NOTHING"))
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
