//go:build integration

package gatex_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// The wire shape of GET /admin/catalog/serving: the ops card (gatex-web/src/api/catalogServing.ts) and its mock are
// written against these keys.
var (
	servingKeys       = []string{"group_id", "models"}
	servingModelKeys  = []string{"code", "display_name", "id", "last_publish_error", "pending_account_ids", "pending_action", "platform", "sources", "status"}
	servingSourceKeys = []string{"account_id", "account_name", "applied", "enabled", "provider_kind", "unapplied_reason", "upstream_model", "vendor_name"}
)

type servingSource struct {
	AccountID       int64  `json:"account_id"`
	AccountName     string `json:"account_name"`
	ProviderKind    string `json:"provider_kind"`
	VendorName      string `json:"vendor_name"`
	UpstreamModel   string `json:"upstream_model"`
	Enabled         bool   `json:"enabled"`
	Applied         bool   `json:"applied"`
	UnappliedReason string `json:"unapplied_reason"`
}

type servingModel struct {
	ID               int64           `json:"id"`
	Code             string          `json:"code"`
	Platform         string          `json:"platform"`
	DisplayName      string          `json:"display_name"`
	Status           string          `json:"status"`
	PendingAction    string          `json:"pending_action"`
	LastPublishError string          `json:"last_publish_error"`
	Sources          []servingSource `json:"sources"`
	// Empty, never null: the struct compares against []int64{} below.
	PendingAccountIDs []int64 `json:"pending_account_ids"`
}

type servingAnswer struct {
	GroupID *int64         `json:"group_id"`
	Models  []servingModel `json:"models"`
}

func (k *keysEnv) serving() servingAnswer {
	k.t.Helper()
	r := k.call("GET", "/admin/catalog/serving", k.adm, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	var out servingAnswer
	r.into(k.t, &out)
	return out
}

func codesOf(ms []servingModel) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.Code)
	}
	return out
}

func modelOf(t *testing.T, ms []servingModel, code string) servingModel {
	t.Helper()
	for _, m := range ms {
		if m.Code == code {
			return m
		}
	}
	t.Fatalf("model %s not served: %v", code, codesOf(ms))
	return servingModel{}
}

