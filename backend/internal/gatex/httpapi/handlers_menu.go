package httpapi

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// menuRolePlatformAdmin is the menu role of a platform admin, whose member
// role is team_admin (of the root team). The other two are the member roles.
const menuRolePlatformAdmin = "platform_admin"

// portal_menu.json is the Portal's whole menu, in display order: groups and
// the pages under them. `roles` lists who sees a page (absent = everybody) and
// `path_for` the page a role lands on instead of `path`.
//
//go:embed portal_menu.json
var portalMenuJSON []byte

type menuEntry struct {
	Key      string   `json:"key"`
	LabelKey string   `json:"label_key"`
	Icon     string   `json:"icon"`
	Roles    []string `json:"roles"`
	// Capability is the AIStack part the page needs; AIStack redirects away
	// from the page while it is off, so the entry is hidden then.
	Capability string            `json:"capability"`
	Path       string            `json:"path"`
	PathFor    map[string]string `json:"path_for"`
	// ActiveFor are the path prefixes the entry is highlighted on.
	ActiveFor []string    `json:"active_for"`
	Children  []menuEntry `json:"children"`
}

// menuItemResp is an entry as one caller sees it: the roles are already applied.
type menuItemResp struct {
	Key       string         `json:"key"`
	LabelKey  string         `json:"label_key"`
	Icon      string         `json:"icon"`
	Path      string         `json:"path,omitempty"`
	ActiveFor []string       `json:"active_for,omitempty"`
	Children  []menuItemResp `json:"children,omitempty"`
}

type menuResp struct {
	Role  string         `json:"role"`
	Items []menuItemResp `json:"items"`
}

var portalMenu = mustParseMenu(portalMenuJSON)

func mustParseMenu(raw []byte) []menuEntry {
	var out []menuEntry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		panic(fmt.Sprintf("httpapi: portal_menu.json: %v", err))
	}
	return out
}

// capabilityTTL is how long AIStack's capabilities are kept, and
// capabilityTimeout how long the menu waits for them.
const (
	capabilityTTL     = time.Minute
	capabilityTimeout = 2 * time.Second
)

type capabilityCache struct {
	mu   sync.Mutex
	at   time.Time
	caps map[string]bool
}

// aistackCapabilities returns what AIStack has on and off. Unknown (no AIStack
// configured, or it has not answered yet) is an empty map; after a failure the
// last answer stays.
func (a *API) aistackCapabilities(ctx context.Context) map[string]bool {
	if a.d.AIStack == nil {
		return nil
	}
	cc := &a.capabilities
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if time.Since(cc.at) < capabilityTTL {
		return cc.caps
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), capabilityTimeout)
	defer cancel()
	if caps, err := a.d.AIStack.Capabilities(ctx); err == nil {
		cc.caps = caps
	}
	cc.at = time.Now()
	return cc.caps
}

// menuFor returns the entries a role sees; groups without any are dropped. An
// entry whose capability is known to be off is hidden, an unknown one shown.
func menuFor(entries []menuEntry, role string, caps map[string]bool) []menuItemResp {
	out := make([]menuItemResp, 0, len(entries))
	for _, e := range entries {
		if len(e.Roles) > 0 && !slices.Contains(e.Roles, role) {
			continue
		}
		if on, known := caps[e.Capability]; known && !on {
			continue
		}
		item := menuItemResp{Key: e.Key, LabelKey: e.LabelKey, Icon: e.Icon, Path: e.Path, ActiveFor: e.ActiveFor}
		if p, ok := e.PathFor[role]; ok {
			item.Path = p
		}
		if len(e.Children) > 0 {
			if item.Children = menuFor(e.Children, role, caps); len(item.Children) == 0 {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// portalMenuOf answers GET /team/menu: the Portal menu of the caller's role in
// the team the session selected. It decides what is shown, not what is
// allowed: every page's own API checks the caller again.
func (a *API) portalMenuOf(c *gin.Context) {
	sc := scopeOf(c)
	role := menuRolePlatformAdmin
	if !sc.Platform {
		if sc.Detail == nil {
			failReason(c, 403, ReasonNotMember, "no active team membership")
			return
		}
		role = sc.Detail.Role
	}
	var caps map[string]bool
	if sc.Platform { // the only role with AIStack pages
		caps = a.aistackCapabilities(c.Request.Context())
	}
	response.Success(c, menuResp{Role: role, Items: menuFor(portalMenu, role, caps)})
}
