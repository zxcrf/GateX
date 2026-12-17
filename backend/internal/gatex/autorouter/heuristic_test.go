//go:build unit

package autorouter

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScoreHeuristic(t *testing.T) {
	tests := []struct {
		name string
		sig  Signals
		want Tier
	}{
		{
			name: "short simple chat is eco",
			sig:  Signals{TotalChars: 100, UserChars: 100, MessageCount: 1},
			want: TierEco,
		},
		{
			name: "empty signals is eco",
			sig:  Signals{},
			want: TierEco,
		},
		{
			name: "medium reasoning is balanced",
			sig:  Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5},
			want: TierBalanced,
		},
		{
			name: "medium code diff is balanced",
			sig:  Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 2, CodeBlocks: 1, HasDiff: true},
			want: TierBalanced,
		},
		{
			name: "long multi-step reasoning is quality",
			sig:  Signals{TotalChars: 10000, UserChars: 5000, MessageCount: 12},
			want: TierQuality,
		},
		{
			name: "large context is quality",
			sig:  Signals{TotalChars: 10000, UserChars: 2000, MessageCount: 5},
			want: TierQuality,
		},
		{
			name: "many tools is quality",
			sig:  Signals{HasTools: true, ToolCount: 5},
			want: TierQuality,
		},
		{
			name: "high constraints (long system prompt) is quality",
			sig:  Signals{SystemText: strings.Repeat("s", 3000), TotalChars: 3000, UserChars: 2000},
			want: TierQuality,
		},
		{
			name: "tool error turn is balanced",
			sig:  Signals{HasTools: true, ToolCount: 1, IsToolTurn: true, HasToolError: true},
			want: TierBalanced,
		},
		{
			name: "stacktrace is balanced",
			sig:  Signals{TotalChars: 500, HasStacktrace: true},
			want: TierBalanced,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ScoreHeuristic(tt.sig)
			require.Equal(t, tt.want, got.Tier)
			require.NotEmpty(t, got.Reason)
		})
	}
}

func TestScoreHeuristicDeterministic(t *testing.T) {
	sig := Signals{
		TotalChars:    9000,
		UserChars:     3000,
		SystemText:    "system",
		MessageCount:  6,
		CodeBlocks:    2,
		HasDiff:       true,
		HasStacktrace: true,
		HasTools:      true,
		ToolCount:     3,
		IsToolTurn:    true,
		HasToolError:  true,
	}
	first := ScoreHeuristic(sig)
	for i := 0; i < 100; i++ {
		require.Equal(t, first, ScoreHeuristic(sig))
	}
}
