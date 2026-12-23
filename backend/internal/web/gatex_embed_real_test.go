//go:build embed

package web

import (
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

// rootAbsAssets matches a root-absolute asset URL in an attribute or import() call.
var rootAbsAssets = regexp.MustCompile(`["']/assets/`)

// requireRealEmbed guards against silently shipping a degraded binary: every other test in this package
// uses fixture filesystems, so they pass even when gatexdist/ holds only .keep. These tests inspect the
// REAL embedded trees and fail unless both SPAs were built (make build-frontend).
func requireRealEmbed(t *testing.T) {
	t.Helper()
	if os.Getenv("GATEX_ALLOW_FIXTURE_EMBED") == "1" {
		t.Skip("GATEX_ALLOW_FIXTURE_EMBED=1: real embedded frontends not required")
	}
}

func readEmbedded(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("embedded %s is missing (%v). Build the frontends first: `make build-frontend`. "+
			"Runs against throwaway fixtures must set GATEX_ALLOW_FIXTURE_EMBED=1 explicitly.", name, err)
	}
	return string(b)
}

func TestRealEmbed_GateXAppBuiltWithPlaceholderBase(t *testing.T) {
	requireRealEmbed(t)
	html := readEmbedded(t, gatexFS, "gatexdist/index.html")
	if !strings.Contains(html, ContextPathPlaceholder+"assets/") || rootAbsAssets.MatchString(html) {
		t.Fatalf("gatexdist/index.html does not reference %sassets/ (built with a wrong base?); "+
			"rebuild with `make build-gatex-web`, or set GATEX_ALLOW_FIXTURE_EMBED=1 for fixture runs", ContextPathPlaceholder)
	}
}

// The Portal (gatex-web's second entry) is served at /app/* but loads its assets from the app's base.
func TestRealEmbed_PortalBuiltWithPlaceholderBase(t *testing.T) {
	requireRealEmbed(t)
	html := readEmbedded(t, gatexFS, "gatexdist/"+portalIndex)
	if !strings.Contains(html, ContextPathPlaceholder+"assets/") || rootAbsAssets.MatchString(html) {
		t.Fatalf("gatexdist/%s does not reference %sassets/; rebuild with `make build-gatex-web`", portalIndex, ContextPathPlaceholder)
	}
}

func TestRealEmbed_ConsoleBuiltWithConsoleBase(t *testing.T) {
	requireRealEmbed(t)
	html := readEmbedded(t, frontendFS, "dist/index.html")
	if !strings.Contains(html, "/console/assets/") {
		t.Fatalf("dist/index.html does not reference /console/assets/; the console must be built with " +
			"--base=/console/ (`make build-console`), or set GATEX_ALLOW_FIXTURE_EMBED=1 for fixture runs")
	}
	if rootAbsAssets.MatchString(html) {
		t.Fatalf("dist/index.html still references root-absolute /assets/; the console must be built with --base=/console/ (`make build-console`)")
	}
}

