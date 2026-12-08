package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// GateX private-protocol passthrough: fixed upstream paths listed in
// gatex.fixed_passthrough (routes in server/routes/gatex_custom_passthrough.go, handler in
// handler/gatex_custom_passthrough.go). Upstream hooks: the capability check in
// account.go, the RecordOnly cost in openai_gateway_usage.go.

// OpenAIEndpointCapabilityPassthrough marks a private-protocol small model
// account: it serves only the passthrough entry (requests forwarded unchanged,
// recorded at zero cost) and must be configured explicitly in
// credentials["openai_capabilities"], like seedance. An account configured with
// it alone has neither chat_completions nor embeddings, so no standard entry
// selects it.
const OpenAIEndpointCapabilityPassthrough OpenAIEndpointCapability = "passthrough"

// CompositeRouteEndpointPassthrough is the endpoint a passthrough call resolves
// composite routes with: it matches the catalog's "any" routes.
const CompositeRouteEndpointPassthrough = "passthrough"

// IsCustomPassthroughAccount reports whether the account may serve the
// passthrough entry: an OpenAI API-key account with a base_url and the
// passthrough capability explicitly configured.
func (a *Account) IsCustomPassthroughAccount() bool {
	if a == nil {
		return false
	}
	configured, _ := a.openAIEndpointCapabilitySet()
	return configured[string(OpenAIEndpointCapabilityPassthrough)] && a.Platform == PlatformOpenAI &&
		a.Type == AccountTypeAPIKey && strings.TrimSpace(a.GetCredential("base_url")) != ""
}

// customPassthroughDroppedRequestHeaders are the client headers never sent to
// a passthrough upstream: the platform credentials the caller authenticated
// with, the headers net/http manages itself, and hop-by-hop headers.
// Accept-Encoding is dropped so the transport negotiates (and decodes)
// compression itself; the body handed back is always identity-encoded.
var customPassthroughDroppedRequestHeaders = map[string]struct{}{
	"authorization":       {},
	"x-api-key":           {},
	"x-goog-api-key":      {},
	"api-key":             {},
	"host":                {},
	"content-length":      {},
	"accept-encoding":     {},
	"connection":          {},
	"keep-alive":          {},
	"proxy-authorization": {},
	"proxy-connection":    {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

// ErrCustomPassthroughPath is returned for a subpath that cannot be appended
// to an upstream base URL.
var ErrCustomPassthroughPath = errors.New("invalid passthrough path")

// BuildCustomPassthroughURL appends the caller's subpath and query to the
// account base URL. With a base URL that is the full service address the
// caller sends no subpath; with a host-only base URL the caller sends the
// upstream path. Base query parameters are kept ahead of the caller's.
func BuildCustomPassthroughURL(base, subpath, rawQuery string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid base_url")
	}
	subpath = strings.TrimSpace(subpath)
	if subpath != "" && subpath != "/" {
		for _, part := range strings.Split(strings.Trim(subpath, "/"), "/") {
			if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\?#") {
				return "", ErrCustomPassthroughPath
			}
		}
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + strings.TrimLeft(subpath, "/")
		parsed.RawPath = ""
	}
	if rawQuery = strings.TrimSpace(rawQuery); rawQuery != "" {
		if parsed.RawQuery != "" {
			parsed.RawQuery += "&" + rawQuery
		} else {
			parsed.RawQuery = rawQuery
		}
	}
	parsed.Fragment = ""
	return parsed.String(), nil
}

// ForwardCustomPassthrough sends the caller's request to the account's
// upstream unchanged (method, body, query, headers other than the platform
// credentials) and writes the upstream answer back unchanged, whatever its
// status. Only a transport failure returns an UpstreamFailoverError (the
// request never reached the upstream, so another account may take it); an
// upstream answer, error statuses included, is the caller's.
func (s *OpenAIGatewayService) ForwardCustomPassthrough(ctx context.Context, c *gin.Context, account *Account, model, subpath string, body []byte) (*OpenAIForwardResult, error) {
	if s == nil || c == nil || c.Request == nil || account == nil {
		return nil, fmt.Errorf("passthrough service, request and account are required")
	}
	if !account.IsCustomPassthroughAccount() {
		return nil, fmt.Errorf("account %d is not a passthrough account", account.ID)
	}
	base, err := s.validateUpstreamBaseURL(account.GetOpenAIBaseURL())
	if err != nil {
		return nil, err
	}
	targetURL, err := BuildCustomPassthroughURL(base, subpath, c.Request.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	if parsed, perr := url.Parse(targetURL); perr == nil {
		upstreamPath := parsed.Path
		if upstreamPath == "" {
			upstreamPath = "/"
		}
		SetActualOpenAIUpstreamEndpoint(c, upstreamPath)
	}

	upstreamCtx, release := detachUpstreamContext(ctx)
	defer release()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(upstreamCtx, c.Request.Method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	for name, values := range c.Request.Header {
		if _, dropped := customPassthroughDroppedRequestHeaders[strings.ToLower(name)]; dropped {
			continue
		}
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	if key := strings.TrimSpace(account.GetOpenAIApiKey()); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	account.ApplyHeaderOverrides(req.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	started := time.Now()
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(started).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, true)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}
	writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Data(resp.StatusCode, contentType, data)

	return &OpenAIForwardResult{
		Model:         model,
		BillingModel:  model,
		UpstreamModel: model,
		Duration:      time.Since(started),
	}, nil
}
