package service

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// GatexTokenGuard decides whether user may obtain a login token. A non-nil
// error denies and is returned to the caller unchanged.
type GatexTokenGuard func(ctx context.Context, user *User) error

var (
	gatexTokenGuard     atomic.Pointer[GatexTokenGuard]
	gatexGuardRequired  atomic.Bool
	gatexMissingGuardOn sync.Once
)

// SetGatexTokenGuard installs the guard once at startup (nil uninstalls).
func SetGatexTokenGuard(g GatexTokenGuard) {
	if g == nil {
		gatexTokenGuard.Store(nil)
		return
	}
	gatexTokenGuard.Store(&g)
}

// RequireGatexTokenGuard marks this process as a GateX build: from now on, with
// no guard installed every login path is DENIED (fail closed) instead of
// allowed. Call it as the first statement of main.
func RequireGatexTokenGuard() { gatexGuardRequired.Store(true) }

// GatexTokenGuardInstalled reports whether a guard is installed.
func GatexTokenGuardInstalled() bool { return gatexTokenGuard.Load() != nil }

// CheckGatexTokenGuard runs the guard for a login-style token issue.
func CheckGatexTokenGuard(ctx context.Context, user *User) error {
	return checkGatexTokenGuard(ctx, user, "")
}

// checkGatexTokenGuard runs the guard for token issue paths. A non-empty
// familyID means refresh of an existing session (or a GateX-minted one) and
// is not a login, so it is never guarded. With no guard installed it is a
// no-op, unless RequireGatexTokenGuard was called, in which case it denies.
func checkGatexTokenGuard(ctx context.Context, user *User, familyID string) error {
	if familyID != "" {
		return nil
	}
	if g := gatexTokenGuard.Load(); g != nil {
		return (*g)(ctx, user)
	}
	if gatexGuardRequired.Load() {
		gatexMissingGuardOn.Do(func() {
			slog.Error("GateX token guard is required but not installed: denying every login")
		})
		return ErrInvalidCredentials
	}
	return nil
}

// GatexAPIKeyStatusGuard decides whether an API key's owner may set the key to
// newStatus through the user-facing key update. A non-nil error refuses the
// update and is returned to the caller unchanged.
type GatexAPIKeyStatusGuard func(ctx context.Context, keyID int64, newStatus string) error

var gatexAPIKeyStatusGuard atomic.Pointer[GatexAPIKeyStatusGuard]

// SetGatexAPIKeyStatusGuard installs the guard once at startup (nil uninstalls).
func SetGatexAPIKeyStatusGuard(g GatexAPIKeyStatusGuard) {
	if g == nil {
		gatexAPIKeyStatusGuard.Store(nil)
		return
	}
	gatexAPIKeyStatusGuard.Store(&g)
}

// checkGatexAPIKeyStatusGuard runs the guard for a status change requested
// through APIKeyService.Update. With no guard installed it is a no-op.
func checkGatexAPIKeyStatusGuard(ctx context.Context, keyID int64, newStatus string) error {
	if g := gatexAPIKeyStatusGuard.Load(); g != nil {
		return (*g)(ctx, keyID, newStatus)
	}
	return nil
}

// GatexAPIKeyDeleteGuard decides whether an API key's owner may delete the key
// through the user-facing key delete. A non-nil error refuses the delete and is
// returned to the caller unchanged.
type GatexAPIKeyDeleteGuard func(ctx context.Context, keyID int64) error

var gatexAPIKeyDeleteGuard atomic.Pointer[GatexAPIKeyDeleteGuard]

// SetGatexAPIKeyDeleteGuard installs the guard once at startup (nil uninstalls).
func SetGatexAPIKeyDeleteGuard(g GatexAPIKeyDeleteGuard) {
	if g == nil {
		gatexAPIKeyDeleteGuard.Store(nil)
		return
	}
	gatexAPIKeyDeleteGuard.Store(&g)
}

// checkGatexAPIKeyDeleteGuard runs the guard for a delete requested through
// APIKeyService.Delete. With no guard installed it is a no-op.
func checkGatexAPIKeyDeleteGuard(ctx context.Context, keyID int64) error {
	if g := gatexAPIKeyDeleteGuard.Load(); g != nil {
		return (*g)(ctx, keyID)
	}
	return nil
}

