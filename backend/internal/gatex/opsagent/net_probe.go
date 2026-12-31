package opsagent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SummerTea/agentkit"
)

const (
	probeTimeout     = 5 * time.Second
	probeMaxTLSBytes = 128
)

// Registered network probe targets. Anything outside this set (or an upstream
// account id resolved through Deps.UpstreamAccount) is rejected: the tool never
// accepts caller-supplied URLs or IP addresses.
const (
	ProbeTargetPostgres        = "postgres"
	ProbeTargetRedis           = "redis"
	ProbeTargetESRequestLog    = "es_reqlog"
	ProbeTargetESLogMirror     = "es_logmirror"
	ProbeTargetUpstreamAccount = "upstream_account"
)

// UpstreamAccountTarget is the non-secret service address of one registered
// upstream account, resolved by the host module. Credentials must never be
// copied into it.
type UpstreamAccountTarget struct {
	AccountID   int64
	Platform    string
	AccountType string
	URL         string
}

// netProbeTool exposes a read-only in-process network/TLS connectivity probe
// over registered targets only. It is implemented purely with the standard
// library and never reads or returns HTTP response bodies.
type netProbeTool struct {
	svc *Service
}

func (s *Service) newNetProbeTool() agentkit.Tool {
	return &netProbeTool{svc: s}
}

func (t *netProbeTool) Name() string { return "gatex_net_probe" }

func (t *netProbeTool) Description() string {
	return "只读网络与 TLS 连通性探针（纯标准库，超时 5s，免确认）。仅允许已登记目标枚举：postgres、redis、es_reqlog（请求体日志 ES）、es_logmirror（现场日志镜像 ES）、upstream_account（需同时提供有效 account_id）；拒绝任意 URL/IP，绝不读取或回显上游密钥与凭据。返回结构化 DNS 解析 IP 与耗时、TCP 建连耗时、TLS 版本与握手耗时、证书到期时间与剩余天数、HTTP 状态码、首字节耗时与安全非凭据响应头；绝不读取响应正文。ES 通道未启用时返回清晰未启用状态。"
}

