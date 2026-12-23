//go:build unit

package autorouter

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAllowedDialIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"8.8.8.8", true},
		{"::ffff:127.0.0.1", true},
		{"169.254.169.254", false},
		{"fe80::1", false},
		{"224.0.0.1", false},
		{"ff02::1", false},
		{"0.0.0.0", false},
		{"::", false},
		{"255.255.255.255", false},
		{"::ffff:169.254.169.254", false},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		require.NotNil(t, ip, tc.ip)
		require.Equal(t, tc.want, allowedDialIP(ip), tc.ip)
	}
	require.False(t, allowedDialIP(nil))
}

func TestSafeHTTPClientSettings(t *testing.T) {
	c := NewSafeHTTPClient(time.Second)
	tr, ok := c.Transport.(*http.Transport)
	require.True(t, ok)
	require.Nil(t, tr.Proxy, "proxy environment variables are ignored")
	require.True(t, tr.DisableKeepAlives, "probe client keeps short connections")
	require.NotNil(t, c.CheckRedirect)
	require.ErrorIs(t, c.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestClassifierHTTPClientSettings(t *testing.T) {
	c := NewClassifierHTTPClient(time.Second, nil)
	tr, ok := c.Transport.(*http.Transport)
	require.True(t, ok)
	require.False(t, tr.DisableKeepAlives, "classifier hot path keeps connections alive")
	require.GreaterOrEqual(t, tr.MaxIdleConnsPerHost, 64)
	require.True(t, tr.ForceAttemptHTTP2)
	require.Nil(t, tr.Proxy, "proxy environment variables are ignored")
	require.NotNil(t, c.CheckRedirect)
	require.ErrorIs(t, c.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestProbeHTTPClientSettings(t *testing.T) {
	c := NewProbeHTTPClient(time.Second, nil)
	tr, ok := c.Transport.(*http.Transport)
	require.True(t, ok)
	require.True(t, tr.DisableKeepAlives)
	require.False(t, tr.ForceAttemptHTTP2)
	require.Nil(t, tr.Proxy, "proxy environment variables are ignored")
	require.NotNil(t, c.CheckRedirect)
	require.ErrorIs(t, c.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestProbeHTTPClientAllowedHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	require.NoError(t, err)
	localhostURL := "http://localhost:" + port

	cases := []struct {
		name    string
		url     string
		allowed []string
		wantErr bool
	}{
		{"empty list allows loopback", srv.URL, nil, false},
		{"single ip allows loopback", srv.URL, []string{"127.0.0.1"}, false},
		{"cidr allows loopback", srv.URL, []string{"127.0.0.0/8"}, false},
		{"domain rejects loopback", srv.URL, []string{"example.com"}, true},
		{"localhost domain allows", localhostURL, []string{"localhost"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProbeHealthWithAllowedHosts(context.Background(), tc.url, time.Second, tc.allowed)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestAllowedHostSetDomainMatching(t *testing.T) {
	set, err := parseAllowedHosts([]string{"Example.COM."})
	require.NoError(t, err)
	require.True(t, set.matchesDomain("example.com"))
	require.True(t, set.matchesDomain("api.example.com"))
	require.True(t, set.matchesDomain("API.Example.Com."))
	require.False(t, set.matchesDomain("notexample.com"))
	require.False(t, set.matchesDomain("example.com.evil.net"))
}

func TestValidateAllowedHosts(t *testing.T) {
	require.NoError(t, validateAllowedHosts(nil))
	require.NoError(t, validateAllowedHosts([]string{}))
	require.NoError(t, validateAllowedHosts([]string{""}))
	require.NoError(t, validateAllowedHosts([]string{
		"10.0.0.0/8",
		"127.0.0.1",
		"::1",
		"decision-service.internal",
		"localhost",
		"Example.COM.",
	}))
	for _, bad := range []string{
		"10.0.0.0/33",
		"not a host",
		"http://example.com",
		"-bad.example.com",
		"bad-.example.com",
		"a..b",
		"exa mple.com",
	} {
		require.Error(t, validateAllowedHosts([]string{bad}), bad)
	}
}

func TestProbeHealthLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/healthz", r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"ok","backend":"onnxruntime","model":"m"}`))
	}))
	defer srv.Close()
	h, err := ProbeHealth(context.Background(), srv.URL, time.Second)
	require.NoError(t, err)
	require.Equal(t, "ok", h.Status)
	require.Equal(t, "onnxruntime", h.Backend)
	require.Equal(t, "m", h.Model)
}

func TestProbeHealthRejectsMetadata(t *testing.T) {
	_, err := ProbeHealth(context.Background(), "http://169.254.169.254", 200*time.Millisecond)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not allowed")
}

func TestProbeHealthRejectsRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/healthz", http.StatusFound)
	}))
	defer srv.Close()
	_, err := ProbeHealth(context.Background(), srv.URL, time.Second)
	require.Error(t, err)
	require.Contains(t, err.Error(), "302")
}

func TestProbeHealthRejectsInvalidScheme(t *testing.T) {
	_, err := ProbeHealth(context.Background(), "file:///etc/passwd", time.Second)
	require.Error(t, err)
	require.Contains(t, err.Error(), "http or https")
}

func TestProbeHealthBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxHealthResponseBytes+100)))
	}))
	defer srv.Close()
	_, err := ProbeHealth(context.Background(), srv.URL, time.Second)
	require.Error(t, err)
	require.Contains(t, err.Error(), "too large")
}
