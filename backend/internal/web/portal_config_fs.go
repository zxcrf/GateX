//go:build embed || unit

package web

import (
	"io/fs"
)

// withPortalConfigOverride serves the derived portal.config.json in place of the embedded one.
// Local overrides (data/public/portal.config.json) still win because FrontendServer checks
// overrideDir before the file server.
func withPortalConfigOverride(fsys fs.FS, data []byte) fs.FS {
	return &contextBaseFS{FS: fsys, files: map[string][]byte{"portal.config.json": data}}
}
