// Package syssettings is the small set of upstream switches the GateX 系统设置
// page edits now that the upstream console is hidden. Each write touches only
// the keys it names, and a value is read back the way upstream parses it
// (service.SystemSettings).
//
// Upstream's own PUT /admin/settings is a read-merge-write of the whole object
// on the client side: a console page loaded before one of these writes and
// saved after it stores the old value of the key again (last writer wins).
// With the console hidden (gatex.console off) nothing sends that PUT; an
// operator who turns the console on should not edit these switches in both
// places at once.
package syssettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/gatex/managedmode"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Store is the part of upstream's *service.SettingService used here.
type Store interface {
	GetAllSettings(ctx context.Context) (*service.SystemSettings, error)
	// GatexSetSettingValues writes the keys and answers what it re-read to
	// refresh the caches (nil when that read failed).
	GatexSetSettingValues(ctx context.Context, updates map[string]string) (*service.SystemSettings, error)
}

// RawReader reads one stored value of upstream's settings table, for the
// switches upstream does not parse (GateX's own keys).
type RawReader interface {
	// SettingValue answers the stored value; found is false when the key has
	// no row.
	SettingValue(ctx context.Context, key string) (value string, found bool, err error)
}

// Switch is one whitelisted boolean setting.
type Switch struct {
	// Key is the upstream settings key (and the JSON field of the API).
	Key string
	// read is upstream's parsed value (absent and unparsable values included).
	// Nil for a raw switch.
	read func(*service.SystemSettings) bool
	// raw: a key upstream does not parse (not in service.SystemSettings); it
	// is read by its key (RawReader, ParseRaw) and written like the others.
	raw bool
	// opsRuntime: the ops service keeps its own snapshot of this key.
	opsRuntime bool
}

// Switches is the whitelist, in page order. The last one is 平台托管模式 (#59),
// GateX's own key.
var Switches = []Switch{
	{Key: service.SettingKeyModelPlazaEnabled, read: func(s *service.SystemSettings) bool { return s.ModelPlazaEnabled }},
	{Key: service.SettingKeyOpsMonitoringEnabled, read: func(s *service.SystemSettings) bool { return s.OpsMonitoringEnabled }, opsRuntime: true},
	{Key: service.SettingKeyAllowUserViewErrorRequests, read: func(s *service.SystemSettings) bool { return s.AllowUserViewErrorRequests }},
	{Key: managedmode.SettingKey, raw: true},
}

// ParseRaw is the value of a raw switch: absent is off, "true" / "false" (as
// strconv.ParseBool reads them) are what they say, and anything else is ON.
// Only managed mode is raw, and for it an unreadable value must hold writes,
// not open them.
func ParseRaw(value string, found bool) bool {
	if !found {
		return false
	}
	on, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return true
	}
	return on
}

// Lookup returns the whitelisted switch named key.
func Lookup(key string) (Switch, bool) {
	for _, s := range Switches {
		if s.Key == key {
			return s, true
		}
	}
	return Switch{}, false
}

// Values maps every whitelisted key to its current value.
type Values map[string]bool

// ErrUnknownKey: the key is not in the whitelist.
var ErrUnknownKey = errors.New("syssettings: unknown setting key")

// ErrEmpty: a write named no key.
var ErrEmpty = errors.New("syssettings: no setting given")

// Service reads and writes the whitelisted switches.
type Service struct {
	store Store
	raw   RawReader
	// locked are the switches a server config overrides (ops.enabled=false turns
	// ops monitoring off whatever the setting says). They are still stored when
	// written; the page shows them disabled.
	locked []string
	// opsRefresh reloads the ops runtime snapshot (OpsService.RefreshRuntimeSettings);
	// nil until set. Without it the snapshot converges on its own refresh loop.
	opsRefresh atomic.Pointer[func(context.Context) error]

	hookMu sync.Mutex
	// writeHooks run after every write that landed, with the keys written.
	writeHooks []func(changes map[string]bool)
}

