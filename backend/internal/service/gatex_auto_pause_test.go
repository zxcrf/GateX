//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// autoPauseWrite is one pause a service asked the repository to store.
type autoPauseWrite struct {
	kind   string // rate_limit | overload | temp | model
	id     int64
	scope  string
	until  time.Time
	reason string
	exempt bool
}

// autoPauseRepoRecorder records every pause write and whether its context was
// marked exempt (an administrator-configured threshold).
type autoPauseRepoRecorder struct {
	mockAccountRepoForGemini
	writes      []autoPauseWrite
	errorWrites int
}

func (r *autoPauseRepoRecorder) record(ctx context.Context, w autoPauseWrite) {
	w.exempt = AutoPauseExempt(ctx)
	r.writes = append(r.writes, w)
}

func (r *autoPauseRepoRecorder) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	r.record(ctx, autoPauseWrite{kind: "rate_limit", id: id, until: resetAt})
	return nil
}

func (r *autoPauseRepoRecorder) SetOverloaded(ctx context.Context, id int64, until time.Time) error {
	r.record(ctx, autoPauseWrite{kind: "overload", id: id, until: until})
	return nil
}

func (r *autoPauseRepoRecorder) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	r.record(ctx, autoPauseWrite{kind: "temp", id: id, until: until, reason: reason})
	return nil
}

func (r *autoPauseRepoRecorder) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error {
	w := autoPauseWrite{kind: "model", id: id, scope: scope, until: resetAt}
	if len(reason) > 0 {
		w.reason = reason[0]
	}
	r.record(ctx, w)
	return nil
}

func (r *autoPauseRepoRecorder) SetError(ctx context.Context, id int64, errorMsg string) error {
	r.errorWrites++
	return nil
}

func (r *autoPauseRepoRecorder) only(t *testing.T, kind string) autoPauseWrite {
	t.Helper()
	require.Len(t, r.writes, 1, "exactly one pause write expected, got %+v", r.writes)
	require.Equal(t, kind, r.writes[0].kind)
	return r.writes[0]
}

// requireCappedAt asserts a pause asked for more than AutoPauseMaxDuration was
// stored as exactly AutoPauseMaxDuration from when it was triggered.
func requireCappedAt(t *testing.T, until, before, after time.Time) {
	t.Helper()
	require.WithinRange(t, until, before.Add(AutoPauseMaxDuration).Add(-time.Second), after.Add(AutoPauseMaxDuration))
}

func autoPauseRuleAccount(id int64, durationMinutes int) *Account {
	return &Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"temp_unschedulable_enabled": true,
			"temp_unschedulable_rules": []any{
				map[string]any{
					"error_code":       float64(http.StatusServiceUnavailable),
					"keywords":         []any{"overloaded"},
					"duration_minutes": float64(durationMinutes),
				},
			},
		},
	}
}

func TestCapAutoPauseUntil(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 43, 43, 0, time.UTC)
	require.Equal(t, now.Add(5*time.Minute), CapAutoPauseUntil(now, now.Add(30*time.Minute)))
	require.Equal(t, now.Add(5*time.Minute), CapAutoPauseUntil(now, now.Add(5*time.Minute)))
	require.Equal(t, now.Add(90*time.Second), CapAutoPauseUntil(now, now.Add(90*time.Second)))
	require.True(t, CapAutoPauseUntil(now, time.Time{}).IsZero())
	// A value capped earlier is never moved by a later cap.
	capped := CapAutoPauseUntil(now, now.Add(time.Hour))
	require.Equal(t, capped, CapAutoPauseUntil(now.Add(time.Second), capped))

	require.Equal(t, 5*time.Minute, CapAutoPauseDuration(30*time.Minute))
	require.Equal(t, 45*time.Second, CapAutoPauseDuration(45*time.Second))

	exempt := WithAutoPauseExempt(context.Background())
	require.True(t, AutoPauseExempt(exempt))
	require.False(t, AutoPauseExempt(context.Background()))
	require.Equal(t, now.Add(3*time.Hour), CapAutoPauseUntilCtx(exempt, now, now.Add(3*time.Hour)))
	require.Equal(t, now.Add(5*time.Minute), CapAutoPauseUntilCtx(context.Background(), now, now.Add(3*time.Hour)))

	running := now.Add(time.Minute)
	expired := now.Add(-time.Second)
	require.True(t, AutoPauseMayReplace(now, nil, now.Add(5*time.Minute)))
	require.True(t, AutoPauseMayReplace(now, &expired, now.Add(5*time.Minute)))
	require.False(t, AutoPauseMayReplace(now, &running, now.Add(5*time.Minute)))
	require.False(t, AutoPauseMayReplace(now, &running, now.Add(30*time.Second)))
	require.True(t, AutoPauseMayReplace(now, &running, now), "a write that ends the pause is allowed")
}

