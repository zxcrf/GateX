//go:build unit

package reqlog

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// memRetention is an in-memory RetentionStore; busy simulates another
// instance holding the lock.
type memRetention struct {
	mu    sync.Mutex
	st    RetentionState
	busy  bool
	saves int
}

func (m *memRetention) Locked(_ context.Context, fn func(*RetentionState, func() error) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return nil
	}
	st := m.st
	return fn(&st, func() error { m.st = st; m.saves++; return nil })
}

func (m *memRetention) Read(context.Context) (RetentionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st, nil
}

func (m *memRetention) SetPolicy(_ context.Context, enabled bool, days int, _ int64) (RetentionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st.Enabled, m.st.Days = enabled, days
	return m.st, nil
}

func (m *memRetention) state() RetentionState {
	st, _ := m.Read(context.Background())
	return st
}

// retentionES scripts the Elasticsearch side of a round.
type retentionES struct {
	indices   []map[string]any
	tsType    string
	missing   int64
	deleteSt  int // 0 = 200 with a task
	tasks     []map[string]any
	pollReply func(w http.ResponseWriter)

	deletes  atomic.Int32
	deleteQ  atomic.Value // the body of the last _delete_by_query
	deleteP  atomic.Value // its path
	deleteOp atomic.Value // its X-Opaque-Id
}

func (r *retentionES) serve(w http.ResponseWriter, req *http.Request, body []byte) bool {
	w.Header().Set("Content-Type", "application/json")
	p := req.URL.Path
	switch {
	case strings.HasPrefix(p, "/_cat/indices/"):
		_ = json.NewEncoder(w).Encode(r.indices)
	case strings.HasSuffix(p, "/_field_caps"):
		_ = json.NewEncoder(w).Encode(map[string]any{"fields": map[string]any{"@timestamp": map[string]any{r.tsType: map[string]any{}}}})
	case strings.HasSuffix(p, "/_count"):
		_ = json.NewEncoder(w).Encode(map[string]any{"count": r.missing, "_shards": map[string]any{"failed": 0}})
	case strings.HasSuffix(p, "/_delete_by_query"):
		r.deletes.Add(1)
		r.deleteQ.Store(string(body))
		r.deleteP.Store(p + "?" + req.URL.RawQuery)
		r.deleteOp.Store(req.Header.Get("X-Opaque-Id"))
		if r.deleteSt != 0 {
			w.WriteHeader(r.deleteSt)
			return true
		}
		_, _ = w.Write([]byte(`{"task":"node1:5"}`))
	case p == "/_tasks":
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": r.tasks})
	case strings.HasPrefix(p, "/_tasks/"):
		r.pollReply(w)
	default:
		return false
	}
	return true
}

func pollJSON(v string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) { _, _ = w.Write([]byte(v)) }
}

func newRetentionCase(t *testing.T, r *retentionES, st RetentionState) (*Retention, *memRetention, *fakeES) {
	t.Helper()
	es := newFakeES(t)
	es.setOther(r.serve)
	s := newService(t, es, svcOpt{noStart: true})
	store := &memRetention{st: st}
	return s.NewRetention(store), store, es
}

// at02 is 02:00:sec Beijing time on 2026-11-30.
func at02(sec int) time.Time { return time.Date(2026, 11, 30, 2, 0, sec, 0, retentionLocation) }

func monthIndices(names ...string) []map[string]any {
	out := []map[string]any{}
	for _, n := range names {
		out = append(out, map[string]any{"index": n, "status": "open"})
	}
	return out
}

func TestRetentionDueWindow(t *testing.T) {
	st := &RetentionState{}
	require.True(t, retentionDue(at02(0), st))
	require.True(t, retentionDue(at02(59), st))
	require.False(t, retentionDue(at02(0).Add(-time.Second), st), "01:59:59")
	require.False(t, retentionDue(at02(60), st), "02:01")
	// The host's zone does not matter: 18:00 UTC is 02:00 in Beijing.
	require.True(t, retentionDue(time.Date(2026, 11, 29, 18, 0, 30, 0, time.UTC), st))
	require.False(t, retentionDue(time.Date(2026, 11, 30, 2, 0, 30, 0, time.UTC), st))
	// Once a round started (or finished) since today's 02:00, not again today.
	started := at02(5)
	require.False(t, retentionDue(at02(30), &RetentionState{StartedAt: &started}))
	yesterday := at02(5).AddDate(0, 0, -1)
	require.True(t, retentionDue(at02(30), &RetentionState{StartedAt: &yesterday, FinishedAt: &yesterday}))

	require.Equal(t, at02(0).UTC(), NextRetentionRun(at02(0).Add(-time.Minute)))
	require.Equal(t, at02(0).AddDate(0, 0, 1).UTC(), NextRetentionRun(at02(0)))
	require.Equal(t, at02(0).AddDate(0, 0, 1).UTC(), NextRetentionRun(at02(0).Add(3*time.Hour)))
}

