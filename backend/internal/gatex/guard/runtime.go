package guard

// The hot-reload runtime: the immutable snapshot the detection engine reads on
// the request path, and the machinery that keeps it aligned with the database.
//
// Why a snapshot at all: the engine runs on every gateway request, so it must
// never touch the database, take a lock, or see a half-applied rule set. Every
// reload builds a brand-new CompiledSnapshot and swaps it in with one atomic
// store; a reader that loaded the old pointer keeps a consistent view until it
// is done with it, and the old one is then garbage.
//
// Why the rule set is rebuilt separately from the policy: the policy row is
// tiny and changes on every console edit, while the rule set is thousands of
// rows plus an AC automaton build. Rebuilding the automaton on a policy-only
// edit would turn a checkbox toggle into a multi-millisecond stall on every
// instance. So the rule set is keyed on active_snapshot_version, which only
// PublishSnapshot moves, and is reused by pointer otherwise.
//
// Why polling *and* Redis: Redis is the fast path (a committed write wakes the
// other instances in milliseconds) but it is not a source of truth — a dropped
// message, a restarted broker or a nil client must not leave an instance
// serving a stale rule set forever. The poll is the correctness floor, and it
// is deliberately cheap: two aggregate queries that move only when something
// actually changed, never a full load.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// InvalidateChannel is the Redis pub/sub channel a committed guard write
// broadcasts on. The payload is only a hint about what moved ("policy",
// "snapshot", "key_policy"): a receiver reloads from the database, so an
// unknown or empty payload still means "something changed".
const InvalidateChannel = "gatex:guard:invalidate"

const (
	// defaultPollInterval is the correctness floor: the longest an instance can
	// serve a stale rule set when Redis is down or a message was lost.
	defaultPollInterval = 15 * time.Second
	// defaultInitialLoadTimeout bounds the one synchronous load of Start. A
	// database that is slow to come up must not hold the process up.
	defaultInitialLoadTimeout = 10 * time.Second
	// reloadTimeout bounds one poll check or one reload of the loop, so a hung
	// database cannot keep Stop waiting for the process to exit.
	reloadTimeout = 30 * time.Second
	// notifyTimeout bounds publishing a committed change. The write is already
	// committed, so this must be short and must never surface as an error.
	notifyTimeout = 2 * time.Second
	// minSubBackoff and maxSubBackoff bound the pub/sub reconnect delay: a
	// Redis that is down must not be hammered by every instance at once.
	minSubBackoff = time.Second
	maxSubBackoff = 30 * time.Second
	// publishWaitTimeout bounds how long a publication waits for the engine to
	// load the version it just committed. The reload is asynchronous, so
	// without this wait a caller that publishes and immediately reads the
	// runtime status (or sends traffic) still sees the previous snapshot.
	publishWaitTimeout = 5 * time.Second
	// publishWaitPoll is the interval of that wait.
	publishWaitPoll = 20 * time.Millisecond
)

// epoch is what COALESCE(MAX(updated_at), 'epoch') yields for an empty
// gatex_guard_key_policies table. The poll compares it against the maximum of
// the rows it loaded, so both sides must agree on the empty case.
var epoch = time.Unix(0, 0).UTC()

// RuntimeOptions configures the hot-reload runtime. The zero value is usable:
// no Redis (polling only), no logger, 15s polling, 10s initial load, fail_open.
type RuntimeOptions struct {
	Redis              *redis.Client
	Logger             *slog.Logger
	PollInterval       time.Duration
	InitialLoadTimeout time.Duration
	ColdStartFailMode  FailMode

	// AuditQueueSize bounds the bypass-audit queue. A full queue drops events
	// instead of blocking the request path.
	AuditQueueSize int
	// AuditBatchSize is how many events one INSERT carries.
	AuditBatchSize int
	// AuditFlushInterval bounds how long an event waits for a batch.
	AuditFlushInterval time.Duration
	// RetentionInterval is how often the audit cleanup tries to run.
	RetentionInterval time.Duration
}

