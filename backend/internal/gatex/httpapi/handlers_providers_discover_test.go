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

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// discoverAccounts is the admin service holding one account; the rest of the
// interface is never reached by a model discovery.
type discoverAccounts struct {
	providers.Accounts
	acc *service.Account
}

func (d *discoverAccounts) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	if d.acc == nil || d.acc.ID != id {
		return nil, service.ErrAccountNotFound
	}
	return d.acc, nil
}

type discoverFetcher struct {
	ids   []string
	err   error
	calls int
	last  *service.Account
}

func (f *discoverFetcher) FetchUpstreamSupportedModels(_ context.Context, a *service.Account) ([]string, error) {
	f.calls++
	f.last = a
	return f.ids, f.err
}

type discoverFixture struct {
	api  *API
	mock sqlmock.Sqlmock
	f    *discoverFetcher
}

func newDiscoverFixture(t *testing.T, withFetcher bool) *discoverFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	acc := &service.Account{ID: 7, Platform: "deepseek", Type: service.AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://api.deepseek.com", "api_key": "sk-stored"}}
	svc, err := providers.New(db, &discoverAccounts{acc: acc}, nil, nil, nil)
	require.NoError(t, err)
	f := &discoverFetcher{ids: []string{"m-b", "m-a", "m-b"}}
	if withFetcher {
		svc.SetModelFetcher(f)
	}
	return &discoverFixture{api: &API{d: Deps{Providers: svc, Heavy: func(*gin.Context) {}}}, mock: mock, f: f}
}

var discoverRowColumns = []string{"account_id", "kind", "vendor", "vendor_name", "models", "metrics_url", "region", "performance_tier", "ttft_p99_threshold_ms", "max_data_level", "created_at", "updated_at"}

const discoverSelectRow = `SELECT account_id, kind, vendor, vendor_name, models, metrics_url, region, performance_tier, ttft_p99_threshold_ms, max_data_level, created_at, updated_at FROM gatex_providers WHERE account_id = \$1$`

// post sends body to the route under an admin group guarded by guard.
func (d *discoverFixture) post(t *testing.T, guard gin.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := gin.New()
	ad := r.Group("/api/v1/gatex/admin", guard)
	d.api.registerProviders(ad)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/gatex/admin/providers/discover-models", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func allow(c *gin.Context) { c.Next() }

type discoverReply struct {
	Code    int    `json:"code"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Data    struct {
		Models []string `json:"models"`
	} `json:"data"`
}

func decodeDiscover(t *testing.T, w *httptest.ResponseRecorder) discoverReply {
	t.Helper()
	var r discoverReply
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r), w.Body.String())
	return r
}

const newConnection = `{"platform":"openai","base_url":"https://api.tokengo.example/v1","api_key":"sk-typed-secret","openai_protocol":"chat_completions"}`

// The route sits in the /admin group: its guard (platform administrator) decides
// before the handler runs, and nobody reaches the upstream past a refusal.
func TestDiscoverModelsIsAdminOnly(t *testing.T) {
	d := newDiscoverFixture(t, true)
	deny := func(c *gin.Context) { c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"reason": ReasonForbidden}) }
	w := d.post(t, deny, newConnection)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Zero(t, d.f.calls)
}

func TestDiscoverModelsAnswersTheIdsOnly(t *testing.T) {
	d := newDiscoverFixture(t, true)
	w := d.post(t, allow, newConnection)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	r := decodeDiscover(t, w)
	require.Equal(t, []string{"m-a", "m-b"}, r.Data.Models)
	require.Equal(t, 1, d.f.calls)
	require.Equal(t, "sk-typed-secret", d.f.last.Credentials["api_key"], "the key is what the upstream is asked with")
	require.NotContains(t, w.Body.String(), "sk-typed-secret")
	require.NoError(t, d.mock.ExpectationsWereMet(), "an unsaved connection reads no row")
}

func TestDiscoverModelsOfASavedProvider(t *testing.T) {
	d := newDiscoverFixture(t, true)
	now := time.Now()
	d.mock.ExpectQuery(discoverSelectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(discoverRowColumns).AddRow(int64(7), providers.KindVendor, "deepseek", "DeepSeek", []byte(`[]`), "", providers.RegionInternal, providers.TierNormal, 0, 0, now, now))
	w := d.post(t, allow, `{"account_id":7}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []string{"m-a", "m-b"}, decodeDiscover(t, w).Data.Models)
	require.NotContains(t, w.Body.String(), "sk-stored")

	// An account that is no provider: 404, no request.
	d.mock.ExpectQuery(discoverSelectRow).WithArgs(int64(8)).WillReturnRows(sqlmock.NewRows(discoverRowColumns))
	w = d.post(t, allow, `{"account_id":8}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "GATEX_PROVIDER_NOT_FOUND", decodeDiscover(t, w).Reason)
	require.Equal(t, 1, d.f.calls)
	require.NoError(t, d.mock.ExpectationsWereMet())
}

// A private deployment has no model list to pick from: refused by field, no request.
func TestDiscoverModelsRefusesSelfHosted(t *testing.T) {
	d := newDiscoverFixture(t, true)
	now := time.Now()
	d.mock.ExpectQuery(discoverSelectRow).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(discoverRowColumns).AddRow(int64(7), providers.KindSelfHosted, "", "", []byte(`[]`), "", providers.RegionInternal, providers.TierNormal, 0, 0, now, now))
	w := d.post(t, allow, `{"account_id":7}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"field":"account_id"`)
	require.Zero(t, d.f.calls)
}

func TestDiscoverModelsRefusesBadInput(t *testing.T) {
	d := newDiscoverFixture(t, true)
	for _, tc := range []struct{ body, field string }{
		{`{}`, "platform"},
		{`{"platform":"openai","base_url":"ftp://x","api_key":"k"}`, "base_url"},
		{`{"platform":"openai","base_url":"https://x"}`, "api_key"},
		{`{"platform":"anthropic","base_url":"https://x","api_key":"k","openai_protocol":"responses"}`, "openai_protocol"},
		{`{"account_id":7,"api_key":"k"}`, "account_id"},
		{`{"account_id":-3}`, "account_id"},
	} {
		w := d.post(t, allow, tc.body)
		require.Equal(t, http.StatusBadRequest, w.Code, tc.body)
		var r struct {
			Reason string `json:"reason"`
			Data   struct {
				Field string `json:"field"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
		require.Equal(t, "GATEX_PROVIDER_INVALID", r.Reason, tc.body)
		require.Equal(t, tc.field, r.Data.Field, tc.body)
	}
	require.Equal(t, http.StatusBadRequest, d.post(t, allow, `not json`).Code)
	require.Zero(t, d.f.calls)
}

