package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Options tune the snapshot refresh. The zero value selects the defaults.
type Options struct {
	// PollInterval: how often an instance checks the shared change counter in
	// Redis and reloads when another instance changed a policy (default 2s).
	PollInterval time.Duration
	// RefreshInterval: unconditional reload period, the fallback when Redis
	// misses a change (default 60s).
	RefreshInterval time.Duration
	// AdmitTimeout bounds the hot path's Redis call; a slower Redis lets the
	// request through like a failed one (default 200ms).
	AdmitTimeout time.Duration
	// Now is the clock of the windows (default time.Now).
	Now func() time.Time
	// Location is the zone a new policy's periods are stored with when the
	// administrator names none (default: the server's configured zone,
	// pkg/timezone). Enforcement reads each policy's stored zone, so replicas
	// with different TZ settings still agree; this is only the fallback for a
	// row stored without one (a hand edit: every API write stores a zone).
	Location *time.Location
	Logger   *slog.Logger
}

func (o *Options) defaults() {
	if o.AdmitTimeout <= 0 {
		o.AdmitTimeout = 200 * time.Millisecond
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.RefreshInterval <= 0 {
		o.RefreshInterval = 60 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// versionKey is bumped on every change so the other instances reload.
const versionKey = "gatex:rl:version"

// warnEvery bounds the fail-open warnings of the hot path.
const warnEvery = 30 * time.Second

// Service manages the policies and enforces them. It implements
// service.GatexRateLimiter.
type Service struct {
	st  *pgStore
	ctr *counter
	rdb *redis.Client
	// ownHot is the counters' client when New had to build one (closed by Stop).
	ownHot *redis.Client
	opt    Options
	log    *slog.Logger
	snap   atomic.Pointer[snapshot]

	reloadMu    sync.Mutex
	seenVersion string
	// badLogged: policies whose unusable stored rules were already logged, by
	// id, with the updated_at logged (an edit logs again). Under reloadMu.
	badLogged map[int64]time.Time

	warnAt   atomic.Int64
	warnSkip atomic.Int64

	cancel context.CancelFunc
	done   chan struct{}
}

// New builds the service with an empty snapshot; Start loads it.
//
// The counters use their own client built from rdb's options with context
// deadlines honoured: upstream's shared client leaves ContextTimeoutEnabled
// off, so a deadline would not cut a blocked read short and AdmitTimeout
// could not bound the hot path.
func New(db *sql.DB, rdb *redis.Client, opt Options) *Service {
	opt.defaults()
	hot := rdb
	var own *redis.Client
	if rdb != nil && !rdb.Options().ContextTimeoutEnabled {
		o := *rdb.Options()
		o.ContextTimeoutEnabled = true
		if o.MinIdleConns > 16 {
			o.MinIdleConns = 16
		}
		own = redis.NewClient(&o)
		hot = own
	}
	s := &Service{st: &pgStore{db: db}, ctr: &counter{rdb: hot, now: opt.Now}, rdb: rdb, ownHot: own, opt: opt, log: opt.Logger}
	s.snap.Store(emptySnapshot())
	return s
}

// Start loads the snapshot (bounded by ctx) and starts the refresh loop. A
// failed first load leaves no limits in force until a later reload succeeds.
func (s *Service) Start(ctx context.Context) {
	if err := s.Reload(ctx); err != nil {
		s.log.Error("gatex: rate-limit policies could not be loaded; no limits apply until a reload succeeds", "error", err)
	}
	bg, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go s.loop(bg)
}

// Stop ends the refresh loop (bounded by ctx) and closes the counters' own
// client.
func (s *Service) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
		select {
		case <-s.done:
		case <-ctx.Done():
		}
	}
	if s.ownHot != nil {
		_ = s.ownHot.Close()
	}
}

func (s *Service) loop(ctx context.Context) {
	defer close(s.done)
	poll := time.NewTicker(s.opt.PollInterval)
	defer poll.Stop()
	last := s.opt.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
		due := s.opt.Now().Sub(last) >= s.opt.RefreshInterval
		if !due {
			v, err := s.rdb.Get(ctx, versionKey).Result()
			if err != nil && !errors.Is(err, redis.Nil) {
				continue
			}
			s.reloadMu.Lock()
			due = v != s.seenVersion
			s.reloadMu.Unlock()
		}
		if !due {
			continue
		}
		if err := s.Reload(ctx); err != nil {
			if ctx.Err() == nil {
				s.log.Warn("gatex: rate-limit policy reload failed; keeping the previous snapshot", "error", err)
			}
			continue
		}
		last = s.opt.Now()
	}
}

