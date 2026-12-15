//go:build embed

package web

import (
	"embed"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
)

// ConsoleEnabledKey switches the upstream console under /console/ on (config.yaml
// gatex.console, env GATEX_CONSOLE). Default off: /console/* answers 404 and the
// upstream-only routes are not forwarded there. Read once at startup from the
// process-wide viper that config.Load populates.
//
// It only closes the entry: /api/v1/admin/* stays open to administrators (the
// GateX pages use it), so this is not a security boundary. The first-run setup
// wizard (ServeGateXSetupFrontend) is a separate server and is not affected.
const ConsoleEnabledKey = "gatex.console"

// consoleGuardTag is injected before </head> of the console index.html; the guard is a file of
// the GateX app, so it lives under the context path.
func consoleGuardTag(contextPath string) string {
	return `<script src="` + contextBase(contextPath) + `console-guard.js"></script>`
}

var headCloseRe = regexp.MustCompile(`(?i)</head>`)

//go:embed all:gatexdist
var gatexFS embed.FS

// GateXFrontendServer serves the GateX app under its context path (ContextPath, default /gatex)
// and, when enabled, the upstream console under "/console/".
type GateXFrontendServer struct {
	console *FrontendServer
	app     *FrontendServer // nil in degraded mode (no gatexdist/index.html)
	// portal is the Portal entry (gatexdist/portal/index.html, gatex-web's second entry): it
	// answers / and /app/* at the site root whatever the context path, because the embedded apps'
	// routes are /app/gatex/* and /app/aistack/*. nil when the build has no Portal.
	portal *FrontendServer
	// consoleEnabled serves /console/*; off, it answers 404. Degraded mode serves
	// the console regardless (it is then the only UI).
	consoleEnabled bool
	// contextPath is "/" or "/gatex" (no trailing slash).
	contextPath string
	// portalContextPath is the derived Portal base prefix (e.g. "/portal") when
	// PORTAL_CONTEXT_PATH/AISTACK_CONTEXT_PATH activate the composed-prefix scheme; "" otherwise.
	portalContextPath string
}

// NewGateXFrontendServer builds the dual-SPA server from the embedded dist and gatexdist trees.
func NewGateXFrontendServer(settingsProvider PublicSettingsProvider) (*GateXFrontendServer, error) {
	consoleFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		return nil, err
	}
	appFS, err := fs.Sub(gatexFS, "gatexdist")
	if err != nil {
		return nil, err
	}
	return newGateXFrontendServer(consoleFS, appFS, settingsProvider, filepath.Join("data", "public"), viper.GetBool(ConsoleEnabledKey), ContextPath())
}

func newGateXFrontendServer(consoleFS, appFS fs.FS, settings PublicSettingsProvider, overrideRoot string, consoleEnabled bool, contextPath string) (*GateXFrontendServer, error) {
	guard := consoleGuardTag(contextPath)
	console, err := newFrontendServerFromFS(consoleFS, settings, filepath.Join(overrideRoot, "console"), func(html []byte) []byte {
		return injectConsoleGuard(html, guard)
	})
	if err != nil {
		return nil, err
	}
	s := &GateXFrontendServer{console: console, consoleEnabled: consoleEnabled, contextPath: contextPath}
	if _, err := fs.Stat(appFS, "index.html"); err != nil {
		log.Printf("Warning: gatexdist/index.html not found, GateX app disabled; redirecting to /console/")
		return s, nil
	}
	appFS, err = withContextBase(appFS, contextBase(contextPath))
	if err != nil {
		return nil, err
	}
	if portalCtx, aistackCtx, enabled := portalPathOverrides(); enabled {
		s.portalContextPath = portalCtx
		if base, readErr := fs.ReadFile(appFS, "portal.config.json"); readErr == nil {
			if derived, deriveErr := derivePortalConfig(base, contextPath, portalCtx, aistackCtx); deriveErr == nil {
				appFS = withPortalConfigOverride(appFS, derived)
			}
		}
	}
	app, err := newFrontendServerFromFS(appFS, settings, overrideRoot, nil)
	if err != nil {
		return nil, err
	}
	s.app = app
	if _, err := fs.Stat(appFS, portalIndex); err == nil {
		portalFS, err := fs.Sub(appFS, path.Dir(portalIndex))
		if err != nil {
			return nil, err
		}
		// Only its index.html is served from here; its assets are the app's (/<context>/assets/).
		if s.portal, err = newFrontendServerFromFS(portalFS, settings, filepath.Join(overrideRoot, "portal"), nil); err != nil {
			return nil, err
		}
	}
	return s, nil
}

const portalIndex = "portal/index.html"

