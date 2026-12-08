//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/audit"
)

// fakeAudit records calls and answers what each test sets.
type fakeAudit struct {
	available bool
	updates   []audit.Update
	created   [][2]time.Time
	err       error
	views     []audit.SourceFilter
}

func (f *fakeAudit) Available() bool { return f.available }
func (f *fakeAudit) Settings(context.Context) (audit.View, error) {
	return audit.Settings{LLMBaseURL: "http://llm/v1", LLMModel: "q", LLMAPIKey: "sk-secret", Samples: 5}.View(), f.err
}
func (f *fakeAudit) SetSettings(_ context.Context, u audit.Update) (audit.View, error) {
	f.updates = append(f.updates, u)
	return audit.Settings{LLMAPIKey: "sk-secret"}.View(), f.err
}
func (f *fakeAudit) TestModel(_ context.Context, u audit.Update) error {
	f.updates = append(f.updates, u)
	return f.err
}
func (f *fakeAudit) CreateRun(_ context.Context, start, end time.Time, _ int64) (*audit.Run, error) {
	f.created = append(f.created, [2]time.Time{start, end})
	return &audit.Run{ID: 1, Status: audit.StatusQueued}, f.err
}
func (f *fakeAudit) ListRuns(context.Context, int, int64) ([]audit.Run, error) {
	return []audit.Run{}, f.err
}
func (f *fakeAudit) GetRun(context.Context, int64) (*audit.Run, error) {
	return &audit.Run{ID: 1}, f.err
}
func (f *fakeAudit) CancelRun(context.Context, int64) (*audit.Run, error) {
	return &audit.Run{ID: 1}, f.err
}
func (f *fakeAudit) ListSources(_ context.Context, _ int64, sf audit.SourceFilter) ([]audit.SourceRow, error) {
	f.views = append(f.views, sf)
	return []audit.SourceRow{}, f.err
}
func (f *fakeAudit) ReviewSource(context.Context, int64, int64) (*audit.SourceRow, error) {
	return &audit.SourceRow{}, f.err
}
func (f *fakeAudit) Allowlist(context.Context) ([]audit.AllowEntry, error) {
	return []audit.AllowEntry{}, f.err
}
func (f *fakeAudit) Allow(context.Context, string, string, int64) (*audit.AllowEntry, error) {
	return &audit.AllowEntry{}, f.err
}
func (f *fakeAudit) Disallow(context.Context, string) error { return f.err }

func auditCall(t *testing.T, f *fakeAudit, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{UsageAudit: f}}
	r := gin.New()
	g := r.Group("/x")
	g.GET("/usage-audit", a.getUsageAudit)
	g.PUT("/usage-audit/settings", a.putUsageAuditSettings)
	g.POST("/usage-audit/settings/test", a.testUsageAuditModel)
	g.GET("/usage-audit/runs", a.listUsageAuditRuns)
	g.POST("/usage-audit/runs", a.createUsageAuditRun)
	g.GET("/usage-audit/runs/:id/sources", a.listUsageAuditSources)
	g.POST("/usage-audit/runs/:id/sources/:sid/review", a.reviewUsageAuditSource)
	g.PUT("/usage-audit/allowlist/:fingerprint", a.putUsageAuditAllowlist)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/x"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestUsageAuditSettingsNeverAnswerTheKey(t *testing.T) {
	f := &fakeAudit{available: true}
	w := auditCall(t, f, http.MethodGet, "/usage-audit", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "sk-secret")
	require.Contains(t, w.Body.String(), `"llm_api_key_set":true`)
	require.Contains(t, w.Body.String(), `"available":true`)

	// The key absent keeps the stored one; given, it is passed on (and not answered).
	w = auditCall(t, f, http.MethodPut, "/usage-audit/settings", `{"llm_base_url":"http://llm/v1","llm_model":"q","samples":5,"top":20,"min_score":30,"biggest":5,"max_docs":200000,"schedule_hour":3}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Nil(t, f.updates[0].APIKey)
	w = auditCall(t, f, http.MethodPut, "/usage-audit/settings", `{"llm_api_key":"sk-new","samples":5}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "sk-new", *f.updates[1].APIKey)
	require.NotContains(t, w.Body.String(), "sk-")
}

func TestUsageAuditErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		reason string
		has    string
	}{
		{&audit.FieldError{Field: "samples"}, 400, "GATEX_AUDIT_INVALID", `"field":"samples"`},
		{fmt.Errorf("%w: http 502", audit.ErrLLM), 502, "GATEX_AUDIT_MODEL_FAILED", `"cause":"http 502"`},
		{audit.ErrNotReviewable, 409, "GATEX_AUDIT_NO_MODEL", ""},
		{audit.ErrUnavailable, 409, "GATEX_AUDIT_UNAVAILABLE", ""},
		{audit.ErrNotFound, 404, "GATEX_AUDIT_NOT_FOUND", ""},
		{audit.ErrBusy, 409, "GATEX_AUDIT_BUSY", ""},
	} {
		f := &fakeAudit{err: tc.err}
		w := auditCall(t, f, http.MethodPost, "/usage-audit/settings/test", `{}`)
		require.Equal(t, tc.status, w.Code, tc.reason)
		require.Contains(t, w.Body.String(), tc.reason)
		require.Contains(t, w.Body.String(), tc.has)
	}
}

func TestUsageAuditRequests(t *testing.T) {
	f := &fakeAudit{available: true}
	w := auditCall(t, f, http.MethodPost, "/usage-audit/runs", `{"start":"2026-12-01T00:00:00+08:00","end":"2026-12-02T00:00:00+08:00"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, f.created[0][0].Equal(time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)))
	require.Equal(t, http.StatusBadRequest, auditCall(t, f, http.MethodPost, "/usage-audit/runs", `{"start":"yesterday"}`).Code)

	for _, bad := range []string{"/usage-audit/runs?limit=0", "/usage-audit/runs?limit=101", "/usage-audit/runs?before_id=x", "/usage-audit/runs/x/sources", "/usage-audit/runs/1/sources?limit=501"} {
		require.Equal(t, http.StatusBadRequest, auditCall(t, f, http.MethodGet, bad, "").Code, bad)
	}
	w = auditCall(t, f, http.MethodGet, "/usage-audit/runs/1/sources?view=farming", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, audit.SourceFilter{View: "farming", Limit: 200}, f.views[0])
	var body struct {
		Data struct {
			Sources []any `json:"sources"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotNil(t, body.Data.Sources)

	require.Equal(t, http.StatusBadRequest, auditCall(t, f, http.MethodPost, "/usage-audit/runs/1/sources/x/review", "").Code)
	require.Equal(t, http.StatusOK, auditCall(t, f, http.MethodPost, "/usage-audit/runs/1/sources/2/review", "").Code)
	// A note is optional.
	require.Equal(t, http.StatusOK, auditCall(t, f, http.MethodPut, "/usage-audit/allowlist/0123456789ab", "").Code)
}