// Reload rebuilds the snapshot from the database.
func (s *Service) Reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	// Read the version first: a change committed after this read bumps it
	// again, so the next poll reloads once more.
	v, err := s.rdb.Get(ctx, versionKey).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		v = s.seenVersion
	}
	snap, err := s.st.loadSnapshot(ctx, s.logBadPolicy)
	if err != nil {
		return err
	}
	snap.loadedAt = s.opt.Now()
	s.snap.Store(snap)
	s.seenVersion = v
	return nil
}

// logBadPolicy logs a policy whose stored rules cannot be applied, once per
// stored version of it. Called by loadSnapshot under reloadMu.
func (s *Service) logBadPolicy(p *Policy, err error) {
	if s.badLogged == nil {
		s.badLogged = map[int64]time.Time{}
	}
	if at, ok := s.badLogged[p.ID]; ok && at.Equal(p.UpdatedAt) {
		return
	}
	s.badLogged[p.ID] = p.UpdatedAt
	s.log.Error("gatex: rate-limit policy has unusable stored rules or scheduled periods; the unusable part applies no limits until the policy is saved again", "policy_id", p.ID, "name", p.Name, "error", err)
}

// changeTimeout bounds publishing a change once the write has committed.
const changeTimeout = 5 * time.Second

// changed publishes a committed change: reload here, tell the others. The
// write is committed already, so a request context cancelled now (the client
// went away) must not stop the publication.
func (s *Service) changed(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	if err := s.rdb.Incr(ctx, versionKey).Err(); err != nil {
		s.log.Warn("gatex: rate-limit change counter not bumped; other instances reload within the refresh interval", "error", err)
	}
	if err := s.Reload(ctx); err != nil {
		s.log.Error("gatex: rate-limit policy reload after a change failed", "error", err)
	}
}

// ---------------------------------------------------------------------------
// Enforcement (service.GatexRateLimiter)

// Location is this replica's configured zone: the default a policy's periods
// are stored with, and the fallback for a policy stored without a zone.
func (s *Service) Location() *time.Location {
	if s.opt.Location != nil {
		return s.opt.Location
	}
	return timezone.Location()
}

// DefaultZone is the zone name a policy is stored with when none is given.
func (s *Service) DefaultZone() string { return zoneName(s.Location()) }

// ZoneOf is the zone name p's periods are read in.
func (s *Service) ZoneOf(p *Policy) string {
	if p != nil && p.Timezone != "" {
		return p.Timezone
	}
	return s.DefaultZone()
}

// ActiveSchedule is the index of p's scheduled period in force now, -1 when
// its base rules apply.
func (s *Service) ActiveSchedule(p *Policy) int {
	if p == nil {
		return -1
	}
	_, i := p.RulesAt(s.opt.Now(), s.Location())
	return i
}

// Admit counts one request of the member row userID through key apiKeyID
// against both subjects' request windows, after checking that no request or
// token window is spent. A refusal is a 429 service.ErrGatexRateLimited.
// Redis failures, and a Redis slower than Options.AdmitTimeout, let the
// request through.
func (s *Service) Admit(ctx context.Context, userID, apiKeyID int64) error {
	subs := s.snap.Load().subjects(userID, apiKeyID, s.opt.Now(), s.Location())
	if len(subs) == 0 {
		return nil
	}
	actx, cancel := context.WithTimeout(ctx, s.opt.AdmitTimeout)
	defer cancel()
	v, err := s.ctr.admit(actx, subs)
	if err != nil {
		s.warnFailOpen("admit", userID, apiKeyID, err)
		return nil
	}
	if v.Kind == "" {
		return nil
	}
	return refusal(v)
}