// GatexGuardUserID applies the guard to a user identified by id, for paths that
// only hold an id. An unknown user is not guarded; a lookup failure denies.
func (s *AuthService) GatexGuardUserID(ctx context.Context, id int64) error {
	if id <= 0 || (!GatexTokenGuardInstalled() && !gatexGuardRequired.Load()) {
		return nil
	}
	if s == nil || s.userRepo == nil {
		return ErrInvalidCredentials
	}
	u, err := s.userRepo.GetByID(ctx, id)
	if errors.Is(err, ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return ErrInvalidCredentials
	}
	return checkGatexTokenGuard(ctx, u, "")
}

// GatexRateLimiter enforces the GateX rate-limit policies (request and token
// windows per member row and per API key) on the gateway.
type GatexRateLimiter interface {
	// Admit counts one request of the member row userID through key apiKeyID
	// (0 = none). A non-nil error refuses the request and is returned to the
	// caller unchanged; it must match ErrGatexRateLimited.
	Admit(ctx context.Context, userID, apiKeyID int64) error
	// AddTokens adds the tokens of a billed request.
	AddTokens(ctx context.Context, userID, apiKeyID, tokens int64)
}

// GatexRateLimitMessagePrefix starts the message of every GateX rate-limit
// refusal (lower case). The ops error log recognises it as a local business
// limit, so these refusals never count as provider failures.
const GatexRateLimitMessagePrefix = "rate limit policy exceeded"

// ErrGatexRateLimited is the refusal of a GateX rate-limit policy (429). The
// limiter returns copies carrying the exceeded rule in the message and
// metadata["retry_after"] (seconds).
var ErrGatexRateLimited = infraerrors.TooManyRequests("GATEX_RATE_LIMITED", GatexRateLimitMessagePrefix)

type gatexRateLimiterBox struct{ l GatexRateLimiter }

var gatexRateLimiter atomic.Pointer[gatexRateLimiterBox]

// SetGatexRateLimiter installs the limiter once at startup (nil uninstalls).
func SetGatexRateLimiter(l GatexRateLimiter) {
	if l == nil {
		gatexRateLimiter.Store(nil)
		return
	}
	gatexRateLimiter.Store(&gatexRateLimiterBox{l: l})
}

// checkGatexRateLimit runs the limiter for one request (CheckBillingEligibility).
func checkGatexRateLimit(ctx context.Context, user *User, apiKey *APIKey) error {
	b := gatexRateLimiter.Load()
	if b == nil || user == nil {
		return nil
	}
	var keyID int64
	if apiKey != nil {
		keyID = apiKey.ID
	}
	return b.l.Admit(ctx, user.ID, keyID)
}

// GatexCheckRateLimitTurn runs the limiter for a later turn of an OpenAI
// WebSocket session: the session's first turn went through
// CheckBillingEligibility, the later ones only through the turn hooks.
func GatexCheckRateLimitTurn(ctx context.Context, apiKey *APIKey) error {
	b := gatexRateLimiter.Load()
	if b == nil || apiKey == nil {
		return nil
	}
	userID := apiKey.UserID
	if apiKey.User != nil {
		userID = apiKey.User.ID
	}
	return b.l.Admit(ctx, userID, apiKey.ID)
}