// What the public group serves now, for the ops page's 并发 / 排队 card: platform admin only; only the models in
// service (published, with their published version's sources; a delist not complete yet is listed and says so, a
// pending first publication, a draft and a delisted model are not); every source with its account and provider
// (empty once the account or the provider record is gone).
func TestCatalogServingOverHTTP(t *testing.T) {
	k := newKeysEnvOpts(t, envOpts{catalogUpstream: true})

	// Platform admin only.
	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs} {
		require.Equal(t, 403, k.call("GET", "/admin/catalog/serving", s, nil).Status, name)
	}
	require.Equal(t, 401, k.call("GET", "/admin/catalog/serving", nil, nil).Status)

	// Nothing published yet: no group, no models (lists, never null).
	r := k.call("GET", "/admin/catalog/serving", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"group_id":null,"models":[]}`, string(r.Data))

	account := func(name, mapping string) int64 {
		var id int64
		require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable)
VALUES ($1,'openai','apikey',$2,'active',true) RETURNING id`, name, `{"api_key":"sk-serving-secret","base_url":"https://up.example","model_mapping":`+mapping+`}`).Scan(&id))
		return id
	}
	deepseek := account("cs-deepseek", `{"deepseek-v4.1-flash-1017":"deepseek-chat"}`)
	pool := account("cs-pool", `{"deepseek-v4.1-flash-1017":"deepseek-ai/DeepSeek-V4.1-Flash","glm-5.3":"zai-org/GLM-5.3"}`)
	glm := account("cs-glm", `{"glm-5.3":"glm-5.3","glm-5.3-flash":"glm-5.3-flash","glm-pending":"glm-pending"}`)
	for _, p := range []struct {
		id                 int64
		kind, vendor, name string
	}{{deepseek, "vendor", "deepseek", "DeepSeek"}, {pool, "vendor", "siliconflow", "硅基流动"}, {glm, "self_hosted", "", ""}} {
		_, err := k.db.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, vendor_name) VALUES ($1, $2, $3, $4)`, p.id, p.kind, p.vendor, p.name)
		require.NoError(t, err)
	}

	src := func(id int64, upstream string, enabled bool) map[string]any {
		return map[string]any{"account_id": id, "upstream_model": upstream, "enabled": enabled}
	}
	create := func(code, display string, sources ...map[string]any) (int64, any) {
		t.Helper()
		r := k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": code, "platform": "openai", "display_name": display,
			"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.01}, "sources": sources})
		require.Equal(t, 201, r.Status, r.raw)
		var d map[string]any
		r.into(t, &d)
		return int64(d["id"].(float64)), d["row_version"]
	}
	publish := func(id int64, rv any) any {
		t.Helper()
		r := k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", id), k.adm, map[string]any{"row_version": rv})
		require.Equal(t, 200, r.Status, r.raw)
		var d map[string]any
		r.into(t, &d)
		require.Equal(t, "published", d["status"])
		return d["row_version"]
	}

	// deepseek-v4.1-flash-1017 on two providers; glm-5.3 on two, one of them shared with deepseek, plus a disabled
	// source; glm-5.3-flash published then delisted; a draft; a first publication still pending.
	dsID, rv := create("deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash", src(deepseek, "deepseek-chat", true), src(pool, "deepseek-ai/DeepSeek-V4.1-Flash", true))
	dsRV := publish(dsID, rv)
	glmID, rv := create("glm-5.3", "GLM-5.3", src(glm, "glm-5.3", true), src(pool, "zai-org/GLM-5.3", true), src(deepseek, "glm-5.3", false))
	publish(glmID, rv)
	flashID, rv := create("glm-5.3-flash", "GLM-5.3 Flash", src(glm, "glm-5.3-flash", true))
	rv = publish(flashID, rv)
	r = k.call("POST", fmt.Sprintf("/admin/catalog/models/%d/delist", flashID), k.adm, map[string]any{"row_version": rv})
	require.Equal(t, 200, r.Status, r.raw)
	create("glm-draft", "GLM draft", src(glm, "glm-5.3", true))
	pendingID, _ := create("glm-pending", "GLM pending", src(glm, "glm-pending", true))
	_, err := k.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE model_id = $1`, pendingID)
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE gatex_models SET pending_action = 'publish', pending_version_id = draft_version_id WHERE id = $1`, pendingID)
	require.NoError(t, err)

	var gid int64
	require.NoError(t, k.db.QueryRow(`SELECT group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&gid))
	require.NotZero(t, gid)

	r = k.call("GET", "/admin/catalog/serving", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, "sk-serving-secret")
	var shape map[string]any
	r.into(t, &shape)
	require.Equal(t, servingKeys, jsonKeys(shape))
	first := shape["models"].([]any)[0].(map[string]any)
	require.Equal(t, servingModelKeys, jsonKeys(first))
	require.Equal(t, servingSourceKeys, jsonKeys(first["sources"].([]any)[0].(map[string]any)))

	got := k.serving()
	require.NotNil(t, got.GroupID)
	require.Equal(t, gid, *got.GroupID)
	// By code; only the two in service.
	require.Equal(t, []string{"deepseek-v4.1-flash-1017", "glm-5.3"}, codesOf(got.Models))
	ds := modelOf(t, got.Models, "deepseek-v4.1-flash-1017")
	require.Equal(t, servingModel{ID: dsID, Code: "deepseek-v4.1-flash-1017", Platform: "openai", DisplayName: "DeepSeek V4.1 Flash", Status: "published", Sources: []servingSource{
		{AccountID: deepseek, AccountName: "cs-deepseek", ProviderKind: "vendor", VendorName: "DeepSeek", UpstreamModel: "deepseek-chat", Enabled: true, Applied: true},
		{AccountID: pool, AccountName: "cs-pool", ProviderKind: "vendor", VendorName: "硅基流动", UpstreamModel: "deepseek-ai/DeepSeek-V4.1-Flash", Enabled: true, Applied: true},
	}, PendingAccountIDs: []int64{}}, ds)
	// The disabled source is there, marked, and not applied (the card counts only the enabled ones).
	require.Equal(t, []servingSource{
		{AccountID: glm, AccountName: "cs-glm", ProviderKind: "self_hosted", UpstreamModel: "glm-5.3", Enabled: true, Applied: true},
		{AccountID: pool, AccountName: "cs-pool", ProviderKind: "vendor", VendorName: "硅基流动", UpstreamModel: "zai-org/GLM-5.3", Enabled: true, Applied: true},
		{AccountID: deepseek, AccountName: "cs-deepseek", ProviderKind: "vendor", VendorName: "DeepSeek", UpstreamModel: "glm-5.3", Enabled: false},
	}, modelOf(t, got.Models, "glm-5.3").Sources)

	// The provider drops glm-5.3 from the pool's mapping: the next reconciliation drops that source (the model
	// keeps its other one), and serving says so, with why; the pool's other model is untouched.
	_, err = k.db.Exec(`UPDATE accounts SET credentials = jsonb_set(credentials, '{model_mapping}', (credentials->'model_mapping') - 'glm-5.3') WHERE id = $1`, pool)
	require.NoError(t, err)
	k.call("POST", "/admin/catalog/reconcile", k.adm, nil)
	got = k.serving()
	require.Equal(t, servingSource{AccountID: pool, AccountName: "cs-pool", ProviderKind: "vendor", VendorName: "硅基流动", UpstreamModel: "zai-org/GLM-5.3",
		Enabled: true, UnappliedReason: "not_in_mapping"}, modelOf(t, got.Models, "glm-5.3").Sources[1])
	require.True(t, modelOf(t, got.Models, "glm-5.3").Sources[0].Applied)
	require.True(t, modelOf(t, got.Models, "deepseek-v4.1-flash-1017").Sources[1].Applied)

	// A new draft of a published model is not what serves: the published version's sources stay until it is published.
	// The draft keeps deepseek, drops the pool, adds the glm account (one source disabled).
	r = k.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", dsID), k.adm, map[string]any{"row_version": dsRV, "code": "deepseek-v4.1-flash-1017", "platform": "openai",
		"display_name": "DeepSeek V4.1 Flash (new)", "billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.01},
		"sources": []map[string]any{src(deepseek, "deepseek-chat", true), src(glm, "glm-ds", true), src(pool, "deepseek-ai/DeepSeek-V4.1-Flash", false)}})
	require.Equal(t, 200, r.Status, r.raw)
	ds = modelOf(t, k.serving().Models, "deepseek-v4.1-flash-1017")
	require.Equal(t, "DeepSeek V4.1 Flash", ds.DisplayName)
	require.Len(t, ds.Sources, 2)
	require.Empty(t, ds.PendingAccountIDs)

	// The draft frozen and queued (pending publish, as POST .../publish leaves it until a reconciliation applies it,
	// and its last error): still the published version that serves, with its sources; the queued version's enabled
	// accounts are said apart.
	_, err = k.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = (SELECT draft_version_id FROM gatex_models WHERE id = $1)`, dsID)
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE gatex_models SET pending_action = 'publish', pending_version_id = draft_version_id, last_publish_error = 'reconcile failed' WHERE id = $1`, dsID)
	require.NoError(t, err)
	ds = modelOf(t, k.serving().Models, "deepseek-v4.1-flash-1017")
	require.Equal(t, "publish", ds.PendingAction)
	require.Equal(t, "reconcile failed", ds.LastPublishError)
	require.Equal(t, "DeepSeek V4.1 Flash", ds.DisplayName)
	require.Equal(t, []servingSource{
		{AccountID: deepseek, AccountName: "cs-deepseek", ProviderKind: "vendor", VendorName: "DeepSeek", UpstreamModel: "deepseek-chat", Enabled: true, Applied: true},
		{AccountID: pool, AccountName: "cs-pool", ProviderKind: "vendor", VendorName: "硅基流动", UpstreamModel: "deepseek-ai/DeepSeek-V4.1-Flash", Enabled: true, Applied: true},
	}, ds.Sources)
	require.Equal(t, []int64{deepseek, glm}, ds.PendingAccountIDs)

	// A delist not complete yet: listed, and says so, with why it has not converged.
	_, err = k.db.Exec(`UPDATE gatex_models SET pending_action = 'delist', last_publish_error = 'upstream unavailable' WHERE id = $1`, glmID)
	require.NoError(t, err)
	g := modelOf(t, k.serving().Models, "glm-5.3")
	require.Equal(t, "delist", g.PendingAction)
	require.Equal(t, "upstream unavailable", g.LastPublishError)
	require.Equal(t, "published", g.Status)

	// The account gone, the provider record gone: the source stays, with empty names (applied is what the last
	// reconciliation relied on; the pool's source, not applied, is no longer a provider's).
	_, err = k.db.Exec(`UPDATE accounts SET deleted_at = NOW() WHERE id = $1`, glm)
	require.NoError(t, err)
	_, err = k.db.Exec(`DELETE FROM gatex_providers WHERE account_id = $1`, pool)
	require.NoError(t, err)
	g = modelOf(t, k.serving().Models, "glm-5.3")
	require.Equal(t, servingSource{AccountID: glm, ProviderKind: "self_hosted", UpstreamModel: "glm-5.3", Enabled: true, Applied: true}, g.Sources[0])
	require.Equal(t, servingSource{AccountID: pool, AccountName: "cs-pool", UpstreamModel: "zai-org/GLM-5.3", Enabled: true, UnappliedReason: "not_provider"}, g.Sources[1])
}