// defaults fills the zero value. ColdStartFailMode is normalised explicitly
// because its zero value is "" and not FailModeOpen: an unset field must not
// reach the engine as an unknown fail mode.
func (o *RuntimeOptions) defaults() {
	if o.PollInterval <= 0 {
		o.PollInterval = defaultPollInterval
	}
	if o.InitialLoadTimeout <= 0 {
		o.InitialLoadTimeout = defaultInitialLoadTimeout
	}
	if o.ColdStartFailMode != FailModeClosed {
		o.ColdStartFailMode = FailModeOpen
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.AuditQueueSize <= 0 {
		o.AuditQueueSize = defaultAuditQueueSize
	}
	if o.AuditBatchSize <= 0 {
		o.AuditBatchSize = defaultAuditBatchSize
	}
	if o.AuditFlushInterval <= 0 {
		o.AuditFlushInterval = defaultAuditFlushInterval
	}
	if o.RetentionInterval <= 0 {
		o.RetentionInterval = defaultRetentionInterval
	}
}

// CompiledRuleSet is rebuilt only when active_snapshot_version changes.
//
// The slices are the engine's working set, already bucketed by RuleType so the
// request path never switches on a string. RuleIdx inside the two AC trees
// indexes the slice its Kind names: Keywords for a keyword output, Whitelists
// for a whitelist output, AnchoredRegexes for an anchor output.
type CompiledRuleSet struct {
	SnapshotVersion int64
	// RuleCount is the number of enabled rows the set was built from. A rule
	// dropped during the build (an uncompilable regex, an unknown detector
	// code) is still counted here and is reported by a warn log instead.
	RuleCount       int
	Keywords        []Rule
	Whitelists      []Rule
	Builtins        map[DetectorCode]Rule
	AnchoredRegexes []compiledRegex
	FreeRegexes     []compiledRegex
	NormAC          *ACAutomaton
	AnchorAC        *ACAutomaton
	ACNodes         int
	BuildMS         int64
}

// CompiledSnapshot is replaced as a whole on every reload.
type CompiledSnapshot struct {
	Policy      Policy
	KeyPolicies map[int64]KeyPolicy
	Rules       *CompiledRuleSet
	LoadedAt    time.Time
}

// pollMark is the cheap fingerprint the poll compares against. It is derived
// from the rows a successful reload already read, so keeping it current costs
// no extra query.
type pollMark struct {
	policyVersion   int64
	snapshotVersion int64
	keyPolicyCount  int64
	keyPolicyMax    time.Time
}

// Runtime holds the live snapshot and the goroutines that refresh it.
type Runtime struct {
	st  *Store
	db  *sql.DB
	opt RuntimeOptions
	log *slog.Logger

	snap atomic.Pointer[CompiledSnapshot]

	// reloadMu serialises reloads and guards the fields below. Two goroutines
	// (the poll loop and a Redis wake) must not build the automaton twice, and
	// rulesLoaded / loadedSnapshotVersion / seen are only consistent together.
	reloadMu              sync.Mutex
	rulesLoaded           bool
	loadedSnapshotVersion int64
	rules                 *CompiledRuleSet
	seen                  pollMark

	// lastFailure is read by Status without taking reloadMu: the status
	// endpoint must never queue behind a reload in progress.
	lastFailure atomic.Pointer[reloadFailure]

	// pubsub is the live subscription, if any. go-redis reads the socket with
	// no deadline and does not watch the context, so cancelling the loop is not
	// enough: Stop has to close the connection to unblock ReceiveMessage.
	pubsub atomic.Pointer[redis.PubSub]

	// wake coalesces reload requests from the poll tick, a Redis message and a
	// local Notify. Buffered with one slot: a burst of writes is one reload.
	wake chan struct{}

	// mu guards the lifecycle fields only, so Start and Stop never wait for a
	// reload in progress.
	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewRuntime builds a runtime with no snapshot. Until Start or Reload succeeds
// the engine has nothing to read and applies ColdStartFailMode.
func NewRuntime(st *Store, opts RuntimeOptions) *Runtime {
	opts.defaults()
	r := &Runtime{st: st, opt: opts, log: opts.Logger, wake: make(chan struct{}, 1)}
	if st != nil {
		r.db = st.DB()
	}
	return r
}

// Start loads the first snapshot and starts the refresh goroutines. It is
// idempotent: a second call is a no-op, so a caller that wires the runtime from
// two places cannot end up with two poll loops.
func (r *Runtime) Start(ctx context.Context) {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	r.started = true
	bg, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	// The counter is raised under mu so a concurrent Stop cannot reach Wait
	// while a goroutine is still about to start.
	r.wg.Add(1)
	if r.opt.Redis != nil {
		r.wg.Add(1)
	}
	r.mu.Unlock()

	// One synchronous load, bounded. A failure is logged and swallowed: the
	// process must come up even when the database is not ready yet, and the
	// engine then applies ColdStartFailMode until a reload succeeds.
	lctx, lcancel := context.WithTimeout(ctx, r.opt.InitialLoadTimeout)
	err := r.Reload(lctx)
	lcancel()
	if err != nil {
		r.log.Error("gatex: guard runtime could not load its first snapshot; the engine applies the cold-start fail mode until a reload succeeds",
			"fail_mode", r.opt.ColdStartFailMode, "error", err)
	}

	go r.pollLoop(bg)
	if r.opt.Redis != nil {
		go r.subscribeLoop(bg)
	}
}

// Stop cancels the refresh goroutines and waits for them, bounded by ctx. It is
// idempotent and safe to call on a runtime that was never started.
func (r *Runtime) Stop(ctx context.Context) {
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		return
	}
	cancel := r.cancel
	r.cancel = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// The poll loop notices the cancelled context on its own; the subscription
	// does not, because go-redis blocks on the socket. Closing it is what makes
	// ReceiveMessage return.
	if ps := r.pubsub.Load(); ps != nil {
		_ = ps.Close()
	}
	// WaitGroup.Wait cannot be cancelled, so it runs in its own goroutine and
	// the caller's deadline decides how long Stop blocks.
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		r.log.Warn("gatex: guard runtime goroutines did not stop before the deadline", "error", ctx.Err())
	}

	// started stays true until the loops are gone, so a Start that races with
	// this Stop cannot raise the counter while Wait is running.
	r.mu.Lock()
	r.started = false
	r.mu.Unlock()
}

