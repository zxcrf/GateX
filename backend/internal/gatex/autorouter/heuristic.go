package autorouter

import "strings"

// HeuristicResult is the local fallback tier decision.
type HeuristicResult struct {
	Tier   Tier
	Score  float64
	Reason string
}

// ScoreHeuristic maps request signals to a tier with pure arithmetic.
//
// Weight table (points, total clamped to [0,1]):
//
//	TotalChars    > 8000 -> 0.45, > 2000 -> 0.22, > 400 -> 0.08
//	UserChars     > 4000 -> 0.18, > 1000 -> 0.12
//	SystemText    > 2000 -> 0.20, > 500 -> 0.08   (bytes; a long system prompt
//	                                               stands in for "high constraints")
//	MessageCount  > 10 -> 0.15, > 4 -> 0.08
//	CodeBlocks    >= 2 -> 0.15, == 1 -> 0.07
//	HasDiff       -> 0.08
//	HasStacktrace -> 0.30
//	HasToolError  -> 0.40
//	HasTools      -> 0.05
//	ToolCount     >= 10 -> 0.10, >= 1 -> 0.02
//	IsToolTurn    -> 0.06
//	HasVision     -> 0.05
//	HasAudio      -> 0.05
//	HasReasoning  -> 0.10
//	HasStructuredOutput -> 0.05
//	Task          -> heavy +0.35, coding +0.28, light -0.08
//
// EstimatedInputTokens is deliberately not scored: it would double-count
// TotalChars.
//
// Tier: tierForScore(score, bias) maps the clamped score to a tier using the
// bias preset's thresholds.
//
// The function reads only the precomputed Signals fields (never PromptText),
// so it is O(1) and allocation-light. It is deterministic: the same Signals
// and bias always produce the same result.
func ScoreHeuristic(sig Signals, bias BiasPreset) HeuristicResult {
	score := 0.0
	tags := make([]string, 0, 17)

	if sig.TotalChars > 8000 {
		score += 0.45
		tags = append(tags, "long")
	} else if sig.TotalChars > 2000 {
		score += 0.22
		tags = append(tags, "medium")
	} else if sig.TotalChars > 400 {
		score += 0.08
		tags = append(tags, "short")
	}

	if sig.UserChars > 4000 {
		score += 0.18
		tags = append(tags, "long_user")
	} else if sig.UserChars > 1000 {
		score += 0.12
		tags = append(tags, "medium_user")
	}

	if len(sig.SystemText) > 2000 {
		score += 0.20
		tags = append(tags, "long_system")
	} else if len(sig.SystemText) > 500 {
		score += 0.08
		tags = append(tags, "medium_system")
	}

	if sig.MessageCount > 10 {
		score += 0.15
		tags = append(tags, "multi_turn")
	} else if sig.MessageCount > 4 {
		score += 0.08
		tags = append(tags, "few_turns")
	}

	if sig.CodeBlocks >= 2 {
		score += 0.15
		tags = append(tags, "code")
	} else if sig.CodeBlocks == 1 {
		score += 0.07
		tags = append(tags, "code")
	}

	if sig.HasDiff {
		score += 0.08
		tags = append(tags, "diff")
	}
	if sig.HasStacktrace {
		score += 0.30
		tags = append(tags, "stacktrace")
	}
	if sig.HasToolError {
		score += 0.40
		tags = append(tags, "tool_error")
	}
	if sig.HasTools {
		score += 0.05
		tags = append(tags, "tools")
	}
	if sig.ToolCount >= 10 {
		score += 0.10
		tags = append(tags, "many_tools")
	} else if sig.ToolCount >= 1 {
		score += 0.02
		tags = append(tags, "tools")
	}
	if sig.IsToolTurn {
		score += 0.06
		tags = append(tags, "tool_turn")
	}
	// Modality and output-shape signals add score but no tags: the frontend
	// has no i18n keys for them.
	if sig.HasVision {
		score += 0.05
	}
	if sig.HasAudio {
		score += 0.05
	}
	if sig.HasReasoning {
		score += 0.10
	}
	if sig.HasStructuredOutput {
		score += 0.05
	}

	switch sig.Task {
	case "software:architecture", "software:security", "software:debugging",
		"information:math", "information:planning", "information:research":
		score += 0.35
		tags = append(tags, "task_heavy")
	case "software:implementation", "software:code_review", "software:testing", "software:infrastructure":
		score += 0.28
		tags = append(tags, "task_coding")
	case "writing:translation", "information:summarization",
		"data:classification", "data:extraction", "writing:editing":
		score -= 0.08
		tags = append(tags, "task_light")
	}

	if score < 0 {
		score = 0
	} else if score > 1 {
		score = 1
	}

	tier := tierForScore(score, bias)

	reason := "heuristic:simple"
	if len(tags) > 0 {
		reason = "heuristic:" + strings.Join(tags, ",")
	}
	return HeuristicResult{Tier: tier, Score: score, Reason: reason}
}
