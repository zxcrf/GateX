//go:build unit

package opsagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
)

func netProbeCall(id string, args map[string]any) fakeToolCall {
	raw, _ := json.Marshal(args)
	return toolCall(id, "gatex_net_probe", string(raw))
}

func decodeProbeResult(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &out), "probe result must be JSON: %s", raw)
	return out
}

func TestNetProbeRegisteredTargetsMetricsAndDisabledES(t *testing.T) {
	const (
		esAPIKey          = "es-api-key-SECRET-111"
		esPassword        = "es-password-SECRET-222"
		esUsername        = "es-user-SECRET-333"
		bodyMarker        = "BODY_SECRET_MARKER"
		cookieMarker      = "COOKIE_SECRET_MARKER"
		authHeaderSecret  = "AUTH_HEADER_SECRET_MARKER"
		upstreamURLSecret = "UPSTREAM_URL_SECRET_444"
	)

	var (
		mu             sync.Mutex
		probeAuth      string
		probeCookie    string
		upstreamAuth   string
		bodyGate       = make(chan struct{})
		upstreamSecret = "sk-upstream-SECRET-555"
	)
	t.Cleanup(func() { close(bodyGate) })

	tlsES := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		probeAuth = r.Header.Get("Authorization")
		probeCookie = r.Header.Get("Cookie")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "probe-req-1")
		w.Header().Set("Set-Cookie", cookieMarker)
		w.Header().Set("WWW-Authenticate", "Bearer "+authHeaderSecret)
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hold the body until the client closes or the gate is released: a probe
		// that tried to read the body would stall here.
		select {
		case <-r.Context().Done():
		case <-bodyGate:
			_, _ = w.Write([]byte(bodyMarker))
		case <-time.After(2 * time.Second):
			_, _ = w.Write([]byte(bodyMarker))
		}
	}))
	t.Cleanup(tlsES.Close)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("X-Request-Id", "upstream-req-1")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(bodyMarker))
	}))
	t.Cleanup(upstream.Close)

	pgListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgListener.Close() })
	go acceptAndClose(pgListener)

	redisListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisListener.Close() })
	go acceptAndClose(redisListener)

	pgAddr, ok := pgListener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	redisAddr, ok := redisListener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	pgPort := pgAddr.Port
	redisPort := redisAddr.Port
	upstreamURLHostPort := strings.TrimPrefix(upstream.URL, "http://")

	channels := []opsagent.ESChannel{
		{
			Name:          opsagent.ESChannelRequestLog,
			Enabled:       true,
			URLs:          []string{tlsES.URL},
			Username:      esUsername,
			Password:      esPassword,
			APIKey:        esAPIKey,
			TLSSkipVerify: true,
			IndexPatterns: []string{"gatex-body-log-*"},
		},
		{
			Name:     opsagent.ESChannelLogMirror,
			Enabled:  false,
			URLs:     []string{upstream.URL},
			Username: "mirror-user-SECRET",
			Password: "mirror-pass-SECRET",
		},
	}

	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 64
		c.RateLimitPerMinute = 1000
	}, func(d *opsagent.Deps) {
		d.AppConfig = &config.Config{
			RunMode:  "standard",
			Database: config.DatabaseConfig{Host: "127.0.0.1", Port: pgPort, SSLMode: "disable"},
			Redis:    config.RedisConfig{Host: "127.0.0.1", Port: redisPort},
		}
		d.ESChannels = func() []opsagent.ESChannel { return channels }
		d.UpstreamAccount = func(_ context.Context, id int64) (opsagent.UpstreamAccountTarget, error) {
			if id != 42 {
				return opsagent.UpstreamAccountTarget{}, errors.New("not found")
			}
			return opsagent.UpstreamAccountTarget{
				AccountID:   42,
				Platform:    "openai",
				AccountType: "apikey",
				URL:         "http://es-user:" + upstreamURLSecret + "@" + upstreamURLHostPort,
			}, nil
		}
	})

	cfg := apiConfigPayload(t, engine, "jwt-platform", "")
	var probeDef *struct {
		Name           string `json:"name"`
		Description    string `json:"description"`
		ReadOnly       bool   `json:"readOnly"`
		RequireConfirm bool   `json:"requireConfirm"`
	}
	for i := range cfg.Tools {
		if cfg.Tools[i].Name == "gatex_net_probe" {
			probeDef = &cfg.Tools[i]
			break
		}
	}
	require.NotNil(t, probeDef, "gatex_net_probe must be exposed")
	require.True(t, probeDef.ReadOnly)
	require.False(t, probeDef.RequireConfirm)
	require.Contains(t, probeDef.Description, "绝不读取响应正文")

	calls := []fakeToolCall{
		netProbeCall("p_es_reqlog", map[string]any{"target": "es_reqlog"}),
		netProbeCall("p_upstream", map[string]any{"target": "upstream_account", "account_id": 42}),
		netProbeCall("p_pg", map[string]any{"target": "postgres"}),
		netProbeCall("p_redis", map[string]any{"target": "redis"}),
		netProbeCall("p_es_mirror", map[string]any{"target": "es_logmirror"}),
		// Blocked / rejected inputs.
		netProbeCall("b_url", map[string]any{"target": "http://127.0.0.1:9/"}),
		netProbeCall("b_ip", map[string]any{"target": "127.0.0.1"}),
		netProbeCall("b_unknown", map[string]any{"target": "evil"}),
		netProbeCall("b_account_zero", map[string]any{"target": "upstream_account"}),
		netProbeCall("b_account_unknown", map[string]any{"target": "upstream_account", "account_id": 999}),
		netProbeCall("b_account_misused", map[string]any{"target": "postgres", "account_id": 42}),
	}
	gw.handler = scriptedGateway(calls, "PROBE_DONE")

	start := time.Now()
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-net-probe", "m1", 11, "run net probe"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Less(t, time.Since(start), 1500*time.Millisecond, "probe must not wait for the response body")
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, len(calls))

	// Registered TLS/HTTP ES target.
	esRes := decodeProbeResult(t, results[0])
	require.Equal(t, "ok", esRes["status"])
	require.Equal(t, true, esRes["ok"])
	dns := probeMap(t, esRes["dns"])
	require.NotEmpty(t, dns["ips"])
	require.Contains(t, dns, "duration_ms")
	tcp := probeMap(t, esRes["tcp"])
	require.Equal(t, true, tcp["connected"])
	require.Contains(t, tcp, "duration_ms")
	tlsInfo := probeMap(t, esRes["tls"])
	require.Equal(t, true, tlsInfo["attempted"])
	require.Contains(t, tlsInfo["version"], "TLS 1.")
	require.Contains(t, tlsInfo, "duration_ms")
	cert := probeMap(t, tlsInfo["certificate"])
	require.Contains(t, cert, "not_after")
	require.Contains(t, cert, "days_remaining")
	httpInfo := probeMap(t, esRes["http"])
	require.Equal(t, float64(200), httpInfo["status"])
	require.Contains(t, httpInfo, "ttfb_ms")
	headers := probeMap(t, httpInfo["headers"])
	require.Equal(t, "probe-req-1", headers["x-request-id"])
	require.Equal(t, "application/json", headers["content-type"])
	require.NotContains(t, headers, "set-cookie")
	require.NotContains(t, headers, "www-authenticate")

	// Upstream account: address resolved, userinfo stripped, credentials never echoed.
	upRes := decodeProbeResult(t, results[1])
	require.Equal(t, "ok", upRes["status"])
	require.Equal(t, float64(42), upRes["account_id"])
	require.Equal(t, "openai", upRes["platform"])
	require.Equal(t, float64(502), probeMap(t, upRes["http"])["status"])
	require.NotContains(t, results[1], upstreamURLSecret)
	require.NotContains(t, results[1], "es-user")

	// TCP registered targets.
	for _, idx := range []int{2, 3} {
		tcpRes := decodeProbeResult(t, results[idx])
		require.Equal(t, "ok", tcpRes["status"], "target %d", idx)
		require.Equal(t, true, probeMap(t, tcpRes["tcp"])["connected"])
		require.NotContains(t, tcpRes, "http")
		require.NotContains(t, tcpRes, "tls")
	}

	// Disabled ES channel degrades clearly instead of dialing.
	mirrorRes := decodeProbeResult(t, results[4])
	require.Equal(t, "disabled", mirrorRes["status"])
	require.Equal(t, false, mirrorRes["enabled"])
	require.Equal(t, false, mirrorRes["ok"])
	require.Contains(t, mirrorRes["message"], "未启用")
	require.NotContains(t, results[4], "mirror-pass-SECRET")
	require.NotContains(t, results[4], "mirror-user-SECRET")

	// Every blocked call fails closed.
	for i := 5; i < len(calls); i++ {
		require.Contains(t, results[i], "拒绝", "blocked call %d must be rejected: %s", i, results[i])
	}
	require.Contains(t, results[4], "es_logmirror")

	// Body never appears, and no credentials were sent or leaked.
	for _, leak := range []string{bodyMarker, cookieMarker, authHeaderSecret, esAPIKey, esPassword, esUsername} {
		for i, r := range results {
			require.NotContains(t, r, leak, "result %d must not contain %q", i, leak)
		}
	}
	mu.Lock()
	require.Empty(t, probeAuth, "probe must not send credentials")
	require.Empty(t, probeCookie)
	require.Empty(t, upstreamAuth)
	mu.Unlock()
	for _, call := range gw.Calls() {
		require.NotContains(t, call.Body, upstreamSecret)
	}
}