// Snapshot returns the current snapshot, or nil before the first successful
// load. The pointer is immutable: a caller may read it without a lock.
func (r *Runtime) Snapshot() *CompiledSnapshot { return r.snap.Load() }

// Status reports the engine's observable state from the current snapshot.
func (r *Runtime) Status() RuntimeStatus {
	st := RuntimeStatus{FailMode: r.opt.ColdStartFailMode}
	if snap := r.snap.Load(); snap != nil {
		st.Ready = true
		st.Enabled = snap.Policy.Enabled
		st.FailMode = snap.Policy.FailMode
		st.SnapshotVersion = snap.Policy.ActiveSnapshotVersion
		st.PolicyVersion = snap.Policy.PolicyVersion
		st.KeyPolicyCount = len(snap.KeyPolicies)
		loadedAt := snap.LoadedAt
		st.LastReloadAt = &loadedAt
		if rs := snap.Rules; rs != nil {
			st.LoadedRules = rs.RuleCount
			st.KeywordCount = len(rs.Keywords)
			st.WhitelistCount = len(rs.Whitelists)
			st.BuiltinCount = len(rs.Builtins)
			st.RegexCount = len(rs.AnchoredRegexes) + len(rs.FreeRegexes)
			st.ACNodes = rs.ACNodes
			st.LastBuildMS = rs.BuildMS
		}
	}
	// One atomic carries both halves, so Status can never pair a new message
	// with an old timestamp.
	if p := r.lastFailure.Load(); p != nil {
		st.LastError = p.msg
		at := p.at
		st.LastErrorAt = &at
	}
	return st
}

// Reload rebuilds the snapshot from the database and swaps it in. On failure
// the previous snapshot stays in force and the error is recorded for Status:
// a guard that silently dropped its rules would be worse than a stale one.
func (r *Runtime) Reload(ctx context.Context) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	return r.reloadLocked(ctx)
}

