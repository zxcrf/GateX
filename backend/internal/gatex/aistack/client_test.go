package aistack

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func stub(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL + "/", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNew(t *testing.T) {
	if c, err := New(Config{}); c != nil || err != nil {
		t.Fatalf("empty base_url must be off, got %v %v", c, err)
	}
	for _, bad := range []Config{
		{BaseURL: "ftp://x", Timeout: DefaultTimeout},
		{BaseURL: "http://", Timeout: DefaultTimeout},
		{BaseURL: "http://x", Timeout: 0},
		{BaseURL: "http://x", Timeout: time.Hour},
	} {
		if _, err := New(bad); err == nil {
			t.Fatalf("%+v must be refused", bad)
		}
	}
}

func TestDeploymentsSendsTicketConnectionAndQuery(t *testing.T) {
	c := stub(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/gpustack/models" || r.Header.Get("Authorization") != "Bearer tk" ||
			r.Header.Get(connectionHeader) != "conn-1" || q.Get("view") != "builtin" || q.Get("ready_only") != "true" ||
			q.Get("page") != "2" || q.Get("page_size") != "20" || q.Get("search") != "qwen" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok","data":{"items":[{"connection_id":"conn-1","model_id":7,"name":"qwen","call_name":"qwen-route","replicas":1,"ready_replicas":1}],"page":2,"page_size":20,"total":21,"has_more":false}}`))
	})
	page, err := c.Deployments(context.Background(), "tk", DeploymentQuery{ConnectionID: "conn-1", Page: 2, PageSize: 20, Search: " qwen "})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].CallName != "qwen-route" || page.Total != 21 {
		t.Fatalf("page = %+v", page)
	}
}

func TestTarget(t *testing.T) {
	var body string
	c := stub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/gpustack/models/7/call-target" || r.Header.Get(connectionHeader) != "conn-1" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	body = `{"code":200,"data":{"name":"qwen","call_name":"qwen-route","base_url":"https://gw/v1","api_key":"k"}}`
	got, err := c.Target(context.Background(), "tk", "conn-1", 7)
	if err != nil || got.BaseURL != "https://gw/v1" || got.APIKey != "k" || got.CallName != "qwen-route" {
		t.Fatalf("target = %+v, err = %v", got, err)
	}
	body = `{"code":200,"data":{"name":"qwen","call_name":"qwen-route","base_url":"https://gw/v1"}}`
	if _, err := c.Target(context.Background(), "tk", "conn-1", 7); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a target without a key must be not ready, got %v", err)
	}
}

func TestStatusMapping(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusUnauthorized:        ErrRefused,
		http.StatusForbidden:           ErrRefused,
		http.StatusNotFound:            ErrNotFound,
		http.StatusConflict:            ErrNotReady,
		http.StatusServiceUnavailable:  ErrUnavailable,
		http.StatusInternalServerError: ErrUnavailable,
	} {
		c := stub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"code":0,"msg":"secret upstream text"}`))
		})
		_, err := c.Connections(context.Background(), "tk")
		if !errors.Is(err, want) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("status %d: err = %v, want %v", status, err, want)
		}
	}
	c := stub(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`not json`)) })
	if _, err := c.Connections(context.Background(), "tk"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a body that is no envelope must be unavailable, got %v", err)
	}
}
