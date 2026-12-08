//go:build unit

package ratelimit

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestNormalizeSortsAndValidates(t *testing.T) {
	r, err := Rules{
		Request: []Rule{{Limit: 1000, WindowSeconds: 3600}, {Limit: 60, WindowSeconds: 60}},
		Token:   nil,
	}.Normalize()
	require.NoError(t, err)
	require.Equal(t, []Rule{{60, 60}, {1000, 3600}}, r.Request)
	require.NotNil(t, r.Token, "an absent list becomes empty, never nil")
	require.Empty(t, r.Token)

	bad := []Rules{
		{Request: []Rule{{0, 60}}},
		{Request: []Rule{{MaxRequestLimit + 1, 60}}},
		{Token: []Rule{{MaxTokenLimit + 1, 60}}},
		{Token: []Rule{{10, 0}}},
		{Token: []Rule{{10, MaxWindowSeconds + 1}}},
		{Request: []Rule{{10, 60}, {20, 60}}},
		{Request: []Rule{{1, 1}, {1, 2}, {1, 3}, {1, 4}, {1, 5}, {1, 6}}},
	}
	for i, b := range bad {
		_, err := b.Normalize()
		require.ErrorIs(t, err, ErrInvalidPolicy, "case %d", i)
	}
	// Token limits may exceed the request maximum.
	_, err = Rules{Token: []Rule{{MaxRequestLimit + 1, 60}}}.Normalize()
	require.NoError(t, err)
	// Same window in both lists is fine.
	_, err = Rules{Request: []Rule{{10, 60}}, Token: []Rule{{10, 60}}}.Normalize()
	require.NoError(t, err)
}

func TestPolicyInputNormalize(t *testing.T) {
	in, err := PolicyInput{Name: "  标准  ", Description: " d "}.normalize("UTC")
	require.NoError(t, err)
	require.Equal(t, "标准", in.Name)
	require.Equal(t, "d", in.Description)
	_, err = PolicyInput{Name: "   "}.normalize("UTC")
	require.ErrorIs(t, err, ErrInvalidPolicy)
	long := make([]rune, maxNameLen+1)
	for i := range long {
		long[i] = '名'
	}
	_, err = PolicyInput{Name: string(long)}.normalize("UTC")
	require.ErrorIs(t, err, ErrInvalidPolicy)
	_, err = PolicyInput{Name: string(long[:maxNameLen])}.normalize("UTC")
	require.NoError(t, err, "the bound counts characters, not bytes")
}

func TestBucketMath(t *testing.T) {
	cases := []struct {
		now       int64
		window    int
		idx       int64
		remaining int
	}{
		{0, 60, 0, 60},
		{59, 60, 0, 1},
		{60, 60, 1, 60},
		{1_700_000_030, 60, 28_333_333, 10},
		{1_700_000_040, 60, 28_333_334, 60},
		{1_700_000_000, 86400, 19675, 86400 - 1_700_000_000%86400},
		{1_700_000_000, 1, 1_700_000_000, 1},
		{1_700_000_007, 7, 1_700_000_007 / 7, 7 - int(1_700_000_007%7)},
	}
	for _, c := range cases {
		idx, rem := bucket(c.now, c.window)
		require.Equal(t, c.idx, idx, "%+v", c)
		require.Equal(t, c.remaining, rem, "%+v", c)
		require.GreaterOrEqual(t, rem, 1)
		require.LessOrEqual(t, rem, c.window)
	}
}

func pol(id int64, req, tok []Rule) *Policy {
	return &Policy{ID: id, Name: "p", Rules: Rules{Request: req, Token: tok}}
}

