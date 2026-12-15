package httpapi

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/web"
)

// menuRolePlatformAdmin is the menu role of a platform admin, whose member
// role is team_admin (of the root team). The other two are the member roles.
const menuRolePlatformAdmin = "platform_admin"

type menuEntry struct {
	Key         string            `json:"key"`
	LabelKey    string            `json:"label_key"`
	Labels      map[string]string `json:"labels"`
	Icon        string            `json:"icon"`
	Description string            `json:"description"`
	Roles       []string          `json:"roles"`
	Enabled     bool              `json:"enabled"`
	App         string            `json:"app"`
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
	Key         string            `json:"key"`
	Icon        string            `json:"icon"`
	Labels      map[string]string `json:"labels"`
	Description string            `json:"description,omitempty"`
	Path        string            `json:"path,omitempty"`
	ActiveFor   []string          `json:"active_for,omitempty"`
	Children    []menuItemResp    `json:"children,omitempty"`
}

type menuResp struct {
	Role  string         `json:"role"`
	Items []menuItemResp `json:"items"`
}

func menuEntries(items []portalmenu.Item) []menuEntry {
	out := make([]menuEntry, 0, len(items))
	for _, item := range items {
		entry := menuEntry{Key: item.Key, LabelKey: "", Labels: item.Labels, Icon: item.Icon,
			Description: item.Description, Roles: item.Roles, Enabled: item.Enabled, App: item.App, Capability: item.Capability,
			PathFor: item.PathFor, ActiveFor: item.ActiveFor, Children: menuEntries(item.Children)}
		if item.Path != nil {
			entry.Path = *item.Path
		}
		out = append(out, entry)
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

// capabilityHigressImport gates Higress 迁移: on only where gatex.higress_import.enabled is (the page's API is
// registered only then; see registerHigressImport).
const capabilityHigressImport = "gatex.higress_import"

func menuPath(app, path string) string {
	if path == "" {
		return ""
	}
	prefix := "/app/gatex"
	if app == "aistack" {
		prefix = "/app/aistack"
	}
	return prefix + path
}

// menuFor returns the entries a role sees; groups without any are dropped. An
// entry whose capability is known to be off is hidden, an unknown one shown.
func menuFor(entries []menuEntry, role string, caps map[string]bool) []menuItemResp {
	out := make([]menuItemResp, 0, len(entries))
	for _, e := range entries {
		if !e.Enabled || !slices.Contains(e.Roles, role) {
			continue
		}
		if on, known := caps[e.Capability]; known && !on {
			continue
		}
		item := menuItemResp{Key: e.Key, Labels: e.Labels, Icon: e.Icon,
			Description: e.Description, Path: menuPath(e.App, e.Path), ActiveFor: slices.Clone(e.ActiveFor)}
		if p, ok := e.PathFor[role]; ok {
			item.Path = menuPath(e.App, p)
		}
		for i, path := range item.ActiveFor {
			item.ActiveFor[i] = menuPath(e.App, path)
		}
		item.Children = menuFor(e.Children, role, caps)
		if e.App == "" && len(item.Children) == 0 {
			continue
		}
		out = append(out, item)
	}
	return out
}

// withMenuPrefixes rewrites the authored /app/gatex and /app/aistack prefixes onto the derived ones (see
// web.MenuRoutePrefixes), wherever the composed-prefix scheme is on. An empty prefix keeps the authored one.
func withMenuPrefixes(items []menuItemResp, gatexPrefix, aistackPrefix string) []menuItemResp {
	replace := func(p string) string {
		switch {
		case gatexPrefix != "" && (p == "/app/gatex" || strings.HasPrefix(p, "/app/gatex/")):
			return gatexPrefix + p[len("/app/gatex"):]
		case aistackPrefix != "" && (p == "/app/aistack" || strings.HasPrefix(p, "/app/aistack/")):
			return aistackPrefix + p[len("/app/aistack"):]
		}
		return p
	}
	out := make([]menuItemResp, 0, len(items))
	for _, it := range items {
		it.Path = replace(it.Path)
		if len(it.ActiveFor) > 0 {
			// menuItemResp.ActiveFor aliases the parsed file's slice: copy before rewriting in place.
			it.ActiveFor = slices.Clone(it.ActiveFor)
			for i, p := range it.ActiveFor {
				it.ActiveFor[i] = replace(p)
			}
		}
		if it.Children != nil {
			it.Children = withMenuPrefixes(it.Children, gatexPrefix, aistackPrefix)
		}
		out = append(out, it)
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
	caps := map[string]bool{}
	if sc.Platform { // the only role with AIStack pages
		maps.Copy(caps, a.aistackCapabilities(c.Request.Context()))
	}
	// GateX's own server switches gate their entries the same way (always known: on or off).
	caps[capabilityHigressImport] = a.d.HigressImport != nil
	stored, err := a.d.PortalMenus.List(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	items := menuFor(menuEntries(stored), role, caps)
	if gatexPrefix, aistackPrefix := web.MenuRoutePrefixes(); gatexPrefix != "" || aistackPrefix != "" {
		items = withMenuPrefixes(items, gatexPrefix, aistackPrefix)
	}
	response.Success(c, menuResp{Role: role, Items: items})
}
