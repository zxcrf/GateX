package opsagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
)

const (
	apiReadTimeout      = 10 * time.Second
	apiReadMaxBodyBytes = 48 * 1024
	apiReadMaxPathLen   = 2048
)

// adminJWTCtxKey carries the already validated platform-admin Bearer JWT from the
// chat handlers to gatex_api_read. It lives only in process memory and is never
// written to prompts, logs, audit arguments or subprocess environments.
type adminJWTCtxKey struct{}

func withAdminJWT(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, adminJWTCtxKey{}, token)
}

func adminJWTFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	token, ok := ctx.Value(adminJWTCtxKey{}).(string)
	if !ok || strings.TrimSpace(token) == "" {
		return "", false
	}
	return token, true
}

// apiReadTool exposes whitelisted, read-only GateX admin HTTP APIs to the model
// through the in-process router, reusing the administrator's own JWT.
type apiReadTool struct {
	svc *Service
}

func (s *Service) newAPIReadTool() agentkit.Tool {
	return &apiReadTool{svc: s}
}

func (t *apiReadTool) Name() string { return "gatex_api_read" }

func (t *apiReadTool) Description() string {
	return "在进程内调用 GateX 只读管理 API（仅 GET）。白名单前缀：/health、/ready、/api/v1/gatex/admin/*、/api/v1/admin/ops/*。请求超时 10s，响应截断 48 KiB 并自动脱敏；路径穿越、编码绕过及高敏端点一律拒绝。"
}

func (t *apiReadTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "以 / 开头的只读 API 路径，可带查询串"},
			"method": {"type": "string", "enum": ["GET"], "description": "仅允许 GET（可省略）"}
		},
		"required": ["path"]
	}`)
}

func (t *apiReadTool) ReadOnly() bool       { return true }
func (t *apiReadTool) RequireConfirm() bool { return false }

func (t *apiReadTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var in struct {
		Path   string `json:"path"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", fmt.Errorf("gatex_api_read 参数无效：拒绝调用")
	}
	method := strings.TrimSpace(in.Method)
	if method != "" && method != http.MethodGet {
		return "", fmt.Errorf("gatex_api_read 仅允许 GET，拒绝方法 %q", method)
	}
	target, err := validateAPIReadPath(in.Path)
	if err != nil {
		return "", err
	}
	token, ok := adminJWTFromContext(ctx)
	if !ok {
		return "", errors.New("gatex_api_read 拒绝调用：缺少已校验的平台管理员凭据")
	}
	if t.svc == nil {
		return "", errors.New("gatex_api_read 拒绝调用：服务未初始化")
	}
	router := t.svc.gatewayHandler()
	if router == nil {
		return "", errors.New("gatex_api_read 拒绝调用：进程内路由尚未就绪")
	}

	reqCtx, cancel := context.WithTimeout(ctx, apiReadTimeout)
	defer cancel()
	u, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("gatex_api_read 拒绝调用：路径解析失败")
	}
	req := &http.Request{
		Method:     http.MethodGet,
		URL:        u,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     make(http.Header),
		Body:       http.NoBody,
		Host:       "gatex-inproc",
		RequestURI: u.RequestURI(),
	}
	req = req.WithContext(reqCtx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	rec := newCappedResponseWriter(apiReadMaxBodyBytes)
	router.ServeHTTP(rec, req)
	_ = req.Body.Close()

	body, truncated := rec.result()
	redacted := agentkit.DefaultRedactor().Redact(body)
	payload := map[string]any{
		"status":    rec.statusCode(),
		"path":      u.Path,
		"truncated": truncated,
		"body":      redacted,
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("gatex_api_read 响应编码失败")
	}
	return agentkit.DefaultRedactor().Redact(string(out)), nil
}

// parseRelativeAPIPath applies the shared fail-closed path checks used by both
// the read and action in-process API tools before any whitelist decision.
func parseRelativeAPIPath(raw, tool string) (*url.URL, error) {
	fail := func(reason string) (*url.URL, error) {
		return nil, fmt.Errorf("%s 拒绝调用：%s", tool, reason)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fail("path 不能为空")
	}
	if len(raw) > apiReadMaxPathLen {
		return fail("path 过长")
	}
	if strings.ContainsAny(raw, "\r\n\t\x00") {
		return fail("path 含控制字符")
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || u == nil {
		return fail("path 非法")
	}
	if u.Scheme != "" || u.Host != "" || u.User != nil {
		return fail("仅允许站内相对路径")
	}
	rawPath := u.EscapedPath()
	if rawPath == "" || !strings.HasPrefix(rawPath, "/") {
		return fail("path 必须以 / 开头")
	}
	// Fail closed on any encoding in the path: legitimate admin routes need none
	// and percent-encoding is a common traversal/filter bypass vector.
	if strings.Contains(rawPath, "%") || strings.Contains(u.Path, "%") {
		return fail("不允许编码路径")
	}
	if strings.ContainsAny(rawPath, "\\") || strings.ContainsAny(u.Path, "\\") {
		return fail("不允许反斜杠路径")
	}
	if strings.Contains(rawPath, "..") || strings.Contains(u.Path, "..") || strings.Contains(rawPath, "//") || strings.Contains(u.Path, "//") {
		return fail("路径穿越被拒绝")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return fail("路径穿越被拒绝")
		}
	}
	return u, nil
}

// validateAPIReadPath enforces the fail-closed read whitelist before dispatch.
func validateAPIReadPath(raw string) (string, error) {
	u, err := parseRelativeAPIPath(raw, "gatex_api_read")
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(u.Path)
	for _, blocked := range []string{"export", "credential", "secret", "password"} {
		if strings.Contains(lower, blocked) {
			return "", fmt.Errorf("gatex_api_read 拒绝调用：高敏端点 %s 被拒绝", blocked)
		}
	}
	if !apiReadPathWhitelisted(u.Path) {
		return "", errors.New("gatex_api_read 拒绝调用：路径不在只读白名单内")
	}
	return u.String(), nil
}

func apiReadPathWhitelisted(path string) bool {
	switch path {
	case "/health", "/ready":
		return true
	}
	return strings.HasPrefix(path, "/api/v1/gatex/admin/") || strings.HasPrefix(path, "/api/v1/admin/ops/")
}

// cappedResponseWriter drains handler output while retaining only limit bytes.
type cappedResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
	limit       int
	truncated   bool
}

func newCappedResponseWriter(limit int) *cappedResponseWriter {
	return &cappedResponseWriter{header: make(http.Header), limit: limit}
}

func (w *cappedResponseWriter) Header() http.Header { return w.header }

func (w *cappedResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
}

func (w *cappedResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.limit <= 0 {
		if len(p) > 0 {
			w.truncated = true
		}
		return len(p), nil
	}
	if rem := w.limit - w.body.Len(); rem > 0 {
		if len(p) <= rem {
			_, _ = w.body.Write(p)
		} else {
			_, _ = w.body.Write(p[:rem])
			w.truncated = true
		}
	} else if len(p) > 0 {
		w.truncated = true
	}
	return len(p), nil
}

// Flush satisfies http.Flusher for handlers that flush streaming responses.
func (w *cappedResponseWriter) Flush() {}

func (w *cappedResponseWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *cappedResponseWriter) result() (string, bool) {
	return w.body.String(), w.truncated
}
