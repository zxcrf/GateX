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
	// Profile is the routing policy that served the request: "auto" or
	// "auto:<slug>". Empty for a passthrough.
	Profile        string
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
	// ShadowReason is the pre-shadow decision reason (e.g. "heuristic:medium"),
	// kept for the shadow observation recorder.
	ShadowReason string
	Scores          map[string]float64
}

// Errors returned by Decide.
var (
	ErrNoCandidate        = errors.New("autorouter: no candidate model")
	ErrInvalidRequest     = errors.New("autorouter: invalid auto request")
	ErrProfileUnavailable = errors.New("autorouter: profile unavailable")
)

// Deps are the router's collaborators.
type Deps struct {
	Store      SessionStore
	Classifier Classifier       // nil => heuristic only
	Allowlist  Allowlist        // nil => allow all
	Logger     *slog.Logger     // nil => discard
	Now        func() time.Time // nil => time.Now
	// ShadowRecorder receives real shadow-mode decisions. Nil disables
	// recording (the dry-run and sandbox routers leave it nil).
	ShadowRecorder *ShadowRecorder
}

// Router is the auto model router.
type Router struct {
	cfg        Config
	generation string
	store      SessionStore
	classifier Classifier
	allowlist  Allowlist
	logger     *slog.Logger
	now        func() time.Time
	breaker    *breaker
	recorder   *ShadowRecorder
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
		generation: cfg.Generation(),
		store:      deps.Store,
		classifier: deps.Classifier,
		allowlist:  deps.Allowlist,
		logger:     logger,
		now:        now,
		breaker:    newBreaker(cfg.Breaker),
		recorder:   deps.ShadowRecorder,
	}
}

// Config returns the router's effective configuration.
func (r *Router) Config() Config { return r.cfg }

// Generation returns the effective config generation embedded in session keys.
func (r *Router) Generation() string { return r.generation }

// HasEnabledProfile reports whether model names an existing, enabled profile.
func (r *Router) HasEnabledProfile(model string) bool {
	return r != nil && r.cfg.HasEnabledProfile(model)
}

func normalizeConfig(c Config) Config {
	d := DefaultConfig()
	if m, ok := ParseMode(string(c.Mode)); ok {
		c.Mode = m
	} else {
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
	} else {
		c.TierPools = cloneTierPools(c.TierPools)
	}
	if c.Bias == "" {
		c.Bias = d.Bias
	}
	if c.ToolFloor == "" {
		c.ToolFloor = d.ToolFloor
	}
	if len(c.Profiles) == 0 {
		c.Profiles = DefaultProfiles()
	} else {
		c.Profiles = cloneProfiles(c.Profiles)
	}
	return canonicalizeConfig(c)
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
		if r.recorder != nil && err == nil && dec.Shadow {
			r.recorder.Record(ShadowSample{
				Timestamp:      r.now().UTC(),
				RequestID:      in.ClientRequestID,
				Profile:        dec.Profile,
				RequestedModel: in.RequestedModel,
				Tier:           string(dec.Tier),
				SuggestedModel: dec.ShadowCandidate,
				ActualModel:    dec.SelectedModel,
				Reason:         dec.ShadowReason,
				DegradedReason: dec.DegradedReason,
				LatencyMS:      dec.LatencyMS,
			})
		}
	}()

	req := ParseRequest(in.RequestedModel)
	if r.cfg.ForceOff || r.cfg.Mode == ModeOff || req.Kind == KindPassthrough {
		dec.SelectedModel = in.RequestedModel
		dec.Path = "passthrough"
		if r.cfg.ForceOff || r.cfg.Mode == ModeOff {
			dec.Reason = "mode_off"
		} else {
			dec.Reason = "passthrough"
		}
		return dec, nil
	}

	profile, ok := r.cfg.Profile(req.Model)
	if !ok || !profile.Enabled {
		dec.Path = "profile_unavailable"
		dec.Reason = "profile_unavailable"
		return dec, ErrProfileUnavailable
	}
	dec.Profile = profile.ModelName
	switch profile.RoutingMode {
	case RoutingModeFixed:
		return r.decideFixed(ctx, profile, req, dec)
	case RoutingModeDynamic:
		return r.decideDynamic(ctx, in, profile, now, dec)
	default:
		return dec, ErrInvalidRequest
	}
}