func (t *netProbeTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"target": {"type": "string", "enum": ["postgres", "redis", "es_reqlog", "es_logmirror", "upstream_account"], "description": "已登记目标枚举；缺省时若提供 account_id 则视为 upstream_account"},
			"account_id": {"type": "integer", "description": "仅 upstream_account 使用：有效的上游账号 ID（正整数）"}
		}
	}`)
}

func (t *netProbeTool) ReadOnly() bool       { return true }
func (t *netProbeTool) RequireConfirm() bool { return false }

type netProbeArgs struct {
	Target    string `json:"target"`
	AccountID int64  `json:"account_id"`
}

type netProbeDNS struct {
	Host       string   `json:"host"`
	IPs        []string `json:"ips"`
	DurationMS float64  `json:"duration_ms"`
}

type netProbeTCP struct {
	Connected  bool    `json:"connected"`
	RemoteIP   string  `json:"remote_ip,omitempty"`
	DurationMS float64 `json:"duration_ms"`
}

type netProbeCertificate struct {
	Subject       string `json:"subject,omitempty"`
	Issuer        string `json:"issuer,omitempty"`
	NotBefore     string `json:"not_before,omitempty"`
	NotAfter      string `json:"not_after,omitempty"`
	DaysRemaining *int   `json:"days_remaining,omitempty"`
}

type netProbeTLS struct {
	Attempted   bool                 `json:"attempted"`
	Version     string               `json:"version,omitempty"`
	CipherSuite string               `json:"cipher_suite,omitempty"`
	DurationMS  float64              `json:"duration_ms"`
	Certificate *netProbeCertificate `json:"certificate,omitempty"`
	Error       string               `json:"error,omitempty"`
}

type netProbeHTTP struct {
	Status   int               `json:"status"`
	TTFBMS   float64           `json:"ttfb_ms"`
	Headers  map[string]string `json:"headers"`
	Duration float64           `json:"duration_ms"`
}

type netProbeResult struct {
	Target      string        `json:"target"`
	Channel     string        `json:"channel,omitempty"`
	AccountID   int64         `json:"account_id,omitempty"`
	Platform    string        `json:"platform,omitempty"`
	AccountType string        `json:"account_type,omitempty"`
	Enabled     *bool         `json:"enabled,omitempty"`
	OK          bool          `json:"ok"`
	Status      string        `json:"status"`
	Message     string        `json:"message,omitempty"`
	Endpoint    string        `json:"endpoint,omitempty"`
	Host        string        `json:"host,omitempty"`
	Port        int           `json:"port,omitempty"`
	Scheme      string        `json:"scheme,omitempty"`
	DNS         *netProbeDNS  `json:"dns,omitempty"`
	TCP         *netProbeTCP  `json:"tcp,omitempty"`
	TLS         *netProbeTLS  `json:"tls,omitempty"`
	HTTP        *netProbeHTTP `json:"http,omitempty"`
	Error       string        `json:"error,omitempty"`
}

type probeEndpoint struct {
	target      string
	channel     string
	accountID   int64
	platform    string
	accountType string
	host        string
	port        int
	scheme      string
	path        string
	tls         bool
	tlsSkip     bool
	caFile      string
}

func (t *netProbeTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	if len(rawArgs) > 4096 {
		return "", errors.New("gatex_net_probe 拒绝调用：参数过长")
	}
	var in netProbeArgs
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", errors.New("gatex_net_probe 参数无效：拒绝调用")
	}
	target := strings.TrimSpace(in.Target)
	if target == "" && in.AccountID > 0 {
		target = ProbeTargetUpstreamAccount
	}
	if target != ProbeTargetUpstreamAccount && in.AccountID != 0 {
		return "", errors.New("gatex_net_probe 拒绝调用：account_id 仅用于 upstream_account")
	}

	ep, disabled, err := t.resolveEndpoint(ctx, target, in.AccountID)
	if err != nil {
		return "", err
	}
	if disabled != nil {
		return encodeProbeResult(*disabled), nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	res := runNetProbe(probeCtx, ep, t.nowFunc())
	return encodeProbeResult(res), nil
}

func (t *netProbeTool) nowFunc() time.Time {
	if t.svc != nil && t.svc.now != nil {
		return t.svc.now()
	}
	return time.Now()
}

func encodeProbeResult(res netProbeResult) string {
	out := jsonString(res)
	return agentkit.DefaultRedactor().Redact(out)
}

func (t *netProbeTool) resolveEndpoint(ctx context.Context, target string, accountID int64) (probeEndpoint, *netProbeResult, error) {
	switch target {
	case ProbeTargetPostgres, ProbeTargetRedis:
		deps := t.svc.deps
		app := deps.AppConfig
		if app == nil {
			return probeEndpoint{}, probeUnavailable(target, "未配置服务运行参数，无法解析已登记目标"), nil
		}
		if target == ProbeTargetPostgres {
			host := strings.TrimSpace(app.Database.Host)
			port := app.Database.Port
			if host == "" || port <= 0 {
				return probeEndpoint{}, probeUnavailable(target, "PostgreSQL 目标未配置"), nil
			}
			return probeEndpoint{target: target, host: host, port: port, scheme: "postgres"}, nil, nil
		}
		host := strings.TrimSpace(app.Redis.Host)
		port := app.Redis.Port
		if host == "" || port <= 0 {
			return probeEndpoint{}, probeUnavailable(target, "Redis 目标未配置"), nil
		}
		scheme := "redis"
		if app.Redis.EnableTLS {
			scheme = "rediss"
		}
		return probeEndpoint{target: target, host: host, port: port, scheme: scheme, tls: app.Redis.EnableTLS}, nil, nil

	case ProbeTargetESRequestLog, ProbeTargetESLogMirror:
		channelName := ESChannelRequestLog
		if target == ProbeTargetESLogMirror {
			channelName = ESChannelLogMirror
		}
		ch, ok := t.lookupESChannel(channelName)
		if !ok {
			return probeEndpoint{}, nil, fmt.Errorf("gatex_net_probe 拒绝调用：未登记的 ES 通道 %q", channelName)
		}
		if !ch.Enabled || len(ch.URLs) == 0 {
			disabled := false
			return probeEndpoint{}, &netProbeResult{
				Target:  target,
				Channel: ch.Name,
				Enabled: &disabled,
				OK:      false,
				Status:  "disabled",
				Message: "该 ES 日志通道未启用",
			}, nil
		}
		rawURL := ""
		for _, candidate := range ch.URLs {
			if strings.TrimSpace(candidate) != "" {
				rawURL = candidate
				break
			}
		}
		if rawURL == "" {
			disabled := false
			return probeEndpoint{}, &netProbeResult{
				Target:  target,
				Channel: ch.Name,
				Enabled: &disabled,
				OK:      false,
				Status:  "disabled",
				Message: "该 ES 日志通道未配置可用地址",
			}, nil
		}
		ep, err := parseHTTPProbeEndpoint(rawURL, target, ch.Name)
		if err != nil {
			return probeEndpoint{}, nil, fmt.Errorf("gatex_net_probe 拒绝调用：ES 通道地址无效")
		}
		ep.tlsSkip = ch.TLSSkipVerify
		ep.caFile = strings.TrimSpace(ch.CAFile)
		return ep, nil, nil

	case ProbeTargetUpstreamAccount:
		if accountID <= 0 {
			return probeEndpoint{}, nil, errors.New("gatex_net_probe 拒绝调用：upstream_account 需要正整数 account_id")
		}
		if t.svc == nil || t.svc.deps.UpstreamAccount == nil {
			return probeEndpoint{}, probeUnavailable(target, "上游账号目标解析未配置"), nil
		}
		// The resolver callback may hit the database; bound it by the tool timeout.
		lookupCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		acct, err := t.svc.deps.UpstreamAccount(lookupCtx, accountID)
		if err != nil || strings.TrimSpace(acct.URL) == "" {
			return probeEndpoint{}, nil, fmt.Errorf("gatex_net_probe 拒绝调用：上游账号 %d 无效或不可探测", accountID)
		}
		ep, err := parseHTTPProbeEndpoint(acct.URL, target, "")
		if err != nil {
			return probeEndpoint{}, nil, fmt.Errorf("gatex_net_probe 拒绝调用：上游账号 %d 的服务地址无效", accountID)
		}
		ep.accountID = accountID
		ep.platform = strings.TrimSpace(acct.Platform)
		ep.accountType = strings.TrimSpace(acct.AccountType)
		return ep, nil, nil

	default:
		return probeEndpoint{}, nil, errors.New("gatex_net_probe 拒绝调用：未登记的目标（仅允许 postgres/redis/es_reqlog/es_logmirror/upstream_account，不接受任意 URL 或 IP）")
	}
}

func (t *netProbeTool) lookupESChannel(name string) (ESChannel, bool) {
	if t.svc == nil || t.svc.deps.ESChannels == nil || name == "" {
		return ESChannel{}, false
	}
	for _, ch := range t.svc.deps.ESChannels() {
		if ch.Name == name {
			return ch, true
		}
	}
	return ESChannel{}, false
}

func probeUnavailable(target, message string) *netProbeResult {
	return &netProbeResult{
		Target:  target,
		OK:      false,
		Status:  "unavailable",
		Message: message,
	}
}

// parseHTTPProbeEndpoint extracts only scheme/host/port/path from a registered
// endpoint; userinfo, query and fragment are stripped before anything is dialed
// or returned.
func parseHTTPProbeEndpoint(raw, target, channel string) (probeEndpoint, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return probeEndpoint{}, errors.New("invalid endpoint")
	}
	host := u.Hostname()
	if host == "" {
		return probeEndpoint{}, errors.New("invalid endpoint")
	}
	port := 0
	if p := u.Port(); p != "" {
		parsed, err := strconv.Atoi(p)
		if err != nil || parsed <= 0 || parsed > 65535 {
			return probeEndpoint{}, errors.New("invalid endpoint")
		}
		port = parsed
	} else if u.Scheme == "https" {
		port = 443
	} else {
		port = 80
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	ep := probeEndpoint{
		target:  target,
		channel: channel,
		host:    host,
		port:    port,
		scheme:  u.Scheme,
		path:    path,
		tls:     u.Scheme == "https",
	}
	return ep, nil
}

func runNetProbe(ctx context.Context, ep probeEndpoint, now time.Time) netProbeResult {
	res := netProbeResult{
		Target:      ep.target,
		Channel:     ep.channel,
		AccountID:   ep.accountID,
		Platform:    ep.platform,
		AccountType: ep.accountType,
		Host:        ep.host,
		Port:        ep.port,
		Scheme:      ep.scheme,
		Endpoint:    fmt.Sprintf("%s://%s", ep.scheme, net.JoinHostPort(ep.host, strconv.Itoa(ep.port))),
	}

	dnsStart := time.Now()
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(ctx, ep.host)
	res.DNS = &netProbeDNS{Host: ep.host, DurationMS: msSince(dnsStart)}
	if err != nil {
		res.DNS.IPs = []string{}
		res.Error = probeErrText(ctx, err, "DNS 解析失败")
		res.Status = "error"
		return res
	}
	ips := make([]string, 0, len(ipAddrs))
	for _, addr := range ipAddrs {
		if addr.IP != nil {
			ips = append(ips, addr.IP.String())
		}
	}
	if len(ips) == 0 {
		res.DNS.IPs = []string{}
		res.Error = "DNS 解析失败"
		res.Status = "error"
		return res
	}
	res.DNS.IPs = ips

	if ep.scheme == "http" || ep.scheme == "https" {
		runHTTPProbe(ctx, ep, ips, now, &res)
		return res
	}
	runTCPProbe(ctx, ep, ips, now, &res)
	return res
}

func runTCPProbe(ctx context.Context, ep probeEndpoint, ips []string, now time.Time, res *netProbeResult) {
	tcpStart := time.Now()
	conn, remoteIP, err := dialResolved(ctx, ips, ep.port)
	tcpDur := msSince(tcpStart)
	res.TCP = &netProbeTCP{Connected: err == nil, RemoteIP: remoteIP, DurationMS: tcpDur}
	if err != nil {
		res.Error = probeErrText(ctx, err, "TCP 连接失败")
		res.Status = "error"
		return
	}
	defer func() { _ = conn.Close() }()
	res.OK = true
	res.Status = "ok"

	if !ep.tls {
		return
	}
	tlsCfg, cfgErr := probeTLSConfig(ep.host, false, "")
	if cfgErr != nil {
		res.TLS = &netProbeTLS{Attempted: true, Error: "TLS 配置无效"}
		res.Error = "TLS 配置无效"
		return
	}
	tlsStart := time.Now()
	tlsConn := tls.Client(conn, tlsCfg)
	if deadline, ok := ctx.Deadline(); ok {
		_ = tlsConn.SetDeadline(deadline)
	}
	handshakeErr := tlsConn.HandshakeContext(ctx)
	tlsDur := msSince(tlsStart)
	if handshakeErr != nil {
		res.TLS = &netProbeTLS{Attempted: true, DurationMS: tlsDur, Error: probeErrText(ctx, handshakeErr, "TLS 握手失败")}
		res.OK = false
		res.Status = "error"
		res.Error = res.TLS.Error
		return
	}
	res.TLS = tlsInfo(tlsConn.ConnectionState(), tlsDur, now)
}

func runHTTPProbe(ctx context.Context, ep probeEndpoint, ips []string, now time.Time, res *netProbeResult) {
	times := &probeTraceTimes{}
	start := time.Now()
	trace := &httptrace.ClientTrace{
		ConnectStart:         func(network, addr string) { times.setConnectStart(time.Now()) },
		ConnectDone:          func(network, addr string, err error) { times.setConnectDone(time.Now(), err) },
		TLSHandshakeStart:    func() { times.setTLSStart(time.Now()) },
		TLSHandshakeDone:     func(state tls.ConnectionState, err error) { times.setTLSDone(state, err, time.Now()) },
		GotFirstResponseByte: func() { times.setFirstByte(time.Now()) },
	}

	tlsCfg, err := probeTLSConfig(ep.host, ep.tlsSkip, ep.caFile)
	if err != nil {
		res.Error = "TLS 配置无效"
		res.Status = "error"
		return
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			conn, _, dialErr := dialResolved(dialCtx, ips, ep.port)
			return conn, dialErr
		},
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: probeTimeout,
		DisableKeepAlives:   true,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   probeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	requestURL := fmt.Sprintf("%s://%s%s", ep.scheme, net.JoinHostPort(ep.host, strconv.Itoa(ep.port)), ep.path)
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, requestURL, nil)
	if err != nil {
		res.Error = "请求构建失败"
		res.Status = "error"
		return
	}
	// No credentials are ever sent: the probe only measures connectivity.
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "gatex-net-probe")

	resp, err := client.Do(req)
	totalMS := msSince(start)
	snap := times.snapshot()
	if err != nil {
		res.Error = probeErrText(ctx, err, "HTTP 请求失败")
		res.Status = "error"
		res.TCP = &netProbeTCP{Connected: snap.connectErr == nil && !snap.connectDone.IsZero(), DurationMS: msBetween(snap.connectStart, snap.connectDone)}
		if snap.tlsAttempted {
			res.TLS = &netProbeTLS{Attempted: true, DurationMS: msBetween(snap.tlsStart, snap.tlsEnd), Error: res.Error}
		}
		return
	}
	// Never read the response body: close it immediately after capturing metadata.
	_ = resp.Body.Close()

	res.TCP = &netProbeTCP{Connected: true, DurationMS: msBetween(snap.connectStart, snap.connectDone)}
	if resp.TLS != nil || snap.tlsAttempted {
		var state tls.ConnectionState
		if resp.TLS != nil {
			state = *resp.TLS
		} else {
			state = snap.state
		}
		res.TLS = tlsInfo(state, msBetween(snap.tlsStart, snap.tlsEnd), now)
	}
	ttfb := 0.0
	if !snap.firstByte.IsZero() {
		ttfb = msBetween(start, snap.firstByte)
	}
	res.HTTP = &netProbeHTTP{
		Status:   resp.StatusCode,
		TTFBMS:   ttfb,
		Headers:  safeProbeHeaders(resp.Header),
		Duration: totalMS,
	}
	res.OK = true
	res.Status = "ok"
}

type probeTraceTimes struct {
	mu           sync.Mutex
	connectStart time.Time
	connectDone  time.Time
	connectErr   error
	tlsStart     time.Time
	tlsEnd       time.Time
	firstByte    time.Time
	state        tls.ConnectionState
	tlsAttempted bool
}

type probeTraceSnapshot struct {
	connectStart time.Time
	connectDone  time.Time
	connectErr   error
	tlsStart     time.Time
	tlsEnd       time.Time
	firstByte    time.Time
	state        tls.ConnectionState
	tlsAttempted bool
}

func (p *probeTraceTimes) setConnectStart(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connectStart = at
}

func (p *probeTraceTimes) setConnectDone(at time.Time, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connectDone = at
	p.connectErr = err
}

func (p *probeTraceTimes) setTLSStart(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tlsStart = at
	p.tlsAttempted = true
}

func (p *probeTraceTimes) setTLSDone(state tls.ConnectionState, err error, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tlsEnd = at
	p.tlsAttempted = true
	if err == nil {
		p.state = state
	}
}

func (p *probeTraceTimes) setFirstByte(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.firstByte = at
}

func (p *probeTraceTimes) snapshot() probeTraceSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return probeTraceSnapshot{
		connectStart: p.connectStart,
		connectDone:  p.connectDone,
		connectErr:   p.connectErr,
		tlsStart:     p.tlsStart,
		tlsEnd:       p.tlsEnd,
		firstByte:    p.firstByte,
		state:        p.state,
		tlsAttempted: p.tlsAttempted,
	}
}

func dialResolved(ctx context.Context, ips []string, port int) (net.Conn, string, error) {
	dialer := &net.Dialer{Timeout: probeTimeout}
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err == nil {
			return conn, ip, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no resolved address")
	}
	return nil, "", lastErr
}

func probeTLSConfig(serverName string, skipVerify bool, caFile string) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         serverName,
		InsecureSkipVerify: skipVerify, //nolint:gosec // explicit registered target setting (ES channel)
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, errors.New("CA 证书不可读")
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("CA 证书无效")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func tlsInfo(state tls.ConnectionState, dur float64, now time.Time) *netProbeTLS {
	info := &netProbeTLS{
		Attempted:   true,
		Version:     tlsVersionName(state.Version),
		CipherSuite: tls.CipherSuiteName(state.CipherSuite),
		DurationMS:  dur,
	}
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		days := int(math.Floor(leaf.NotAfter.Sub(now).Hours() / 24))
		info.Certificate = &netProbeCertificate{
			Subject:       clampString(leaf.Subject.String(), probeMaxTLSBytes),
			Issuer:        clampString(leaf.Issuer.String(), probeMaxTLSBytes),
			NotBefore:     leaf.NotBefore.UTC().Format(time.RFC3339),
			NotAfter:      leaf.NotAfter.UTC().Format(time.RFC3339),
			DaysRemaining: &days,
		}
	}
	return info
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS10:
		return "TLS 1.0"
	default:
		return "unknown"
	}
}

// safeProbeHeaders allowlists non-credential response headers. Set-Cookie,
// Authorization, WWW-Authenticate and unknown vendor headers are never included.
var safeProbeHeadersSet = map[string]bool{
	"cache-control":             true,
	"connection":                true,
	"content-length":            true,
	"content-type":              true,
	"date":                      true,
	"server":                    true,
	"vary":                      true,
	"via":                       true,
	"x-request-id":              true,
	"strict-transport-security": true,
	"alt-svc":                   true,
}

func safeProbeHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for name, values := range h {
		lower := strings.ToLower(strings.TrimSpace(name))
		if !safeProbeHeadersSet[lower] || len(values) == 0 {
			continue
		}
		out[lower] = clampString(strings.Join(values, ", "), 256)
	}
	return out
}

func probeErrText(ctx context.Context, err error, fallback string) string {
	if err == nil {
		return fallback
	}
	var x509Err x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var tlsRecord tls.RecordHeaderError
	var netErr net.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), ctx.Err() != nil:
		return "请求超时"
	case errors.As(err, &x509Err), errors.As(err, &certInvalid), errors.As(err, &hostErr):
		return "TLS 证书校验失败"
	case errors.As(err, &tlsRecord):
		return "TLS 握手失败"
	case strings.Contains(err.Error(), "tls:"):
		return "TLS 握手失败"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "请求超时"
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return "TCP 连接失败"
	default:
		return fallback
	}
}

func msSince(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000
}

func msBetween(start, end time.Time) float64 {
	if end.Before(start) {
		return 0
	}
	return float64(end.Sub(start).Microseconds()) / 1000
}

func clampString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
