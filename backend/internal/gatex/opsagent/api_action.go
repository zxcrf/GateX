package opsagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/SummerTea/agentkit"
)

const apiActionMaxRequestBytes = 64 * 1024

// apiActionWhitelist is the exact, closed set of reversible incident-control
// writes the ops agent may propose. Every other write path is refused.
var apiActionWhitelist = []struct {
	method string
	path   *regexp.Regexp
}{
	{http.MethodPost, regexp.MustCompile(`^/api/v1/gatex/admin/pending/drain$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/gatex/admin/reconcile$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/gatex/admin/log-mirror/test$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/admin/ops/alert-events/([1-9][0-9]*)/status$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/admin/ops/request-errors/([1-9][0-9]*)/resolve$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/admin/ops/upstream-errors/([1-9][0-9]*)/resolve$`)},
}

// ValidateAPIAction reports whether method+path is one of the six exact
// controlled actions. Resource IDs must be positive integers. It is exported
// for the workspace drift guard.
func ValidateAPIAction(method, path string) error {
	_, err := validateAPIAction(method, path)
	return err
}

func validateAPIAction(method, path string) (*url.URL, error) {
	method = strings.TrimSpace(method)
	if method == "" {
		return nil, errors.New("gatex_api_action 拒绝调用：method 不能为空")
	}
	u, err := parseRelativeAPIPath(path, "gatex_api_action")
	if err != nil {
		return nil, err
	}
	if u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("gatex_api_action 拒绝调用：不接受查询串")
	}
	for _, spec := range apiActionWhitelist {
		if spec.method != method {
			continue
		}
		m := spec.path.FindStringSubmatch(u.Path)
		if m == nil {
			continue
		}
		if len(m) > 1 {
			id, parseErr := strconv.ParseInt(m[1], 10, 64)
			if parseErr != nil || id <= 0 {
				return nil, errors.New("gatex_api_action 拒绝调用：资源标识必须为正整数")
			}
		}
		return u, nil
	}
	return nil, fmt.Errorf("gatex_api_action 拒绝调用：%s %s 不在受控动作白名单内", method, u.Path)
}

// apiActionTool exposes the six whitelisted reversible incident-control writes
// through the in-process router, reusing the administrator's own JWT. It is
// never read-only, always requires human approval, and deliberately does not
// implement ExemptAutoApproval so the auto risk judge cannot skip review.
type apiActionTool struct {
	svc *Service
}

func (s *Service) newAPIActionTool() agentkit.Tool {
	return &apiActionTool{svc: s}
}

func (t *apiActionTool) Name() string { return "gatex_api_action" }

func (t *apiActionTool) Description() string {
	return "在进程内调用 GateX 受控止血/核销管理 API（写操作，强制人工审批）。仅精确放行 6 条动作：POST /api/v1/gatex/admin/pending/drain、POST /api/v1/gatex/admin/reconcile、POST /api/v1/gatex/admin/log-mirror/test、PUT /api/v1/admin/ops/alert-events/{id}/status、PUT /api/v1/admin/ops/request-errors/{id}/resolve、PUT /api/v1/admin/ops/upstream-errors/{id}/resolve（{id} 必须为正整数）。其余写路径、错误方法、非法资源标识一律拒绝；响应截断 48 KiB 并自动脱敏。"
}

func (t *apiActionTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"method": {"type": "string", "enum": ["POST", "PUT"], "description": "必须与该动作白名单的方法完全一致"},
			"path": {"type": "string", "description": "以 / 开头的精确动作路径，不接受查询串"},
			"body": {"type": "object", "description": "可选 JSON 请求体"}
		},
		"required": ["method", "path"]
	}`)
}

func (t *apiActionTool) ReadOnly() bool       { return false }
func (t *apiActionTool) RequireConfirm() bool { return true }

func (t *apiActionTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var in struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", errors.New("gatex_api_action 参数无效：拒绝调用")
	}
	u, err := validateAPIAction(in.Method, in.Path)
	if err != nil {
		return "", err
	}
	payload, err := parseAPIActionBody(in.Body)
	if err != nil {
		return "", err
	}
	token, ok := adminJWTFromContext(ctx)
	if !ok {
		return "", errors.New("gatex_api_action 拒绝调用：缺少已校验的平台管理员凭据")
	}
	if t.svc == nil {
		return "", errors.New("gatex_api_action 拒绝调用：服务未初始化")
	}
	router := t.svc.gatewayHandler()
	if router == nil {
		return "", errors.New("gatex_api_action 拒绝调用：进程内路由尚未就绪")
	}

	reqCtx, cancel := context.WithTimeout(ctx, apiReadTimeout)
	defer cancel()
	req := &http.Request{
		Method:     strings.TrimSpace(in.Method),
		URL:        u,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     make(http.Header),
		Body:       http.NoBody,
		Host:       "gatex-inproc",
		RequestURI: u.RequestURI(),
	}
	if payload != nil {
		req.Body = io.NopCloser(bytes.NewReader(payload))
		req.ContentLength = int64(len(payload))
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(reqCtx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	rec := newCappedResponseWriter(apiReadMaxBodyBytes)
	router.ServeHTTP(rec, req)
	_ = req.Body.Close()

	body, truncated := rec.result()
	redacted := agentkit.DefaultRedactor().Redact(body)
	out, err := json.Marshal(map[string]any{
		"status":    rec.statusCode(),
		"method":    req.Method,
		"path":      u.Path,
		"truncated": truncated,
		"body":      redacted,
	})
	if err != nil {
		return "", errors.New("gatex_api_action 响应编码失败")
	}
	return agentkit.DefaultRedactor().Redact(string(out)), nil
}

// parseAPIActionBody accepts only an omitted/null or JSON-object body so the
// tool stays fail-closed even before the target handler validates fields.
func parseAPIActionBody(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if len(trimmed) > apiActionMaxRequestBytes {
		return nil, errors.New("gatex_api_action 拒绝调用：请求体过大")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, errors.New("gatex_api_action 拒绝调用：body 必须是 JSON 对象")
	}
	return trimmed, nil
}
