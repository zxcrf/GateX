// Package grants holds the member-level model grants (slice S3): who may call
// a published model whose access is 'granted', and the in-process snapshot the
// gateway hook reads (server/middleware/gatex_model_grants.go).
//
// A published model with access 'all' may be called by every effective member
// through the public group; one with access 'granted' only by the members
// holding a grant. A platform admin grants to anybody; a team admin to the
// members of their own team and its descendants, and only models they hold a
// grant for themselves (转授). Revoking follows the same rules. There is no
// cascade: a team admin who loses a grant keeps the grants they made.
//
// The snapshot reloads on every change made here and in the catalog (and
// bumps a shared Redis counter so the other instances reload too), when the
// team tables change (a fingerprint polled every PollInterval), and
// unconditionally every RefreshInterval.
package grants

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
)

// Options tune the snapshot refresh. The zero value selects the defaults.
type Options struct {
	// PollInterval: how often an instance checks the shared change counter
	// and the team tables' fingerprint (default 2s).
	PollInterval time.Duration
	// RefreshInterval: unconditional reload period (default 30s).
	RefreshInterval time.Duration
	Now             func() time.Time
	Logger          *slog.Logger
}

func (o *Options) defaults() {
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.RefreshInterval <= 0 {
		o.RefreshInterval = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// versionKey is bumped on every grant or catalog change so the other
// instances reload.
const versionKey = "gatex:grants:version"

// changeTimeout bounds publishing a committed change.
const changeTimeout = 5 * time.Second

// Service manages the grants and serves the snapshot. It implements
// middleware.GatexModelGrantSource.
type Service struct {
	db  *sql.DB
	rdb *redis.Client
	opt Options
	log *slog.Logger

	snap atomic.Pointer[snapshot]
	// group: the public group id, read on its own so that a failing snapshot
	// build never hides which group is the public one.
	group atomic.Pointer[int64]
	// sub: the subscription public group id, read with group.
	sub atomic.Pointer[int64]

	reloadMu    sync.Mutex
	seenVersion string
	seenPrint   string

	// dirty: a change was committed while a reload was running (that reload
	// may not have seen it); wake tells the loop to reload again at once.
	dirty atomic.Bool
	wake  chan struct{}

	cancel context.CancelFunc
	done   chan struct{}
}

// reloadTimeout bounds one reload or change check of the loop.
const reloadTimeout = 20 * time.Second

// New builds the service with no snapshot: until Start loads one, requests on
// the public group are refused.
func New(db *sql.DB, rdb *redis.Client, opt Options) *Service {
	opt.defaults()
	return &Service{db: db, rdb: rdb, opt: opt, log: opt.Logger, wake: make(chan struct{}, 1)}
}

// PublicGroup implements middleware.GatexModelGrantSource.
func (s *Service) PublicGroup() (int64, string, bool) {
	if p := s.group.Load(); p != nil {
		return *p, catalog.PublicGroupName, true
	}
	return 0, catalog.PublicGroupName, false
}

// SubscriptionGroup implements middleware.GatexSubscriptionGroupSource.
func (s *Service) SubscriptionGroup() (int64, bool) {
	if p := s.sub.Load(); p != nil {
		return *p, true
	}
	return 0, false
}

// Allowlist implements middleware.GatexModelGrantSource.
func (s *Service) Allowlist(userID int64) ([]string, bool) {
	snap := s.snap.Load()
	if snap == nil {
		return nil, false
	}
	return snap.allowlist(userID), true
}

// KeyAllowlist implements middleware.GatexModelGrantSource: what one API key
// of userID may call through the public group. A key with a model scope (#58)
// gets the user's allowlist narrowed to the scope's codes and their aliases;
// any other key, the user's allowlist.
func (s *Service) KeyAllowlist(userID, keyID int64) ([]string, bool) {
	snap := s.snap.Load()
	if snap == nil {
		return nil, false
	}
	return snap.keyAllowlist(userID, keyID), true
}

// PublicNames implements middleware.GatexModelGrantSource: the published codes
// open to everybody, then their aliases.
func (s *Service) PublicNames() ([]string, bool) {
	snap := s.snap.Load()
	if snap == nil {
		return nil, false
	}
	return snap.public, true
}

// CanonicalModel returns the code an alias (映射) is served as, or name itself
// when it is not an alias (or no snapshot is loaded): the mapping the last
// reconciliation applied, which is what the alias's route rewrites a call to.
// Aliases compare with case, as the composite routes that serve them do.
func (s *Service) CanonicalModel(name string) string {
	if snap := s.snap.Load(); snap != nil {
		if code, ok := snap.aliases[name]; ok {
			return code
		}
	}
	return name
}

// AliasOf is an alias (映射) a user may call and the code of its standard model.
type AliasOf struct {
	Alias string `json:"alias"`
	Model string `json:"model"`
}

// OwnAliases returns the aliases userID may call through the public group,
// with their codes, in the order of the user's projection: exactly the aliases
// of the published codes open to everybody and of the codes the member holds
// (a granted model's aliases are nobody else's to see). ready=false while no
// snapshot is loaded.
func (s *Service) OwnAliases(userID int64) ([]AliasOf, bool) {
	snap := s.snap.Load()
	if snap == nil {
		return nil, false
	}
	out := []AliasOf{}
	for _, name := range snap.allowlist(userID) {
		if code, ok := snap.aliases[name]; ok {
			out = append(out, AliasOf{Alias: name, Model: code})
		}
	}
	return out, true
}

// Ready reports whether a snapshot is loaded.
func (s *Service) Ready() bool { return s.snap.Load() != nil }

// Start loads the snapshot (bounded by ctx) and starts the refresh loop.
func (s *Service) Start(ctx context.Context) {
	if err := s.Reload(ctx); err != nil {
		s.log.Error("gatex: model grants could not be loaded; the public group refuses requests until a reload succeeds", "error", err)
	}
	bg, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go s.loop(bg)
}

// Stop ends the refresh loop (bounded by ctx).
func (s *Service) Stop(ctx context.Context) {
	if s == nil || s.cancel == nil {
		return
	}
	s.cancel()
	select {
	case <-s.done:
	case <-ctx.Done():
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
		case <-s.wake:
		}
		tick, cancel := context.WithTimeout(ctx, reloadTimeout)
		due := s.dirty.Swap(false) || s.opt.Now().Sub(last) >= s.opt.RefreshInterval || !s.Ready()
		if !due {
			due = s.changedElsewhere(tick)
		}
		if !due {
			cancel()
			continue
		}
		err := s.Reload(tick)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("gatex: model grants reload failed; keeping the previous snapshot", "error", err)
			}
			s.dirty.Store(true)
			continue
		}
		last = s.opt.Now()
	}
}