func (r *Runtime) reloadLocked(ctx context.Context) error {
	if r.st == nil {
		return r.fail(errors.New("guard: the runtime has no store"))
	}
	policy, err := r.st.GetPolicy(ctx)
	if err != nil {
		return r.fail(fmt.Errorf("guard: reload policy: %w", err))
	}
	kps, err := r.st.ListAllKeyPolicies(ctx)
	if err != nil {
		return r.fail(fmt.Errorf("guard: reload key policies: %w", err))
	}
	keyPolicies := make(map[int64]KeyPolicy, len(kps))
	for _, kp := range kps {
		keyPolicies[kp.APIKeyID] = kp
	}

	// The rule set is reused by pointer unless the published snapshot moved.
	// A policy-only edit (a threshold, a fail mode) must not pay for an
	// automaton rebuild on every instance.
	rules := r.rules
	if !r.rulesLoaded || policy.ActiveSnapshotVersion != r.loadedSnapshotVersion {
		rules, err = r.buildRules(ctx, policy.ActiveSnapshotVersion)
		if err != nil {
			return r.fail(err)
		}
		r.rules = rules
		r.rulesLoaded = true
		r.loadedSnapshotVersion = policy.ActiveSnapshotVersion
	}

	r.snap.Store(&CompiledSnapshot{
		Policy:      policy,
		KeyPolicies: keyPolicies,
		Rules:       rules,
		LoadedAt:    time.Now(),
	})
	// The fingerprint comes from the rows just read, so the next poll does not
	// reload again for a change this reload already applied.
	r.seen = pollMark{
		policyVersion:   policy.PolicyVersion,
		snapshotVersion: policy.ActiveSnapshotVersion,
		keyPolicyCount:  int64(len(kps)),
		keyPolicyMax:    maxUpdatedAt(kps),
	}
	r.clearError()
	return nil
}

// buildRules loads the enabled rules and compiles them into the engine's
// working set. It runs under reloadMu and is the only expensive part of a
// reload.
func (r *Runtime) buildRules(ctx context.Context, version int64) (*CompiledRuleSet, error) {
	rows, err := r.st.ListAllEnabledRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("guard: reload rules: %w", err)
	}
	return compileRuleSet(rows, version, r.log), nil
}

// compileRuleSet turns the enabled rows into the immutable rule set. It is the
// pure half of buildRules: no database, no receiver, so the tests exercise the
// real bucketing and automaton construction instead of a copy of it.
func compileRuleSet(rows []Rule, version int64, log *slog.Logger) *CompiledRuleSet {
	start := time.Now()
	if log == nil {
		log = slog.Default()
	}

	set := &CompiledRuleSet{
		SnapshotVersion: version,
		RuleCount:       len(rows),
		Builtins:        make(map[DetectorCode]Rule, len(rows)),
	}
	regexRules := make([]Rule, 0, len(rows))
	for _, rule := range rows {
		switch rule.RuleType {
		case RuleTypeKeyword:
			set.Keywords = append(set.Keywords, rule)
		case RuleTypeWhitelist:
			set.Whitelists = append(set.Whitelists, rule)
		case RuleTypeBuiltin:
			// A builtin row bound to a code the engine does not implement would
			// be loaded by every instance and then match nothing, which looks
			// exactly like "no PII in this request". Drop it loudly instead.
			if !rule.DetectorCode.valid() {
				log.Warn("guard: builtin rule bound to an unknown detector code; skipped",
					"rule_id", rule.ID, "detector_code", rule.DetectorCode)
				continue
			}
			if _, dup := set.Builtins[rule.DetectorCode]; dup {
				log.Warn("guard: duplicate builtin detector code; the first rule wins",
					"rule_id", rule.ID, "detector_code", rule.DetectorCode)
				continue
			}
			set.Builtins[rule.DetectorCode] = rule
		case RuleTypeRegex:
			regexRules = append(regexRules, rule)
		default:
			log.Warn("guard: rule has an unknown rule_type; skipped",
				"rule_id", rule.ID, "rule_type", rule.RuleType)
		}
	}

	// A regex that does not compile is skipped, not fatal: one bad console
	// entry must not take the whole guard down on every instance.
	anchored, free, errs := compileRegexes(regexRules)
	for _, err := range errs {
		log.Warn("guard: regex rule does not compile; skipped", "error", err)
	}
	set.AnchoredRegexes = anchored
	set.FreeRegexes = free

	// NormAC holds the word lists. The pattern is normalised exactly as the
	// store normalises it (trimmed, lower-cased for keyword and whitelist), so
	// the engine can match against lower-cased text.
	normEntries := make([]ACEntry, 0, len(set.Keywords)+len(set.Whitelists))
	for i := range set.Keywords {
		normEntries = append(normEntries, ACEntry{
			Kind:    acOutKeyword,
			RuleIdx: uint32(i),
			Pattern: NormalizePattern(set.Keywords[i].RuleType, set.Keywords[i].Pattern),
		})
	}
	for i := range set.Whitelists {
		normEntries = append(normEntries, ACEntry{
			Kind:    acOutWhitelist,
			RuleIdx: uint32(i),
			Pattern: NormalizePattern(set.Whitelists[i].RuleType, set.Whitelists[i].Pattern),
		})
	}
	set.NormAC = BuildAC(normEntries)

	// AnchorAC is the prefilter of the anchored regexes: it finds the literal
	// prefix so the engine only runs the expression over the window that
	// follows it. The prefix is handed over verbatim because BuildAC leaves an
	// acOutRegexAnchor entry unfolded, and the engine scans AnchorAC against
	// the original runes. Folding it here would lower-case the automaton's
	// alphabet while the text kept its case, and a prefix like "SK-" would then
	// never match.
	anchorEntries := make([]ACEntry, 0, len(set.AnchoredRegexes))
	for i := range set.AnchoredRegexes {
		prefix := set.AnchoredRegexes[i].rule.AnchorPrefix
		if prefix == "" {
			// compileRegexes only puts a rule here when it has a prefix; the
			// check keeps an empty pattern out of the automaton, where it would
			// match at every position.
			continue
		}
		anchorEntries = append(anchorEntries, ACEntry{
			Kind:    acOutRegexAnchor,
			RuleIdx: uint32(i),
			Pattern: prefix,
		})
	}
	set.AnchorAC = BuildAC(anchorEntries)

	set.ACNodes = set.NormAC.NodeCount() + set.AnchorAC.NodeCount()
	set.BuildMS = time.Since(start).Milliseconds()
	return set
}

