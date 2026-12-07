//go:build integration

package guard_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// This file covers the three rule-store entry points that are not a plain CRUD
// call: the pure validator, the transactional batch delete and the unanchored
// regex counter. It reuses the helpers of store_integration_test.go.

// ---------------------------------------------------------------------------
// ValidateRule
// ---------------------------------------------------------------------------

// TestRuleStoreValidateRule: ValidateRule is the pure normaliser every write
// path shares, so it is exercised without a store at all.
func TestRuleStoreValidateRule(t *testing.T) {
	t.Run("normalises a valid keyword rule", func(t *testing.T) {
		got, err := guard.ValidateRule(guard.Rule{
			RuleType:  guard.RuleTypeKeyword,
			Pattern:   "  Foo  ",
			Action:    guard.ActionBlock,
			DataLevel: 2,
		})
		require.NoError(t, err)
		require.Equal(t, "foo", got.Pattern, "a keyword pattern is trimmed and lower-cased")
		require.Equal(t, "general", got.Category, "an empty category takes the default")
		require.Equal(t, "***", got.MaskReplacement, "an empty mask_replacement takes the default")
		require.EqualValues(t, 100, got.Priority, "an unset priority must not outrank the seeded critical rules")
		require.Equal(t, guard.MatchModeAuto, got.MatchMode)
		require.Equal(t, guard.MaskStyleReplace, got.MaskStyle)
		require.Equal(t, guard.RuleSourceManual, got.Source)
		require.Equal(t, guard.ActionBlock, got.Action, "the caller's action is kept")
		require.EqualValues(t, 2, got.DataLevel, "the caller's data_level is kept")
	})

	// Every rejected field is reported as ErrInvalidInput, so a batch import can
	// name the offending row before anything is stored.
	invalid := []struct {
		name string
		rule guard.Rule
	}{
		{
			name: "unknown rule_type",
			rule: guard.Rule{RuleType: "nope", Pattern: "foo", Action: guard.ActionBlock, DataLevel: 1},
		},
		{
			name: "unknown action",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", Action: "nope", DataLevel: 1},
		},
		{
			name: "data_level 0",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", Action: guard.ActionBlock, DataLevel: 0},
		},
		{
			name: "data_level 8",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", Action: guard.ActionBlock, DataLevel: 8},
		},
		{
			name: "negative priority",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", Action: guard.ActionBlock, DataLevel: 1, Priority: -1},
		},
		{
			name: "empty pattern on a non-builtin rule",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "   ", Action: guard.ActionBlock, DataLevel: 1},
		},
		{
			name: "pattern over 500 characters",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: strings.Repeat("a", 501), Action: guard.ActionBlock, DataLevel: 1},
		},
		{
			name: "anchor_prefix on a keyword rule",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", AnchorPrefix: "EMP-", Action: guard.ActionBlock, DataLevel: 1},
		},
		{
			name: "whitelist with a non-allow action",
			rule: guard.Rule{RuleType: guard.RuleTypeWhitelist, Pattern: "foo", Action: guard.ActionBlock, DataLevel: 1},
		},
		{
			name: "allow on a non-whitelist rule",
			rule: guard.Rule{RuleType: guard.RuleTypeKeyword, Pattern: "foo", Action: guard.ActionAllow, DataLevel: 1},
		},
	}
	for _, c := range invalid {
		t.Run(c.name, func(t *testing.T) {
			_, err := guard.ValidateRule(c.rule)
			require.ErrorIs(t, err, guard.ErrInvalidInput)
		})
	}

	// A builtin rule is deliberately NOT rejected: UpdateRule reuses ValidateRule
	// to edit the mutable columns of a builtin row, and such a row carries no
	// pattern by design. CreateRule and BatchUpsertRules reject builtin
	// themselves.
	t.Run("accepts a builtin rule", func(t *testing.T) {
		got, err := guard.ValidateRule(guard.Rule{
			RuleType:     guard.RuleTypeBuiltin,
			DetectorCode: guard.DetectorCodePhoneCN,
			Action:       guard.ActionMask,
			DataLevel:    4,
		})
		require.NoError(t, err)
		require.Empty(t, got.Pattern, "a builtin rule has no pattern")
		require.Equal(t, guard.RuleSourceBuiltin, got.Source, "a builtin rule defaults to the builtin source")
	})

	// A builtin rule bound to an unknown code would be loaded by every instance
	// and then silently match nothing.
	t.Run("rejects a builtin rule with an unknown detector code", func(t *testing.T) {
		_, err := guard.ValidateRule(guard.Rule{
			RuleType:     guard.RuleTypeBuiltin,
			DetectorCode: "nope",
			Action:       guard.ActionMask,
			DataLevel:    4,
		})
		require.ErrorIs(t, err, guard.ErrInvalidInput)
	})
}

