//go:build integration

package qos

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

func TestQoS_MigrationsConcurrentBalanceAndModelOverrideSync(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()

	// Migrations gatex_0029, gatex_0031, gatex_0033 and gatex_0034 (QoS) must be safe to re-run idempotently,
	// even after renaming the default queue / templates or deleting a preset template.
	// (gatex_0030 no longer runs: gatex_users is a view since gatex_0033_shared_identity.)
	for _, fname := range []string{"gatex_0029_routing_and_catalog_sources.sql", "gatex_0031_qos_relax_max_wait.sql", "gatex_0033_qos_billing_multiplier.sql", "gatex_0034_qos_queue_code_case.sql", "gatex_0042_qos_v2.sql", "gatex_0044_qos_user_bindings.sql", "gatex_0045_qos_custom_billing_multiplier.sql"} {
		_, err := db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE filename = $1`, fname)
		require.NoError(t, err)
	}
	require.NoError(t, repository.ApplyMigrations(ctx, db.DB))

	svc := New(db.DB, nil, Options{})
	st, err := svc.GetSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, ModeOff, st.GlobalMode)

	// Built-in default queue starts with min=100, max=100 and 4 builtin templates exist.
	qs, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	require.Len(t, qs, 1)
	require.True(t, qs[0].IsDefault)
	require.Equal(t, 100, qs[0].MinPct)
	require.Equal(t, 100, qs[0].MaxPct)
	defaultID := qs[0].ID

	tpls, err := svc.ListTemplates(ctx)
	require.NoError(t, err)
	require.Len(t, tpls, 4)
	for _, tpl := range tpls {
		if tpl.Code == "batch" && tpl.IsBuiltin {
			require.Equal(t, OverflowRetryPool, tpl.DefaultOverflowMode)
		}
		require.Equal(t, WaitDepthModePct, tpl.DefaultWaitDepthMode)
		require.Equal(t, 50, tpl.DefaultWaitDepthValue)
		require.Equal(t, 0, tpl.DefaultPerUserMax)
	}

	// Built-in default queue allows renaming code/name while keeping status/delete/min_pct locked.
	renamedCode := "tier1"
	renamedDef, err := svc.UpdateQueue(ctx, 0, defaultID, UpdateQueueInput{
		Code:            &renamedCode,
		Name:            "Tier 1 基础档",
		Description:     qs[0].Description,
		TemplateID:      qs[0].TemplateID,
		Priority:        qs[0].Priority,
		MaxWaitSeconds:  180,
		OverflowMode:    qs[0].OverflowMode,
		MaxPct:          qs[0].MaxPct,
		HardReserve:     qs[0].HardReserve,
		PerKeyMax:       qs[0].PerKeyMax,
		RoutingPolicyID: qs[0].RoutingPolicyID,
		ProfileISL:      qs[0].ProfileISL,
		ProfileOSL:      qs[0].ProfileOSL,
		ProfileCacheHit: qs[0].ProfileCacheHit,
	})
	require.NoError(t, err)
	require.Equal(t, "tier1", renamedDef.Code)
	require.Equal(t, "Tier 1 基础档", renamedDef.Name)
	require.Equal(t, 180, renamedDef.MaxWaitSeconds)
	_, err = svc.SetQueueEnabled(ctx, 0, defaultID, false)
	require.ErrorIs(t, err, ErrDefaultQueueLocked)
	require.ErrorIs(t, svc.DeleteQueue(ctx, defaultID), ErrDefaultQueueLocked)

	// Built-in templates allow renaming code and deleting.
	tplCode := "tier1-preset"
	updatedTpl, err := svc.UpdateTemplate(ctx, 0, tpls[0].ID, UpdateTemplateInput{
		Code:                   &tplCode,
		Name:                   tpls[0].Name,
		Description:            tpls[0].Description,
		DefaultPriority:        tpls[0].DefaultPriority,
		DefaultMaxWaitSeconds:  300,
		DefaultOverflowMode:    tpls[0].DefaultOverflowMode,
		DefaultRoutingPolicyID: tpls[0].DefaultRoutingPolicyID,
		DefaultProfileISL:      tpls[0].DefaultProfileISL,
		DefaultProfileOSL:      tpls[0].DefaultProfileOSL,
		DefaultProfileCacheHit: tpls[0].DefaultProfileCacheHit,
		DefaultMinPct:          tpls[0].DefaultMinPct,
		DefaultMaxPct:          tpls[0].DefaultMaxPct,
	})
	require.NoError(t, err)
	require.Equal(t, "tier1-preset", updatedTpl.Code)
	require.Equal(t, 300, updatedTpl.DefaultMaxWaitSeconds)
	require.NoError(t, svc.DeleteTemplate(ctx, tpls[len(tpls)-1].ID))
	tplsAfterDel, err := svc.ListTemplates(ctx)
	require.NoError(t, err)
	require.Len(t, tplsAfterDel, 3)

	// Verify routing policy ref check picks up builtin template & default queue references.
	var defPolID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM gatex_routing_policies WHERE code = 'default-affinity'`).Scan(&defPolID))
	refs, err := svc.RoutingPolicyRefs(ctx, defPolID)
	require.NoError(t, err)
	require.NotEmpty(t, refs)

	// Create 20 concurrent goroutines updating/creating queues totaling <= 100% under Advisory Lock.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			code := "concurrent_q_" + itoa(idx)
			_, _ = svc.CreateQueue(ctx, 0, CreateQueueInput{
				Code:           code,
				Name:           "并发队列 " + itoa(idx),
				Priority:       2,
				MaxWaitSeconds: 10,
				OverflowMode:   OverflowRetryPool,
				MinPct:         10,
				MaxPct:         30,
			})
		}(i)
	}
	wg.Wait()

	afterQs, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	sumMin := 0
	var defAfter Queue
	for _, q := range afterQs {
		if q.Enabled {
			sumMin += q.MinPct
		}
		if q.IsDefault {
			defAfter = q
		}
	}
	require.Equal(t, 100, sumMin, "enabled queue min_pct must strictly conserve 100%% under concurrent writes")
	require.GreaterOrEqual(t, defAfter.MaxPct, defAfter.MinPct, "default max_pct must never invert below min_pct")

	// Model override sync test: create a model with override enabled and add/disable/delete a queue.
	var modelID int64
	require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO gatex_models (code, platform, status, access, qos_override_enabled)