// addGatexRateTokens adds the tokens of a billed request: input + output +
// cache creation + cache read (UsageLog.TotalTokens).
func addGatexRateTokens(p *postUsageBillingParams, usageLog *UsageLog) {
	b := gatexRateLimiter.Load()
	if b == nil || p == nil || p.User == nil || usageLog == nil {
		return
	}
	tokens := int64(usageLog.TotalTokens())
	if tokens <= 0 {
		return
	}
	var keyID int64
	if p.APIKey != nil {
		keyID = p.APIKey.ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	b.l.AddTokens(ctx, p.User.ID, keyID, tokens)
}

// GatexRateLimitRetryAfter reports whether err is a GateX rate-limit refusal
// and the seconds until the exceeded window ends (at least 1).
func GatexRateLimitRetryAfter(err error) (int, bool) {
	if !errors.Is(err, ErrGatexRateLimited) {
		return 0, false
	}
	retry := 1
	var appErr *infraerrors.ApplicationError
	if errors.As(err, &appErr) {
		if n, perr := strconv.Atoi(appErr.Metadata["retry_after"]); perr == nil && n > 0 {
			retry = n
		}
	}
	return retry, true
}

// GatexGuardTargetUser is GatexGuardUserID for an optional id.
func (s *AuthService) GatexGuardTargetUser(ctx context.Context, id *int64) error {
	if id == nil {
		return nil
	}
	return s.GatexGuardUserID(ctx, *id)
}

/* ---------------- GateX Unified Routing Engine Hook ---------------- */

const (
	GatexQoSMessagePrefix  = "qos concurrency limit exceeded"
	GatexQoSCodeTimeout    = "qos_queue_timeout"
	GatexQoSCodeQueueFull  = "qos_queue_full"
	GatexQoSCodeFailFast   = "qos_fail_fast"
	GatexQoSCodeKeyLimit   = "qos_key_limit_exceeded"
	GatexQoSCodeUserLimit  = "qos_user_limit_exceeded"
	GatexQoSCodeNoCapacity = "qos_no_capacity"
)

// GatexQoSError represents a local QoS concurrency rejection (429 / 503).
type GatexQoSError struct {
	Status          int
	Code            string
	Message         string
	RetryAfter      int
	Effective       GatexQoSEffectiveContext
	MaxWaitSeconds  int
	Mode            string
	Level           string
	Path            string
	WaitMs          int64
	Rank            int
	QueueUsed       int
	QueueMinSlots   int
	QueueMaxSlots   int
	PoolUsed        int
	PoolCapacity    int
	HardReserveNote string
	OverflowPolicy  string
	RejectKind      string
}

func (e *GatexQoSError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// GatexQoSErrorDetails extracts HTTP / SSE rendering details when err is a QoS rejection.
func GatexQoSErrorDetails(err error) (status int, errType, code, msg string, retryAfter int, ok bool) {
	var qe *GatexQoSError
	if !errors.As(err, &qe) || qe == nil {
		return 0, "", "", "", 0, false
	}
	errType = "rate_limit_error"
	if qe.Status == 503 {
		errType = "api_error"
	}
	return qe.Status, errType, qe.Code, qe.Message, qe.RetryAfter, true
}

// GatexRequestSlotState holds mutable request-scoped QoS & routing state referenced by
// pointer from context so handlers that capture ctx prior to slot acquisition still
// observe execution-phase protection and overflow-fallback status.
type GatexRequestSlotState struct {
	apiKeyID           atomic.Int64
	qosExecution       atomic.Bool
	qosEnforced        atomic.Bool
	overflowFallback   atomic.Bool
	policyID           atomic.Int64
	isVIP              atomic.Bool
	mu                 sync.Mutex
	lastFallbackQoSErr *GatexQoSError
	qosQueueID         int64
	qosQueueCode       string
	qosBillingMult     float64
	qosBillingActive   bool
}

// GatexQoSBillingSnapshot is an immutable snapshot of the queue and billing
// multiplier locked at QoS admission time.
type GatexQoSBillingSnapshot struct {
	QueueID           int64
	QueueCode         string
	BillingMultiplier float64
	Active            bool
}

func normalizeQoSBillingMultiplier(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 1.0
	}
	return v
}

func (s *GatexRequestSlotState) SetQoSBilling(queueID int64, queueCode string, mult float64, active bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !active || queueID <= 0 {
		s.qosQueueID = 0
		s.qosQueueCode = ""
		s.qosBillingMult = 1.0
		s.qosBillingActive = false
		return
	}
	s.qosQueueID = queueID
	s.qosQueueCode = queueCode
	s.qosBillingMult = normalizeQoSBillingMultiplier(mult)
	s.qosBillingActive = true
}

func (s *GatexRequestSlotState) QoSBilling() GatexQoSBillingSnapshot {
	if s == nil {
		return GatexQoSBillingSnapshot{BillingMultiplier: 1.0}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.qosBillingActive || s.qosQueueID <= 0 {
		return GatexQoSBillingSnapshot{BillingMultiplier: 1.0}
	}
	return GatexQoSBillingSnapshot{
		QueueID:           s.qosQueueID,
		QueueCode:         s.qosQueueCode,
		BillingMultiplier: normalizeQoSBillingMultiplier(s.qosBillingMult),
		Active:            true,
	}
}

func (s *GatexRequestSlotState) APIKeyID() int64 {
	if s == nil {
		return 0
	}
	return s.apiKeyID.Load()
}
func (s *GatexRequestSlotState) SetAPIKeyID(id int64) {
	if s != nil {
		s.apiKeyID.Store(id)
	}
}
func (s *GatexRequestSlotState) QoSExecution() bool {
	return s != nil && s.qosExecution.Load()
}
func (s *GatexRequestSlotState) SetQoSExecution(v bool) {
	if s != nil {
		s.qosExecution.Store(v)
	}
}
func (s *GatexRequestSlotState) QoSEnforced() bool {
	return s != nil && s.qosEnforced.Load()
}
func (s *GatexRequestSlotState) SetQoSEnforced(v bool) {
	if s != nil {
		s.qosEnforced.Store(v)
	}
}
func (s *GatexRequestSlotState) OverflowFallback() bool {
	return s != nil && s.overflowFallback.Load()
}
func (s *GatexRequestSlotState) SetOverflowFallback(v bool) {
	if s != nil {
		s.overflowFallback.Store(v)
	}
}
func (s *GatexRequestSlotState) PolicyID() int64 {
	if s == nil {
		return 0
	}
	return s.policyID.Load()
}
func (s *GatexRequestSlotState) SetPolicyID(id int64) {
	if s != nil {
		s.policyID.Store(id)
	}
}
func (s *GatexRequestSlotState) IsVIP() bool {
	return s != nil && s.isVIP.Load()
}
func (s *GatexRequestSlotState) SetVIP(v bool) {
	if s != nil {
		s.isVIP.Store(v)
	}
}
func (s *GatexRequestSlotState) LastFallbackQoSErr() *GatexQoSError {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastFallbackQoSErr
}
func (s *GatexRequestSlotState) SetLastFallbackQoSErr(err *GatexQoSError) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastFallbackQoSErr = err
}

type (
	gatexRoutingCtxKey    struct{}
	gatexReqModelCtxKey   struct{}
	gatexSlotStateCtxKey  struct{}
	gatexExecRelCtxKey    struct{}
	gatexQoSBillingCtxKey struct{}
)

// WithGatexQoSBillingSnapshot attaches an immutable QoS billing snapshot onto ctx
// so async billing workers observe the admission-locked multiplier even if the
// mutable request slot state later changes or goes out of scope.
func WithGatexQoSBillingSnapshot(ctx context.Context, snap GatexQoSBillingSnapshot) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !snap.Active || snap.QueueID <= 0 {
		snap = GatexQoSBillingSnapshot{BillingMultiplier: 1.0, Active: false}
	} else {
		snap.BillingMultiplier = normalizeQoSBillingMultiplier(snap.BillingMultiplier)
	}
	return context.WithValue(ctx, gatexQoSBillingCtxKey{}, snap)
}

