//go:build integration

package gatex_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Key 应用名: the owner names their own key; an administrator the keys in
// scope; anyone else gets 404, like a key that does not exist.
func TestKeyAppNames(t *testing.T) {
	k := newKeysEnv(t)
	put := func(s *session, key int64, name string) *reply {
		return k.call("PUT", fmt.Sprintf("/team/keys/%d/app", key), s, map[string]any{"app_name": name})
	}
	// The owner (a plain member) names their own key; blanks are trimmed.
	r := put(k.bs, k.bobKey, "  知识库助手 ")
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "知识库助手", r.field(t, "app_name"))
	// Not their key: as if it did not exist.
	require.Equal(t, 404, put(k.bs, k.erinKey, "x").Status)
	// An admin of another branch cannot; the admin of the subtree can; the platform any.
	require.Equal(t, 404, put(k.cs, k.bobKey, "x").Status)
	require.Equal(t, 200, put(k.as, k.daveKey, "Dave CI").Status)
	require.Equal(t, 200, put(k.adm, k.erinKey, "Erin 报表").Status)
	// Too long, control characters: 400.
	require.Equal(t, 400, put(k.bs, k.bobKey, strings.Repeat("长", 65)).Status)
	require.Equal(t, 400, put(k.bs, k.bobKey, "a\x01b").Status)
	require.Equal(t, 200, put(k.bs, k.bobKey, strings.Repeat("长", 64)).Status)
	require.Equal(t, 200, put(k.bs, k.bobKey, "知识库助手").Status)

	// The owner reads the names of their own keys.
	var own []struct {
		APIKeyID int64  `json:"api_key_id"`
		AppName  string `json:"app_name"`
	}
	k.call("GET", "/team/me/key-apps", k.bs, nil).into(t, &own)
	require.Len(t, own, 1)
	require.Equal(t, k.bobKey, own[0].APIKeyID)
	require.Equal(t, "知识库助手", own[0].AppName)

	// The team's key list carries the names.
	r = k.call("GET", fmt.Sprintf("/team/teams/%d/keys?subtree=1", k.alpha), k.as, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var page struct {
		Items []struct {
			ID      int64  `json:"id"`
			AppName string `json:"app_name"`
		} `json:"items"`
	}
	r.into(t, &page)
	names := map[int64]string{}
	for _, x := range page.Items {
		names[x.ID] = x.AppName
	}
	require.Equal(t, "知识库助手", names[k.bobKey])
	require.Equal(t, "Dave CI", names[k.daveKey])
	require.Equal(t, "", names[k.bobOff])

	// "" removes the name.
	require.Equal(t, 200, put(k.bs, k.bobKey, "   ").Status)
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM gatex_api_key_apps WHERE api_key_id = $1`, k.bobKey).Scan(&n))
	require.Zero(t, n)
	k.noRawKeys()
}
