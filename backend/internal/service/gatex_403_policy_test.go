//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAI403GatedCounterStub struct {
	openAI403CounterCacheStub
	gateResults []bool
	gateErr     error
	gateCalls   int
	incrCalls   int
	lastTTL     time.Duration
}

func (s *openAI403GatedCounterStub) TryAcquireOpenAI403CooldownGate(_ context.Context, _ int64, ttl time.Duration) (bool, error) {
	s.gateCalls++
	s.lastTTL = ttl
	if s.gateErr != nil {
		return false, s.gateErr
	}
	if len(s.gateResults) == 0 {
		return true, nil
	}
	ok := s.gateResults[0]
	s.gateResults = s.gateResults[1:]
	return ok, nil
}

func (s *openAI403GatedCounterStub) IncrementOpenAI403Count(ctx context.Context, accountID int64, windowMinutes int) (int64, error) {
	s.incrCalls++
	return s.openAI403CounterCacheStub.IncrementOpenAI403Count(ctx, accountID, windowMinutes)
}

func TestGatex403_SameCycleDeduped(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	counter := &openAI403GatedCounterStub{
		openAI403CounterCacheStub: openAI403CounterCacheStub{counts: []int64{1}},
		gateResults:               []bool{true, false, false},
	}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(counter)
	svc.SetAccountRuntimeBlocker(blocker)
	account := &Account{ID: 501, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	body := []byte(`{"error":{"message":"Invalid authentication credentials"}}`)

	for i := 0; i < 3; i++ {
		shouldDisable := svc.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, body)
		require.True(t, shouldDisable)
	}

	require.Equal(t, 3, counter.gateCalls)
	require.Equal(t, 5*time.Minute, counter.lastTTL)
	require.Equal(t, 1, counter.incrCalls)
	require.Equal(t, 1, repo.tempCalls)
	require.Equal(t, 0, repo.setErrorCalls)
	require.Len(t, blocker.accounts, 3)
	for _, reason := range blocker.reasons {
		require.Equal(t, "openai_403_temp", reason)
	}
}

func TestGatex403_ThreeIndependentCyclesDisable(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	counter := &openAI403GatedCounterStub{
		openAI403CounterCacheStub: openAI403CounterCacheStub{counts: []int64{1, 2, 3}},
		gateResults:               []bool{true, true, true},
	}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(counter)
	account := &Account{ID: 502, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	body := []byte(`{"error":{"message":"workspace forbidden"}}`)

	require.True(t, svc.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, body))
	require.True(t, svc.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, body))
	require.True(t, svc.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, body))

	require.Equal(t, 3, counter.gateCalls)
	require.Equal(t, 3, counter.incrCalls)
	require.Equal(t, 2, repo.tempCalls)
	require.Equal(t, 1, repo.setErrorCalls)
	require.Contains(t, repo.lastErrorMsg, "consecutive_403=3/3")
}

func TestGatex403_GateErrorFailsOpen(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	counter := &openAI403GatedCounterStub{
		openAI403CounterCacheStub: openAI403CounterCacheStub{counts: []int64{1}},
		gateErr:                   errors.New("redis timeout"),
	}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(counter)
	account := &Account{ID: 503, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	shouldDisable := svc.HandleUpstreamError(
		context.Background(),
		account,
		http.StatusForbidden,
		http.Header{},
		[]byte(`{"error":{"message":"forbidden"}}`),
	)

	require.True(t, shouldDisable)
	require.Equal(t, 1, counter.gateCalls)
	require.Equal(t, 1, counter.incrCalls)
	require.Equal(t, 1, repo.tempCalls)
	require.Equal(t, 0, repo.setErrorCalls)
}

func TestGatex403_ProxyDisconnectPlainTextSkipped(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	counter := &openAI403GatedCounterStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(counter)
	account := &Account{ID: 504, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	cases := []string{
		"upstream connect error or disconnect/reset before headers. reset reason: connection termination",
		"  UPSTREAM CONNECT ERROR: reset by peer  ",
		"envoy disconnect/reset before headers",
	}
	for _, body := range cases {
		shouldDisable := svc.HandleUpstreamError(
			context.Background(),
			account,
			http.StatusForbidden,
			http.Header{},
			[]byte(body),
		)
		require.False(t, shouldDisable, "body=%q", body)
	}

	require.Equal(t, 0, counter.gateCalls)
	require.Equal(t, 0, counter.incrCalls)
	require.Equal(t, 0, repo.tempCalls)
	require.Equal(t, 0, repo.setErrorCalls)
}

func TestGatex403_ValidJSONNotExempted(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"echoed upstream connect error", `{"error":{"message":"upstream connect error or disconnect/reset before headers"}}`},
		{"auth credentials error", `{"error":{"message":"Invalid authentication credentials","type":"invalid_request_error","code":401}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &rateLimitAccountRepoStub{}
			counter := &openAI403GatedCounterStub{
				openAI403CounterCacheStub: openAI403CounterCacheStub{counts: []int64{1}},
				gateResults:               []bool{true},
			}
			svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc.SetOpenAI403CounterCache(counter)
			account := &Account{ID: 505, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

			shouldDisable := svc.HandleUpstreamError(
				context.Background(),
				account,
				http.StatusForbidden,
				http.Header{},
				[]byte(tc.body),
			)

			require.True(t, shouldDisable)
			require.Equal(t, 1, counter.gateCalls)
			require.Equal(t, 1, counter.incrCalls)
			require.Equal(t, 1, repo.tempCalls)
		})
	}
}

func TestGatexClearRecoveredCaches(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	counter := &openAI403CounterCacheStub{}
	tempCache := &gatexProbeTempCache{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, tempCache)
	svc.SetOpenAI403CounterCache(counter)
	svc.SetAccountRuntimeBlocker(blocker)

	svc.GatexClearRecoveredCaches(context.Background(), 601)

	require.Equal(t, []int64{601}, counter.resetCalls)
	require.Equal(t, []int64{601}, tempCache.deleted)
	require.Equal(t, []int64{601}, blocker.clearedIDs)
}
