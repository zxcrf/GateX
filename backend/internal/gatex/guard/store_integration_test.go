//go:build integration

package guard_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

// This file exercises the guard DAO against a real PostgreSQL: the optimistic
// locks, the immutable columns, the batch import, the publication protocol and
// the audit trail. Every test gets its own migrated database, so the seeded
// builtin rules are the only rows a test inherits.

// newGuardStore returns the DAO over a freshly migrated, isolated database.
func newGuardStore(t *testing.T) (*guard.Store, *testharness.DB) {
	t.Helper()
	db := testharness.New(t)
	return guard.New(db.DB), db
}

// ptr is the address of v, for the optional filter fields.
func ptr[T any](v T) *T { return &v }

// keywordRule is the minimal valid keyword rule, so a test states only what it
// cares about.
func keywordRule(pattern string) guard.Rule {
	return guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "general",
		Pattern:   pattern,
		Action:    guard.ActionBlock,
		DataLevel: 1,
		Priority:  100,
		Enabled:   true,
	}
}

// gatewayEvent is the minimal valid audit event.
func gatewayEvent(requestID string) guard.AuditEvent {
	return guard.AuditEvent{
		RequestID:   requestID,
		Source:      guard.EventSourceGateway,
		FinalAction: guard.ActionAllow,
		DataLevel:   1,
		Decision:    decisionOf(guard.ActionAllow, 1),
	}
}

// decisionOf is the Decision a hand-built row carries. prepareEventRows refuses a
// row without one: a zero Decision serialises to a complete object, so the
// database CHECK (jsonb_typeof = 'object') cannot catch it.
func decisionOf(action guard.Action, level int16) guard.Decision {
	return guard.NewDecision(guard.EvalResult{FinalAction: action, DataLevel: level}, 0, guard.ExcerptMaskedContext)
}

// mustCreateRule inserts r and fails the test when the DAO refuses it.
func mustCreateRule(t *testing.T, st *guard.Store, r guard.Rule) guard.Rule {
	t.Helper()
	out, err := st.CreateRule(context.Background(), r)
	require.NoError(t, err)
	return out
}

