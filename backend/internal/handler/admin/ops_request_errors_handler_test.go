package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type opsErrorLogCaptureRepo struct {
	service.OpsRepository
	filter *service.OpsErrorLogFilter
}

func (r *opsErrorLogCaptureRepo) ListErrorLogs(_ context.Context, filter *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	r.filter = filter
	return &service.OpsErrorLogList{Errors: []*service.OpsErrorLog{}, Page: filter.Page, PageSize: filter.PageSize}, nil
}

func newOpsRequestErrorsTestRouter(repo service.OpsRepository) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewOpsHandler(service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/request-errors", h.ListRequestErrors)
	return r
}

// The platform 错误请求 list narrows to one upstream user and one API key.
func TestOpsListRequestErrors_UserAndAPIKeyFilters(t *testing.T) {
	repo := &opsErrorLogCaptureRepo{}
	r := newOpsRequestErrorsTestRouter(repo)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/request-errors?time_range=1h&user_id=12&api_key_id=34", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", w.Code, w.Body.String())
	}
	if repo.filter == nil {
		t.Fatal("repository not called")
	}
	if repo.filter.UserID == nil || *repo.filter.UserID != 12 {
		t.Fatalf("UserID=%v, want 12", repo.filter.UserID)
	}
	if repo.filter.APIKeyID == nil || *repo.filter.APIKeyID != 34 {
		t.Fatalf("APIKeyID=%v, want 34", repo.filter.APIKeyID)
	}
}

func TestOpsListRequestErrors_NoUserOrKeyLeavesFilterOpen(t *testing.T) {
	repo := &opsErrorLogCaptureRepo{}
	r := newOpsRequestErrorsTestRouter(repo)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/request-errors?time_range=1h", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", w.Code, w.Body.String())
	}
	if repo.filter.UserID != nil || repo.filter.APIKeyID != nil {
		t.Fatalf("UserID=%v APIKeyID=%v, want both nil", repo.filter.UserID, repo.filter.APIKeyID)
	}
}

func TestOpsListRequestErrors_InvalidUserOrAPIKey(t *testing.T) {
	for _, q := range []string{"user_id=abc", "user_id=0", "user_id=-3", "api_key_id=abc", "api_key_id=0"} {
		repo := &opsErrorLogCaptureRepo{}
		r := newOpsRequestErrorsTestRouter(repo)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/request-errors?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d, want 400", q, w.Code)
		}
		if repo.filter != nil {
			t.Fatalf("%s: repository called", q)
		}
	}
}