// GatexQoSBillingFromContext returns the immutable QoS billing snapshot if set,
// otherwise the current mutable GatexRequestSlotState billing snapshot.
func GatexQoSBillingFromContext(ctx context.Context) GatexQoSBillingSnapshot {
	if ctx != nil {
		if snap, ok := ctx.Value(gatexQoSBillingCtxKey{}).(GatexQoSBillingSnapshot); ok {
			if !snap.Active || snap.QueueID <= 0 {
				return GatexQoSBillingSnapshot{BillingMultiplier: 1.0}
			}
			snap.BillingMultiplier = normalizeQoSBillingMultiplier(snap.BillingMultiplier)
			return snap
		}
		if st := GatexSlotStateFromContext(ctx); st != nil {
			return st.QoSBilling()
		}
	}
	return GatexQoSBillingSnapshot{BillingMultiplier: 1.0}
}

// GatexQoSBillingMultiplierFromContext returns the effective QoS billing multiplier
// for token billing, inflight reservations, and profit control (1.0 when inactive).
func GatexQoSBillingMultiplierFromContext(ctx context.Context) float64 {
	snap := GatexQoSBillingFromContext(ctx)
	if !snap.Active {
		return 1.0
	}
	return normalizeQoSBillingMultiplier(snap.BillingMultiplier)
}

// GatexRoutingContext carries request-scoped routing policy, VIP, QoS,
// primary/fallback, and reserved data-security hints through Gateway contexts.
type GatexRoutingContext struct {
	PolicyID            int64
	IsVIP               bool
	QoSEnforced         bool
	InFallback          bool
	SensitiveHardFilter bool
	RequiredDataLevel   int
	RequestedModel      string
}

