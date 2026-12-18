//go:build unit

package autorouter

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseMode(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Mode
		ok   bool
	}{
		{"off", "off", ModeOff, true},
		{"shadow", "shadow", ModeShadow, true},
		{"active", "active", ModeActive, true},
		{"trimmed", "  active  ", ModeActive, true},
		{"upper", "SHADOW", ModeShadow, true},
		{"empty", "", "", false},
		{"unknown", "bogus", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseMode(tt.in)
			require.Equal(t, tt.ok, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseTier(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Tier
		ok   bool
	}{
		{"eco", "eco", TierEco, true},
		{"balanced", "balanced", TierBalanced, true},
		{"quality", "quality", TierQuality, true},
		{"trimmed", "  Balanced ", TierBalanced, true},
		{"upper", "QUALITY", TierQuality, true},
		{"empty", "", "", false},
		{"unknown", "ultra", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseTier(tt.in)
			require.Equal(t, tt.ok, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestTierRankAndByRank(t *testing.T) {
	require.Equal(t, 0, TierEco.Rank())
	require.Equal(t, 1, TierBalanced.Rank())
	require.Equal(t, 2, TierQuality.Rank())
	require.Equal(t, -1, Tier("bogus").Rank())

	for rank, want := range map[int]Tier{0: TierEco, 1: TierBalanced, 2: TierQuality} {
		got, ok := TierByRank(rank)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	for _, rank := range []int{-1, 3, 99} {
		_, ok := TierByRank(rank)
		require.False(t, ok)
	}
}

func TestParseRequest(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Request
	}{
		{"auto", "auto", Request{Model: "auto", Kind: KindAuto}},
		{"auto trimmed", "  auto  ", Request{Model: "auto", Kind: KindAuto}},
		{"auto eco", "auto:eco", Request{Model: "auto:eco", Kind: KindExplicitTier, Tier: TierEco}},
		{"auto balanced", "auto:balanced", Request{Model: "auto:balanced", Kind: KindExplicitTier, Tier: TierBalanced}},
		{"auto quality", "auto:quality", Request{Model: "auto:quality", Kind: KindExplicitTier, Tier: TierQuality}},
		{"unknown tier is a profile", "auto:ultra", Request{Model: "auto:ultra", Kind: KindProfile}},
		{"upper", "AUTO", Request{Model: "AUTO", Kind: KindPassthrough}},
		{"upper slug is a profile", "auto:ECO", Request{Model: "auto:ECO", Kind: KindProfile}},
		{"empty slug is a profile", "auto:", Request{Model: "auto:", Kind: KindProfile}},
		{"slash slug is a profile", "auto:a/b", Request{Model: "auto:a/b", Kind: KindProfile}},
		{"auto prefix only", "autopilot", Request{Model: "autopilot", Kind: KindPassthrough}},
		{"plain model", "gpt-4o", Request{Model: "gpt-4o", Kind: KindPassthrough}},
		{"empty", "", Request{Model: "", Kind: KindPassthrough}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, ParseRequest(tt.in))
		})
	}
}

func TestIsVirtualModel(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"auto", true},
		{"auto:eco", true},
		{"auto:balanced", true},
		{"auto:quality", true},
		{"auto:ultra", false},
		{"AUTO", false},
		{" auto ", false},
		{"auto:", false},
		{"gpt-4o", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			require.Equal(t, tt.want, IsVirtualModel(tt.in))
			require.Equal(t, tt.want, IsAutoRequest(tt.in))
		})
	}
}

func TestIsAutoNamespace(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"auto", true},
		{"auto:eco", true},
		{"auto:unknown", true},
		{"auto:", true},
		{"auto:FOO", true},
		{"auto:a/b", true},
		{" autopilot", false},
		{"Autopilot", false},
		{"auto ", false},
		{"gpt-4o", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			require.Equal(t, tt.want, IsAutoNamespace(tt.in))
		})
	}
}
