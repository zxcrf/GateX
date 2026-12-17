package autorouter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Allowlist reports whether the caller may call this model code on this
// endpoint.
type Allowlist interface {
	Allows(ctx context.Context, code string) bool
}

// Input is one gateway request handed to the router.
type Input struct {
	RequestedModel  string
	ClientRequestID string
	APIKeyID        int64
	GroupID         int64
	PublicGroup     bool
	Signals         Signals
	Now             time.Time
	// Allowlist optionally overrides the router-level allowlist for this
	// request. Slice 3 uses it to pass the per-request group projection.
	Allowlist Allowlist
}

// Decision is the router's answer.
type Decision struct {
	RequestedModel string
	SelectedModel  string
	Tier           Tier
	Path           string // "explicit_tier" | "classifier" | "heuristic" | "sticky" | "escalated" | "shadow"
	Reason         string
	DegradedReason string
	LatencyMS      float64
	Shadow         bool
	// ShadowCandidate is the model the router would have selected before
	// shadow mode replaced it with ShadowFallbackModel.
	ShadowCandidate string
	Scores          map[string]float64
}

// Errors returned by Decide.
var (
	ErrNoCandidate    = errors.New("autorouter: no candidate model")
	ErrInvalidRequest = errors.New("autorouter: invalid auto request")
)

// Deps are the router's collaborators.
type Deps struct {
	Store      SessionStore
	Classifier Classifier       // nil => heuristic only
	Allowlist  Allowlist        // nil => allow all
	Logger     *slog.Logger     // nil => discard
	Now        func() time.Time // nil => time.Now
}

// Router is the auto model router.
type Router struct {
	cfg        Config
	store      SessionStore
	classifier Classifier
	allowlist  Allowlist
	logger     *slog.Logger
	now        func() time.Time
	breaker    *breaker
}

// New builds a Router. Zero-valued durations/counts are replaced by their
// defaults; booleans are kept as given (use DefaultConfig for the defaults).
func New(cfg Config, deps Deps) *Router {
	cfg = normalizeConfig(cfg)
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Router{
		cfg:        cfg,
		store:      deps.Store,
		classifier: deps.Classifier,
		allowlist:  deps.Allowlist,
		logger:     logger,
		now:        now,
		breaker:    newBreaker(cfg.Breaker),
	}
}

// Config returns the router's effective configuration.
func (r *Router) Config() Config { return r.cfg }

func normalizeConfig(c Config) Config {
	d := DefaultConfig()
	if _, ok := ParseMode(string(c.Mode)); !ok {
		c.Mode = ModeOff
	}
	if c.DecisionPath == "" {
		c.DecisionPath = d.DecisionPath
	}
	if c.DecisionTimeout <= 0 {
		c.DecisionTimeout = d.DecisionTimeout
	}
	if c.Session.TTL <= 0 {
		c.Session.TTL = d.Session.TTL
	}
	if c.Session.MinDwell < 0 {
		c.Session.MinDwell = 0
	}
	if c.Session.RedisTimeout <= 0 {
		c.Session.RedisTimeout = d.Session.RedisTimeout
	}
	if c.Session.MemoryEntries < 1 {
		c.Session.MemoryEntries = d.Session.MemoryEntries
	}
	if c.Session.KeyPrefix == "" {
		c.Session.KeyPrefix = d.Session.KeyPrefix
	}
	if c.Escalation.Threshold < 1 {
		c.Escalation.Threshold = d.Escalation.Threshold
	}
	if c.Breaker.Failures < 1 {
		c.Breaker.Failures = d.Breaker.Failures
	}
	if c.Breaker.OpenFor <= 0 {
		c.Breaker.OpenFor = d.Breaker.OpenFor
	}
	if c.Breaker.HalfOpenMax < 1 {
		c.Breaker.HalfOpenMax = d.Breaker.HalfOpenMax
	}
	if c.TierPools == nil {
		c.TierPools = map[Tier][]string{}
	}
	return c
}

