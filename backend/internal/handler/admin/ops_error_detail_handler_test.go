//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// opsErrorDetailRepo serves one request error (id 1, client 502) and, behind it,
// two upstream attempts (ids 2 and 3) that the upstream answered 400 and 503.
type opsErrorDetailRepo struct {
	service.OpsRepository
	listFilter *service.OpsErrorLogFilter
}

func (r *opsErrorDetailRepo) GetErrorLogByID(_ context.Context, id int64) (*service.OpsErrorLogDetail, error) {
	switch id {
	case 1:
		return &service.OpsErrorLogDetail{OpsErrorLog: service.OpsErrorLog{ID: 1, RequestID: "req-1", StatusCode: 502, UpstreamStatusCode: intPtr(400)}}, nil
	case 2:
		return &service.OpsErrorLogDetail{OpsErrorLog: service.OpsErrorLog{ID: 2, RequestID: "req-1", Phase: "upstream", StatusCode: 502, UpstreamStatusCode: intPtr(400)}}, nil
	case 3:
		return &service.OpsErrorLogDetail{OpsErrorLog: service.OpsErrorLog{ID: 3, RequestID: "req-1", Phase: "upstream", StatusCode: 200, UpstreamStatusCode: intPtr(503)}}, nil
	}
	return nil, nil
}

func (r *opsErrorDetailRepo) ListErrorLogs(_ context.Context, filter *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	r.listFilter = filter
	return &service.OpsErrorLogList{
		Errors: []*service.OpsErrorLog{
			{ID: 2, RequestID: "req-1", StatusCode: 400, UpstreamStatusCode: intPtr(400)},
			{ID: 3, RequestID: "req-1", StatusCode: 503, UpstreamStatusCode: intPtr(503)},
		},
		Total:    2,
		Page:     filter.Page,
		PageSize: filter.PageSize,
	}, nil
}

type opsStatusItem struct {
	ID                 int64 `json:"id"`
	StatusCode         int   `json:"status_code"`
	UpstreamStatusCode *int  `json:"upstream_status_code"`
}

func getOpsStatusItems(t *testing.T, r *gin.Engine, url string) []opsStatusItem {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Data struct {
			Items []opsStatusItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	return body.Data.Items
}

func newOpsErrorDetailRouter(repo service.OpsRepository) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewOpsHandler(service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/request-errors/:id", h.GetRequestError)
	r.GET("/request-errors/:id/upstream-errors", h.ListRequestErrorUpstreamErrors)
	return r
}

// include_detail=1 answers each upstream attempt with both the client status
// (status_code) and the upstream status (upstream_status_code).
func TestOpsRequestErrorUpstreamErrors_IncludeDetailCarriesBothStatusCodes(t *testing.T) {
	repo := &opsErrorDetailRepo{}
	r := newOpsErrorDetailRouter(repo)

	items := getOpsStatusItems(t, r, "/request-errors/1/upstream-errors?include_detail=1")
	if len(items) != 2 {
		t.Fatalf("items=%d, want 2", len(items))
	}
	want := map[int64][2]int{2: {502, 400}, 3: {200, 503}}
	for _, it := range items {
		w, ok := want[it.ID]
		if !ok {
			t.Fatalf("unexpected item %d", it.ID)
		}
		if it.StatusCode != w[0] {
			t.Fatalf("item %d status_code=%d, want %d", it.ID, it.StatusCode, w[0])
		}
		if it.UpstreamStatusCode == nil || *it.UpstreamStatusCode != w[1] {
			t.Fatalf("item %d upstream_status_code=%v, want %d", it.ID, it.UpstreamStatusCode, w[1])
		}
	}
	if repo.listFilter == nil || !repo.listFilter.IncludeRecoveredUpstream || repo.listFilter.RequestID != "req-1" {
		t.Fatalf("list filter=%+v, want recovered upstream rows of req-1", repo.listFilter)
	}
}

// Without include_detail the list rows also carry the upstream status.
func TestOpsRequestErrorUpstreamErrors_ListCarriesUpstreamStatus(t *testing.T) {
	r := newOpsErrorDetailRouter(&opsErrorDetailRepo{})

	items := getOpsStatusItems(t, r, "/request-errors/1/upstream-errors")
	if len(items) != 2 {
		t.Fatalf("items=%d, want 2", len(items))
	}
	for _, it := range items {
		if it.UpstreamStatusCode == nil {
			t.Fatalf("item %d has no upstream_status_code", it.ID)
		}
	}
}

// The request-error detail answers the client status and the upstream status separately.
func TestOpsGetRequestError_ClientAndUpstreamStatus(t *testing.T) {
	r := newOpsErrorDetailRouter(&opsErrorDetailRepo{})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/request-errors/1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Data opsStatusItem `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Data.StatusCode != 502 || body.Data.UpstreamStatusCode == nil || *body.Data.UpstreamStatusCode != 400 {
		t.Fatalf("detail=%+v, want status_code 502 / upstream_status_code 400", body.Data)
	}
}
