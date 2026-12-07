//go:build unit

package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// readGuardContentRulesLevelMigration loads the content-rule level migration
// once per test.
func readGuardContentRulesLevelMigration(t *testing.T) string {
	t.Helper()

	content, err := FS.ReadFile("gatex_0022_guard_content_rules_level.sql")
	require.NoError(t, err)

	return string(content)
}

// TestMigration0022PinsContentRulesToOne: a content-compliance rule carries no
// enterprise data level. L1-L7 says how damaging it is for THIS company's data to
// leave the perimeter, and a slur or a prompt-injection marker is not company
// data. The routing side effect is the concrete harm: the event's data_level is
// copied from the rule, so a rule whose action was turned down to warn still
// arrives at L5, and anything at or above L4 is what the policy routes through
// hard_filter — an operator asking for a warning silently moved the request onto
// the internal-only compliance path.
func TestMigration0022PinsContentRulesToOne(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardContentRulesLevelMigration(t))), " ")

	require.Contains(t, sql, "UPDATE gatex_guard_rules SET data_level = 1")
	// The seven content_* categories plus prompt_injection, and nothing else: the
	// data-classification categories (pii / secret / classified / infra / general
	// and customer-defined business categories) keep their level.
	require.Contains(t, sql, `category LIKE 'content\_%' ESCAPE '\'`)
	require.Contains(t, sql, "category = 'prompt_injection'")
	require.NotContains(t, sql, "pii")
	require.NotContains(t, sql, "secret")
	require.NotContains(t, sql, "classified")
	require.NotContains(t, sql, "infra")
}

// TestMigration0022CoversEveryRuleType: content compliance is a property of the
// CATEGORY, not of the rule type. A regex rule matching a political phrase is
// content compliance just as much as a keyword rule matching the same phrase, and
// it is just as wrong for it to carry an enterprise level.
//
// Filtering on rule_type would also make this file disagree with the write path:
// normalizeRule pins every content-moderation category to 1 regardless of
// rule_type, so a regex content rule left at 5 here would be forced to 1 the
// first time anyone edited it — the same rule, two answers.
//
// The other rule types are unaffected in practice: builtin rules are the PII
// detectors and their categories are the data-classification ones (pii, secret,
// ...), which the category predicate does not match; whitelist rules are
// exemptions whose data_level the engine never reads, so pinning them to 1 is
// harmless.
func TestMigration0022CoversEveryRuleType(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardContentRulesLevelMigration(t))), " ")

	require.NotContains(t, sql, "rule_type",
		"the predicate must not filter on rule_type: content compliance is a category property")
	require.NotContains(t, sql, "keyword")
	require.NotContains(t, sql, "builtin")
	require.NotContains(t, sql, "regex")
	require.NotContains(t, sql, "whitelist")
}

// TestMigration0022IsIdempotent: AND data_level <> 1 makes a re-run match no row,
// so it is a no-op, and a rule an operator has since re-leveled by hand is not
// rewritten on every start.
func TestMigration0022IsIdempotent(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardContentRulesLevelMigration(t))), " ")

	require.Contains(t, sql, "data_level <> 1")
	require.Equal(t, 1, strings.Count(sql, "UPDATE "), "one UPDATE, and nothing else")
}

// TestMigration0022DoesNotBumpVersion: version is the optimistic lock UpdateRule
// compares against, so bumping it here would fail every edit that was open in the
// console while the migration ran. The migration is not an edit.
func TestMigration0022DoesNotBumpVersion(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardContentRulesLevelMigration(t))), " ")

	require.NotContains(t, sql, "version")
}

// TestMigration0022ChangesDataOnly: the columns and the CHECK constraints already
// exist (gatex_0017), so this file is a data migration. A DDL statement here
// would mean the schema drifted from what the earlier file declares.
func TestMigration0022ChangesDataOnly(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardContentRulesLevelMigration(t))), " ")

	require.NotContains(t, sql, "ALTER TABLE")
	require.NotContains(t, sql, "DROP")
	require.NotContains(t, sql, "CREATE")
	require.NotContains(t, sql, "INSERT")
}

func TestMigration0022IsSafeForTheRunner(t *testing.T) {
	sql := readGuardContentRulesLevelMigration(t)

	// The runner owns the transaction: a statement-level BEGIN/COMMIT here would
	// commit half the file.
	require.NotContains(t, sql, "\nBEGIN;")
	require.NotContains(t, sql, "\nCOMMIT;")
	require.NotContains(t, sql, "ROLLBACK")
	// A bounded lock wait keeps the migration from blocking the fleet.
	require.Contains(t, sql, "SET LOCAL lock_timeout")
}