// Decide routes one request.
//
// ModeOff and non-auto requests are passthrough: the requested model is
// returned unchanged, with no store or classifier calls. Explicit tiers skip
// the classifier and the dynamic session state. Dynamic "auto" runs the
// sticky / classifier-or-heuristic / tool-floor / escalation / monotonic
// upgrade state machine. Shadow mode runs the full decision and then serves
// cfg.ShadowFallbackModel.
func (r *Router) Decide(ctx context.Context, in Input) (dec Decision, err error) {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if in.Allowlist != nil {
		clone := *r
		clone.allowlist = in.Allowlist
		r = &clone
	}
	now := in.Now
	if now.IsZero() {
		now = r.now()
	}
	dec.RequestedModel = in.RequestedModel
	defer func() {
		dec.LatencyMS = float64(time.Since(start).Microseconds()) / 1000.0
		r.logDecision(in, dec)
	}()

	req := ParseRequest(in.RequestedModel)
	if r.cfg.Mode == ModeOff || req.Kind == KindPassthrough {
		dec.SelectedModel = in.RequestedModel
		dec.Path = "passthrough"
		if r.cfg.Mode == ModeOff {
			dec.Reason = "mode_off"
		} else {
			dec.Reason = "passthrough"
		}
		return dec, nil
	}

	if req.Kind == KindExplicitTier {
		if _, ok := TierByRank(req.Tier.Rank()); !ok {
			return dec, ErrInvalidRequest
		}
		model, tier, fallback, ok := r.selectModel(ctx, req.Tier, r.cfg.ExplicitTierFallback)
		if !ok {
			return dec, ErrNoCandidate
		}
		dec.SelectedModel = model
		dec.Tier = tier
		dec.Path = "explicit_tier"
		dec.Reason = "explicit_tier"
		if fallback {
			dec.Reason = tierFallbackReason(req.Tier, tier)
		}
		if r.cfg.Mode == ModeShadow {
			if err := r.applyShadow(ctx, &dec); err != nil {
				return dec, err
			}
		}
		return dec, nil
	}

	// Dynamic "auto".
	shadow := r.cfg.Mode == ModeShadow
	key := SessionKey(in.APIKeyID, in.Signals, shadow)
	var st State
	hasState := false
	if r.store != nil {
		st, hasState = r.store.Load(ctx, key)
		if hasState && st.Tier.Rank() < 0 {
			// Corrupt state: treat it as absent.
			hasState = false
			st = State{}
		}
	}

	// Sticky reuse on a tool turn without a tool error.
	if in.Signals.IsToolTurn && !in.Signals.HasToolError && hasState && st.ModelCode != "" {
		if r.allowed(ctx, st.ModelCode) && r.inPool(st.Tier, st.ModelCode) {
			st.ToolErrorStreak = 0
			st.UpdatedAt = now
			r.save(ctx, key, st)
			dec.SelectedModel = st.ModelCode
			dec.Tier = st.Tier
			dec.Path = "sticky"
			dec.Reason = "sticky"
			if shadow {
				if err := r.applyShadow(ctx, &dec); err != nil {
					return dec, err
				}
			}
			return dec, nil
		}
		// Revalidation failed: reselect at the same tier and overwrite state.
		origTier := st.Tier
		model, tier, fallback, ok := r.selectModel(ctx, origTier, r.cfg.AllowTierFallback)
		if !ok {
			return dec, ErrNoCandidate
		}
		st.ModelCode = model
		st.Tier = tier
		st.ToolErrorStreak = 0
		st.UpdatedAt = now
		r.save(ctx, key, st)
		dec.SelectedModel = model
		dec.Tier = tier
		dec.Path = "sticky"
		dec.Reason = "sticky_reselect"
		if fallback {
			dec.Reason = "sticky_reselect:" + tierFallbackReason(origTier, tier)
		}
		if shadow {
			if err := r.applyShadow(ctx, &dec); err != nil {
				return dec, err
			}
		}
		return dec, nil
	}

	// Decide the tier.
	tier, degraded, scores, path, reason := r.decideTier(ctx, in.Signals, now)
	if in.Signals.HasTools || in.Signals.IsToolTurn {
		if tier.Rank() < TierBalanced.Rank() {
			tier = TierBalanced
		}
	}
	if hasState && st.Tier.Rank() > tier.Rank() {
		// Monotonic upgrade: never downgrade a session within TTL.
		tier = st.Tier
	}

	streak := 0
	minDwellUntil := time.Time{}
	escalatedAt := time.Time{}
	if hasState {
		streak = st.ToolErrorStreak
		minDwellUntil = st.MinDwellUntil
		escalatedAt = st.EscalatedAt
	}
	if in.Signals.HasToolError {
		streak++
		if streak >= r.cfg.Escalation.Threshold && !now.Before(minDwellUntil) {
			if next, ok := TierByRank(tier.Rank() + 1); ok {
				tier = next
			}
			path = "escalated"
			reason = "escalated"
			streak = 0
			minDwellUntil = now.Add(r.cfg.Session.MinDwell)
			escalatedAt = now
		}
	} else {
		streak = 0
	}

	model, chosenTier, fallback, ok := r.selectModel(ctx, tier, r.cfg.AllowTierFallback)
	if !ok {
		return dec, ErrNoCandidate
	}
	if fallback {
		reason = tierFallbackReason(tier, chosenTier)
	}
	dec.SelectedModel = model
	dec.Tier = chosenTier
	dec.Path = path
	dec.Reason = reason
	dec.DegradedReason = degraded
	dec.Scores = scores

	r.save(ctx, key, State{
		ModelCode:       model,
		Tier:            chosenTier,
		ToolErrorStreak: streak,
		EscalatedAt:     escalatedAt,
		MinDwellUntil:   minDwellUntil,
		UpdatedAt:       now,
	})

	if shadow {
		if err := r.applyShadow(ctx, &dec); err != nil {
			return dec, err
		}
	}
	return dec, nil
}

