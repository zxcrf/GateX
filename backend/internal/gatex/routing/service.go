package routing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	versionKey          = "gatex:routing:version"
	defaultPollInterval = 2 * time.Second
	defaultRefresh      = 30 * time.Second
	changeTimeout       = 5 * time.Second
)

// Options tunes routing snapshot polling and refresh behavior.
type Options struct {
	PollInterval    time.Duration
	RefreshInterval time.Duration
	Now             func() time.Time
	Logger          *slog.Logger
}

func (o *Options) defaults() {
	if o.PollInterval <= 0 {
		o.PollInterval = defaultPollInterval
	}
	if o.RefreshInterval <= 0 {
		o.RefreshInterval = defaultRefresh
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// Service manages GateX routing policy templates and keeps an atomic in-memory
// snapshot synchronized with PostgreSQL across instances via Redis version keys.
type Service struct {
	st          *pgStore
	rdb         *redis.Client
	ownHot      *redis.Client
	opt         Options
	log         *slog.Logger
	snap        atomic.Pointer[Snapshot]
	reloadMu    sync.Mutex
	seenVersion string

	refMu      sync.RWMutex
	refChecker ReferenceChecker

	cancel context.CancelFunc
	done   chan struct{}
}

// New constructs a routing Service. Both db and rdb are optional in unit tests,
// though Start/CRUD require db.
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
	s := &Service{
		st:     newPGStore(db),
		rdb:    hot,
		ownHot: own,
		opt:    opt,
		log:    opt.Logger,
	}
	s.snap.Store(newEmptySnapshot())
	return s
}

// SetReferenceChecker installs a callback that reports QoS queues/templates
// referencing a routing policy before delete or disable.
func (s *Service) SetReferenceChecker(fn ReferenceChecker) {
	if s == nil {
		return
	}
	s.refMu.Lock()
	defer s.refMu.Unlock()
	s.refChecker = fn
}

func (s *Service) referenceChecker() ReferenceChecker {
	if s == nil {
		return nil
	}
	s.refMu.RLock()
	defer s.refMu.RUnlock()
	return s.refChecker
}

// Start loads the initial snapshot and starts the background refresh loop.
func (s *Service) Start(ctx context.Context) {
	if s == nil || s.st.db == nil {
		return
	}
	if err := s.Reload(ctx); err != nil {
		s.log.Error("gatex routing: initial snapshot load failed; using defaults until reload", "error", err)
	}
	bg, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go s.loop(bg)
}

// Stop halts the background refresh loop and closes any owned Redis client.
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
		if !due && s.rdb != nil {
			rctx, cancel := context.WithTimeout(ctx, time.Second)
			v, err := s.rdb.Get(rctx, versionKey).Result()
			cancel()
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
				s.log.Warn("gatex routing: snapshot reload failed; keeping previous snapshot", "error", err)
			}
			continue
		}
		last = s.opt.Now()
	}
}

// Reload rebuilds the immutable snapshot from PostgreSQL.
func (s *Service) Reload(ctx context.Context) error {
	if s == nil || s.st.db == nil {
		return nil
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	v := s.seenVersion
	if s.rdb != nil {
		rctx, cancel := context.WithTimeout(ctx, time.Second)
		got, err := s.rdb.Get(rctx, versionKey).Result()
		cancel()
		if err == nil {
			v = got
		} else if errors.Is(err, redis.Nil) {
			v = ""
		}
	}
	snap, err := s.st.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	snap.LoadedAt = s.opt.Now()
	s.snap.Store(snap)
	s.seenVersion = v
	return nil
}

// Changed bumps the shared Redis version counter and reloads the local snapshot.
func (s *Service) Changed(ctx context.Context) {
	if s == nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	if s.rdb != nil {
		if err := s.rdb.Incr(cctx, versionKey).Err(); err != nil {
			s.log.Warn("gatex routing: failed to bump change counter; other instances will reload on interval", "error", err)
		}
	}
	if err := s.Reload(cctx); err != nil && s.st.db != nil {
		s.log.Error("gatex routing: snapshot reload after change failed", "error", err)
	}
}

// Snapshot returns the current immutable snapshot.
func (s *Service) Snapshot() *Snapshot {
	if s == nil {
		return newEmptySnapshot()
	}
	if snap := s.snap.Load(); snap != nil {
		return snap
	}
	return newEmptySnapshot()
}

// ReplaceSnapshotForTest swaps the snapshot in unit tests without a database.
func (s *Service) ReplaceSnapshotForTest(snap *Snapshot) {
	if s == nil {
		return
	}
	if snap == nil {
		snap = newEmptySnapshot()
	}
	s.snap.Store(snap)
}

/* ---------------- CRUD ---------------- */

func (s *Service) List(ctx context.Context) ([]Policy, error) {
	list, err := s.st.listPolicies(ctx)
	if err != nil {
		return nil, err
	}
	if rc := s.referenceChecker(); rc != nil {
		for i := range list {
			refs, rerr := rc(ctx, list[i].ID)
			if rerr != nil {
				return nil, rerr
			}
			if refs != nil {
				list[i].Refs = refs
			} else {
				list[i].Refs = []PolicyRef{}
			}
		}
	} else {
		for i := range list {
			list[i].Refs = []PolicyRef{}
		}
	}
	return list, nil
}

func (s *Service) Get(ctx context.Context, id int64) (*Policy, error) {
	p, err := s.st.getPolicy(ctx, id)
	if err != nil {
		return nil, err
	}
	if rc := s.referenceChecker(); rc != nil {
		refs, rerr := rc(ctx, p.ID)
		if rerr != nil {
			return nil, rerr
		}
		if refs != nil {
			p.Refs = refs
		} else {
			p.Refs = []PolicyRef{}
		}
	} else {
		p.Refs = []PolicyRef{}
	}
	return p, nil
}

func (s *Service) Create(ctx context.Context, actorMemberID int64, in CreateInput) (*Policy, error) {
	if err := ValidateCreate(&in); err != nil {
		return nil, err
	}
	p, err := s.st.createPolicy(ctx, actorMemberID, in)
	if err != nil {
		return nil, err
	}
	p.Refs = []PolicyRef{}
	s.Changed(ctx)
	return p, nil
}

func (s *Service) Update(ctx context.Context, actorMemberID, id int64, in UpdateInput) (*Policy, error) {
	if err := ValidateUpdate(&in); err != nil {
		return nil, err
	}
	p, err := s.st.updatePolicy(ctx, actorMemberID, id, in)
	if err != nil {
		return nil, err
	}
	p.Refs = []PolicyRef{}
	if rc := s.referenceChecker(); rc != nil {
		if refs, rerr := rc(ctx, p.ID); rerr == nil && refs != nil {
			p.Refs = refs
		}
	}
	s.Changed(ctx)
	return p, nil
}

func (s *Service) SetEnabled(ctx context.Context, actorMemberID, id int64, enabled bool) (*Policy, error) {
	p, err := s.st.setEnabled(ctx, actorMemberID, id, enabled, s.referenceChecker())
	if err != nil {
		return nil, err
	}
	p.Refs = []PolicyRef{}
	s.Changed(ctx)
	return p, nil
}

func (s *Service) SetDefault(ctx context.Context, actorMemberID, id int64) (*Policy, error) {
	p, err := s.st.setDefault(ctx, actorMemberID, id)
	if err != nil {
		return nil, err
	}
	p.Refs = []PolicyRef{}
	s.Changed(ctx)
	return p, nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := s.st.deletePolicy(ctx, id, s.referenceChecker()); err != nil {
		return err
	}
	s.Changed(ctx)
	return nil
}
