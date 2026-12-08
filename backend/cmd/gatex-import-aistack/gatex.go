package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// gatexClient calls GateX's /api/v1/gatex routes with a platform
// administrator's access token (Bearer).
type gatexClient struct {
	base  string // ".../api/v1/gatex"
	token string
	http  *http.Client
}

func newGateXClient(siteURL, token string) *gatexClient {
	return &gatexClient{base: strings.TrimRight(siteURL, "/") + "/api/v1/gatex", token: token,
		http: &http.Client{Timeout: 60 * time.Second}}
}

// apiError is a non-2xx answer.
type apiError struct {
	Status  int
	Reason  string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("HTTP %d %s: %s", e.Status, e.Reason, e.Message)
}

func isReason(err error, status int, reason string) bool {
	ae, ok := err.(*apiError)
	return ok && ae.Status == status && (reason == "" || ae.Reason == reason)
}

// do returns the HTTP status; 202 (projection pending) counts as success.
func (c *gatexClient) do(ctx context.Context, method, path string, body, out any, header map[string]string) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	var env struct {
		Message string          `json:"message"`
		Reason  string          `json:"reason"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return resp.StatusCode, &apiError{Status: resp.StatusCode, Reason: "NOT_JSON", Message: "the answer is not JSON"}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, &apiError{Status: resp.StatusCode, Reason: env.Reason, Message: env.Message}
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("gatex %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

type gxPolicy struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	RequestRules []Rule `json:"request_rules"`
	TokenRules   []Rule `json:"token_rules"`
	IsDefault    bool   `json:"is_default"`
}

type gxMember struct {
	ID           int64  `json:"id"`
	TeamID       int64  `json:"team_id"`
	Status       string `json:"status"`
	NativeUserID int64  `json:"native_user_id"`
	Person       struct {
		Email string `json:"email"`
	} `json:"person"`
}

type gxKey struct {
	ID       int64 `json:"id"`
	MemberID int64 `json:"member_id"`
}

func (c *gatexClient) policies(ctx context.Context) ([]gxPolicy, error) {
	var ps []gxPolicy
	_, err := c.do(ctx, http.MethodGet, "/admin/rate-policies", nil, &ps, nil)
	return ps, err
}

func (c *gatexClient) createPolicy(ctx context.Context, p policyPlan) (gxPolicy, error) {
	var out gxPolicy
	def := p.IsDefault
	_, err := c.do(ctx, http.MethodPost, "/admin/rate-policies", map[string]any{
		"name": p.Name, "description": p.Description, "request_rules": p.RequestRules, "token_rules": p.TokenRules,
		"is_default": &def}, &out, nil)
	return out, err
}

func (c *gatexClient) setDefault(ctx context.Context, p gxPolicy) error {
	t := true
	_, err := c.do(ctx, http.MethodPut, fmt.Sprintf("/admin/rate-policies/%d", p.ID), map[string]any{
		"name": p.Name, "request_rules": p.RequestRules, "token_rules": p.TokenRules, "is_default": &t}, nil, nil)
	return err
}

func (c *gatexClient) teamGroups(ctx context.Context, team int64) ([]int64, error) {
	var gs []struct {
		GroupID int64 `json:"group_id"`
	}
	if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/team/teams/%d/groups", team), nil, &gs, nil); err != nil {
		return nil, err
	}
	out := make([]int64, len(gs))
	for i, g := range gs {
		out[i] = g.GroupID
	}
	return out, nil
}

// members lists the team's own members (not the subtree), every status.
func (c *gatexClient) members(ctx context.Context, team int64) ([]gxMember, error) {
	var all []gxMember
	for page := 1; ; page++ {
		var pg struct {
			Items []gxMember `json:"items"`
			Total int        `json:"total"`
		}
		q := url.Values{"page": {fmt.Sprint(page)}, "page_size": {"100"}}
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/team/teams/%d/members?%s", team, q.Encode()), nil, &pg, nil); err != nil {
			return nil, err
		}
		all = append(all, pg.Items...)
		if len(pg.Items) == 0 || len(all) >= pg.Total {
			return all, nil
		}
	}
}

type createdMember struct {
	Member       gxMember `json:"member"`
	NewPerson    bool     `json:"new_person"`
	TempPassword string   `json:"temp_password"`
}

func (c *gatexClient) createMember(ctx context.Context, team int64, u userPlan) (createdMember, error) {
	var out createdMember
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/team/teams/%d/members", team), map[string]any{
		"email": u.Email, "display_name": u.DisplayName, "role": "team_member"}, &out, nil)
	return out, err
}

func (c *gatexClient) mint(ctx context.Context, member int64, amount float64, notes, idem string) error {
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/admin/members/%d/mint", member), map[string]any{
		"amount": amount, "notes": notes}, nil, map[string]string{"Idempotency-Key": idem})
	return err
}

// importKey returns the key and whether it was created now (201) or already
// held by the member (200).
func (c *gatexClient) importKey(ctx context.Context, member int64, name, value string, group int64, quota float64) (gxKey, bool, error) {
	var out gxKey
	st, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/admin/members/%d/keys", member), map[string]any{
		"name": name, "key": value, "group_id": group, "quota": quota}, &out, nil)
	return out, st == http.StatusCreated, err
}

func (c *gatexClient) bindKey(ctx context.Context, keyID, policyID int64) error {
	_, err := c.do(ctx, http.MethodPut, "/admin/rate-bindings", map[string]any{
		"target_type": "api_key", "target_id": keyID, "policy_id": policyID}, nil, nil)
	return err
}
