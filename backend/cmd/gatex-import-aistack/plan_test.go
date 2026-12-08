package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func f(v float64) *float64 { return &v }

func testSource() source {
	keys := []srcKey{
		{ID: "k1", UserID: "u1", Name: "dev", MaskedKey: "sk-tn_···amRc", Status: "active", QuotaCredits: f(1000000), TrafficPolicyID: "p1"},
		{ID: "k2", UserID: "u1", Name: "Plus订阅 dedicated key", MaskedKey: "sk-230…48cc", Status: "active", ProductName: "Plus订阅"},
		{ID: "k3", UserID: "u2", Name: "", MaskedKey: "sk-tn_…Wfrc", Status: "active", TrafficPolicyID: "p2"},
		{ID: "k4", UserID: "u3", Name: "gone", Status: "active"},
		{ID: "k5", UserID: "u2", Name: "off", Status: "disabled"},
	}
	return source{
		Users: []srcUser{
			{ID: "u1", Username: "liyj8", Email: " LiYJ8@Example.com", DisplayName: "李英杰", Status: "active"},
			{ID: "u2", Username: "user_x", Email: "x@example.com", Status: "active"},
			{ID: "u3", Username: "dis", Email: "d@example.com", Status: "disabled"},
			{ID: "u4", Username: "dup", Email: "x@example.com", Status: "active"},
		},
		Wallets: []srcWallet{
			{OwnerType: "personal", OwnerID: "u1", Currency: "CNY", BalanceMinor: 1000},
			{OwnerType: "personal", OwnerID: "u2", Currency: "CNY", BalanceMinor: 1_000_000_001_000},
		},
		Policies: []srcPolicy{
			{ID: "p1", Name: "Tier1", RequestRules: []srcRule{{2000, 60}}, TokenRules: []srcRule{{50000000, 60}}, IsDefault: true},
			{ID: "p2", Name: "Tier2", RequestRules: []srcRule{{5000, 60}}, TokenRules: []srcRule{{100000000, 60}}},
		},
		Keys: keys,
	}
}

func TestBuildPlan(t *testing.T) {
	p, err := buildPlan(testSource(), options{BalanceRate: 1, CreditsPerCNY: 10000, DefaultPolicy: "Tier1"})
	require.NoError(t, err)

	require.Len(t, p.Policies, 2)
	require.True(t, p.Policies[0].IsDefault)
	require.False(t, p.Policies[1].IsDefault)
	require.Equal(t, []Rule{{Limit: 2000, WindowSeconds: 60}}, p.Policies[0].RequestRules)

	// u3 disabled, u4 a duplicate email: two people, sorted by email.
	require.Len(t, p.Users, 2)
	require.Equal(t, "liyj8@example.com", p.Users[0].Email)
	require.Equal(t, "李英杰", p.Users[0].DisplayName)
	require.Equal(t, []float64{10}, p.Users[0].Mint)
	require.Equal(t, "user_x", p.Users[1].DisplayName)
	// 10,000,000,010 CNY: eleven pieces, none above the mint limit.
	require.Len(t, p.Users[1].Mint, 11)
	sum := 0.0
	for _, m := range p.Users[1].Mint {
		require.LessOrEqual(t, m, maxMint)
		sum += m
	}
	require.Equal(t, 10_000_000_010.0, sum)

	// k4 (owner skipped) and k5 (not active) are left out.
	require.Len(t, p.Keys, 3)
	require.Equal(t, 100.0, p.Keys[0].Quota) // 1,000,000 credits = 100 CNY
	require.Equal(t, "Tier1", p.Keys[0].Policy)
	require.Equal(t, "Plus订阅", p.Keys[1].Product)
	require.Equal(t, "", p.Keys[1].Policy)
	require.Equal(t, "AIStack key", p.Keys[2].Name)
	require.Equal(t, "Tier2", p.Keys[2].Policy)

	joined := strings.Join(p.Warnings, "\n")
	for _, want := range []string{"u3", "appears twice", "k4", "k5", "subscription"} {
		require.Contains(t, joined, want)
	}
}

func TestBuildPlanRates(t *testing.T) {
	p, err := buildPlan(testSource(), options{BalanceRate: 0.5, CreditsPerCNY: 10000, SkipBalances: true})
	require.NoError(t, err)
	require.Empty(t, p.Users[0].Mint)
	require.Equal(t, 50.0, p.Keys[0].Quota)
	for _, pp := range p.Policies {
		require.False(t, pp.IsDefault)
	}

	// 10,000,000,010 CNY x 100 is above 10^12: no mint, a warning.
	p, err = buildPlan(testSource(), options{BalanceRate: 100, CreditsPerCNY: 10000})
	require.NoError(t, err)
	require.Equal(t, []float64{1000}, p.Users[0].Mint)
	require.Empty(t, p.Users[1].Mint)
	require.Contains(t, strings.Join(p.Warnings, "\n"), "above what GateX can hold")

	_, err = buildPlan(testSource(), options{BalanceRate: 1, CreditsPerCNY: 10000, DefaultPolicy: "Tier9"})
	require.ErrorContains(t, err, "Tier9")
	_, err = buildPlan(testSource(), options{CreditsPerCNY: 10000})
	require.Error(t, err)
}

func TestMatchesMask(t *testing.T) {
	// AIStack's form: three U+00B7 middle dots.
	require.True(t, matchesMask("sk-tn_abcdefghijklmnopamRc", "sk-tn_···amRc"))
	require.True(t, matchesMask("sk-230abcdef48cc", "sk-230…48cc"))
	require.False(t, matchesMask("sk-tn_abcdefghijklmnopXXXX", "sk-tn_···amRc"))
	require.False(t, matchesMask("sk-tn_abc", "sk-tn_abc"))
	require.False(t, matchesMask("sk-tn_abc", "···abc"))
}

func TestFindKeyValue(t *testing.T) {
	require.Equal(t, "sk-real123", findKeyValue(map[string]any{"maskedKey": "sk-tn_…x", "data": map[string]any{"key": "sk-real123"}}))
	require.Equal(t, "", findKeyValue(map[string]any{"maskedKey": "sk-tn_…x"}))
}

func TestRulesEqual(t *testing.T) {
	require.True(t, rulesEqual([]Rule{{1, 60}, {2, 3600}}, []Rule{{2, 3600}, {1, 60}}))
	require.False(t, rulesEqual([]Rule{{1, 60}}, []Rule{{1, 61}}))
}