// countKeywordRules counts the non-builtin keyword rows, which is what the
// rule-store tests write.
func countKeywordRules(t *testing.T, db *testharness.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'keyword'`).Scan(&n))
	return n
}

// ruleIDs is the id list of rows, in the order the DAO returned them.
func ruleIDs(rows []guard.Rule) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// ruleOrderLess reports whether a comes before b in the snapshot load order
// (rule_type, priority, id).
func ruleOrderLess(a, b guard.Rule) bool {
	if a.RuleType != b.RuleType {
		return a.RuleType < b.RuleType
	}
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	return a.ID < b.ID
}

// ---------------------------------------------------------------------------
// Policy
// ---------------------------------------------------------------------------

// TestStorePolicyOptimisticLock: the policy is a single row under an optimistic
// lock, and a publication between a read and a write must not invalidate the
// write nor be undone by it.
func TestStorePolicyOptimisticLock(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	// The migration seeds the documented defaults.
	p, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.False(t, p.Enabled)
	require.EqualValues(t, 1, p.PolicyVersion)
	require.EqualValues(t, 0, p.ActiveSnapshotVersion)

	// expectedVersion = 1 wins and bumps the lock.
	p.Enabled = true
	upd, err := st.UpdatePolicy(ctx, p, 1)
	require.NoError(t, err)
	require.True(t, upd.Enabled)
	require.EqualValues(t, 2, upd.PolicyVersion)

	// The same expectedVersion is stale now.
	_, err = st.UpdatePolicy(ctx, p, 1)
	require.ErrorIs(t, err, guard.ErrVersionConflict)

	// Regression: a console edit that was open when a snapshot was published
	// must still commit, and it must not move active_snapshot_version.
	read, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, read.PolicyVersion)

	snap, err := st.PublishSnapshot(ctx, 0, "checksum-1", nil, "published between read and write", 7)
	require.NoError(t, err)
	require.EqualValues(t, 1, snap.Version)

	read.BlockMessage = "edited after the publication"
	upd, err = st.UpdatePolicy(ctx, read, read.PolicyVersion)
	require.NoError(t, err, "the publication does not invalidate the open edit")
	require.EqualValues(t, 3, upd.PolicyVersion)
	require.EqualValues(t, 1, upd.ActiveSnapshotVersion, "UpdatePolicy never writes active_snapshot_version")

	got, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.ActiveSnapshotVersion)
	require.Equal(t, "edited after the publication", got.BlockMessage)
}

// TestStorePolicyInvalidInput: every field the DAO validates is rejected before
// it reaches the database, and a rejected write leaves the row untouched.
func TestStorePolicyInvalidInput(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	base, err := st.GetPolicy(ctx)
	require.NoError(t, err)

	cases := []struct {
		name   string
		mutate func(*guard.Policy)
	}{
		{
			name:   "sensitive_default_action mask",
			mutate: func(p *guard.Policy) { p.SensitiveDefaultAction = guard.ActionMask },
		},
		{
			name:   "sensitive_level_threshold 0",
			mutate: func(p *guard.Policy) { p.SensitiveLevelThreshold = 0 },
		},
		{
			name:   "block_http_status 500",
			mutate: func(p *guard.Policy) { p.BlockHTTPStatus = 500 },
		},
		{
			name:   "header_level_name with a space",
			mutate: func(p *guard.Policy) { p.HeaderLevelName = "X Route" },
		},
		{
			name:   "attachment data_level 99",
			mutate: func(p *guard.Policy) { p.Attachment.DataLevel = 99 },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := base
			c.mutate(&p)
			_, err := st.UpdatePolicy(ctx, p, base.PolicyVersion)
			require.ErrorIs(t, err, guard.ErrInvalidInput)
		})
	}

	got, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.EqualValues(t, base.PolicyVersion, got.PolicyVersion, "no rejected write bumped the lock")
}

// ---------------------------------------------------------------------------
// Rules
// ---------------------------------------------------------------------------

// TestStoreRuleCRUD: the rule store's create / read / update / delete contract,
// including the normalised pattern, the optimistic lock and the two immutable
// columns.
func TestStoreRuleCRUD(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	created, err := st.CreateRule(ctx, guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Category:  "sensitive",
		Name:      "codename",
		Pattern:   "  Foo  ",
		Action:    guard.ActionBlock,
		DataLevel: 5,
		Priority:  30,
		Enabled:   true,
	})
	require.NoError(t, err)
	require.Equal(t, "foo", created.Pattern, "a keyword pattern is trimmed and lower-cased")
	require.EqualValues(t, 1, created.Version)
	require.Equal(t, guard.MatchModeAuto, created.MatchMode, "an empty match_mode takes the column default")
	require.Equal(t, guard.MaskStyleReplace, created.MaskStyle)
	require.Equal(t, guard.RuleSourceManual, created.Source)
	// An empty mask_replacement must not be stored as '': a masking rule with an
	// empty replacement would delete the text it was meant to hide.
	require.Equal(t, "***", created.MaskReplacement, "an empty mask_replacement takes the column default")

	// An unset priority must not become 0 and outrank the seeded critical rules
	// (private_key is 1).
	unset, err := st.CreateRule(ctx, guard.Rule{
		RuleType:  guard.RuleTypeKeyword,
		Pattern:   "no-priority",
		Action:    guard.ActionWarn,
		DataLevel: 2,
	})
	require.NoError(t, err)
	require.EqualValues(t, 100, unset.Priority, "an unset priority takes the column default")

	// Builtin rows are seeded by the migration and bound to a Go recogniser. A
	// hand-made one would be loaded by every instance, match nothing, and could
	// never be deleted.
	_, err = st.CreateRule(ctx, guard.Rule{
		RuleType:     guard.RuleTypeBuiltin,
		DetectorCode: guard.DetectorCodePhoneCN,
		Action:       guard.ActionMask,
		DataLevel:    4,
	})
	require.ErrorIs(t, err, guard.ErrBuiltinRuleProtected)

	// (rule_type, pattern) is unique, and the duplicate is detected after
	// normalisation.
	dup := keywordRule("FOO")
	_, err = st.CreateRule(ctx, dup)
	require.ErrorIs(t, err, guard.ErrDuplicateRule)

	_, err = st.GetRule(ctx, 1<<40)
	require.ErrorIs(t, err, guard.ErrNotFound)

	// The mutable columns update and the version bumps.
	edit := created
	edit.Action = guard.ActionMask
	edit.DataLevel = 3
	upd, err := st.UpdateRule(ctx, edit)
	require.NoError(t, err)
	require.Equal(t, guard.ActionMask, upd.Action)
	require.EqualValues(t, 3, upd.DataLevel)
	require.EqualValues(t, 2, upd.Version)

	// The copy read before the update is stale.
	_, err = st.UpdateRule(ctx, edit)
	require.ErrorIs(t, err, guard.ErrVersionConflict)

	// rule_type and detector_code are immutable: changing either is a delete
	// plus a create, not an update.
	badType := upd
	badType.RuleType = guard.RuleTypeRegex
	_, err = st.UpdateRule(ctx, badType)
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	badCode := upd
	badCode.DetectorCode = guard.DetectorCodeEmail
	_, err = st.UpdateRule(ctx, badCode)
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	missing := upd
	missing.ID = 1 << 40
	_, err = st.UpdateRule(ctx, missing)
	require.ErrorIs(t, err, guard.ErrNotFound)

	// A builtin row is protected rather than missing; an ordinary row deletes
	// exactly once.
	var builtinID int64
	require.NoError(t, db.QueryRow(
		`SELECT id FROM gatex_guard_rules WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`).Scan(&builtinID))
	require.ErrorIs(t, st.DeleteRule(ctx, builtinID), guard.ErrBuiltinRuleProtected)

	require.NoError(t, st.DeleteRule(ctx, upd.ID))
	require.ErrorIs(t, st.DeleteRule(ctx, upd.ID), guard.ErrNotFound)
}

// listRulesFixture is the 25-rule corpus of TestStoreListRules. It mixes the
// three non-builtin kinds, two categories, three actions, three levels and both
// enabled states, so every filter has a non-trivial answer.
func listRulesFixture() []guard.Rule {
	out := make([]guard.Rule, 0, 25)
	for i := 0; i < 25; i++ {
		rt := guard.RuleTypeKeyword
		switch i % 5 {
		case 0:
			rt = guard.RuleTypeWhitelist
		case 1:
			rt = guard.RuleTypeRegex
		}
		action := guard.ActionBlock
		switch {
		case rt == guard.RuleTypeWhitelist:
			action = guard.ActionAllow // the schema pins a whitelist to allow
		case i%2 == 0:
			action = guard.ActionMask
		}
		category := "cat-a"
		if i%3 == 0 {
			category = "cat-b"
		}
		pattern := fmt.Sprintf("pat-%02d", i)
		switch i {
		case 17:
			pattern = "50%off" // a literal percent, to prove the LIKE escaping
		case 18:
			pattern = "50off" // the row a wildcard search would wrongly match
		}
		out = append(out, guard.Rule{
			RuleType:  rt,
			Category:  category,
			Name:      fmt.Sprintf("rule-%02d", i),
			Pattern:   pattern,
			Action:    action,
			DataLevel: int16(1 + i%3),
			Priority:  int16(10 + i),
			Enabled:   i%4 != 0,
			Remark:    "fixture",
		})
	}
	return out
}

// TestStoreListRules: the console list's filters, its keyword search and its
// paging. The fixture is imported in one batch, so every row shares a single
// updated_at and the id DESC tiebreak is what keeps paging stable.
func TestStoreListRules(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	// The migrations seed twelve builtin rows and thirteen regex rows. Both are
	// removed so the totals below are exactly the fixture's; the seeded rows
	// themselves are covered by TestStoreRuleCRUD, TestStoreListAllEnabledRules
	// and TestGuardBuiltinRulesSeeded.
	_, err := db.ExecContext(ctx, `DELETE FROM gatex_guard_rules WHERE rule_type IN ('builtin', 'regex')`)
	require.NoError(t, err)

	fixture := listRulesFixture()
	res, err := st.BatchUpsertRules(ctx, fixture)
	require.NoError(t, err)
	require.Equal(t, len(fixture), res.Inserted)
	require.Zero(t, res.Updated)

	all, total, err := st.ListRules(ctx, guard.RuleFilter{}, guard.Page{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, len(fixture), total)
	require.Len(t, all, len(fixture))

	// One import stamps every row with the same NOW(), so updated_at alone
	// cannot order the list.
	for i := 1; i < len(all); i++ {
		require.Equal(t, all[0].UpdatedAt, all[i].UpdatedAt, "one batch import shares a single NOW()")
		require.Greater(t, all[i-1].ID, all[i].ID, "equal updated_at falls back to id DESC")
	}

	// The ids are assigned in the batch's sorted order, so the fixture is
	// matched back by pattern.
	byPattern := make(map[string]int64, len(all))
	for _, r := range all {
		byPattern[r.Pattern] = r.ID
	}
	wantIDs := func(match func(guard.Rule) bool) []int64 {
		var ids []int64
		for _, r := range fixture {
			if match(r) {
				ids = append(ids, byPattern[r.Pattern])
			}
		}
		return ids
	}

	filters := []struct {
		name   string
		filter guard.RuleFilter
		want   int
		match  func(guard.Rule) bool
	}{
		{
			name:   "rule type",
			filter: guard.RuleFilter{RuleType: ptr(guard.RuleTypeKeyword)},
			want:   15,
			match:  func(r guard.Rule) bool { return r.RuleType == guard.RuleTypeKeyword },
		},
		{
			name:   "category",
			filter: guard.RuleFilter{Category: "cat-b"},
			want:   9,
			match:  func(r guard.Rule) bool { return r.Category == "cat-b" },
		},
		{
			name:   "action",
			filter: guard.RuleFilter{Action: ptr(guard.ActionMask)},
			want:   10,
			match:  func(r guard.Rule) bool { return r.Action == guard.ActionMask },
		},
		{
			name:   "data level",
			filter: guard.RuleFilter{DataLevel: ptr(int16(3))},
			want:   8,
			match:  func(r guard.Rule) bool { return r.DataLevel == 3 },
		},
		{
			name:   "enabled",
			filter: guard.RuleFilter{Enabled: ptr(false)},
			want:   7,
			match:  func(r guard.Rule) bool { return !r.Enabled },
		},
	}
	for _, c := range filters {
		t.Run(c.name, func(t *testing.T) {
			rows, gotTotal, err := st.ListRules(ctx, c.filter, guard.Page{Limit: 100})
			require.NoError(t, err)
			require.Equal(t, c.want, gotTotal)
			require.Len(t, rows, c.want)
			require.ElementsMatch(t, wantIDs(c.match), ruleIDs(rows))
			for _, r := range rows {
				require.True(t, c.match(r), "row %d does not match the filter", r.ID)
			}
		})
	}

	// The keyword search looks at the name and at the pattern, case-insensitively.
	rows, gotTotal, err := st.ListRules(ctx, guard.RuleFilter{Keyword: "rule-07"}, guard.Page{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, 1, gotTotal)
	require.Equal(t, "pat-07", rows[0].Pattern)

	rows, gotTotal, err = st.ListRules(ctx, guard.RuleFilter{Keyword: "RULE-07"}, guard.Page{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, 1, gotTotal, "the search is case-insensitive")
	require.Equal(t, "pat-07", rows[0].Pattern)

	// A percent sign is a literal, not a wildcard: "50%" matches only the row
	// that really contains it, not the "50off" row a LIKE wildcard would hit.
	rows, gotTotal, err = st.ListRules(ctx, guard.RuleFilter{Keyword: "50%"}, guard.Page{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, 1, gotTotal)
	require.Equal(t, "50%off", rows[0].Pattern)

	// Paging: two windows do not overlap and the total is the whole corpus.
	page1, total1, err := st.ListRules(ctx, guard.RuleFilter{}, guard.Page{Limit: 10, Offset: 0})
	require.NoError(t, err)
	page2, total2, err := st.ListRules(ctx, guard.RuleFilter{}, guard.Page{Limit: 10, Offset: 10})
	require.NoError(t, err)
	page3, total3, err := st.ListRules(ctx, guard.RuleFilter{}, guard.Page{Limit: 10, Offset: 20})
	require.NoError(t, err)

	require.Equal(t, len(fixture), total1)
	require.Equal(t, len(fixture), total2)
	require.Equal(t, len(fixture), total3)
	require.Len(t, page1, 10)
	require.Len(t, page2, 10)
	require.Len(t, page3, 5)

	require.Empty(t, intersectIDs(ruleIDs(page1), ruleIDs(page2)), "the two windows do not overlap")
	require.Empty(t, intersectIDs(ruleIDs(page2), ruleIDs(page3)))

	paged := append(append(ruleIDs(page1), ruleIDs(page2)...), ruleIDs(page3)...)
	require.ElementsMatch(t, ruleIDs(all), paged, "the three windows cover the corpus exactly once")
}

// intersectIDs returns the ids present in both lists.
func intersectIDs(a, b []int64) []int64 {
	in := make(map[int64]struct{}, len(a))
	for _, id := range a {
		in[id] = struct{}{}
	}
	var out []int64
	for _, id := range b {
		if _, ok := in[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// TestStoreListAllEnabledRules: the snapshot load order is part of the checksum
// contract, so it must be (rule_type, priority, id) ascending and enabled only.
func TestStoreListAllEnabledRules(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	seed := []guard.Rule{
		{RuleType: guard.RuleTypeKeyword, Pattern: "kw-a", Action: guard.ActionBlock, DataLevel: 1, Priority: 50, Enabled: true},
		{RuleType: guard.RuleTypeKeyword, Pattern: "kw-b", Action: guard.ActionBlock, DataLevel: 1, Priority: 10, Enabled: true},
		{RuleType: guard.RuleTypeKeyword, Pattern: "kw-c", Action: guard.ActionBlock, DataLevel: 1, Priority: 10, Enabled: false},
		{RuleType: guard.RuleTypeWhitelist, Pattern: "wl-a", Action: guard.ActionAllow, DataLevel: 1, Priority: 5, Enabled: true},
		{RuleType: guard.RuleTypeRegex, Pattern: "rx-a", Action: guard.ActionMask, DataLevel: 2, Priority: 1, Enabled: true},
		{RuleType: guard.RuleTypeRegex, Pattern: "rx-b", Action: guard.ActionMask, DataLevel: 2, Priority: 1, Enabled: false},
	}
	for _, r := range seed {
		mustCreateRule(t, st, r)
	}

	rows, err := st.ListAllEnabledRules(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, rows)

	patterns := make(map[string]struct{}, len(rows))
	builtins := 0
	for i, r := range rows {
		require.True(t, r.Enabled, "row %d (%s) is disabled", i, r.Pattern)
		patterns[r.Pattern] = struct{}{}
		if r.RuleType == guard.RuleTypeBuiltin {
			builtins++
		}
		if i > 0 {
			require.True(t, ruleOrderLess(rows[i-1], r),
				"row %d (%s/%d/%d) must sort before row %d (%s/%d/%d)",
				i-1, rows[i-1].RuleType, rows[i-1].Priority, rows[i-1].ID,
				i, r.RuleType, r.Priority, r.ID)
		}
	}

	// The enabled fixtures are present, the disabled ones are not.
	for _, want := range []string{"kw-a", "kw-b", "wl-a", "rx-a"} {
		require.Contains(t, patterns, want)
	}
	for _, absent := range []string{"kw-c", "rx-b"} {
		require.NotContains(t, patterns, absent)
	}
	// The seeded builtin recognisers are enabled and therefore part of the load.
	// Seven of the twelve are on by default: the six of gatex_0017 plus uscc_cn.
	require.Equal(t, 7, builtins)
}

// TestStoreBatchUpsertRulesLarge: a 10,000-row import stays under the parameter
// limit, splits into chunks, and reports inserts and updates separately.
func TestStoreBatchUpsertRulesLarge(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	const existing, added = 5000, 5000

	first := make([]guard.Rule, 0, existing)
	for i := 0; i < existing; i++ {
		first = append(first, keywordRule(fmt.Sprintf("kw-%05d", i)))
	}
	res, err := st.BatchUpsertRules(ctx, first)
	require.NoError(t, err)
	require.Equal(t, existing, res.Inserted)
	require.Zero(t, res.Updated)

	all := make([]guard.Rule, 0, existing+added)
	for i := 0; i < existing+added; i++ {
		all = append(all, keywordRule(fmt.Sprintf("kw-%05d", i)))
	}
	res, err = st.BatchUpsertRules(ctx, all)
	require.NoError(t, err, "10,000 rows must not hit the parameter limit")
	require.Equal(t, added, res.Inserted)
	require.Equal(t, existing, res.Updated)

	require.Equal(t, existing+added, countKeywordRules(t, db))

	// The overwritten rows carry a bumped version; the new ones start at 1.
	var version int64
	require.NoError(t, db.QueryRow(
		`SELECT version FROM gatex_guard_rules WHERE rule_type = 'keyword' AND pattern = 'kw-00000'`).Scan(&version))
	require.EqualValues(t, 2, version)
	require.NoError(t, db.QueryRow(
		`SELECT version FROM gatex_guard_rules WHERE rule_type = 'keyword' AND pattern = 'kw-09999'`).Scan(&version))
	require.EqualValues(t, 1, version)
}

// TestStoreBatchUpsertRulesDedupes: two spellings of the same key inside one
// batch collapse to a single row, because the same key twice in one statement
// is a 21000 error that would fail the whole import.
func TestStoreBatchUpsertRulesDedupes(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	res, err := st.BatchUpsertRules(ctx, []guard.Rule{
		keywordRule("Dup"),
		keywordRule("dup "),
		keywordRule("other"),
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.Inserted+res.Updated, "the two spellings collapse to one row")
	require.Equal(t, 2, res.Inserted)
	require.Zero(t, res.Updated)
	require.Equal(t, 2, countKeywordRules(t, db))

	var pattern string
	require.NoError(t, db.QueryRow(
		`SELECT pattern FROM gatex_guard_rules WHERE rule_type = 'keyword' AND pattern = 'dup'`).Scan(&pattern))
	require.Equal(t, "dup", pattern)
}

// TestStoreBatchUpsertRulesRejectsBuiltin: a builtin row in the batch fails the
// whole import, because the ON CONFLICT target excludes builtin and the row
// would be inserted as a second row for a detector code that must be unique.
func TestStoreBatchUpsertRulesRejectsBuiltin(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	batch := []guard.Rule{
		keywordRule("kw-1"),
		keywordRule("kw-2"),
		{
			RuleType:     guard.RuleTypeBuiltin,
			DetectorCode: guard.DetectorCodeEmail,
			Action:       guard.ActionWarn,
			DataLevel:    3,
			Enabled:      true,
		},
	}
	_, err := st.BatchUpsertRules(ctx, batch)
	require.ErrorIs(t, err, guard.ErrBuiltinRuleProtected)

	require.Zero(t, countKeywordRules(t, db), "the whole batch is refused, not just the builtin row")

	var builtins int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'builtin'`).Scan(&builtins))
	require.Equal(t, 12, builtins, "the seeded recognisers are untouched")
}

