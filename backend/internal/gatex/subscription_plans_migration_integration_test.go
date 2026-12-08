//go:build integration

package gatex_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

// gatex_0029 turns the single subscription group of gatex_0028 into the first
// plan (标准, tier 1) with that group's quota (upstream's 0 and negative
// limits are "no limit": NULL), keeps sub_group_id, and makes no plan where
// there was no subscription group. Running it again changes nothing.
func TestMigration0029SubscriptionPlans(t *testing.T) {
	sqlText, err := os.ReadFile("../../migrations/gatex_0029_subscription_plans.sql")
	require.NoError(t, err)
	ctx := context.Background()
	apply := func(db *testharness.DB) {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, string(sqlText))
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}

	// No subscription group: no plan.
	db := testharness.New(t)
	_, err = db.ExecContext(ctx, `DELETE FROM gatex_subscription_plans`)
	require.NoError(t, err)
	apply(db)
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_subscription_plans`).Scan(&n))
	require.Zero(t, n)

	// The subscription group of the previous version.
	db = testharness.New(t)
	_, err = db.ExecContext(ctx, `DELETE FROM gatex_subscription_plans`)
	require.NoError(t, err)
	var gid int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups (name, subscription_type, daily_limit_usd, weekly_limit_usd, monthly_limit_usd)
VALUES ('gatex-public-sub', 'subscription', 0, 20.5, -1) RETURNING id`).Scan(&gid))
	_, err = db.ExecContext(ctx, `UPDATE gatex_public_gateway SET sub_group_id = $1 WHERE id = 1`, gid)
	require.NoError(t, err)
	apply(db)
	apply(db)
	type plan struct {
		name, groupName string
		tier            int
		daily, weekly   sql.NullFloat64
		monthly         sql.NullFloat64
		groupID         sql.NullInt64
	}
	rows, err := db.QueryContext(ctx, `SELECT name, group_name, tier, daily_limit, weekly_limit, monthly_limit, group_id FROM gatex_subscription_plans`)
	require.NoError(t, err)
	var got []plan
	for rows.Next() {
		var p plan
		require.NoError(t, rows.Scan(&p.name, &p.groupName, &p.tier, &p.daily, &p.weekly, &p.monthly, &p.groupID))
		got = append(got, p)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Equal(t, []plan{{name: "标准", groupName: "gatex-public-sub", tier: 1,
		weekly: sql.NullFloat64{Float64: 20.5, Valid: true}, groupID: sql.NullInt64{Int64: gid, Valid: true}}}, got)
	var kept sql.NullInt64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT sub_group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&kept))
	require.Equal(t, gid, kept.Int64, "kept for a rollback")
}
