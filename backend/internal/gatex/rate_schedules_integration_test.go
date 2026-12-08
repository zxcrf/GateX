//go:build integration

package gatex_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type schedule struct {
	Name         string `json:"name"`
	Days         []int  `json:"days"`
	Start        string `json:"start"`
	End          string `json:"end"`
	RequestRules []rule `json:"request_rules"`
	TokenRules   []rule `json:"token_rules"`
}

var everyDay = []int{1, 2, 3, 4, 5, 6, 7}

// Scheduled periods (潮汐时段): stored with the policy and its zone, resolved
// per request from the clock. rateClock() is 2023-11-14 22:13:40 UTC, which is
// Wednesday 06:13:40 in Shanghai: inside 06:00-07:00 there, outside it in UTC.
func TestRatePolicySchedules(t *testing.T) {
	r := newRateEnv(t)
	early := schedule{Name: "清晨", Days: everyDay, Start: "06:00", End: "07:00", RequestRules: []rule{{5, 60}}}

	// Validation names the period.
	for _, c := range []struct {
		body gin.H
		msg  string
	}{
		{gin.H{"name": "bad", "schedules": []schedule{early, {Days: everyDay, Start: "25:00", End: "07:00"}}}, "period 2"},
		{gin.H{"name": "bad", "schedules": []schedule{{Start: "06:00", End: "07:00"}}}, "at least one day"},
		{gin.H{"name": "bad", "schedules": []schedule{{Days: []int{8}, Start: "06:00", End: "07:00"}}}, "days"},
		{gin.H{"name": "bad", "schedules": []schedule{{Days: everyDay, Start: "06:00", End: "07:00", RequestRules: []rule{{0, 60}}}}}, "period 1: request limit"},
		{gin.H{"name": "bad", "schedules": []schedule{early}, "timezone": "Local"}, "timezone"},
		{gin.H{"name": "bad", "schedules": []schedule{early}, "timezone": "Mars/Olympus"}, "timezone"},
	} {
		res := r.do("POST", radm+"/rate-policies", r.adm.jwt, c.body)
		require.Equal(t, 400, res.Status, "%v: %s", c.body, res.raw)
		require.Equal(t, "GATEX_RATE_INVALID_POLICY", res.Reason)
		require.Contains(t, res.Msg, c.msg)
	}
	res := r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": "nine", "schedules": make([]schedule, 9)})
	require.Equal(t, 400, res.Status, res.raw)

	// The tidal policy: 2 a minute, 5 a minute in the early-morning period.
	tidal := r.createPolicy(gin.H{"name": "TokenGo", "request_rules": []rule{{2, 60}}, "token_rules": []rule{{5000, 60}},
		"schedules": []schedule{early}, "timezone": "Asia/Shanghai"})
	require.Equal(t, "Asia/Shanghai", tidal.Timezone)
	require.Len(t, tidal.Schedules, 1)
	require.Equal(t, "06:00", tidal.Schedules[0].Start)
	require.Equal(t, []rule{}, tidal.Schedules[0].TokenRules, "an absent list reads as empty")
	require.NotNil(t, tidal.ActiveSchedule)
	require.Equal(t, 0, *tidal.ActiveSchedule, "06:13 in Shanghai")

	// The same period read in UTC is not in force (22:13 there).
	utc := r.createPolicy(gin.H{"name": "utc", "request_rules": []rule{{2, 60}}, "schedules": []schedule{early}, "timezone": "UTC"})
	require.Nil(t, utc.ActiveSchedule)

	// No zone given: the server's zone is stored by name (never "Local").
	dflt := r.createPolicy(gin.H{"name": "dflt", "schedules": []schedule{early}})
	require.NotEmpty(t, dflt.Timezone)
	require.NotEqual(t, "Local", dflt.Timezone)
	var stored string
	require.NoError(t, r.db.QueryRow(`SELECT timezone FROM gatex_rate_policies WHERE id = $1`, dflt.ID).Scan(&stored))
	require.Equal(t, dflt.Timezone, stored)

	// A PUT without schedules (a client that predates them) keeps them and
	// their zone; an empty array removes them.
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, tidal.ID), r.adm.jwt, gin.H{"name": "TokenGo", "request_rules": []rule{{2, 60}}})
	require.Equal(t, 200, res.Status, res.raw)
	var upd ratePolicy
	res.into(t, &upd)
	require.Len(t, upd.Schedules, 1)
	require.Equal(t, "Asia/Shanghai", upd.Timezone)
	require.Empty(t, upd.TokenRules, "the base rules are a full replace as before")

	// Enforcement through the gateway's billing check, on a bound key.
	team := r.createTeam(r.adm, r.adm.teamID, "alpha")
	m := r.createMember(r.adm, team, "tide@example.com", "team_member")
	r.fund(m.NativeUserID)
	key := r.key(m.NativeUserID, "tokengo")
	r.bind("api_key", key, tidal.ID)
	ctx := context.Background()
	billing := r.billing()
	admit := func() error {
		return billing.CheckBillingEligibility(ctx, &service.User{ID: m.NativeUserID}, &service.APIKey{ID: key, UserID: m.NativeUserID}, nil, nil, "")
	}
	for i := 0; i < 5; i++ {
		require.NoError(t, admit(), "period request %d", i+1)
	}
	err := admit()
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	require.Contains(t, err.Error(), "5 per 60s")

	// The effective view shows the period in force and its rules' usage.
	_, k := r.effective(fmt.Sprintf("api_key_id=%d", key))
	require.NotNil(t, k.Policy.ActiveSchedule)
	require.Equal(t, 0, *k.Policy.ActiveSchedule)
	require.Len(t, k.RequestUsage, 1)
	require.Equal(t, int64(5), k.RequestUsage[0].Limit)
	require.Equal(t, int64(5), k.RequestUsage[0].Used)

	// Moving the zone to UTC takes the policy out of the period at once: the
	// base rules apply, and the window already holds 5.
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, tidal.ID), r.adm.jwt, gin.H{"name": "TokenGo",
		"request_rules": []rule{{2, 60}}, "schedules": []schedule{early}, "timezone": "UTC"})
	require.Equal(t, 200, res.Status, res.raw)
	res.into(t, &upd)
	require.Nil(t, upd.ActiveSchedule)
	require.ErrorIs(t, admit(), service.ErrGatexRateLimited)
	_, k = r.effective(fmt.Sprintf("api_key_id=%d", key))
	require.Nil(t, k.Policy.ActiveSchedule)
	require.Equal(t, int64(2), k.RequestUsage[0].Limit)

	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, tidal.ID), r.adm.jwt, gin.H{"name": "TokenGo", "request_rules": []rule{{2, 60}}, "schedules": []schedule{}})
	require.Equal(t, 200, res.Status, res.raw)
	res.into(t, &upd)
	require.Empty(t, upd.Schedules)
	require.NotNil(t, upd.Schedules, "an empty list, not null")

	// A second replica configured with another TZ (its own snapshot, the same
	// database and Redis) reads the stored zone: it is in the period at the
	// same instant and draws on the same budget (5 already used this minute).
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, tidal.ID), r.adm.jwt, gin.H{"name": "TokenGo",
		"request_rules": []rule{{2, 60}}, "schedules": []schedule{early}, "timezone": "Asia/Shanghai"})
	require.Equal(t, 200, res.Status, res.raw)
	other := ratelimit.New(r.svcDB, r.rdb, ratelimit.Options{Now: rateClock, Location: time.UTC})
	t.Cleanup(func() { other.Stop(context.Background()) })
	require.NoError(t, other.Reload(ctx))
	v, err := other.Effective(ctx, ratelimit.TargetAPIKey, key)
	require.NoError(t, err)
	require.Equal(t, 0, v.APIKey.ActiveSchedule)
	require.Equal(t, int64(5), v.APIKey.Request[0].Limit)
	require.Equal(t, int64(5), v.APIKey.Request[0].Used)
	require.ErrorIs(t, other.Admit(ctx, m.NativeUserID, key), service.ErrGatexRateLimited)
	require.ErrorIs(t, admit(), service.ErrGatexRateLimited)
}