// TestStoreBatchUpsertRulesConcurrent: two imports of the same key set in
// opposite orders must both succeed. The DAO sorts the batch by (rule_type,
// pattern) before writing, which is what keeps the two transactions from
// deadlocking on each other's row locks.
func TestStoreBatchUpsertRulesConcurrent(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	const n = 2000
	asc := make([]guard.Rule, 0, n)
	desc := make([]guard.Rule, 0, n)
	for i := 0; i < n; i++ {
		asc = append(asc, keywordRule(fmt.Sprintf("cc-%05d", i)))
	}
	for i := n - 1; i >= 0; i-- {
		desc = append(desc, keywordRule(fmt.Sprintf("cc-%05d", i)))
	}

	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = st.BatchUpsertRules(ctx, asc)
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = st.BatchUpsertRules(ctx, desc)
	}()
	wg.Wait()

	require.NoError(t, errs[0], "the ascending import must not deadlock")
	require.NoError(t, errs[1], "the descending import must not deadlock")
	require.Equal(t, n, countKeywordRules(t, db), "the key set is exactly the union")
}

// ---------------------------------------------------------------------------
// Snapshots
// ---------------------------------------------------------------------------

// TestStorePublishSnapshot: a publication appends a version, points the policy
// at it and leaves the policy's optimistic lock alone.
func TestStorePublishSnapshot(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	before, err := st.GetPolicy(ctx)
	require.NoError(t, err)

	payload := json.RawMessage(`{"rules":[]}`)
	rec, err := st.PublishSnapshot(ctx, 3, "checksum-abc", payload, "first publication", 42)
	require.NoError(t, err)
	require.EqualValues(t, 1, rec.Version)
	require.Equal(t, 3, rec.RuleCount)
	require.Equal(t, "checksum-abc", rec.Checksum)
	require.Equal(t, "first publication", rec.Note)
	require.Equal(t, guard.SnapshotStatusPublished, rec.Status)
	require.NotNil(t, rec.PublishedBy)
	require.EqualValues(t, 42, *rec.PublishedBy)
	// jsonb normalises whitespace, so the document is compared, not the bytes.
	require.JSONEq(t, string(payload), string(rec.Payload))

	pol, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.Equal(t, rec.Version, pol.ActiveSnapshotVersion)
	require.Equal(t, before.PolicyVersion, pol.PolicyVersion, "a publication does not bump the optimistic lock")

	// A nil payload is stored as NULL and reads back as nil.
	rec2, err := st.PublishSnapshot(ctx, 0, "checksum-def", nil, "", 0)
	require.NoError(t, err)
	require.Nil(t, rec2.Payload)
	require.Nil(t, rec2.PublishedBy, "actor 0 means anonymous")

	// The history is newest first.
	rows, total, err := st.ListSnapshots(ctx, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, rows, 2)
	require.Equal(t, rec2.Version, rows[0].Version)
	require.Equal(t, rec.Version, rows[1].Version)
	require.Greater(t, rows[0].Version, rows[1].Version)

	// The history list must not drag the payload out of TOAST: a published rule
	// set is tens of megabytes.
	require.Nil(t, rows[0].Payload)
	require.Nil(t, rows[1].Payload)
	// The detail read is the only one that loads it.
	detail, err := st.GetSnapshot(ctx, rec.Version)
	require.NoError(t, err)
	require.JSONEq(t, string(payload), string(detail.Payload))
	_, err = st.GetSnapshot(ctx, 1<<40)
	require.ErrorIs(t, err, guard.ErrNotFound)

	// Without the policy row the publication must fail and leave no snapshot
	// behind: every instance would otherwise align on a version nobody points at.
	_, err = db.ExecContext(ctx, `DELETE FROM gatex_guard_policy`)
	require.NoError(t, err)
	_, err = st.PublishSnapshot(ctx, 0, "checksum-orphan", nil, "", 0)
	require.ErrorIs(t, err, guard.ErrNotFound)
	var snapshots int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_guard_snapshots`).Scan(&snapshots))
	require.Equal(t, 2, snapshots, "the failed publication rolled back")
}

// TestStorePublishSnapshotConcurrent: two simultaneous publications both land
// and the policy ends up pointing at the newer one, never at the older.
func TestStorePublishSnapshotConcurrent(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	recs := make([]guard.SnapshotRecord, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			defer wg.Done()
			recs[i], errs[i] = st.PublishSnapshot(ctx, i, fmt.Sprintf("checksum-%d", i), nil, "", int64(i+1))
		}(i)
	}
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.NotEqual(t, recs[0].Version, recs[1].Version, "the identity column hands out distinct versions")

	_, total, err := st.ListSnapshots(ctx, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 2, total, "both publications are recorded")

	pol, err := st.GetPolicy(ctx)
	require.NoError(t, err)
	require.Equal(t, max(recs[0].Version, recs[1].Version), pol.ActiveSnapshotVersion,
		"the active pointer never moves backwards")
}

// ---------------------------------------------------------------------------
// Key policies
// ---------------------------------------------------------------------------

// TestStoreKeyPolicies: one override per API key, upserted in place, listed in
// both orders and deleted exactly once.
func TestStoreKeyPolicies(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	first, err := st.UpsertKeyPolicy(ctx, guard.KeyPolicy{
		APIKeyID: 7, DefaultDataLevel: 2, ExemptMode: guard.ExemptModeNone, Remark: "first",
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, first.DefaultDataLevel)

	second, err := st.UpsertKeyPolicy(ctx, guard.KeyPolicy{
		APIKeyID: 7, DefaultDataLevel: 5, ExemptMode: guard.ExemptModeShadowOnly, Remark: "second",
	})
	require.NoError(t, err)
	require.EqualValues(t, 5, second.DefaultDataLevel)
	require.Equal(t, guard.ExemptModeShadowOnly, second.ExemptMode)

	all, err := st.ListAllKeyPolicies(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1, "the upsert keeps one row per key")
	require.EqualValues(t, 5, all[0].DefaultDataLevel)
	require.Equal(t, "second", all[0].Remark)

	for _, id := range []int64{3, 1, 9, 5} {
		_, err := st.UpsertKeyPolicy(ctx, guard.KeyPolicy{
			APIKeyID: id, DefaultDataLevel: 1, ExemptMode: guard.ExemptModeNone,
		})
		require.NoError(t, err)
	}

	page1, total1, err := st.ListKeyPolicies(ctx, guard.Page{Limit: 2, Offset: 0})
	require.NoError(t, err)
	page2, total2, err := st.ListKeyPolicies(ctx, guard.Page{Limit: 2, Offset: 2})
	require.NoError(t, err)
	require.Equal(t, 5, total1)
	require.Equal(t, 5, total2)
	require.Len(t, page1, 2)
	require.Len(t, page2, 2)

	seen := make(map[int64]struct{}, 4)
	for _, kp := range append(append([]guard.KeyPolicy{}, page1...), page2...) {
		seen[kp.APIKeyID] = struct{}{}
	}
	require.Len(t, seen, 4, "the two windows do not overlap")

	all, err = st.ListAllKeyPolicies(ctx)
	require.NoError(t, err)
	require.Len(t, all, 5)
	for i := 1; i < len(all); i++ {
		require.Less(t, all[i-1].APIKeyID, all[i].APIKeyID, "ListAllKeyPolicies is ordered by api_key_id")
	}

	require.NoError(t, st.DeleteKeyPolicy(ctx, 7))
	require.ErrorIs(t, st.DeleteKeyPolicy(ctx, 7), guard.ErrNotFound)

	_, err = st.UpsertKeyPolicy(ctx, guard.KeyPolicy{
		APIKeyID: 11, DefaultDataLevel: 1, ExemptMode: "nope",
	})
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	_, err = st.UpsertKeyPolicy(ctx, guard.KeyPolicy{
		APIKeyID: 12, DefaultDataLevel: 1, ExemptMode: guard.ExemptModeCategoryExempt,
	})
	require.ErrorIs(t, err, guard.ErrInvalidInput, "category_exempt needs at least one category")
}

// ---------------------------------------------------------------------------
// Audit events
// ---------------------------------------------------------------------------

// TestStoreEventsBatchInsert: 1,200 events span three INSERT statements and all
// of them land; a zero CreatedAt is stamped with the insert instant.
func TestStoreEventsBatchInsert(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	const total = 1200
	events := make([]guard.AuditEvent, 0, total)
	for i := 0; i < total; i++ {
		events = append(events, gatewayEvent(fmt.Sprintf("req-%05d", i)))
	}
	require.NoError(t, st.BatchInsertEvents(ctx, events))

	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_events`).Scan(&n))
	require.Equal(t, total, n, "1,200 rows span three INSERT statements")

	rows, gotTotal, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Equal(t, total, gotTotal)
	require.Len(t, rows, 1)
	require.WithinDuration(t, time.Now(), rows[0].CreatedAt, time.Minute,
		"a zero CreatedAt is stamped with the insert instant, not year 1")
}