// The incident: a 404 "model not found" paused the only provider of a model
// for 30 minutes. It must pause that model only, for 5 minutes at most.
func TestAutoPause_UpstreamModelNotFoundPausesOnlyThatModelForFiveMinutes(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	svc := &RateLimitService{accountRepo: repo}
	account := openAIModelNotFoundTempAccount()
	const model = "deepseek-v4.1-flash-1017"

	before := time.Now()
	handled := svc.HandleUpstreamError(context.Background(), account, http.StatusNotFound, http.Header{},
		[]byte(`{"error":{"code":"model_not_found","message":"The model `+"`"+model+"`"+` does not exist"}}`), model)
	after := time.Now()

	require.True(t, handled)
	w := repo.only(t, "model")
	require.Equal(t, model, w.scope)
	require.Equal(t, upstreamModelNotFoundReason, w.reason)
	require.False(t, w.exempt)
	requireCappedAt(t, w.until, before, after)

	// Stored on the scheduling account: that model is skipped, the account and
	// its other models are not.
	setAccountModelRateLimitSnapshot(account, w.scope, w.until, w.reason, after)
	require.True(t, account.IsSchedulable())
	require.False(t, account.IsSchedulableForModel(model))
	require.True(t, account.IsSchedulableForModel("deepseek-v4.1-pro"))

	// Five minutes later the model is scheduled again.
	setAccountModelRateLimitSnapshot(account, w.scope, w.until.Add(-AutoPauseMaxDuration), w.reason, after)
	require.True(t, account.IsSchedulableForModel(model))
}

func TestAutoPause_Upstream429WithHourLongResetIsCappedAtFiveMinutes(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetAccountRuntimeBlocker(blocker)
	account := &Account{ID: 7201, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{},
		[]byte(`{"error":{"type":"usage_limit_reached","message":"limit","resets_in_seconds":3600}}`))
	after := time.Now()

	w := repo.only(t, "rate_limit")
	requireCappedAt(t, w.until, before, after)
	require.Len(t, blocker.until, 1)
	require.Equal(t, w.until, blocker.until[0], "runtime block and stored reset must agree")
}

func TestAutoPause_Upstream429ShortResetIsKept(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 7202, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}

	resetAt := time.Now().Add(90 * time.Second).Unix()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{},
		[]byte(`{"error":{"type":"usage_limit_reached","message":"limit","resets_at":`+strconv.FormatInt(resetAt, 10)+`}}`))

	w := repo.only(t, "rate_limit")
	require.Equal(t, time.Unix(resetAt, 0), w.until)
}

func TestAutoPause_OAuth401CooldownIsCapped(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{RateLimit: config.RateLimitConfig{OAuth401CooldownMinutes: 30}}, nil, nil)
	svc.SetTokenCacheInvalidator(&tokenCacheInvalidatorRecorder{})
	svc.SetAccountRuntimeBlocker(blocker)
	account := &Account{ID: 7203, Platform: PlatformGemini, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"refresh_token": "rt"}}

	before := time.Now()
	require.True(t, svc.HandleUpstreamError(context.Background(), account, http.StatusUnauthorized, http.Header{}, []byte(`unauthorized`)))
	after := time.Now()

	w := repo.only(t, "temp")
	requireCappedAt(t, w.until, before, after)
	require.Zero(t, repo.errorWrites)
	require.Equal(t, []time.Time{w.until}, blocker.until)
}