// New returns the service over upstream's setting service. raw reads the
// switches upstream does not parse. opsHardOff is config ops.enabled=false
// (upstream's hard switch).
func New(store Store, raw RawReader, opsHardOff bool) *Service {
	if raw == nil {
		panic("syssettings: New needs a raw reader")
	}
	s := &Service{store: store, raw: raw, locked: []string{}}
	if opsHardOff {
		s.locked = append(s.locked, service.SettingKeyOpsMonitoringEnabled)
	}
	return s
}

// AddWriteHook runs f after every write that landed (the value is stored),
// with the switches written; for a cache of a switch kept elsewhere
// (managedmode.Mode.Forget).
func (s *Service) AddWriteHook(f func(changes map[string]bool)) {
	if f == nil {
		return
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.writeHooks = append(s.writeHooks, f)
}

// Locked lists the switches the server config overrides, in page order (never
// nil, so the JSON answer has an empty list).
func (s *Service) Locked() []string { return append(make([]string, 0, len(s.locked)), s.locked...) }

// SetOpsRefresher installs the ops runtime reload (nil removes it).
func (s *Service) SetOpsRefresher(f func(context.Context) error) {
	if f == nil {
		s.opsRefresh.Store(nil)
		return
	}
	s.opsRefresh.Store(&f)
}

// Get returns the current value of every whitelisted switch.
func (s *Service) Get(ctx context.Context) (Values, error) {
	all, err := s.store.GetAllSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := valuesOf(all)
	for _, sw := range Switches {
		if !sw.raw {
			continue
		}
		v, found, err := s.raw.SettingValue(ctx, sw.Key)
		if err != nil {
			return nil, err
		}
		out[sw.Key] = ParseRaw(v, found)
	}
	return out, nil
}

// valuesOf is every switch upstream parses (not the raw ones).
func valuesOf(all *service.SystemSettings) Values {
	out := make(Values, len(Switches))
	for _, sw := range Switches {
		if !sw.raw {
			out[sw.Key] = sw.read(all)
		}
	}
	return out
}

// Set writes the given switches and nothing else. before is the state just
// ahead of the write (for the audit line); after is every switch as stored
// afterwards, taken from the read the write makes to refresh upstream's caches
// (or, if that read failed, before with the written keys applied). Each key is
// set to the value the caller gave, so concurrent writers of different keys
// cannot undo each other.
func (s *Service) Set(ctx context.Context, changes map[string]bool) (before, after Values, err error) {
	if len(changes) == 0 {
		return nil, nil, ErrEmpty
	}
	updates := make(map[string]string, len(changes))
	ops := false
	for key, v := range changes {
		sw, ok := Lookup(key)
		if !ok {
			return nil, nil, fmt.Errorf("%w: %q", ErrUnknownKey, key)
		}
		updates[key] = strconv.FormatBool(v)
		ops = ops || sw.opsRuntime
	}
	if before, err = s.Get(ctx); err != nil {
		return nil, nil, err
	}
	stored, err := s.store.GatexSetSettingValues(ctx, updates)
	if err != nil {
		return nil, nil, err
	}
	if ops {
		if f := s.opsRefresh.Load(); f != nil {
			// The value is stored; a failed reload only delays the ops snapshot
			// until its own refresh loop runs (30s), so it is not an error here.
			if rerr := (*f)(ctx); rerr != nil {
				slog.Warn("gatex: ops runtime settings not reloaded after a settings write", "error", rerr)
			}
		}
	}
	s.runWriteHooks(changes)
	// after: the re-read for the cache refresh where there is one (upstream's
	// switches), else before; then the keys written, as written (a raw switch
	// is never in that re-read).
	after = make(Values, len(before))
	for k, v := range before {
		after[k] = v
	}
	if stored != nil {
		for k, v := range valuesOf(stored) {
			after[k] = v
		}
	}
	for k, v := range changes {
		if sw, _ := Lookup(k); sw.raw || stored == nil {
			after[k] = v
		}
	}
	return before, after, nil
}

func (s *Service) runWriteHooks(changes map[string]bool) {
	s.hookMu.Lock()
	hooks := append([]func(map[string]bool){}, s.writeHooks...)
	s.hookMu.Unlock()
	for _, f := range hooks {
		f(changes)
	}
}