// TestStoreEventsTruncation: the caps are applied in Go, so a request with
// thousands of hits is still recorded instead of losing the whole batch.
func TestStoreEventsTruncation(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	hits := make([]guard.AuditHit, 250)
	for i := range hits {
		hits[i] = guard.AuditHit{
			RuleID:    int64(i + 1),
			RuleType:  guard.RuleTypeKeyword,
			Category:  "sensitive",
			Action:    guard.ActionBlock,
			MaskStyle: guard.MaskStyleReplace,
			DataLevel: 5,
			Offset:    i,
			Length:    1,
			Preview:   "***",
		}
	}
	excerpt := strings.Repeat("敏", 2000)

	ev := gatewayEvent("req-truncate")
	ev.FinalAction = guard.ActionBlock
	ev.DataLevel = 5
	ev.HitCount = 250
	ev.Hits = hits
	ev.InputExcerpt = excerpt
	require.NoError(t, st.BatchInsertEvents(ctx, []guard.AuditEvent{ev}))

	rows, _, err := st.ListEvents(ctx, guard.EventFilter{RequestID: "req-truncate"}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	got := rows[0]
	require.Len(t, got.Hits, 200, "hits_json is capped at 200 elements")
	require.Equal(t, 250, got.HitCount, "hit_count keeps the true number")
	require.Empty(t, got.InputExcerpt, "the list does not select the excerpt")

	// The excerpt is read by GetEvent only, so the cap is asserted there.
	detail, err := st.GetEvent(ctx, got.ID)
	require.NoError(t, err)
	require.Equal(t, 1024, utf8.RuneCountInString(detail.InputExcerpt),
		"input_excerpt is capped at 1024 runes")
	require.Equal(t, string([]rune(excerpt)[:1024]), detail.InputExcerpt,
		"the cut lands on a rune boundary")
	require.True(t, utf8.ValidString(detail.InputExcerpt), "the stored excerpt is valid UTF-8")
}

// TestStoreEventsGroupsByDedupKey: one request is one row, so a repeated hit is
// three rows sharing a dedup_key. The grouped view is one line per key, counting
// the rows and spanning their window, with the newest row as the representative.
//
// The two rows of the same key share a created_at on purpose: without the id
// tiebreaker in the LATERAL join both would match and the group would be returned
// twice.
func TestStoreEventsGroupsByDedupKey(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	base := time.Now().UTC().Truncate(time.Second)
	hit := func(id string, at time.Time) guard.AuditEvent {
		ev := gatewayEvent(id)
		ev.FinalAction = guard.ActionMask
		ev.DataLevel = 3
		ev.HitCount = 1
		ev.CreatedAt = at
		ev.DedupKey = "key-a"
		return ev
	}
	clean := gatewayEvent("req-clean")
	clean.CreatedAt = base
	require.NoError(t, st.BatchInsertEvents(ctx, []guard.AuditEvent{
		hit("req-1", base.Add(-2*time.Minute)),
		hit("req-2", base),
		hit("req-3", base),
		clean,
	}))

	groups, total, err := st.ListEventGroups(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 1, total, "a clean pass carries no key and belongs to no group")
	require.Len(t, groups, 1)

	g := groups[0]
	require.Equal(t, "key-a", g.DedupKey)
	require.Equal(t, 3, g.GroupCount)
	require.True(t, base.Add(-2*time.Minute).Equal(g.FirstSeenAt))
	require.True(t, base.Equal(g.LastSeenAt))
	require.Equal(t, "key-a", g.Event.DedupKey)
	require.Contains(t, []string{"req-2", "req-3"}, g.Event.RequestID,
		"the representative is the newest row of the group")
	require.Empty(t, g.Event.InputExcerpt, "the grouped view does not select the excerpt")

	// The filter narrows the rows of the group, and the group is still one line.
	groups, total, err = st.ListEventGroups(ctx,
		guard.EventFilter{RequestID: "req-1"}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, groups, 1)
	require.Equal(t, 1, groups[0].GroupCount)

	// Drilling into the group returns its rows, newest first.
	rows, rowsTotal, err := st.ListEvents(ctx,
		guard.EventFilter{DedupKey: "key-a"}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 3, rowsTotal)
	require.Len(t, rows, 3)
	require.Equal(t, "req-1", rows[2].RequestID, "the oldest row is last")
}

// TestStoreEventsFilters: every filter of the audit list selects the rows it
// claims to, and the time range is half-open.
func TestStoreEventsFilters(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	base := time.Now().UTC().Truncate(time.Second)
	key1, key2 := int64(1), int64(2)
	user10, user11, user12 := int64(10), int64(11), int64(12)
	group100, group200 := int64(100), int64(200)

	events := []guard.AuditEvent{
		{
			RequestID: "req-a", Source: guard.EventSourceGateway, FinalAction: guard.ActionBlock,
			DataLevel: 5, APIKeyID: &key1, UserID: &user10, GroupID: &group100,
			CreatedAt: base.Add(-2 * time.Hour), Decision: decisionOf(guard.ActionBlock, 5),
		},
		{
			RequestID: "req-b", Source: guard.EventSourceGateway, FinalAction: guard.ActionMask,
			DataLevel: 3, APIKeyID: &key1, UserID: &user11, GroupID: &group100,
			CreatedAt: base.Add(-1 * time.Hour), Decision: decisionOf(guard.ActionMask, 3),
		},
		{
			RequestID: "req-c", Source: guard.EventSourceModerationAPI, FinalAction: guard.ActionWarn,
			DataLevel: 3, APIKeyID: &key2, UserID: &user10, GroupID: &group200,
			CreatedAt: base, Decision: decisionOf(guard.ActionWarn, 3),
		},
		{
			RequestID: "req-d", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow,
			DataLevel: 1, CreatedAt: base.Add(-3 * time.Hour), Decision: decisionOf(guard.ActionAllow, 1),
		},
		{
			RequestID: "req-e", Source: guard.EventSourceGateway, FinalAction: guard.ActionShadow,
			DataLevel: 7, APIKeyID: &key2, UserID: &user12, GroupID: &group200,
			CreatedAt: base.Add(-30 * time.Minute), Decision: decisionOf(guard.ActionShadow, 7),
		},
	}
	require.NoError(t, st.BatchInsertEvents(ctx, events))

	cut := base.Add(-90 * time.Minute)
	cases := []struct {
		name   string
		filter guard.EventFilter
		want   int
	}{
		{"request id", guard.EventFilter{RequestID: "req-a"}, 1},
		{"final action", guard.EventFilter{FinalAction: ptr(guard.ActionMask)}, 1},
		{"data level", guard.EventFilter{DataLevel: ptr(int16(3))}, 2},
		{"api key", guard.EventFilter{APIKeyID: &key1}, 2},
		{"user", guard.EventFilter{UserID: &user10}, 2},
		{"group", guard.EventFilter{GroupID: &group100}, 2},
		{"from", guard.EventFilter{From: &cut}, 3},
		{"to", guard.EventFilter{To: &cut}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rows, total, err := st.ListEvents(ctx, c.filter, guard.Page{Limit: 100})
			require.NoError(t, err)
			require.Equal(t, c.want, total)
			require.Len(t, rows, c.want)
		})
	}

	rows, _, err := st.ListEvents(ctx, guard.EventFilter{RequestID: "req-a"}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, guard.ActionBlock, rows[0].FinalAction)
	require.EqualValues(t, 5, rows[0].DataLevel)
	require.EqualValues(t, key1, *rows[0].APIKeyID)
}