// ---------------------------------------------------------------------------
// BatchDeleteRules
// ---------------------------------------------------------------------------

// TestRuleStoreBatchDeleteRules: the batch delete is all-or-nothing, capped at
// 500 ids and tolerant of ids that no longer exist.
func TestRuleStoreBatchDeleteRules(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	// Three ordinary rules delete in one call.
	ids := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		r := mustCreateRule(t, st, keywordRule(fmt.Sprintf("bd-%d", i)))
		ids = append(ids, r.ID)
	}
	deleted, err := st.BatchDeleteRules(ctx, ids)
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)
	require.Zero(t, countKeywordRules(t, db), "all three rows are gone")

	// An empty batch is a no-op, not an error.
	deleted, err = st.BatchDeleteRules(ctx, nil)
	require.NoError(t, err)
	require.Zero(t, deleted)

	deleted, err = st.BatchDeleteRules(ctx, []int64{})
	require.NoError(t, err)
	require.Zero(t, deleted)

	// One id over the cap is a client bug, not a bulk operation.
	tooMany := make([]int64, 501)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	_, err = st.BatchDeleteRules(ctx, tooMany)
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	// A single builtin id rejects the whole batch: a partial delete would leave
	// the console showing a half-applied action.
	keepA := mustCreateRule(t, st, keywordRule("bd-keep-a"))
	keepB := mustCreateRule(t, st, keywordRule("bd-keep-b"))
	var builtinID int64
	require.NoError(t, db.QueryRow(
		`SELECT id FROM gatex_guard_rules WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`).Scan(&builtinID))

	_, err = st.BatchDeleteRules(ctx, []int64{keepA.ID, builtinID, keepB.ID})
	require.ErrorIs(t, err, guard.ErrBuiltinRuleProtected)
	require.Equal(t, 2, countKeywordRules(t, db), "the whole batch is refused, not just the builtin row")

	var builtins int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'builtin'`).Scan(&builtins))
	require.Equal(t, 12, builtins, "the seeded recognisers are untouched")

	// An id that no longer exists is skipped; the count is what was really
	// deleted, not the length of the batch.
	deleted, err = st.BatchDeleteRules(ctx, []int64{keepA.ID, 1 << 40})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	require.Equal(t, 1, countKeywordRules(t, db), "only the existing row was deleted")

	_, err = st.GetRule(ctx, keepA.ID)
	require.ErrorIs(t, err, guard.ErrNotFound)
	_, err = st.GetRule(ctx, keepB.ID)
	require.NoError(t, err, "the row that was not in the batch survives")
}

// ---------------------------------------------------------------------------
// RuleSummary
// ---------------------------------------------------------------------------

// TestRuleStoreRuleSummary: the console's segmented switch and its word-list
// category cards read one aggregate, so the four types must always be present
// and the categories must come back ordered by size.
func TestRuleStoreRuleSummary(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	// Baseline: the migrations seed twelve builtin recognisers, seven of them
	// enabled (the six of gatex_0017 plus uscc_cn), thirteen anchored regex
	// rules, two of them enabled, and no word list at all.
	sum, err := st.RuleSummary(ctx)
	require.NoError(t, err)
	require.Len(t, sum.ByType, 4, "every rule type is present even when it holds no rule")
	require.Equal(t, guard.RuleTypeSummary{Total: 12, Enabled: 7}, sum.ByType[guard.RuleTypeBuiltin])
	require.Equal(t, guard.RuleTypeSummary{Total: 13, Enabled: 2}, sum.ByType[guard.RuleTypeRegex])
	require.Equal(t, guard.RuleTypeSummary{Total: 0, Enabled: 0}, sum.ByType[guard.RuleTypeKeyword])
	require.Equal(t, guard.RuleTypeSummary{Total: 0, Enabled: 0}, sum.ByType[guard.RuleTypeWhitelist])
	require.NotNil(t, sum.KeywordCategories, "an empty word list is [] and never null")
	require.Empty(t, sum.KeywordCategories)

	// Two categories of keyword rules, one of them disabled, plus a whitelist
	// and a regex row that must not leak into the category list.
	for _, r := range []guard.Rule{
		{RuleType: guard.RuleTypeKeyword, Category: "cat-a", Pattern: "sum-a1", Action: guard.ActionBlock, DataLevel: 1, Enabled: true},
		{RuleType: guard.RuleTypeKeyword, Category: "cat-a", Pattern: "sum-a2", Action: guard.ActionBlock, DataLevel: 1, Enabled: false},
		{RuleType: guard.RuleTypeKeyword, Category: "cat-b", Pattern: "sum-b1", Action: guard.ActionBlock, DataLevel: 1, Enabled: true},
		{RuleType: guard.RuleTypeWhitelist, Category: "cat-a", Pattern: "sum-wl", Action: guard.ActionAllow, DataLevel: 1, Enabled: true},
		{RuleType: guard.RuleTypeRegex, Category: "cat-a", Pattern: `SUM-\d{4}`, Action: guard.ActionMask, DataLevel: 2, Enabled: true},
	} {
		mustCreateRule(t, st, r)
	}

	sum, err = st.RuleSummary(ctx)
	require.NoError(t, err)
	require.Equal(t, guard.RuleTypeSummary{Total: 3, Enabled: 2}, sum.ByType[guard.RuleTypeKeyword])
	require.Equal(t, guard.RuleTypeSummary{Total: 1, Enabled: 1}, sum.ByType[guard.RuleTypeWhitelist])
	require.Equal(t, guard.RuleTypeSummary{Total: 14, Enabled: 3}, sum.ByType[guard.RuleTypeRegex],
		"the new regex row adds to the thirteen seeded ones")
	require.Equal(t, guard.RuleTypeSummary{Total: 12, Enabled: 7}, sum.ByType[guard.RuleTypeBuiltin],
		"the seeded recognisers are not affected by the new rows")

	require.Len(t, sum.KeywordCategories, 2, "only keyword rules are browsed by category")
	require.Equal(t, guard.CategorySummary{Category: "cat-a", Total: 2, Enabled: 1}, sum.KeywordCategories[0],
		"the larger category comes first")
	require.Equal(t, guard.CategorySummary{Category: "cat-b", Total: 1, Enabled: 1}, sum.KeywordCategories[1])
}

// ---------------------------------------------------------------------------
// CountEnabledUnanchoredRegex
// ---------------------------------------------------------------------------

// TestRuleStoreCountEnabledUnanchoredRegex: only an enabled regex rule without
// an anchor prefix costs a full-text scan, so only those are counted.
func TestRuleStoreCountEnabledUnanchoredRegex(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	// The migrations seed twelve builtin rules. They are not regex rules, so
	// they must never enter the count.
	var builtins int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'builtin'`).Scan(&builtins))
	require.Equal(t, 12, builtins)

	// A: unanchored and enabled -> counted. B: unanchored but disabled -> not
	// counted. C: anchored and enabled -> not counted.
	unanchored := mustCreateRule(t, st, guard.Rule{
		RuleType:  guard.RuleTypeRegex,
		Pattern:   `EMP-\d{6}`,
		Action:    guard.ActionMask,
		DataLevel: 3,
		Enabled:   true,
	})
	mustCreateRule(t, st, guard.Rule{
		RuleType:  guard.RuleTypeRegex,
		Pattern:   `CARD-\d{4}`,
		Action:    guard.ActionMask,
		DataLevel: 3,
		Enabled:   false,
	})
	mustCreateRule(t, st, guard.Rule{
		RuleType:     guard.RuleTypeRegex,
		Pattern:      `ACCT-\d{8}`,
		AnchorPrefix: "ACCT-",
		Action:       guard.ActionMask,
		DataLevel:    3,
		Enabled:      true,
	})

	// An empty (but non-nil) exclusion list excludes nothing.
	n, err := st.CountEnabledUnanchoredRegex(ctx, []string{})
	require.NoError(t, err)
	require.Equal(t, 1, n, "only A is an enabled regex rule without an anchor prefix")

	// The patterns an import is about to replace are excluded, so a re-import of
	// the same rule does not count against the cap twice.
	n, err = st.CountEnabledUnanchoredRegex(ctx, []string{unanchored.Pattern})
	require.NoError(t, err)
	require.Zero(t, n)

	// A keyword rule is not a regex rule and does not move the count.
	mustCreateRule(t, st, keywordRule("kw-not-a-regex"))
	n, err = st.CountEnabledUnanchoredRegex(ctx, []string{})
	require.NoError(t, err)
	require.Equal(t, 1, n)

	// A nil exclusion list must count everything. pq.Array renders a nil
	// []string as SQL NULL, and "NOT (pattern = ANY(NULL))" is NULL, so without
	// the normalisation in the DAO the predicate would drop every row and the
	// cap would silently never fire.
	n, err = st.CountEnabledUnanchoredRegex(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, n, "a nil exclusion list excludes nothing")
}

