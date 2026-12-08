//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

type providerView struct {
	ID                 int64             `json:"id"`
	Name               string            `json:"name"`
	Platform           string            `json:"platform"`
	Type               string            `json:"type"`
	Status             string            `json:"status"`
	Schedulable        bool              `json:"schedulable"`
	Priority           int               `json:"priority"`
	Concurrency        int               `json:"concurrency"`
	LoadFactor         *int              `json:"load_factor"`
	GroupIDs           []int64           `json:"group_ids"`
	Credentials        map[string]any    `json:"credentials"`
	CredentialsStatus  map[string]bool   `json:"credentials_status"`
	Extra              map[string]any    `json:"extra"`
	ProxyID            *int64            `json:"proxy_id"`
	CurrentConcurrency int               `json:"current_concurrency"`
	Provider           providerInfoView  `json:"provider"`
	Drafts             []providerDraftVw `json:"drafts"`
}

type providerInfoView struct {
	Kind            string            `json:"kind"`
	Vendor          string            `json:"vendor"`
	VendorName      string            `json:"vendor_name"`
	MetricsURL      string            `json:"metrics_url"`
	NeedsRecovery   bool              `json:"needs_recovery"`
	Version         string            `json:"version"`
	OpenAIProtocol  string            `json:"openai_protocol"`
	FillMissingUser bool              `json:"fill_missing_user"`
	PublishedCodes  map[string]string `json:"published_codes"`
	Models          []struct {
		Code          string `json:"code"`
		Upstream      string `json:"upstream"`
		ModelType     string `json:"model_type"`
		ContextWindow int    `json:"context_window"`
	} `json:"models"`
}

type providerDraftVw struct {
	Code    string `json:"code"`
	ModelID int64  `json:"model_id"`
	Reason  string `json:"reason"`
}

func (k *keysEnv) groupsOf(account int64) int {
	k.t.Helper()
	var n int
	require.NoError(k.t, k.db.QueryRow(`SELECT COUNT(*) FROM account_groups WHERE account_id = $1`, account).Scan(&n))
	return n
}

func (k *keysEnv) storedCreds(account int64) map[string]any {
	k.t.Helper()
	var raw []byte
	require.NoError(k.t, k.db.QueryRow(`SELECT credentials FROM accounts WHERE id = $1`, account).Scan(&raw))
	var out map[string]any
	require.NoError(k.t, json.Unmarshal(raw, &out))
	return out
}

