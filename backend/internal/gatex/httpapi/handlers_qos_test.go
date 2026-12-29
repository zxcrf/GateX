//go:build unit

package httpapi

import (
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

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

func TestQoSErrorMappingAndInputPayload(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		reason string
	}{
		{"queue not found", qos.ErrQueueNotFound, http.StatusNotFound, "GATEX_QOS_QUEUE_NOT_FOUND"},
		{"queue code taken", qos.ErrQueueCodeTaken, http.StatusConflict, "GATEX_QOS_QUEUE_CODE_TAKEN"},
		{"queue name taken", qos.ErrQueueNameTaken, http.StatusConflict, "GATEX_QOS_QUEUE_NAME_TAKEN"},
		{"default queue locked", qos.ErrDefaultQueueLocked, http.StatusConflict, "GATEX_QOS_DEFAULT_QUEUE_LOCKED"},
		{"min pct exceeded", qos.ErrMinPctExceeded, http.StatusConflict, "GATEX_QOS_MIN_PCT_EXCEEDED"},
		{"template not found", qos.ErrTemplateNotFound, http.StatusNotFound, "GATEX_QOS_TEMPLATE_NOT_FOUND"},
		{"template code taken", qos.ErrTemplateCodeTaken, http.StatusConflict, "GATEX_QOS_TEMPLATE_CODE_TAKEN"},
		{"template name taken", qos.ErrTemplateNameTaken, http.StatusConflict, "GATEX_QOS_TEMPLATE_NAME_TAKEN"},
		{"policy not found", qos.ErrPolicyNotFound, http.StatusNotFound, "GATEX_QOS_POLICY_NOT_FOUND"},
		{"user not found", qos.ErrUserNotFound, http.StatusNotFound, "GATEX_QOS_USER_NOT_FOUND"},
		{"api key not found", qos.ErrAPIKeyNotFound, http.StatusNotFound, "GATEX_QOS_API_KEY_NOT_FOUND"},
		{"model not found", qos.ErrModelNotFound, http.StatusNotFound, "GATEX_QOS_MODEL_NOT_FOUND"},
		{"model changed", qos.ErrModelChanged, http.StatusConflict, "GATEX_QOS_MODEL_CHANGED"},
		{"fallback source unlimited", qos.ErrFallbackSourceUnlimited, http.StatusConflict, "GATEX_QOS_FALLBACK_SOURCE_UNLIMITED"},
		{"invalid input", &qos.InputError{Field: "priority", Reason: "must be between 1 and 4"}, http.StatusBadRequest, "GATEX_QOS_INVALID_INPUT"},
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
	c.Request = httptest.NewRequest(http.MethodPost, "/admin/qos/queues", nil)
	qosFail(c, &qos.InputError{Field: "max_wait_seconds", Reason: "must be a positive integer (>= 1)"})
	require.Equal(t, http.StatusBadRequest, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "GATEX_QOS_INVALID_INPUT", body.Reason)
	dataMap, ok := body.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, "max_wait_seconds", dataMap["field"])
	require.Equal(t, "must be a positive integer (>= 1)", dataMap["reason"])
}

func TestQoSEndpointsValidationAndTeamIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Nil QoS omits routes cleanly.
	rNil := gin.New()
	(&API{d: Deps{QoS: nil}}).registerQoS(rNil.Group("/admin"), rNil.Group("/team"))
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, httptest.NewRequest(http.MethodGet, "/admin/qos/queues", nil))
	require.Equal(t, http.StatusNotFound, wNil.Code)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	svc := qos.New(db, nil, qos.Options{})
	now := time.Now().UTC().Truncate(time.Second)

	api := &API{d: Deps{QoS: svc, RoutingHealthDropped: func() int64 { return 7 }}}
	router := gin.New()
	var injectedScope Scope
	router.Use(func(c *gin.Context) {
		c.Set(string(keyScope), injectedScope)
		c.Next()
	})
	api.registerQoS(router.Group("/admin"), router.Group("/team"))

	// 1. GET /admin/qos/metrics serializes empty arrays rather than null, and exposes runtime_goroutines & health_dropped_samples.
	wMet := httptest.NewRecorder()
	router.ServeHTTP(wMet, httptest.NewRequest(http.MethodGet, "/admin/qos/metrics", nil))
	require.Equal(t, http.StatusOK, wMet.Code)
	require.Contains(t, wMet.Body.String(), `"models":[]`)
	require.Contains(t, wMet.Body.String(), `"health_dropped_samples":7`)
	var metResp struct {
		Data qos.MetricsSnapshot `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wMet.Body.Bytes(), &metResp))
	require.Greater(t, metResp.Data.RuntimeGoroutines, 0)
	require.Equal(t, int64(7), metResp.Data.HealthDroppedSamples)

	// 2. PATCH /admin/qos/queues/:id/status missing required enabled bool -> 400.
	reqBadStatus := httptest.NewRequest(http.MethodPatch, "/admin/qos/queues/1/status", strings.NewReader(`{}`))
	reqBadStatus.Header.Set("Content-Type", "application/json")
	wBadStatus := httptest.NewRecorder()
	router.ServeHTTP(wBadStatus, reqBadStatus)
	require.Equal(t, http.StatusBadRequest, wBadStatus.Code)

	// 3. PATCH /admin/users/:id/vip updates VIP status.
	mock.ExpectQuery(`UPDATE gatex_users`).WithArgs(int64(9), true).WillReturnRows(
		sqlmock.NewRows([]string{"id", "is_vip", "vip_granted_at"}).AddRow(int64(9), true, now),
	)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT global_mode FROM gatex_qos_settings`).WillReturnRows(sqlmock.NewRows([]string{"global_mode"}).AddRow(qos.ModeOff))
	mock.ExpectQuery(`SELECT id, code, name`).WillReturnRows(sqlmock.NewRows([]string{
		"id", "code", "name", "description", "template_id",
		"priority", "max_wait_seconds", "overflow_mode", "min_pct", "max_pct", "hard_reserve",
		"per_key_max", "per_user_max", "wait_depth_mode", "wait_depth_value", "group_tag", "routing_policy_id",
		"profile_isl", "profile_osl", "profile_cache_hit_pct", "billing_multiplier", "enabled", "is_default",
		"created_at", "updated_at",
	}))
	mock.ExpectQuery(`SELECT id FROM gatex_users`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT native_user_id, gatex_user_id, team_id FROM gatex_members`).WillReturnRows(sqlmock.NewRows([]string{"native_user_id", "gatex_user_id", "team_id"}))
	mock.ExpectQuery(`SELECT api_key_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "queue_id", "is_vip", "per_key_max_override", "routing_policy_id"}))
	mock.ExpectQuery(`SELECT gatex_user_id, queue_id FROM gatex_user_qos_bindings`).WillReturnRows(sqlmock.NewRows([]string{"gatex_user_id", "queue_id"}))
	mock.ExpectQuery(`SELECT id, code, status, capped_cm`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "status", "capped_cm", "qos_mode", "qos_override_enabled", "row_version", "published_version_id"}))
	mock.ExpectQuery(`SELECT model_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"model_id", "queue_id", "min_pct", "max_pct", "wait_depth_mode", "wait_depth_value"}))
	mock.ExpectQuery(`SELECT id, code, name, sensitive_hard_filter_enabled`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "name", "sensitive_hard_filter_enabled", "vip_fast_tier_enabled", "vip_fast_tier_action", "is_default"}))
	mock.ExpectCommit()

	reqVIP := httptest.NewRequest(http.MethodPatch, "/admin/users/9/vip", strings.NewReader(`{"is_vip":true}`))
	reqVIP.Header.Set("Content-Type", "application/json")
	wVIP := httptest.NewRecorder()
	router.ServeHTTP(wVIP, reqVIP)
	require.Equal(t, http.StatusOK, wVIP.Code)
	require.Contains(t, wVIP.Body.String(), `"is_vip":true`)

	// 4. GET /admin/qos/keys validates unbound flag and assignable_for_queue_id.
	wBadKeyFilter := httptest.NewRecorder()
	router.ServeHTTP(wBadKeyFilter, httptest.NewRequest(http.MethodGet, "/admin/qos/keys?unbound=maybe", nil))
	require.Equal(t, http.StatusBadRequest, wBadKeyFilter.Code)
	wBadAssign := httptest.NewRecorder()
	router.ServeHTTP(wBadAssign, httptest.NewRequest(http.MethodGet, "/admin/qos/keys?assignable_for_queue_id=abc", nil))
	require.Equal(t, http.StatusBadRequest, wBadAssign.Code)

	// 4b. GET /admin/qos/users validates unbound flag, assignable_for_queue_id, and team-name search.
	wBadUserFilter := httptest.NewRecorder()
	router.ServeHTTP(wBadUserFilter, httptest.NewRequest(http.MethodGet, "/admin/qos/users?unbound=nope", nil))
	require.Equal(t, http.StatusBadRequest, wBadUserFilter.Code)
	wBadUserAssign := httptest.NewRecorder()
	router.ServeHTTP(wBadUserAssign, httptest.NewRequest(http.MethodGet, "/admin/qos/users?assignable_for_queue_id=abc", nil))
	require.Equal(t, http.StatusBadRequest, wBadUserAssign.Code)

	mock.ExpectQuery(`SELECT COUNT\(\*\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT u\.id, u\.email, u\.display_name`).WillReturnRows(
		sqlmock.NewRows([]string{"id", "email", "display_name", "status", "is_vip", "teams", "key_count", "qid", "qcode", "qname", "is_default"}).
			AddRow(int64(9), "alice@example.com", "Alice", "active", true, `{Team A}`, 2, int64(3), "realtime", "实时生产", false),
	)
	wUsersOK := httptest.NewRecorder()
	router.ServeHTTP(wUsersOK, httptest.NewRequest(http.MethodGet, "/admin/qos/users?queue_id=3&page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, wUsersOK.Code)
	require.Contains(t, wUsersOK.Body.String(), `"alice@example.com"`)
	require.Contains(t, wUsersOK.Body.String(), `"key_count":2`)

	mock.ExpectQuery(`SELECT COUNT\(\*\).*ub\.queue_id <> \$1.*EXISTS \(SELECT 1 FROM gatex_members m JOIN gatex_teams t`).
		WithArgs(int64(3), "%team%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT u\.id, u\.email, u\.display_name.*ub\.queue_id <> \$1.*EXISTS \(SELECT 1 FROM gatex_members m JOIN gatex_teams t`).
		WithArgs(int64(3), "%team%", 20, 0).
		WillReturnRows(
			sqlmock.NewRows([]string{"id", "email", "display_name", "status", "is_vip", "teams", "key_count", "qid", "qcode", "qname", "is_default"}).
				AddRow(int64(11), "bob@example.com", "Bob", "active", false, `{Team B}`, 1, int64(1), "default", "default 默认队列", true),
		)
	wUsersAssign := httptest.NewRecorder()
	router.ServeHTTP(wUsersAssign, httptest.NewRequest(http.MethodGet, "/admin/qos/users?assignable_for_queue_id=3&search=team&page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, wUsersAssign.Code)
	require.Contains(t, wUsersAssign.Body.String(), `"bob@example.com"`)

	// 4c. POST /admin/qos/queues/:id/users and DELETE /admin/qos/queues/:id/users/:user_id
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT enabled FROM gatex_qos_queues`).WithArgs(int64(3)).WillReturnRows(sqlmock.NewRows([]string{"enabled"}).AddRow(true))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM gatex_users`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(`INSERT INTO gatex_user_qos_bindings`).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT global_mode FROM gatex_qos_settings`).WillReturnRows(sqlmock.NewRows([]string{"global_mode"}).AddRow(qos.ModeOff))
	mock.ExpectQuery(`SELECT id, code, name`).WillReturnRows(sqlmock.NewRows([]string{
		"id", "code", "name", "description", "template_id",
		"priority", "max_wait_seconds", "overflow_mode", "min_pct", "max_pct", "hard_reserve",
		"per_key_max", "per_user_max", "wait_depth_mode", "wait_depth_value", "group_tag", "routing_policy_id",
		"profile_isl", "profile_osl", "profile_cache_hit_pct", "billing_multiplier", "enabled", "is_default",
		"created_at", "updated_at",
	}))
	mock.ExpectQuery(`SELECT id FROM gatex_users`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT native_user_id, gatex_user_id, team_id FROM gatex_members`).WillReturnRows(sqlmock.NewRows([]string{"native_user_id", "gatex_user_id", "team_id"}))
	mock.ExpectQuery(`SELECT api_key_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "queue_id", "is_vip", "per_key_max_override", "routing_policy_id"}))
	mock.ExpectQuery(`SELECT gatex_user_id, queue_id FROM gatex_user_qos_bindings`).WillReturnRows(sqlmock.NewRows([]string{"gatex_user_id", "queue_id"}))
	mock.ExpectQuery(`SELECT id, code, status, capped_cm`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "status", "capped_cm", "qos_mode", "qos_override_enabled", "row_version", "published_version_id"}))
	mock.ExpectQuery(`SELECT model_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"model_id", "queue_id", "min_pct", "max_pct", "wait_depth_mode", "wait_depth_value"}))
	mock.ExpectQuery(`SELECT id, code, name, sensitive_hard_filter_enabled`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "name", "sensitive_hard_filter_enabled", "vip_fast_tier_enabled", "vip_fast_tier_action", "is_default"}))
	mock.ExpectCommit()

	reqBindUsers := httptest.NewRequest(http.MethodPost, "/admin/qos/queues/3/users", strings.NewReader(`{"user_ids":[9],"mode":"add"}`))
	reqBindUsers.Header.Set("Content-Type", "application/json")
	wBindUsers := httptest.NewRecorder()
	router.ServeHTTP(wBindUsers, reqBindUsers)
	require.Equal(t, http.StatusOK, wBindUsers.Code)
	require.Contains(t, wBindUsers.Body.String(), `"bound":true`)

	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM gatex_qos_queues`).WithArgs(int64(3)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`UPDATE gatex_user_qos_bindings`).WithArgs(int64(9), int64(3), nil).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT global_mode FROM gatex_qos_settings`).WillReturnRows(sqlmock.NewRows([]string{"global_mode"}).AddRow(qos.ModeOff))
	mock.ExpectQuery(`SELECT id, code, name`).WillReturnRows(sqlmock.NewRows([]string{
		"id", "code", "name", "description", "template_id",
		"priority", "max_wait_seconds", "overflow_mode", "min_pct", "max_pct", "hard_reserve",
		"per_key_max", "per_user_max", "wait_depth_mode", "wait_depth_value", "group_tag", "routing_policy_id",
		"profile_isl", "profile_osl", "profile_cache_hit_pct", "billing_multiplier", "enabled", "is_default",
		"created_at", "updated_at",
	}))
	mock.ExpectQuery(`SELECT id FROM gatex_users`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT native_user_id, gatex_user_id, team_id FROM gatex_members`).WillReturnRows(sqlmock.NewRows([]string{"native_user_id", "gatex_user_id", "team_id"}))
	mock.ExpectQuery(`SELECT api_key_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "queue_id", "is_vip", "per_key_max_override", "routing_policy_id"}))
	mock.ExpectQuery(`SELECT gatex_user_id, queue_id FROM gatex_user_qos_bindings`).WillReturnRows(sqlmock.NewRows([]string{"gatex_user_id", "queue_id"}))
	mock.ExpectQuery(`SELECT id, code, status, capped_cm`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "status", "capped_cm", "qos_mode", "qos_override_enabled", "row_version", "published_version_id"}))
	mock.ExpectQuery(`SELECT model_id, queue_id`).WillReturnRows(sqlmock.NewRows([]string{"model_id", "queue_id", "min_pct", "max_pct", "wait_depth_mode", "wait_depth_value"}))
	mock.ExpectQuery(`SELECT id, code, name, sensitive_hard_filter_enabled`).WillReturnRows(sqlmock.NewRows([]string{"id", "code", "name", "sensitive_hard_filter_enabled", "vip_fast_tier_enabled", "vip_fast_tier_action", "is_default"}))
	mock.ExpectCommit()

	wUnbindUser := httptest.NewRecorder()
	router.ServeHTTP(wUnbindUser, httptest.NewRequest(http.MethodDelete, "/admin/qos/queues/3/users/9", nil))
	require.Equal(t, http.StatusOK, wUnbindUser.Code)
	require.Contains(t, wUnbindUser.Body.String(), `"unbound":true`)

	// 5. GET /team/qos/summary rejects missing Detail (403), and scopes strictly to Scope.Detail.Team.ID even if ?team_id=999 is passed!
	injectedScope = Scope{}
	wTeamDeny := httptest.NewRecorder()
	router.ServeHTTP(wTeamDeny, httptest.NewRequest(http.MethodGet, "/team/qos/summary", nil))
	require.Equal(t, http.StatusForbidden, wTeamDeny.Code)

	injectedScope = Scope{
		Detail: &domain.MemberDetail{
			Member: domain.Member{ID: 7, NativeUserID: 70},
			Team:   domain.Team{ID: 42, Code: "team-a", Name: "Team A"},
		},
	}
	mock.ExpectQuery(`FROM api_keys k`).WithArgs(int64(42)).WillReturnRows(
		sqlmock.NewRows([]string{"id", "name", "masked", "status", "qid", "qcode", "qname", "priority", "is_default", "is_vip", "per_key_max", "per_user_max"}).
			AddRow(int64(501), "k-team-a", "sk-***a1", "active", int64(1), "default", "default 默认队列", 3, true, false, 0, 0),
	)
	wTeamOK := httptest.NewRecorder()
	router.ServeHTTP(wTeamOK, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/team/qos/summary?team_id=%d", 999), nil))
	require.Equal(t, http.StatusOK, wTeamOK.Code)
	require.Contains(t, wTeamOK.Body.String(), `"team_id":42`)
	require.Contains(t, wTeamOK.Body.String(), `"k-team-a"`)

	// 6. POST /admin/qos/queues rejects max_wait_seconds > 300 and oversized group_tag.
	reqWait301 := httptest.NewRequest(http.MethodPost, "/admin/qos/queues", strings.NewReader(`{"code":"q301","name":"q301","priority":2,"max_wait_seconds":301,"overflow_mode":"retry_pool","min_pct":0,"max_pct":50}`))
	reqWait301.Header.Set("Content-Type", "application/json")
	wWait301 := httptest.NewRecorder()
	router.ServeHTTP(wWait301, reqWait301)
	require.Equal(t, http.StatusBadRequest, wWait301.Code)

	reqLongTag := httptest.NewRequest(http.MethodPost, "/admin/qos/queues", strings.NewReader(`{"code":"qtag","name":"qtag","priority":2,"max_wait_seconds":10,"overflow_mode":"retry_pool","min_pct":0,"max_pct":50,"group_tag":"`+strings.Repeat("a", 65)+`"}`))
	reqLongTag.Header.Set("Content-Type", "application/json")
	wLongTag := httptest.NewRecorder()
	router.ServeHTTP(wLongTag, reqLongTag)
	require.Equal(t, http.StatusBadRequest, wLongTag.Code)

	require.NoError(t, mock.ExpectationsWereMet())
}
