//go:build integration

package gatex_test

import (
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// The wire shape of the catalog: the page (gatex-web/src/api/catalog.ts) and
// its mock (gatex-web/src/api/mock/catalogData.ts) are written against these
// keys; catalogContract.test.ts in gatex-web pins the same lists.
var (
	catalogModelKeys   = []string{"access", "aliases", "capped_cm", "code", "code_locked", "created_at", "fallback_models", "grant_count", "id", "last_publish_error", "passthrough", "pending_action", "pending_draft", "platform", "primary_cm", "published_at", "qos_mode", "qos_override_enabled", "row_version", "status", "updated_at"}
	catalogDetailKeys  = append(append([]string{}, catalogModelKeys...), "draft", "published")
	catalogListKeys    = append(append([]string{}, catalogModelKeys...), "kind", "version")
	catalogAliasKeys   = []string{"alias", "created_at", "id", "kind", "row_version", "state", "target", "updated_at"}
	catalogTargetKeys  = []string{"access", "code", "display_name", "id", "pending_action", "platform", "status"}
	catalogVersionKeys = []string{"billing_mode", "context_window", "description", "display_name", "frozen", "id", "model_type", "prices", "sources", "updated_at", "vendor", "version_no"}
	catalogSourceKeys  = []string{"account_id", "account_name", "account_platform", "account_status", "concurrency", "enabled", "fallback_priority", "health", "source_role", "upstream_model"}
)

func sortedKeys(keys []string) []string {
	out := append([]string{}, keys...)
	sort.Strings(out)
	return out
}

// The model catalog over HTTP: platform admin only, the account reads go
// through upstream's admin service and account repository, nothing upstream is
// written until a model is published (TestCatalogPublishOverHTTP).
func TestCatalogOverHTTP(t *testing.T) {
	k := newKeysEnvOpts(t, envOpts{catalogUpstream: true})
	var main, other, oauth int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable)
VALUES ('cat-openai','openai','apikey','{"api_key":"sk-cat-secret","model_mapping":{"gpt-4o":"gpt-4o-2024-08-06","gpt-*":"gpt-5"}}','active',true) RETURNING id`).Scan(&main))
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable)
VALUES ('cat-anthropic','anthropic','apikey','{}','error',true) RETURNING id`).Scan(&other))
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable)
VALUES ('cat-oauth','anthropic','oauth','{}','active',true) RETURNING id`).Scan(&oauth))
	// They came in through 模型供应商.
	for _, id := range []int64{main, other, oauth} {
		_, err := k.db.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, vendor_name) VALUES ($1, 'vendor', 'test', 'test')`, id)
		require.NoError(t, err)
	}
	var before string
	require.NoError(t, k.db.QueryRow(`SELECT credentials::text || updated_at::text FROM accounts WHERE id = $1`, main).Scan(&before))

	// Platform admin only.
	for _, p := range []string{"/admin/catalog/models", "/admin/catalog/source-candidates?platform=openai"} {
		for name, s := range map[string]*session{"team admin": k.as, "member": k.bs} {
			require.Equal(t, 403, k.call("GET", p, s, nil).Status, name+" "+p)
		}
		require.Equal(t, 401, k.call("GET", p, nil, nil).Status, p)
	}
	require.Equal(t, 403, k.call("POST", "/admin/catalog/models", k.as, map[string]any{"code": "x", "platform": "openai"}).Status)

	// Candidates: one platform's API key accounts with the concrete mapping keys, no secrets.
	r := k.call("GET", "/admin/catalog/source-candidates", k.adm, nil)
	require.Equal(t, 400, r.Status, "the platform is required")
	require.JSONEq(t, `{"field":"platform","reason":"required"}`, string(r.Data))
	r = k.call("GET", "/admin/catalog/source-candidates?platform=openai", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, "sk-cat-secret")
	var cands []map[string]any
	r.into(t, &cands)
	require.Len(t, cands, 1)
	require.Equal(t, []any{map[string]any{"name": "gpt-4o", "upstream": "gpt-4o-2024-08-06"}}, cands[0]["models"])
	r = k.call("GET", "/admin/catalog/source-candidates?platform=anthropic", k.adm, nil)
	r.into(t, &cands)
	require.Len(t, cands, 1)
	require.Equal(t, "cat-anthropic", cands[0]["name"])
	require.Equal(t, "error", cands[0]["health"])

	// Create.
	body := map[string]any{"code": "GPT-4o", "platform": "openai", "display_name": "GPT-4o", "vendor": "OpenAI", "context_window": 128000,
		"prices":  map[string]any{"input_price": 2.5e-6, "output_price": 1e-5},
		"sources": []map[string]any{{"account_id": main, "upstream_model": "gpt-4o-2024-08-06"}}}
	r = k.call("POST", "/admin/catalog/models", k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(t, &d)
	require.Equal(t, sortedKeys(catalogDetailKeys), jsonKeys(d))
	require.Equal(t, "gpt-4o", d["code"])
	require.Equal(t, "draft", d["status"])
	require.Equal(t, "all", d["access"])
	require.Equal(t, false, d["pending_draft"])
	require.Equal(t, false, d["code_locked"])
	require.Nil(t, d["published"])
	draft := d["draft"].(map[string]any)
	require.Equal(t, catalogVersionKeys, jsonKeys(draft))
	require.Equal(t, map[string]any{"input_price": 2.5e-6, "output_price": 1e-5}, draft["prices"])
	src := draft["sources"].([]any)[0].(map[string]any)
	require.Equal(t, catalogSourceKeys, jsonKeys(src))
	require.Equal(t, "healthy", src["health"])
	require.Equal(t, true, src["enabled"])
	id := int64(d["id"].(float64))
	rv := int64(d["row_version"].(float64))

	// Duplicate code (named), bad field (named), unknown price key, a source error (names the account).
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "gpt-4o", "platform": "openai"})
	require.Equal(t, 409, r.Status)
	require.Equal(t, "GATEX_MODEL_CODE_TAKEN", r.Reason)
	require.JSONEq(t, `{"field":"code"}`, string(r.Data))
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m2", "platform": "openai", "prices": map[string]any{"per_request_price": 1}})
	require.Equal(t, 400, r.Status)
	require.Equal(t, "GATEX_MODEL_INVALID", r.Reason)
	require.JSONEq(t, `{"field":"prices.per_request_price","reason":"not used in token billing"}`, string(r.Data))
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m2", "platform": "openai", "prices": map[string]any{"input_price": 1e-6, "cache_write_1h_price": 1e-6}})
	require.Equal(t, 400, r.Status)
	require.JSONEq(t, `{"field":"prices.cache_write_1h_price","reason":"unknown price"}`, string(r.Data))
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m2:x", "platform": "openai"})
	require.Equal(t, 400, r.Status)
	require.Contains(t, string(r.Data), `"field":"code"`)
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m3", "platform": "openai", "sources": []map[string]any{{"account_id": other, "upstream_model": "x"}}})
	require.Equal(t, "GATEX_MODEL_PLATFORM_MISMATCH", r.Reason)
	require.JSONEq(t, fmt.Sprintf(`{"account_id":%d}`, other), string(r.Data))
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m4", "platform": "anthropic", "sources": []map[string]any{{"account_id": oauth, "upstream_model": "x"}}})
	require.Equal(t, "GATEX_MODEL_ACCOUNT_UNSUPPORTED", r.Reason)
	require.JSONEq(t, fmt.Sprintf(`{"account_id":%d}`, oauth), string(r.Data))
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "m5", "platform": "openai", "sources": []map[string]any{{"account_id": main, "upstream_model": "a b"}}})
	require.Equal(t, "GATEX_MODEL_INVALID", r.Reason)
	require.Contains(t, string(r.Data), fmt.Sprintf(`"account_id":%d`, main))

	// List and get.
	r = k.call("GET", "/admin/catalog/models?platform=openai&search=gpt", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var page struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	r.into(t, &page)
	require.Equal(t, 1, page.Total)
	require.Equal(t, sortedKeys(catalogListKeys), jsonKeys(page.Items[0]))
	require.Equal(t, catalogVersionKeys, jsonKeys(page.Items[0]["version"].(map[string]any)))
	require.Equal(t, "GPT-4o", page.Items[0]["version"].(map[string]any)["display_name"])
	require.Equal(t, 400, k.call("GET", "/admin/catalog/models?status=nope", k.adm, nil).Status)
	require.Equal(t, 400, k.call("GET", "/admin/catalog/models?platform=bogus", k.adm, nil).Status)
	require.Equal(t, 200, k.call("GET", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, nil).Status)
	require.Equal(t, 404, k.call("GET", "/admin/catalog/models/999999", k.adm, nil).Status)

	// Edit the draft; access in the body is not the draft's (ignored); a stale row_version is a 409.
	upd := map[string]any{"row_version": rv, "code": "gpt-4o", "platform": "openai", "access": "granted", "display_name": "GPT-4o", "billing_mode": "per_request",
		"prices": map[string]any{"per_request_price": 0.02}}
	r = k.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, upd)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Equal(t, "all", d["access"])
	require.Len(t, d["draft"].(map[string]any)["sources"], 1, "sources absent = kept")
	r = k.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, upd)
	require.Equal(t, 409, r.Status)
	require.Equal(t, "GATEX_MODEL_CHANGED", r.Reason)
	rv = int64(d["row_version"].(float64))

	// Access: its own call, applies at once.
	r = k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", id), k.adm, map[string]any{"row_version": rv, "access": "granted"})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Equal(t, "granted", d["access"])
	rv = int64(d["row_version"].(float64))
	r = k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", id), k.adm, map[string]any{"row_version": rv, "access": "some"})
	require.Equal(t, 400, r.Status)

	// Sources one by one; errors name the account.
	r = k.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d/sources/%d?row_version=%d", id, main, rv), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Empty(t, d["draft"].(map[string]any)["sources"])
	rv = int64(d["row_version"].(float64))
	r = k.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d/sources/%d?row_version=%d", id, main, rv), k.adm, nil)
	require.Equal(t, 404, r.Status)
	require.JSONEq(t, fmt.Sprintf(`{"account_id":%d}`, main), string(r.Data))
	r = k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/sources", id), k.adm, map[string]any{"row_version": rv, "account_id": main, "upstream_model": "gpt-4o", "enabled": false})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Equal(t, false, d["draft"].(map[string]any)["sources"].([]any)[0].(map[string]any)["enabled"])
	rv = int64(d["row_version"].(float64))
	require.Equal(t, 400, k.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d/sources/%d", id, main), k.adm, nil).Status, "row_version required")

	// Status changes need a published model.
	r = k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/delist", id), k.adm, map[string]any{"row_version": rv})
	require.Equal(t, 409, r.Status)
	require.Equal(t, "GATEX_MODEL_INVALID_STATE", r.Reason)

	// Copy on write over the wire: after a publication (S2, simulated) an edit
	// leaves the published version and starts a draft; pending_draft says so.
	_, err := k.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = (SELECT draft_version_id FROM gatex_models WHERE id = $1)`, id)
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE gatex_models SET published_version_id = draft_version_id, status = 'published', row_version = row_version + 1 WHERE id = $1`, id)
	require.NoError(t, err)
	r = k.call("GET", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, nil)
	r.into(t, &d)
	pub := d["published"].(map[string]any)
	require.Equal(t, true, pub["frozen"])
	require.Equal(t, pub["id"], d["draft"].(map[string]any)["id"])
	require.Equal(t, false, d["pending_draft"])
	require.Equal(t, true, d["code_locked"])
	rv = int64(d["row_version"].(float64))
	same := map[string]any{"row_version": rv, "code": "gpt-4o", "platform": "openai", "display_name": "GPT-4o", "billing_mode": "per_request",
		"prices": map[string]any{"per_request_price": 0.02}, "sources": []map[string]any{{"account_id": main, "upstream_model": "gpt-4o", "enabled": false}}}
	r = k.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, same)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Equal(t, false, d["pending_draft"], "a save that changes nothing makes no draft")
	require.Equal(t, float64(rv), d["row_version"])
	same["display_name"] = "GPT-4o (beta)"
	r = k.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", id), k.adm, same)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &d)
	require.Equal(t, true, d["pending_draft"])
	nd := d["draft"].(map[string]any)
	require.NotEqual(t, pub["id"], nd["id"])
	require.Equal(t, float64(2), nd["version_no"])
	require.Equal(t, false, nd["frozen"])
	require.Equal(t, "GPT-4o", d["published"].(map[string]any)["display_name"])
	r = k.call("GET", "/admin/catalog/models?search=gpt-4o", k.adm, nil)
	r.into(t, &page)
	require.Equal(t, true, page.Items[0]["pending_draft"])
	require.Equal(t, pub["id"], page.Items[0]["version"].(map[string]any)["id"], "the list shows the published version")

	// A published model is not deleted; a never-published draft is, for good.
	rv = int64(d["row_version"].(float64))
	r = k.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d?row_version=%d", id, rv), k.adm, nil)
	require.Equal(t, 409, r.Status)
	require.Equal(t, "GATEX_MODEL_NOT_DELETABLE", r.Reason)
	r = k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "to-delete", "platform": "openai"})
	require.Equal(t, 201, r.Status, r.raw)
	r.into(t, &d)
	del := int64(d["id"].(float64))
	r = k.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d?row_version=%v", del, d["row_version"]), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 404, k.call("GET", fmt.Sprintf("/admin/catalog/models/%d", del), k.adm, nil).Status)

	// Upstream untouched.
	var after string
	require.NoError(t, k.db.QueryRow(`SELECT credentials::text || updated_at::text FROM accounts WHERE id = $1`, main).Scan(&after))
	require.Equal(t, before, after)
	var groups, channels int
	require.NoError(t, k.db.QueryRow(`SELECT COUNT(*) FROM account_groups WHERE account_id = $1`, main).Scan(&groups))
	require.NoError(t, k.db.QueryRow(`SELECT COUNT(*) FROM channels`).Scan(&channels))
	require.Zero(t, groups)
	require.Zero(t, channels)
}