// portalCSP is the Portal page's policy, derived from the configured one. qiankun 3 runs the
// embedded apps from blob: URLs and injects an inline import map without a nonce
// (@qiankunjs/sandbox README, "Content Security Policy"), so script-src drops its nonce (a nonce
// would make browsers ignore 'unsafe-inline') and gains 'unsafe-inline' and blob:; style-src
// gains blob: for the isolated stylesheets. 'unsafe-eval' is not needed. Only the Portal page
// gets this; the GateX app's own pages keep the configured policy.
func portalCSP(csp string) string {
	parts := strings.Split(csp, ";")
	for i, p := range parts {
		fields := strings.Fields(p)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "script-src":
			kept := []string{fields[0]}
			for _, f := range fields[1:] {
				if !strings.HasPrefix(f, "'nonce-") {
					kept = append(kept, f)
				}
			}
			fields = withSources(kept, "'unsafe-inline'", "blob:")
		case "style-src":
			fields = withSources(fields, "blob:")
		default:
			continue
		}
		parts[i] = strings.Join(fields, " ")
		if i > 0 {
			parts[i] = " " + parts[i]
		}
	}
	return strings.Join(parts, ";")
}

func withSources(fields []string, add ...string) []string {
	for _, a := range add {
		present := false
		for _, f := range fields[1:] {
			if f == a {
				present = true
				break
			}
		}
		if !present {
			fields = append(fields, a)
		}
	}
	return fields
}

// isPortalPath reports whether a page request belongs to the Portal: the authored /app and below,
// the derived portal context (e.g. /portal) when the composed-prefix scheme is enabled, and the site
// root unless the GateX app itself lives there.
func (s *GateXFrontendServer) isPortalPath(p string) bool {
	if p == "/app" || strings.HasPrefix(p, "/app/") {
		return true
	}
	if s.portalContextPath != "" && s.portalContextPath != "/" &&
		(p == s.portalContextPath || strings.HasPrefix(p, s.portalContextPath+"/")) {
		return true
	}
	return p == "/" && s.contextPath != "/" && s.contextPath != ""
}

func newFrontendServerFromFS(distFS fs.FS, settings PublicSettingsProvider, overrideDir string, transform func([]byte) []byte) (*FrontendServer, error) {
	file, err := distFS.Open("index.html")
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	baseHTML, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if transform != nil {
		baseHTML = transform(baseHTML)
	}
	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)
	return &FrontendServer{
		distFS:      distFS,
		fileServer:  http.FileServer(http.FS(distFS)),
		baseHTML:    baseHTML,
		cache:       cache,
		settings:    settings,
		overrideDir: overrideDir,
	}, nil
}

// injectConsoleGuard inserts the guard script tag immediately before the first </head>
// (case-insensitive); unchanged if absent.
func injectConsoleGuard(html []byte, tag string) []byte {
	loc := headCloseRe.FindIndex(html)
	if loc == nil {
		return html
	}
	out := make([]byte, 0, len(html)+len(tag))
	out = append(out, html[:loc[0]]...)
	out = append(out, tag...)
	return append(out, html[loc[0]:]...)
}

// InvalidateCache invalidates both servers' HTML caches.
func (s *GateXFrontendServer) InvalidateCache() {
	if s == nil {
		return
	}
	s.console.InvalidateCache()
	s.app.InvalidateCache()
	s.portal.InvalidateCache()
}

// Middleware returns the Gin middleware handler.
func (s *GateXFrontendServer) Middleware() gin.HandlerFunc {
	consoleHandler := s.console.Middleware()
	var appHandler gin.HandlerFunc
	if s.app != nil {
		appHandler = s.app.Middleware()
	}
	consoleOn := s.consoleEnabled || s.app == nil
	return func(c *gin.Context) {
		path := c.Request.URL.Path

		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		if !consoleOn && isConsolePath(path) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}

		if path == consolePrefix {
			target := "/console/"
			if q := c.Request.URL.RawQuery; q != "" {
				target += "?" + q
			}
			c.Redirect(http.StatusMovedPermanently, target)
			c.Abort()
			return
		}

		if isConsolePath(path) {
			stripped := stripConsolePrefix(path)
			// The upstream middleware would c.Next() on its API-bypass prefixes while the
			// path is rewritten; serve the console SPA index directly instead.
			if shouldBypassEmbeddedFrontend(stripped) {
				s.console.serveIndexHTML(c)
				return
			}
			u := c.Request.URL
			origPath, origRaw := u.Path, u.RawPath
			defer func() { u.Path, u.RawPath = origPath, origRaw }()
			u.Path, u.RawPath = stripped, ""
			consoleHandler(c)
			return
		}

		// With the console off, these upstream-only routes fall through to the GateX app.
		if m := c.Request.Method; consoleOn && (m == http.MethodGet || m == http.MethodHead) {
			if target, ok := consoleForwardTarget(path, c.Request.URL.RawQuery); ok {
				c.Redirect(http.StatusFound, target)
				c.Abort()
				return
			}
		}

		if m := c.Request.Method; s.portal != nil && (m == http.MethodGet || m == http.MethodHead) && s.isPortalPath(path) {
			h := c.Writer.Header()
			if csp := h.Get("Content-Security-Policy"); csp != "" {
				h.Set("Content-Security-Policy", portalCSP(csp))
			}
			s.portal.serveIndexHTML(c)
			return
		}

		if appHandler == nil {
			// Degraded mode: keep root-level console files (favicon, logo) reachable, send the rest to the console.
			if clean := strings.TrimPrefix(path, "/"); clean != "" && s.console.fileExists(clean) {
				consoleHandler(c)
				return
			}
			c.Redirect(http.StatusFound, "/console/")
			c.Abort()
			return
		}

		rel, inApp := s.appPath(path)
		if !inApp {
			// Outside the context path: pages bookmarked before it existed (/, /login, /platform/...)
			// move under it. Anything else is left to the routes.
			if m := c.Request.Method; m == http.MethodGet || m == http.MethodHead {
				target := url.URL{Path: s.contextPath + path, RawQuery: c.Request.URL.RawQuery}
				c.Redirect(http.StatusFound, target.String())
				c.Abort()
				return
			}
			c.Next()
			return
		}
		if rel == "" {
			target := url.URL{Path: s.contextPath + "/", RawQuery: c.Request.URL.RawQuery}
			c.Redirect(http.StatusMovedPermanently, target.String())
			c.Abort()
			return
		}

		// Missing build files must 404 rather than fall back to an SPA index.
		if strings.HasPrefix(rel, "/assets/") {
			clean := strings.TrimPrefix(rel, "/")
			if !s.app.fileExists(clean) {
				if !s.app.tryServeOverride(c, clean) {
					c.Status(http.StatusNotFound)
					c.Abort()
				}
				return
			}
		}
		// Under the context path every path is the app's, API look-alikes included.
		if shouldBypassEmbeddedFrontend(rel) {
			s.app.serveIndexHTML(c)
			return
		}
		u := c.Request.URL
		origPath, origRaw := u.Path, u.RawPath
		defer func() { u.Path, u.RawPath = origPath, origRaw }()
		u.Path, u.RawPath = rel, ""
		appHandler(c)
	}
}

