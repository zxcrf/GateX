//go:build integration

package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
)

func TestPortalMenuMigrationAndStoreCRUD(t *testing.T) {
	e := newEnv(t)
	svc := portalmenu.New(e.st)
	ctx := context.Background()

	roots, err := svc.List(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, roots)
	var dashboard, management *portalmenu.Item
	for _, root := range roots {
		require.NotEmpty(t, root.Labels["zh-CN"], root.Key)
		require.NotEmpty(t, root.Roles, root.Key)
		for i := range root.Children {
			page := &root.Children[i]
			require.NotEmpty(t, page.Labels["zh-CN"], page.Key)
			require.NotEmpty(t, page.Roles, page.Key)
			require.NotNil(t, page.Path)
			switch page.Key {
			case "dashboard":
				dashboard = page
			case "p-portal-menus":
				management = page
			}
		}
	}
	require.NotNil(t, dashboard)
	require.Equal(t, "gatex", dashboard.App)
	require.Equal(t, "/dashboard", *dashboard.Path)
	require.Equal(t, "仪表盘", dashboard.Labels["zh-CN"])
	require.Equal(t, "dashboard", dashboard.Icon)
	require.Equal(t, "/platform/dashboard", dashboard.PathFor[portalmenu.RolePlatformAdmin])
	require.NotNil(t, management)
	require.Equal(t, map[string]string{"zh-CN": "菜单管理", "en": "Menu Management"}, management.Labels)
	require.Equal(t, "gear", management.Icon)
	require.Equal(t, "/platform/portal-menus", *management.Path)

	group, err := svc.Create(ctx, portalmenu.Item{Key: "test-group", Labels: map[string]string{"zh-CN": "测试"}, Icon: "testGroup",
		Roles: []string{portalmenu.RolePlatformAdmin}, SortOrder: 99, Enabled: true})
	require.NoError(t, err)
	require.NotZero(t, group.ID)
	require.NotZero(t, group.CreatedAt)
	path := "/test-page"
	page, err := svc.Create(ctx, portalmenu.Item{ParentID: &group.ID, Key: "test-page",
		Labels: map[string]string{"zh-CN": "测试页面"}, Icon: "customIcon", App: "gatex", Path: &path,
		Roles: []string{portalmenu.RolePlatformAdmin}, Enabled: true})
	require.NoError(t, err)
	require.ErrorIs(t, svc.Delete(ctx, group.ID), portalmenu.ErrHasChildren)

	page.Labels["zh-CN"] = "新测试页面"
	page.Icon = "updatedIcon"
	page.SortOrder = 4
	updated, err := svc.Update(ctx, page.ID, page)
	require.NoError(t, err)
	require.Equal(t, "新测试页面", updated.Labels["zh-CN"])
	require.Equal(t, "updatedIcon", updated.Icon)
	require.Equal(t, 4, updated.SortOrder)
	require.NoError(t, svc.Delete(ctx, page.ID))
	require.NoError(t, svc.Delete(ctx, group.ID))
}