VALUES ('deepseek-r1', 'openai', 'draft', 'all', TRUE)
RETURNING id`).Scan(&modelID))

	// Clear concurrent queues leaving just default.
	for _, q := range afterQs {
		if !q.IsDefault {
			require.NoError(t, svc.DeleteQueue(ctx, q.ID))
		}
	}

	qCustom, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code:           "custom_rt",
		Name:           "实时队列",
		Priority:       1,
		MaxWaitSeconds: 3,
		OverflowMode:   OverflowRetryPool,
		MinPct:         40,
		MaxPct:         80,
	})
	require.NoError(t, err)

	// Verify model override row auto-inserted for qCustom and default.
	var ovCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_qos_model_overrides WHERE model_id = $1`, modelID).Scan(&ovCount))
	require.Equal(t, 2, ovCount)

	// Customize model overrides: qCustom=60%, default=40%.
	_, err = svc.SetModelOverrides(ctx, modelID, SetModelOverridesInput{
		RowVersion:         1,
		QoSOverrideEnabled: true,
		Overrides: []ModelOverrideInput{
			{QueueID: qCustom.ID, MinPct: 60, MaxPct: 90},
			{QueueID: defaultID, MinPct: 40, MaxPct: 50},
		},
	})
	require.NoError(t, err)

	// Disabling qCustom must atomically refund 60% back to default (=> default=100%) and push default max_pct >= 100!
	_, err = svc.SetQueueEnabled(ctx, 0, qCustom.ID, false)
	require.NoError(t, err)

	var defMin, defMax, custMin int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT min_pct, max_pct FROM gatex_qos_model_overrides WHERE model_id = $1 AND queue_id = $2`, modelID, defaultID).Scan(&defMin, &defMax))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT min_pct FROM gatex_qos_model_overrides WHERE model_id = $1 AND queue_id = $2`, modelID, qCustom.ID).Scan(&custMin))
	require.Equal(t, 100, defMin)
	require.GreaterOrEqual(t, defMax, 100)
	require.Equal(t, 0, custMin)

	// Cost gate test: insert an unlimited (concurrency=0) fallback source on a published model;
	// creating an overflow_mode='fallback' queue must be rejected with ErrFallbackSourceUnlimited!
	var accID, verID int64
	require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO accounts (name, platform, type, credentials, status, schedulable, concurrency)
