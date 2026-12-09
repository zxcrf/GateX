//go:build unit

package syssettings_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/syssettings"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeStore keeps raw values and parses them as upstream does for the three switches.
type fakeStore struct {
	values  map[string]string
	writes  []map[string]string
	readErr error
	// rawErr fails the raw read (SettingValue).
	rawErr error
	// reads counts GetAllSettings (the whole settings table upstream).
	reads int
	// refreshFails: the write lands but its cache re-read fails (answers nil).
	refreshFails bool
}

func (f *fakeStore) parse() *service.SystemSettings {
	port, err := strconv.Atoi(f.values[service.SettingKeySMTPPort])
	if err != nil {
		port = 587 // upstream's default
	}
	return &service.SystemSettings{
		ModelPlazaEnabled:          f.values[service.SettingKeyModelPlazaEnabled] == "true",
		OpsMonitoringEnabled:       f.values[service.SettingKeyOpsMonitoringEnabled] != "false",
		AllowUserViewErrorRequests: f.values[service.SettingKeyAllowUserViewErrorRequests] == "true",
		SMTPHost:                   f.values[service.SettingKeySMTPHost],
		SMTPPort:                   port,
		SMTPUsername:               f.values[service.SettingKeySMTPUsername],
		SMTPPassword:               f.values[service.SettingKeySMTPPassword],
		SMTPPasswordConfigured:     f.values[service.SettingKeySMTPPassword] != "",
		SMTPFrom:                   f.values[service.SettingKeySMTPFrom],
		SMTPFromName:               f.values[service.SettingKeySMTPFromName],
		SMTPUseTLS:                 f.values[service.SettingKeySMTPUseTLS] == "true",
	}
}

func (f *fakeStore) GetAllSettings(context.Context) (*service.SystemSettings, error) {
	f.reads++
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.parse(), nil
}

func (f *fakeStore) GatexSetSettingValues(_ context.Context, u map[string]string) (*service.SystemSettings, error) {
	f.writes = append(f.writes, u)
	for k, v := range u {
		f.values[k] = v
	}
	if f.refreshFails {
		return nil, nil
	}
	return f.parse(), nil
}

// SettingValue is the raw read (syssettings.RawReader).
func (f *fakeStore) SettingValue(_ context.Context, key string) (string, bool, error) {
	if f.rawErr != nil {
		return "", false, f.rawErr
	}
	v, ok := f.values[key]
	return v, ok, nil
}

func TestWhitelist(t *testing.T) {
	keys := make([]string, 0, len(syssettings.Switches))
	for _, s := range syssettings.Switches {
		keys = append(keys, s.Key)
	}
	require.Equal(t, []string{"model_plaza_enabled", "ops_monitoring_enabled", "allow_user_view_error_requests", "gatex_managed_mode"}, keys)
	_, ok := syssettings.Lookup("openai_advanced_scheduler_enabled")
	require.False(t, ok)
}

func TestGetReadsUpstreamParse(t *testing.T) {
	st := &fakeStore{values: map[string]string{}}
	v, err := syssettings.New(st, st, false).Get(context.Background())
	require.NoError(t, err)
	// Absent keys: plaza off, ops on (upstream's default), error view off,
	// managed mode off.
	require.Equal(t, syssettings.Values{"model_plaza_enabled": false, "ops_monitoring_enabled": true,
		"allow_user_view_error_requests": false, "gatex_managed_mode": false}, v)
}

func TestParseRaw(t *testing.T) {
	require.False(t, syssettings.ParseRaw("", false), "absent: off")
	require.True(t, syssettings.ParseRaw("true", true))
	require.True(t, syssettings.ParseRaw(" 1 ", true))
	require.False(t, syssettings.ParseRaw("false", true))
	require.True(t, syssettings.ParseRaw("", true), "an unreadable value holds writes")
	require.True(t, syssettings.ParseRaw("yes", true), "an unreadable value holds writes")
}

