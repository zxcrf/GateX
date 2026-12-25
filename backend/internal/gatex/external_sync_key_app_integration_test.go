//go:build integration

package gatex_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/externalsync"
)

// An application name written by external sync (a batch import or rename, not
// the key page) must be visible to the next read: the invalidation lives in
// teamsvc.SetKeyApp and gatex.Module wires it, so both write paths drop the
// cached business-board ("biz:") and usage-pivot ("pivot:") answers.

const (
	extSyncSource = "src-a"
	extSyncToken  = "sync-token-a"
	extSyncPath   = "/api/v1/external-sync"
	extSyncApp    = "bulk-app"
)

// externalSyncEnv is a keysEnv whose module has external sync on, with one
// source that can rename the keys of the tree.
func externalSyncEnv(t *testing.T) (*keysEnv, string) {
	t.Helper()
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	b64Key := base64.StdEncoding.EncodeToString(rawKey)
	k := newKeysEnvOpts(t, envOpts{opt: gatex.Options{ExternalSync: externalsync.Config{
		Enabled: true,
		Sources: []externalsync.SourceConfig{{
			Name: extSyncSource, Tokens: []string{extSyncToken},
			EncryptionKeys:  []string{b64Key},
			DefaultTeamCode: "alpha",
		}},
	}}})
	return k, b64Key
}

// externalSyncSetApp renames one existing key through POST /api/v1/external-sync
// (the machine path, never the key page's PUT).
func externalSyncSetApp(t *testing.T, k *keysEnv, b64Key, plain, app string) {
	t.Helper()
	enc, err := externalsync.Encrypt(b64Key, plain)
	require.NoError(t, err)
	r := k.do("POST", extSyncPath, extSyncToken, map[string]any{
		"mode": "delta",
		"keys": []map[string]any{{"op": "upsert", "api_key": enc, "app_name": app}},
	})
	require.Equal(t, 200, r.Status, r.raw)
	var out struct {
		Summary struct {
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
		} `json:"summary"`
	}
	r.into(t, &out)
	require.Equal(t, []int{1, 0}, []int{out.Summary.Succeeded, out.Summary.Failed}, r.raw)
}

func TestExternalSyncKeyAppInvalidatesDashboardCache(t *testing.T) {
	k, b64Key := externalSyncEnv(t)
	defer k.noRawKeys()

	// One usage row in the board's window and one in the pivot's completed week,
	// both billed to bob's key.
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, nil,
		time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))

	boardWin := "period=custom&" + boardRange(at)
	summary := "/admin/dashboard/business/summary?" + boardWin
	rankings := "/admin/dashboard/business/rankings?" + boardWin
	pivotEvery := "/admin/dashboard/pivot?" + pivotWeek + "&dim=app"
	cached := func(path string) string {
		return k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache")
	}
	// warm both caches: the next read is a hit and carries no application name
	for _, path := range []string{summary, rankings, pivotEvery} {
		require.Equal(t, "miss", cached(path), path)
		require.Equal(t, "hit", cached(path), path)
	}
	require.Contains(t, k.call("GET", summary, k.adm, nil).raw, `"named_keys":0`)

	// A batch rename through external sync is seen by the next read, not after
	// the 30 s TTL ran out.
	externalSyncSetApp(t, k, b64Key, k.raw[k.bobKey], extSyncApp)
	require.Equal(t, "miss", cached(summary), "the board's summary was dropped by the sync")
	require.Equal(t, "miss", cached(rankings), "the board's rankings were dropped by the sync")
	require.Contains(t, k.call("GET", summary, k.adm, nil).raw, `"named_keys":1`)
	require.Contains(t, k.call("GET", rankings, k.adm, nil).raw, `"app_name":"`+extSyncApp+`"`)
	p, r := pivotRead(t, k, pivotEvery, k.adm)
	require.Equal(t, "miss", r.Header.Get("X-Dashboard-Cache"), "the pivot's slices were dropped by the sync")
	require.Equal(t, []string{extSyncApp}, p.keys())

	// Warming again, then clearing the name (app_name "") through the same path:
	// the next read drops it and the key is back in the unnamed bucket.
	for _, path := range []string{summary, rankings, pivotEvery} {
		require.Equal(t, "hit", cached(path), path)
	}
	externalSyncSetApp(t, k, b64Key, k.raw[k.bobKey], "")
	require.Equal(t, "miss", cached(summary), "clearing the name dropped the board's summary")
	require.Equal(t, "miss", cached(rankings), "clearing the name dropped the board's rankings")
	require.Contains(t, k.call("GET", summary, k.adm, nil).raw, `"named_keys":0`)
	require.NotContains(t, k.call("GET", rankings, k.adm, nil).raw, extSyncApp)
	p, r = pivotRead(t, k, pivotEvery, k.adm)
	require.Equal(t, "miss", r.Header.Get("X-Dashboard-Cache"), "clearing the name dropped the pivot's slices")
	require.Equal(t, []string{"0"}, p.keys(), "the key is an unnamed bucket again")

	var rows int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM gatex_api_key_apps WHERE api_key_id = $1`, k.bobKey).Scan(&rows))
	require.Zero(t, rows, "the sync deleted the application name")
}