// decideTier picks the tier from the classifier or the local heuristic.
func (r *Router) decideTier(ctx context.Context, sig Signals, now time.Time) (tier Tier, degraded string, scores map[string]float64, path string, reason string) {
	if r.classifier != nil {
		sc, err := r.classify(ctx, sig.PromptText, now)
		if err != nil {
			h := ScoreHeuristic(sig)
			d := "classifier_error"
			switch {
			case errors.Is(err, ErrClassifierUnavailable):
				d = "circuit_open"
			case isTimeout(err):
				d = "classifier_timeout"
			}
			return h.Tier, d, nil, "heuristic", h.Reason
		}
		return tierFromScores(sc), "", sc.Values, "classifier", "classifier"
	}
	h := ScoreHeuristic(sig)
	return h.Tier, "", nil, "heuristic", h.Reason
}

// classify runs one classifier call through the circuit breaker.
func (r *Router) classify(ctx context.Context, text string, now time.Time) (Scores, error) {
	if !r.breaker.allow(now) {
		return Scores{}, ErrClassifierUnavailable
	}
	cctx, cancel := context.WithTimeout(ctx, r.cfg.DecisionTimeout)
	defer cancel()
	sc, err := r.classifier.Classify(cctx, text)
	if err != nil {
		r.breaker.failure(now)
		return Scores{}, err
	}
	r.breaker.success(now)
	return sc, nil
}

// tierFromScores maps the 17 classifier labels to a tier.
//
// Weighted complexity score in [0,1]:
//
//	complexity            0.30
//	reasoning             0.25
//	constraints           0.15
//	domain_knowledge      0.10
//	contextual_knowledge  0.10
//	task_code_generation  0.10
//
// Thresholds: >= 0.65 quality, >= 0.35 balanced, else eco.
func tierFromScores(s Scores) Tier {
	v := s.Values
	score := 0.30*v["complexity"] +
		0.25*v["reasoning"] +
		0.15*v["constraints"] +
		0.10*v["domain_knowledge"] +
		0.10*v["contextual_knowledge"] +
		0.10*v["task_code_generation"]
	switch {
	case score >= 0.65:
		return TierQuality
	case score >= 0.35:
		return TierBalanced
	default:
		return TierEco
	}
}

