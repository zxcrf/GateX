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