// changedElsewhere reports a change by another instance (the counter) or in
// the team tables (the fingerprint).
func (s *Service) changedElsewhere(ctx context.Context) bool {
	s.reloadMu.Lock()
	seenV, seenP := s.seenVersion, s.seenPrint
	s.reloadMu.Unlock()
	if s.rdb != nil {
		v, err := s.rdb.Get(ctx, versionKey).Result()
		if err == nil || errors.Is(err, redis.Nil) {
			if v != seenV {
				return true
			}
		}
	}
	fp, err := fingerprint(ctx, s.db)
	return err == nil && fp != seenP
}

// Reload rebuilds the snapshot and re-reads the public group.
func (s *Service) Reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.reloadLocked(ctx)
}

func (s *Service) reloadLocked(ctx context.Context) error {
	// Read the change markers first: a change committed after these reads
	// moves them again, so the next poll reloads once more.
	v := s.seenVersion
	if s.rdb != nil {
		if got, err := s.rdb.Get(ctx, versionKey).Result(); err == nil || errors.Is(err, redis.Nil) {
			v = got
		}
	}
	fp, fpErr := fingerprint(ctx, s.db)
	if gid, sid, err := loadPublicGroups(ctx, s.db); err == nil {
		s.group.Store(&gid)
		s.sub.Store(&sid)
	} else {
		s.log.Warn("gatex: public group id not read", "error", err)
	}
	snap, err := loadSnapshot(ctx, s.db)
	if err != nil {
		return err
	}
	snap.loadedAt = s.opt.Now()
	s.snap.Store(snap)
	s.seenVersion = v
	if fpErr == nil {
		s.seenPrint = fp
	}
	return nil
}

// Changed publishes a committed change: tell the others, reload here. The
// write is committed, so a cancelled request must not stop it. The reload
// never queues behind another one on the request path: when a reload is
// already running (it may have read before this commit) the loop is woken to
// run another as soon as that one ends.
func (s *Service) Changed(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	if s.rdb != nil {
		if err := s.rdb.Incr(ctx, versionKey).Err(); err != nil {
			s.log.Warn("gatex: model grants change counter not bumped; other instances reload within the refresh interval", "error", err)
		}
	}
	if !s.reloadMu.TryLock() {
		s.markDirty()
		return
	}
	err := s.reloadLocked(ctx)
	s.reloadMu.Unlock()
	if err != nil {
		s.log.Error("gatex: model grants reload after a change failed", "error", err)
		s.markDirty()
	}
}

func (s *Service) markDirty() {
	s.dirty.Store(true)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