// selectModel returns the first allowed model in tier's pool. When the pool
// has no allowed model and allowFallback is true, it walks neighbouring tiers
// by distance, preferring the cheaper tier on a tie.
func (r *Router) selectModel(ctx context.Context, tier Tier, allowFallback bool) (model string, chosen Tier, fallback bool, ok bool) {
	if m, found := r.firstAllowed(ctx, tier); found {
		return m, tier, false, true
	}
	if !allowFallback {
		return "", "", false, false
	}
	rank := tier.Rank()
	if rank < 0 {
		return "", "", false, false
	}
	for d := 1; d <= 2; d++ {
		if lower, ok := TierByRank(rank - d); ok {
			if m, found := r.firstAllowed(ctx, lower); found {
				return m, lower, true, true
			}
		}
		if higher, ok := TierByRank(rank + d); ok {
			if m, found := r.firstAllowed(ctx, higher); found {
				return m, higher, true, true
			}
		}
	}
	return "", "", false, false
}

func (r *Router) firstAllowed(ctx context.Context, tier Tier) (string, bool) {
	for _, code := range r.cfg.TierPools[tier] {
		if r.allowed(ctx, code) {
			return code, true
		}
	}
	return "", false
}

func (r *Router) allowed(ctx context.Context, code string) bool {
	if code == "" {
		return false
	}
	if r.allowlist == nil {
		return true
	}
	return r.allowlist.Allows(ctx, code)
}

func (r *Router) inPool(tier Tier, code string) bool {
	for _, c := range r.cfg.TierPools[tier] {
		if c == code {
			return true
		}
	}
	return false
}

func (r *Router) save(ctx context.Context, key string, st State) {
	if r.store == nil {
		return
	}
	r.store.Save(ctx, key, st, r.cfg.Session.TTL)
}

// applyShadow replaces the selected model with the shadow fallback. The
// underlying path is kept in Reason.
func (r *Router) applyShadow(ctx context.Context, dec *Decision) error {
	fb := strings.TrimSpace(r.cfg.ShadowFallbackModel)
	if fb == "" {
		return ErrNoCandidate
	}
	if !r.allowed(ctx, fb) {
		return ErrNoCandidate
	}
	dec.Shadow = true
	dec.ShadowCandidate = dec.SelectedModel
	dec.SelectedModel = fb
	dec.Reason = dec.Path
	dec.Path = "shadow"
	return nil
}

func tierFallbackReason(from, to Tier) string {
	return fmt.Sprintf("tier_fallback:%s->%s", from, to)
}

// logDecision writes one log line per Decide: Info normally, Debug on
// passthrough. Prompt text and scores are never logged.
func (r *Router) logDecision(in Input, dec Decision) {
	attrs := []any{
		slog.String("client_request_id", in.ClientRequestID),
		slog.String("auto_requested", in.RequestedModel),
		slog.String("auto_selected", dec.SelectedModel),
		slog.String("tier", string(dec.Tier)),
		slog.String("decision_path", dec.Path),
		slog.Float64("latency_ms", dec.LatencyMS),
		slog.String("degraded_reason", dec.DegradedReason),
		slog.Bool("shadow", dec.Shadow),
		slog.String("shadow_selected", dec.ShadowCandidate),
	}
	if dec.Path == "passthrough" {
		r.logger.Debug("autorouter.decide", attrs...)
		return
	}
	r.logger.Info("autorouter.decide", attrs...)
}

// ResponseHeaders returns the X-GateX-Auto-* response headers for d. It
// returns an empty map when cfg.ResponseHeaders is false.
func (d Decision) ResponseHeaders(cfg Config) map[string]string {
	if !cfg.ResponseHeaders {
		return map[string]string{}
	}
	return map[string]string{
		"X-GateX-Auto-Requested": sanitizeHeaderValue(d.RequestedModel),
		"X-GateX-Auto-Selected":  sanitizeHeaderValue(d.SelectedModel),
		"X-GateX-Auto-Tier":      sanitizeHeaderValue(string(d.Tier)),
		"X-GateX-Auto-Reason":    sanitizeHeaderValue(d.Reason),
	}
}

func sanitizeHeaderValue(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
