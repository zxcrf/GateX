//go:build unit

package ratelimit

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var policyColumns = []string{"id", "name", "description", "request_rules", "token_rules", "schedules", "timezone", "is_default", "created_at", "updated_at"}

// newMockService: a Service on sqlmock and miniredis, logging into buf.
func newMockService(t *testing.T) (*Service, sqlmock.Sqlmock, *miniredis.Miniredis, *bytes.Buffer) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	buf := &bytes.Buffer{}
	s := New(db, rdb, Options{Logger: slog.New(slog.NewTextHandler(buf, nil))})
	return s, mock, mr, buf
}

// expectSnapshot queues the three snapshot queries.
func expectSnapshot(mock sqlmock.Sqlmock, policies *sqlmock.Rows, activeNative ...int64) {
	mock.ExpectQuery(`FROM gatex_rate_policies p`).WillReturnRows(policies)
	active := sqlmock.NewRows([]string{"native_user_id"})
	for _, n := range activeNative {
		active.AddRow(n)
	}
	mock.ExpectQuery(`SELECT native_user_id FROM gatex_members`).WillReturnRows(active)
	mock.ExpectQuery(`FROM gatex_rate_bindings b`).WillReturnRows(sqlmock.NewRows([]string{"policy_id", "target_type", "native", "key"}))
}

// L1: a policy whose stored rules do not parse or validate loads without
// rules and is logged once per stored version; the others load as usual.
func TestReloadSkipsUnusablePolicyRules(t *testing.T) {
	s, mock, _, buf := newMockService(t)
	at := time.Unix(1_700_000_000, 0)
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows(policyColumns).
			AddRow(1, "good", "", []byte(`[{"limit":5,"window_seconds":60}]`), []byte(`[]`), []byte(`[]`), "", true, at, at).
			AddRow(2, "broken json", "", []byte(`not json`), []byte(`[]`), []byte(`[]`), "", false, at, at).
			AddRow(3, "invalid", "", []byte(`[{"limit":0,"window_seconds":60}]`), []byte(`[]`), []byte(`[]`), "", false, at, at)
	}
	expectSnapshot(mock, rows(), 7)
	expectSnapshot(mock, rows(), 7)

	require.NoError(t, s.Reload(context.Background()))
	snap := s.snap.Load()
	require.Equal(t, []Rule{{5, 60}}, snap.policies[1].Rules.Request)
	require.True(t, snap.policies[2].Rules.Empty())
	require.True(t, snap.policies[3].Rules.Empty())
	require.Equal(t, int64(1), snap.def)
	require.Equal(t, 2, strings.Count(buf.String(), "unusable stored rules"))

	require.NoError(t, s.Reload(context.Background()))
	require.Equal(t, 2, strings.Count(buf.String(), "unusable stored rules"), "logged once per stored version")
	require.NoError(t, mock.ExpectationsWereMet())
}

// M2: a committed change is published even when the request context is
// already cancelled (the client went away after the write).
func TestChangedSurvivesCancelledRequestContext(t *testing.T) {
	s, mock, mr, _ := newMockService(t)
	at := time.Unix(1_700_000_000, 0)
	expectSnapshot(mock, sqlmock.NewRows(policyColumns).AddRow(4, "new", "", []byte(`[{"limit":1,"window_seconds":1}]`), []byte(`[]`), []byte(`[]`), "", false, at, at))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.changed(ctx)

	require.NotNil(t, s.snap.Load().policies[4], "reloaded")
	v, err := mr.Get(versionKey)
	require.NoError(t, err)
	require.Equal(t, "1", v, "other instances told")
	require.NoError(t, mock.ExpectationsWereMet())
}

// L2: a Redis that accepts and never answers is cut off at AdmitTimeout and
// the request goes through.
func TestAdmitTimeoutFailsOpen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var mu sync.Mutex
	var held []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c) // hold the connection open, never reply
			mu.Unlock()
		}
	}()
	rdb := redis.NewClient(&redis.Options{Addr: ln.Addr().String(), MaxRetries: -1, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second})
	t.Cleanup(func() { _ = rdb.Close() })
	s := New(nil, rdb, Options{AdmitTimeout: 150 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{1, 60}}, nil)
	snap.members[7] = 1
	install(s, snap)

	start := time.Now()
	require.NoError(t, s.Admit(context.Background(), 7, 0))
	require.Less(t, time.Since(start), 2*time.Second)
}

// L4: two policies taking the default at once: the loser gets its own error.
func TestMapPQDefaultConflict(t *testing.T) {
	require.ErrorIs(t, mapPQ(&pq.Error{Code: "23505", Constraint: "gatex_rate_policies_default_uidx"}), ErrDefaultConflict)
	require.ErrorIs(t, mapPQ(&pq.Error{Code: "23505", Constraint: "gatex_rate_policies_name_uidx"}), ErrNameTaken)
}

// N parallel admissions never pass more than the limit (one Lua call per
// request checks and counts atomically).
func TestParallelAdmitsNeverExceedTheLimit(t *testing.T) {
	s, _, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{25, 60}}, nil)
	snap.policies[2] = pol(2, []Rule{{40, 60}}, nil)
	snap.members[7] = 1
	snap.keys[70] = 2
	install(s, snap)

	var ok, refused, other atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := s.Admit(context.Background(), 7, 70); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, service.ErrGatexRateLimited):
				refused.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Zero(t, other.Load())
	require.Equal(t, int64(25), ok.Load())
	require.Equal(t, int64(175), refused.Load())
}
