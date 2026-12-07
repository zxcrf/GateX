//go:build integration

package guard_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/migrations"
)

// guardTables are the five tables migration gatex_0017_guard_security.sql owns.
var guardTables = []string{
	"gatex_guard_policy",
	"gatex_guard_rules",
	"gatex_guard_key_policies",
	"gatex_guard_snapshots",
	"gatex_guard_events",
}

// guardTablesRegclass is guardTables as a SQL literal list, so the foreign-key
// queries below need no array parameter.
const guardTablesRegclass = `'gatex_guard_policy'::regclass, 'gatex_guard_rules'::regclass, ` +
	`'gatex_guard_key_policies'::regclass, 'gatex_guard_snapshots'::regclass, ` +
	`'gatex_guard_events'::regclass`

// TestGuardSchemaTablesExist: the migration creates all five tables.
func TestGuardSchemaTablesExist(t *testing.T) {
	db := testharness.New(t)
	for _, tbl := range guardTables {
		var reg *string
		require.NoError(t, db.QueryRow(`SELECT to_regclass($1)::text`, tbl).Scan(&reg))
		require.NotNil(t, reg, "%s must exist", tbl)
	}
}

// TestGuardPolicySingleRowWithDefaults: the policy table holds exactly one row
// and the migration seeds it with the documented defaults.
func TestGuardPolicySingleRowWithDefaults(t *testing.T) {
	db := testharness.New(t)

	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_policy`).Scan(&rows))
	require.Equal(t, 1, rows, "the policy is a single row")

	var (
		id              int16
		enabled         bool
		failMode        string
		threshold       int16
		sensitiveAction string
		recalcAfterMask bool
		policyVersion   int64
		activeSnapshot  int64
		blockStatus     int
		sampleRate      int16
		retentionDays   int
	)
	require.NoError(t, db.QueryRow(`
		SELECT id, enabled, fail_mode, sensitive_level_threshold, sensitive_default_action,
		       recalculate_level_after_mask, policy_version, active_snapshot_version,
		       block_http_status, audit_sample_rate, audit_retention_days
		  FROM gatex_guard_policy`).Scan(
		&id, &enabled, &failMode, &threshold, &sensitiveAction, &recalcAfterMask,
		&policyVersion, &activeSnapshot, &blockStatus, &sampleRate, &retentionDays))

	require.EqualValues(t, 1, id)
	require.False(t, enabled)
	require.Equal(t, "fail_open", failMode)
	require.EqualValues(t, 4, threshold)
	require.Equal(t, "hard_filter", sensitiveAction)
	require.False(t, recalcAfterMask)
	require.EqualValues(t, 1, policyVersion)
	require.EqualValues(t, 0, activeSnapshot)
	require.Equal(t, 403, blockStatus)
	require.EqualValues(t, 100, sampleRate)
	require.Equal(t, 90, retentionDays)
}

// TestGuardBuiltinRulesSeeded: the twelve builtin recognisers are present. The
// six of gatex_0017 are checked field by field below; the six of gatex_0018 are
// only counted here.
func TestGuardBuiltinRulesSeeded(t *testing.T) {
	db := testharness.New(t)

	var builtins int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'builtin'`).Scan(&builtins))
	require.Equal(t, 12, builtins)

	cases := []struct {
		detectorCode string
		action       string
		maskStyle    string
		dataLevel    int16
		priority     int16
	}{
		{"phone_cn", "mask", "keep_3_4", 4, 10},
		{"id_card_cn", "mask", "replace", 5, 10},
		{"bank_card", "mask", "keep_last_4", 5, 10},
		{"email", "warn", "keep_domain", 3, 20},
		{"private_key", "block", "replace", 7, 1},
		{"cloud_ak_sk", "block", "replace", 7, 1},
	}
	for _, c := range cases {
		t.Run(c.detectorCode, func(t *testing.T) {
			var (
				ruleType  string
				source    string
				enabled   bool
				action    string
				maskStyle string
				dataLevel int16
				priority  int16
			)
			require.NoError(t, db.QueryRow(`
				SELECT rule_type, source, enabled, action, mask_style, data_level, priority
				  FROM gatex_guard_rules
				 WHERE rule_type = 'builtin' AND detector_code = $1`, c.detectorCode).Scan(
				&ruleType, &source, &enabled, &action, &maskStyle, &dataLevel, &priority))
			require.Equal(t, "builtin", ruleType)
			require.Equal(t, "builtin", source)
			require.True(t, enabled)
			require.Equal(t, c.action, action)
			require.Equal(t, c.maskStyle, maskStyle)
			require.EqualValues(t, c.dataLevel, dataLevel)
			require.EqualValues(t, c.priority, priority)
		})
	}
}

