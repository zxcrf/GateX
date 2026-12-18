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
	require.NotNil(t, c.CheckRedirect)
	require.ErrorIs(t, c.CheckRedirect(nil, nil), http.ErrUseLastResponse)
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