// WithGatexSlotState attaches a shared mutable slot-state pointer onto ctx.
func WithGatexSlotState(ctx context.Context, st *GatexRequestSlotState) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, gatexSlotStateCtxKey{}, st)
}

// GatexSlotStateFromContext retrieves the shared slot-state pointer if attached.
func GatexSlotStateFromContext(ctx context.Context) *GatexRequestSlotState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(gatexSlotStateCtxKey{}).(*GatexRequestSlotState)
	return st
}

// EnsureGatexSlotState returns an existing slot-state pointer on ctx or attaches a new one.
func EnsureGatexSlotState(ctx context.Context) (context.Context, *GatexRequestSlotState) {
	if ctx == nil {
		ctx = context.Background()
	}
	if st := GatexSlotStateFromContext(ctx); st != nil {
		return ctx, st
	}
	st := &GatexRequestSlotState{}
	return context.WithValue(ctx, gatexSlotStateCtxKey{}, st), st
}

// WithGatexAPIKeyID stores apiKeyID in ctx's shared slot state.
func WithGatexAPIKeyID(ctx context.Context, apiKeyID int64) context.Context {
	ctx, st := EnsureGatexSlotState(ctx)
	st.SetAPIKeyID(apiKeyID)
	return ctx
}

// GatexAPIKeyIDFromContext returns the API key ID from ctx's shared slot state (or 0).
func GatexAPIKeyIDFromContext(ctx context.Context) int64 {
	return GatexSlotStateFromContext(ctx).APIKeyID()
}

// WithGatexQoSExecutionRelease marks ctx as holding an execution-phase QoS slot whose
// release must be bound strictly to upstream completion rather than client ctx.Done().
func WithGatexQoSExecutionRelease(ctx context.Context, enabled bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if st := GatexSlotStateFromContext(ctx); st != nil {
		st.SetQoSExecution(enabled)
	}
	return context.WithValue(ctx, gatexExecRelCtxKey{}, enabled)
}

// IsGatexQoSExecutionRelease reports whether ctx is protected against early client-disconnect release.
func IsGatexQoSExecutionRelease(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if st := GatexSlotStateFromContext(ctx); st != nil && st.QoSExecution() {
		return true
	}
	v, _ := ctx.Value(gatexExecRelCtxKey{}).(bool)
	return v
}

// WithGatexRoutingContext attaches rc to ctx.
func WithGatexRoutingContext(ctx context.Context, rc GatexRoutingContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if st := GatexSlotStateFromContext(ctx); st != nil {
		if rc.PolicyID > 0 {
			st.SetPolicyID(rc.PolicyID)
		}
		if rc.IsVIP {
			st.SetVIP(true)
		}
		if rc.QoSEnforced {
			st.SetQoSEnforced(true)
		}
		if rc.InFallback {
			st.SetOverflowFallback(true)
		}
	}
	return context.WithValue(ctx, gatexRoutingCtxKey{}, rc)
}

// GatexRoutingContextFromContext retrieves GatexRoutingContext from ctx merged with live shared slot state.
func GatexRoutingContextFromContext(ctx context.Context) GatexRoutingContext {
	if ctx == nil {
		return GatexRoutingContext{}
	}
	rc, _ := ctx.Value(gatexRoutingCtxKey{}).(GatexRoutingContext)
	if st := GatexSlotStateFromContext(ctx); st != nil {
		if rc.PolicyID <= 0 && st.PolicyID() > 0 {
			rc.PolicyID = st.PolicyID()
		}
		if st.IsVIP() {
			rc.IsVIP = true
		}
		if st.QoSEnforced() {
			rc.QoSEnforced = true
		}
		if st.OverflowFallback() {
			rc.InFallback = true
		}
	}
	return rc
}

// WithGatexQoSOverflowFallback marks ctx as an overflow fallback pass so the
// unified routing engine selects fallback-only sources instead of primary sources.
func WithGatexQoSOverflowFallback(ctx context.Context) context.Context {
	if st := GatexSlotStateFromContext(ctx); st != nil {
		st.SetOverflowFallback(true)
		st.SetQoSEnforced(true)
	}
	rc := GatexRoutingContextFromContext(ctx)
	rc.InFallback = true
	rc.QoSEnforced = true
	return WithGatexRoutingContext(ctx, rc)
}

