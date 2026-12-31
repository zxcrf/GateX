package opsagent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
)

// Elasticsearch log channel names. Only these two registered channels may be
// inspected: the gateway request-body log and the site log mirror.
const (
	ESChannelRequestLog = "request_log"
	ESChannelLogMirror  = "log_mirror"
)

const (
	esInspectTimeout        = 5 * time.Second
	esInspectDefaultHits    = 10
	esInspectMaxHits        = 20
	esInspectMaxQueryBytes  = 32 * 1024
	esInspectMaxResponse    = 8 << 20
	esInspectMaxOutputBytes = 32 * 1024
	esInspectTruncatedBytes = 2048
	esInspectMaxIndexLen    = 256
	esInspectMaxArgBytes    = 64 * 1024
)

// ESChannel is the effective connection and index configuration of one GateX
// Elasticsearch log channel, including credentials. It stays in process memory
// only: never write it to prompts, tool output, logs or subprocesses.
type ESChannel struct {
	Name          string
	Enabled       bool
	URLs          []string
	Username      string
	Password      string
	APIKey        string
	TLSSkipVerify bool
	CAFile        string
	ProxyURL      string
	// IndexPatterns are the ES wildcard patterns this channel owns (for
	// example gatex-body-log-*). Every inspection target must match one.
	IndexPatterns []string
	// TimeField is the document timestamp field used for count/search ranges.
	TimeField string
}

// esForcedExcludeFields are stripped from every search response, whatever the
// caller asks for: request/response bodies, headers and credential fields of
// both channels (reqlog snake_case and logmirror camelCase).
var esForcedExcludeFields = []string{
	"request_body", "response_body", "response_body_tail",
	"requestBody", "responseBody", "requestContext", "responseContext",
	"request_header", "response_header", "requestHeader", "responseHeader",
	"password", "api_key", "apiKey", "apiKeySearch", "authorization",
	"access_token", "refresh_token", "session_token", "token", "secret",
	"client_secret", "cookie", "credentials", "raw_credentials", "jwt",
}

// esForcedExcludeKeys is the case-folded form of esForcedExcludeFields for
// scrubbing parsed responses.
var esForcedExcludeKeys = func() map[string]bool {
	out := make(map[string]bool, len(esForcedExcludeFields))
	for _, f := range esForcedExcludeFields {
		out[strings.ToLower(f)] = true
	}
	return out
}()

// esForbiddenBodyKeys are ES query DSL features refused in search/count: they
// run server-side scripts or scan stored fields, which are out of scope for a
// bounded read-only diagnostic.
var esForbiddenBodyKeys = map[string]bool{
	"script":           true,
	"script_fields":    true,
	"script_score":     true,
	"scripted_metric":  true,
	"runtime_mappings": true,
	"knn":              true,
	"stored_fields":    true,
}

// esInspectTool exposes read-only diagnostics over the two registered
// Elasticsearch channels without any extra binary or dependency.
type esInspectTool struct {
	svc *Service
}

func (s *Service) newESInspectTool() agentkit.Tool {
	return &esInspectTool{svc: s}
}

func (t *esInspectTool) Name() string { return "gatex_es_inspect" }

func (t *esInspectTool) Description() string {
	return "只读查询 GateX 已登记的 Elasticsearch 日志通道（channel=request_log 请求体日志 / log_mirror 现场日志镜像）。action：cluster_health（集群健康）、indices（本通道索引状态）、count（受控计数对账，可带 from/to 时间窗）、search（受限搜索与聚合：默认 10 条、最多 20 条、5s 超时，强制剔除请求/响应正文、请求/响应头与凭据字段，结果脱敏并截断）。拒绝未登记通道与跨通道索引访问；通道未启用时返回未启用状态。"
}

