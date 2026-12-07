//go:build integration

package guard_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

// constraintCase is one statement the schema must reject.
type constraintCase struct {
	name string
	stmt string
	args []any
	// code is the expected SQLSTATE: 23514 CHECK violation, 23505 unique
	// violation, 23502 not-null violation.
	code string
	// constraint is the expected constraint name; empty means "not checked".
	constraint string
}

// assertRejected runs every case and asserts the statement fails with the
// expected SQLSTATE and, when given, the expected constraint name.
func assertRejected(t *testing.T, db *testharness.DB, cases []constraintCase) {
	t.Helper()
	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, c.stmt, c.args...)
			require.Error(t, err, "the schema must reject this statement")
			var pe *pq.Error
			require.True(t, errors.As(err, &pe), "expected a PostgreSQL error, got %v", err)
			require.Equal(t, c.code, string(pe.Code), "SQLSTATE")
			if c.constraint != "" {
				require.Equal(t, c.constraint, pe.Constraint, "constraint name")
			}
		})
	}
}

// jsonArray renders a JSON array of n zeroes, for the hits_json cap tests.
func jsonArray(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "0"
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// TestGuardPolicyConstraints: the single policy row is pinned to id = 1 and
// every enum, range and shape check holds.
func TestGuardPolicyConstraints(t *testing.T) {
	db := testharness.New(t)
	assertRejected(t, db, []constraintCase{
		{
			name:       "second policy row",
			stmt:       `INSERT INTO gatex_guard_policy (id) VALUES (2)`,
			code:       "23514",
			constraint: "gatex_guard_policy_id_check",
		},
		{
			name:       "sensitive_default_action outside the enum",
			stmt:       `UPDATE gatex_guard_policy SET sensitive_default_action = 'nope' WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_sensitive_default_action_check",
		},
		{
			name:       "sensitive_level_threshold below range",
			stmt:       `UPDATE gatex_guard_policy SET sensitive_level_threshold = 0 WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_sensitive_level_threshold_check",
		},
		{
			name:       "sensitive_level_threshold above range",
			stmt:       `UPDATE gatex_guard_policy SET sensitive_level_threshold = 8 WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_sensitive_level_threshold_check",
		},
		{
			name:       "fail_mode outside the enum",
			stmt:       `UPDATE gatex_guard_policy SET fail_mode = 'nope' WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_fail_mode_check",
		},
		{
			name:       "block_http_status outside 4xx",
			stmt:       `UPDATE gatex_guard_policy SET block_http_status = 500 WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_block_http_status_check",
		},
		{
			name:       "header_level_name with a space",
			stmt:       `UPDATE gatex_guard_policy SET header_level_name = 'X Route' WHERE id = 1`,
			code:       "23514",
			constraint: "gatex_guard_policy_header_level_name_check",
		},
		{
			// An array fails the shape check and the field checks alike; which
			// one PostgreSQL reports first is not part of the contract.
			name: "attachment_config is an array",
			stmt: `UPDATE gatex_guard_policy SET attachment_config = '[]'::jsonb WHERE id = 1`,
			code: "23514",
		},
		{
			name:       "attachment_config action outside the enum",
			stmt:       `UPDATE gatex_guard_policy SET attachment_config = '{"action":"nonsense","data_level":5}'::jsonb WHERE id = 1`,
			code:       "23514",
			constraint: "chk_guard_policy_attachment_action",
		},
		{
			name:       "attachment_config level out of range",
			stmt:       `UPDATE gatex_guard_policy SET attachment_config = '{"action":"block","data_level":99}'::jsonb WHERE id = 1`,
			code:       "23514",
			constraint: "chk_guard_policy_attachment_level",
		},
		{
			name:       "attachment_config without a level",
			stmt:       `UPDATE gatex_guard_policy SET attachment_config = '{"action":"block"}'::jsonb WHERE id = 1`,
			code:       "23514",
			constraint: "chk_guard_policy_attachment_level",
		},
	})
}

// TestGuardRulesConstraints: the rule store's cross-column invariants. Every
// case is an INSERT, so a rejected statement leaves no row behind.
func TestGuardRulesConstraints(t *testing.T) {
	db := testharness.New(t)
	assertRejected(t, db, []constraintCase{
		{
			name:       "whitelist with a masking action",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action) VALUES ('whitelist', 'wl-mask', 'mask')`,
			code:       "23514",
			constraint: "chk_guard_whitelist_action",
		},
		{
			name:       "non-whitelist with the allow action",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action) VALUES ('keyword', 'kw-allow', 'allow')`,
			code:       "23514",
			constraint: "chk_guard_non_whitelist_action",
		},
		{
			name:       "builtin without a detector code",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, action, source) VALUES ('builtin', 'block', 'builtin')`,
			code:       "23514",
			constraint: "chk_guard_builtin_code",
		},
		{
			name:       "non-builtin with a detector code",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, detector_code, action) VALUES ('keyword', 'kw-det', 'phone_cn', 'block')`,
			code:       "23514",
			constraint: "chk_guard_builtin_code",
		},
		{
			name:       "non-builtin with an empty pattern",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, action) VALUES ('keyword', 'block')`,
			code:       "23514",
			constraint: "chk_guard_non_builtin_pattern",
		},
		{
			name:       "non-builtin with an over-long pattern",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action) VALUES ('keyword', $1, 'block')`,
			args:       []any{strings.Repeat("a", 501)},
			code:       "23514",
			constraint: "chk_guard_non_builtin_pattern",
		},
		{
			name:       "builtin with a pattern",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, detector_code, action, source) VALUES ('builtin', 'x', 'new_code', 'block', 'builtin')`,
			code:       "23514",
			constraint: "chk_guard_builtin_pattern",
		},
		{
			name:       "builtin with a manual source",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, detector_code, action, source) VALUES ('builtin', 'new_code', 'block', 'manual')`,
			code:       "23514",
			constraint: "chk_guard_builtin_source",
		},
		{
			name:       "non-regex with an anchor prefix",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, anchor_prefix, action) VALUES ('keyword', 'kw-anchor', 'EMP-', 'block')`,
			code:       "23514",
			constraint: "chk_guard_anchor_only_regex",
		},
		{
			name:       "data_level below range",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action, data_level) VALUES ('keyword', 'kw-lvl0', 'block', 0)`,
			code:       "23514",
			constraint: "gatex_guard_rules_data_level_check",
		},
		{
			name:       "data_level above range",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action, data_level) VALUES ('keyword', 'kw-lvl8', 'block', 8)`,
			code:       "23514",
			constraint: "gatex_guard_rules_data_level_check",
		},
		{
			name:       "zero priority",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action, priority) VALUES ('keyword', 'kw-prio0', 'block', 0)`,
			code:       "23514",
			constraint: "gatex_guard_rules_priority_check",
		},
		{
			name:       "negative priority",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action, priority) VALUES ('keyword', 'kw-prio', 'block', -1)`,
			code:       "23514",
			constraint: "gatex_guard_rules_priority_check",
		},
	})
}