func TestRetentionRound(t *testing.T) {
	var done atomic.Bool
	r := &retentionES{
		indices: monthIndices("gatex-body-log-2026.12", "sub2api-gateway-body-log-2026.10", "sub2api-gateway-body-log-2026.11",
			"sub2api-gateway-body-log-2026.11-old", "sub2api-gateway-body-log-latest", "gatex-body-log-latest"),
		tsType: "date", missing: 2,
		pollReply: func(w http.ResponseWriter) {
			if !done.Load() {
				_, _ = w.Write([]byte(`{"completed":false}`))
				return
			}
			_, _ = w.Write([]byte(`{"completed":true,"response":{"deleted":10,"version_conflicts":0,"timed_out":false,"failures":[]}}`))
		},
	}
	w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
	ctx := context.Background()

	// Outside the window nothing happens.
	require.NoError(t, w.Tick(ctx, at02(0).Add(-time.Minute)))
	require.Zero(t, r.deletes.Load())
	require.Zero(t, store.saves)

	now := at02(3)
	require.NoError(t, w.Tick(ctx, now))
	require.EqualValues(t, 1, r.deletes.Load())
	st := store.state()
	require.True(t, st.Running)
	require.Equal(t, "node1:5", st.TaskID)
	require.EqualValues(t, 2, st.MissingTimestamp)
	require.Equal(t, now.Add(-7*24*time.Hour).UTC(), st.Cutoff.UTC())
	require.True(t, strings.HasPrefix(st.OpaqueID, "gatex-reqlog-retention-"))
	require.Equal(t, st.OpaqueID, r.deleteOp.Load(), "the deletion carries the round's opaque id")
	path := r.deleteP.Load().(string)
	// The current pattern's indices and the earlier default's, exact monthly names only.
	require.True(t, strings.HasPrefix(path, "/gatex-body-log-2026.12,sub2api-gateway-body-log-2026.10,sub2api-gateway-body-log-2026.11/_delete_by_query?"), path)
	require.Contains(t, path, "wait_for_completion=false")
	require.Contains(t, path, "conflicts=proceed")
	var q map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.deleteQ.Load().(string)), &q))
	require.Equal(t, map[string]any{"range": map[string]any{"@timestamp": map[string]any{"lt": st.Cutoff.UTC().Format(time.RFC3339Nano)}}}, q["query"])

	// Still running: observed, never submitted twice.
	require.NoError(t, w.Tick(ctx, at02(20)))
	require.EqualValues(t, 1, r.deletes.Load())
	require.True(t, store.state().Running)

	done.Store(true)
	require.NoError(t, w.Tick(ctx, at02(40)))
	st = store.state()
	require.False(t, st.Running)
	require.EqualValues(t, 10, st.Deleted)
	require.Empty(t, st.Error)
	require.NotNil(t, st.LastSuccessAt)
	require.NotNil(t, st.FinishedAt)

	// Same window, round done: not again today.
	require.NoError(t, w.Tick(ctx, at02(50)))
	require.EqualValues(t, 1, r.deletes.Load())
	// The next night it runs again.
	require.NoError(t, w.Tick(ctx, at02(3).AddDate(0, 0, 1)))
	require.EqualValues(t, 2, r.deletes.Load())
}

func TestRetentionOffOrLockedDoesNothing(t *testing.T) {
	r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date"}
	w, store, es := newRetentionCase(t, r, RetentionState{Enabled: false, Days: 7})
	require.NoError(t, w.Tick(context.Background(), at02(1)))
	require.Empty(t, es.otherCalls())
	require.Zero(t, store.saves)

	store.st.Enabled = true
	store.busy = true
	require.NoError(t, w.Tick(context.Background(), at02(1)))
	require.Empty(t, es.otherCalls(), "another instance holds the lock")
}