VALUES ('unlimited-fb', 'openai', 'apikey', '{}', 'active', true, 0) RETURNING id`).Scan(&accID))
	require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO gatex_model_versions (model_id, version_no, display_name, billing_mode, prices)
VALUES ($1, 1, 'DeepSeek R1', 'token', '{}'::jsonb) RETURNING id`, modelID).Scan(&verID))
	_, err = db.ExecContext(ctx, `
INSERT INTO gatex_model_sources (version_id, account_id, upstream_model, enabled, source_role, fallback_priority)
VALUES ($1, $2, 'deepseek-r1', true, 'fallback', 1)`, verID, accID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1`, verID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gatex_models SET status = 'published', published_version_id = $2 WHERE id = $1`, modelID, verID)
	require.NoError(t, err)

	_, err = svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code:           "blocked_fb",
		Name:           "拦截备源",
		Priority:       1,
		MaxWaitSeconds: 3,
		OverflowMode:   OverflowFallback,
		MinPct:         10,
		MaxPct:         50,
	})
	require.ErrorIs(t, err, ErrFallbackSourceUnlimited)
}

func TestQoS_QueueBillingMultiplierRoundTrip(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	svc := New(db.DB, nil, Options{})
	f := func(v float64) *float64 { return &v }
	minPct := 10

	// Existing queues (the built-in default) read back 1.0x after the migration.
	qs, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	require.Len(t, qs, 1)
	require.Equal(t, 1.0, qs[0].BillingMultiplier)

	// Omitted on create means 1.0x; an explicit tier is stored as given.
	std, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "std", Name: "标准", Priority: 2, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: 10, MaxPct: 50,
	})
	require.NoError(t, err)
	require.Equal(t, 1.0, std.BillingMultiplier)

	premium, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "premium", Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: 10, MaxPct: 80,
		BillingMultiplier: f(1.5),
	})
	require.NoError(t, err)
	require.Equal(t, 1.5, premium.BillingMultiplier)

	up := UpdateQueueInput{
		Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: &minPct, MaxPct: 80,
		BillingMultiplier: f(0.5),
	}
	saved, err := svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.NoError(t, err)
	require.Equal(t, 0.5, saved.BillingMultiplier)

	// Omitted on update keeps the stored tier.
	up.BillingMultiplier = nil
	saved, err = svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.NoError(t, err)
	require.Equal(t, 0.5, saved.BillingMultiplier)

	got, err := svc.GetQueue(ctx, premium.ID)
	require.NoError(t, err)
	require.Equal(t, 0.5, got.BillingMultiplier)

	// Custom multipliers (0.75, 2.25) round-trip cleanly; out-of-range values are refused by validation and column check.
	up.BillingMultiplier = f(0.75)
	saved, err = svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.NoError(t, err)
	require.Equal(t, 0.75, saved.BillingMultiplier)

	up.BillingMultiplier = f(2.25)
	saved, err = svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.NoError(t, err)
	require.Equal(t, 2.25, saved.BillingMultiplier)

	up.BillingMultiplier = f(0.05)
	_, err = svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.ErrorIs(t, err, ErrInvalidInput)
	up.BillingMultiplier = f(10.5)
	_, err = svc.UpdateQueue(ctx, 0, premium.ID, up)
	require.ErrorIs(t, err, ErrInvalidInput)
	_, err = db.ExecContext(ctx, `UPDATE gatex_qos_queues SET billing_multiplier = 0.05 WHERE id = $1`, premium.ID)
	require.Error(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gatex_qos_queues SET billing_multiplier = 10.50 WHERE id = $1`, premium.ID)
	require.Error(t, err)
}

func TestQoS_QueueCodeKeepsCaseAndIsUniqueIgnoringCase(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	svc := New(db.DB, nil, Options{})

	q, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: " Tier  1 ", Name: "经济", Priority: 2, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: 10, MaxPct: 50,
	})
	require.NoError(t, err)
	require.Equal(t, "Tier 1", q.Code)
	got, err := svc.GetQueue(ctx, q.ID)
	require.NoError(t, err)
	require.Equal(t, "Tier 1", got.Code)

	// "tier 1" is the same code as "Tier 1".
	_, err = svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "tier 1", Name: "经济 2", Priority: 2, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: 0, MaxPct: 50,
	})
	require.ErrorIs(t, err, ErrQueueCodeTaken)

	// The default queue can be renamed the same way.
	qs, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	var defaultID int64
	for _, x := range qs {
		if x.IsDefault {
			defaultID = x.ID
		}
	}
	code := "Tier 0"
	def, err := svc.UpdateQueue(ctx, 0, defaultID, UpdateQueueInput{
		Code: &code, Name: "Tier0", Priority: 3, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 100,
	})
	require.NoError(t, err)
	require.Equal(t, "Tier 0", def.Code)

	// The column check refuses what validation refuses.
	for _, bad := range []string{"Tier 1!", " Tier", "Tier  2", "1 Tier"} {
		_, err = db.ExecContext(ctx, `UPDATE gatex_qos_queues SET code = $2 WHERE id = $1`, q.ID, bad)
		require.Error(t, err, bad)
	}
}

func TestQoS_Phase2V2WaitDepthPreTruncateAndOverrideInheritance(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	svc := New(db.DB, nil, Options{})

	// Simulate legacy row > 300 before re-applying gatex_0042_qos_v2.sql.
	_, err := db.ExecContext(ctx, `ALTER TABLE gatex_qos_queues DROP CONSTRAINT IF EXISTS gatex_qos_queues_max_wait_seconds_check`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `ALTER TABLE gatex_qos_queues ADD CONSTRAINT gatex_qos_queues_max_wait_seconds_check CHECK (max_wait_seconds >= 1)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gatex_qos_queues SET max_wait_seconds = 600 WHERE is_default`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE filename = 'gatex_0042_qos_v2.sql'`)
	require.NoError(t, err)
	require.NoError(t, repository.ApplyMigrations(ctx, db.DB))

	qs, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	require.Len(t, qs, 1)
	require.Equal(t, 300, qs[0].MaxWaitSeconds)
	defaultID := qs[0].ID

	// Create queue with wait depth fixed=5, per_user_max=6, group_tag="研发部".
	wdVal := 5
	custom, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "rd_rt", Name: "研发实时", Priority: 1, MaxWaitSeconds: 10,
		WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: &wdVal,
		OverflowMode: OverflowRetryPool, MinPct: 40, MaxPct: 80,
		PerUserMax: 6, GroupTag: "研发部",
	})
	require.NoError(t, err)
	require.Equal(t, WaitDepthModeFixed, custom.WaitDepthMode)
	require.Equal(t, 5, custom.WaitDepthValue)
	require.Equal(t, 6, custom.PerUserMax)
	require.Equal(t, "研发部", custom.GroupTag)

	// Per-model override: omit wait depth for custom (inherit global fixed=5), override default to fixed=2.
	var modelID int64
	require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO gatex_models (code, platform, status, access, qos_override_enabled)