// ClearGatexQoSOverflowFallback clears InFallback / overflow-fallback flags on ctx and
// its shared slot state before retrying with a newly admitted cross-model fallback target.
func ClearGatexQoSOverflowFallback(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	rc := GatexRoutingContextFromContext(ctx)
	if st := GatexSlotStateFromContext(ctx); st != nil {
		st.SetOverflowFallback(false)
		rc.QoSEnforced = st.QoSEnforced()
	}
	rc.InFallback = false
	return context.WithValue(ctx, gatexRoutingCtxKey{}, rc)
}

// WithGatexFallbackCompositeContext updates composite target platform and route
// context keys cleanly when switching to a cross-model fallback target so stale
// upstream/public model hints from the failed primary model do not leak across.
func WithGatexFallbackCompositeContext(ctx context.Context, publicModel, targetPlatform string, decision CompositeRouteDecision) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if decision.Matched {
		ctx = WithResolvedTargetPlatform(ctx, decision.TargetPlatform)
		ctx = context.WithValue(ctx, ctxkey.ResolvedUpstreamModel, strings.TrimSpace(decision.UpstreamModel))
		ctx = context.WithValue(ctx, ctxkey.RequestedPublicModel, strings.TrimSpace(publicModel))
		ctx = context.WithValue(ctx, ctxkey.CompositeRouteSource, strings.TrimSpace(decision.Source))
		return ctx
	}
	ctx = context.WithValue(ctx, ctxkey.ResolvedUpstreamModel, "")
	ctx = context.WithValue(ctx, ctxkey.RequestedPublicModel, "")
	ctx = context.WithValue(ctx, ctxkey.CompositeRouteSource, "")
	if tp := strings.TrimSpace(targetPlatform); tp != "" {
		ctx = WithResolvedTargetPlatform(ctx, tp)
	}
	return ctx
}

// WithGatexRequestedModel stores the canonical requested public model code on ctx.
func WithGatexRequestedModel(ctx context.Context, model string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, gatexReqModelCtxKey{}, model)
}

// GatexRequestedModelFromContext returns the canonical requested public model
// code attached to ctx, or "" when unset.
func GatexRequestedModelFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	model, _ := ctx.Value(gatexReqModelCtxKey{}).(string)
	return model
}

// GatexQoSAdmitAction reports the Stage 2 QoS admitter outcome.
type GatexQoSAdmitAction int

const (
	GatexQoSActionLegacy GatexQoSAdmitAction = iota
	GatexQoSActionAdmitted
	GatexQoSActionOverflowFallback
)

// GatexQoSEffectiveContext holds resolved queue, routing policy, and VIP attributes.
type GatexQoSEffectiveContext struct {
	QueueID           int64
	QueueCode         string
	PolicyID          int64
	IsVIP             bool
	PerKeyMax         int
	PerUserMax        int
	BillingMultiplier float64
}

// GatexQoSAdmitRequest carries request parameters for Stage 2 QoS admission.
type GatexQoSAdmitRequest struct {
	NativeUserID        int64
	APIKeyID            int64
	ModelCode           string
	IsStream            bool
	NonBlocking         bool
	SensitiveHardFilter bool
	OnStreamPing        func() error
}

// GatexQoSAdmitResult contains the QoS decision and reverse-order release closure.
type GatexQoSAdmitResult struct {
	Action            GatexQoSAdmitAction
	Degraded          bool
	Release           func()
	Effective         GatexQoSEffectiveContext
	MaxWaitSeconds    int
	BillingMultiplier float64
	Mode              string
	Level             string
	Path              string
	WaitMs            int64
	Rank              int
	QueueUsed         int
	QueueMinSlots     int
	QueueMaxSlots     int
	PoolUsed          int
	PoolCapacity      int
	HardReserveNote   string
	OverflowPolicy    string
	RejectKind        string
}

// GatexQoSAdmitter is installed at startup by internal/gatex to manage tiered QoS concurrency.
type GatexQoSAdmitter interface {
	ResolveContext(nativeUserID, apiKeyID int64) GatexQoSEffectiveContext
	Admit(ctx context.Context, req GatexQoSAdmitRequest) (GatexQoSAdmitResult, error)
	SwitchModelSlot(ctx context.Context, req GatexQoSAdmitRequest, prevRelease func(), allowCheck func(context.Context, string) error) (GatexQoSAdmitResult, error)
}