// The managed mode switch is read by its key and written like the others; the
// write hooks see it.
func TestManagedModeSwitch(t *testing.T) {
	st := &fakeStore{values: map[string]string{}}
	svc := syssettings.New(st, st, false)
	var seen []map[string]bool
	svc.AddWriteHook(func(c map[string]bool) { seen = append(seen, c) })

	before, after, err := svc.Set(context.Background(), map[string]bool{"gatex_managed_mode": true})
	require.NoError(t, err)
	require.False(t, before["gatex_managed_mode"])
	require.True(t, after["gatex_managed_mode"], "after holds the raw switch as written (upstream's re-read does not know it)")
	require.Equal(t, "true", st.values["gatex_managed_mode"])
	require.Equal(t, []map[string]bool{{"gatex_managed_mode": true}}, seen)

	v, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.True(t, v["gatex_managed_mode"])

	// A raw read that fails fails the page read (and writes nothing).
	st.rawErr = errors.New("db down")
	_, err = svc.Get(context.Background())
	require.Error(t, err)
	_, _, err = svc.Set(context.Background(), map[string]bool{"gatex_managed_mode": false})
	require.Error(t, err)
	require.Equal(t, "true", st.values["gatex_managed_mode"])
	require.Len(t, seen, 1, "no hook for a write that did not land")
}

func TestSetWritesOnlyGivenKeys(t *testing.T) {
	st := &fakeStore{values: map[string]string{"site_name": "x"}}
	svc := syssettings.New(st, st, false)
	opsCalls := 0
	svc.SetOpsRefresher(func(context.Context) error { opsCalls++; return nil })

	before, after, err := svc.Set(context.Background(), map[string]bool{"model_plaza_enabled": true})
	require.NoError(t, err)
	require.False(t, before["model_plaza_enabled"])
	require.True(t, after["model_plaza_enabled"])
	require.Equal(t, []map[string]string{{"model_plaza_enabled": "true"}}, st.writes)
	require.Equal(t, "x", st.values["site_name"])
	require.Zero(t, opsCalls, "the ops snapshot is reloaded only for its own key")
	// One whole-table read (before); after comes from the write's own cache refresh read.
	require.Equal(t, 1, st.reads)

	_, after, err = svc.Set(context.Background(), map[string]bool{"ops_monitoring_enabled": false})
	require.NoError(t, err)
	require.False(t, after["ops_monitoring_enabled"])
	require.Equal(t, 1, opsCalls)
}

func TestSetAfterFallsBackWhenTheCacheReadFails(t *testing.T) {
	st := &fakeStore{values: map[string]string{"allow_user_view_error_requests": "true"}, refreshFails: true}
	before, after, err := syssettings.New(st, st, false).Set(context.Background(), map[string]bool{"model_plaza_enabled": true})
	require.NoError(t, err)
	require.Equal(t, syssettings.Values{"model_plaza_enabled": false, "ops_monitoring_enabled": true,
		"allow_user_view_error_requests": true, "gatex_managed_mode": false}, before)
	require.Equal(t, syssettings.Values{"model_plaza_enabled": true, "ops_monitoring_enabled": true,
		"allow_user_view_error_requests": true, "gatex_managed_mode": false}, after)
}

func TestLockedFollowsTheOpsHardSwitch(t *testing.T) {
	st := &fakeStore{values: map[string]string{}}
	require.Empty(t, syssettings.New(st, st, false).Locked())
	require.NotNil(t, syssettings.New(st, st, false).Locked(), "an empty list, not null, in the JSON answer")
	require.Equal(t, []string{"ops_monitoring_enabled"}, syssettings.New(st, st, true).Locked())
}

func TestSetOpsRefreshFailureIsNotAnError(t *testing.T) {
	st := &fakeStore{values: map[string]string{}}
	svc := syssettings.New(st, st, false)
	svc.SetOpsRefresher(func(context.Context) error { return errors.New("db down") })
	_, after, err := svc.Set(context.Background(), map[string]bool{"ops_monitoring_enabled": false})
	require.NoError(t, err)
	require.False(t, after["ops_monitoring_enabled"])
}

func TestSetRejects(t *testing.T) {
	st := &fakeStore{values: map[string]string{}}
	svc := syssettings.New(st, st, false)

	_, _, err := svc.Set(context.Background(), nil)
	require.ErrorIs(t, err, syssettings.ErrEmpty)

	_, _, err = svc.Set(context.Background(), map[string]bool{"model_plaza_enabled": true, "backend_mode_enabled": true})
	require.ErrorIs(t, err, syssettings.ErrUnknownKey)
	require.Empty(t, st.writes, "nothing is written when any key is refused")

	st.readErr = errors.New("db down")
	_, _, err = svc.Set(context.Background(), map[string]bool{"model_plaza_enabled": true})
	require.Error(t, err)
	require.Empty(t, st.writes)
}
