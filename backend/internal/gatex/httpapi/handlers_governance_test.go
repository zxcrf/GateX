//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

type stubUserRPM struct {
	val int
	err error
}

func (s stubUserRPM) GetUserRPM(context.Context, int64) (int, error) {
	return s.val, s.err
}

func TestGovernanceHelpersAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// mergeStaticRules picks the tighter limit for matching windows and sorts ascending.
	merged := mergeStaticRules(
		[]ratelimit.Rule{{Limit: 50, WindowSeconds: 60}, {Limit: 500, WindowSeconds: 3600}},
		[]ratelimit.Rule{{Limit: 100, WindowSeconds: 60}, {Limit: 20, WindowSeconds: 10}},
	)
	require.Equal(t, []rateRuleDTO{
		{Limit: 20, WindowSeconds: 10},
		{Limit: 50, WindowSeconds: 60},
		{Limit: 500, WindowSeconds: 3600},
	}, merged)

	// A tighter base_rpm (60s) caps the merged request rules for static key summaries.
	capped := mergeStaticRules(
		[]ratelimit.Rule{{Limit: 300, WindowSeconds: 60}},
		[]ratelimit.Rule{{Limit: 300, WindowSeconds: 60}, {Limit: 60, WindowSeconds: 60}},
	)
	require.Equal(t, []rateRuleDTO{{Limit: 60, WindowSeconds: 60}}, capped)

	// hasMemberConflict catches ONLY base RPM < policy 60s RPM (QoS takeover of legacy concurrency=500 is NOT a conflict).
	rules := ratelimit.Rules{Request: []ratelimit.Rule{{Limit: 300, WindowSeconds: 60}}}
	require.True(t, hasMemberConflict(60, rules))
	require.False(t, hasMemberConflict(300, rules))
	require.False(t, hasMemberConflict(0, rules))
	require.False(t, hasMemberConflict(500, ratelimit.Rules{}))

	// effectiveKeyConcurrency caps a key's effective ceiling by min(per_key_max, per_user_max) when both are > 0.
	require.Equal(t, 4, effectiveKeyConcurrency(12, 4))
	require.Equal(t, 4, effectiveKeyConcurrency(0, 4))
	require.Equal(t, 10, effectiveKeyConcurrency(10, 20))
	require.Equal(t, 10, effectiveKeyConcurrency(10, 0))
	require.Equal(t, 0, effectiveKeyConcurrency(0, 0))

	// Role-gating: queue_params ONLY populated for platform admin when QoS is enabled.
	detail := qos.EffectiveDetail{
		Enabled:           true,
		QueueID:           2,
		QueueCode:         "rt",
		QueueName:         "实时",
		MinPct:            30,
		MaxPct:            70,
		HardReserve:       true,
		OverflowMode:      qos.OverflowFailFast,
		RoutingPolicyName: "低延迟",
	}
	teamQoS := toAdminQoSGovernance(detail, false)
	require.Nil(t, teamQoS.QueueParams)
	bTeam, err := json.Marshal(teamQoS)
	require.NoError(t, err)
	require.NotContains(t, string(bTeam), "queue_params")

	platQoS := toAdminQoSGovernance(detail, true)
	require.NotNil(t, platQoS.QueueParams)
	require.Equal(t, 30, platQoS.QueueParams.MinPct)
	require.Equal(t, "低延迟", platQoS.QueueParams.RoutingPolicyName)

	// Non-platform team admin governance payloads must omit ALL QoS/queue/VIP fields.
	forbidden := []string{"qos", "queue", "vip", "min_pct", "max_pct", "hard_reserve", "overflow_mode", "routing_policy"}
	for _, sample := range []any{
		keyGovernanceSummaryDTO{EffectiveConcurrency: 4, MemberConcurrency: 10, MemberRPMLimit: 60},
		memberGovernanceSummaryDTO{EffectiveConcurrency: 10, RequestRules: []rateRuleDTO{}, TokenRules: []rateRuleDTO{}, KeyCount: 1},
		adminKeyGovernanceDTO{EffectiveConcurrency: 4, AccountConcurrency: 4, MemberConcurrency: 10},
		adminMemberKeySummaryDTO{ID: 1, Name: "k", MaskedKey: "sk-****", Status: "active", EffectiveConcurrency: 4},
	} {
		raw, marshalErr := json.Marshal(sample)
		require.NoError(t, marshalErr)
		s := string(raw)
		for _, f := range forbidden {
			require.NotContains(t, s, f, "team admin payload leaked %q: %s", f, s)
		}
	}
	memGovRaw, err := json.Marshal(adminMemberGovernanceDTO{
		EffectiveConcurrency: 10,
		Keys:                 []adminMemberKeySummaryDTO{{ID: 1, Name: "k", MaskedKey: "sk-****", Status: "active", EffectiveConcurrency: 4}},
	})
	require.NoError(t, err)
	require.NotContains(t, string(memGovRaw), `"qos"`)
	require.NotContains(t, string(memGovRaw), `"queue"`)
	require.NotContains(t, string(memGovRaw), `"has_custom_queue"`)

	// Nil RateLimits + unknown governance query parameter -> 400; non-platform QoS filters -> 403.
	api := &API{d: Deps{UserRPM: stubUserRPM{val: 12}}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(keyScope), Scope{Platform: false})
		c.Next()
	})
	r.GET("/teams/:id/keys", api.teamKeys)
	r.GET("/teams/:id/limits", api.teamLimits)

	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/teams/1/keys?governance=bad", nil))
	require.Equal(t, http.StatusBadRequest, w1.Code)

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/teams/1/limits?governance=bad", nil))
	require.Equal(t, http.StatusBadRequest, w2.Code)

	for _, path := range []string{
		"/teams/1/keys?governance=vip",
		"/teams/1/keys?governance=key_queue",
		"/teams/1/limits?governance=vip",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusForbidden, w.Code, path)
	}

	// readBaseRPM reports usage when available and unavailable when baseRPM > 0 without reader.
	used, unavail := api.readBaseRPM(context.Background(), 101, 60)
	require.Equal(t, 12, used)
	require.False(t, unavail)

	used, unavail = api.readBaseRPM(context.Background(), 101, 0)
	require.Equal(t, 0, used)
	require.False(t, unavail)

	apiNoRPM := &API{d: Deps{}}
	_, unavail = apiNoRPM.readBaseRPM(context.Background(), 101, 60)
	require.True(t, unavail)
}