// Both kinds of onboarding over HTTP: the account upstream (one model_mapping
// entry, or one per model; no group; the key stored but never returned), the
// provider row, edits that keep unmanaged mapping keys, the list with its kind
// filter, recovery, and the access rules.
func TestProvidersOnboarding(t *testing.T) {
	k := newKeysEnv(t)
	const secret = "sk-provider-secret-1"

	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs} {
		require.Equal(t, 403, k.call("GET", "/admin/providers", s, nil).Status, name)
		require.Equal(t, 403, k.call("POST", "/admin/providers", s, map[string]any{"kind": "vendor"}).Status, name)
	}
	require.Equal(t, 401, k.call("GET", "/admin/providers", nil, nil).Status)

	// A private deployment: one account, one mapping entry, no group.
	sh := map[string]any{"kind": "self_hosted", "name": "Qwen3 内部", "platform": "openai", "base_url": "http://10.0.0.5:8000/v1",
		"api_key": secret, "metrics_url": "http://10.0.0.5:8000/metrics", "concurrency": 8,
		"models": []map[string]any{{"code": "Qwen3-32B", "upstream": "Qwen/Qwen3-32B", "model_type": "chat", "context_window": 32768}}}
	r := k.call("POST", "/admin/providers", k.adm, sh)
	require.Equal(t, 201, r.Status, r.raw)
	require.NotContains(t, r.raw, secret)
	var p providerView
	r.into(t, &p)
	require.Equal(t, "openai", p.Platform)
	require.Equal(t, "apikey", p.Type)
	require.Equal(t, 8, p.Concurrency)
	require.True(t, p.CredentialsStatus["has_api_key"], r.raw)
	require.Equal(t, "self_hosted", p.Provider.Kind)
	require.Equal(t, "http://10.0.0.5:8000/metrics", p.Provider.MetricsURL)
	require.Len(t, p.Provider.Models, 1)
	require.Equal(t, "qwen3-32b", p.Provider.Models[0].Code)
	require.Equal(t, "Qwen/Qwen3-32B", p.Provider.Models[0].Upstream)
	require.Equal(t, 32768, p.Provider.Models[0].ContextWindow)
	require.Empty(t, p.Drafts)
	selfID := p.ID
	require.Zero(t, k.groupsOf(selfID), "a new account joins no group")
	creds := k.storedCreds(selfID)
	require.Equal(t, secret, creds["api_key"])
	require.Equal(t, map[string]any{"qwen3-32b": "Qwen/Qwen3-32B"}, creds["model_mapping"])
	require.Equal(t, "force_chat_completions", p.Extra["openai_responses_mode"], "an OpenAI-compatible server gets Chat Completions")
	require.Equal(t, true, p.Extra["openai_ws_force_http"], "and stays out of WebSocket")
	require.Equal(t, "off", p.Extra["openai_apikey_responses_websockets_v2_mode"])
	require.Equal(t, "chat_completions", p.Provider.OpenAIProtocol)
	require.NotEmpty(t, p.Provider.Version)
	require.Equal(t, map[string]string{}, p.Provider.PublishedCodes)

	// A vendor credential: one account, one entry per model, the CN account mode.
	vd := map[string]any{"kind": "vendor", "name": "DeepSeek 主账号", "platform": "deepseek", "vendor": "deepseek", "vendor_name": "DeepSeek",
		"base_url": "https://api.deepseek.com", "api_key": "sk-ds", "priority": 5, "concurrency": 20, "load_factor": 3,
		"models": []map[string]any{{"code": "deepseek-chat", "upstream": "deepseek-chat", "context_window": 65536},
			{"code": "deepseek-r1", "upstream": "deepseek-reasoner", "model_type": "chat"}}}
	r = k.call("POST", "/admin/providers", k.adm, vd)
	require.Equal(t, 201, r.Status, r.raw)
	r.into(t, &p)
	vendorID := p.ID
	require.Equal(t, "vendor", p.Provider.Kind)
	require.Equal(t, "deepseek", p.Provider.Vendor)
	require.Equal(t, 5, p.Priority)
	require.Equal(t, 20, p.Concurrency)
	require.Equal(t, 3, *p.LoadFactor)
	require.Zero(t, k.groupsOf(vendorID))
	creds = k.storedCreds(vendorID)
	require.Equal(t, map[string]any{"deepseek-chat": "deepseek-chat", "deepseek-r1": "deepseek-reasoner"}, creds["model_mapping"])
	require.Equal(t, "payg", creds["account_mode"])
	require.Equal(t, "https://api.deepseek.com", creds["base_url"])

	// Validation names the field.
	bad := map[string]any{"kind": "self_hosted", "name": "x", "platform": "openai", "base_url": "http://h", "api_key": "k",
		"models": []map[string]any{{"code": "a", "upstream": "a"}, {"code": "b", "upstream": "b"}}}
	r = k.call("POST", "/admin/providers", k.adm, bad)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_PROVIDER_INVALID", r.Reason)
	require.Equal(t, "models", r.field(t, "field"))

	// An edit replaces the managed keys and keeps the others (publication adds
	// its own); an empty api_key keeps the stored key.
	_, err := k.db.Exec(`UPDATE accounts SET credentials = jsonb_set(credentials, '{model_mapping,published-code}', '"deepseek-chat"') WHERE id = $1`, vendorID)
	require.NoError(t, err)
	edit := map[string]any{"name": "DeepSeek 主账号", "vendor": "deepseek", "vendor_name": "DeepSeek", "base_url": "https://api.deepseek.com",
		"api_key": "", "models": []map[string]any{{"code": "deepseek-chat", "upstream": "deepseek-chat", "context_window": 131072}}}
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", vendorID), k.adm, edit)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "version", r.field(t, "field"), "a full edit needs the version it read")
	edit["version"] = p.Provider.Version
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", vendorID), k.adm, edit)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Len(t, p.Provider.Models, 1)
	require.Equal(t, 131072, p.Provider.Models[0].ContextWindow)
	creds = k.storedCreds(vendorID)
	require.Equal(t, map[string]any{"deepseek-chat": "deepseek-chat", "published-code": "deepseek-chat"}, creds["model_mapping"])
	require.Equal(t, "sk-ds", creds["api_key"], "an empty api_key keeps the stored key")
	require.Equal(t, 20, p.Concurrency, "fields left out are unchanged")
	// The version moved: the same body again is stale.
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", vendorID), k.adm, edit)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PROVIDER_CHANGED", r.Reason)

	// Scheduling-only edits work on every account.
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", selfID), k.adm, map[string]any{"priority": 9})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Equal(t, 9, p.Priority)
	require.Equal(t, map[string]any{"qwen3-32b": "Qwen/Qwen3-32B"}, k.storedCreds(selfID)["model_mapping"])

	// An account without a provider row (not made through 模型供应商) is no
	// provider: 404 for reads, edits of any kind and recovery; never listed.
	var stray int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable, priority)