// Every file of the real app build, served under /gatex, carries /gatex/ and no placeholder.
func TestRealEmbed_GateXAppUnderContextPath(t *testing.T) {
	requireRealEmbed(t)
	appFS, err := fs.Sub(gatexFS, "gatexdist")
	if err != nil {
		t.Fatal(err)
	}
	served, err := withContextBase(appFS, "/gatex/")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	err = fs.WalkDir(served, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(served, p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), ContextPathPlaceholder) {
			t.Errorf("%s still contains %s", p, ContextPathPlaceholder)
		}
		if strings.Contains(string(b), `"/gatex/`) {
			found++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	html, _ := fs.ReadFile(served, "index.html")
	if !strings.Contains(string(html), `src="/gatex/assets/`) {
		t.Fatalf("index.html does not load its script from /gatex/assets/:\n%s", html)
	}
	if found < 2 {
		t.Fatalf("expected index.html and the entry chunk to carry the /gatex/ base, found %d files", found)
	}
}

func TestRealEmbed_ConsoleGuardPresent(t *testing.T) {
	requireRealEmbed(t)
	readEmbedded(t, gatexFS, "gatexdist/console-guard.js")
}

func TestRealEmbed_GateXAppUsesClassicEntry(t *testing.T) {
	requireRealEmbed(t)
	html := readEmbedded(t, gatexFS, "gatexdist/index.html")
	lowerHTML := strings.ToLower(html)
	if strings.Contains(lowerHTML, `type="module"`) || strings.Contains(lowerHTML, `type='module'`) {
		t.Fatalf("gatexdist/index.html must not contain a module script:\n%s", html)
	}
	if strings.Contains(lowerHTML, `rel="modulepreload"`) || strings.Contains(lowerHTML, `rel='modulepreload'`) {
		t.Fatalf("gatexdist/index.html must not contain modulepreload links:\n%s", html)
	}

	scriptTagRe := regexp.MustCompile(`(?is)<script\b[^>]*>`)
	entryAttrRe := regexp.MustCompile(`(?i)(?:\s|^)entry(?:\s*=|\s|>|/)`)
	srcAttrRe := regexp.MustCompile(`(?i)\bsrc=["']([^"']+)["']`)
	typeModuleRe := regexp.MustCompile(`(?i)\btype=["']?module["']?(?:\s|>|/)`)

	scripts := scriptTagRe.FindAllString(html, -1)
	var entrySrcs []string
	for _, tag := range scripts {
		if typeModuleRe.MatchString(tag) {
			t.Fatalf("gatexdist/index.html has module script tag %q", tag)
		}
		if entryAttrRe.MatchString(tag) {
			m := srcAttrRe.FindStringSubmatch(tag)
			if len(m) < 2 {
				t.Fatalf("entry script tag %q is missing src", tag)
			}
			entrySrcs = append(entrySrcs, m[1])
		}
	}
	if len(entrySrcs) != 1 {
		t.Fatalf("expected exactly 1 entry script in gatexdist/index.html, got %d: %v", len(entrySrcs), entrySrcs)
	}

	entrySrc := entrySrcs[0]
	wantPrefix := ContextPathPlaceholder + "assets/"
	if !strings.HasPrefix(entrySrc, wantPrefix) || !strings.HasSuffix(entrySrc, ".js") {
		t.Fatalf("entry script src %q must start with %q and end with .js", entrySrc, wantPrefix)
	}

	jsRel := strings.TrimPrefix(entrySrc, ContextPathPlaceholder)
	if !isFingerprintedEmbeddedAssetPath(jsRel) {
		t.Fatalf("entry script %q does not match immutable asset fingerprint pattern", jsRel)
	}
	js := readEmbedded(t, gatexFS, "gatexdist/"+jsRel)
	if strings.Contains(js, "gxs_mock_") {
		t.Fatalf("%s leaked dev mock code (gxs_mock_)", jsRel)
	}
	if strings.Contains(js, "process.env.NODE_ENV") {
		t.Fatalf("%s contains unreplaced process.env.NODE_ENV", jsRel)
	}
	if !strings.Contains(js, ContextPathPlaceholder) {
		t.Fatalf("%s does not contain context path placeholder %s", jsRel, ContextPathPlaceholder)
	}
	if strings.Contains(js, "import.meta") {
		t.Fatalf("%s contains uncompiled import.meta syntax", jsRel)
	}

	linkTagRe := regexp.MustCompile(`(?is)<link\b[^>]*>`)
	relStylesheetRe := regexp.MustCompile(`(?i)\brel=["']stylesheet["']`)
	hrefAttrRe := regexp.MustCompile(`(?i)\bhref=["']([^"']+)["']`)
	cssCount := 0
	for _, tag := range linkTagRe.FindAllString(html, -1) {
		if !relStylesheetRe.MatchString(tag) {
			continue
		}
		m := hrefAttrRe.FindStringSubmatch(tag)
		if len(m) < 2 {
			t.Fatalf("stylesheet link %q is missing href", tag)
		}
		href := m[1]
		if !strings.HasPrefix(href, wantPrefix) || !strings.HasSuffix(href, ".css") {
			t.Fatalf("stylesheet href %q must start with %q and end with .css", href, wantPrefix)
		}
		cssRel := strings.TrimPrefix(href, ContextPathPlaceholder)
		if !isFingerprintedEmbeddedAssetPath(cssRel) {
			t.Fatalf("stylesheet %q does not match immutable asset fingerprint pattern", cssRel)
		}
		readEmbedded(t, gatexFS, "gatexdist/"+cssRel)
		cssCount++
	}
	if cssCount == 0 {
		t.Fatalf("expected at least 1 stylesheet link in gatexdist/index.html:\n%s", html)
	}
}
