//go:build unit

package syssettings_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/syssettings"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func ptr(s string) *string { return &s }

func TestSMTPReadNeverCarriesThePassword(t *testing.T) {
	store := &fakeStore{values: map[string]string{
		service.SettingKeySMTPHost: "smtp.corp.example", service.SettingKeySMTPPort: "465",
		service.SettingKeySMTPUsername: "ops", service.SettingKeySMTPPassword: "s3cret",
		service.SettingKeySMTPFrom: "ops@corp.example", service.SettingKeySMTPFromName: "AIStack",
		service.SettingKeySMTPUseTLS: "true",
	}}
	got, err := syssettings.New(store, store, false).GetSMTP(context.Background())
	require.NoError(t, err)
	require.Equal(t, syssettings.SMTP{Host: "smtp.corp.example", Port: 465, Username: "ops", From: "ops@corp.example",
		FromName: "AIStack", UseTLS: true, PasswordSet: true}, got)
	raw, _ := json.Marshal(got)
	require.NotContains(t, string(raw), "s3cret")

	// Never set: upstream's defaults, no password.
	empty := &fakeStore{values: map[string]string{}}
	got, err = syssettings.New(empty, empty, false).GetSMTP(context.Background())
	require.NoError(t, err)
	require.Equal(t, syssettings.SMTP{Port: 587}, got)
}

func TestSetSMTPWritesOnlyTheSMTPKeys(t *testing.T) {
	store := &fakeStore{values: map[string]string{service.SettingKeySMTPPassword: "old", service.SettingKeyModelPlazaEnabled: "true"}}
	s := syssettings.New(store, store, false)
	got, err := s.SetSMTP(context.Background(), syssettings.SMTPUpdate{
		Host: " smtp.corp.example ", Port: 25, Username: " ops ", From: " ops@corp.example ", FromName: " 平台告警 ", UseTLS: false,
	})
	require.NoError(t, err)
	require.Equal(t, syssettings.SMTP{Host: "smtp.corp.example", Port: 25, Username: "ops", From: "ops@corp.example",
		FromName: "平台告警", PasswordSet: true}, got, "trimmed; the password kept")
	require.Len(t, store.writes, 1)
	require.Equal(t, map[string]string{
		service.SettingKeySMTPHost: "smtp.corp.example", service.SettingKeySMTPPort: "25", service.SettingKeySMTPUsername: "ops",
		service.SettingKeySMTPFrom: "ops@corp.example", service.SettingKeySMTPFromName: "平台告警", service.SettingKeySMTPUseTLS: "false",
	}, store.writes[0], "no password key without a password, nothing else")
	require.Equal(t, "old", store.values[service.SettingKeySMTPPassword])

	_, err = s.SetSMTP(context.Background(), syssettings.SMTPUpdate{Host: "smtp.corp.example", Port: 587, Password: ptr("n3w")})
	require.NoError(t, err)
	require.Equal(t, "n3w", store.values[service.SettingKeySMTPPassword])
	got, err = s.SetSMTP(context.Background(), syssettings.SMTPUpdate{Port: 587, Password: ptr("")})
	require.NoError(t, err)
	require.False(t, got.PasswordSet, "an empty password clears it")
	require.Empty(t, got.Host, "no host: no mail server")

	// The re-read after the write failed: read again.
	store.refreshFails = true
	got, err = s.SetSMTP(context.Background(), syssettings.SMTPUpdate{Host: "mail.corp.example", Port: 587})
	require.NoError(t, err)
	require.Equal(t, "mail.corp.example", got.Host)
}

func TestSetSMTPRefusesBadFields(t *testing.T) {
	ok := syssettings.SMTPUpdate{Host: "smtp.corp.example", Port: 587, From: "ops@corp.example"}
	for field, mutate := range map[string]func(*syssettings.SMTPUpdate){
		"host":      func(u *syssettings.SMTPUpdate) { u.Host = "smtp corp" },
		"port":      func(u *syssettings.SMTPUpdate) { u.Port = 0 },
		"from":      func(u *syssettings.SMTPUpdate) { u.From = "运维 <ops@corp.example>" },
		"from_name": func(u *syssettings.SMTPUpdate) { u.FromName = "a\r\nBcc: x@y.z" },
		"username":  func(u *syssettings.SMTPUpdate) { u.Username = "a\nb" },
		"password":  func(u *syssettings.SMTPUpdate) { u.Password = ptr("a\r\nb") },
	} {
		u := ok
		mutate(&u)
		store := &fakeStore{values: map[string]string{}}
		_, err := syssettings.New(store, store, false).SetSMTP(context.Background(), u)
		var fe *syssettings.SMTPFieldError
		require.True(t, errors.As(err, &fe), field)
		require.Equal(t, field, fe.Field)
		require.ErrorIs(t, err, syssettings.ErrInvalidSMTP)
		require.Empty(t, store.writes, field)
	}
	u := ok
	require.NoError(t, u.Normalize())
	u.Port = 65536
	require.Error(t, u.Normalize())
}