// ---------------------------------------------------------------------------
// Content-moderation level normalisation
// ---------------------------------------------------------------------------

// TestRuleStoreContentModerationLevelNormalisation: a content-moderation rule is
// a disposition, not a classification, so every write path forces its level to
// 1. The archived lexicon still ships level 5, and a warn-only rule at level 5
// raised the request's level past the compliance-routing threshold.
//
// The three write paths are checked separately because they reach normalizeRule
// through three different callers; a fix applied in one of them would leave the
// other two shipping level 5.
func TestRuleStoreContentModerationLevelNormalisation(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	// CreateRule.
	created := mustCreateRule(t, st, guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "content_politics",
		Pattern:   "lexicon-entry",
		Action:    guard.ActionWarn,
		DataLevel: 5,
		Enabled:   true,
	})
	require.EqualValues(t, 1, created.DataLevel, "a content rule lands at level 1")

	// A business classification keeps the level the caller asked for.
	pii := mustCreateRule(t, st, guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "pii",
		Pattern:   "employee-id",
		Action:    guard.ActionMask,
		DataLevel: 5,
		Enabled:   true,
	})
	require.EqualValues(t, 5, pii.DataLevel, "a business classification keeps its level")

	// UpdateRule: moving a pii rule into a content category drops it to 1.
	edit := pii
	edit.Category = "content_politics"
	upd, err := st.UpdateRule(ctx, edit)
	require.NoError(t, err)
	require.Equal(t, "content_politics", upd.Category)
	require.EqualValues(t, 1, upd.DataLevel, "the level follows the new category")

	// BatchUpsertRules: an import of level-5 content entries lands at 1.
	batch := make([]guard.Rule, 0, 3)
	for _, pattern := range []string{"imp-a", "imp-b", "imp-c"} {
		batch = append(batch, guard.Rule{
			RuleType:  guard.RuleTypeKeyword,
			Category:  "content_abuse_en",
			Pattern:   pattern,
			Action:    guard.ActionWarn,
			DataLevel: 5,
			Enabled:   true,
		})
	}
	res, err := st.BatchUpsertRules(ctx, batch)
	require.NoError(t, err)
	require.Equal(t, 3, res.Inserted)

	imported, _, err := st.ListRules(ctx, guard.RuleFilter{Category: "content_abuse_en"}, guard.Page{})
	require.NoError(t, err)
	require.Len(t, imported, 3)
	for _, r := range imported {
		require.EqualValues(t, 1, r.DataLevel, "imported content rule %q", r.Pattern)
	}

	// An illegal level is still rejected rather than silently rewritten to 1:
	// the range check runs before the normalisation.
	_, err = st.CreateRule(ctx, guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "content_politics",
		Pattern:   "bad-level",
		Action:    guard.ActionWarn,
		DataLevel: 0,
	})
	require.ErrorIs(t, err, guard.ErrInvalidInput)
}