// Notify wakes this instance and best-effort publishes kind ("policy" /
// "snapshot" / "key_policy") on InvalidateChannel.
//
// It never returns an error on purpose: the caller has already committed the
// write, so a failed broadcast cannot roll it back and must not be reported as
// a failed write. The other instances fall back to their poll.
// WaitForSnapshot blocks until the engine serves at least version, or the
// timeout expires. It reports whether the version is live.
//
// The reload is asynchronous by design, so a writer that has just committed a
// snapshot uses this to make "published" mean "serving". A reload that fails
// leaves the old snapshot in place: the wait then times out and the caller
// still answers, because the write is already committed and Status reports the
// failure.
func (r *Runtime) WaitForSnapshot(ctx context.Context, version int64, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if r.Status().SnapshotVersion >= version {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(publishWaitPoll):
		}
	}
}

// Notify asks the runtime to reload. It never blocks: the reload happens on the
// loop goroutine, and a burst of writes coalesces into one reload.
func (r *Runtime) Notify(ctx context.Context, kind string) {
	select {
	case r.wake <- struct{}{}:
	default:
	}
	if r.opt.Redis == nil {
		return
	}
	// The broadcast runs off the caller's goroutine: a slow broker must not add
	// its latency to a console write that has already committed. WithoutCancel
	// keeps a client that went away from cancelling it.
	go r.publish(context.WithoutCancel(ctx), kind)
}

// publish is the best-effort half of Notify.
func (r *Runtime) publish(ctx context.Context, kind string) {
	pctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	if err := r.opt.Redis.Publish(pctx, InvalidateChannel, kind).Err(); err != nil {
		r.log.Warn("gatex: guard invalidation not published; other instances reload on their next poll",
			"kind", kind, "error", err)
	}
}

// pollLoop is the correctness floor. A tick runs the cheap fingerprint check; a
// wake (a local Notify or another instance's broadcast) reloads directly,
// because the caller already knows something moved.
func (r *Runtime) pollLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.opt.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !r.changed(ctx) {
				continue
			}
		case <-r.wake:
		}
		rctx, cancel := context.WithTimeout(ctx, reloadTimeout)
		err := r.Reload(rctx)
		cancel()
		if err != nil && ctx.Err() == nil {
			r.log.Warn("gatex: guard runtime reload failed; keeping the previous snapshot", "error", err)
		}
	}
}

