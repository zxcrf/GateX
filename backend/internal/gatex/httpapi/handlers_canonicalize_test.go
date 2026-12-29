//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/jsoncanon"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type fakeCanonicalizeSettings struct {
	stored *service.CanonicalizeToolCallArgumentsSettings
}

func (f *fakeCanonicalizeSettings) GetCanonicalizeToolCallArgumentsSettings(context.Context) (*service.CanonicalizeToolCallArgumentsSettings, error) {
	if f.stored == nil {
		return &service.CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeOff}, nil
	}
	cp := *f.stored
	cp.APIKeyIDs = append([]int64{}, f.stored.APIKeyIDs...)
	return &cp, nil
}

func (f *fakeCanonicalizeSettings) SetCanonicalizeToolCallArgumentsSettings(_ context.Context, s *service.CanonicalizeToolCallArgumentsSettings) (*service.CanonicalizeToolCallArgumentsSettings, error) {
	if s.Mode == jsoncanon.ModeAllowlist && len(s.APIKeyIDs) == 0 {
		return nil, errors.New("api_key_ids must not be empty when mode is allowlist")
	}
	f.stored = &service.CanonicalizeToolCallArgumentsSettings{Mode: s.Mode, APIKeyIDs: append([]int64{}, s.APIKeyIDs...)}
	return f.GetCanonicalizeToolCallArgumentsSettings(context.Background())
}

func TestCanonicalizeSettingsHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var auditActions []string
	a := &API{d: Deps{CanonicalizeSettings: &fakeCanonicalizeSettings{}}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Next()
		if act, ok := c.Get("audit_action"); ok {
			if s, ok := act.(string); ok {
				auditActions = append(auditActions, s)
			}
		}
	})
	a.registerCanonicalize(r.Group("/admin"))

	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/admin/canonicalize-tool-args", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	var resp struct {
		Data canonicalizeSettingsView `json:"data"`
	}

	// GET: default off with an empty (non-null) list
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/canonicalize-tool-args", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"api_key_ids":[]`)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "off", resp.Data.Mode)

	// PUT allowlist
	w = put(`{"mode":"allowlist","api_key_ids":[178,204]}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "allowlist", resp.Data.Mode)
	require.Equal(t, []int64{178, 204}, resp.Data.APIKeyIDs)
	require.Equal(t, []string{AuditActionCanonicalizeUpdate}, auditActions)

	// PUT allowlist without keys: 400
	require.Equal(t, http.StatusBadRequest, put(`{"mode":"allowlist","api_key_ids":[]}`).Code)
	// shadow and unknown modes are refused
	require.Equal(t, http.StatusBadRequest, put(`{"mode":"shadow","api_key_ids":[1]}`).Code)
	require.Equal(t, http.StatusBadRequest, put(`{"mode":"bogus"}`).Code)

	// PUT off
	w = put(`{"mode":"off","api_key_ids":[]}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "off", resp.Data.Mode)

	// a malformed body is refused and nothing is saved
	require.Equal(t, http.StatusBadRequest, put(`{"mode":`).Code)
	require.Equal(t, http.StatusBadRequest, put(`{"mode":"all","api_key_ids":["x"]}`).Code)
}

func TestCanonicalizeSettingsRoutesNeedTheDependency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	(&API{d: Deps{}}).registerCanonicalize(r.Group("/admin"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/canonicalize-tool-args", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}