func TestRetentionOutcomes(t *testing.T) {
	t.Run("no index: a successful round that deletes nothing", func(t *testing.T) {
		r := &retentionES{indices: monthIndices(), tsType: "date"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		st := store.state()
		require.False(t, st.Running)
		require.Empty(t, st.Error)
		require.NotNil(t, st.LastSuccessAt)
		require.Zero(t, r.deletes.Load())
	})
	t.Run("@timestamp is not a date: refused", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "keyword"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgMapping, st.Error)
		require.Nil(t, st.LastSuccessAt)
		require.Zero(t, r.deletes.Load())
	})
	t.Run("a refused submission ends the round", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date", deleteSt: http.StatusBadRequest}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgSubmitFail, st.Error)
	})
	t.Run("a lost answer is recovered by the opaque id", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date", deleteSt: http.StatusBadGateway,
			pollReply: pollJSON(`{"completed":true,"response":{"deleted":3,"version_conflicts":1}}`)}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		st := store.state()
		require.True(t, st.Running)
		require.True(t, st.NeedsAttention)
		require.Equal(t, retentionMsgSubmitUnk, st.Error)
		r.tasks = []map[string]any{
			{"node": "n2", "id": 9, "headers": map[string]string{"X-Opaque-Id": "someone-else"}},
			{"node": "n1", "id": 7, "headers": map[string]string{"X-Opaque-Id": st.OpaqueID}},
		}
		require.NoError(t, w.Tick(context.Background(), at02(20)))
		st = store.state()
		require.False(t, st.Running)
		require.EqualValues(t, 3, st.Deleted)
		require.Equal(t, "n1:7", st.TaskID)
		require.Equal(t, retentionMsgPartial, st.Error, "version conflicts: partly cleaned")
		require.EqualValues(t, 1, r.deletes.Load(), "never submitted twice")
	})
	t.Run("an unrecoverable round is closed, not paused for good", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date", deleteSt: http.StatusBadGateway}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		require.NoError(t, w.Tick(context.Background(), at02(20)))
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgUnconfirmed, st.Error)
		// The next night runs normally.
		r.deleteSt = 0
		r.pollReply = pollJSON(`{"completed":true,"response":{"deleted":1}}`)
		require.NoError(t, w.Tick(context.Background(), at02(1).AddDate(0, 0, 1)))
		require.NoError(t, w.Tick(context.Background(), at02(20).AddDate(0, 0, 1)))
		st = store.state()
		require.Empty(t, st.Error)
		require.EqualValues(t, 1, st.Deleted)
	})
	t.Run("a task that disappeared closes the round", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date",
			pollReply: func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		require.NoError(t, w.Tick(context.Background(), at02(20)))
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgUnconfirmed, st.Error)
	})
	t.Run("a failing poll keeps the round and says so", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("sub2api-gateway-body-log-2026.11"), tsType: "date",
			pollReply: func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		require.NoError(t, w.Tick(context.Background(), at02(20)))
		st := store.state()
		require.True(t, st.Running)
		require.True(t, st.NeedsAttention)
		require.Equal(t, retentionMsgPollFailed, st.Error)
	})
	t.Run("a closed index stops the round before anything is deleted", func(t *testing.T) {
		r := &retentionES{indices: []map[string]any{{"index": "sub2api-gateway-body-log-2026.11", "status": "close"}}, tsType: "date"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		require.NoError(t, w.Tick(context.Background(), at02(1)))
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgSubmitFail, st.Error)
		require.Zero(t, r.deletes.Load())
	})
}