// appPath maps a request path to the app's own path ("/..."): ok is false outside the context
// path; rel is "" for the context path itself without its trailing slash.
func (s *GateXFrontendServer) appPath(p string) (rel string, ok bool) {
	cp := s.contextPath
	switch {
	case cp == "/" || cp == "":
		return p, true
	case p == cp:
		return "", true
	case strings.HasPrefix(p, cp+"/"):
		return strings.TrimPrefix(p, cp), true
	}
	return "", false
}

// ServeGateXSetupFrontend serves the first-run setup wizard: the upstream SPA (built with base
// /console/) under /console/, and a no-store 302 to /console/setup for every other GET/HEAD path.
//
// Unlike normal mode it does NOT inject console-guard.js: the new app is not served during setup,
// and the guard would bounce the anonymous installer from /console/ to /login, which setup mode
// redirects back to /console/setup (a loop). There is no settings provider either, so index.html
// is served as built (only the CSP nonce placeholder is replaced).
func ServeGateXSetupFrontend() gin.HandlerFunc {
	distFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		panic("failed to get dist subdirectory: " + err.Error())
	}
	return newGateXSetupHandler(distFS)
}

func newGateXSetupHandler(distFS fs.FS) gin.HandlerFunc {
	fileServer := http.FileServer(http.FS(distFS))

	serveIndex := func(c *gin.Context) {
		file, err := distFS.Open("index.html")
		if err != nil {
			c.String(http.StatusNotFound, "Frontend not found")
			c.Abort()
			return
		}
		defer func() { _ = file.Close() }()
		content, err := io.ReadAll(file)
		if err != nil {
			c.String(http.StatusInternalServerError, "Failed to read index.html")
			c.Abort()
			return
		}
		content = replaceNoncePlaceholder(content, middleware.GetNonceFromContext(c))
		applyHTMLNoCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", content)
		c.Abort()
	}

	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}
		if m := c.Request.Method; m != http.MethodGet && m != http.MethodHead {
			c.Next()
			return
		}

		if path == consolePrefix {
			target := "/console/"
			if q := c.Request.URL.RawQuery; q != "" {
				target += "?" + q
			}
			c.Header("Cache-Control", "no-store")
			c.Redirect(http.StatusMovedPermanently, target)
			c.Abort()
			return
		}

		if !isConsolePath(path) {
			// 302 + no-store: after install the process restarts in normal mode and /login must not stay pinned here.
			c.Header("Cache-Control", "no-store")
			c.Redirect(http.StatusFound, "/console/setup")
			c.Abort()
			return
		}

		stripped := stripConsolePrefix(path)
		clean := strings.TrimPrefix(stripped, "/")
		if shouldBypassEmbeddedFrontend(stripped) || clean == "" || clean == "index.html" {
			serveIndex(c)
			return
		}
		if info, err := fs.Stat(distFS, clean); err != nil || info.IsDir() {
			serveIndex(c)
			return
		}

		u := c.Request.URL
		origPath, origRaw := u.Path, u.RawPath
		defer func() { u.Path, u.RawPath = origPath, origRaw }()
		u.Path, u.RawPath = stripped, ""
		applyStaticAssetCacheHeaders(c.Writer.Header(), clean)
		fileServer.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}
