//go:build unit

package httpapi

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed portal_menu.json
var portalMenuJSON []byte

var portalMenu = mustParseMenu(portalMenuJSON)

// mustParseMenu adapts the retained legacy fixture to the database representation.
func mustParseMenu(raw []byte) []menuEntry {
	var out []menuEntry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		panic(fmt.Sprintf("httpapi: portal_menu.json: %v", err))
	}
	var normalize func([]menuEntry)
	normalize = func(entries []menuEntry) {
		for i := range entries {
			e := &entries[i]
			e.Enabled = true
			if len(e.Roles) == 0 {
				e.Roles = []string{menuRolePlatformAdmin, "team_admin", "team_member"}
			}
			split := func(path string) string {
				for app, prefix := range map[string]string{"gatex": "/app/gatex", "aistack": "/app/aistack"} {
					if path == prefix || strings.HasPrefix(path, prefix+"/") {
						e.App = app
						return path[len(prefix):]
					}
				}
				return path
			}
			e.Path = split(e.Path)
			for role, path := range e.PathFor {
				e.PathFor[role] = split(path)
			}
			for i, path := range e.ActiveFor {
				e.ActiveFor[i] = split(path)
			}
			normalize(e.Children)
		}
	}
	normalize(out)
	return out
}
