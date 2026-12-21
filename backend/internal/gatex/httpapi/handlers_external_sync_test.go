//go:build unit

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/externalsync"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

type stubExternalSync struct {
	token  string
	source string
	resp   externalsync.SyncResponse
	err    error

	gotSource string
	gotReqID  string
	gotReq    externalsync.SyncRequest
}

func (s *stubExternalSync) Authenticate(token string) (string, bool) {
	if token == s.token {
		return s.source, true
	}
	return "", false
}

func (s *stubExternalSync) Sync(_ context.Context, source, requestID string, req externalsync.SyncRequest) (externalsync.SyncResponse, error) {
	s.gotSource = source
	s.gotReqID = requestID
	s.gotReq = req
	return s.resp, s.err
}

func newExternalSyncRouter(svc ExternalSync, ready func() error) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := &API{d: Deps{ExternalSync: svc, Ready: ready}}
	api.registerExternalSync(r)
	return r
}

func TestExternalSyncDisabled(t *testing.T) {
	r := newExternalSyncRouter(nil, nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, ReasonSyncDisabled, body.Reason)
}

func TestExternalSyncAuthAndGuards(t *testing.T) {
	stub := &stubExternalSync{token: "sync_ok", source: "upstream-gw"}
	r := newExternalSyncRouter(stub, func() error { return nil })

	// Missing Authorization header -> 401
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, ReasonSyncUnauthorized, body.Reason)

	// Wrong token -> 401
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer wrong")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Body > 1 MiB -> 413
	big := bytes.Repeat([]byte("a"), int(externalsync.MaxBodyBytes)+10)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, ExternalSyncPath, bytes.NewReader(big))
	req.Header.Set("Authorization", "Bearer sync_ok")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, ReasonSyncBodyTooLarge, body.Reason)

	// Not ready -> 503
	rUnavailable := newExternalSyncRouter(stub, func() error { return errors.New("starting") })
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer sync_ok")
	rUnavailable.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, ReasonServiceUnavailable, body.Reason)
}

func TestExternalSyncSuccessAndInvalidRequest(t *testing.T) {
	stub := &stubExternalSync{
		token:  "sync_ok",
		source: "upstream-gw",
		resp: externalsync.SyncResponse{
			Source:    "upstream-gw",
			Mode:      externalsync.ModeDelta,
			Summary:   externalsync.SyncSummary{Total: 2, Succeeded: 1, Failed: 1},
			Succeeded: externalsync.SucceededKeys{Teams: []string{"dept-a"}, Users: []string{}, Keys: []string{}},
			Failed: []externalsync.FailedItem{{
				Entity:       externalsync.EntityKey,
				Index:        0,
				ID:           externalsync.EncryptedKeyMask,
				ErrorCode:    externalsync.ErrCodeKeyDecryptFailed,
				ErrorMessage: "api key decryption failed",
			}},
			ElapsedMS: 12,
		},
	}
	r := newExternalSyncRouter(stub, nil)

	// Malformed JSON -> 400
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{bad json`))
	req.Header.Set("Authorization", "Bearer sync_ok")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	var errBody response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errBody))
	require.Equal(t, ReasonSyncInvalidRequest, errBody.Reason)

	// Valid request -> 200 with no-store and X-Request-Id passed through
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{"teams":[{"code":"dept-a","name":"Dept A"}],"keys":[{"api_key":"enc:v1:AAAA"}]}`))
	req.Header.Set("Authorization", "Bearer sync_ok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-Id", "trace-123")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "upstream-gw", stub.gotSource)
	require.Equal(t, "trace-123", stub.gotReqID)

	var okBody struct {
		Code    int                       `json:"code"`
		Message string                    `json:"message"`
		Data    externalsync.SyncResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &okBody))
	require.Equal(t, 0, okBody.Code)
	require.Equal(t, 2, okBody.Data.Summary.Total)
	require.Equal(t, 1, okBody.Data.Summary.Failed)
	require.Equal(t, externalsync.EncryptedKeyMask, okBody.Data.Failed[0].ID)

	// Service-level InvalidRequestError -> 400 with data.field
	stub.err = &externalsync.InvalidRequestError{Field: "items", Message: "total items in one request must be 1 to 200"}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer sync_ok")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errBody))
	require.Equal(t, ReasonSyncInvalidRequest, errBody.Reason)
	require.Equal(t, map[string]any{"field": "items"}, errBody.Data)
}

type multiSourceExternalSync struct {
	tokens map[string]string
	resp   externalsync.SyncResponse
}

func (s *multiSourceExternalSync) Authenticate(token string) (string, bool) {
	src, ok := s.tokens[token]
	return src, ok
}

func (s *multiSourceExternalSync) Sync(_ context.Context, source, _ string, _ externalsync.SyncRequest) (externalsync.SyncResponse, error) {
	r := s.resp
	r.Source = source
	return r, nil
}

type fakeSyncRateAllower struct {
	counts map[string]int
	err    error
}

func (f *fakeSyncRateAllower) Allow(_ context.Context, key string, limit int, _ time.Duration) (bool, time.Duration, error) {
	if f.err != nil {
		return false, 0, f.err
	}
	f.counts[key]++
	if f.counts[key] > limit {
		return false, 1500 * time.Millisecond, nil
	}
	return true, 0, nil
}

func TestExternalSyncRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &multiSourceExternalSync{
		tokens: map[string]string{"tok_a": "source-a", "tok_b": "source-b"},
		resp: externalsync.SyncResponse{
			Mode:      externalsync.ModeDelta,
			Succeeded: externalsync.SucceededKeys{Teams: []string{}, Users: []string{}, Keys: []string{}},
			Failed:    []externalsync.FailedItem{},
		},
	}
	allower := &fakeSyncRateAllower{counts: map[string]int{}}
	r := gin.New()
	api := &API{d: Deps{
		ExternalSync:      stub,
		ExternalSyncLimit: NewExternalSyncRateLimit(allower, 2),
	}}
	api.registerExternalSync(r)

	send := func(tok string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, ExternalSyncPath, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		r.ServeHTTP(w, req)
		return w
	}

	// source-a allowed for requests 1 and 2, rejected on 3 with 429 + Retry-After.
	require.Equal(t, http.StatusOK, send("tok_a").Code)
	require.Equal(t, http.StatusOK, send("tok_a").Code)
	w3 := send("tok_a")
	require.Equal(t, http.StatusTooManyRequests, w3.Code)
	require.Equal(t, "2", w3.Header().Get("Retry-After"))
	var body response.Response
	require.NoError(t, json.Unmarshal(w3.Body.Bytes(), &body))
	require.Equal(t, ReasonSyncRateLimited, body.Reason)

	// source-b has an independent bucket and still succeeds.
	require.Equal(t, http.StatusOK, send("tok_b").Code)

	// Redis error fails open.
	allower.err = errors.New("redis down")
	require.Equal(t, http.StatusOK, send("tok_a").Code)
}
