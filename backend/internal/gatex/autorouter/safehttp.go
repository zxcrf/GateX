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

// newSafeDialer returns a dialer whose Control hook refuses link-local (cloud
// metadata), multicast, unspecified and broadcast addresses at dial time.
// Loopback and RFC1918 addresses stay reachable: the decision service usually
// runs on the same host or in the deployment's private network.
func newSafeDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{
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
}

func dialContextForAllowedHosts(dialer *net.Dialer, allowedHosts []string) func(context.Context, string, string) (net.Conn, error) {
	set, err := parseAllowedHosts(allowedHosts)
	if err != nil {
		// Fail closed: an invalid allowlist must not widen the dial surface.
		return func(context.Context, string, string) (net.Conn, error) {
			return nil, err
		}
	}
	if !set.empty() {
		return set.dialContext(dialer)
	}
	return dialer.DialContext
}

// NewClassifierHTTPClient returns the HTTP client used on the classifier hot
// path. It keeps connections alive and allows HTTP/2, while still refusing
// redirects, ignoring proxy environment variables and blocking link-local
// (cloud metadata), multicast and unspecified addresses at dial time. When
// allowedHosts is non-empty, dials are restricted to the listed domains and
// IPs/CIDRs.
func NewClassifierHTTPClient(timeout time.Duration, allowedHosts []string) *http.Client {
	if timeout <= 0 {
		timeout = 250 * time.Millisecond
	}
	dialer := newSafeDialer(timeout)
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialContextForAllowedHosts(dialer, allowedHosts),
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     false,
		MaxIdleConnsPerHost:   64,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// NewProbeHTTPClient returns the short-lived HTTP client used by the
// /test-classifier endpoint and the health probe. It refuses redirects,
// ignores proxy environment variables and blocks link-local (cloud metadata),
// multicast and unspecified addresses at dial time. When allowedHosts is
// non-empty, dials are additionally restricted to the listed domains (exact or
// subdomain match) and IPs/CIDRs; the host is resolved once and the validated
// IP is dialed directly to avoid DNS rebinding.
func NewProbeHTTPClient(timeout time.Duration, allowedHosts []string) *http.Client {
	if timeout <= 0 {
		timeout = 250 * time.Millisecond
	}
	dialer := newSafeDialer(timeout)
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialContextForAllowedHosts(dialer, allowedHosts),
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

// NewSafeHTTPClient is the compatibility wrapper for NewProbeHTTPClient with
// no host allowlist.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	return NewProbeHTTPClient(timeout, nil)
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

// validateAllowedHosts checks that every non-empty entry is a valid CIDR, IP
// or domain name. An empty list is valid.
func validateAllowedHosts(entries []string) error {
	_, err := parseAllowedHosts(entries)
	return err
}

// allowedHostSet is the parsed form of an allowedHosts list.
type allowedHostSet struct {
	domains  []string
	networks []*net.IPNet
}

func parseAllowedHosts(entries []string) (*allowedHostSet, error) {
	set := &allowedHostSet{}
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		domain, network, err := parseAllowedHostEntry(entry)
		if err != nil {
			return nil, err
		}
		if network != nil {
			set.networks = append(set.networks, network)
		} else {
			set.domains = append(set.domains, domain)
		}
	}
	return set, nil
}

func parseAllowedHostEntry(entry string) (string, *net.IPNet, error) {
	if strings.Contains(entry, "/") {
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return "", nil, fmt.Errorf("autorouter: invalid allowed host CIDR %q", entry)
		}
		return "", network, nil
	}
	if ip := net.ParseIP(entry); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return "", &net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)}, nil
		}
		return "", &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)}, nil
	}
	domain := normalizeHost(entry)
	if !isValidDomain(domain) {
		return "", nil, fmt.Errorf("autorouter: invalid allowed host %q", entry)
	}
	return domain, nil, nil
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	host = strings.TrimSuffix(host, ".")
	return strings.ToLower(host)
}

func isValidDomain(domain string) bool {
	if domain == "" || len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return false
		}
	}
	return true
}

func (s *allowedHostSet) empty() bool {
	return len(s.domains) == 0 && len(s.networks) == 0
}

func (s *allowedHostSet) containsIP(ip net.IP) bool {
	for _, network := range s.networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *allowedHostSet) matchesDomain(host string) bool {
	host = normalizeHost(host)
	for _, domain := range s.domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// dialContext returns a DialContext that enforces the allowlist. IP literals
// must pass the SSRF check and match an allowed CIDR. Domain names that match
// an allowed domain may resolve to any SSRF-safe IP; other domains must
// resolve to an IP inside an allowed CIDR. The resolved IP is dialed directly
// so a second DNS lookup cannot swap in a different address.
func (s *allowedHostSet) dialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if host == "" {
			return nil, fmt.Errorf("autorouter: empty host in %q", addr)
		}
		if ip := net.ParseIP(host); ip != nil {
			if !allowedDialIP(ip) {
				return nil, fmt.Errorf("autorouter: address %s is not allowed", ip)
			}
			if !s.containsIP(ip) {
				return nil, fmt.Errorf("autorouter: address %s is not in allowed hosts", ip)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		requireCIDR := !s.matchesDomain(host)
		return s.resolveAndDial(ctx, dialer, network, host, port, requireCIDR)
	}
}

func (s *allowedHostSet) resolveAndDial(ctx context.Context, dialer *net.Dialer, network, host, port string, requireCIDR bool) (net.Conn, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("autorouter: no addresses for %q", host)
	}
	var lastErr error
	for _, addr := range addrs {
		ip := addr.IP
		if !allowedDialIP(ip) {
			lastErr = fmt.Errorf("autorouter: address %s is not allowed", ip)
			continue
		}
		if requireCIDR && !s.containsIP(ip) {
			lastErr = fmt.Errorf("autorouter: address %s is not in allowed hosts", ip)
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("autorouter: no allowed address for %q", host)
	}
	return nil, lastErr
}

// ProbeHealth asks baseURL's /healthz with the SSRF-safe probe transport and
// the given timeout. The response body is capped at 4 KiB.
func ProbeHealth(ctx context.Context, baseURL string, timeout time.Duration) (Health, error) {
	return ProbeHealthWithAllowedHosts(ctx, baseURL, timeout, nil)
}

// ProbeHealthWithAllowedHosts is ProbeHealth with an optional host allowlist
// (domains, IPs or CIDRs). An empty allowlist only applies the SSRF checks.
func ProbeHealthWithAllowedHosts(ctx context.Context, baseURL string, timeout time.Duration, allowedHosts []string) (Health, error) {
	baseURL = strings.TrimSpace(baseURL)
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Health{}, errors.New("autorouter: classifier url must be http or https")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := NewProbeHTTPClient(timeout, allowedHosts)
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
