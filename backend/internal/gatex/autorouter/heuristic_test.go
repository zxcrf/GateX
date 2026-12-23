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
		bias BiasPreset
		want Tier
	}{
		{
			name: "short simple chat is eco",
			sig:  Signals{TotalChars: 100, UserChars: 100, MessageCount: 1},
			bias: BiasBalanced,
			want: TierEco,
		},
		{
			name: "empty signals is eco",
			sig:  Signals{},
			bias: BiasBalanced,
			want: TierEco,
		},
		{
			name: "medium reasoning is balanced",
			sig:  Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5},
			bias: BiasBalanced,
			want: TierBalanced,
		},
		{
			name: "medium code diff is balanced",
			sig:  Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 2, CodeBlocks: 1, HasDiff: true},
			bias: BiasBalanced,
			want: TierBalanced,
		},
		{
			name: "long multi-step reasoning is quality",
			sig:  Signals{TotalChars: 10000, UserChars: 5000, MessageCount: 12},
			bias: BiasBalanced,
			want: TierQuality,
		},
		{
			name: "large context is quality",
			sig:  Signals{TotalChars: 10000, UserChars: 2000, MessageCount: 5},
			bias: BiasBalanced,
			want: TierQuality,
		},
		{
			name: "many tools is eco",
			sig:  Signals{HasTools: true, ToolCount: 5},
			bias: BiasBalanced,
			want: TierEco,
		},
		{
			name: "high constraints (long system prompt) is balanced",
			sig:  Signals{SystemText: strings.Repeat("s", 3000), TotalChars: 3000, UserChars: 2000},
			bias: BiasBalanced,
			want: TierBalanced,
		},
		{
			name: "tool error turn is balanced",
			sig:  Signals{HasTools: true, ToolCount: 1, IsToolTurn: true, HasToolError: true},
			bias: BiasBalanced,
			want: TierBalanced,
		},
		{
			name: "stacktrace is balanced",
			sig:  Signals{TotalChars: 500, HasStacktrace: true},
			bias: BiasBalanced,
			want: TierBalanced,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ScoreHeuristic(tt.sig, tt.bias)
			require.Equal(t, tt.want, got.Tier)
			require.NotEmpty(t, got.Reason)
		})
	}
}

func TestScoreHeuristicBiasThresholds(t *testing.T) {
	medium := Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5}
	mediumCodeDiff := Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5, CodeBlocks: 1, HasDiff: true}
	tests := []struct {
		name      string
		sig       Signals
		bias      BiasPreset
		want      Tier
		wantScore float64
	}{
		{
			name:      "twenty tools with tiny prompt is eco",
			sig:       Signals{HasTools: true, ToolCount: 20, UserChars: 2, TotalChars: 2, MessageCount: 1},
			bias:      BiasBalanced,
			want:      TierEco,
			wantScore: 0.15,
		},
		{
			name:      "medium request under cost bias is eco",
			sig:       medium,
			bias:      BiasCost,
			want:      TierEco,
			wantScore: 0.42,
		},
		{
			name:      "medium request under balanced bias is balanced",
			sig:       medium,
			bias:      BiasBalanced,
			want:      TierBalanced,
			wantScore: 0.42,
		},
		{
			name:      "medium request under quality bias is balanced",
			sig:       medium,
			bias:      BiasQuality,
			want:      TierBalanced,
			wantScore: 0.42,
		},
		{
			name:      "medium code diff under quality bias is quality",
			sig:       mediumCodeDiff,
			bias:      BiasQuality,
			want:      TierQuality,
			wantScore: 0.57,
		},
		{
			name:      "medium code diff under balanced bias is balanced",
			sig:       mediumCodeDiff,
			bias:      BiasBalanced,
			want:      TierBalanced,
			wantScore: 0.57,
		},
		{
			name: "all signals clamp to 1",
			sig: Signals{
				TotalChars:          10000,
				UserChars:           5000,
				SystemText:          strings.Repeat("s", 3000),
				MessageCount:        12,
				CodeBlocks:          2,
				HasDiff:             true,
				HasStacktrace:       true,
				HasToolError:        true,
				HasTools:            true,
				ToolCount:           20,
				IsToolTurn:          true,
				HasVision:           true,
				HasAudio:            true,
				HasReasoning:        true,
				HasStructuredOutput: true,
			},
			bias:      BiasBalanced,
			want:      TierQuality,
			wantScore: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ScoreHeuristic(tt.sig, tt.bias)
			require.Equal(t, tt.want, got.Tier)
			require.InDelta(t, tt.wantScore, got.Score, 1e-9)
		})
	}
}

func TestScoreHeuristicReason(t *testing.T) {
	require.Equal(t, "heuristic:simple", ScoreHeuristic(Signals{}, BiasBalanced).Reason)
	// Modality and output-shape signals add score but no tags.
	require.Equal(t, "heuristic:simple", ScoreHeuristic(Signals{
		HasVision:           true,
		HasAudio:            true,
		HasReasoning:        true,
		HasStructuredOutput: true,
	}, BiasBalanced).Reason)
	require.Equal(t, "heuristic:tools,many_tools", ScoreHeuristic(Signals{HasTools: true, ToolCount: 20}, BiasBalanced).Reason)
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
	first := ScoreHeuristic(sig, BiasBalanced)
	for i := 0; i < 100; i++ {
		require.Equal(t, first, ScoreHeuristic(sig, BiasBalanced))
	}
}

func TestScoreHeuristicTaskPriors(t *testing.T) {
	// Heavy task lifts a short prompt into balanced tier.
	arch := ScoreHeuristic(Signals{TotalChars: 40, UserChars: 40, MessageCount: 1, Task: "software:architecture"}, BiasBalanced)
	require.Equal(t, TierBalanced, arch.Tier)
	require.InDelta(t, 0.35, arch.Score, 1e-9)
	require.Equal(t, "heuristic:task_heavy", arch.Reason)

	math := ScoreHeuristic(Signals{TotalChars: 40, UserChars: 40, MessageCount: 1, HasReasoning: true, Task: "information:math"}, BiasBalanced)
	require.Equal(t, TierBalanced, math.Tier)
	require.InDelta(t, 0.45, math.Score, 1e-9)

	// Coding task raises score and stays deterministic.
	code := ScoreHeuristic(Signals{TotalChars: 40, UserChars: 40, MessageCount: 1, CodeBlocks: 1, Task: "software:implementation"}, BiasBalanced)
	require.Equal(t, TierBalanced, code.Tier)
	require.InDelta(t, 0.35, code.Score, 1e-9)
	require.Equal(t, "heuristic:code,task_coding", code.Reason)

	// Light task subtracts and clamps cleanly at 0.
	trans := ScoreHeuristic(Signals{TotalChars: 40, UserChars: 40, MessageCount: 1, Task: "writing:translation"}, BiasBalanced)
	require.Equal(t, TierEco, trans.Tier)
	require.Equal(t, 0.0, trans.Score)
	require.Equal(t, "heuristic:task_light", trans.Reason)

	// Light task lowers a medium prompt back toward eco.
	summary := ScoreHeuristic(Signals{TotalChars: 500, UserChars: 400, MessageCount: 1, Task: "information:summarization"}, BiasBalanced)
	require.Equal(t, TierEco, summary.Tier)
	require.InDelta(t, 0.0, summary.Score, 1e-9)
}
