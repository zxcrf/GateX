//go:build integration

package teamsvc_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// holdKeyRow takes the key's row in a transaction of its own, as the other
// administrator's LockKeyOff or UnlockKeyOn does first. The caller ends it.
func (k *keyEnv) holdKeyRow(id int64) *sql.Tx {
	k.t.Helper()
	tx, err := k.db.BeginTx(context.Background(), nil)
	require.NoError(k.t, err)
	_, err = tx.Exec(`SELECT 1 FROM api_keys WHERE id = $1 FOR UPDATE`, id)
	require.NoError(k.t, err)
	return tx
}

// stillWaiting fails the test if done delivers within the wait: the call must be
// held up by the row another transaction holds.
func stillWaiting[T any](t *testing.T, done <-chan T, what string) {
	t.Helper()
	select {
	case <-done:
		t.Fatalf("%s did not wait for the key's row", what)
	case <-time.After(300 * time.Millisecond):
	}
}

// An administrator switching a key off while another switches it on: the two
// run one after the other, never interleaved. The interleaving this rules out
// left a key switched off with no lock (and so free for its owner to switch on
// again): a LockKeyOff whose INSERT found the lock already there held nothing,
// an UnlockKeyOn removed the lock, wrote 'active' and committed in between, and
// LockKeyOff's UPDATE then wrote 'inactive'. TestAdminsLockingAndUnlockingConcurrently
// hits it now and then; this replays it in order.
func TestKeyLockOffWaitsForAnUnlockInProgress(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	id := k.key(k.al, "serial-off", "active", nil)
	_, _, err := k.st.LockKeyOff(bg, id, nil, 0)
	require.NoError(t, err)
	require.Equal(t, []any{"inactive", 1}, []any{k.keyStatus(id), k.locks(id)})

	// The other administrator's UnlockKeyOn has taken the row.
	other := k.holdKeyRow(id)
	type result struct {
		locked, changed bool
		err             error
	}
	done := make(chan result, 1)
	go func() {
		locked, changed, err := k.st.LockKeyOff(bg, id, nil, 0)
		done <- result{locked, changed, err}
	}()
	stillWaiting(t, done, "LockKeyOff")

	// ... and finishes: the lock removed, the key on.
	_, err = other.Exec(`DELETE FROM gatex_key_locks WHERE api_key_id = $1`, id)
	require.NoError(t, err)
	_, err = other.Exec(`UPDATE api_keys SET status = 'active', updated_at = NOW() WHERE id = $1`, id)
	require.NoError(t, err)
	require.NoError(t, other.Commit())

	// Then the switch-off runs as a whole, on the key as it is now.
	r := <-done
	require.NoError(t, r.err)
	require.True(t, r.locked, "the lock is recorded again")
	require.True(t, r.changed, "the key is switched off again")
	require.Equal(t, []any{"inactive", 1}, []any{k.keyStatus(id), k.locks(id)})
}

// The other way round: UnlockKeyOn does not touch the lock while another
// administrator's call holds the key, and so takes the two rows in the same
// order as LockKeyOff (key, then lock): the two cannot deadlock.
func TestKeyUnlockOnWaitsForALockInProgress(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	id := k.key(k.al, "serial-on", "active", nil)
	_, _, err := k.st.LockKeyOff(bg, id, nil, 0)
	require.NoError(t, err)

	other := k.holdKeyRow(id)
	type result struct {
		changed bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		changed, err := k.st.UnlockKeyOn(bg, id, "inactive")
		done <- result{changed, err}
	}()
	stillWaiting(t, done, "UnlockKeyOn")
	// The lock row is untouched: the holder takes it at once.
	_, err = other.Exec(`SELECT 1 FROM gatex_key_locks WHERE api_key_id = $1 FOR UPDATE NOWAIT`, id)
	require.NoError(t, err, "UnlockKeyOn took the lock row before the key row")
	require.NoError(t, other.Commit())

	r := <-done
	require.NoError(t, r.err)
	require.True(t, r.changed)
	require.Equal(t, []any{"active", 0}, []any{k.keyStatus(id), k.locks(id)})
}