// Every failure has its own code and a fixed message; the upstream's text (and the
// key it may carry) never reaches the answer.
func TestDiscoverModelsErrorCodes(t *testing.T) {
	const secret = "sk-typed-secret"
	leak := fmt.Errorf(`Get "https://h/models?key=%s": 10.9.8.7 down`, secret)
	sync := func(kind service.UpstreamModelSyncErrorKind, status int) error {
		return &service.UpstreamModelSyncError{Kind: kind, Message: "upstream said " + secret, StatusCode: status, Err: leak}
	}
	for _, tc := range []struct {
		err    error
		status int
		reason string
	}{
		{sync(service.UpstreamModelSyncErrorUnsupported, 0), http.StatusUnprocessableEntity, "GATEX_PROVIDER_DISCOVERY_UNSUPPORTED"},
		{sync(service.UpstreamModelSyncErrorConfiguration, 0), http.StatusUnprocessableEntity, "GATEX_PROVIDER_DISCOVERY_CONFIG"},
		{sync(service.UpstreamModelSyncErrorUpstream, 401), http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_AUTH"},
		{sync(service.UpstreamModelSyncErrorUpstream, 403), http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_AUTH"},
		{sync(service.UpstreamModelSyncErrorUpstream, 404), http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_NO_LIST"},
		{sync(service.UpstreamModelSyncErrorUpstream, 502), http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_UPSTREAM"},
		{sync(service.UpstreamModelSyncErrorUpstream, 0), http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_UNREACHABLE"},
		{context.DeadlineExceeded, http.StatusGatewayTimeout, "GATEX_PROVIDER_DISCOVERY_TIMEOUT"},
		{leak, http.StatusBadGateway, "GATEX_PROVIDER_DISCOVERY_UNREACHABLE"},
	} {
		d := newDiscoverFixture(t, true)
		d.f.err = tc.err
		w := d.post(t, allow, newConnection)
		require.Equal(t, tc.status, w.Code, tc.reason)
		r := decodeDiscover(t, w)
		require.Equal(t, tc.reason, r.Reason)
		require.NotEmpty(t, r.Message)
		require.NotContains(t, w.Body.String(), secret, tc.reason)
		require.NotContains(t, w.Body.String(), "10.9.8.7", tc.reason)
	}
}

func TestDiscoverModelsWithoutFetcherIs503(t *testing.T) {
	d := newDiscoverFixture(t, false)
	w := d.post(t, allow, newConnection)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "GATEX_PROVIDER_DISCOVERY_UNAVAILABLE", decodeDiscover(t, w).Reason)
}