// decideFixed routes a fixed-tier profile. It ignores min_tier/max_tier and
// only falls back across tiers when the global explicit_tier_fallback is on.
func (r *Router) decideFixed(ctx context.Context, profile Profile, req Request, dec Decision) (Decision, error) {
	tier := profile.FixedTier
	if _, ok := TierByRank(tier.Rank()); !ok {
		return dec, ErrInvalidRequest
	}
	model, chosenTier, fallback, ok := r.selectModel(ctx, tier, r.cfg.ExplicitTierFallback, profile, 0, 2)
	if !ok {
		return dec, ErrNoCandidate
	}
	dec.SelectedModel = model
	dec.Tier = chosenTier
	if req.Kind == KindExplicitTier {
		dec.Path = "explicit_tier"
		dec.Reason = "explicit_tier"
	} else {
		dec.Path = "fixed_profile"
		dec.Reason = "fixed_profile"
	}
	if fallback {
		dec.Reason = tierFallbackReason(tier, chosenTier)
	}
	if EffectiveProfileMode(r.cfg, profile) == ModeShadow {
		if err := r.applyShadow(ctx, &dec, profile); err != nil {
			return dec, err
		}
	}
	return dec, nil
}

// decideDynamic routes a dynamic profile: sticky reuse, classifier/heuristic
// tier, tool floor, monotonic upgrade, tool-error escalation, final clamp and
// tier-pool selection.
func (r *Router) decideDynamic(ctx context.Context, in Input, profile Profile, now time.Time, dec Decision) (Decision, error) {
	shadow := EffectiveProfileMode(r.cfg, profile) == ModeShadow
	key := SessionKey(in.APIKeyID, in.Signals, shadow, profile.ModelName, r.generation)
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
	minRank, maxRank := profileTierRange(profile)

	// Sticky reuse on a tool turn without a tool error.
	if profile.Sticky && in.Signals.IsToolTurn && !in.Signals.HasToolError && hasState && st.ModelCode != "" {
		stTier := clampTier(st.Tier, profile.MinTier, profile.MaxTier)
		if stTier == st.Tier && r.allowed(ctx, st.ModelCode) && r.inPool(profile, st.Tier, st.ModelCode) {
			st.ToolErrorStreak = 0
			st.UpdatedAt = now
			r.save(ctx, key, st)
			dec.SelectedModel = st.ModelCode
			dec.Tier = st.Tier
			dec.Path = "sticky"
			dec.Reason = "sticky"
			if shadow {
				if err := r.applyShadow(ctx, &dec, profile); err != nil {
					return dec, err
				}
			}
			return dec, nil
		}
		// Revalidation failed: reselect at the same tier (clamped) and overwrite state.
		origTier := clampTier(st.Tier, profile.MinTier, profile.MaxTier)
		model, tier, fallback, ok := r.selectModel(ctx, origTier, r.cfg.AllowTierFallback, profile, minRank, maxRank)
		if !ok {
			return dec, ErrNoCandidate
		}
		tier = clampTier(tier, profile.MinTier, profile.MaxTier)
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
			if err := r.applyShadow(ctx, &dec, profile); err != nil {
				return dec, err
			}
		}
		return dec, nil
	}

	// Decide the tier.
	tier, degraded, scores, path, reason := r.decideTier(ctx, in.Signals, now, profile)
	if in.Signals.HasTools || in.Signals.IsToolTurn {
		floor := r.cfg.ToolFloor
		if floor.Rank() < 0 {
			floor = TierBalanced
		}
		if tier.Rank() < floor.Rank() {
			tier = floor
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
		if r.cfg.ToolErrorUpgrade && profile.ToolErrorUpgrade && streak >= r.cfg.Escalation.Threshold && !now.Before(minDwellUntil) {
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

	tier = clampTier(tier, profile.MinTier, profile.MaxTier)
	model, chosenTier, fallback, ok := r.selectModel(ctx, tier, r.cfg.AllowTierFallback, profile, minRank, maxRank)
	if !ok {
		return dec, ErrNoCandidate
	}
	chosenTier = clampTier(chosenTier, profile.MinTier, profile.MaxTier)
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
		if err := r.applyShadow(ctx, &dec, profile); err != nil {
			return dec, err
		}
	}
	return dec, nil
}

// decideTier picks the tier from the classifier or the local heuristic.
func (r *Router) decideTier(ctx context.Context, sig Signals, now time.Time, profile Profile) (tier Tier, degraded string, scores map[string]float64, path string, reason string) {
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
		return tierFromScores(sc, effectiveBias(profile, r.cfg)), "", sc.Values, "classifier", "classifier"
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

// tierFromScores maps the 17 classifier labels to a tier using the profile's
// bias preset.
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
// The balanced preset keeps the Phase 1 thresholds: < 0.35 eco, < 0.65
// balanced, >= 0.65 quality.
func tierFromScores(s Scores, bias BiasPreset) Tier {
	v := s.Values
	score := 0.30*v["complexity"] +
		0.25*v["reasoning"] +
		0.15*v["constraints"] +
		0.10*v["domain_knowledge"] +
		0.10*v["contextual_knowledge"] +
		0.10*v["task_code_generation"]
	return tierForScore(score, bias)
}

// tierForScore maps a weighted complexity score to a tier with the bias
// preset's thresholds. All presets use strict "<" boundaries.
func tierForScore(score float64, bias BiasPreset) Tier {
	switch bias {
	case BiasCost:
		if score < 0.45 {
			return TierEco
		}
		if score < 0.80 {
			return TierBalanced
		}
		return TierQuality
	case BiasQuality:
		if score < 0.25 {
			return TierEco
		}
		if score < 0.55 {
			return TierBalanced
		}
		return TierQuality
	default:
		if score < 0.35 {
			return TierEco
		}
		if score < 0.65 {
			return TierBalanced
		}
		return TierQuality
	}
}

// selectModel returns the first allowed model in tier's pool. When the pool
// has no allowed model and allowFallback is true, it walks neighbouring tiers
// by distance within [minRank, maxRank], preferring the cheaper tier on a tie.
func (r *Router) selectModel(ctx context.Context, tier Tier, allowFallback bool, profile Profile, minRank, maxRank int) (model string, chosen Tier, fallback bool, ok bool) {
	if m, found := r.firstAllowed(ctx, profile, tier); found {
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
		if lower := rank - d; lower >= minRank {
			if t, ok := TierByRank(lower); ok {
				if m, found := r.firstAllowed(ctx, profile, t); found {
					return m, t, true, true
				}
			}
		}
		if higher := rank + d; higher <= maxRank {
			if t, ok := TierByRank(higher); ok {
				if m, found := r.firstAllowed(ctx, profile, t); found {
					return m, t, true, true
				}
			}
		}
	}
	return "", "", false, false
}

func (r *Router) firstAllowed(ctx context.Context, profile Profile, tier Tier) (string, bool) {
	for _, code := range r.poolFor(profile, tier) {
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

func (r *Router) inPool(profile Profile, tier Tier, code string) bool {
	for _, c := range r.poolFor(profile, tier) {
		if c == code {
			return true
		}
	}
	return false
}

// poolFor returns the profile's effective pool for tier: a non-empty
// tier_overrides entry replaces the global pool; nil and empty entries reuse
// the global pool.
func (r *Router) poolFor(profile Profile, tier Tier) []string {
	if p, ok := profile.TierOverrides[tier]; ok && len(p) > 0 {
		return p
	}
	return r.cfg.TierPools[tier]
}

func (r *Router) save(ctx context.Context, key string, st State) {
	if r.store == nil {
		return
	}
	r.store.Save(ctx, key, st, r.cfg.Session.TTL)
}

// applyShadow replaces the selected model with the profile's effective shadow
// fallback. The underlying path is kept in Reason.
func (r *Router) applyShadow(ctx context.Context, dec *Decision, profile Profile) error {
	fb := EffectiveShadowFallback(r.cfg, profile)
	if fb == "" {
		return ErrNoCandidate
	}
	if !r.allowed(ctx, fb) {
		return ErrNoCandidate
	}
	dec.Shadow = true
	dec.ShadowCandidate = dec.SelectedModel
	dec.SelectedModel = fb
	dec.ShadowReason = dec.Reason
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
		slog.String("auto_profile", dec.Profile),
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
