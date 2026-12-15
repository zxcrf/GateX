// Package aistack reads GPUStack deployments from AIStack, so a platform
// administrator can add one as a model provider (AIStack keeps GPUStack, GateX
// is the gateway). Every call carries the acting administrator's own sign-in
// (gatex.shared_session): AIStack checks it like any other, and its audit log
// names the person.
package aistack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// DefaultTimeout bounds one AIStack request.
const DefaultTimeout = 15 * time.Second

// connectionHeader selects the GPUStack connection on AIStack's model routes.
const connectionHeader = "X-GPUStack-Connection-ID"

// maxBody caps what is read from one AIStack answer.
const maxBody = 4 << 20

// Config is gatex.aistack.*. An empty BaseURL turns the integration off.
type Config struct {
	// BaseURL is AIStack's own address as GateX's server reaches it, without
	// /api/v1 (for example http://aistack:8080).
	BaseURL string
	Timeout time.Duration
}

// LoadConfig reads gatex.aistack.*.
func LoadConfig(v *viper.Viper) (Config, error) {
	c := Config{BaseURL: strings.TrimSpace(v.GetString("gatex.aistack.base_url")), Timeout: DefaultTimeout}
	if raw := strings.TrimSpace(v.GetString("gatex.aistack.timeout")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("gatex.aistack.timeout: %w", err)
		}
		c.Timeout = d
	}
	return c, nil
}

// Errors the API maps. The upstream's own text is never passed on.
var (
	// ErrRefused: AIStack refused the ticket or the caller (401 or 403).
	ErrRefused = errors.New("aistack: the request was refused")
	// ErrNotFound: no such connection or deployment (404).
	ErrNotFound = errors.New("aistack: not found")
	// ErrUnavailable: AIStack could not be reached, or answered with an error.
	ErrUnavailable = errors.New("aistack: unavailable")
	// ErrNotReady: the deployment is not ready, or has no route to call it by.
	ErrNotReady = errors.New("aistack: the deployment cannot be called")
)

// Client talks to one AIStack. A nil *Client means the integration is off.
type Client struct {
	base string
	http *http.Client
}

// New checks c and returns nil, nil when the integration is off.
func New(c Config) (*Client, error) {
	if c.BaseURL == "" {
		return nil, nil
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("gatex.aistack.base_url must be an http(s) URL")
	}
	if c.Timeout < time.Second || c.Timeout > 2*time.Minute {
		return nil, fmt.Errorf("gatex.aistack.timeout must be between 1s and 2m")
	}
	return &Client{base: strings.TrimRight(u.String(), "/"), http: &http.Client{Timeout: c.Timeout}}, nil
}

// Connection is a GPUStack connection registered in AIStack.
type Connection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// Deployment is a ready deployment that can be called through GPUStack's
// gateway; CallName is the model name to send.
type Deployment struct {
	ConnectionID  string `json:"connection_id"`
	ModelID       int64  `json:"model_id"`
	Name          string `json:"name"`
	CallName      string `json:"call_name"`
	Backend       string `json:"backend,omitempty"`
	Replicas      int64  `json:"replicas"`
	ReadyReplicas int64  `json:"ready_replicas"`
}

// DeploymentPage is one page of deployments. HasMore follows AIStack's
// unfiltered paging: a short page does not mean the last one.
type DeploymentPage struct {
	Items    []Deployment `json:"items"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int          `json:"total"`
	HasMore  bool         `json:"has_more"`
}

// Target is what a provider needs to call a deployment. It carries the key.
type Target struct {
	Name     string `json:"name"`
	CallName string `json:"call_name"`
	Backend  string `json:"backend"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"api_key"`
}

// Connections lists the GPUStack connections.
func (c *Client) Connections(ctx context.Context, token string) ([]Connection, error) {
	var out []Connection
	if err := c.do(ctx, http.MethodGet, "/api/v1/admin/settings/system/gpustack/connections", token, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeploymentQuery pages the ready deployments of one connection.
type DeploymentQuery struct {
	ConnectionID string
	Page         int
	PageSize     int
	Search       string
}

// Deployments lists the ready deployments of a connection.
func (c *Client) Deployments(ctx context.Context, token string, q DeploymentQuery) (*DeploymentPage, error) {
	v := url.Values{"view": {"builtin"}, "ready_only": {"true"}}
	if q.Page > 0 {
		v.Set("page", strconv.Itoa(q.Page))
	}
	if q.PageSize > 0 {
		v.Set("page_size", strconv.Itoa(q.PageSize))
	}
	if s := strings.TrimSpace(q.Search); s != "" {
		v.Set("search", s)
	}
	var out DeploymentPage
	if err := c.do(ctx, http.MethodGet, "/api/v1/gpustack/models?"+v.Encode(), token, q.ConnectionID, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		out.Items = []Deployment{}
	}
	return &out, nil
}

// Target reads the call target of a ready deployment.
func (c *Client) Target(ctx context.Context, token, connectionID string, modelID int64) (*Target, error) {
	var out Target
	path := "/api/v1/gpustack/models/" + strconv.FormatInt(modelID, 10) + "/call-target"
	if err := c.do(ctx, http.MethodPost, path, token, connectionID, &out); err != nil {
		return nil, err
	}
	if out.BaseURL == "" || out.APIKey == "" || out.CallName == "" {
		return nil, ErrNotReady
	}
	return &out, nil
}

// Capabilities reads which of AIStack's optional parts are on (capabilities.*
// of its public configuration, for example "benchpilot"). It needs no ticket.
func (c *Client) Capabilities(ctx context.Context) (map[string]bool, error) {
	var cfg struct {
		Capabilities map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"capabilities"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/config/public", "", "", &cfg); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for name, v := range cfg.Capabilities {
		if v.Enabled != nil {
			out[name] = *v.Enabled
		}
	}
	return out, nil
}

// envelope is AIStack's response wrapper.
type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Type string `json:"type"`
	} `json:"error"`
}

func (c *Client) do(ctx context.Context, method, path, token, connectionID string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return ErrUnavailable
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if connectionID != "" {
		req.Header.Set(connectionHeader, connectionID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return ErrUnavailable
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrRefused
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		// AIStack answers a deployment that is not ready (or has no route)
		// with a 4xx; anything else at this point is a request GateX built.
		return ErrNotReady
	case resp.StatusCode != http.StatusOK:
		return ErrUnavailable
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil || len(env.Data) == 0 {
		return ErrUnavailable
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return ErrUnavailable
	}
	return nil
}
