//go:build integration

package gatex_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type recordSummary struct {
	Requests          int64    `json:"requests"`
	TotalTokens       int64    `json:"total_tokens"`
	ActualCost        float64  `json:"actual_cost"`
	AverageDurationMs *float64 `json:"average_duration_ms"`
}

func (u *usageEnv) summary(s *session, path, query string) (recordSummary, *reply) {
	u.t.Helper()
	r := u.do("GET", fmt.Sprintf("%s%s?%s&%s", base, path, u.rng, query), s.jwt, nil)
	require.Equal(u.t, 200, r.Status, r.raw)
	var out recordSummary
	r.into(u.t, &out)
	return out, r
}

// TestUsageRecordsSummaryOverHTTP: the 调用明细 cards (GET .../usage-records/summary)
// total exactly the rows the list returns for the same query, in every scope
// and under every filter, and reach no further than the list does.
func TestUsageRecordsSummaryOverHTTP(t *testing.T) {
	u := newUsageEnv(t)
	// seed: input = tokens, output = tokens/10, actual cost = cost, duration 1234 ms
	u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	b2 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)
	// one row with cache tokens and no duration: the cache counts as input, the
	// average leaves the row out
	_, err := u.db.Exec(`UPDATE usage_logs SET cache_read_tokens = 40, cache_creation_tokens = 2, duration_ms = NULL WHERE id = $1`, b2)
	require.NoError(t, err)

	team := func(id int64) string { return fmt.Sprintf("/team/teams/%d/usage-records/summary", id) }

	// The team admin's team: alice 100+10, bob 200+20 and 50+5+42; dave only with 含下级.
	s, raw := u.summary(u.as, team(u.alpha), "")
	require.Equal(t, recordSummary{Requests: 3, TotalTokens: 110 + 220 + 97, ActualCost: 1.75, AverageDurationMs: ptrF(1234)}, s)
	noForbidden(t, raw.raw, "the summary")
	s, _ = u.summary(u.as, team(u.alpha), "subtree=1")
	require.EqualValues(t, 4, s.Requests)
	require.EqualValues(t, 110+220+97+33, s.TotalTokens)
	require.InDelta(t, 2.0, s.ActualCost, 1e-9)

	// Every filter of the list narrows the summary the same way.
	for query, want := range map[string]int64{
		"subtree=1&model=gpt-y":                                 2,
		fmt.Sprintf("subtree=1&member_id=%d", u.bob.MemberID):   2,
		fmt.Sprintf("subtree=1&member_id=%d", u.carol.MemberID): 0,
		"subtree=1&billing_type=1":                              0,
		"subtree=1&request_id=req-2":                            1,
		"subtree=1&stream=false":                                0,
	} {
		got, _ := u.summary(u.as, team(u.alpha), query)
		require.Equal(t, want, got.Requests, query)
		list, _ := u.records(u.as, u.alpha, query)
		require.Len(t, list.Items, int(want), query)
	}
	none, _ := u.summary(u.as, team(u.alpha), "model=nothing-here")
	require.Equal(t, recordSummary{}, none)

	// A member has no team list and no team summary; another team is not found.
	r := u.do("GET", fmt.Sprintf("%s%s?%s", base, team(u.alpha), u.rng), u.bs.jwt, nil)
	require.Equal(t, 403, r.Status, r.raw)
	r = u.do("GET", fmt.Sprintf("%s%s?%s", base, team(u.beta), u.rng), u.as.jwt, nil)
	require.Equal(t, 404, r.Status, r.raw)
	// The range is required, like the list's.
	r = u.do("GET", base+team(u.alpha), u.as.jwt, nil)
	require.Equal(t, 400, r.Status, r.raw)

	// The platform: every row, and its own filters.
	all, _ := u.summary(u.adm, "/admin/usage-records/summary", "")
	require.EqualValues(t, 5, all.Requests)
	require.InDelta(t, 11.0, all.ActualCost, 1e-9)
	byTeam, _ := u.summary(u.adm, "/admin/usage-records/summary", fmt.Sprintf("team_id=%d&subtree=1", u.alpha))
	require.EqualValues(t, 4, byTeam.Requests)
	byUser, _ := u.summary(u.adm, "/admin/usage-records/summary", fmt.Sprintf("user_id=%d", u.carol.NativeUserID))
	require.Equal(t, recordSummary{Requests: 1, TotalTokens: 1100, ActualCost: 9, AverageDurationMs: ptrF(1234)}, byUser)
	r = u.do("GET", base+"/admin/usage-records/summary?"+u.rng, u.as.jwt, nil)
	require.Equal(t, 403, r.Status, r.raw)
}

func ptrF(v float64) *float64 { return &v }