func TestNetProbeESEnabledWithoutURLsIsDisabledAndUnconfiguredDepsDegrade(t *testing.T) {
	channels := []opsagent.ESChannel{
		{Name: opsagent.ESChannelRequestLog, Enabled: true, URLs: nil},
		{Name: opsagent.ESChannelLogMirror, Enabled: true, URLs: []string{"https://" + "user:url-secret@127.0.0.1:1"}},
	}
	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 32
		c.RateLimitPerMinute = 1000
	}, func(d *opsagent.Deps) {
		d.AppConfig = &config.Config{}
		d.ESChannels = func() []opsagent.ESChannel { return channels }
	})
	calls := []fakeToolCall{
		netProbeCall("p_es_empty", map[string]any{"target": "es_reqlog"}),
		netProbeCall("p_pg_missing", map[string]any{"target": "postgres"}),
		netProbeCall("p_redis_missing", map[string]any{"target": "redis"}),
		netProbeCall("p_upstream_unconfigured", map[string]any{"target": "upstream_account", "account_id": 7}),
		netProbeCall("p_es_mirror_invalid_host", map[string]any{"target": "es_logmirror"}),
	}
	gw.handler = scriptedGateway(calls, "DEGRADE_DONE")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-net-degrade", "m1", 11, "degrade"))
	require.Equal(t, http.StatusOK, w.Code)
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, len(calls))

	esEmpty := decodeProbeResult(t, results[0])
	require.Equal(t, "disabled", esEmpty["status"])
	require.Equal(t, false, esEmpty["enabled"])
	for _, idx := range []int{1, 2, 3} {
		res := decodeProbeResult(t, results[idx])
		require.Equal(t, "unavailable", res["status"], "result %d", idx)
		require.Equal(t, false, res["ok"])
	}
	// es_logmirror points at a closed port; TCP failure is structured and never
	// echoes URL credentials.
	mirrorRes := decodeProbeResult(t, results[4])
	require.Equal(t, "error", mirrorRes["status"])
	require.Equal(t, false, mirrorRes["ok"])
	require.Equal(t, false, probeMap(t, mirrorRes["tcp"])["connected"])
	require.Equal(t, "TCP 连接失败", mirrorRes["error"])
	require.NotContains(t, results[4], "url-secret")
	require.NotContains(t, results[4], "user:")
}

func acceptAndClose(l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

func probeMap(t *testing.T, value any) map[string]any {
	t.Helper()
	out, ok := value.(map[string]any)
	require.True(t, ok, "expected JSON object, got %T", value)
	return out
}