// AddTokens adds the tokens of a billed request to both subjects' token
// windows (those of the rules in force when the request is billed). Failures
// are logged and dropped.
func (s *Service) AddTokens(ctx context.Context, userID, apiKeyID, tokens int64) {
	if tokens <= 0 {
		return
	}
	subs := s.snap.Load().subjects(userID, apiKeyID, s.opt.Now(), s.Location())
	if len(subs) == 0 {
		return
	}
	if err := s.ctr.addTokens(ctx, subs, tokens); err != nil {
		s.warnFailOpen("add_tokens", userID, apiKeyID, err)
	}
}

func refusal(v Verdict) error {
	who := "member"
	if v.Subject == subjectKey {
		who = "API key"
	}
	unit := "requests"
	if v.Kind == KindToken {
		unit = "tokens"
	}
	// The prefix is what the ops error log recognises as a local limit.
	msg := fmt.Sprintf("%s: %s %s, %d per %ds", service.GatexRateLimitMessagePrefix, who, unit, v.Rule.Limit, v.Rule.WindowSeconds)
	return infraerrors.New(http.StatusTooManyRequests, service.ErrGatexRateLimited.Reason, msg).WithMetadata(map[string]string{
		"retry_after":    strconv.Itoa(v.RetryAfter),
		"kind":           v.Kind,
		"subject":        v.Subject,
		"limit":          strconv.FormatInt(v.Rule.Limit, 10),
		"window_seconds": strconv.Itoa(v.Rule.WindowSeconds),
	})
}

func (s *Service) warnFailOpen(op string, userID, keyID int64, err error) {
	now := time.Now().UnixNano()
	last := s.warnAt.Load()
	if now-last < int64(warnEvery) || !s.warnAt.CompareAndSwap(last, now) {
		s.warnSkip.Add(1)
		return
	}
	s.log.Warn("gatex: rate-limit counter unavailable; request let through", "op", op, "user_id", userID,
		"api_key_id", keyID, "suppressed", s.warnSkip.Swap(0), "error", err)
}

// ---------------------------------------------------------------------------
// Administration

// Limits of the writable fields.
const (
	maxNameLen = 100
	maxDescLen = 500
)

func (in PolicyInput) normalize(defaultZone string) (PolicyInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxNameLen {
		return in, fmt.Errorf("%w: name must be 1 to %d characters", ErrInvalidPolicy, maxNameLen)
	}
	if utf8.RuneCountInString(in.Description) > maxDescLen {
		return in, fmt.Errorf("%w: description must be at most %d characters", ErrInvalidPolicy, maxDescLen)
	}
	r, err := in.Rules.Normalize()
	if err != nil {
		return in, err
	}
	in.Rules = r
	if in.KeepSchedules {
		in.Schedules, in.Timezone = nil, ""
		return in, nil
	}
	sc, err := NormalizeSchedules(in.Schedules)
	if err != nil {
		return in, err
	}
	in.Schedules = sc
	// The zone is stored explicitly, never left to each replica's TZ.
	if in.Timezone = strings.TrimSpace(in.Timezone); in.Timezone == "" {
		in.Timezone = defaultZone
	}
	if _, err := LoadZone(in.Timezone); err != nil {
		return in, err
	}
	return in, nil
}

// ListPolicies lists every policy with its binding counts, default first.
func (s *Service) ListPolicies(ctx context.Context) ([]PolicyUse, error) {
	return s.st.listPolicies(ctx)
}

// GetPolicy returns one policy.
func (s *Service) GetPolicy(ctx context.Context, id int64) (*PolicyUse, error) {
	return s.st.getPolicy(ctx, id)
}

