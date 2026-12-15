//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/calltrace"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

type fakeCallTraceRepo struct {
	mu           sync.Mutex
	records      map[string]*calltrace.TraceRecord
	scopes       map[int64]string
	samplingMode calltrace.SamplingMode
	hasMode      bool
}

func newFakeCallTraceRepo() *fakeCallTraceRepo {
	return &fakeCallTraceRepo{
		records: make(map[string]*calltrace.TraceRecord),
		scopes:  make(map[int64]string),
	}
}

func (f *fakeCallTraceRepo) BatchInsert(_ context.Context, records []*calltrace.TraceRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range records {
		f.records[r.RequestID] = r
	}
	return nil
}

func (f *fakeCallTraceRepo) GetByRequestID(_ context.Context, requestID string) (*calltrace.TraceRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(strings.TrimSpace(requestID), "client:")
	r, ok := f.records[id]
	if !ok {
		return nil, calltrace.ErrNotFound
	}
	return r, nil
}

func (f *fakeCallTraceRepo) IsNativeUserInScope(_ context.Context, nativeUserID int64, scopePath string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.scopes[nativeUserID]
	if !ok {
		return false, nil
	}
	if !strings.HasSuffix(scopePath, "/") {
		scopePath += "/"
	}
	return strings.HasPrefix(p, scopePath), nil
}

func (f *fakeCallTraceRepo) DeleteExpiredBefore(_ context.Context, _ time.Time, _ int) (int64, error) {
	return 0, nil
}

func (f *fakeCallTraceRepo) GetSamplingMode(_ context.Context) (calltrace.SamplingMode, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.samplingMode, f.hasMode, nil
}

func (f *fakeCallTraceRepo) SetSamplingMode(_ context.Context, mode calltrace.SamplingMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samplingMode = mode
	f.hasMode = true
	return nil
}

