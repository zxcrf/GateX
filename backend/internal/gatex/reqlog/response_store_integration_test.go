//go:build integration

package reqlog

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// TestPruneNeverHoldsUpWrites: the cleanup runs beside the writer. While its
// DELETE waits on locked rows, new rows are still written at once; once the
// lock is gone a backlog larger than a round goes, round after round. A status
// of 0 (none answered) is stored as NULL.
func TestPruneNeverHoldsUpWrites(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	count := func(q string) int {
		var n int
		require.NoError(t, db.QueryRow(q).Scan(&n))
		return n
	}
	// The oldest usage row is today: whatever is older than a day before it goes.
	var user, key, acct int64
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('prune@native.test','x') RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-prune','p') RETURNING id`, user).Scan(&key))
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('a','anthropic','oauth') RETURNING id`).Scan(&acct))
	_, err := db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, total_cost, actual_cost, created_at)
VALUES ($1,$2,$3,'client:u','m',1,1,0,0,NOW())`, user, key, acct)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at)
SELECT 'client:old-' || g, 1, 200, NOW() - INTERVAL '30 days' FROM generate_series(1, 2500) g`)
	require.NoError(t, err)

	st := NewResponseStore(db.DB, nil)
	st.flushEvery, st.timeout = 10*time.Millisecond, 3*time.Second
	// A round is one batch of 1000: the backlog takes three rounds.
	st.pruneFirst, st.pruneEvery, st.pruneBehind, st.pruneRound, st.pruneBatch = 10*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond, time.Nanosecond, 1000

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`SELECT 1 FROM gatex_response_ids WHERE request_id LIKE 'client:old-%' FOR UPDATE`)
	require.NoError(t, err)

	st.Start()
	defer func() {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		st.Stop(sctx)
	}()
	time.Sleep(200 * time.Millisecond) // the first round now waits on the lock
	began := time.Now()
	st.Record(ResponseRecord{RequestID: "client:new", APIKeyID: key, ResponseID: "chatcmpl-new", StatusCode: 0, At: time.Now()})
	const newRows = `SELECT COUNT(*) FROM gatex_response_ids WHERE request_id = 'client:new'`
	const oldRows = `SELECT COUNT(*) FROM gatex_response_ids WHERE request_id LIKE 'client:old-%'`
	require.Eventually(t, func() bool { return count(newRows) == 1 }, 2*time.Second, 5*time.Millisecond)
	require.Less(t, time.Since(began), time.Second, "the write waited for the cleanup")
	var status sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT status_code FROM gatex_response_ids WHERE request_id = 'client:new'`).Scan(&status))
	require.False(t, status.Valid, "no status answered: NULL")
	require.Equal(t, 2500, count(oldRows), "the lock held the cleanup")

	require.NoError(t, tx.Rollback())
	require.Eventually(t, func() bool { return count(oldRows) == 0 }, 10*time.Second, 10*time.Millisecond, "the backlog was not caught up")
	require.Equal(t, 1, count(newRows), "recent rows stay")
	require.Zero(t, st.Stats().Dropped)
}