// StartDailyRound is the gatex/jobs daily trigger: it starts the round at any
// time of day (a latest_only catch-up runs it in the morning) and observes a
// round a previous process left running instead of overwriting it.
func TestStartDailyRound(t *testing.T) {
	ctx := context.Background()
	t.Run("starts at any time of day", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		running, err := w.StartDailyRound(ctx, at02(0).Add(9*time.Hour))
		require.NoError(t, err)
		require.True(t, running)
		require.EqualValues(t, 1, r.deletes.Load())
		st := store.state()
		require.True(t, st.Running)
		require.Equal(t, "node1:5", st.TaskID)
	})
	t.Run("off starts nothing", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, store, es := newRetentionCase(t, r, RetentionState{Enabled: false, Days: 7})
		running, err := w.StartDailyRound(ctx, at02(0))
		require.NoError(t, err)
		require.False(t, running)
		require.Zero(t, r.deletes.Load())
		require.Empty(t, es.otherCalls())
		require.False(t, store.state().Running)
	})
	t.Run("observes a round left running instead of starting another", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date",
			pollReply: pollJSON(`{"completed":true,"response":{"deleted":4,"version_conflicts":0,"timed_out":false,"failures":[]}}`)}
		started := at02(0)
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, TaskID: "node1:5", StartedAt: &started})
		running, err := w.StartDailyRound(ctx, at02(0).Add(9*time.Hour))
		require.NoError(t, err)
		require.False(t, running)
		require.Zero(t, r.deletes.Load(), "the running task is observed, never submitted again")
		st := store.state()
		require.False(t, st.Running)
		require.EqualValues(t, 4, st.Deleted)
	})
	t.Run("another instance starting a round keeps the observer alive", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		started := at02(0)
		w, store, es := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, TaskID: "node1:5", StartedAt: &started})
		store.busy = true
		running, err := w.StartDailyRound(ctx, at02(0))
		require.NoError(t, err)
		require.True(t, running)
		require.Empty(t, es.otherCalls())
	})
	t.Run("another instance's policy write is retried, not skipped", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		store.busy = true
		running, err := w.StartDailyRound(ctx, at02(0))
		require.ErrorIs(t, err, errRetentionBusy)
		require.False(t, running)
		require.Zero(t, r.deletes.Load())
	})
}

// Poll only observes: it never starts a round, stops when none runs, and keeps
// the chain alive across an advisory-lock collision.
func TestRetentionPoll(t *testing.T) {
	ctx := context.Background()
	t.Run("nothing running: stops", func(t *testing.T) {
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, _, es := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7})
		running, err := w.Poll(ctx, at02(20))
		require.NoError(t, err)
		require.False(t, running)
		require.Empty(t, es.otherCalls())
	})
	t.Run("running: observes and continues", func(t *testing.T) {
		started := at02(0)
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date",
			pollReply: pollJSON(`{"completed":false}`)}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, TaskID: "node1:5", StartedAt: &started})
		running, err := w.Poll(ctx, at02(20))
		require.NoError(t, err)
		require.True(t, running)
		require.Zero(t, r.deletes.Load())
		require.True(t, store.state().Running)
	})
	t.Run("completed: stores the counts and stops", func(t *testing.T) {
		started := at02(0)
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date",
			pollReply: pollJSON(`{"completed":true,"response":{"deleted":6,"version_conflicts":1,"timed_out":false,"failures":[]}}`)}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, TaskID: "node1:5", StartedAt: &started})
		running, err := w.Poll(ctx, at02(20))
		require.NoError(t, err)
		require.False(t, running)
		st := store.state()
		require.False(t, st.Running)
		require.EqualValues(t, 6, st.Deleted)
		require.Equal(t, retentionMsgPartial, st.Error)
	})
	t.Run("a lost submission closes the round once", func(t *testing.T) {
		started := at02(0)
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, store, _ := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, OpaqueID: "op-lost", StartedAt: &started})
		running, err := w.Poll(ctx, at02(20))
		require.NoError(t, err)
		require.False(t, running)
		st := store.state()
		require.False(t, st.Running)
		require.Equal(t, retentionMsgUnconfirmed, st.Error)
	})
	t.Run("a lock collision keeps polling a running round", func(t *testing.T) {
		started := at02(0)
		r := &retentionES{indices: monthIndices("gatex-body-log-2026.11"), tsType: "date"}
		w, store, es := newRetentionCase(t, r, RetentionState{Enabled: true, Days: 7,
			Running: true, TaskID: "node1:5", StartedAt: &started})
		store.busy = true
		running, err := w.Poll(ctx, at02(20))
		require.NoError(t, err)
		require.True(t, running)
		require.Empty(t, es.otherCalls())
	})
}