// CreatePolicy adds a policy. IsDefault moves the default flag to it.
//
// Its periods' zone is stored with it (the server's zone when none is given).
func (s *Service) CreatePolicy(ctx context.Context, in PolicyInput) (*PolicyUse, error) {
	in, err := in.normalize(s.DefaultZone())
	if err != nil {
		return nil, err
	}
	id, err := s.st.savePolicy(ctx, 0, in)
	if err != nil {
		return nil, err
	}
	s.changed(ctx)
	return s.st.getPolicy(ctx, id)
}

// UpdatePolicy replaces a policy's fields (its scheduled periods too, unless
// KeepSchedules). The counters of its subjects are kept: a lowered limit
// applies at once to the running windows.
func (s *Service) UpdatePolicy(ctx context.Context, id int64, in PolicyInput) (*PolicyUse, error) {
	if id <= 0 {
		return nil, ErrPolicyNotFound
	}
	in, err := in.normalize(s.DefaultZone())
	if err != nil {
		return nil, err
	}
	if _, err := s.st.savePolicy(ctx, id, in); err != nil {
		return nil, err
	}
	s.changed(ctx)
	return s.st.getPolicy(ctx, id)
}

// DeletePolicy removes a policy without bindings (ErrPolicyInUse otherwise).
func (s *Service) DeletePolicy(ctx context.Context, id int64) error {
	if err := s.st.deletePolicy(ctx, id); err != nil {
		return err
	}
	s.changed(ctx)
	return nil
}

// ListBindings lists bindings, most recently changed first.
func (s *Service) ListBindings(ctx context.Context, f BindingFilter, limit, offset int) ([]Binding, int, error) {
	if f.TargetType != "" && f.TargetType != TargetMember && f.TargetType != TargetAPIKey {
		return nil, 0, ErrInvalidTarget
	}
	return s.st.listBindings(ctx, f, limit, offset)
}

// Bind binds a member (GateX member id) or an API key (upstream key id) to a
// policy, replacing its earlier binding.
func (s *Service) Bind(ctx context.Context, targetType string, targetID, policyID int64) (*Binding, error) {
	t, err := s.st.resolveTarget(ctx, targetType, targetID)
	if err != nil {
		return nil, err
	}
	if policyID <= 0 {
		return nil, ErrPolicyNotFound
	}
	id, err := s.st.bind(ctx, targetType, t, policyID)
	if err != nil {
		return nil, err
	}
	s.changed(ctx)
	return s.st.getBinding(ctx, id)
}

// Unbind removes a binding: the member falls back to the default policy, the
// key to none.
func (s *Service) Unbind(ctx context.Context, id int64) error {
	if err := s.st.unbind(ctx, id); err != nil {
		return err
	}
	s.changed(ctx)
	return nil
}

// PolicyOfUser is the policy this instance applies to an upstream user row
// now (from the snapshot; no I/O). Policy is nil with SourceNone.
func (s *Service) PolicyOfUser(nativeUserID int64) Effective {
	if s == nil {
		return Effective{Source: SourceNone}
	}
	snap := s.snap.Load()
	if snap == nil {
		return Effective{Source: SourceNone}
	}
	return snap.forUser(nativeUserID)
}

// PolicyOfKey is the policy this instance applies to an API key now (from the
// snapshot; no I/O). Policy is nil with SourceNone.
func (s *Service) PolicyOfKey(apiKeyID int64) Effective {
	if s == nil {
		return Effective{Source: SourceNone}
	}
	snap := s.snap.Load()
	if snap == nil {
		return Effective{Source: SourceNone}
	}
	return snap.forKey(apiKeyID)
}

// ActiveRulesOf returns the rules in force now for e (from the snapshot; no
// Redis I/O), the active schedule index (-1 for base rules), and its name.
func (s *Service) ActiveRulesOf(e Effective) (rules Rules, activeSchedule int, scheduleName string) {
	if s == nil || e.Policy == nil {
		return Rules{}, -1, ""
	}
	rules, activeSchedule = e.Policy.RulesAt(s.opt.Now(), s.Location())
	if activeSchedule >= 0 && activeSchedule < len(e.Policy.Schedules) {
		scheduleName = e.Policy.Schedules[activeSchedule].Name
	}
	return rules, activeSchedule, scheduleName
}

