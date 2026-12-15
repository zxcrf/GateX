package web

import (
	"encoding/json"
	"log"
	"os"
	"strings"

	"github.com/spf13/viper"
)

// portalConfigJSON mirrors gatex-web/src/portal/config.ts (PortalConfig). The Go side only
// rewrites the derived path fields; everything else (titles, entries, upstream prefixes) stays
// as authored in public/portal.config.json so the file remains the single source of truth.
type portalConfigJSON struct {
	Portal struct {
		Title       string `json:"title"`
		Favicon     string `json:"favicon"`
		ContextPath string `json:"contextPath"`
	} `json:"portal"`
	Apps struct {
		Gatex   portalAppJSON `json:"gatex"`
		Aistack portalAppJSON `json:"aistack"`
	} `json:"apps"`
	// Development is carried through untouched: Go only rewrites the production path fields.
	Development json.RawMessage `json:"development,omitempty"`
}

type portalAppJSON struct {
	Label       string `json:"label"`
	DevEntry    string `json:"devEntry,omitempty"`
	ProdEntry   string `json:"prodEntry"`
	RoutePrefix string `json:"routePrefix"`
	APIPrefix   string `json:"apiPrefix"`
	ContextPath string `json:"contextPath,omitempty"`
	BasePath    string `json:"basePath,omitempty"`
	RemotePath  string `json:"remotePath,omitempty"`
}

// portalPathOverrides 总是启用派生前缀：未设 env 时用默认三值（/gatex、/portal、/aistack），
// 因此 portal.config.json 不再保存任何路径字段，全部由这三个值生成。
func portalPathOverrides() (portalCtx, aistackCtx string, enabled bool) {
	if v := os.Getenv("PORTAL_CONTEXT_PATH"); v != "" {
		portalCtx = v
	} else {
		portalCtx = viper.GetString("gatex.portal_context_path")
	}
	if v := os.Getenv("AISTACK_CONTEXT_PATH"); v != "" {
		aistackCtx = v
	} else {
		aistackCtx = viper.GetString("gatex.aistack_context_path")
	}
	gatexCtx := os.Getenv("GATEX_CONTEXT_PATH")
	if gatexCtx == "" {
		gatexCtx = viper.GetString("gatex.context_path")
	}
	// 空值用显式默认，不能走 NormalizeContextPath（它会把 "" 当 /gatex）。
	if portalCtx == "" {
		portalCtx = "/portal"
	} else if p, ok := NormalizeContextPath(portalCtx); ok {
		portalCtx = p
	} else {
		log.Printf("Warning: gatex.portal_context_path=%q is not a usable path; falling back to /portal", portalCtx)
		portalCtx = "/portal"
	}
	if aistackCtx == "" {
		aistackCtx = "/aistack"
	} else if a, ok := NormalizeContextPath(aistackCtx); ok {
		aistackCtx = a
	} else {
		log.Printf("Warning: gatex.aistack_context_path=%q is not a usable path; falling back to /aistack", aistackCtx)
		aistackCtx = "/aistack"
	}
	if g, ok := NormalizeContextPath(gatexCtx); ok {
		gatexCtx = g
	} else {
		gatexCtx = "/gatex"
	}
	_ = gatexCtx // derivePortalConfig 通过 ContextPath() 取 GateX 段，这里只确保一致性
	return portalCtx, aistackCtx, true
}

// MenuRoutePrefixes returns the prefixes the Portal menu paths are served under, derived from the same
// three values that drive portal.config.json (portalPathOverrides + gatex.context_path). The Portal menu
// (handlers_menu.go) rewrites its authored /app/gatex and /app/aistack prefixes onto these before answering;
// when the composed scheme is off, both are empty and the menu keeps the authored prefixes.
func MenuRoutePrefixes() (gatexPrefix, aistackPrefix string) {
	portalCtx, aistackCtx, enabled := portalPathOverrides()
	if !enabled {
		return "", ""
	}
	return joinPrefix(portalCtx, ContextPath()), joinPrefix(portalCtx, aistackCtx)
}

// derivePortalConfig rewrites only the composed prefixes onto an authored base config.
// Browser-visible AIStack API does not keep /token (user decision): its apiPrefix is
// routePrefix + /api; basePath (/token) remains the upstream prefix the gateway rewrites to.
func derivePortalConfig(base []byte, gatexCtx, portalCtx, aistackCtx string) ([]byte, error) {
	var cfg portalConfigJSON
	if err := json.Unmarshal(base, &cfg); err != nil {
		return nil, err
	}

	cfg.Portal.ContextPath = portalCtx

	gatexRoute := joinPrefix(portalCtx, gatexCtx)
	cfg.Apps.Gatex.ContextPath = gatexCtx
	cfg.Apps.Gatex.RoutePrefix = gatexRoute
	cfg.Apps.Gatex.APIPrefix = gatexRoute + "/api"
	cfg.Apps.Gatex.ProdEntry = gatexCtx + "/"

	aistackRoute := joinPrefix(portalCtx, aistackCtx)
	cfg.Apps.Aistack.ContextPath = aistackCtx
	cfg.Apps.Aistack.RoutePrefix = aistackRoute
	cfg.Apps.Aistack.APIPrefix = aistackRoute + "/api"
	// basePath (/token) and prodEntry/remotePath stay as authored.

	return json.Marshal(cfg)
}

func joinPrefix(base, segment string) string {
	base = strings.TrimSuffix(base, "/")
	segment = strings.TrimPrefix(segment, "/")
	if base == "" || base == "/" {
		return "/" + segment
	}
	return base + "/" + segment
}