// TestGuardRulesLegalInsertsAndUniqueness: the three non-builtin kinds insert
// cleanly, and the two partial unique indexes reject duplicates.
func TestGuardRulesLegalInsertsAndUniqueness(t *testing.T) {
	ctx := context.Background()
	db := testharness.New(t)

	legal := []struct {
		name string
		stmt string
	}{
		{
			name: "keyword",
			stmt: `INSERT INTO gatex_guard_rules (rule_type, category, pattern, action, data_level, priority)
			       VALUES ('keyword', 'sensitive', 'internal-codename', 'block', 5, 30)`,
		},
		{
			name: "whitelist",
			stmt: `INSERT INTO gatex_guard_rules (rule_type, category, pattern, action)
			       VALUES ('whitelist', 'general', 'acme-corp', 'allow')`,
		},
		{
			name: "regex with an anchor prefix",
			stmt: `INSERT INTO gatex_guard_rules (rule_type, category, name, pattern, anchor_prefix, action, data_level)
			       VALUES ('regex', 'general', 'employee id', 'EMP-[0-9]{6}', 'EMP-', 'mask', 4)`,
		},
	}
	for _, c := range legal {
		t.Run(c.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, c.stmt)
			require.NoError(t, err)
		})
	}

	assertRejected(t, db, []constraintCase{
		{
			name:       "duplicate rule_type and pattern",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, pattern, action) VALUES ('keyword', 'internal-codename', 'warn')`,
			code:       "23505",
			constraint: "uq_gatex_guard_rules_type_pattern",
		},
		{
			name:       "duplicate builtin detector code",
			stmt:       `INSERT INTO gatex_guard_rules (rule_type, detector_code, action, source) VALUES ('builtin', 'phone_cn', 'block', 'builtin')`,
			code:       "23505",
			constraint: "uq_gatex_guard_rules_builtin_code",
		},
	})
}

// TestGuardKeyPoliciesConstraints: the per-key level and exemption shape.
func TestGuardKeyPoliciesConstraints(t *testing.T) {
	ctx := context.Background()
	db := testharness.New(t)

	assertRejected(t, db, []constraintCase{
		{
			name:       "exempt_mode outside the enum",
			stmt:       `INSERT INTO gatex_guard_key_policies (api_key_id, exempt_mode) VALUES (1, 'nope')`,
			code:       "23514",
			constraint: "gatex_guard_key_policies_exempt_mode_check",
		},
		{
			name:       "default_data_level below range",
			stmt:       `INSERT INTO gatex_guard_key_policies (api_key_id, default_data_level) VALUES (2, 0)`,
			code:       "23514",
			constraint: "gatex_guard_key_policies_default_data_level_check",
		},
		{
			name:       "default_data_level above range",
			stmt:       `INSERT INTO gatex_guard_key_policies (api_key_id, default_data_level) VALUES (3, 8)`,
			code:       "23514",
			constraint: "gatex_guard_key_policies_default_data_level_check",
		},
		{
			name:       "category_exempt with no categories",
			stmt:       `INSERT INTO gatex_guard_key_policies (api_key_id, exempt_mode, exempt_categories) VALUES (4, 'category_exempt', '[]'::jsonb)`,
			code:       "23514",
			constraint: "chk_guard_key_policies_category_exempt",
		},
		{
			name:       "exempt_categories is an object",
			stmt:       `INSERT INTO gatex_guard_key_policies (api_key_id, exempt_categories) VALUES (5, '{}'::jsonb)`,
			code:       "23514",
			constraint: "gatex_guard_key_policies_exempt_categories_check",
		},
	})

	_, err := db.ExecContext(ctx, `
		INSERT INTO gatex_guard_key_policies (api_key_id, default_data_level, exempt_mode, exempt_categories)
		VALUES (6, 3, 'category_exempt', '["pii"]'::jsonb)`)
	require.NoError(t, err, "category_exempt with a non-empty category list is legal")
}

// TestGuardSnapshotsConstraints: a snapshot always carries a checksum, a known
// status and a non-negative rule count.
func TestGuardSnapshotsConstraints(t *testing.T) {
	db := testharness.New(t)
	assertRejected(t, db, []constraintCase{
		{
			name: "checksum is NULL",
			stmt: `INSERT INTO gatex_guard_snapshots (checksum) VALUES (NULL)`,
			code: "23502",
		},
		{
			name:       "status outside the enum",
			stmt:       `INSERT INTO gatex_guard_snapshots (checksum, status) VALUES ('abc', 'nope')`,
			code:       "23514",
			constraint: "gatex_guard_snapshots_status_check",
		},
		{
			name:       "negative rule_count",
			stmt:       `INSERT INTO gatex_guard_snapshots (checksum, rule_count) VALUES ('abc', -1)`,
			code:       "23514",
			constraint: "gatex_guard_snapshots_rule_count_check",
		},
	})
}

// TestGuardEventsConstraints: the audit row's enums, lengths and the hits_json
// array cap.
func TestGuardEventsConstraints(t *testing.T) {
	ctx := context.Background()
	db := testharness.New(t)

	assertRejected(t, db, []constraintCase{
		{
			name:       "final_action outside the enum",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action) VALUES ('r1', 'gateway', 'nope')`,
			code:       "23514",
			constraint: "gatex_guard_events_final_action_check",
		},
		{
			name:       "source outside the enum",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action) VALUES ('r2', 'nope', 'allow')`,
			code:       "23514",
			constraint: "gatex_guard_events_source_check",
		},
		{
			name:       "empty request_id",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action) VALUES ('', 'gateway', 'allow')`,
			code:       "23514",
			constraint: "gatex_guard_events_request_id_check",
		},
		{
			name:       "request_id over 128 characters",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action) VALUES ($1, 'gateway', 'allow')`,
			args:       []any{strings.Repeat("r", 129)},
			code:       "23514",
			constraint: "gatex_guard_events_request_id_check",
		},
		{
			name:       "data_level below range",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action, data_level) VALUES ('r3', 'gateway', 'allow', 0)`,
			code:       "23514",
			constraint: "gatex_guard_events_data_level_check",
		},
		{
			name:       "input_excerpt over 1024 characters",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action, input_excerpt) VALUES ('r4', 'gateway', 'allow', $1)`,
			args:       []any{strings.Repeat("x", 1025)},
			code:       "23514",
			constraint: "gatex_guard_events_input_excerpt_check",
		},
		{
			name:       "hits_json is an object",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action, hits_json) VALUES ('r5', 'gateway', 'allow', '{}'::jsonb)`,
			code:       "23514",
			constraint: "chk_guard_events_hits_json",
		},
		{
			name:       "hits_json over the 200 element cap",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action, hits_json) VALUES ('r6', 'gateway', 'allow', $1::jsonb)`,
			args:       []any{jsonArray(201)},
			code:       "23514",
			constraint: "chk_guard_events_hits_json",
		},
		{
			name:       "negative latency_us",
			stmt:       `INSERT INTO gatex_guard_events (request_id, source, final_action, latency_us) VALUES ('r7', 'gateway', 'allow', -1)`,
			code:       "23514",
			constraint: "gatex_guard_events_latency_us_check",
		},
	})

	_, err := db.ExecContext(ctx, `
		INSERT INTO gatex_guard_events (request_id, source, final_action, hits_json)
		VALUES ('ok-200', 'gateway', 'allow', $1::jsonb)`, jsonArray(200))
	require.NoError(t, err, "exactly 200 hits is legal")
}