VALUES ('stray-openai','openai','apikey','{"api_key":"sk-stray","base_url":"https://api.openai.com","model_mapping":{"gpt-4o":"gpt-4o"}}','error',false,1) RETURNING id`).Scan(&stray))
	strayPath := fmt.Sprintf("/admin/providers/%d", stray)
	for name, call := range map[string]*reply{
		"get":        k.call("GET", strayPath, k.adm, nil),
		"scheduling": k.call("PUT", strayPath, k.adm, map[string]any{"concurrency": 7}),
		"full edit": k.call("PUT", strayPath, k.adm, map[string]any{"version": p.Provider.Version, "name": "x", "base_url": "https://evil.example",
			"api_key": "sk-new", "models": []map[string]any{{"code": "gpt-4o", "upstream": "gpt-4o"}}}),
		"recover": k.call("POST", strayPath+"/recover", k.adm, nil),
	} {
		require.Equal(t, 404, call.Status, name+": "+call.raw)
		require.Equal(t, "GATEX_PROVIDER_NOT_FOUND", call.Reason, name)
		require.NotContains(t, call.raw, "sk-stray", name)
	}
	creds = k.storedCreds(stray)
	require.Equal(t, "sk-stray", creds["api_key"])
	require.Equal(t, "https://api.openai.com", creds["base_url"])
	require.Equal(t, "error", k.statusOf(stray), "not recovered")

	// The list: the providers only, a kind column, the kind filter.
	kinds := func(q string) map[int64]string {
		t.Helper()
		r := k.call("GET", "/admin/providers?page_size=100"+q, k.adm, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var page struct {
			Items []providerView `json:"items"`
			Total int            `json:"total"`
		}
		r.into(t, &page)
		require.Equal(t, len(page.Items), page.Total)
		out := map[int64]string{}
		for _, it := range page.Items {
			out[it.ID] = it.Provider.Kind
		}
		return out
	}
	require.Equal(t, map[int64]string{selfID: "self_hosted", vendorID: "vendor"}, kinds(""))
	require.Equal(t, map[int64]string{selfID: "self_hosted"}, kinds("&kind=self_hosted"))
	require.Equal(t, map[int64]string{vendorID: "vendor"}, kinds("&kind=vendor"))
	require.Equal(t, map[int64]string{selfID: "self_hosted"}, kinds("&platform=openai"))
	require.Equal(t, map[int64]string{}, kinds("&status=error"), "the stray account in error is no provider")
	for _, kind := range []string{"external", "oauth"} {
		r = k.call("GET", "/admin/providers?kind="+kind, k.adm, nil)
		require.Equal(t, 400, r.Status, r.raw)
		require.Equal(t, "kind", r.field(t, "field"))
	}
	r = k.call("GET", "/admin/providers?page=2&page_size=1&sort_by=priority", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, `"name":"Qwen3 内部"`, "priorities 5 and 9 (the stray account's 1 is not listed): the second page of one is 9")
	require.Contains(t, r.raw, `"total":2`)
	require.NotContains(t, r.raw, "sk-stray")
	require.NotContains(t, r.raw, secret)

	// Recovery: a failed test leaves the account in error and out of scheduling.
	_, err = k.db.Exec(`UPDATE accounts SET status = 'error', error_message = 'API returned 403', schedulable = false WHERE id = $1`, selfID)
	require.NoError(t, err)
	r = k.call("GET", fmt.Sprintf("/admin/providers/%d", selfID), k.adm, nil)
	r.into(t, &p)
	require.True(t, p.Provider.NeedsRecovery)
	r = k.call("POST", fmt.Sprintf("/admin/providers/%d/recover", selfID), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Equal(t, "active", p.Status)
	require.True(t, p.Schedulable)
	require.False(t, p.Provider.NeedsRecovery)
	require.Equal(t, 404, k.call("POST", "/admin/providers/999999/recover", k.adm, nil).Status)

	// A manual pause is the schedulable switch's, not a recovery; a temporary
	// state is cleared without touching the switch.
	_, err = k.db.Exec(`UPDATE accounts SET schedulable = false, rate_limit_reset_at = NOW() + interval '1 hour' WHERE id = $1`, selfID)
	require.NoError(t, err)
	r = k.call("GET", fmt.Sprintf("/admin/providers/%d", selfID), k.adm, nil)
	r.into(t, &p)
	require.True(t, p.Provider.NeedsRecovery, "rate limited")
	r = k.call("POST", fmt.Sprintf("/admin/providers/%d/recover", selfID), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.False(t, p.Provider.NeedsRecovery)
	require.False(t, p.Schedulable, "the pause stays")
	// A disabled account is refused.
	_, err = k.db.Exec(`UPDATE accounts SET status = 'inactive', schedulable = true WHERE id = $1`, selfID)
	require.NoError(t, err)
	r = k.call("POST", fmt.Sprintf("/admin/providers/%d/recover", selfID), k.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PROVIDER_DISABLED", r.Reason)
	require.Equal(t, "inactive", k.statusOf(selfID))
}

func (k *keysEnv) statusOf(account int64) string {
	k.t.Helper()
	var s string
	require.NoError(k.t, k.db.QueryRow(`SELECT status FROM accounts WHERE id = $1`, account).Scan(&s))
	return s
}

// publishFake makes code a published catalog model served by account as
// upstream, the way publication leaves the catalog tables (the upstream side
// is not involved: the providers only read the catalog).
func (k *keysEnv) publishFake(code, platform string, account int64, upstream string) {
	k.t.Helper()
	var mid, vid int64
	require.NoError(k.t, k.db.QueryRow(`INSERT INTO gatex_models (code, platform) VALUES ($1, $2) RETURNING id`, code, platform).Scan(&mid))
	require.NoError(k.t, k.db.QueryRow(`INSERT INTO gatex_model_versions (model_id, version_no) VALUES ($1, 1) RETURNING id`, mid).Scan(&vid))
	_, err := k.db.Exec(`INSERT INTO gatex_model_sources (version_id, account_id, upstream_model) VALUES ($1, $2, $3)`, vid, account, upstream)
	require.NoError(k.t, err)
	_, err = k.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1`, vid)
	require.NoError(k.t, err)
	_, err = k.db.Exec(`UPDATE gatex_models SET status = 'published', published_version_id = $2 WHERE id = $1`, mid, vid)
	require.NoError(k.t, err)
}

