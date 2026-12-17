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
// Weight table (points):
//
//	TotalChars    > 8000 -> 2.0, > 2000 -> 1.0, > 400 -> 0.5
//	UserChars     > 4000 -> 1.0, > 1000 -> 0.5
//	SystemText    > 2000 -> 1.5, > 500 -> 0.5   (bytes; a long system prompt
//	                                             stands in for "high constraints")
//	MessageCount  > 10 -> 1.0, > 4 -> 0.5
//	CodeBlocks    >= 2 -> 1.0, == 1 -> 0.5
//	HasDiff       -> 0.5
//	HasStacktrace -> 1.0
//	HasToolError  -> 1.0
//	HasTools      -> 0.5
//	ToolCount     >= 5 -> 2.5, >= 2 -> 0.5
//	IsToolTurn    -> 0.5
//
// Tier: score >= 3.0 -> quality; score >= 1.0 -> balanced; else eco.
//
// The function reads only the precomputed Signals fields (never PromptText),
// so it is O(1) and allocation-light. It is deterministic: the same Signals
// always produce the same result.
func ScoreHeuristic(sig Signals) HeuristicResult {
	score := 0.0
	tags := make([]string, 0, 12)

	if sig.TotalChars > 8000 {
		score += 2.0
		tags = append(tags, "long")
	} else if sig.TotalChars > 2000 {
		score += 1.0
		tags = append(tags, "medium")
	} else if sig.TotalChars > 400 {
		score += 0.5
		tags = append(tags, "short")
	}

	if sig.UserChars > 4000 {
		score += 1.0
		tags = append(tags, "long_user")
	} else if sig.UserChars > 1000 {
		score += 0.5
		tags = append(tags, "medium_user")
	}

	if len(sig.SystemText) > 2000 {
		score += 1.5
		tags = append(tags, "long_system")
	} else if len(sig.SystemText) > 500 {
		score += 0.5
		tags = append(tags, "medium_system")
	}

	if sig.MessageCount > 10 {
		score += 1.0
		tags = append(tags, "multi_turn")
	} else if sig.MessageCount > 4 {
		score += 0.5
		tags = append(tags, "few_turns")
	}

	if sig.CodeBlocks >= 2 {
		score += 1.0
		tags = append(tags, "code")
	} else if sig.CodeBlocks == 1 {
		score += 0.5
		tags = append(tags, "code")
	}

	if sig.HasDiff {
		score += 0.5
		tags = append(tags, "diff")
	}
	if sig.HasStacktrace {
		score += 1.0
		tags = append(tags, "stacktrace")
	}
	if sig.HasToolError {
		score += 1.0
		tags = append(tags, "tool_error")
	}
	if sig.HasTools {
		score += 0.5
		tags = append(tags, "tools")
	}
	if sig.ToolCount >= 5 {
		score += 2.5
		tags = append(tags, "many_tools")
	} else if sig.ToolCount >= 2 {
		score += 0.5
		tags = append(tags, "tools")
	}
	if sig.IsToolTurn {
		score += 0.5
		tags = append(tags, "tool_turn")
	}

	tier := TierEco
	switch {
	case score >= 3.0:
		tier = TierQuality
	case score >= 1.0:
		tier = TierBalanced
	}

	reason := "heuristic:simple"
	if len(tags) > 0 {
		reason = "heuristic:" + strings.Join(tags, ",")
	}
	return HeuristicResult{Tier: tier, Score: score, Reason: reason}
}