func TestCallTraceEndpoints_RBACRedactionAndSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Nil CallTrace omits routes cleanly.
	rNil := gin.New()
	(&API{d: Deps{CallTrace: nil}}).registerCallTrace(rNil.Group("/admin"), rNil.Group("/team"))
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, httptest.NewRequest(http.MethodGet, "/admin/call-trace/settings", nil))
	require.Equal(t, http.StatusNotFound, wNil.Code)

	repo := newFakeCallTraceRepo()
	repo.scopes[201] = "/1/10/"
	repo.records["req-trace-1"] = &calltrace.TraceRecord{
		RequestID:      "req-trace-1",
		NativeUserID:   201,
		APIKeyID:       11,
		RequestedModel: "gpt-5.4",
		RoutingMode:    "ModeTTFT",
		StatusCode:     200,
		TotalMs:        1280,
		Stage1: &calltrace.Stage1Ingress{
			RequestedModel:   "gpt-5.4",
			CompositeMatched: true,
			CompositeDetail:  "secret-composite-topology",
		},
		Stage4: &calltrace.Stage4Routing{
			Rounds: []calltrace.RoutingRound{{
				Label: "第 1 轮 · 主源池",
				Mode:  "ModeTTFT",
				Candidates: []calltrace.CandidateSnapshot{
					{AccountID: 88, AccountName: "upstream-secret-acc", Status: "selected"},
				},
			}},
		},
		Stage5: &calltrace.Stage5Southbound{
			Attempts: []calltrace.AttemptRecord{
				{Index: 1, Pool: "主源池", AccountID: 88, AccountName: "upstream-secret-acc", Kind: "ok", HTTPStatus: "200 OK"},
			},
		},
	}

	svc := calltrace.NewWithRepo(repo, calltrace.Options{DefaultSamplingMode: calltrace.SamplingAbnormal})
	api := &API{d: Deps{CallTrace: svc}}

	router := gin.New()
	var injectedScope Scope
	var lastAuditAction string
	router.Use(func(c *gin.Context) {
		c.Set(string(keyScope), injectedScope)
		c.Next()
		if v, ok := c.Get("audit_action"); ok {
			lastAuditAction, _ = v.(string)
		}
	})
	ad := router.Group("/admin")
	mgr := router.Group("/team", RequireTeamAdmin())
	api.registerCallTrace(ad, mgr)

	// 1. Platform admin receives full unredacted trace (including client: prefix stripping).
	wPlat := httptest.NewRecorder()
	router.ServeHTTP(wPlat, httptest.NewRequest(http.MethodGet, "/admin/call-traces/client:req-trace-1", nil))
	require.Equal(t, http.StatusOK, wPlat.Code)
	var platResp struct {
		Data calltrace.ViewResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPlat.Body.Bytes(), &platResp))
	require.True(t, platResp.Data.Found)
	require.False(t, platResp.Data.Redacted)
	require.Equal(t, calltrace.SamplingAbnormal, platResp.Data.SamplingMode)
	require.Equal(t, int64(5000), platResp.Data.SlowThresholdMs)
	require.Equal(t, "upstream-secret-acc", platResp.Data.Trace.Stage5.Attempts[0].AccountName)
	require.Equal(t, "secret-composite-topology", platResp.Data.Trace.Stage1.CompositeDetail)

	// 2. Missing trace returns Found=false, Expired=true, plus SamplingMode & SlowThresholdMs.
	wMiss := httptest.NewRecorder()
	router.ServeHTTP(wMiss, httptest.NewRequest(http.MethodGet, "/admin/call-traces/req-missing", nil))
	require.Equal(t, http.StatusOK, wMiss.Code)
	var missResp struct {
		Data calltrace.ViewResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wMiss.Body.Bytes(), &missResp))
	require.False(t, missResp.Data.Found)
	require.True(t, missResp.Data.Expired)
	require.Equal(t, calltrace.SamplingAbnormal, missResp.Data.SamplingMode)
	require.Equal(t, int64(5000), missResp.Data.SlowThresholdMs)

	// 3. Regular member gets 403 on /team/call-traces/:request_id.
	memberDetail := &domain.MemberDetail{
		Member: domain.Member{ID: 1, NativeUserID: 201, Role: domain.RoleTeamMember},
		Team:   domain.Team{ID: 10, Code: "t10", Path: "/1/10/", Status: domain.StatusActive},
	}
	memberActor, err := teamsvc.NewMemberActor(memberDetail, domain.RoleTeamMember)
	require.NoError(t, err)
	injectedScope = Scope{Actor: memberActor, Detail: memberDetail}
	wMem := httptest.NewRecorder()
	router.ServeHTTP(wMem, httptest.NewRequest(http.MethodGet, "/team/call-traces/req-trace-1", nil))
	require.Equal(t, http.StatusForbidden, wMem.Code)

	// 4. Cross-team admin gets 403 GATEX_CALL_TRACE_FORBIDDEN.
	otherDetail := &domain.MemberDetail{
		Member: domain.Member{ID: 2, NativeUserID: 301, Role: domain.RoleTeamAdmin},
		Team:   domain.Team{ID: 20, Code: "t20", Path: "/1/20/", Status: domain.StatusActive},
	}
	otherActor, err := teamsvc.NewMemberActor(otherDetail, domain.RoleTeamAdmin)
	require.NoError(t, err)
	injectedScope = Scope{Actor: otherActor, Detail: otherDetail}
	wCross := httptest.NewRecorder()
	router.ServeHTTP(wCross, httptest.NewRequest(http.MethodGet, "/team/call-traces/req-trace-1", nil))
	require.Equal(t, http.StatusForbidden, wCross.Code)
	var errBody response.Response
	require.NoError(t, json.Unmarshal(wCross.Body.Bytes(), &errBody))
	require.Equal(t, "GATEX_CALL_TRACE_FORBIDDEN", errBody.Reason)

	// 5. Same-team / ancestor-team admin gets 200 with backend redaction.
	sameDetail := &domain.MemberDetail{
		Member: domain.Member{ID: 3, NativeUserID: 202, Role: domain.RoleTeamAdmin},
		Team:   domain.Team{ID: 10, Code: "t10", Path: "/1/10/", Status: domain.StatusActive},
	}
	sameActor, err := teamsvc.NewMemberActor(sameDetail, domain.RoleTeamAdmin)
	require.NoError(t, err)
	injectedScope = Scope{Actor: sameActor, Detail: sameDetail}
	wTeam := httptest.NewRecorder()
	router.ServeHTTP(wTeam, httptest.NewRequest(http.MethodGet, "/team/call-traces/req-trace-1", nil))
	require.Equal(t, http.StatusOK, wTeam.Code)
	var teamResp struct {
		Data calltrace.ViewResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wTeam.Body.Bytes(), &teamResp))
	require.True(t, teamResp.Data.Found)
	require.True(t, teamResp.Data.Redacted)
	require.NotEqual(t, "upstream-secret-acc", teamResp.Data.Trace.Stage5.Attempts[0].AccountName)
	require.Empty(t, teamResp.Data.Trace.Stage4.Rounds[0].Candidates)

	// 6. GET and PUT /admin/call-trace/settings switch modes + audit action + reject invalid.
	wGetSet := httptest.NewRecorder()
	router.ServeHTTP(wGetSet, httptest.NewRequest(http.MethodGet, "/admin/call-trace/settings", nil))
	require.Equal(t, http.StatusOK, wGetSet.Code)
	var setResp struct {
		Data calltrace.SettingsView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wGetSet.Body.Bytes(), &setResp))
	require.Equal(t, calltrace.SamplingAbnormal, setResp.Data.SamplingMode)

	for _, mode := range []calltrace.SamplingMode{calltrace.SamplingAll, calltrace.SamplingOff, calltrace.SamplingAbnormal} {
		lastAuditAction = ""
		reqPut := httptest.NewRequest(http.MethodPut, "/admin/call-trace/settings", strings.NewReader(`{"sampling_mode":"`+string(mode)+`"}`))
		reqPut.Header.Set("Content-Type", "application/json")
		wPut := httptest.NewRecorder()
		router.ServeHTTP(wPut, reqPut)
		require.Equal(t, http.StatusOK, wPut.Code)
		require.Equal(t, AuditActionCallTraceSettingsUpdate, lastAuditAction)
		require.NoError(t, json.Unmarshal(wPut.Body.Bytes(), &setResp))
		require.Equal(t, mode, setResp.Data.SamplingMode)
	}

	reqBad := httptest.NewRequest(http.MethodPut, "/admin/call-trace/settings", strings.NewReader(`{"sampling_mode":"invalid"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	router.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	require.NoError(t, json.Unmarshal(wBad.Body.Bytes(), &errBody))
	require.Equal(t, "GATEX_CALL_TRACE_INVALID_SAMPLING_MODE", errBody.Reason)
	require.True(t, errors.Is(calltrace.ErrInvalidSamplingMode, calltrace.ErrInvalidSamplingMode))
}