func TestResolver(t *testing.T) {
	s := emptySnapshot()
	s.policies[1] = pol(1, []Rule{{10, 60}}, nil)
	s.policies[2] = pol(2, nil, []Rule{{1000, 60}})
	s.policies[3] = pol(3, nil, nil) // exemption
	s.members[100] = 1
	s.members[101] = 3
	s.keys[500] = 2
	for _, u := range []int64{100, 101, 102, 103} {
		s.active[u] = struct{}{}
	}

	require.Equal(t, Effective{Policy: s.policies[1], Source: SourceBinding}, s.forUser(100))
	require.Equal(t, SourceNone, s.forUser(102).Source, "no default yet")
	require.Equal(t, SourceNone, s.forKey(501).Source)
	require.Equal(t, Effective{Policy: s.policies[2], Source: SourceBinding}, s.forKey(500))

	s.def = 2
	require.Equal(t, Effective{Policy: s.policies[2], Source: SourceDefault}, s.forUser(102), "unbound member falls back to the default")
	require.Equal(t, SourceBinding, s.forUser(101).Source, "an empty policy binding exempts from the default")
	require.Equal(t, SourceNone, s.forKey(501).Source, "keys never fall back to the default")

	// subjects: both member row and key, empty policies skipped.
	subs := s.subjects(100, 500, time.Unix(0, 0), time.UTC)
	require.Len(t, subs, 2)
	require.Equal(t, subjectMember, subs[0].kind)
	require.Equal(t, int64(100), subs[0].id)
	require.Equal(t, subjectKey, subs[1].kind)
	require.Equal(t, int64(500), subs[1].id)
	require.Empty(t, s.subjects(101, 0, time.Unix(0, 0), time.UTC), "exempt member, no key")
	require.Len(t, s.subjects(102, 0, time.Unix(0, 0), time.UTC), 1, "default applies")
	require.Empty(t, s.subjects(0, 0, time.Unix(0, 0), time.UTC))

	// A binding to a policy that vanished resolves like no binding.
	s.members[103] = 99
	require.Equal(t, SourceDefault, s.forUser(103).Source)

	// The default never applies to an upstream user without a live GateX
	// member row (an account GateX does not manage).
	require.Equal(t, SourceNone, s.forUser(999).Source)
	require.Empty(t, s.subjects(999, 0, time.Unix(0, 0), time.UTC))
	// A binding still applies (it only exists for a member row).
	s.members[998] = 1
	require.Equal(t, SourceBinding, s.forUser(998).Source)
}

type clock struct{ t atomic.Int64 }

func (c *clock) now() time.Time    { return time.Unix(c.t.Load(), 0) }
func (c *clock) set(unix int64)    { c.t.Store(unix) }
func (c *clock) advance(sec int64) { c.t.Add(sec) }

func newTestService(t *testing.T) (*Service, *miniredis.Miniredis, *clock) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = rdb.Close() })
	c := &clock{}
	c.set(1_700_000_020) // 20s before a minute boundary
	s := New(nil, rdb, Options{Now: c.now})
	return s, mr, c
}

func install(s *Service, snap *snapshot) { s.snap.Store(snap) }

func retryAfter(t *testing.T, err error) int {
	t.Helper()
	n, ok := service.GatexRateLimitRetryAfter(err)
	require.True(t, ok, "%v", err)
	return n
}

func TestAdmitRequestWindow(t *testing.T) {
	s, _, c := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{3, 60}}, nil)
	snap.members[7] = 1
	install(s, snap)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		require.NoError(t, s.Admit(ctx, 7, 0), "request %d", i+1)
	}
	err := s.Admit(ctx, 7, 0)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	require.Equal(t, 20, retryAfter(t, err), "until the minute boundary")
	var ae *infraerrors.ApplicationError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, 429, int(ae.Code))
	require.Equal(t, "request", ae.Metadata["kind"])
	require.Equal(t, "member", ae.Metadata["subject"])
	require.Equal(t, "rate limit policy exceeded: member requests, 3 per 60s", ae.Message)

	// Refused requests are not counted: the next window starts fresh.
	require.Error(t, s.Admit(ctx, 7, 0))
	c.advance(20)
	for i := 0; i < 3; i++ {
		require.NoError(t, s.Admit(ctx, 7, 0))
	}
	require.Error(t, s.Admit(ctx, 7, 0))

	// Another member row (same person in another team) has its own counter.
	snap.members[8] = 1
	require.NoError(t, s.Admit(ctx, 8, 0))
	// An unbound row without a default is not limited.
	for i := 0; i < 10; i++ {
		require.NoError(t, s.Admit(ctx, 9, 0))
	}
}

func TestAdmitMemberAndKeyBothEnforced(t *testing.T) {
	s, _, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{5, 60}}, nil) // member
	snap.policies[2] = pol(2, []Rule{{2, 60}}, nil) // key
	snap.members[7] = 1
	snap.keys[70] = 2
	install(s, snap)
	ctx := context.Background()

	require.NoError(t, s.Admit(ctx, 7, 70))
	require.NoError(t, s.Admit(ctx, 7, 70))
	err := s.Admit(ctx, 7, 70)
	require.ErrorIs(t, err, service.ErrGatexRateLimited, "the key's limit hits first")
	var ae *infraerrors.ApplicationError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, "api_key", ae.Metadata["subject"])

	// Another key of the same member still counts against the member row.
	require.NoError(t, s.Admit(ctx, 7, 71))
	require.NoError(t, s.Admit(ctx, 7, 71))
	require.NoError(t, s.Admit(ctx, 7, 71)) // member at 5 (the refused one did not count)
	err = s.Admit(ctx, 7, 71)
	require.True(t, errors.As(err, &ae))
	require.Equal(t, "member", ae.Metadata["subject"], "now the member's limit hits")
}