VALUES ('v2-model', 'openai', 'draft', 'all', TRUE) RETURNING id`).Scan(&modelID))
	defMode, defVal := WaitDepthModeFixed, 2
	detail, err := svc.SetModelOverrides(ctx, modelID, SetModelOverridesInput{
		RowVersion: 1, QoSOverrideEnabled: true,
		Overrides: []ModelOverrideInput{
			{QueueID: custom.ID, MinPct: 50, MaxPct: 90},
			{QueueID: defaultID, MinPct: 50, MaxPct: 100, WaitDepthMode: &defMode, WaitDepthValue: &defVal},
		},
	})
	require.NoError(t, err)
	for _, a := range detail.Allocations {
		if a.QueueID == custom.ID {
			require.Nil(t, a.WaitDepthMode)
			require.Equal(t, WaitDepthModeFixed, a.EffectiveWaitDepthMode)
			require.Equal(t, 5, a.EffectiveWaitDepthValue)
		} else if a.QueueID == defaultID {
			require.NotNil(t, a.WaitDepthMode)
			require.Equal(t, WaitDepthModeFixed, *a.WaitDepthMode)
			require.Equal(t, 2, *a.WaitDepthValue)
		}
	}

	// Half-null and out-of-range wait depth overrides must be rejected by the DB CHECK constraint.
	for _, tc := range []struct {
		name string
		mode any
		val  any
	}{
		{"pct_null", "pct", nil},
		{"fixed_null", "fixed", nil},
		{"null_val", nil, 10},
		{"pct_501", "pct", 501},
		{"fixed_neg", "fixed", -1},
	} {
		_, err = db.ExecContext(ctx, `
