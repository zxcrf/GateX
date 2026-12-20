//go:build unit

package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
)

func shadowStatsTestAPI(rec *autorouter.ShadowRecorder) (*API, *gin.Engine) {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{ShadowStats: rec}}
	r := gin.New()
	r.GET("/shadow-stats", a.getAutoRouterShadowStats)
	r.POST("/shadow-stats/reset", a.resetAutoRouterShadowStats)
	return a, r
}

func seedShadowRecorder() *autorouter.ShadowRecorder {
	rec := autorouter.NewShadowRecorder()
	base := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	rec.Record(autorouter.ShadowSample{Timestamp: base.Add(1 * time.Second), RequestID: "r1", Profile: "auto:coding", RequestedModel: "auto:coding", Tier: "eco", SuggestedModel: "gpt-4o-mini", ActualModel: "gpt-4o", Reason: "heuristic:simple", LatencyMS: 1})
	rec.Record(autorouter.ShadowSample{Timestamp: base.Add(2 * time.Second), RequestID: "r2", Profile: "auto:coding", RequestedModel: "auto:coding", Tier: "balanced", SuggestedModel: "claude-sonnet-4", ActualModel: "gpt-4o", Reason: "heuristic:medium", DegradedReason: "classifier_timeout", LatencyMS: 2})
	rec.Record(autorouter.ShadowSample{Timestamp: base.Add(3 * time.Second), RequestID: "r3", Profile: "auto:eco", RequestedModel: "auto:eco", Tier: "eco", SuggestedModel: "gpt-4o-mini", ActualModel: "gpt-4o", Reason: "explicit_tier", LatencyMS: 3})
	return rec
}

func TestAutoRouterShadowStatsGet(t *testing.T) {
	rec := seedShadowRecorder()
	_, r := shadowStatsTestAPI(rec)

	code, env := serveJSON(t, r, "GET", "/shadow-stats", "")
	require.Equal(t, http.StatusOK, code)
	var got autorouter.ShadowStats
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, autorouter.ShadowScope, got.Scope)
	require.Equal(t, autorouter.ShadowCapacity, got.Capacity)
	require.NotEmpty(t, got.StartedAt)
	require.Equal(t, 3, got.Summary.Total)
	require.Equal(t, 3, got.Summary.Buffered)
	require.Equal(t, 2.0, got.Summary.AvgLatencyMS)
	require.Equal(t, 1, got.Summary.DegradedCount)
	require.Equal(t, "2026-12-20T07:00:03Z", got.Summary.LastSeenAt)
	require.Equal(t, map[string]int{"eco": 2, "balanced": 1, "quality": 0}, got.Summary.TierCounts)
	require.Equal(t, []autorouter.ShadowModelCount{{Model: "gpt-4o-mini", Count: 2}, {Model: "claude-sonnet-4", Count: 1}}, got.Summary.SuggestedModels)
	require.Equal(t, []autorouter.ShadowModelCount{{Model: "gpt-4o", Count: 3}}, got.Summary.FallbackModels)
	require.Len(t, got.Profiles, 2)
	require.Equal(t, "auto:coding", got.Profiles[0].Profile)
	require.Equal(t, 2, got.Profiles[0].Total)
	require.Equal(t, "auto:eco", got.Profiles[1].Profile)
	require.Equal(t, 1, got.Profiles[1].Total)
	require.Len(t, got.Recent, 3)
	require.Equal(t, "r3", got.Recent[0].RequestID)
	require.Equal(t, "r2", got.Recent[1].RequestID)
	require.Equal(t, "r1", got.Recent[2].RequestID)
}

