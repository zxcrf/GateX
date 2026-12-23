//go:build unit

package reqlog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newMultiURLService(t *testing.T, urls []string) *Service {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ES.URLs = urls
	cfg.ReadTimeout = 2 * time.Second
	s, err := New(cfg, nil)
	require.NoError(t, err)
	s.runCtx = context.Background()
	return s
}

func TestMultiURLRoundRobin(t *testing.T) {
	var hits1, hits2 atomic.Int64
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits1.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"errors":false}`))
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits2.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"errors":false}`))
	}))
	defer srv2.Close()

	s := newMultiURLService(t, []string{srv1.URL, srv2.URL})
	for range 4 {
		status, _, _, err := s.post(http.MethodPost, bulkPath, []byte("{}\n"), "application/x-ndjson")
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status)
	}
	require.EqualValues(t, 2, hits1.Load())
	require.EqualValues(t, 2, hits2.Load())
}

func TestMultiURLFailoverAcrossOperations(t *testing.T) {
	// Closed server simulates connection refused.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	t.Run("post fails over on dead node, 503, and 429", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code int
		}{
			{name: "503", code: http.StatusServiceUnavailable},
			{name: "429", code: http.StatusTooManyRequests},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var badHits, okHits atomic.Int64
				bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					badHits.Add(1)
					w.WriteHeader(tc.code)
				}))
				defer bad.Close()
				good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					okHits.Add(1)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"errors":false}`))
				}))
				defer good.Close()

				s := newMultiURLService(t, []string{bad.URL, good.URL})
				status, _, _, err := s.post(http.MethodPost, bulkPath, []byte("{}\n"), "application/x-ndjson")
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, status)
				require.EqualValues(t, 1, badHits.Load())
				require.EqualValues(t, 1, okHits.Load())
			})
		}

		var okHits atomic.Int64
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			okHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"errors":false}`))
		}))
		defer good.Close()

		s := newMultiURLService(t, []string{deadURL, good.URL})
		status, _, _, err := s.post(http.MethodPost, bulkPath, []byte("{}\n"), "application/x-ndjson")
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status)
		require.EqualValues(t, 1, okHits.Load())
	})

	t.Run("Fetch fails over on dead node", func(t *testing.T) {
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"_shards":{"failed":0},"hits":{"hits":[{"_source":{"client_request_id":"req-multi-1"}}]}}`))
		}))
		defer good.Close()

		s := newMultiURLService(t, []string{deadURL, good.URL})
		doc, err := s.Fetch(context.Background(), "req-multi-1", time.Now().UTC())
		require.NoError(t, err)
		require.NotNil(t, doc)
		defer doc.Release()
		require.Equal(t, "req-multi-1", doc.ClientRequestID)
	})

	t.Run("esJSON fails over on 503", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer bad.Close()
		var gotOpaque string
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotOpaque = r.Header.Get("X-Opaque-Id")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer good.Close()

		s := newMultiURLService(t, []string{bad.URL, good.URL})
		var out map[string]bool
		err := s.esJSON(context.Background(), http.MethodGet, "/_cluster/health", "op-1", nil, &out)
		require.NoError(t, err)
		require.True(t, out["ok"])
		require.Equal(t, "op-1", gotOpaque)
	})

	t.Run("scanPage fails over on dead node", func(t *testing.T) {
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"_shards":{"failed":0},"hits":{"hits":[{"_source":{"client_request_id":"req-scan-1"},"sort":[1]}]}}`))
		}))
		defer good.Close()

		s := newMultiURLService(t, []string{deadURL, good.URL})
		var seen []string
		n, _, err := s.scanPage(context.Background(), "/gatex-body-log-2026.12/_search", map[string]any{"size": 10}, func(d *Document) error {
			seen = append(seen, d.ClientRequestID)
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Equal(t, []string{"req-scan-1"}, seen)
	})

	t.Run("401 does not fail over", func(t *testing.T) {
		var hits1, hits2 atomic.Int64
		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits1.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv1.Close()
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits2.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv2.Close()

		s := newMultiURLService(t, []string{srv1.URL, srv2.URL})
		status, _, _, err := s.post(http.MethodPost, bulkPath, []byte("{}\n"), "application/x-ndjson")
		require.NoError(t, err)
		require.Equal(t, http.StatusUnauthorized, status)
		require.EqualValues(t, 1, hits1.Load())
		require.EqualValues(t, 0, hits2.Load())
	})
}
