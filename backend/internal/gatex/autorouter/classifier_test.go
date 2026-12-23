//go:build unit

package autorouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHTTPClassifierSuccess(t *testing.T) {
	var gotPath string
	var gotReq classifyRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotReq))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"scores": {
				"complexity": 0.9,
				"reasoning": 0.8,
				"constraints": 0.7,
				"domain_knowledge": 0.6,
				"contextual_knowledge": 0.5,
				"task_code_generation": 0.4,
				"task_chatbot": 0.1
			},
			"truncated": true,
			"latency_ms": 12.5,
			"backend": "onnxruntime"
		}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.DecisionServiceURL = srv.URL
	c := NewHTTPClassifier(cfg, nil)
	sc, err := c.Classify(context.Background(), "hello")
	require.NoError(t, err)
	require.Equal(t, "/v1/classify", gotPath)
	require.Equal(t, "hello", gotReq.Text)
	require.Equal(t, 126, gotReq.MaxHeadTokens)
	require.Equal(t, 382, gotReq.MaxTailTokens)
	require.Equal(t, 0.9, sc.Values["complexity"])
	require.Equal(t, 0.1, sc.Values["task_chatbot"])
	require.True(t, sc.Truncated)
	require.Equal(t, 12.5, sc.LatencyMS)
	require.Equal(t, "onnxruntime", sc.Backend)
}

func TestHTTPClassifier500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = srv.URL
	_, err := NewHTTPClassifier(cfg, nil).Classify(context.Background(), "x")
	require.Error(t, err)
}

func TestHTTPClassifierContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = srv.URL
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := NewHTTPClassifier(cfg, nil).Classify(ctx, "x")
	require.Error(t, err)
	require.True(t, isTimeout(err))
}

func TestHTTPClassifierMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = srv.URL
	_, err := NewHTTPClassifier(cfg, nil).Classify(context.Background(), "x")
	require.Error(t, err)
}

func TestHTTPClassifierEmptyScores(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"scores":{}}`))
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = srv.URL
	_, err := NewHTTPClassifier(cfg, nil).Classify(context.Background(), "x")
	require.Error(t, err)
}

func TestNewHTTPClassifierNilClientTimeout(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DecisionTimeout = 123 * time.Millisecond
	c := NewHTTPClassifier(cfg, nil)
	require.Equal(t, 123*time.Millisecond, c.client.Timeout)
}

func TestNewHTTPClassifierDefaultClientKeepAlive(t *testing.T) {
	cfg := DefaultConfig()
	c := NewHTTPClassifier(cfg, nil)
	tr, ok := c.client.Transport.(*http.Transport)
	require.True(t, ok)
	require.False(t, tr.DisableKeepAlives, "classifier hot path keeps connections alive")
	require.GreaterOrEqual(t, tr.MaxIdleConnsPerHost, 64)
	require.True(t, tr.ForceAttemptHTTP2)
}

func TestNewHTTPClassifierURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = "http://example:8000/"
	cfg.DecisionPath = "classify"
	c := NewHTTPClassifier(cfg, nil)
	require.Equal(t, "http://example:8000/classify", c.url)
}

func TestHTTPClassifierBadURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DecisionServiceURL = "://bad"
	_, err := NewHTTPClassifier(cfg, nil).Classify(context.Background(), "x")
	require.Error(t, err)
}

func TestHTTPClassifierAllowedHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"scores":{"complexity":0.5},"backend":"test"}`))
	}))
	defer srv.Close()

	blocked := DefaultConfig()
	blocked.DecisionServiceURL = srv.URL
	blocked.DecisionServiceAllowedHosts = []string{"allowed.example.com"}
	_, err := NewHTTPClassifier(blocked, nil).Classify(context.Background(), "hello")
	require.Error(t, err)

	allowed := DefaultConfig()
	allowed.DecisionServiceURL = srv.URL
	allowed.DecisionServiceAllowedHosts = []string{"127.0.0.1"}
	sc, err := NewHTTPClassifier(allowed, nil).Classify(context.Background(), "hello")
	require.NoError(t, err)
	require.Equal(t, 0.5, sc.Values["complexity"])
}