// TestStoreEventsGet: one event reads back field for field, and a missing id is
// reported as not found.
func TestStoreEventsGet(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	ev := gatewayEvent("req-get")
	ev.Source = guard.EventSourceModerationAPI
	ev.FinalAction = guard.ActionWarn
	ev.DataLevel = 4
	ev.Protocol = "openai"
	ev.Endpoint = "/v1/chat/completions"
	ev.Model = "gpt-x"
	ev.SensitiveContent = true
	ev.HitCount = 1
	ev.LatencyUS = 1234
	ev.SnapshotVersion = 9
	require.NoError(t, st.BatchInsertEvents(ctx, []guard.AuditEvent{ev}))

	rows, _, err := st.ListEvents(ctx, guard.EventFilter{RequestID: "req-get"}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	got, err := st.GetEvent(ctx, rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, "req-get", got.RequestID)
	require.Equal(t, guard.EventSourceModerationAPI, got.Source)
	require.Equal(t, guard.ActionWarn, got.FinalAction)
	require.EqualValues(t, 4, got.DataLevel)
	require.Equal(t, "openai", got.Protocol)
	require.Equal(t, "/v1/chat/completions", got.Endpoint)
	require.Equal(t, "gpt-x", got.Model)
	require.True(t, got.SensitiveContent)
	require.Equal(t, 1, got.HitCount)
	require.Equal(t, 1234, got.LatencyUS)
	require.EqualValues(t, 9, got.SnapshotVersion)
	require.Empty(t, got.Hits, "a nil hit list is stored as an empty array")

	_, err = st.GetEvent(ctx, rows[0].ID+1000)
	require.ErrorIs(t, err, guard.ErrNotFound)
}

// TestStoreEventsDeleteBefore: the retention sweep removes exactly the rows
// older than the cutoff and reports how many it removed.
func TestStoreEventsDeleteBefore(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	now := time.Now().UTC()
	old := now.Add(-30 * 24 * time.Hour)
	events := []guard.AuditEvent{
		{RequestID: "old-1", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow, DataLevel: 1, CreatedAt: old, Decision: decisionOf(guard.ActionAllow, 1)},
		{RequestID: "old-2", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow, DataLevel: 1, CreatedAt: old, Decision: decisionOf(guard.ActionAllow, 1)},
		{RequestID: "old-3", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow, DataLevel: 1, CreatedAt: old, Decision: decisionOf(guard.ActionAllow, 1)},
		{RequestID: "new-1", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow, DataLevel: 1, CreatedAt: now, Decision: decisionOf(guard.ActionAllow, 1)},
		{RequestID: "new-2", Source: guard.EventSourceGateway, FinalAction: guard.ActionAllow, DataLevel: 1, CreatedAt: now, Decision: decisionOf(guard.ActionAllow, 1)},
	}
	require.NoError(t, st.BatchInsertEvents(ctx, events))

	deleted, err := st.DeleteEventsBefore(ctx, now.Add(-7*24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)

	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_events`).Scan(&n))
	require.Equal(t, 2, n)

	rows, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	for _, r := range rows {
		require.Contains(t, r.RequestID, "new-")
	}
}

// ---------------------------------------------------------------------------
// Transactions
// ---------------------------------------------------------------------------

// TestStoreWithTx: a failing fn rolls its writes back, and a nested WithTx
// joins the outer transaction instead of opening a second one.
func TestStoreWithTx(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)

	boom := errors.New("boom")

	// A failing fn rolls the write back.
	err := st.WithTx(ctx, func(ctx context.Context) error {
		_, err := st.CreateRule(ctx, keywordRule("tx-rollback"))
		require.NoError(t, err)
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.Zero(t, countKeywordRules(t, db), "the rule is rolled back")

	// A nested WithTx joins the outer transaction: the inner failure rolls the
	// outer write back too, which a second transaction could not do.
	err = st.WithTx(ctx, func(ctx context.Context) error {
		if _, err := st.CreateRule(ctx, keywordRule("tx-outer")); err != nil {
			return err
		}
		return st.WithTx(ctx, func(ctx context.Context) error {
			if _, err := st.CreateRule(ctx, keywordRule("tx-inner")); err != nil {
				return err
			}
			return boom
		})
	})
	require.ErrorIs(t, err, boom)
	require.Zero(t, countKeywordRules(t, db), "the inner failure rolls the outer transaction back")

	// A successful nested call commits both writes.
	err = st.WithTx(ctx, func(ctx context.Context) error {
		if _, err := st.CreateRule(ctx, keywordRule("tx-ok-outer")); err != nil {
			return err
		}
		return st.WithTx(ctx, func(ctx context.Context) error {
			_, err := st.CreateRule(ctx, keywordRule("tx-ok-inner"))
			return err
		})
	})
	require.NoError(t, err)
	require.Equal(t, 2, countKeywordRules(t, db))
}
