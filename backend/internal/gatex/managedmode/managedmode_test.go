//go:build unit

package managedmode

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type fakeSwitch struct {
	on    bool
	err   error
	reads int
}

func (f *fakeSwitch) read(context.Context) (bool, error) {
	f.reads++
	return f.on, f.err
}

func newMode(f *fakeSwitch, at *time.Time) *Mode {
	m := New(f.read)
	m.now = func() time.Time { return *at }
	return m
}

func TestReadIsKeptForTheTTL(t *testing.T) {
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	f := &fakeSwitch{on: true}
	m := newMode(f, &at)

	require.True(t, m.On(ctx))
	f.on = false
	at = at.Add(CacheTTL - time.Millisecond)
	require.True(t, m.On(ctx), "the value read less than CacheTTL ago")
	require.Equal(t, 1, f.reads)

	at = at.Add(time.Millisecond)
	require.False(t, m.On(ctx), "read again once CacheTTL has passed")
	require.Equal(t, 2, f.reads)

	// Forget: the instance that wrote the switch reads it at once.
	f.on = true
	m.Forget()
	require.True(t, m.On(ctx))
	require.Equal(t, 3, f.reads)

	// A clock that went back does not keep a value from the future.
	at = at.Add(-time.Hour)
	f.on = false
	require.False(t, m.On(ctx))
	require.Equal(t, 4, f.reads)
}

func TestAFailedReadIsOnAndNotKept(t *testing.T) {
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	f := &fakeSwitch{err: errors.New("db down")}
	m := newMode(f, &at)

	on, err := m.Read(ctx)
	require.Error(t, err)
	require.True(t, on, "fail closed")
	require.True(t, m.On(ctx))

	f.err = nil
	require.False(t, m.On(ctx), "the failure was not kept: the next check reads again")
	require.Equal(t, 3, f.reads)
}

func TestNilModeIsOff(t *testing.T) {
	var m *Mode
	require.False(t, m.On(context.Background()))
	m.Forget()
}

func TestRefused(t *testing.T) {
	err := Refused()
	require.True(t, IsRefused(err))
	require.Equal(t, http.StatusForbidden, infraerrors.Code(err))
	require.Equal(t, Reason, infraerrors.Reason(err))
	require.Equal(t, "GATEX_MANAGED_MODE", Reason)
	require.False(t, IsRefused(errors.New("x")))
	require.Equal(t, "gatex_managed_mode", SettingKey)
}

func TestGuard(t *testing.T) {
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	f := &fakeSwitch{}
	platform := map[int64]bool{1: true}
	var platformErr error
	g := Guard{Mode: newMode(f, &at), Platform: func(_ context.Context, id int64) (bool, error) {
		return platform[id], platformErr
	}}

	require.NoError(t, g.Check(ctx, 2), "off: everybody")

	f.on = true
	g.Mode.Forget()
	require.NoError(t, g.Check(ctx, 1), "on: the platform administrator")
	require.True(t, IsRefused(g.Check(ctx, 2)), "on: anybody else")
	require.True(t, IsRefused(g.Check(ctx, 0)), "on: no user")

	platformErr = errors.New("db down")
	require.True(t, IsRefused(g.Check(ctx, 1)), "on, and the platform administrator cannot be told: refused")
	platformErr = nil

	f.on, f.err = false, errors.New("db down")
	g.Mode.Forget()
	require.True(t, IsRefused(g.Check(ctx, 2)), "the switch cannot be read: refused")
	require.NoError(t, g.Check(ctx, 1), "the platform administrator still passes")
}
