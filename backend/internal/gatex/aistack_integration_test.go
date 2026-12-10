//go:build integration

package gatex_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/aistack"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sso"
)

const aistackGPUStackKey = "gpustack-gateway-secret"

// fakeAIStack answers the three AIStack routes GateX reads and keeps the
// tickets it was sent.
type fakeAIStack struct {
	mu      sync.Mutex
	tickets []string
	conns   []string
}

func (f *fakeAIStack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.tickets = append(f.tickets, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	f.conns = append(f.conns, r.Header.Get("X-GPUStack-Connection-ID"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/admin/settings/system/gpustack/connections":
		_, _ = w.Write([]byte(`{"code":200,"data":[{"id":"c-1","name":"主集群","enabled":true,"base_url":"http://gpustack.internal","has_credentials":true}]}`))
	case "GET /api/v1/gpustack/models":
		_, _ = w.Write([]byte(`{"code":200,"data":{"items":[{"connection_id":"c-1","model_id":42,"name":"qwen3-32b","call_name":"qwen3-32b-route","replicas":2,"ready_replicas":2}],"page":1,"page_size":20,"total":1}}`))
	case "GET /api/v1/config/public":
		_, _ = w.Write([]byte(`{"code":200,"data":{"capabilities":{"auth":{"password_login":{"enabled":true}},"benchpilot":{"enabled":false}}}}`))
	case "POST /api/v1/gpustack/models/42/call-target":
		_, _ = w.Write([]byte(`{"code":200,"data":{"name":"qwen3-32b","call_name":"qwen3-32b-route","backend":"vllm","base_url":"http://gpustack-gw.internal/v1","api_key":"` + aistackGPUStackKey + `"}}`))
	case "POST /api/v1/gpustack/models/43/call-target":
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":409,"msg":"所选部署没有可调用的就绪专用路由"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newAIStackEnv(t *testing.T) (*keysEnv, *fakeAIStack) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	issuer, err := sso.New(sso.Config{Enabled: true, Issuer: ssoTestIssuer, SigningKey: pemKey,
		Audience: sso.DefaultAudience, TicketTTL: sso.DefaultTicketTTL})
	require.NoError(t, err)
	fake := &fakeAIStack{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	client, err := aistack.New(aistack.Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	require.NoError(t, err)
	return newKeysEnvOpts(t, envOpts{opt: gatex.Options{SSO: issuer, AIStack: client}}), fake
}

// A platform administrator lists AIStack's GPUStack connections and ready
// deployments, then adds one as a provider: the address and key come from
// AIStack on the server, never from (or back to) the browser, and every call
// to AIStack carries a ticket for that administrator.
func TestAIStackGPUStackProvider(t *testing.T) {
	k, fake := newAIStackEnv(t)

	r := k.call("GET", "/admin/aistack/gpustack/connections", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, `"id":"c-1"`)
	require.NotContains(t, r.raw, "gpustack.internal", "only id, name and enabled are passed on")

	require.Equal(t, 400, k.call("GET", "/admin/aistack/gpustack/deployments", k.adm, nil).Status)
	require.Equal(t, 400, k.call("GET", "/admin/aistack/gpustack/deployments?connection_id=c-1&page_size=500", k.adm, nil).Status)
	r = k.call("GET", "/admin/aistack/gpustack/deployments?connection_id=c-1", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, "qwen3-32b-route")

	body := map[string]any{"kind": "self_hosted", "base_url": "http://ignored.example/v1", "api_key": "ignored",
		"aistack": map[string]any{"connection_id": "c-1", "model_id": 42}}
	r = k.call("POST", "/admin/providers", k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	require.NotContains(t, r.raw, aistackGPUStackKey)
	var p providerView
	r.into(t, &p)
	require.Equal(t, "openai", p.Platform)
	require.Equal(t, "GPUStack · qwen3-32b", p.Name)
	require.Len(t, p.Provider.Models, 1)
	require.Equal(t, "qwen3-32b-route", p.Provider.Models[0].Upstream)
	creds := k.storedCreds(p.ID)
	require.Equal(t, aistackGPUStackKey, creds["api_key"])
	require.Equal(t, "http://gpustack-gw.internal/v1", creds["base_url"])

	r = k.call("POST", "/admin/providers", k.adm, map[string]any{"kind": "self_hosted",
		"aistack": map[string]any{"connection_id": "c-1", "model_id": 43}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Contains(t, r.raw, "GATEX_AISTACK_DEPLOYMENT_NOT_READY")
	require.NotContains(t, r.raw, "就绪专用路由", "AIStack's own text is not passed on")

	fake.mu.Lock()
	tickets, conns := append([]string(nil), fake.tickets...), append([]string(nil), fake.conns...)
	fake.mu.Unlock()
	require.Len(t, tickets, 4)
	require.Equal(t, []string{"", "c-1", "c-1", "c-1"}, conns)
	for _, tk := range tickets {
		c := k.verifyTicket(tk)
		require.Equal(t, "platform_admin", c.Role)
		require.Equal(t, adminEmail, c.Email)
	}

	// Team roles never reach AIStack.
	team := k.createTeam(k.adm, k.adm.teamID, "aistack-team")
	m := k.createMember(k.adm, team, "ta@example.com", "team_admin")
	s := k.firstLogin(m)
	require.Equal(t, 403, k.call("GET", "/admin/aistack/gpustack/connections", s, nil).Status)
	fake.mu.Lock()
	require.Len(t, fake.tickets, 4)
	fake.mu.Unlock()
}

func TestAIStackGPUStackOff(t *testing.T) {
	k := newKeysEnv(t)
	r := k.call("GET", "/admin/aistack/gpustack/connections", k.adm, nil)
	require.Equal(t, 503, r.Status, r.raw)
	require.Contains(t, r.raw, "GATEX_AISTACK_NOT_CONFIGURED")
	r = k.call("POST", "/admin/providers", k.adm, map[string]any{"kind": "self_hosted",
		"aistack": map[string]any{"connection_id": "c-1", "model_id": 42}})
	require.Equal(t, 503, r.Status, r.raw)
}