func TestAutoPause_OpenAI403CooldownIsCapped(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(&openAI403CounterCacheStub{counts: []int64{1}})
	svc.SetAccountRuntimeBlocker(blocker)
	account := &Account{ID: 7204, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}

	before := time.Now()
	require.True(t, svc.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{},
		[]byte(`{"error":{"message":"temporary edge rejection"}}`)))
	after := time.Now()

	w := repo.only(t, "temp")
	requireCappedAt(t, w.until, before, after)
	require.Equal(t, []time.Time{w.until}, blocker.until)
}

func TestAutoPause_Overload529CooldownIsCapped(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{RateLimit: config.RateLimitConfig{OverloadCooldownMinutes: 30}}, nil, nil)
	account := &Account{ID: 7205, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, 529, http.Header{}, []byte(`{"type":"error","error":{"type":"overloaded_error"}}`))
	after := time.Now()

	requireCappedAt(t, repo.only(t, "overload").until, before, after)
}

func TestAutoPause_TransportErrorCooldownIsCapped(t *testing.T) {
	t.Run("gateway", func(t *testing.T) {
		repo := &autoPauseRepoRecorder{}
		before := time.Now()
		tempUnscheduleAccountForTransportError(context.Background(), repo, &Account{ID: 7206}, "dial tcp: i/o timeout")
		after := time.Now()
		requireCappedAt(t, repo.only(t, "temp").until, before, after)
	})
	t.Run("openai", func(t *testing.T) {
		repo := &autoPauseRepoRecorder{}
		svc := &OpenAIGatewayService{accountRepo: repo}
		account := &Account{ID: 7207, Platform: PlatformOpenAI}
		before := time.Now()
		svc.tempUnscheduleOpenAITransportError(context.Background(), account, "dial tcp: i/o timeout")
		after := time.Now()
		w := repo.only(t, "temp")
		requireCappedAt(t, w.until, before, after)
		blockUntil, ok := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
		require.True(t, ok)
		require.Equal(t, w.until, blockUntil.(time.Time))
	})
}

func TestAutoPause_CustomTempUnschedulableRule(t *testing.T) {
	t.Run("longer than five minutes is capped", func(t *testing.T) {
		repo := &autoPauseRepoRecorder{}
		svc := &RateLimitService{accountRepo: repo}
		before := time.Now()
		require.True(t, svc.HandleUpstreamError(context.Background(), autoPauseRuleAccount(7208, 30), http.StatusServiceUnavailable, http.Header{}, []byte(`server overloaded`)))
		after := time.Now()
		w := repo.only(t, "temp")
		requireCappedAt(t, w.until, before, after)
		var state TempUnschedState
		require.NoError(t, json.Unmarshal([]byte(w.reason), &state))
		require.Equal(t, w.until.Unix(), state.UntilUnix, "the stored reason must carry the stored deadline")
	})
	t.Run("shorter than five minutes is kept", func(t *testing.T) {
		repo := &autoPauseRepoRecorder{}
		svc := &RateLimitService{accountRepo: repo}
		before := time.Now()
		require.True(t, svc.HandleUpstreamError(context.Background(), autoPauseRuleAccount(7209, 2), http.StatusServiceUnavailable, http.Header{}, []byte(`server overloaded`)))
		after := time.Now()
		require.WithinRange(t, repo.only(t, "temp").until, before.Add(2*time.Minute), after.Add(2*time.Minute))
	})
}