// ---------------------------------------------------------------------------
// SetCategoryEnabled
// ---------------------------------------------------------------------------

// TestRuleStoreSetCategoryEnabled: the console's per-category switch is
// one statement over the word list.
//
// The predicate is the category alone, with no rule_type filter, so it matches
// exactly the rows normalizeRule pins to data_level = 1 and exactly the rows
// gatex_0022 rewrites. A regex rule that matches a political phrase is content
// compliance just as much as a keyword rule that matches the same phrase, so it
// belongs to the same switch; a whitelist exemption in the category moves with
// it, and its data_level is never read by the engine.
//
// The flip is an edit, so it stamps updated_by: "who disabled the whole
// political word list" has to be answerable from the table.
func TestRuleStoreSetCategoryEnabled(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	const (
		category = "content_politics"
		actor    = int64(42)
	)

	// Two enabled keyword rows and one already disabled, all in the category.
	enabledA := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeKeyword, Category: category, Pattern: "cat-a",
		Action: guard.ActionWarn, DataLevel: 1, Enabled: true,
	})
	enabledB := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeKeyword, Category: category, Pattern: "cat-b",
		Action: guard.ActionWarn, DataLevel: 1, Enabled: true,
	})
	disabled := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeKeyword, Category: category, Pattern: "cat-c",
		Action: guard.ActionWarn, DataLevel: 1, Enabled: false,
	})
	// A row of another category must not move.
	other := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeKeyword, Category: "pii", Pattern: "other-cat",
		Action: guard.ActionMask, DataLevel: 5, Enabled: true,
	})
	// A whitelist and a regex row that share the category name: both are content
	// compliance of this category, so both move.
	whitelist := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeWhitelist, Category: category, Pattern: "cat-whitelist",
		Action: guard.ActionAllow, DataLevel: 1, Enabled: true,
	})
	regex := mustCreateRule(t, st, guard.Rule{
		RuleType: guard.RuleTypeRegex, Category: category, Pattern: `CAT-\d{4}`,
		Action: guard.ActionMask, DataLevel: 1, Enabled: true,
	})
	// A builtin row cannot be created through the DAO, so a seeded one is moved
	// into the category to prove the statement has no rule_type filter.
	_, err := db.Exec(`UPDATE gatex_guard_rules SET category = $1 WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`, category)
	require.NoError(t, err)

	// Disable the category: every row of the category moves, the already-disabled
	// one included (it is already off, so only its version and audit change).
	rows, err := st.SetCategoryEnabled(ctx, actor, category, false)
	require.NoError(t, err)
	require.EqualValues(t, 6, rows, "every row of the category moves, whatever its rule_type")

	for _, id := range []int64{enabledA.ID, enabledB.ID, disabled.ID, whitelist.ID, regex.ID} {
		got, err := st.GetRule(ctx, id)
		require.NoError(t, err)
		require.False(t, got.Enabled, "rule %d is off", id)
		require.EqualValues(t, 2, got.Version, "the flip bumps the optimistic lock")
		require.NotNil(t, got.UpdatedBy, "the flip is an edit and records its actor")
		require.EqualValues(t, actor, *got.UpdatedBy)
	}

	// The row outside the category keeps its flag, its version and its audit.
	got, err := st.GetRule(ctx, other.ID)
	require.NoError(t, err)
	require.True(t, got.Enabled, "rule %d is not in the category", other.ID)
	require.EqualValues(t, 1, got.Version, "rule %d must not be touched", other.ID)
	require.Nil(t, got.UpdatedBy)

	var builtinEnabled bool
	var builtinVersion int64
	var builtinUpdatedBy *int64
	require.NoError(t, db.QueryRow(
		`SELECT enabled, version, updated_by FROM gatex_guard_rules WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`).
		Scan(&builtinEnabled, &builtinVersion, &builtinUpdatedBy))
	require.False(t, builtinEnabled, "a builtin row in the category moves with it")
	require.EqualValues(t, 2, builtinVersion)
	require.NotNil(t, builtinUpdatedBy)
	require.EqualValues(t, actor, *builtinUpdatedBy)

	// Re-enabling moves the same six rows back.
	rows, err = st.SetCategoryEnabled(ctx, actor, category, true)
	require.NoError(t, err)
	require.EqualValues(t, 6, rows)
	for _, id := range []int64{enabledA.ID, enabledB.ID, disabled.ID, whitelist.ID, regex.ID} {
		got, err := st.GetRule(ctx, id)
		require.NoError(t, err)
		require.True(t, got.Enabled)
		require.EqualValues(t, 3, got.Version)
	}

	// An empty category would flip every rule in the store, so it is refused
	// before the statement is built.
	_, err = st.SetCategoryEnabled(ctx, actor, "", false)
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	// A category with no row is not an error: the console may toggle a card whose
	// rows were deleted in another tab.
	rows, err = st.SetCategoryEnabled(ctx, actor, "no-such-category", false)
	require.NoError(t, err)
	require.Zero(t, rows)
}
