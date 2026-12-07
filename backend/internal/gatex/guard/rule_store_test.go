//go:build unit

package guard_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// The Store needs a database, but normalizeRule does not: ValidateRule is its
// exported wrapper, so the level normalisation of a content-moderation rule is
// pinned here without the integration harness. The write paths that share the
// same function (CreateRule, UpdateRule, BatchUpsertRules) are covered by
// rule_store_integration_test.go.

// TestValidateRuleForcesContentModerationLevelToOne: a content-moderation rule
// is a disposition, not a classification, so it carries no business level. The
// archived lexicon still ships level 5, and a warn-only rule at level 5 raised
// the request's level past the compliance-routing threshold.
func TestValidateRuleForcesContentModerationLevelToOne(t *testing.T) {
	for _, category := range []string{"content_politics", "content_porn", "prompt_injection"} {
		got, err := guard.ValidateRule(guard.Rule{
			RuleType:  guard.RuleTypeKeyword,
			Category:  category,
			Pattern:   "foo",
			Action:    guard.ActionWarn,
			DataLevel: 5,
		})
		require.NoError(t, err, "category %q", category)
		require.EqualValues(t, 1, got.DataLevel, "category %q must land at level 1", category)
		require.Equal(t, category, got.Category, "the category itself is kept")
	}

	// A business classification keeps the level the caller asked for.
	got, err := guard.ValidateRule(guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "pii",
		Pattern:   "foo",
		Action:    guard.ActionMask,
		DataLevel: 5,
	})
	require.NoError(t, err)
	require.EqualValues(t, 5, got.DataLevel, "a business classification keeps its level")
}

// TestValidateRuleNormalisesAfterTheCategoryDefault: the empty category takes
// the "general" default first, so an unset category is not mistaken for a
// content-moderation one and keeps its level.
func TestValidateRuleNormalisesAfterTheCategoryDefault(t *testing.T) {
	got, err := guard.ValidateRule(guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Pattern:   "foo",
		Action:    guard.ActionBlock,
		DataLevel: 5,
	})
	require.NoError(t, err)
	require.Equal(t, "general", got.Category)
	require.EqualValues(t, 5, got.DataLevel, "an empty category is general, not content moderation")
}

// TestValidateRuleRejectsAnOutOfRangeLevelBeforeNormalising: the range check
// runs first, so an illegal level is reported rather than silently rewritten to
// 1. A caller that sent 0 or 8 has a bug, and hiding it would store a rule the
// caller did not ask for.
func TestValidateRuleRejectsAnOutOfRangeLevelBeforeNormalising(t *testing.T) {
	for _, level := range []int16{0, 8, -1} {
		_, err := guard.ValidateRule(guard.Rule{
			RuleType:  guard.RuleTypeKeyword,
			Category:  "content_politics",
			Pattern:   "foo",
			Action:    guard.ActionWarn,
			DataLevel: level,
		})
		require.ErrorIs(t, err, guard.ErrInvalidInput, "data_level %d", level)
	}
}