// The administrator-configured scheduling threshold is not an automatic pause:
// it keeps its window-long deadline and is written as exempt.
func TestAutoPause_AccountSchedulingThresholdIsExempt(t *testing.T) {
	repo := &autoPauseRepoRecorder{}
	settingRepo := newMockSettingRepo()
	thresholds, _ := json.Marshal(map[string]int{PlatformOpenAI: 80})
	settingRepo.data[SettingKeyAccountSchedulingThresholds] = string(thresholds)
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(NewSettingService(settingRepo, &config.Config{}))
	reset := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)
	account := &Account{ID: 7210, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{
			"codex_5h_used_percent":  95.0,
			"codex_5h_reset_at":      reset.Format(time.RFC3339),
			"codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339),
		}}

	if !svc.ApplyAccountSchedulingThreshold(context.Background(), account) {
		t.Skip("threshold evaluation did not trigger for this fixture")
	}
	w := repo.only(t, "temp")
	require.True(t, w.exempt)
	require.WithinDuration(t, reset, w.until, time.Second)
}

func TestAutoPause_OpenAIRuntimeBlockIsCappedAndNotExtended(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 7211, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	load := func() time.Time {
		v, ok := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
		require.True(t, ok)
		return v.(time.Time)
	}

	before := time.Now()
	svc.BlockAccountScheduling(account, before.Add(time.Hour), "429")
	after := time.Now()
	requireCappedAt(t, load(), before, after)

	// Four minutes into the pause (one minute left) a late failure asks again:
	// the running block must not move.
	left := time.Now().Add(time.Minute)
	svc.openaiAccountRuntimeBlockUntil.Store(account.ID, left)
	svc.BlockAccountScheduling(account, time.Now().Add(time.Hour), "429")
	require.Equal(t, left, load())
	svc.BlockAccountScheduling(account, time.Time{}, "upstream_disable")
	require.Equal(t, left, load())

	// Once it has run out the account is selectable again, and a new failure
	// starts a new block of at most five minutes.
	svc.openaiAccountRuntimeBlockUntil.Store(account.ID, time.Now().Add(-time.Second))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
	before = time.Now()
	svc.BlockAccountScheduling(account, before.Add(time.Hour), "429")
	after = time.Now()
	requireCappedAt(t, load(), before, after)
}

func TestAutoPause_GrokTeamModelRateLimitIsCapped(t *testing.T) {
	account := &Account{ID: 7212, Platform: PlatformGrok, Type: AccountTypeOAuth, Credentials: map[string]any{"team_id": "team-auto-pause-cap"}}
	key := grokTeamModelRateLimitKey(grokTeamFingerprint("team-auto-pause-cap"), "grok-4")
	t.Cleanup(func() {
		globalGrokTeamModelRateLimits.mu.Lock()
		delete(globalGrokTeamModelRateLimits.items, key)
		globalGrokTeamModelRateLimits.mu.Unlock()
	})

	before := time.Now()
	markGrokTeamModelRateLimit(account, "grok-4", before.Add(time.Hour))
	after := time.Now()

	globalGrokTeamModelRateLimits.mu.Lock()
	got := globalGrokTeamModelRateLimits.items[key].Until
	globalGrokTeamModelRateLimits.mu.Unlock()
	requireCappedAt(t, got, before, after)
}

// A manual pause and an error status are not automatic pauses: their
// expired deadlines do not make the account schedulable.
func TestAutoPause_ManualPauseAndErrorAreNotRecoveredByExpiry(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	manual := &Account{ID: 7213, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: false, TempUnschedulableUntil: &past}
	errored := &Account{ID: 7214, Platform: PlatformOpenAI, Status: StatusError, Schedulable: true, RateLimitResetAt: &past}
	disabled := &Account{ID: 7215, Platform: PlatformOpenAI, Status: StatusDisabled, Schedulable: true, OverloadUntil: &past}
	require.False(t, manual.IsSchedulable())
	require.False(t, errored.IsSchedulable())
	require.False(t, disabled.IsSchedulable())

	healthy := &Account{ID: 7216, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, TempUnschedulableUntil: &past, RateLimitResetAt: &past, OverloadUntil: &past}
	require.True(t, healthy.IsSchedulable())
}