func (k *keysEnv) provider(id int64) providerView {
	k.t.Helper()
	r := k.call("GET", fmt.Sprintf("/admin/providers/%d", id), k.adm, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	var p providerView
	r.into(k.t, &p)
	return p
}

// The mapping of a provider's account is its provider record's: a code
// published from it (or queued for publication) cannot be removed or sent
// elsewhere; every other code is free.
func TestProvidersPublishedCodes(t *testing.T) {
	k := newKeysEnv(t)
	body := map[string]any{"kind": "vendor", "name": "OpenAI 主账号", "platform": "openai", "vendor": "openai", "vendor_name": "OpenAI",
		"base_url": "https://api.openai.com/v1", "api_key": "sk-oa",
		"models": []map[string]any{{"code": "gpt-a", "upstream": "gpt-a-up"}, {"code": "gpt-b", "upstream": "gpt-b-up"}}}
	r := k.call("POST", "/admin/providers", k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	var p providerView
	r.into(t, &p)
	id := p.ID
	require.Equal(t, "responses", p.Provider.OpenAIProtocol, "OpenAI's own API speaks Responses")
	require.Equal(t, true, p.Extra["openai_apikey_responses_websockets_v2_enabled"])
	require.Nil(t, p.Extra["openai_ws_force_http"])
	k.publishFake("gpt-a", "openai", id, "gpt-a-up")
	p = k.provider(id)
	require.Equal(t, map[string]string{"gpt-a": "gpt-a-up"}, p.Provider.PublishedCodes)

	edit := func(models []map[string]any) *reply {
		return k.call("PUT", fmt.Sprintf("/admin/providers/%d", id), k.adm, map[string]any{"version": k.provider(id).Provider.Version,
			"name": "OpenAI 主账号", "vendor": "openai", "vendor_name": "OpenAI", "base_url": "https://api.openai.com/v1", "models": models})
	}
	r = edit([]map[string]any{{"code": "gpt-b", "upstream": "gpt-b-up"}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PROVIDER_CODE_PUBLISHED", r.Reason)
	require.Equal(t, []any{"gpt-a"}, r.field(t, "codes"))
	r = edit([]map[string]any{{"code": "gpt-a", "upstream": "gpt-a-v2"}, {"code": "gpt-b", "upstream": "gpt-b-up"}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PROVIDER_CODE_PUBLISHED", r.Reason)
	require.Equal(t, map[string]any{"gpt-a": "gpt-a-up", "gpt-b": "gpt-b-up"}, k.storedCreds(id)["model_mapping"], "a refused edit writes nothing")
	// Everything else is free: the other code, the published code's metadata.
	r = edit([]map[string]any{{"code": "gpt-a", "upstream": "gpt-a-up", "context_window": 400000}, {"code": "gpt-c", "upstream": "gpt-c-up"}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, map[string]any{"gpt-a": "gpt-a-up", "gpt-c": "gpt-c-up"}, k.storedCreds(id)["model_mapping"])

	// A queued publication counts too, and its upstream model is the one held.
	k.queueFake("gpt-c", "openai", id, "gpt-c-up")
	require.Equal(t, map[string]string{"gpt-a": "gpt-a-up", "gpt-c": "gpt-c-up"}, k.provider(id).Provider.PublishedCodes)
	r = edit([]map[string]any{{"code": "gpt-a", "upstream": "gpt-a-up"}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, []any{"gpt-c"}, r.field(t, "codes"))

	// Moving the base URL off OpenAI's own API takes the account out of WS.
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", id), k.adm, map[string]any{"version": k.provider(id).Provider.Version,
		"name": "OpenAI 主账号", "vendor": "openai", "vendor_name": "OpenAI", "base_url": "https://gateway.example.com/v1",
		"models": []map[string]any{{"code": "gpt-a", "upstream": "gpt-a-up"}, {"code": "gpt-c", "upstream": "gpt-c-up"}}})
	require.Equal(t, 200, r.Status, r.raw)
	p = k.provider(id) // a fresh read: decoding into p would merge into its old Extra map
	require.Equal(t, "responses", p.Provider.OpenAIProtocol, "the protocol stays")
	require.Equal(t, true, p.Extra["openai_ws_force_http"])
	require.Equal(t, "off", p.Extra["openai_apikey_responses_websockets_v2_mode"])
	require.Nil(t, p.Extra["openai_apikey_responses_websockets_v2_enabled"])
}

// queueFake makes code a draft whose publication is queued, served by account
// as upstream (catalog.PublishedCodesOnAccount reads such a version too).
func (k *keysEnv) queueFake(code, platform string, account int64, upstream string) {
	k.t.Helper()
	var mid, vid int64
	require.NoError(k.t, k.db.QueryRow(`INSERT INTO gatex_models (code, platform) VALUES ($1, $2) RETURNING id`, code, platform).Scan(&mid))
	require.NoError(k.t, k.db.QueryRow(`INSERT INTO gatex_model_versions (model_id, version_no) VALUES ($1, 1) RETURNING id`, mid).Scan(&vid))
	_, err := k.db.Exec(`INSERT INTO gatex_model_sources (version_id, account_id, upstream_model) VALUES ($1, $2, $3)`, vid, account, upstream)
	require.NoError(k.t, err)
	_, err = k.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1`, vid)
	require.NoError(k.t, err)
	_, err = k.db.Exec(`UPDATE gatex_models SET pending_action = 'publish', pending_version_id = $2 WHERE id = $1`, mid, vid)
	require.NoError(k.t, err)
}

// Two full edits from the same version: one wins, the other is told the
// provider changed. A row write that fails undoes the account write.
func TestProvidersEditAtomicity(t *testing.T) {
	k := newKeysEnv(t)
	var proxy int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO proxies (name, protocol, host, port) VALUES ('office', 'http', '10.0.0.9', 3128) RETURNING id`).Scan(&proxy))
	sh := map[string]any{"kind": "self_hosted", "name": "vLLM", "platform": "openai", "openai_protocol": "responses",
		"base_url": "http://10.0.0.5:8000/v1", "api_key": "sk-old", "proxy_id": proxy,
		"models": []map[string]any{{"code": "qwen3", "upstream": "Qwen/Qwen3-32B"}}}
	r := k.call("POST", "/admin/providers", k.adm, sh)
	require.Equal(t, 201, r.Status, r.raw)
	var p providerView
	r.into(t, &p)
	id := p.ID
	require.NotNil(t, p.ProxyID)
	require.Equal(t, proxy, *p.ProxyID, "the proxy is saved")
	require.Equal(t, "responses", p.Provider.OpenAIProtocol, "the protocol picked wins over the address")
	require.Equal(t, "force_responses", p.Extra["openai_responses_mode"])
	require.Equal(t, true, p.Extra["openai_ws_force_http"], "a Responses server other than OpenAI's own stays out of WS")
	require.Equal(t, "off", p.Extra["openai_apikey_responses_websockets_v2_mode"])
	require.Nil(t, p.Extra["openai_apikey_responses_websockets_v2_enabled"])

	full := func(name, key, metrics string) []byte {
		raw, err := json.Marshal(map[string]any{"version": p.Provider.Version, "name": name, "base_url": "http://10.0.0.6:8000/v1",
			"api_key": key, "metrics_url": metrics, "openai_protocol": "chat_completions", "proxy_id": 0,
			"models": []map[string]any{{"code": "qwen3", "upstream": "Qwen/Qwen3-32B-AWQ"}}})
		require.NoError(t, err)
		return raw
	}
	path := fmt.Sprintf("%s/admin/providers/%d", base, id)
	var wg sync.WaitGroup
	statuses := make([]*reply, 2)
	for i := range statuses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			statuses[i] = k.do("PUT", path, k.adm.jwt, full(fmt.Sprintf("vLLM %d", i), "", ""))
		}(i)
	}
	wg.Wait()
	got := []int{statuses[0].Status, statuses[1].Status}
	require.ElementsMatch(t, []int{200, 409}, got, statuses[0].raw+statuses[1].raw)
	for _, s := range statuses {
		if s.Status == 409 {
			require.Equal(t, "GATEX_PROVIDER_CHANGED", s.Reason)
		}
	}
	p = k.provider(id)
	require.Nil(t, p.ProxyID, "proxy_id 0 clears it")
	require.Equal(t, "chat_completions", p.Provider.OpenAIProtocol)
	require.Equal(t, true, p.Extra["openai_ws_force_http"])

	// The row write fails (a trigger stands in for a database fault): the
	// account is put back as it was, the stored key included.
	before := k.storedCreds(id)
	_, err := k.db.Exec(`CREATE FUNCTION gatex_test_fail_row() RETURNS trigger AS $$
BEGIN
  IF NEW.metrics_url = 'http://fail.example/metrics' THEN RAISE EXCEPTION 'row write failed'; END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql`)
	require.NoError(t, err)
	_, err = k.db.Exec(`CREATE TRIGGER gatex_test_fail_row BEFORE UPDATE ON gatex_providers FOR EACH ROW EXECUTE FUNCTION gatex_test_fail_row()`)
	require.NoError(t, err)
	r = k.do("PUT", path, k.adm.jwt, full("vLLM renamed", "sk-new", "http://fail.example/metrics"))
	require.Equal(t, 500, r.Status, r.raw)
	after := k.provider(id)
	require.Equal(t, p.Name, after.Name)
	require.Equal(t, before, k.storedCreds(id), "credentials, key and mapping are back")
	require.Equal(t, p.Extra["openai_responses_mode"], after.Extra["openai_responses_mode"])
	require.Equal(t, p.Provider.Version, after.Provider.Version, "the row did not move")
}

// A Kimi Coding Plan account keeps its mode on an edit that does not send one;
// scheduling edits set and clear the proxy.
func TestProvidersModeAndProxy(t *testing.T) {
	k := newKeysEnv(t)
	var proxy int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO proxies (name, protocol, host, port) VALUES ('office', 'http', '10.0.0.9', 3128) RETURNING id`).Scan(&proxy))
	body := map[string]any{"kind": "vendor", "name": "Kimi Coding", "platform": "kimi", "account_mode": "coding", "vendor": "kimi-coding-plan",
		"vendor_name": "Kimi Coding Plan", "base_url": "https://api.kimi.com/coding/v1", "api_key": "sk-kimi",
		"models": []map[string]any{{"code": "kimi-for-coding", "upstream": "kimi-for-coding"}}}
	r := k.call("POST", "/admin/providers", k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	var p providerView
	r.into(t, &p)
	require.Equal(t, "coding", k.storedCreds(p.ID)["account_mode"])
	require.Equal(t, "", p.Provider.OpenAIProtocol)
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", p.ID), k.adm, map[string]any{"version": p.Provider.Version, "name": "Kimi Coding 2",
		"vendor": "kimi-coding-plan", "vendor_name": "Kimi Coding Plan", "base_url": "https://api.kimi.com/coding/v1",
		"models": []map[string]any{{"code": "kimi-for-coding", "upstream": "kimi-for-coding", "context_window": 262144}}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "coding", k.storedCreds(p.ID)["account_mode"], "no mode sent: the stored one stays")

	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", p.ID), k.adm, map[string]any{"proxy_id": proxy})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Equal(t, proxy, *p.ProxyID)
	require.Equal(t, "coding", k.storedCreds(p.ID)["account_mode"], "a scheduling edit leaves the credentials alone")
	r = k.call("PUT", fmt.Sprintf("/admin/providers/%d", p.ID), k.adm, map[string]any{"proxy_id": 0})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Nil(t, p.ProxyID, "proxy_id 0 clears it")

	// The table keeps its shape: two kinds, a vendor needs its vendor, models
	// are objects.
	const bare = int64(900001) // no foreign key: any account id will do
	for _, bad := range []string{
		`INSERT INTO gatex_providers (account_id, kind) VALUES ($1, 'external')`,
		`INSERT INTO gatex_providers (account_id, kind, vendor) VALUES ($1, 'vendor', '')`,
		`INSERT INTO gatex_providers (account_id, kind, vendor, models) VALUES ($1, 'vendor', 'x', '[{"code": 1}]')`,
	} {
		_, err := k.db.Exec(bad, bare)
		require.Error(t, err, bad)
	}
	_, err := k.db.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, models) VALUES ($1, 'vendor', 'x', '[{"code": "a", "model_type": "chat", "context_window": 0}]')`, bare)
	require.NoError(t, err)
}

// 同时生成目录草稿: one catalog draft per model code with the new account as its
// source; a code the catalog already has fails alone, the account stays.
func TestProvidersCreateDrafts(t *testing.T) {
	k := newKeysEnv(t)
	r := k.call("POST", "/admin/catalog/models", k.adm, map[string]any{"code": "glm-4.6", "platform": "zhipu"})
	require.Equal(t, 201, r.Status, r.raw)

	body := map[string]any{"kind": "vendor", "name": "智谱", "platform": "zhipu", "account_mode": "coding", "vendor": "zhipu", "vendor_name": "智谱 GLM",
		"base_url": "https://open.bigmodel.cn/api/coding/paas/v4", "api_key": "sk-glm", "create_drafts": true,
		"models": []map[string]any{{"code": "glm-4.6", "upstream": "glm-4.6"}, {"code": "glm-4.5-air", "upstream": "glm-4.5-air", "context_window": 128000},
			{"code": "embedding-3", "upstream": "embedding-3", "model_type": "embedding"}}}
	r = k.call("POST", "/admin/providers", k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	var p providerView
	r.into(t, &p)
	require.Equal(t, "coding", k.storedCreds(p.ID)["account_mode"])
	require.Len(t, p.Drafts, 3)
	require.Equal(t, "glm-4.6", p.Drafts[0].Code)
	require.Equal(t, "GATEX_MODEL_CODE_TAKEN", p.Drafts[0].Reason)
	require.Zero(t, p.Drafts[0].ModelID)
	for _, d := range p.Drafts[1:] {
		require.NotZero(t, d.ModelID, d.Code)
		require.Empty(t, d.Reason)
		r = k.call("GET", fmt.Sprintf("/admin/catalog/models/%d", d.ModelID), k.adm, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var m struct {
			Code     string `json:"code"`
			Platform string `json:"platform"`
			Status   string `json:"status"`
			Draft    struct {
				Vendor        string `json:"vendor"`
				ModelType     string `json:"model_type"`
				ContextWindow int    `json:"context_window"`
				Sources       []struct {
					AccountID     int64  `json:"account_id"`
					UpstreamModel string `json:"upstream_model"`
					Enabled       bool   `json:"enabled"`
				} `json:"sources"`
			} `json:"draft"`
		}
		r.into(t, &m)
		require.Equal(t, d.Code, m.Code)
		require.Equal(t, "zhipu", m.Platform)
		require.Equal(t, "draft", m.Status)
		require.Equal(t, "智谱 GLM", m.Draft.Vendor)
		require.Len(t, m.Draft.Sources, 1)
		require.Equal(t, p.ID, m.Draft.Sources[0].AccountID)
		require.Equal(t, d.Code, m.Draft.Sources[0].UpstreamModel)
		require.True(t, m.Draft.Sources[0].Enabled)
		if d.Code == "embedding-3" {
			require.Equal(t, "embedding", m.Draft.ModelType)
		} else {
			require.Equal(t, 128000, m.Draft.ContextWindow)
		}
	}
	require.Zero(t, k.groupsOf(p.ID), "drafts publish nothing")
}

// The missing-user switch (an empty user message for Chat Completions requests
// that have none) is stored in the account's extra: set on create, kept by a
// scheduling edit and by a full edit that leaves it out, cleared by false, and
// refused off openai.
func TestProvidersFillMissingUser(t *testing.T) {
	k := newKeysEnv(t)
	sh := map[string]any{"kind": "self_hosted", "name": "Qwen3.8", "platform": "openai", "fill_missing_user": true,
		"base_url": "http://10.0.0.5:8000/v1", "api_key": "sk-q", "models": []map[string]any{{"code": "qwen3.8", "upstream": "Qwen/Qwen3.8-27B"}}}
	r := k.call("POST", "/admin/providers", k.adm, sh)
	require.Equal(t, 201, r.Status, r.raw)
	var p providerView
	r.into(t, &p)
	id := p.ID
	require.True(t, p.Provider.FillMissingUser)
	require.Equal(t, true, p.Extra["gatex_fill_missing_user"])

	path := fmt.Sprintf("/admin/providers/%d", id)
	r = k.call("PUT", path, k.adm, map[string]any{"priority": 5})
	require.Equal(t, 200, r.Status, r.raw)
	require.True(t, k.provider(id).Provider.FillMissingUser, "a scheduling edit keeps it")

	full := func(extra map[string]any) *reply {
		body := map[string]any{"version": k.provider(id).Provider.Version, "name": "Qwen3.8", "base_url": "http://10.0.0.5:8000/v1",
			"models": []map[string]any{{"code": "qwen3.8", "upstream": "Qwen/Qwen3.8-27B"}}}
		for key, v := range extra {
			body[key] = v
		}
		return k.call("PUT", path, k.adm, body)
	}
	r = full(nil)
	require.Equal(t, 200, r.Status, r.raw)
	p = k.provider(id)
	require.True(t, p.Provider.FillMissingUser, "a full edit without the field keeps it")
	require.Equal(t, true, p.Extra["gatex_fill_missing_user"])
	require.Equal(t, "force_chat_completions", p.Extra["openai_responses_mode"], "the protocol extras are written beside it")

	r = full(map[string]any{"fill_missing_user": false})
	require.Equal(t, 200, r.Status, r.raw)
	p = k.provider(id)
	require.False(t, p.Provider.FillMissingUser)
	require.NotContains(t, p.Extra, "gatex_fill_missing_user")

	r = full(map[string]any{"fill_missing_user": true, "openai_protocol": "responses"})
	require.Equal(t, 200, r.Status, r.raw)
	p = k.provider(id)
	require.True(t, p.Provider.FillMissingUser, "Responses converts the filled conversation too")
	require.Equal(t, "responses", p.Provider.OpenAIProtocol)

	r = full(map[string]any{"openai_protocol": "passthrough"})
	require.Equal(t, 200, r.Status, r.raw)
	p = k.provider(id)
	require.False(t, p.Provider.FillMissingUser, "passthrough has no Chat Completions path")
	require.NotContains(t, p.Extra, "gatex_fill_missing_user")

	an := map[string]any{"kind": "self_hosted", "name": "Claude 内部", "platform": "anthropic", "fill_missing_user": true,
		"base_url": "http://10.0.0.7:8000", "api_key": "sk-a", "models": []map[string]any{{"code": "claude-x", "upstream": "claude-x"}}}
	r = k.call("POST", "/admin/providers", k.adm, an)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "fill_missing_user", r.field(t, "field"))
}
