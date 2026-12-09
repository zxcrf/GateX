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

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestRoutingErrorMappingAndPayloads(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		reason string
	}{
		{"policy not found", routing.ErrPolicyNotFound, http.StatusNotFound, "GATEX_ROUTING_POLICY_NOT_FOUND"},
		{"policy code taken", routing.ErrPolicyCodeTaken, http.StatusConflict, "GATEX_ROUTING_POLICY_CODE_TAKEN"},
		{"policy name taken", routing.ErrPolicyNameTaken, http.StatusConflict, "GATEX_ROUTING_POLICY_NAME_TAKEN"},
		{"policy in use", &routing.InUseError{PolicyID: 9, Refs: []routing.PolicyRef{{Kind: "queue", ID: 3, Code: "realtime", Name: "实时队列"}}}, http.StatusConflict, "GATEX_ROUTING_POLICY_IN_USE"},
		{"policy builtin locked", routing.ErrPolicyBuiltinLocked, http.StatusConflict, "GATEX_ROUTING_POLICY_BUILTIN_LOCKED"},
		{"default cannot disable", routing.ErrDefaultCannotDisable, http.StatusConflict, "GATEX_ROUTING_DEFAULT_CANNOT_DISABLE"},
		{"routing invalid input", &routing.InputError{Field: "code", Reason: "invalid format"}, http.StatusBadRequest, "GATEX_INVALID_INPUT"},
		{"catalog fallback target invalid", fmt.Errorf("%w: missing", catalog.ErrFallbackTargetInvalid), http.StatusBadRequest, "GATEX_CATALOG_FALLBACK_TARGET_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := MapError(tc.err)
			require.True(t, m.Known)
			require.Equal(t, tc.status, m.Status)
			require.Equal(t, tc.reason, m.Reason)
		})
	}

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodDelete, "/routing-policies/9", nil)
	routingFail(c, &routing.InUseError{PolicyID: 9, Refs: []routing.PolicyRef{{Kind: "queue", ID: 3, Code: "realtime", Name: "实时队列"}}})
	require.Equal(t, http.StatusConflict, w.Code)
	var body struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
		Data   struct {
			PolicyID int64               `json:"policy_id"`
			Refs     []routing.PolicyRef `json:"refs"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, int64(9), body.Data.PolicyID)
	require.Len(t, body.Data.Refs, 1)
	require.Equal(t, "realtime", body.Data.Refs[0].Code)

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/routing-policies", nil)
	routingFail(c2, &routing.InputError{Field: "selection_mode", Reason: "must be one of default, ttft, tpot, weight"})
	require.Equal(t, http.StatusBadRequest, w2.Code)
	var body2 response.Response
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &body2))
	dataMap, ok := body2.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, "selection_mode", dataMap["field"])
}

var routingPolicyColumns = []string{
	"id", "code", "name", "description", "selection_mode", "strategy_params",
	"ttft_p99_fallback_enabled", "model_fallback_enabled", "vip_fast_tier_enabled",
	"sensitive_hard_filter_enabled", "enabled", "is_default", "is_builtin",
	"created_by_member_id", "updated_by_member_id", "created_at", "updated_at",
}

func routingPolicyRow(mockRows *sqlmock.Rows, id int64, code, name, mode string, enabled, isDefault, isBuiltin bool, now time.Time) *sqlmock.Rows {
	return mockRows.AddRow(
		id, code, name, "desc", mode, []byte(`{"tie_epsilon_ratio":0.15,"weight_affinity_tolerance":10,"stale_probe_sec":300,"vip_fast_tier_action":"prefer_only"}`),
		false, true, false, false, enabled, isDefault, isBuiltin,
		int64(1), int64(1), now, now,
	)
}

func TestRoutingPolicyVIPFastTierDefaultsAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	svc := routing.New(db, nil, routing.Options{})
	api := &API{d: Deps{Routing: svc}}
	router := gin.New()
	api.registerRouting(router.Group("/admin"))

	now := time.Now().UTC().Truncate(time.Second)

	// 1. Omitting vip_fast_tier_enabled defaults to false and vip_fast_tier_action normalizes to prefer_only.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO gatex_routing_policies`).WithArgs(
		"vip-default-off",
		"默认关闭高速筛选",
		"",
		routing.ModeDefault,
		sqlmock.AnyArg(),
		false, // ttft_p99_fallback_enabled
		true,  // model_fallback_enabled
		false, // vip_fast_tier_enabled defaults to false
		false, // sensitive_hard_filter_enabled
		true,  // enabled
		false, // is_default
		nil,   // actorMemberID
	).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 10, "vip-default-off", "默认关闭高速筛选", routing.ModeDefault, true, false, false, now),
	)
	mock.ExpectCommit()

	reqDef := httptest.NewRequest(http.MethodPost, "/admin/routing-policies", strings.NewReader(`{"code":"vip-default-off","name":"默认关闭高速筛选"}`))
	reqDef.Header.Set("Content-Type", "application/json")
	wDef := httptest.NewRecorder()
	router.ServeHTTP(wDef, reqDef)
	require.Equal(t, http.StatusCreated, wDef.Code)
	var defResp struct {
		Data routingPolicyDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDef.Body.Bytes(), &defResp))
	require.False(t, defResp.Data.VIPFastTierEnabled)
	require.Equal(t, routing.VIPActionPreferOnly, defResp.Data.StrategyParams.VIPFastTierAction)

	// 2. Round-trip with vip_fast_tier_enabled=true & vip_fast_tier_action=hard_filter.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO gatex_routing_policies`).WithArgs(
		"vip-hard-only",
		"VIP仅高速",
		"",
		routing.ModeDefault,
		sqlmock.AnyArg(),
		false,
		true,
		true,
		false,
		true,
		false,
		nil,
	).WillReturnRows(
		sqlmock.NewRows(routingPolicyColumns).AddRow(
			11, "vip-hard-only", "VIP仅高速", "", routing.ModeDefault,
			[]byte(`{"tie_epsilon_ratio":0.15,"weight_affinity_tolerance":10,"stale_probe_sec":300,"vip_fast_tier_action":"hard_filter"}`),
			false, true, true, false, true, false, false, int64(1), int64(1), now, now,
		),
	)
	mock.ExpectCommit()

	reqHard := httptest.NewRequest(http.MethodPost, "/admin/routing-policies", strings.NewReader(`{"code":"vip-hard-only","name":"VIP仅高速","vip_fast_tier_enabled":true,"strategy_params":{"vip_fast_tier_action":"hard_filter"}}`))
	reqHard.Header.Set("Content-Type", "application/json")
	wHard := httptest.NewRecorder()
	router.ServeHTTP(wHard, reqHard)
	require.Equal(t, http.StatusCreated, wHard.Code)
	var hardResp struct {
		Data routingPolicyDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wHard.Body.Bytes(), &hardResp))
	require.True(t, hardResp.Data.VIPFastTierEnabled)
	require.Equal(t, routing.VIPActionHardFilter, hardResp.Data.StrategyParams.VIPFastTierAction)

	// 3. Invalid vip_fast_tier_action returns 400 GATEX_INVALID_INPUT without touching DB.
	reqBad := httptest.NewRequest(http.MethodPost, "/admin/routing-policies", strings.NewReader(`{"code":"vip-bad","name":"非法动作","strategy_params":{"vip_fast_tier_action":"bogus"}}`))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	router.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	require.Contains(t, wBad.Body.String(), "GATEX_INVALID_INPUT")
	require.Contains(t, wBad.Body.String(), "strategy_params.vip_fast_tier_action")

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRoutingPolicyEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Nil service omits routes cleanly.
	rNil := gin.New()
	(&API{d: Deps{Routing: nil}}).registerRouting(rNil.Group("/admin"))
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, httptest.NewRequest(http.MethodGet, "/admin/routing-policies", nil))
	require.Equal(t, http.StatusNotFound, wNil.Code)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	svc := routing.New(db, nil, routing.Options{})
	svc.SetReferenceChecker(func(_ context.Context, policyID int64) ([]routing.PolicyRef, error) {
		if policyID == 5 {
			return []routing.PolicyRef{{Kind: "queue", ID: 2, Code: "batch", Name: "批量队列"}}, nil
		}
		return nil, nil
	})

	api := &API{d: Deps{Routing: svc}}
	router := gin.New()
	api.registerRouting(router.Group("/admin"))

	now := time.Now().UTC().Truncate(time.Second)

	// 1. List
	mock.ExpectQuery(`SELECT id, code, name`).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 1, "default-affinity", "默认策略", routing.ModeDefault, true, true, true, now),
	)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/routing-policies", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Code int                `json:"code"`
		Data []routingPolicyDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data, 1)
	require.Equal(t, "default-affinity", listResp.Data[0].Code)
	require.NotNil(t, listResp.Data[0].Refs)

	// 2. Create
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO gatex_routing_policies`).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 5, "custom-ttft", "自定义极速", routing.ModeTTFT, true, false, false, now),
	)
	mock.ExpectCommit()

	createBody := `{"code":"custom-ttft","name":"自定义极速","selection_mode":"ttft"}`
	req := httptest.NewRequest(http.MethodPost, "/admin/routing-policies", strings.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	wCreate := httptest.NewRecorder()
	router.ServeHTTP(wCreate, req)
	require.Equal(t, http.StatusCreated, wCreate.Code)

	// 3. Delete in-use returns 409 GATEX_ROUTING_POLICY_IN_USE with refs.
	wDel := httptest.NewRecorder()
	router.ServeHTTP(wDel, httptest.NewRequest(http.MethodDelete, "/admin/routing-policies/5", nil))
	require.Equal(t, http.StatusConflict, wDel.Code)
	require.Contains(t, wDel.Body.String(), "GATEX_ROUTING_POLICY_IN_USE")
	require.Contains(t, wDel.Body.String(), `"batch"`)

	// 4. PATCH /status with missing body -> 400.
	reqBad := httptest.NewRequest(http.MethodPatch, "/admin/routing-policies/5/status", strings.NewReader(`{}`))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	router.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 5. PATCH /default succeeds.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id, code, name`).WithArgs(int64(5)).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 5, "custom-ttft", "自定义极速", routing.ModeTTFT, true, false, false, now),
	)
	mock.ExpectExec(`UPDATE gatex_routing_policies SET is_default = FALSE`).WithArgs(int64(5)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`UPDATE gatex_routing_policies SET is_default = TRUE`).WithArgs(int64(5), nil).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 5, "custom-ttft", "自定义极速", routing.ModeTTFT, true, true, false, now),
	)
	mock.ExpectCommit()

	wDef := httptest.NewRecorder()
	router.ServeHTTP(wDef, httptest.NewRequest(http.MethodPatch, "/admin/routing-policies/5/default", nil))
	require.Equal(t, http.StatusOK, wDef.Code)
	require.Contains(t, wDef.Body.String(), `"is_default":true`)

	// 6. PATCH /default on a disabled policy auto-enables and promotes it.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id, code, name`).WithArgs(int64(6)).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 6, "disabled-pol", "停用策略", routing.ModeWeight, false, false, false, now),
	)
	mock.ExpectExec(`UPDATE gatex_routing_policies SET is_default = FALSE`).WithArgs(int64(6)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`UPDATE gatex_routing_policies SET is_default = TRUE`).WithArgs(int64(6), nil).WillReturnRows(
		routingPolicyRow(sqlmock.NewRows(routingPolicyColumns), 6, "disabled-pol", "停用策略", routing.ModeWeight, true, true, false, now),
	)
	mock.ExpectCommit()

	wDefDis := httptest.NewRecorder()
	router.ServeHTTP(wDefDis, httptest.NewRequest(http.MethodPatch, "/admin/routing-policies/6/default", nil))
	require.Equal(t, http.StatusOK, wDefDis.Code)
	require.Contains(t, wDefDis.Body.String(), `"is_default":true`)
	require.Contains(t, wDefDis.Body.String(), `"enabled":true`)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProviderAndCatalogRoutingDTOConversions(t *testing.T) {
	p := &providers.Provider{
		Account: &service.Account{ID: 7, Name: "p1", Platform: "deepseek"},
		Row: &providers.Row{
			AccountID:          7,
			Kind:               providers.KindVendor,
			Vendor:             "deepseek",
			VendorName:         "DeepSeek",
			Region:             providers.RegionExternal,
			PerformanceTier:    providers.TierFast,
			TTFTP99ThresholdMs: 900,
			MaxDataLevel:       2,
		},
		Kind: providers.KindVendor,
	}
	dto := toProvider(p, map[int64]int{7: 4})
	require.Equal(t, 4, dto.CurrentConcurrency)
	require.Equal(t, providers.RegionExternal, dto.Provider.Region)
	require.Equal(t, providers.TierFast, dto.Provider.PerformanceTier)
	require.Equal(t, 900, dto.Provider.TTFTP99ThresholdMs)
	require.Equal(t, 2, dto.Provider.MaxDataLevel)

	// Routing-only providerUpdateReq keeps Credentials=false.
	reg := providers.RegionExternal
	upd := providerUpdateReq{Region: &reg}
	in := upd.input()
	require.False(t, in.Credentials)
	require.NotNil(t, in.Region)
	require.Equal(t, providers.RegionExternal, *in.Region)

	// Catalog model & source DTO fields.
	cm := toCatalogModel(&catalog.Model{
		ID:                 11,
		Code:               "deepseek-r1",
		Platform:           "deepseek",
		Status:             catalog.StatusPublished,
		Access:             catalog.AccessAll,
		CappedCM:           30,
		QoSMode:            catalog.QoSModeShadow,
		QoSOverrideEnabled: true,
		PrimaryCM:          50,
		Passthrough:        false,
		FallbackModels: []catalog.FallbackModelRef{
			{ModelID: 12, Code: "qwen3-32b", DisplayName: "Qwen3", Platform: "openai", Status: catalog.StatusPublished, Priority: 0},
		},
	})
	require.Equal(t, 30, cm.CappedCM)
	require.Equal(t, catalog.QoSModeShadow, cm.QoSMode)
	require.True(t, cm.QoSOverrideEnabled)
	require.Equal(t, 50, cm.PrimaryCM)
	require.Len(t, cm.FallbackModels, 1)
	require.Equal(t, "qwen3-32b", cm.FallbackModels[0].Code)

	ver := toCatalogVersion(&catalog.Version{
		ID: 1,
		Sources: []catalog.Source{
			{AccountID: 7, UpstreamModel: "r1", Enabled: true, SourceRole: catalog.RoleFallback, FallbackPriority: 2, Concurrency: 15},
		},
	})
	require.Len(t, ver.Sources, 1)
	require.Equal(t, catalog.RoleFallback, ver.Sources[0].SourceRole)
	require.Equal(t, 2, ver.Sources[0].FallbackPriority)
	require.Equal(t, 15, ver.Sources[0].Concurrency)
}
