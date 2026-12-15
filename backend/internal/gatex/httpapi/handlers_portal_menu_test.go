//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
)

type fakePortalMenus struct {
	items     []portalmenu.Item
	listCalls int
	created   portalmenu.Item
	updated   portalmenu.Item
	deleted   int64
	err       error
}

func (f *fakePortalMenus) List(context.Context) ([]portalmenu.Item, error) {
	f.listCalls++
	return f.items, f.err
}
func (f *fakePortalMenus) Create(_ context.Context, item portalmenu.Item) (portalmenu.Item, error) {
	f.created = item
	item.ID = 9
	item.CreatedAt = time.Unix(1, 0)
	item.UpdatedAt = item.CreatedAt
	return item, f.err
}
func (f *fakePortalMenus) Update(_ context.Context, id int64, item portalmenu.Item) (portalmenu.Item, error) {
	item.ID = id
	f.updated = item
	return item, f.err
}
func (f *fakePortalMenus) Delete(_ context.Context, id int64) error { f.deleted = id; return f.err }

func portalMenuTestRouter(f *fakePortalMenus) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	a := &API{d: Deps{PortalMenus: f}}
	g := r.Group("/admin")
	g.GET("/portal-menus", a.listPortalMenus)
	g.POST("/portal-menus", a.createPortalMenu)
	g.PUT("/portal-menus/:id", a.updatePortalMenu)
	g.DELETE("/portal-menus/:id", a.deletePortalMenu)
	return r
}

func doPortalMenuRequest(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestPortalMenuAdminCRUD(t *testing.T) {
	path := "/menus"
	parentID := int64(1)
	f := &fakePortalMenus{items: []portalmenu.Item{{ID: 1, Key: "system", Labels: map[string]string{"zh-CN": "系统"}, Icon: "cog",
		Roles: []string{portalmenu.RolePlatformAdmin}, Enabled: false, Children: []portalmenu.Item{}}}}
	r := portalMenuTestRouter(f)

	w := doPortalMenuRequest(r, http.MethodGet, "/admin/portal-menus", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"enabled":false`)
	require.Contains(t, w.Body.String(), `"children":[]`)

	body := `{"parent_id":1,"key":"custom-page","labels":{"zh-CN":"页面"},"icon":"customIcon","app":"gatex","path":"/menus","roles":["platform_admin"],"path_for":{},"active_for":[],"capability":"","sort_order":3,"enabled":true}`
	w = doPortalMenuRequest(r, http.MethodPost, "/admin/portal-menus", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"icon":"customIcon"`)
	require.Equal(t, "custom-page", f.created.Key)
	require.Equal(t, parentID, *f.created.ParentID)
	require.Equal(t, path, *f.created.Path)
	var created struct{ Data portalmenu.Item }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, int64(9), created.Data.ID)
	require.NotZero(t, created.Data.CreatedAt)

	w = doPortalMenuRequest(r, http.MethodPut, "/admin/portal-menus/9", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(9), f.updated.ID)
	require.Equal(t, "custom-page", f.updated.Key)
	require.Contains(t, w.Body.String(), `"icon":"customIcon"`)

	w = doPortalMenuRequest(r, http.MethodDelete, "/admin/portal-menus/9", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(9), f.deleted)
}

func TestPortalMenuOfLoadsServiceEntries(t *testing.T) {
	path := "/from-db"
	parentID := int64(1)
	f := &fakePortalMenus{items: []portalmenu.Item{{ID: 1, Key: "db-group", Labels: map[string]string{"zh-CN": "数据库"}, Icon: "customGroup",
		Roles: []string{portalmenu.RolePlatformAdmin}, Enabled: true, Children: []portalmenu.Item{{
			ID: 2, ParentID: &parentID, Key: "db-page", Labels: map[string]string{"zh-CN": "数据库页面"},
			Icon: "customIcon", App: "gatex", Path: &path, Roles: []string{portalmenu.RolePlatformAdmin}, Enabled: true,
		}}}}}
	a := &API{d: Deps{PortalMenus: f}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/gatex/team/menu", nil)
	c.Set(string(keyScope), Scope{Platform: true})
	a.portalMenuOf(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, f.listCalls)
	require.Contains(t, w.Body.String(), "db-page")
	require.Contains(t, w.Body.String(), "/from-db")
	require.Contains(t, w.Body.String(), `"icon":"customGroup"`)
	require.Contains(t, w.Body.String(), `"icon":"customIcon"`)
	require.NotContains(t, w.Body.String(), "aistack-benchmark-tasks")
}

func TestPortalMenuAdminErrors(t *testing.T) {
	f := &fakePortalMenus{}
	r := portalMenuTestRouter(f)
	w := doPortalMenuRequest(r, http.MethodPut, "/admin/portal-menus/nope", `{}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), ReasonInvalidRequest)

	f.err = portalmenu.ErrHasChildren
	w = doPortalMenuRequest(r, http.MethodDelete, "/admin/portal-menus/1", "")
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "GATEX_PORTAL_MENU_HAS_CHILDREN")

	f.err = portalmenu.ErrInvalidInput
	w = doPortalMenuRequest(r, http.MethodPost, "/admin/portal-menus", `{}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), ReasonInvalidRequest)
}