// changed runs the two aggregate queries that move when anything the snapshot
// depends on moves. It is deliberately not a full load: the poll runs every
// PollInterval on every instance, so it must stay cheap.
func (r *Runtime) changed(ctx context.Context) bool {
	if r.db == nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	var policyVersion, snapshotVersion int64
	if err := r.db.QueryRowContext(cctx,
		`SELECT policy_version, active_snapshot_version FROM gatex_guard_policy WHERE id = 1`).
		Scan(&policyVersion, &snapshotVersion); err != nil {
		// A failed check is not a reason to reload: the next tick retries, and
		// a database that is down would fail the reload too.
		return false
	}
	var keyPolicyCount int64
	var keyPolicyMax time.Time
	if err := r.db.QueryRowContext(cctx,
		`SELECT COUNT(*), COALESCE(MAX(updated_at), 'epoch'::timestamptz) FROM gatex_guard_key_policies`).
		Scan(&keyPolicyCount, &keyPolicyMax); err != nil {
		return false
	}
	r.reloadMu.Lock()
	seen := r.seen
	r.reloadMu.Unlock()
	return policyVersion != seen.policyVersion ||
		snapshotVersion != seen.snapshotVersion ||
		keyPolicyCount != seen.keyPolicyCount ||
		!keyPolicyMax.Equal(seen.keyPolicyMax)
}

// subscribeLoop listens for the invalidation broadcast and reconnects with an
// exponential backoff. Losing the subscription only costs latency: the poll
// still converges.
func (r *Runtime) subscribeLoop(ctx context.Context) {
	defer r.wg.Done()
	backoff := minSubBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		pubsub := r.opt.Redis.Subscribe(ctx, InvalidateChannel)
		r.pubsub.Store(pubsub)
		// A Stop that ran between the check above and the store would have
		// found nothing to close, so the context is re-checked here.
		if ctx.Err() != nil {
			_ = pubsub.Close()
			r.pubsub.Store(nil)
			return
		}
		// Receive forces the SUBSCRIBE round trip, so a broken Redis is
		// reported here instead of on the first message.
		if _, err := pubsub.Receive(ctx); err != nil {
			_ = pubsub.Close()
			r.pubsub.Store(nil)
			if ctx.Err() != nil {
				return
			}
			r.log.Warn("gatex: guard invalidation subscription failed; polling only until it reconnects",
				"retry_in", backoff, "error", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = minSubBackoff
		err := r.consume(ctx, pubsub)
		_ = pubsub.Close()
		r.pubsub.Store(nil)
		if ctx.Err() != nil {
			return
		}
		r.log.Warn("gatex: guard invalidation subscription lost; reconnecting",
			"retry_in", backoff, "error", err)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

// consume forwards every message to the wake channel without blocking: a slow
// reload must not make the subscription fall behind and drop messages.
func (r *Runtime) consume(ctx context.Context, pubsub *redis.PubSub) error {
	for {
		msg, err := pubsub.ReceiveMessage(ctx)
		if err != nil {
			return err
		}
		r.log.Debug("gatex: guard invalidation received", "kind", msg.Payload)
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > maxSubBackoff {
		return maxSubBackoff
	}
	return d
}

// maxUpdatedAt is the maximum updated_at of the loaded key policies, or epoch
// for an empty table, so it matches COALESCE(MAX(updated_at), 'epoch').
func maxUpdatedAt(kps []KeyPolicy) time.Time {
	var max time.Time
	for _, kp := range kps {
		if kp.UpdatedAt.After(max) {
			max = kp.UpdatedAt
		}
	}
	if max.IsZero() {
		return epoch
	}
	return max
}

// reloadFailure is the last reload error and when it happened, kept together so
// a reader cannot observe the two out of step.
type reloadFailure struct {
	msg string
	at  time.Time
}

// fail records a reload failure for Status and returns it unchanged.
func (r *Runtime) fail(err error) error {
	r.lastFailure.Store(&reloadFailure{msg: err.Error(), at: time.Now()})
	return err
}

func (r *Runtime) clearError() { r.lastFailure.Store(nil) }