// TestGuardMigrationIsIdempotentOnEmptyDatabase: the file is re-executable
// verbatim. This is the only test that pays for a full migration run.
func TestGuardMigrationIsIdempotentOnEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	db := testharness.NewEmpty(t)
	require.NoError(t, repository.ApplyMigrations(ctx, db.DB))

	sqlText, err := migrations.FS.ReadFile("gatex_0017_guard_security.sql")
	require.NoError(t, err)

	for i := 1; i <= 2; i++ {
		_, err = db.ExecContext(ctx, string(sqlText))
		require.NoError(t, err, "re-execution %d must be a no-op", i)
	}

	var policies, builtins int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_policy`).Scan(&policies))
	require.Equal(t, 1, policies, "the policy row is not duplicated")
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_guard_rules WHERE rule_type = 'builtin'`).Scan(&builtins))
	require.Equal(t, 12, builtins, "the builtin rules are not duplicated")
}

// TestGuardMigrationRerunKeepsAdminEdits: the builtin seed uses
// ON CONFLICT ... DO NOTHING, so an administrator's edits survive a re-run.
func TestGuardMigrationRerunKeepsAdminEdits(t *testing.T) {
	ctx := context.Background()
	db := testharness.New(t)

	_, err := db.ExecContext(ctx, `
		UPDATE gatex_guard_rules
		   SET enabled = FALSE, action = 'warn', data_level = 2
		 WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`)
	require.NoError(t, err)

	sqlText, err := migrations.FS.ReadFile("gatex_0017_guard_security.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(sqlText))
	require.NoError(t, err)

	var (
		enabled   bool
		action    string
		dataLevel int16
	)
	require.NoError(t, db.QueryRow(`
		SELECT enabled, action, data_level
		  FROM gatex_guard_rules
		 WHERE rule_type = 'builtin' AND detector_code = 'phone_cn'`).Scan(&enabled, &action, &dataLevel))
	require.False(t, enabled, "the administrator's disable survives")
	require.Equal(t, "warn", action, "the administrator's action survives")
	require.EqualValues(t, 2, dataLevel, "the administrator's level survives")
}

// TestGuardSchemaLeavesUpstreamUntouched: the guard owns only its own tables.
// No foreign key touches them, no trigger is added to the upstream tables and
// the upstream account contract still rides in accounts.extra.
func TestGuardSchemaLeavesUpstreamUntouched(t *testing.T) {
	db := testharness.New(t)

	var fks int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*)
		  FROM pg_constraint
		 WHERE contype = 'f'
		   AND (conrelid IN (`+guardTablesRegclass+`) OR confrelid IN (`+guardTablesRegclass+`))`).Scan(&fks))
	require.Zero(t, fks, "the guard tables carry no foreign key, in either direction")

	var triggers int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*)
		  FROM pg_trigger t
		  JOIN pg_class c ON c.oid = t.tgrelid
		 WHERE c.relname IN ('accounts', 'api_keys', 'users', 'groups')
		   AND t.tgname ILIKE '%guard%'`).Scan(&triggers))
	require.Zero(t, triggers, "no guard trigger is installed on an upstream table")

	var extraType string
	require.NoError(t, db.QueryRow(`
		SELECT data_type
		  FROM information_schema.columns
		 WHERE table_schema = current_schema()
		   AND table_name = 'accounts'
		   AND column_name = 'extra'`).Scan(&extraType))
	require.Equal(t, "jsonb", extraType, "accounts.extra still carries the guard contract")
}
