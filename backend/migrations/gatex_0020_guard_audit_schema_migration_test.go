//go:build unit

package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// readGuardAuditSchemaMigration loads the audit schema migration once per test.
func readGuardAuditSchemaMigration(t *testing.T) string {
	t.Helper()

	content, err := FS.ReadFile("gatex_0020_guard_audit_schema.sql")
	require.NoError(t, err)

	return string(content)
}

func TestMigration0020AddsTheAuditColumns(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardAuditSchemaMigration(t))), " ")

	// The policy carries the retention mode; the audit row carries the mode that
	// produced its own excerpt, so a row is never read under a later policy.
	require.Contains(t, sql, "ALTER TABLE gatex_guard_policy")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS audit_excerpt_mode TEXT NOT NULL DEFAULT 'raw_excerpt'")

	// One row per audited request: the mode, the decision the console renders,
	// the key that groups repeats of the same hit, and the two index projections
	// the console filters and sorts on.
	require.Contains(t, sql, "ALTER TABLE gatex_guard_events")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS excerpt_mode TEXT NOT NULL DEFAULT ''")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS decision_json JSONB NOT NULL DEFAULT '{}'::jsonb")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS dedup_key TEXT NOT NULL DEFAULT ''")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS policy_version BIGINT NOT NULL DEFAULT 0")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS attachment_hit BOOLEAN NOT NULL DEFAULT FALSE")
	require.Equal(t, 6, strings.Count(sql, "ADD COLUMN IF NOT EXISTS"),
		"the policy column plus the five event columns, and nothing else")
}

// TestMigration0020DoesNotValidateTheEventsChecks: gatex_guard_events is one row
// per audited request, so a validating ADD CONSTRAINT would scan tens of
// millions of rows under ACCESS EXCLUSIVE. With the 5s lock_timeout that either
// times out and rolls back the whole file (the instance refuses to start) or
// blocks the audit worker's INSERTs for the length of the scan and drops rows on
// the compliance path. NOT VALID applies to new rows only.
func TestMigration0020DoesNotValidateTheEventsChecks(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardAuditSchemaMigration(t))), " ")

	require.Contains(t, sql, "CHECK (excerpt_mode IN ('', 'strict_redacted', 'masked_context', 'raw_excerpt')) NOT VALID")
	require.Contains(t, sql, "CHECK (jsonb_typeof(decision_json) = 'object') NOT VALID")
	require.Equal(t, 2, strings.Count(sql, "NOT VALID"), "both event checks, and nothing else")
	// VALIDATE CONSTRAINT would run the same scan: the runner wraps the whole
	// file in one transaction, so the lock ADD took is held until commit.
	require.NotContains(t, sql, "VALIDATE CONSTRAINT")
}

func TestMigration0020PinsTheExcerptModes(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardAuditSchemaMigration(t))), " ")

	// The three modes are the contract of guard.ExcerptMode; a fourth value in
	// the database would be a mode no code path can render.
	require.Contains(t, sql, "chk_guard_policy_audit_excerpt_mode")
	require.Contains(t, sql, "audit_excerpt_mode IN ('strict_redacted', 'masked_context', 'raw_excerpt')")
	// The event column decides whether the console withholds the excerpt, so a
	// misspelt value would silently turn the withholding off. '' is the
	// pre-migration row.
	require.Contains(t, sql, "chk_guard_events_excerpt_mode")
	require.Contains(t, sql, "excerpt_mode IN ('', 'strict_redacted', 'masked_context', 'raw_excerpt')")
}

// TestMigration0020ConvergesThePreReleaseSchema: the file replaces an unreleased
// 0020~0023 set, so a database that ran it still carries the fold columns, the
// payload table and — the dangerous one — the UNIQUE index on (dedup_key,
// dedup_bucket). The new write path is a plain INSERT, so a surviving unique
// index rejects the second row with the same dedup_key (23505) and the audit
// worker drops the batch. On a fresh database every statement here is a no-op.
func TestMigration0020ConvergesThePreReleaseSchema(t *testing.T) {
	sql := strings.Join(strings.Fields(stripLineComments(readGuardAuditSchemaMigration(t))), " ")

	for _, col := range []string{"dedup_bucket", "repeat_count", "last_seen_at", "recent_request_ids", "hit_fields_json"} {
		require.Contains(t, sql, "DROP COLUMN IF EXISTS "+col)
	}
	require.Contains(t, sql, "DROP TABLE IF EXISTS gatex_guard_payloads")

	// The retention mode's default is part of the convergence too: ADD COLUMN IF
	// NOT EXISTS is a no-op on a database that ran the earlier 0020, which created
	// the column with DEFAULT 'masked_context', and the file that flipped the
	// default (the earlier 0023) is gone. Without these two statements that
	// database keeps the old default for every policy row written from now on.
	require.Contains(t, sql,
		"ALTER TABLE gatex_guard_policy ALTER COLUMN audit_excerpt_mode SET DEFAULT 'raw_excerpt'")
	require.Contains(t, sql,
		"UPDATE gatex_guard_policy SET audit_excerpt_mode = 'raw_excerpt' WHERE id = 1 AND audit_excerpt_mode = 'masked_context'")
}

func TestMigration0020IsIdempotent(t *testing.T) {
	sql := readGuardAuditSchemaMigration(t)

	// ADD COLUMN IF NOT EXISTS covers a re-run of the column, and the DO blocks
	// cover the constraints: ADD CONSTRAINT has no IF NOT EXISTS form.
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS")
	require.Contains(t, sql, "DO $$")
	// A constraint name is unique per schema, not per table, so the guard has to
	// name the table it belongs to: without conrelid a same-named constraint on
	// another table would make this block skip the ALTER.
	require.Contains(t, sql,
		"WHERE conname = 'chk_guard_policy_audit_excerpt_mode'\n       AND conrelid = 'gatex_guard_policy'::regclass")
	require.Contains(t, sql,
		"WHERE conname = 'chk_guard_events_excerpt_mode'\n       AND conrelid = 'gatex_guard_events'::regclass")
	require.Contains(t, sql,
		"WHERE conname = 'chk_guard_events_decision_json'\n       AND conrelid = 'gatex_guard_events'::regclass")
}

func TestMigration0020IsSafeForTheRunner(t *testing.T) {
	sql := readGuardAuditSchemaMigration(t)

	// The migration only alters the guard's own tables: no upstream table, no
	// foreign key into one.
	require.NotContains(t, sql, "REFERENCES")
	// The runner rejects CONCURRENTLY outside _notx files.
	require.NotContains(t, sql, "CREATE INDEX CONCURRENTLY")
	require.NotContains(t, sql, "DROP INDEX CONCURRENTLY")
	// The runner owns the transaction: a statement-level BEGIN/COMMIT here would
	// commit half the file. The DO block's own BEGIN is a PL/pgSQL block opener,
	// not a transaction control statement, so the assertions are on the
	// statement forms.
	require.NotContains(t, sql, "\nBEGIN;")
	require.NotContains(t, sql, "\nCOMMIT;")
	require.NotContains(t, sql, "ROLLBACK")
	// A bounded lock wait keeps the migration from blocking the fleet.
	require.Contains(t, sql, "SET LOCAL lock_timeout")
}