type gatexQoSAdmitterBox struct{ a GatexQoSAdmitter }

var gatexQoSAdmitter atomic.Pointer[gatexQoSAdmitterBox]

// SetGatexQoSAdmitter installs the QoS admitter once at startup (nil uninstalls).
func SetGatexQoSAdmitter(a GatexQoSAdmitter) {
	if a == nil {
		gatexQoSAdmitter.Store(nil)
		return
	}
	gatexQoSAdmitter.Store(&gatexQoSAdmitterBox{a: a})
}

// LoadGatexQoSAdmitter returns the installed QoS admitter (nil when not wired).
func LoadGatexQoSAdmitter() GatexQoSAdmitter {
	if b := gatexQoSAdmitter.Load(); b != nil {
		return b.a
	}
	return nil
}

type gatexQoSWaitingTotalBox struct{ fn func(context.Context) int64 }

var gatexQoSWaitingTotalFn atomic.Pointer[gatexQoSWaitingTotalBox]

// SetGatexQoSWaitingTotalHook installs a best-effort provider returning the
// cluster-wide live waiter total across published QoS models.
func SetGatexQoSWaitingTotalHook(fn func(context.Context) int64) {
	if fn == nil {
		gatexQoSWaitingTotalFn.Store(nil)
		return
	}
	gatexQoSWaitingTotalFn.Store(&gatexQoSWaitingTotalBox{fn: fn})
}

func gatexQoSWaitingTotal(ctx context.Context) int64 {
	if b := gatexQoSWaitingTotalFn.Load(); b != nil && b.fn != nil {
		return b.fn(ctx)
	}
	return 0
}

type gatexAccountChangeBox struct{ fn func(context.Context) }

var gatexAccountChangeFn atomic.Pointer[gatexAccountChangeBox]

// SetGatexAccountChangeHook installs an async listener notified when upstream
// account availability changes in the repository layer.
func SetGatexAccountChangeHook(fn func(context.Context)) {
	if fn == nil {
		gatexAccountChangeFn.Store(nil)
		return
	}
	gatexAccountChangeFn.Store(&gatexAccountChangeBox{fn: fn})
}

// NotifyGatexAccountChanged signals installed listeners that an upstream account's
// schedulable or rate-limit state changed (excluding observation-only updates).
func NotifyGatexAccountChanged(ctx context.Context) {
	if b := gatexAccountChangeFn.Load(); b != nil && b.fn != nil {
		b.fn(ctx)
	}
}

// GatexQoSUsageMetaRecord is persisted to gatex_qos_usage_meta alongside usage_logs.
type GatexQoSUsageMetaRecord struct {
	RequestID         string
	QueueID           int64
	QueueCode         string
	BillingMultiplier float64
}

// GatexQoSUsageMetaHook records the locked QoS queue and billing multiplier for a billed call.
type GatexQoSUsageMetaHook func(ctx context.Context, rec GatexQoSUsageMetaRecord)

type gatexQoSUsageMetaBox struct{ fn GatexQoSUsageMetaHook }

var gatexQoSUsageMetaFn atomic.Pointer[gatexQoSUsageMetaBox]

// SetGatexQoSUsageMetaHook installs the sidecar usage meta writer once at startup (nil clears).
func SetGatexQoSUsageMetaHook(fn GatexQoSUsageMetaHook) {
	if fn == nil {
		gatexQoSUsageMetaFn.Store(nil)
		return
	}
	gatexQoSUsageMetaFn.Store(&gatexQoSUsageMetaBox{fn: fn})
}

func recordGatexQoSUsageMeta(ctx context.Context, usageLog *UsageLog) {
	b := gatexQoSUsageMetaFn.Load()
	if b == nil || b.fn == nil || usageLog == nil {
		return
	}
	reqID := strings.TrimSpace(usageLog.RequestID)
	if reqID == "" {
		return
	}
	snap := GatexQoSBillingFromContext(ctx)
	if !snap.Active || snap.QueueID <= 0 {
		return
	}
	b.fn(ctx, GatexQoSUsageMetaRecord{
		RequestID:         reqID,
		QueueID:           snap.QueueID,
		QueueCode:         snap.QueueCode,
		BillingMultiplier: normalizeQoSBillingMultiplier(snap.BillingMultiplier),
	})
}

