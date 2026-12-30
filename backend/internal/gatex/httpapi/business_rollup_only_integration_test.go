//go:build integration

// The rollup-only operations report over HTTP (#197): once the summaries exist,
// the endpoints answer from them alone (usage_logs is wiped between the two
// reads), a period whose first hour has no summary is a legal empty 200, and a
// half-hour time zone is an explicit 400 rather than a silent raw scan.
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// bizHTTPEnv is a throw-away database with one team, one account and the usage
// rows of the two closed hours before now.
type bizHTTPEnv struct {
	db     *testharness.DB
	svc    *usage.Service
	root   *domain.Team
	from   time.Time // first closed hour of the seeded window
	to     time.Time // end of the second closed hour
	router *gin.Engine
	api    *API
}

func newBizHTTPEnv(t *testing.T) *bizHTTPEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testharness.New(t)
	st := store.New(db.DB)
	ctx := context.Background()

	root, err := st.CreateRootTeam(ctx, "Root")
	require.NoError(t, err)

	user := &domain.User{Email: "ann@x.co", PasswordHash: "h"}
	var native int64
	require.NoError(t, st.WithTx(ctx, func(ctx context.Context) error {
		if err := st.CreateUser(ctx, user); err != nil {
			return err
		}
		if err := db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('ann-native@x.co','h') RETURNING id`).Scan(&native); err != nil {
			return err
		}
		return st.CreateMember(ctx, &domain.Member{TeamID: root.ID, GatexUserID: user.ID, NativeUserID: native, Role: domain.RoleTeamMember})
	}))

	var account int64
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acc','anthropic','oauth') RETURNING id`).Scan(&account))
	var key int64
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-ann-abcdefghijklmnopqrstuvwxyz','ann') RETURNING id`, native).Scan(&key))

	now := time.Now()
	h0 := now.UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	rows := []struct {
		at      time.Time
		in, out int
	}{{h0.Add(10 * time.Minute), 100, 20}, {h0.Add(40 * time.Minute), 30, 5}, {h0.Add(65 * time.Minute), 10, 1}}
	for _, r := range rows {
		_, err := db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  actual_cost, total_cost, duration_ms, first_token_ms, stream, created_at)
VALUES ($1,$2,$3,'m-a',$4,$5,0.5,0.5,600,100,true,$6)`, native, key, account, r.in, r.out, r.at)
		require.NoError(t, err)
	}

	engine := rollup.New(db.DB, rollup.Options{Now: time.Now})
	_, err = engine.RebuildHours(ctx, h0, h0.Add(2*time.Hour))
	require.NoError(t, err)

	svc := usage.New(st, nil)
	svc.SetUsageRollupEnabled(true)
	env := &bizHTTPEnv{db: db, svc: svc, root: root, from: h0, to: h0.Add(2 * time.Hour)}
	env.remount()
	return env
}

// remount builds a fresh API (and so a fresh cache) over the same service.
func (e *bizHTTPEnv) remount() {
	e.api = &API{d: Deps{Usage: e.svc}}
	e.router = gin.New()
	g := e.router.Group("/x")
	g.GET("/summary", e.api.businessSummary)
	g.GET("/activity", e.api.businessActivity)
	g.GET("/pivot", e.api.businessPivot)
	g.GET("/pivot/export", e.api.businessPivotExport)
}

// get answers one route and returns the recorder.
func (e *bizHTTPEnv) get(t *testing.T, path, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path+"?"+query, nil)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// windowQuery is the custom window of the seeded data in its own zone.
func (e *bizHTTPEnv) windowQuery() string {
	return fmt.Sprintf("period=custom&timezone=Asia%%2FShanghai&start_time=%s&end_time=%s",
		e.from.Format(time.RFC3339), e.to.Format(time.RFC3339))
}

func decodeSuccess(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.Data
}

func requests(t *testing.T, data map[string]any) int64 {
	t.Helper()
	totals, ok := data["totals"].(map[string]any)
	require.True(t, ok)
	return int64(totals["requests"].(float64))
}

func TestBusinessRollupOnlyHTTP(t *testing.T) {
	e := newBizHTTPEnv(t)

	// The summaries answer, with the three requests of the two closed hours.
	sum := decodeSuccess(t, e.get(t, "/x/summary", e.windowQuery()))
	require.EqualValues(t, 3, requests(t, sum))
	window := sum["window"].(map[string]any)
	require.Equal(t, true, window["rollup_only"])

	activity := decodeSuccess(t, e.get(t, "/x/activity", e.windowQuery()))
	require.NotEmpty(t, activity["daily"])

	pivot := decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+"&dims=model"))
	require.EqualValues(t, 3, requests(t, pivot))

	exp := e.get(t, "/x/pivot/export", e.windowQuery())
	require.Equal(t, http.StatusOK, exp.Code)
	require.Contains(t, exp.Header().Get("Content-Type"), "zip")
	require.NotZero(t, exp.Body.Len())

	// The truth table goes away: the same window is read again from a fresh
	// cache and still answers the same figures, zero errors.
	_, err := e.db.Exec(`DELETE FROM usage_logs`)
	require.NoError(t, err)
	e.remount()

	sum = decodeSuccess(t, e.get(t, "/x/summary", e.windowQuery()))
	require.EqualValues(t, 3, requests(t, sum), "usage_logs was not the source")
	pivot = decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+"&dims=model"))
	require.EqualValues(t, 3, requests(t, pivot))
	exp = e.get(t, "/x/pivot/export", e.windowQuery())
	require.Equal(t, http.StatusOK, exp.Code)
	require.NotZero(t, exp.Body.Len())
}

func TestBusinessRollupOnlyHTTPFirstHourEmpty(t *testing.T) {
	e := newBizHTTPEnv(t)
	// No coverage at all: the watermark is the window's start, so the partial
	// period is a legal empty 200 (not a 400) with the empty state's window.
	_, err := e.db.Exec(`DELETE FROM gatex_usage_rollup_coverage`)
	require.NoError(t, err)

	h := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	query := fmt.Sprintf("period=custom&timezone=Asia%%2FShanghai&start_time=%s&end_time=%s",
		h.Format(time.RFC3339), h.Add(4*time.Hour).Format(time.RFC3339))
	sum := decodeSuccess(t, e.get(t, "/x/summary", query))
	require.Zero(t, requests(t, sum))
	window := sum["window"].(map[string]any)
	start, err := time.Parse(time.RFC3339, window["start"].(string))
	require.NoError(t, err)
	end, err := time.Parse(time.RFC3339, window["effective_end"].(string))
	require.NoError(t, err)
	require.True(t, start.Equal(end), "the first hour is the whole window")

	activity := decodeSuccess(t, e.get(t, "/x/activity", query))
	for _, d := range activity["daily"].([]any) {
		require.Zero(t, d.(map[string]any)["requests"])
	}
	pivot := decodeSuccess(t, e.get(t, "/x/pivot", query+"&dims=model"))
	require.Zero(t, requests(t, pivot))
	exp := e.get(t, "/x/pivot/export", query)
	require.Equal(t, http.StatusOK, exp.Code)
}

func TestBusinessRollupOnlyHTTPHalfHourZoneIsRefused(t *testing.T) {
	e := newBizHTTPEnv(t)
	h := time.Now().UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	query := fmt.Sprintf("period=custom&timezone=Asia%%2FKolkata&start_time=%s&end_time=%s",
		h.Format(time.RFC3339), h.Add(2*time.Hour).Format(time.RFC3339))
	rec := e.get(t, "/x/summary", query)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "GATEX_ROLLUP_WINDOW_UNSUPPORTED")
}
