// Package managedmode is 平台托管模式 (#59): one switch with which the platform
// administrator takes the management of API keys and account settings away
// from everybody else. While it is on, members and team administrators keep the
// use of what they have (call models with their keys, see and copy them, read
// usage and bills) but cannot create, change or delete a key, nor change their
// display name, bindings, notify email, redeem codes, move invite quota or grant
// MCP access. The platform administrator is never held.
//
// The switch is the settings key SettingKey in upstream's settings table,
// written through the 系统设置 page (syssettings). Every check reads it through
// a Mode: the value read at most CacheTTL ago, so a change reaches every
// instance within that time (the instance that wrote it at once). A failed read
// counts as ON: a write is refused rather than let through unchecked.
package managedmode

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// SettingKey is the upstream settings key of the switch ("true" / "false";
// absent = off). Upstream does not know it.
const SettingKey = "gatex_managed_mode"

// Reason is the error reason of a refusal (HTTP 403).
const Reason = "GATEX_MANAGED_MODE"

// CacheTTL bounds how long a value read is used before it is read again.
const CacheTTL = 5 * time.Second

// Refused is the refusal of a self-service write while the mode is on.
func Refused() error {
	return infraerrors.Forbidden(Reason, "keys and account settings are managed by the platform administrator")
}

// IsRefused reports whether err is a managed-mode refusal.
func IsRefused(err error) bool {
	var ae *infraerrors.ApplicationError
	return errors.As(err, &ae) && ae.Reason == Reason
}

// ReadFunc reads the stored switch.
type ReadFunc func(ctx context.Context) (bool, error)

type entry struct {
	on bool
	at time.Time
}

// Mode is the switch as the checks see it. A nil *Mode is always off (a module
// built without the settings store).
type Mode struct {
	read ReadFunc
	ttl  time.Duration
	now  func() time.Time
	cur  atomic.Pointer[entry]
}

// New returns the switch over read, cached for CacheTTL.
func New(read ReadFunc) *Mode {
	if read == nil {
		panic("managedmode: New needs a read function")
	}
	return &Mode{read: read, ttl: CacheTTL, now: time.Now}
}

// Read returns the switch: the value read at most CacheTTL ago, else a fresh
// read. A failed read answers true with the error and is not kept (the next
// check reads again).
func (m *Mode) Read(ctx context.Context) (bool, error) {
	if m == nil {
		return false, nil
	}
	now := m.now()
	if e := m.cur.Load(); e != nil && now.Sub(e.at) < m.ttl && !now.Before(e.at) {
		return e.on, nil
	}
	on, err := m.read(ctx)
	if err != nil {
		return true, err
	}
	m.cur.Store(&entry{on: on, at: now})
	return on, nil
}

// On reports whether the mode is on; a failed read counts as on (fail closed)
// and is logged.
func (m *Mode) On(ctx context.Context) bool {
	on, err := m.Read(ctx)
	if err != nil {
		slog.Warn("gatex: managed mode could not be read; refusing self-service writes", "error", err)
	}
	return on
}

// Forget drops the value kept, so the next check reads the switch again (after
// this instance wrote it).
func (m *Mode) Forget() {
	if m != nil {
		m.cur.Store(nil)
	}
}

// PlatformUser reports whether an upstream user row is the platform
// administrator's.
type PlatformUser func(ctx context.Context, nativeUserID int64) (bool, error)

// Guard holds self-service writes of upstream user rows.
type Guard struct {
	Mode     *Mode
	Platform PlatformUser
}

// Check refuses a self-service write by the upstream user row userID while the
// mode is on, unless the row is the platform administrator's. A failure to tell
// refuses as well.
func (g Guard) Check(ctx context.Context, userID int64) error {
	if !g.Mode.On(ctx) {
		return nil
	}
	if g.Platform != nil && userID > 0 {
		ok, err := g.Platform(ctx, userID)
		if err != nil {
			slog.Warn("gatex: managed mode could not tell the platform administrator; refusing", "user_id", userID, "error", err)
			return Refused()
		}
		if ok {
			return nil
		}
	}
	return Refused()
}