// BoundKeyIDs returns a copy of all API key IDs with an explicit rate-limit binding.
func (s *Service) BoundKeyIDs() []int64 {
	if s == nil {
		return nil
	}
	snap := s.snap.Load()
	if snap == nil || len(snap.keys) == 0 {
		return nil
	}
	out := make([]int64, 0, len(snap.keys))
	for id := range snap.keys {
		out = append(out, id)
	}
	return out
}

// BoundMemberNativeIDs returns a copy of all upstream user IDs with an explicit rate-limit binding.
func (s *Service) BoundMemberNativeIDs() []int64 {
	if s == nil {
		return nil
	}
	snap := s.snap.Load()
	if snap == nil || len(snap.members) == 0 {
		return nil
	}
	out := make([]int64, 0, len(snap.members))
	for id := range snap.members {
		out = append(out, id)
	}
	return out
}

// SubjectView is the effective policy of one subject as the gateway applies it
// (this instance's snapshot), with the usage of the running windows of the
// rules in force now.
type SubjectView struct {
	Type         string // TargetMember or TargetAPIKey
	ID           int64  // GateX member id (0 for an upstream row without one) or API key id
	NativeUserID int64
	Policy       *Policy
	Source       Source
	BindingID    int64
	// ActiveSchedule is the index of the policy's scheduled period in force
	// now; -1 when its base rules apply (or no policy applies).
	ActiveSchedule int
	Request        []RuleUsage
	Token          []RuleUsage
	// UsageUnavailable: Redis could not be read; the rules are shown without usage.
	UsageUnavailable bool
}

// EffectiveView answers the effective-policy lookup. For a key both subjects
// are shown: the key's own policy and its owner's member row, which apply
// together.
type EffectiveView struct {
	Member *SubjectView
	APIKey *SubjectView
}

// Effective resolves the target and the policies that apply to it.
func (s *Service) Effective(ctx context.Context, targetType string, id int64) (*EffectiveView, error) {
	t, err := s.st.resolveTarget(ctx, targetType, id)
	if err != nil {
		return nil, err
	}
	snap := s.snap.Load()
	out := &EffectiveView{}
	memberID := t.memberID
	if targetType == TargetAPIKey {
		if memberID, err = s.st.memberOfNative(ctx, t.nativeUserID); err != nil {
			return nil, err
		}
		b, err := s.st.bindingOf(ctx, TargetAPIKey, t.keyID)
		if err != nil {
			return nil, err
		}
		out.APIKey = s.subjectView(ctx, TargetAPIKey, t.keyID, t.nativeUserID, snap.forKey(t.keyID), b)
	}
	var mb *Binding
	if memberID > 0 {
		if mb, err = s.st.bindingOf(ctx, TargetMember, memberID); err != nil {
			return nil, err
		}
	}
	out.Member = s.subjectView(ctx, TargetMember, memberID, t.nativeUserID, snap.forUser(t.nativeUserID), mb)
	return out, nil
}

func (s *Service) subjectView(ctx context.Context, typ string, id, native int64, e Effective, b *Binding) *SubjectView {
	v := &SubjectView{Type: typ, ID: id, NativeUserID: native, Policy: e.Policy, Source: e.Source,
		ActiveSchedule: -1, Request: []RuleUsage{}, Token: []RuleUsage{}}
	if b != nil {
		v.BindingID = b.ID
	}
	if e.Policy == nil {
		return v
	}
	kind, sid := subjectMember, native
	if typ == TargetAPIKey {
		kind, sid = subjectKey, id
	}
	rules, active := e.Policy.RulesAt(s.opt.Now(), s.Location())
	v.ActiveSchedule = active
	req, tok, err := s.ctr.usage(ctx, subject{kind: kind, id: sid, rules: rules})
	v.Request, v.Token = req, tok
	if err != nil {
		v.UsageUnavailable = true
	}
	return v
}
