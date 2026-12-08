package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// aistackClient reads AIStack's admin API with an administrator's session
// (cookies set by /auth/login, renewed through /auth/refresh).
type aistackClient struct {
	base    string // ".../token/api/v1"
	http    *http.Client
	account string
	pass    string
}

func newAIStackClient(siteURL, account, password string) (*aistackClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &aistackClient{base: strings.TrimRight(siteURL, "/") + "/api/v1", account: account, pass: password,
		http: &http.Client{Jar: jar, Timeout: 60 * time.Second}}, nil
}

type aistackEnvelope struct {
	Code  int             `json:"code"`
	Msg   string          `json:"msg"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *aistackClient) raw(ctx context.Context, method, path string, body any) (int, *aistackEnvelope, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var env aistackEnvelope
	if err := json.Unmarshal(b, &env); err != nil {
		return resp.StatusCode, nil, fmt.Errorf("aistack %s %s: HTTP %d, not JSON", method, path, resp.StatusCode)
	}
	return resp.StatusCode, &env, nil
}

func (c *aistackClient) login(ctx context.Context) error {
	st, env, err := c.raw(ctx, http.MethodPost, "/auth/login", map[string]string{"account": c.account, "password": c.pass})
	if err != nil {
		return err
	}
	if st != http.StatusOK {
		msg := ""
		if env.Error != nil {
			msg = env.Error.Message
		}
		return fmt.Errorf("aistack login: HTTP %d %s %s", st, env.Msg, msg)
	}
	return nil
}

// do calls the API; on a 401 it renews the session once (refresh, else login).
func (c *aistackClient) do(ctx context.Context, method, path string, body, out any) error {
	st, env, err := c.raw(ctx, method, path, body)
	if err == nil && st == http.StatusUnauthorized {
		if rs, _, rerr := c.raw(ctx, http.MethodPost, "/auth/refresh", nil); rerr != nil || rs != http.StatusOK {
			if err := c.login(ctx); err != nil {
				return err
			}
		}
		st, env, err = c.raw(ctx, method, path, body)
	}
	if err != nil {
		return err
	}
	if st < 200 || st > 299 {
		return fmt.Errorf("aistack %s %s: HTTP %d %s", method, path, st, env.Msg)
	}
	if out != nil {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

type aistackPage[T any] struct {
	Items      []T `json:"items"`
	Total      int `json:"total"`
	TotalPages int `json:"total_pages"`
}

// listAll pages through a list route (page / page_size).
func listAll[T any](ctx context.Context, c *aistackClient, path string, extra url.Values) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		q := url.Values{}
		for k, v := range extra {
			q[k] = v
		}
		q.Set("page", fmt.Sprint(page))
		q.Set("page_size", "100")
		var pg aistackPage[T]
		if err := c.do(ctx, http.MethodGet, path+"?"+q.Encode(), nil, &pg); err != nil {
			return nil, err
		}
		all = append(all, pg.Items...)
		if len(pg.Items) == 0 || page >= pg.TotalPages || len(all) >= pg.Total {
			if len(all) != pg.Total {
				return nil, fmt.Errorf("aistack %s: read %d of %d rows", path, len(all), pg.Total)
			}
			return all, nil
		}
	}
}

func (c *aistackClient) fetch(ctx context.Context) (source, error) {
	var s source
	var err error
	if s.Users, err = listAll[srcUser](ctx, c, "/admin/users", nil); err != nil {
		return s, err
	}
	if s.Wallets, err = listAll[srcWallet](ctx, c, "/admin/billing/wallets", url.Values{"owner_type": {"personal"}}); err != nil {
		return s, err
	}
	if s.Policies, err = listAll[srcPolicy](ctx, c, "/admin/api-key-traffic-limit-policies", nil); err != nil {
		return s, err
	}
	if s.Keys, err = listAll[srcKey](ctx, c, "/admin/api-keys", nil); err != nil {
		return s, err
	}
	return s, nil
}

// reveal reads a key's value (AIStack records the reveal in its own audit log).
func (c *aistackClient) reveal(ctx context.Context, id string) (string, error) {
	var data any
	if err := c.do(ctx, http.MethodPost, "/admin/api-keys/"+url.PathEscape(id)+"/reveal", nil, &data); err != nil {
		return "", err
	}
	if v := findKeyValue(data); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("aistack reveal %s: no key value in the answer", id)
}

// findKeyValue returns the first string that looks like an API key ("sk-...")
// anywhere in a decoded JSON value.
func findKeyValue(v any) string {
	switch t := v.(type) {
	case string:
		if strings.HasPrefix(t, "sk-") && !strings.ContainsAny(t, "…*") {
			return t
		}
	case map[string]any:
		for _, k := range []string{"key", "secret", "apiKey", "api_key", "plaintext", "value"} {
			if s := findKeyValue(t[k]); s != "" {
				return s
			}
		}
		for _, x := range t {
			if s := findKeyValue(x); s != "" {
				return s
			}
		}
	case []any:
		for _, x := range t {
			if s := findKeyValue(x); s != "" {
				return s
			}
		}
	}
	return ""
}