func (t *esInspectTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"channel": {"type": "string", "enum": ["request_log", "log_mirror"], "description": "已登记的 ES 日志通道"},
			"action": {"type": "string", "enum": ["cluster_health", "indices", "count", "search"], "description": "只读动作"},
			"index": {"type": "string", "description": "可选：本通道索引名（必须匹配该通道索引模式；缺省按通道全部索引）"},
			"from": {"type": "string", "description": "可选：时间窗起始（RFC3339）"},
			"to": {"type": "string", "description": "可选：时间窗结束（RFC3339）"},
			"query": {"type": "object", "description": "search/count 的可选 ES query DSL（拒绝 script 等）"},
			"aggs": {"type": "object", "description": "search 的可选聚合定义"},
			"size": {"type": "integer", "description": "search 返回条数，默认 10，最大 20"}
		},
		"required": ["channel", "action"]
	}`)
}

func (t *esInspectTool) ReadOnly() bool       { return true }
func (t *esInspectTool) RequireConfirm() bool { return false }

type esInspectArgs struct {
	Channel string          `json:"channel"`
	Action  string          `json:"action"`
	Index   string          `json:"index"`
	From    string          `json:"from"`
	To      string          `json:"to"`
	Query   json.RawMessage `json:"query"`
	Aggs    json.RawMessage `json:"aggs"`
	Size    *int            `json:"size"`
}

func (t *esInspectTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	if len(rawArgs) > esInspectMaxArgBytes {
		return "", errors.New("gatex_es_inspect 拒绝调用：参数过长")
	}
	var in esInspectArgs
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", errors.New("gatex_es_inspect 参数无效：拒绝调用")
	}
	channelName := strings.TrimSpace(in.Channel)
	ch, ok := t.lookupChannel(channelName)
	if !ok {
		return "", fmt.Errorf("gatex_es_inspect 拒绝调用：未登记的 ES 通道 %q", channelName)
	}
	action := strings.TrimSpace(in.Action)
	if !ch.Enabled || len(ch.URLs) == 0 {
		return jsonString(map[string]any{
			"channel":        ch.Name,
			"enabled":        false,
			"status":         "disabled",
			"message":        "该 ES 日志通道未启用",
			"index_patterns": append([]string(nil), ch.IndexPatterns...),
		}), nil
	}
	if len(ch.IndexPatterns) == 0 {
		return "", errors.New("gatex_es_inspect 拒绝调用：通道未配置索引模式")
	}

	reqCtx, cancel := context.WithTimeout(ctx, esInspectTimeout)
	defer cancel()

	var (
		target      string
		method      = http.MethodGet
		path        string
		body        []byte
		contentType = "application/json"
	)
	switch action {
	case "cluster_health":
		path = "/_cluster/health"
	case "indices":
		idx, err := resolveESIndex(ch, in.Index)
		if err != nil {
			return "", err
		}
		target = idx
		path = "/_cat/indices/" + idx + "?format=json&s=index"
	case "count":
		idx, err := resolveESIndex(ch, in.Index)
		if err != nil {
			return "", err
		}
		target = idx
		query, err := buildESQuery(ch, in.Query, in.From, in.To)
		if err != nil {
			return "", err
		}
		body, err = json.Marshal(map[string]any{"query": query})
		if err != nil {
			return "", errors.New("gatex_es_inspect 参数无效：拒绝调用")
		}
		method = http.MethodPost
		path = "/" + idx + "/_count"
	case "search":
		idx, err := resolveESIndex(ch, in.Index)
		if err != nil {
			return "", err
		}
		target = idx
		size := esInspectDefaultHits
		if in.Size != nil {
			size = *in.Size
		}
		if size <= 0 {
			size = esInspectDefaultHits
		}
		if size > esInspectMaxHits {
			size = esInspectMaxHits
		}
		query, err := buildESQuery(ch, in.Query, in.From, in.To)
		if err != nil {
			return "", err
		}
		aggs, err := validateESQueryJSON("aggs", in.Aggs)
		if err != nil {
			return "", err
		}
		searchBody := map[string]any{
			"size":    size,
			"timeout": "5s",
			"query":   query,
			"_source": map[string]any{"excludes": append([]string(nil), esForcedExcludeFields...)},
		}
		if aggs != nil {
			searchBody["aggs"] = aggs
		}
		body, err = json.Marshal(searchBody)
		if err != nil {
			return "", errors.New("gatex_es_inspect 参数无效：拒绝调用")
		}
		method = http.MethodPost
		path = "/" + idx + "/_search"
	default:
		return "", fmt.Errorf("gatex_es_inspect 拒绝调用：不支持的动作 %q", action)
	}

	status, respBody, err := t.query(reqCtx, ch, method, path, body, contentType)
	if err != nil {
		return "", err
	}
	return formatESResult(ch.Name, action, target, status, respBody), nil
}

func (t *esInspectTool) lookupChannel(name string) (ESChannel, bool) {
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

// resolveESIndex validates an optional index target against the channel's own
// patterns. An empty target is the channel's full pattern list.
func resolveESIndex(ch ESChannel, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return strings.Join(ch.IndexPatterns, ","), nil
	}
	if err := validateESIndexTarget(raw, ch.IndexPatterns); err != nil {
		return "", err
	}
	return raw, nil
}

func validateESIndexTarget(raw string, patterns []string) error {
	if raw == "" || len(raw) > esInspectMaxIndexLen {
		return errors.New("gatex_es_inspect 拒绝调用：索引名非法")
	}
	if raw == "." || raw == ".." || strings.Contains(raw, "..") {
		return errors.New("gatex_es_inspect 拒绝调用：索引名非法")
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		okChar := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-' || ch == '*'
		if !okChar {
			return errors.New("gatex_es_inspect 拒绝调用：索引名含非法字符")
		}
		if i == 0 && (ch == '_' || ch == '-' || ch == '.') {
			return errors.New("gatex_es_inspect 拒绝调用：索引名非法")
		}
	}
	// A wildcard is only accepted when it is exactly one of the channel's
	// registered patterns; anything else could reach another channel's indices.
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if strings.Contains(raw, "*") {
			if raw == pattern {
				return nil
			}
			continue
		}
		if strings.HasSuffix(pattern, "*") && strings.HasPrefix(raw, strings.TrimSuffix(pattern, "*")) {
			return nil
		}
		if raw == pattern {
			return nil
		}
	}
	return errors.New("gatex_es_inspect 拒绝调用：索引不属于本通道索引模式（跨通道访问被拒绝）")
}

// buildESQuery combines an optional caller query with the optional [from,to]
// time range on the channel's timestamp field.
func buildESQuery(ch ESChannel, rawQuery json.RawMessage, from, to string) (any, error) {
	query, err := validateESQueryJSON("query", rawQuery)
	if err != nil {
		return nil, err
	}
	filters := make([]any, 0, 2)
	if query != nil {
		filters = append(filters, query)
	}
	rangeFilter, err := buildRangeFilter(ch, from, to)
	if err != nil {
		return nil, err
	}
	if rangeFilter != nil {
		filters = append(filters, rangeFilter)
	}
	switch len(filters) {
	case 0:
		return map[string]any{"match_all": map[string]any{}}, nil
	case 1:
		return filters[0], nil
	default:
		return map[string]any{"bool": map[string]any{"filter": filters}}, nil
	}
}

func buildRangeFilter(ch ESChannel, from, to string) (any, error) {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if from == "" && to == "" {
		return nil, nil
	}
	bounds := map[string]any{}
	if from != "" {
		if _, err := time.Parse(time.RFC3339Nano, from); err != nil {
			return nil, errors.New("gatex_es_inspect 拒绝调用：from 必须为 RFC3339 时间")
		}
		bounds["gte"] = from
	}
	if to != "" {
		if _, err := time.Parse(time.RFC3339Nano, to); err != nil {
			return nil, errors.New("gatex_es_inspect 拒绝调用：to 必须为 RFC3339 时间")
		}
		bounds["lte"] = to
	}
	field := strings.TrimSpace(ch.TimeField)
	if field == "" {
		field = "@timestamp"
	}
	return map[string]any{"range": map[string]any{field: bounds}}, nil
}

func validateESQueryJSON(name string, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if len(trimmed) > esInspectMaxQueryBytes {
		return nil, fmt.Errorf("gatex_es_inspect 拒绝调用：%s 过大", name)
	}
	var value any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("gatex_es_inspect 拒绝调用：%s 不是合法 JSON", name)
	}
	if _, ok := value.(map[string]any); !ok {
		return nil, fmt.Errorf("gatex_es_inspect 拒绝调用：%s 必须为 JSON 对象", name)
	}
	if err := rejectForbiddenESKeys(value, 0); err != nil {
		return nil, err
	}
	return trimmed, nil
}

func rejectForbiddenESKeys(value any, depth int) error {
	if depth > 12 {
		return errors.New("gatex_es_inspect 拒绝调用：查询嵌套过深")
	}
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if esForbiddenBodyKeys[strings.ToLower(strings.TrimSpace(key))] {
				return fmt.Errorf("gatex_es_inspect 拒绝调用：不允许使用 %s", key)
			}
			if err := rejectForbiddenESKeys(child, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := rejectForbiddenESKeys(child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *esInspectTool) query(ctx context.Context, ch ESChannel, method, path string, body []byte, contentType string) (int, []byte, error) {
	client, err := newESInspectClient(ch)
	if err != nil {
		return 0, nil, err
	}
	defer client.CloseIdleConnections()
	var lastErr error
	for i, base := range ch.URLs {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" {
			continue
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
		if err != nil {
			lastErr = errors.New("构建 ES 请求失败")
			continue
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Accept", "application/json")
		applyESAuth(req, ch)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = esTransportError(err)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, esInspectMaxResponse+1))
		_ = resp.Body.Close()
		if len(respBody) > esInspectMaxResponse {
			respBody = respBody[:esInspectMaxResponse]
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && i+1 < len(ch.URLs) {
			lastErr = fmt.Errorf("ES 返回 HTTP %d", resp.StatusCode)
			continue
		}
		return resp.StatusCode, respBody, nil
	}
	if lastErr == nil {
		lastErr = errors.New("ES 通道未配置可用地址")
	}
	return 0, nil, fmt.Errorf("gatex_es_inspect 查询失败：%s", lastErr.Error())
}

func newESInspectClient(ch ESChannel) (*http.Client, error) {
	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: ch.TLSSkipVerify, //nolint:gosec // explicit deployment setting of the channel
	}
	if strings.TrimSpace(ch.CAFile) != "" {
		pem, err := os.ReadFile(ch.CAFile)
		if err != nil {
			return nil, errors.New("gatex_es_inspect 查询失败：CA 证书不可读")
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("gatex_es_inspect 查询失败：CA 证书无效")
		}
		tlsConfig.RootCAs = pool
	}
	var proxy func(*http.Request) (*url.URL, error)
	if strings.TrimSpace(ch.ProxyURL) != "" {
		u, err := url.Parse(strings.TrimSpace(ch.ProxyURL))
		if err != nil || u.Host == "" {
			return nil, errors.New("gatex_es_inspect 查询失败：代理地址无效")
		}
		proxy = http.ProxyURL(u)
	}
	transport := &http.Transport{
		Proxy:               proxy,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     tlsConfig,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   esInspectTimeout,
		// Credentials must never follow a redirect to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func applyESAuth(req *http.Request, ch ESChannel) {
	switch {
	case strings.TrimSpace(ch.APIKey) != "":
		req.Header.Set("Authorization", "ApiKey "+strings.TrimSpace(ch.APIKey))
	case strings.TrimSpace(ch.Username) != "" || ch.Password != "":
		req.SetBasicAuth(ch.Username, ch.Password)
	}
}

func esTransportError(err error) error {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return errors.New("ES 请求超时")
	case errors.Is(err, context.Canceled):
		return errors.New("ES 请求已取消")
	default:
		return errors.New("ES 不可达")
	}
}

func formatESResult(channel, action, target string, status int, raw []byte) string {
	var result any
	if err := json.Unmarshal(raw, &result); err == nil {
		scrubSensitiveFields(result, 0)
	} else {
		result = string(raw)
	}
	payload := map[string]any{
		"channel":   channel,
		"action":    action,
		"enabled":   true,
		"status":    status,
		"truncated": false,
		"result":    result,
	}
	if target != "" {
		payload["index"] = target
	}
	out := jsonString(payload)
	out = agentkit.DefaultRedactor().Redact(out)
	if len(out) > esInspectMaxOutputBytes {
		payload["truncated"] = true
		payload["result"] = out[:esInspectTruncatedBytes]
		out = agentkit.DefaultRedactor().Redact(jsonString(payload))
	}
	return out
}

// scrubSensitiveFields removes forbidden fields from a parsed ES response as
// defense in depth: the request already asks ES to exclude them.
func scrubSensitiveFields(value any, depth int) {
	if depth > 16 {
		return
	}
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if esForcedExcludeKeys[strings.ToLower(strings.TrimSpace(key))] {
				delete(v, key)
				continue
			}
			scrubSensitiveFields(child, depth+1)
		}
	case []any:
		for _, child := range v {
			scrubSensitiveFields(child, depth+1)
		}
	}
}

func jsonString(payload any) string {
	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"error":"encode failed"}`
	}
	return string(raw)
}

// sanitizeESEndpoint strips any userinfo, query or fragment before an endpoint
// may appear in a prompt.
func sanitizeESEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "(invalid)"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
