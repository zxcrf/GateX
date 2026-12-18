package autorouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// maxHealthResponseBytes caps the /healthz body read by the probe and the
// console's test-classifier endpoint.
const maxHealthResponseBytes = 4 << 10

// Health is the decision service's /healthz answer.
type Health struct {
	Status  string `json:"status"`
	Backend string `json:"backend"`
	Model   string `json:"model"`
}

// NewSafeHTTPClient returns an HTTP client for the decision service and the
// console's test-classifier endpoint. It refuses redirects, ignores proxy
// environment variables, and blocks link-local (cloud metadata), multicast and
// unspecified addresses at dial time. Loopback and RFC1918 addresses stay
// reachable: the decision service usually runs on the same host or in the
// deployment's private network.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 250 * time.Millisecond
	}
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("autorouter: unresolved address %q", address)
			}
			if !allowedDialIP(ip) {
				return fmt.Errorf("autorouter: address %s is not allowed", ip)
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// allowedDialIP reports whether the dialer may connect to ip. Loopback and
// private (RFC1918) addresses are allowed; link-local (169.254.0.0/16,
// fe80::/10), multicast, unspecified and broadcast addresses are refused.
func allowedDialIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip.Equal(net.IPv4bcast) {
		return false
	}
	return true
}

// ProbeHealth asks baseURL's /healthz with the SSRF-safe transport and the
// given timeout. The response body is capped at 4 KiB.
func ProbeHealth(ctx context.Context, baseURL string, timeout time.Duration) (Health, error) {
	baseURL = strings.TrimSpace(baseURL)
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Health{}, errors.New("autorouter: classifier url must be http or https")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := NewSafeHTTPClient(timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/healthz", nil)
	if err != nil {
		return Health{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Health{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHealthResponseBytes))
		return Health{}, fmt.Errorf("autorouter: health status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthResponseBytes+1))
	if err != nil {
		return Health{}, err
	}
	if len(body) > maxHealthResponseBytes {
		return Health{}, errors.New("autorouter: health response too large")
	}
	var h Health
	if err := json.Unmarshal(body, &h); err != nil {
		return Health{}, fmt.Errorf("autorouter: health response: %w", err)
	}
	return h, nil
}