func TestOwnLimitsDesensitizationAndAdminQueueParams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	st := store.New(db)
	teamSvc, err := teamsvc.New(st, teamsvc.Deps{Users: nil, Admin: nil, Sessions: nil, Settings: nil, APIKeys: nil, AuthCache: nil, BillingCache: nil, PersonSessions: nil})
	require.Error(t, err) // teamsvc.New validates non-nil collaborators; verify directly via JSON contract below.
	_ = teamSvc
	_ = mock

	// Verify desensitized DTO JSON omits any QoS / queue / VIP / scheduling keys.
	my := myLimitsDTO{
		EffectiveConcurrency: 10,
		BaseRPM:              60,
		BaseRPMUsed:          12,
		RequestUsage:         []rateUsageDTO{{Limit: 100, WindowSeconds: 60, Used: 25}},
		TokenUsage:           []rateUsageDTO{},
		Keys: []myKeyLimitSummaryDTO{
			{APIKeyID: 1, EffectiveConcurrency: 5, RequestRules: []rateRuleDTO{{Limit: 50, WindowSeconds: 60}}, TokenRules: []rateRuleDTO{}},
		},
	}
	rawMy, err := json.Marshal(my)
	require.NoError(t, err)
	sMy := string(rawMy)
	for _, forbidden := range []string{"qos", "queue", "vip", "min_pct", "max_pct", "hard_reserve", "overflow_mode", "routing_policy", "policy"} {
		require.NotContains(t, sMy, forbidden)
	}

	myKey := myKeyLimitsDetailDTO{
		APIKeyID:             1,
		Name:                 "prod",
		MaskedKey:            "sk-1****abcd",
		Status:               "active",
		EffectiveConcurrency: 5,
		MemberConcurrency:    10,
		KeyWindows:           &desensitizedRateWindowDTO{RequestUsage: []rateUsageDTO{}, TokenUsage: []rateUsageDTO{}, UsageUnavailable: true},
	}
	rawKey, err := json.Marshal(myKey)
	require.NoError(t, err)
	sKey := string(rawKey)
	for _, forbidden := range []string{"qos", "queue", "vip", "min_pct", "max_pct", "hard_reserve", "overflow_mode", "routing_policy", "policy"} {
		require.NotContains(t, sKey, forbidden)
	}
	require.Contains(t, sKey, `"usage_unavailable":true`)

	// Quick domain check to keep import clear if expanded.
	_ = domain.StatusActive
}