func TestTokenWindowCountsAfterTheRequest(t *testing.T) {
	s, _, c := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, nil, []Rule{{1000, 60}, {5000, 3600}})
	snap.members[7] = 1
	install(s, snap)
	ctx := context.Background()

	require.NoError(t, s.Admit(ctx, 7, 70))
	s.AddTokens(ctx, 7, 70, 999)
	require.NoError(t, s.Admit(ctx, 7, 70), "999 < 1000: admitted")
	s.AddTokens(ctx, 7, 70, 5000) // the request that crosses the line was let through
	err := s.Admit(ctx, 7, 70)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	var ae *infraerrors.ApplicationError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, "token", ae.Metadata["kind"])
	// Both windows are spent: wait for the one that ends last.
	require.Equal(t, 3600-int(c.now().Unix()%3600), retryAfter(t, err))

	// After the minute the hour window still refuses.
	c.advance(20)
	require.Error(t, s.Admit(ctx, 7, 70))
}

func TestTokenExactlyAtLimitRefuses(t *testing.T) {
	s, _, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{100, 60}}, []Rule{{10, 60}})
	snap.keys[70] = 1
	install(s, snap)
	ctx := context.Background()
	s.AddTokens(ctx, 7, 70, 10)
	err := s.Admit(ctx, 7, 70)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	// A token refusal does not count the request either.
	u, _, uerr := s.ctr.usage(ctx, subject{kind: subjectKey, id: 70, rules: snap.policies[1].Rules})
	require.NoError(t, uerr)
	require.Equal(t, int64(0), u[0].Used)
}

func TestAddTokensWithoutPolicyOrTokenRulesIsNoop(t *testing.T) {
	s, mr, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{100, 60}}, nil)
	snap.members[7] = 1
	install(s, snap)
	s.AddTokens(context.Background(), 7, 0, 50)
	s.AddTokens(context.Background(), 8, 0, 50)
	require.Empty(t, mr.Keys())
}

func TestCounterKeysExpire(t *testing.T) {
	s, mr, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{100, 60}}, []Rule{{100, 60}})
	snap.members[7] = 1
	install(s, snap)
	ctx := context.Background()
	require.NoError(t, s.Admit(ctx, 7, 0))
	s.AddTokens(ctx, 7, 0, 5)
	keys := mr.Keys()
	require.Len(t, keys, 2)
	for _, k := range keys {
		ttl := mr.TTL(k)
		require.Greater(t, ttl, time.Duration(0), k)
		require.LessOrEqual(t, ttl, time.Duration(20+ttlBuffer)*time.Second, k)
	}
}

func TestRedisFailureLetsRequestsThrough(t *testing.T) {
	s, mr, _ := newTestService(t)
	snap := emptySnapshot()
	snap.policies[1] = pol(1, []Rule{{1, 60}}, []Rule{{1, 60}})
	snap.members[7] = 1
	snap.keys[70] = 1
	install(s, snap)
	ctx := context.Background()
	require.NoError(t, s.Admit(ctx, 7, 70))
	require.Error(t, s.Admit(ctx, 7, 70))

	mr.Close()
	for i := 0; i < 5; i++ {
		require.NoError(t, s.Admit(ctx, 7, 70), "fail open")
	}
	s.AddTokens(ctx, 7, 70, 100) // dropped, no panic
}

func TestUsageReadsRunningWindows(t *testing.T) {
	s, _, c := newTestService(t)
	rules := Rules{Request: []Rule{{10, 60}}, Token: []Rule{{1000, 60}, {9000, 86400}}}
	snap := emptySnapshot()
	snap.policies[1] = &Policy{ID: 1, Rules: rules}
	snap.members[7] = 1
	install(s, snap)
	ctx := context.Background()
	require.NoError(t, s.Admit(ctx, 7, 0))
	require.NoError(t, s.Admit(ctx, 7, 0))
	s.AddTokens(ctx, 7, 0, 300)
	req, tok, err := s.ctr.usage(ctx, subject{kind: subjectMember, id: 7, rules: rules})
	require.NoError(t, err)
	require.Equal(t, int64(2), req[0].Used)
	require.Equal(t, int64(300), tok[0].Used)
	require.Equal(t, int64(300), tok[1].Used)
	require.Equal(t, time.Unix(c.now().Unix()+20, 0).UTC(), req[0].ResetAt)
}

func TestRetryAfterHelper(t *testing.T) {
	_, ok := service.GatexRateLimitRetryAfter(service.ErrUserRPMExceeded)
	require.False(t, ok)
	_, ok = service.GatexRateLimitRetryAfter(nil)
	require.False(t, ok)
	n, ok := service.GatexRateLimitRetryAfter(service.ErrGatexRateLimited)
	require.True(t, ok)
	require.Equal(t, 1, n, "no metadata: retry after one second")
	n, ok = service.GatexRateLimitRetryAfter(refusal(Verdict{Kind: KindToken, Subject: subjectKey, Rule: Rule{5, 30}, RetryAfter: 17}))
	require.True(t, ok)
	require.Equal(t, 17, n)
}