UPDATE gatex_qos_model_overrides SET wait_depth_mode = $3, wait_depth_value = $4
WHERE model_id = $1 AND queue_id = $2`, modelID, custom.ID, tc.mode, tc.val)
		require.Error(t, err, tc.name)
	}
}

func TestQoS_PruneUsageMetaRetention(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	svc := New(db.DB, nil, Options{UsageMetaRetentionDays: 31})

	_, err := db.ExecContext(ctx, `
INSERT INTO gatex_qos_usage_meta (request_id, qos_queue_id, qos_queue_code, qos_billing_multiplier, created_at)
VALUES
  ('req-expired-1', 1, 'default', 1.00, NOW() - interval '35 days'),
  ('req-recent-1', 1, 'default', 1.50, NOW())`)
	require.NoError(t, err)

	deleted, err := svc.PruneUsageMeta(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)

	var remaining []string
	rows, err := db.QueryContext(ctx, `SELECT request_id FROM gatex_qos_usage_meta ORDER BY request_id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rid string
		require.NoError(t, rows.Scan(&rid))
		remaining = append(remaining, rid)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"req-recent-1"}, remaining)
}

func TestQoS_UserBindingsAndDeleteCleanup(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	svc := New(db.DB, nil, Options{})

	var rootID, teamID, userID, nativeID, key1ID, key2ID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO gatex_teams (id, code, name, kind, path, depth) VALUES (900, 'root', 'Root', 'root', '/900/', 0) RETURNING id`).Scan(&rootID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO gatex_teams (id, code, name, parent_id, kind, path, depth) VALUES (901, 'qos-u-team', 'QoS User Team', $1, 'business', '/900/901/', 1) RETURNING id`, rootID).Scan(&teamID))
	// A GateX-managed user must belong to a live team when the transaction commits (gatex_users_has_team).
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO gatex_users (email, password_hash, display_name) VALUES ('qosu@example.com', 'x', 'QoS User') RETURNING id`).Scan(&userID))
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('qosu@synthetic.test', 'x', 'user') RETURNING id`).Scan(&nativeID))
	_, err = tx.ExecContext(ctx, `INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) VALUES ($1, $2, 'team_member', $3)`, userID, teamID, nativeID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, 'sk-qosu-1', 'k1', 'active') RETURNING id`, nativeID).Scan(&key1ID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, 'sk-qosu-2', 'k2', 'active') RETURNING id`, nativeID).Scan(&key2ID))

	qUser, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "u-rt", Name: "用户实时队列", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 20, MaxPct: 80,
	})
	require.NoError(t, err)
	qKey, err := svc.CreateQueue(ctx, 0, CreateQueueInput{
		Code: "k-batch", Name: "Key 批量队列", Priority: 4, MaxWaitSeconds: 20, OverflowMode: OverflowFailFast, MinPct: 10, MaxPct: 50,
	})
	require.NoError(t, err)

	require.NoError(t, svc.BindQueueUsers(ctx, 0, qUser.ID, BindUsersInput{UserIDs: []int64{userID}, Mode: "add"}))
	require.NoError(t, svc.BindQueueKeys(ctx, 0, qKey.ID, BindKeysInput{APIKeyIDs: []int64{key2ID}, Mode: "add"}))

	// qUser should report 1 bound user and 1 effective key (key1 inherited; key2 explicitly on qKey).
	gotU, err := svc.GetQueue(ctx, qUser.ID)
	require.NoError(t, err)
	require.Equal(t, 1, gotU.BoundUserCount)
	require.Equal(t, 1, gotU.BoundKeyCount)

	keys, total, err := svc.ListBindableKeys(ctx, KeyQuery{QueueID: &qUser.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, key1ID, keys[0].APIKeyID)
	require.True(t, keys[0].InheritedFromUser)
	require.NotNil(t, keys[0].UserQueueID)
	require.Equal(t, qUser.ID, *keys[0].UserQueueID)

	// Assignable list for qUser must include key1 (inherited) and key2 (on qKey).
	assignable, aTotal, err := svc.ListBindableKeys(ctx, KeyQuery{Unbound: true, AssignableForQueueID: qUser.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 2, aTotal)
	require.Len(t, assignable, 2)

	// Snapshot resolves precedence: key2 -> qKey, key1 -> qUser.
	snap, err := svc.st.loadSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, qUser.ID, snap.ResolveEffectiveContext(nativeID, key1ID, 0).QueueID)
	require.Equal(t, qKey.ID, snap.ResolveEffectiveContext(nativeID, key2ID, 0).QueueID)

	// ListBindableUsers returns the bound user with teams and key_count, supports team search and assignable_for_queue_id.
	users, uTotal, err := svc.ListBindableUsers(ctx, UserQuery{QueueID: &qUser.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, uTotal)
	require.Equal(t, 2, users[0].KeyCount)
	require.Equal(t, []string{"QoS User Team"}, users[0].Teams)

	byTeam, btTotal, err := svc.ListBindableUsers(ctx, UserQuery{Search: "QoS User Team", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, btTotal)
	require.Equal(t, userID, byTeam[0].UserID)

	_, auTotal, err := svc.ListBindableUsers(ctx, UserQuery{AssignableForQueueID: qUser.ID, Search: "qosu@example.com", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 0, auTotal)

	// Disabling qKey keeps its explicitly bound key visible in listBindableKeys for inspection/unbinding.
	_, err = svc.SetQueueEnabled(ctx, 0, qKey.ID, false)
	require.NoError(t, err)
	disKeys, disTotal, err := svc.ListBindableKeys(ctx, KeyQuery{QueueID: &qKey.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, disTotal)
	require.Equal(t, key2ID, disKeys[0].APIKeyID)
	// Disabling qUser hides inherited keys from its list (they fall back to default).
	_, err = svc.SetQueueEnabled(ctx, 0, qUser.ID, false)
	require.NoError(t, err)
	_, disUTotal, err := svc.ListBindableKeys(ctx, KeyQuery{QueueID: &qUser.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 0, disUTotal)
	_, err = svc.SetQueueEnabled(ctx, 0, qUser.ID, true)
	require.NoError(t, err)

	// Deleting qUser clears gatex_user_qos_bindings and falls key1 back to default.
	require.NoError(t, svc.DeleteQueue(ctx, qUser.ID))
	snap2, err := svc.st.loadSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, snap2.DefaultQueueID, snap2.ResolveEffectiveContext(nativeID, key1ID, 0).QueueID)
}