// GatexRoutingCandidate describes one schedulable upstream account passed into
// GatexRoutingEngine.RankCandidates.
type GatexRoutingCandidate struct {
	AccountID      int64
	Priority       int
	Concurrency    int
	LoadFactor     int
	InUse          int
	LoadRate       int
	Platform       string
	LastUsedUnixMs int64
	IsOAuth        bool
}

// GatexWeightSelection commits or releases a smooth weighted round-robin credit reservation.
type GatexWeightSelection interface {
	Commit(accountID int64)
	Cancel()
}

// GatexRoutingFilterStep summarizes one filter stage in GatexRoutingTrace.
type GatexRoutingFilterStep struct {
	Name  string
	Val   string
	Hit   bool
	Final bool
}

// GatexRoutingCandidateTrace captures one candidate's ranking metrics or exclusion reason.
type GatexRoutingCandidateTrace struct {
	AccountID int64
	Priority  int
	Status    string
	Metric1   string
	Metric2   string
	Reason    string
}

// GatexRoutingTrace captures the 5-stage filtering pipeline and per-candidate basis from RankCandidates.
type GatexRoutingTrace struct {
	Mode           string
	Formula        string
	CandidateCount int
	Pipeline       []GatexRoutingFilterStep
	Candidates     []GatexRoutingCandidateTrace
}

// GatexRoutingInput describes one candidate ranking request.
type GatexRoutingInput struct {
	GroupID             int64
	ModelCode           string
	PolicyID            int64
	StickyAccountID     int64
	IsStrongSticky      bool
	QoSEnforced         bool
	InFallback          bool
	IsVIP               bool
	SensitiveHardFilter bool
	RequiredDataLevel   int
	Candidates          []GatexRoutingCandidate
	CollectTrace        bool
}

// GatexRoutingOutput holds the ordered candidate IDs and side-effect tokens from ranking.
type GatexRoutingOutput struct {
	OrderedIDs              []int64
	RescueIDs               []int64
	ProbeClaimedIDs         []int64
	SoftDriftSticky         bool
	CancelCrossRegionSticky bool
	TTFTP99Overflow         bool
	WeightSelection         GatexWeightSelection
	Trace                   *GatexRoutingTrace
}

// GatexRoutingEngine is installed at startup by internal/gatex to unify routing
// across OpenAI/CN, Anthropic, Gemini, and Antigravity gateway pipelines.
type GatexRoutingEngine interface {
	RankCandidates(ctx context.Context, in GatexRoutingInput) GatexRoutingOutput
	AllowSticky(modelCode string, policyID, accountID int64, inFallback, isVIP, sensitiveHard bool, requiredDataLevel int) (allow bool, clearBinding bool)
	ReleaseProbes(accountIDs []int64)
	ModelFallbackEnabled(policyID int64) bool
	ResolveFallbackModels(modelCode string, policyID int64) []string
	RecordOutcome(accountID int64, success bool, firstTokenMs *int, durationMs int, outputTokens int)
}

type gatexRoutingEngineBox struct{ e GatexRoutingEngine }

var gatexRoutingEngine atomic.Pointer[gatexRoutingEngineBox]

// SetGatexRoutingEngine installs the unified routing engine once at startup (nil uninstalls).
func SetGatexRoutingEngine(e GatexRoutingEngine) {
	if e == nil {
		gatexRoutingEngine.Store(nil)
		return
	}
	gatexRoutingEngine.Store(&gatexRoutingEngineBox{e: e})
}

func gatexRoutingEngineInstalled() bool { return gatexRoutingEngine.Load() != nil }

// LoadGatexRoutingEngine returns the installed unified routing engine, or nil when unset.
func LoadGatexRoutingEngine() GatexRoutingEngine {
	if b := gatexRoutingEngine.Load(); b != nil {
		return b.e
	}
	return nil
}

func loadGatexRoutingEngine() GatexRoutingEngine { return LoadGatexRoutingEngine() }

func recordGatexRoutingUsageSuccess(account *Account, usageLog *UsageLog) {
	eng := loadGatexRoutingEngine()
	if eng == nil || account == nil || usageLog == nil {
		return
	}
	durMs := 0
	if usageLog.DurationMs != nil {
		durMs = *usageLog.DurationMs
	}
	eng.RecordOutcome(account.ID, true, usageLog.FirstTokenMs, durMs, usageLog.OutputTokens)
}
