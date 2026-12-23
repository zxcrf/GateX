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
	// FallbackModels are the remaining legal candidates for the selected tier
	// followed by allowed cross-tier fallbacks, at most 6. Slice 2 consumes it
	// in the QoS failover path. It is always a non-nil slice.
	FallbackModels []string
	Scores         map[string]float64
}

// Errors returned by Decide.
var (
	ErrNoCandidate        = errors.New("autorouter: no candidate model")
	ErrInvalidRequest     = errors.New("autorouter: invalid auto request")
	ErrProfileUnavailable = errors.New("autorouter: profile unavailable")
)

// maxFallbackModels caps Decision.FallbackModels.
const maxFallbackModels = 6

// Deps are the router's collaborators.
type Deps struct {
	Store      SessionStore
	Classifier Classifier       // nil => heuristic only
	Allowlist  Allowlist        // nil => allow all
	Logger     *slog.Logger     // nil => discard
	Now        func() time.Time // nil => time.Now
	// Breaker is the classifier circuit breaker to use. A nil value gets a
	// fresh one; the module passes the previous instance so a configuration
	// hot reload keeps the classifier's failure history.
	Breaker *Breaker
	// ShadowRecorder receives real shadow-mode decisions. Nil disables
	// recording (the dry-run router leaves it nil).
	ShadowRecorder ShadowStore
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
	breaker    *Breaker
	recorder   ShadowStore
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
	var br *Breaker
	if deps.Breaker != nil {
		br = deps.Breaker
	} else {
		br = newBreaker(cfg.Breaker)
	}
	return &Router{
		cfg:        cfg,
		generation: cfg.Generation(),
		store:      deps.Store,
		classifier: deps.Classifier,
		allowlist:  deps.Allowlist,
		logger:     logger,
		now:        now,
		breaker:    br,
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
	if c.Escalation.CooldownTurns < 0 {
		c.Escalation.CooldownTurns = 0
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
// sticky / classifier-or-heuristic / tool-floor / tool-error escalation state
// machine with a bounded cooldown. Shadow mode runs the full decision and then
// serves the first available shadow fallback.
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
		if dec.FallbackModels == nil {
			dec.FallbackModels = []string{}
		}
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
	// The group restriction is checked before anything else: a group outside
	// the entry's list may not use it, not even as a canary.
	if !profile.AllowsGroup(in.GroupID) {
		dec.Path = "group_forbidden"
		dec.Reason = "group_not_allowed"
		return dec, ErrNoCandidate
	}
	switch profile.RoutingMode {
	case RoutingModeFixed:
		return r.decideFixed(ctx, profile, req, in, dec)
	case RoutingModeDynamic:
		return r.decideDynamic(ctx, in, profile, now, dec)
	default:
		return dec, ErrInvalidRequest
	}
}

// decideFixed routes a fixed-tier profile. It ignores min_tier/max_tier and
// only falls back across tiers when the global explicit_tier_fallback is on.
func (r *Router) decideFixed(ctx context.Context, profile Profile, req Request, in Input, dec Decision) (Decision, error) {
	tier := profile.FixedTier
	if _, ok := TierByRank(tier.Rank()); !ok {
		return dec, ErrInvalidRequest
	}
	shadow := r.shadowFor(profile, in.GroupID)
	model, chosenTier, fallback, ok := r.selectModel(ctx, tier, r.cfg.ExplicitTierFallback, profile, 0, 2)
	if ok {
		dec.SelectedModel = model
		dec.Tier = chosenTier
		dec.FallbackModels = r.fallbackModels(ctx, profile, chosenTier, r.cfg.ExplicitTierFallback, 0, 2, model)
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
	} else if !shadow {
		return dec, ErrNoCandidate
	}
	if shadow {
		if err := r.applyShadow(ctx, &dec, profile); err != nil {
			return dec, err
		}
	}
	return dec, nil
}

// decideDynamic routes a dynamic profile: sticky reuse, classifier/heuristic
// tier, tool floor, tool-error escalation with a bounded cooldown, final clamp
// and tier-pool selection.
func (r *Router) decideDynamic(ctx context.Context, in Input, profile Profile, now time.Time, dec Decision) (Decision, error) {
	shadow := r.shadowFor(profile, in.GroupID)
	key := SessionKey(in.APIKeyID, in.Signals, shadow, profile.ModelName, r.generation)
	escalationOn := r.cfg.ToolErrorUpgrade && profile.ToolErrorUpgrade
	// A profile that is neither sticky nor escalating keeps no session state:
	// no store read and no store write on the hot path.
	useStore := r.store != nil && (profile.Sticky || escalationOn)
	var st State
	hasState := false
	if useStore {
		st, hasState = r.store.Load(ctx, key)
		if hasState && st.Tier.Rank() < 0 {
			// Corrupt state: treat it as absent.
			hasState = false
			st = State{}
		}
	}
	save := func(s State) {
		if !useStore {
			return
		}
		s.UpdatedAt = now
		r.save(ctx, key, s)
	}
	minRank, maxRank := profileTierRange(profile)

	streak, minDwellUntil, escalatedAt, turnsLeft := 0, time.Time{}, time.Time{}, 0
	if hasState {
		streak = st.ToolErrorStreak
		minDwellUntil = st.MinDwellUntil
		escalatedAt = st.EscalatedAt
		turnsLeft = st.EscalatedTurnsLeft
	}
	if in.Signals.HasToolError {
		streak++
	} else {
		streak = 0
	}
	minDwellActive := now.Before(minDwellUntil)
	cooldownActive := turnsLeft > 0 || minDwellActive
	shouldEscalate := in.Signals.HasToolError && escalationOn && streak >= r.cfg.Escalation.Threshold && !minDwellActive

	var (
		tier     Tier
		degraded string
		scores   map[string]float64
		path     string
		reason   string
	)

	// Sticky reuse on tool turns until tool errors reach the escalation
	// threshold (or while escalation is disabled / MinDwell is active).
	if profile.Sticky && in.Signals.IsToolTurn && hasState && st.ModelCode != "" {
		if !shouldEscalate {
			st.ToolErrorStreak = streak
			if !in.Signals.HasToolError {
				st.EscalatedTurnsLeft = decrementTurns(st.EscalatedTurnsLeft)
			}
			stTier := clampTier(st.Tier, profile.MinTier, profile.MaxTier)
			if stTier == st.Tier && r.allowed(ctx, st.ModelCode) && r.inPool(profile, st.Tier, st.ModelCode) {
				save(st)
				dec.SelectedModel = st.ModelCode
				dec.Tier = st.Tier
				dec.FallbackModels = r.fallbackModels(ctx, profile, st.Tier, r.cfg.AllowTierFallback, minRank, maxRank, st.ModelCode)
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
			origTier := stTier
			model, selTier, fallback, ok := r.selectModel(ctx, origTier, r.cfg.AllowTierFallback, profile, minRank, maxRank)
			if !ok {
				if !shadow {
					return dec, ErrNoCandidate
				}
				dec.Tier = origTier
				dec.Path = "sticky"
				if err := r.applyShadow(ctx, &dec, profile); err != nil {
					return dec, err
				}
				return dec, nil
			}
			selTier = clampTier(selTier, profile.MinTier, profile.MaxTier)
			st.ModelCode = model
			st.Tier = selTier
			save(st)
			dec.SelectedModel = model
			dec.Tier = selTier
			dec.FallbackModels = r.fallbackModels(ctx, profile, selTier, r.cfg.AllowTierFallback, minRank, maxRank, model)
			dec.Path = "sticky"
			dec.Reason = "sticky_reselect"
			if fallback {
				dec.Reason = "sticky_reselect:" + tierFallbackReason(origTier, selTier)
			}
			if shadow {
				if err := r.applyShadow(ctx, &dec, profile); err != nil {
					return dec, err
				}
			}
			return dec, nil
		}

		// Threshold reached on a sticky tool turn: step up one tier directly
		// from the pinned tier without re-running the classifier or heuristic.
		tier = clampTier(st.Tier, profile.MinTier, profile.MaxTier)
		if next, ok := TierByRank(tier.Rank() + 1); ok {
			tier = next
		}
		if r.toolFloorApplies(in.Signals) {
			floor := r.cfg.ToolFloor
			if floor.Rank() < 0 {
				floor = TierBalanced
			}
			if tier.Rank() < floor.Rank() {
				tier = floor
			}
		}
		path = "escalated"
		reason = "escalated"
		streak = 0
		minDwellUntil = now.Add(r.cfg.Session.MinDwell)
		escalatedAt = now
		turnsLeft = r.cfg.Escalation.CooldownTurns
	} else {
		// Decide the tier from the classifier or the local heuristic.
		tier, degraded, scores, path, reason = r.decideTier(ctx, in.Signals, now, profile)
		if r.toolFloorApplies(in.Signals) {
			floor := r.cfg.ToolFloor
			if floor.Rank() < 0 {
				floor = TierBalanced
			}
			if tier.Rank() < floor.Rank() {
				tier = floor
			}
		}

		escalated := false
		if shouldEscalate {
			if next, ok := TierByRank(tier.Rank() + 1); ok {
				tier = next
			}
			path = "escalated"
			reason = "escalated"
			streak = 0
			escalated = true
			minDwellUntil = now.Add(r.cfg.Session.MinDwell)
			escalatedAt = now
			turnsLeft = r.cfg.Escalation.CooldownTurns
		}
		if !escalated && cooldownActive && hasState && st.Tier.Rank() > tier.Rank() {
			// Cooling down: the escalated tier is a floor, still bounded by the
			// profile's min_tier/max_tier below.
			tier = st.Tier
		}
		// Every no-error turn consumes one turn of the cooldown, so a session
		// cannot stay escalated forever.
		if !escalated && !in.Signals.HasToolError {
			turnsLeft = decrementTurns(turnsLeft)
		}
	}

	tier = clampTier(tier, profile.MinTier, profile.MaxTier)
	model, chosenTier, fallback, ok := r.selectModel(ctx, tier, r.cfg.AllowTierFallback, profile, minRank, maxRank)
	if ok {
		chosenTier = clampTier(chosenTier, profile.MinTier, profile.MaxTier)
		if fallback {
			reason = tierFallbackReason(tier, chosenTier)
		}
		dec.SelectedModel = model
		dec.Tier = chosenTier
		dec.FallbackModels = r.fallbackModels(ctx, profile, chosenTier, r.cfg.AllowTierFallback, minRank, maxRank, model)
	} else if !shadow {
		return dec, ErrNoCandidate
	} else {
		// Shadow mode serves the fallback even when the formal tier has no
		// candidate: the observation still reports the requested tier.
		dec.Tier = tier
	}
	dec.Path = path
	dec.Reason = reason
	dec.DegradedReason = degraded
	dec.Scores = scores

	if ok {
		save(State{
			ModelCode:          model,
			Tier:               chosenTier,
			ToolErrorStreak:    streak,
			EscalatedAt:        escalatedAt,
			MinDwellUntil:      minDwellUntil,
			EscalatedTurnsLeft: turnsLeft,
		})
	}

	if shadow {
		if err := r.applyShadow(ctx, &dec, profile); err != nil {
			return dec, err
		}
	}
	return dec, nil
}

// shadowFor reports whether the entry serves this request in shadow mode. A
// canary group skips shadow and takes the formal path.
func (r *Router) shadowFor(profile Profile, groupID int64) bool {
	if EffectiveProfileMode(r.cfg, profile) != ModeShadow {
		return false
	}
	return groupID <= 0 || !profile.IsCanaryGroup(groupID)
}

// decideTier picks the tier from the classifier or the local heuristic. Both
// paths share the bias thresholds (tierForScore).
func (r *Router) decideTier(ctx context.Context, sig Signals, now time.Time, profile Profile) (tier Tier, degraded string, scores map[string]float64, path string, reason string) {
	bias := effectiveBias(profile, r.cfg)
	if r.classifier != nil {
		sc, err := r.classify(ctx, sig.PromptText, now)
		if err != nil {
			h := ScoreHeuristic(sig, bias)
			d := "classifier_error"
			switch {
			case errors.Is(err, ErrClassifierUnavailable):
				d = "circuit_open"
			case isTimeout(err):
				d = "classifier_timeout"
			}
			return h.Tier, d, nil, "heuristic", h.Reason
		}
		return tierFromScores(sc, bias), "", sc.Values, "classifier", "classifier"
	}
	h := ScoreHeuristic(sig, bias)
	return h.Tier, "", nil, "heuristic", h.Reason
}

// toolFloorApplies reports whether the tool floor protects this request. A
// request that merely carries tool definitions while the user asks a short
// greeting keeps its own (cheap) tier.
func (r *Router) toolFloorApplies(sig Signals) bool {
	if sig.IsToolTurn {
		return true
	}
	if !sig.HasTools {
		return false
	}
	return sig.UserChars >= 80 || sig.HasDiff || sig.CodeBlocks > 0 || sig.HasStacktrace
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
// The resulting score uses the same [0,1] scale as the local heuristic, so
// both paths share the bias thresholds in tierForScore.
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

// tierForScore maps a weighted complexity score in [0,1] to a tier with the
// bias preset's thresholds. All presets use strict "<" boundaries.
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

// fallbackModels lists the remaining allowed candidates for tier and, when
// allowCrossTier is true, the allowed candidates of the neighbouring tiers
// within [minRank, maxRank] (cheaper first), at most maxFallbackModels.
// exclude holds models already chosen (the selected one and a shadow target).
func (r *Router) fallbackModels(ctx context.Context, profile Profile, tier Tier, allowCrossTier bool, minRank, maxRank int, exclude ...string) []string {
	out := make([]string, 0, maxFallbackModels)
	skip := make(map[string]struct{}, len(exclude))
	for _, code := range exclude {
		if code != "" {
			skip[code] = struct{}{}
		}
	}
	add := func(pool []string, penalized bool) {
		for _, code := range pool {
			if len(out) >= maxFallbackModels {
				return
			}
			if _, ok := skip[code]; ok {
				continue
			}
			if !r.allowed(ctx, code) {
				continue
			}
			if r.penalized(ctx, code) != penalized {
				continue
			}
			skip[code] = struct{}{}
			out = append(out, code)
		}
	}
	// Healthy candidates first; the soft-skipped ones are still offered as a
	// last resort.
	add(r.poolFor(profile, tier), false)
	add(r.poolFor(profile, tier), true)
	if !allowCrossTier {
		return out
	}
	rank := tier.Rank()
	for d := 1; d <= 2 && len(out) < maxFallbackModels; d++ {
		for _, candidate := range []int{rank - d, rank + d} {
			if candidate < minRank || candidate > maxRank {
				continue
			}
			if t, ok := TierByRank(candidate); ok {
				add(r.poolFor(profile, t), false)
				add(r.poolFor(profile, t), true)
			}
		}
	}
	return out
}

func (r *Router) firstAllowed(ctx context.Context, profile Profile, tier Tier) (string, bool) {
	pool := r.poolFor(profile, tier)
	if code, ok := r.firstIn(ctx, pool, false); ok {
		return code, true
	}
	// Nothing healthy left: an unhealthy candidate is still legal, so a tier
	// whose whole pool is red fails open instead of answering 404.
	return r.firstIn(ctx, pool, true)
}

// firstIn returns the first allowed code of pool whose soft-skip state equals
// penalized.
func (r *Router) firstIn(ctx context.Context, pool []string, penalized bool) (string, bool) {
	for _, code := range pool {
		if !r.allowed(ctx, code) {
			continue
		}
		if r.penalized(ctx, code) != penalized {
			continue
		}
		return code, true
	}
	return "", false
}

// penalized reports whether the caller's evaluator only offers code as a last
// resort (an unhealthy upstream). A plain allowlist is never penalized.
func (r *Router) penalized(ctx context.Context, code string) bool {
	p, ok := r.allowlist.(Preferencer)
	if !ok {
		return false
	}
	return p.Penalized(ctx, code)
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

// applyShadow replaces the selected model and its failover list strictly with
// legal shadow targets so formal candidates never leak into runtime failover.
// The underlying path is kept in Reason and the pre-shadow reason in
// ShadowReason.
func (r *Router) applyShadow(ctx context.Context, dec *Decision, profile Profile) error {
	cands := r.shadowCandidates(ctx, profile)
	if len(cands) == 0 {
		return ErrNoCandidate
	}
	dec.Shadow = true
	dec.ShadowCandidate = dec.SelectedModel
	dec.SelectedModel = cands[0]
	dec.ShadowReason = dec.Reason
	dec.Reason = dec.Path
	dec.Path = "shadow"
	if len(cands) > 1 {
		dec.FallbackModels = cands[1:]
	} else {
		dec.FallbackModels = []string{}
	}
	return nil
}

// ShadowTarget resolves the model shadow mode would serve for the named entry
// and group, honouring the canary list. ok=false means the entry is not in
// shadow mode for this group (or has no available target).
func (r *Router) ShadowTarget(ctx context.Context, profileName string, groupID int64) (string, bool) {
	profile, ok := r.cfg.Profile(profileName)
	if !ok || !profile.Enabled || !r.shadowFor(profile, groupID) {
		return "", false
	}
	return r.resolveShadowModel(ctx, profile)
}

// resolveShadowModel returns the first legal shadow target.
func (r *Router) resolveShadowModel(ctx context.Context, profile Profile) (string, bool) {
	cands := r.shadowCandidates(ctx, profile)
	if len(cands) == 0 {
		return "", false
	}
	return cands[0], true
}

// shadowCandidates returns the ordered, deduplicated legal shadow targets
// (primary plus up to maxFallbackModels failovers): healthy configured
// fallbacks, soft-skipped configured fallbacks, healthy baseline pools
// (quality down to eco), then soft-skipped baseline pools. The formal
// candidate is not excluded: an explicit fallback that equals the candidate is
// still the configured target, and a restricted caller with only one allowed
// model must still be served instead of getting a 404.
func (r *Router) shadowCandidates(ctx context.Context, profile Profile) []string {
	const maxShadowCandidates = 1 + maxFallbackModels
	out := make([]string, 0, maxShadowCandidates)
	seen := make(map[string]struct{}, maxShadowCandidates)
	add := func(pool []string, penalized bool) {
		for _, code := range pool {
			if len(out) >= maxShadowCandidates {
				return
			}
			if _, ok := seen[code]; ok {
				continue
			}
			if !r.allowed(ctx, code) {
				continue
			}
			if r.penalized(ctx, code) != penalized {
				continue
			}
			seen[code] = struct{}{}
			out = append(out, code)
		}
	}
	fallbacks := EffectiveShadowFallbacks(r.cfg, profile)
	add(fallbacks, false)
	add(fallbacks, true)
	for _, tier := range []Tier{TierQuality, TierBalanced, TierEco} {
		add(r.poolFor(profile, tier), false)
	}
	for _, tier := range []Tier{TierQuality, TierBalanced, TierEco} {
		add(r.poolFor(profile, tier), true)
	}
	return out
}

// decrementTurns lowers a cooldown counter by one, never below zero.
func decrementTurns(n int) int {
	if n > 0 {
		return n - 1
	}
	return 0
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
		slog.Int("fallback_models", len(dec.FallbackModels)),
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