func TestAutoRouterShadowStatsProfileFilter(t *testing.T) {
	rec := seedShadowRecorder()
	_, r := shadowStatsTestAPI(rec)

	code, env := serveJSON(t, r, "GET", "/shadow-stats?profile=auto:eco", "")
	require.Equal(t, http.StatusOK, code)
	var got autorouter.ShadowStats
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, 1, got.Summary.Total)
	require.Equal(t, 1, got.Summary.Buffered)
	require.Equal(t, 0, got.Summary.DegradedCount)
	require.Equal(t, "2026-12-20T07:00:03Z", got.Summary.LastSeenAt)
	require.Len(t, got.Recent, 1)
	require.Equal(t, "auto:eco", got.Recent[0].Profile)
	require.Len(t, got.Profiles, 2, "the profile list stays complete for the filter dropdown")

	code, env = serveJSON(t, r, "GET", "/shadow-stats?profile=auto:unknown", "")
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, 0, got.Summary.Total)
	require.Empty(t, got.Recent)
	require.Empty(t, got.Summary.LastSeenAt)
}

func TestAutoRouterShadowStatsLimitBoundaries(t *testing.T) {
	rec := autorouter.NewShadowRecorder()
	base := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	for i := 1; i <= 105; i++ {
		rec.Record(autorouter.ShadowSample{
			Timestamp: base.Add(time.Duration(i) * time.Second),
			RequestID: fmt.Sprintf("r%d", i),
			Profile:   "auto:coding",
			Tier:      "eco",
			LatencyMS: 1,
		})
	}
	_, r := shadowStatsTestAPI(rec)

	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", 20},
		{"?limit=0", 20},
		{"?limit=-1", 20},
		{"?limit=5", 5},
		{"?limit=101", 100},
	} {
		code, env := serveJSON(t, r, "GET", "/shadow-stats"+tc.query, "")
		require.Equal(t, http.StatusOK, code, tc.query)
		var got autorouter.ShadowStats
		require.NoError(t, json.Unmarshal(env.Data, &got))
		require.Len(t, got.Recent, tc.want, tc.query)
	}

	for _, query := range []string{"?limit=abc", "?limit=1.5", "?limit="} {
		code, _ := serveJSON(t, r, "GET", "/shadow-stats"+query, "")
		require.Equal(t, http.StatusBadRequest, code, query)
	}
}

func TestAutoRouterShadowStatsReset(t *testing.T) {
	rec := seedShadowRecorder()
	_, r := shadowStatsTestAPI(rec)

	code, env := serveJSON(t, r, "POST", "/shadow-stats/reset", "")
	require.Equal(t, http.StatusOK, code)
	var reset struct {
		OK      bool   `json:"ok"`
		ResetAt string `json:"reset_at"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &reset))
	require.True(t, reset.OK)
	require.NotEmpty(t, reset.ResetAt)

	code, env = serveJSON(t, r, "GET", "/shadow-stats", "")
	require.Equal(t, http.StatusOK, code)
	var got autorouter.ShadowStats
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, 0, got.Summary.Total)
	require.Empty(t, got.Recent)
	require.NotEmpty(t, got.StartedAt)

	// A per-profile reset clears only that profile.
	rec = seedShadowRecorder()
	_, r = shadowStatsTestAPI(rec)
	code, _ = serveJSON(t, r, "POST", "/shadow-stats/reset", `{"profile":"auto:eco"}`)
	require.Equal(t, http.StatusOK, code)
	code, env = serveJSON(t, r, "GET", "/shadow-stats", "")
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, 2, got.Summary.Total)
	require.Len(t, got.Profiles, 1)
	require.Equal(t, "auto:coding", got.Profiles[0].Profile)

	code, _ = serveJSON(t, r, "POST", "/shadow-stats/reset", `{"bogus":1}`)
	require.Equal(t, http.StatusBadRequest, code)
}

func TestAutoRouterShadowStatsResetAuditAction(t *testing.T) {
	rec := seedShadowRecorder()
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{ShadowStats: rec}}
	var gotAction string
	r := gin.New()
	r.POST("/shadow-stats/reset", func(c *gin.Context) {
		c.Next()
		gotAction = c.GetString("audit_action")
	}, a.resetAutoRouterShadowStats)

	code, _ := serveJSON(t, r, "POST", "/shadow-stats/reset", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, AuditActionAutoRouterShadowStatsReset, gotAction)
	require.Equal(t, "gatex.auto_router.shadow_stats.reset", gotAction)
}
