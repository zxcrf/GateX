//go:build unit

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/syssettings"
)

// fakeSMTP stores what it is given, normalized like the service.
type fakeSMTP struct {
	stored syssettings.SMTP
	sets   []syssettings.SMTPUpdate
}

func (f *fakeSMTP) GetSMTP(context.Context) (syssettings.SMTP, error) { return f.stored, nil }

func (f *fakeSMTP) SetSMTP(_ context.Context, u syssettings.SMTPUpdate) (syssettings.SMTP, error) {
	if err := u.Normalize(); err != nil {
		return syssettings.SMTP{}, err
	}
	f.sets = append(f.sets, u)
	f.stored = syssettings.SMTP{Host: u.Host, Port: u.Port, Username: u.Username, From: u.From, FromName: u.FromName, UseTLS: u.UseTLS,
		PasswordSet: f.stored.PasswordSet}
	if u.Password != nil {
		f.stored.PasswordSet = *u.Password != ""
	}
	return f.stored, nil
}

func putSMTPBody(t *testing.T, a *API, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/gatex/admin/smtp", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	a.putSMTP(c)
	return w
}

const smtpForm = `"host":"smtp.corp.example","port":465,"username":"ops","from":"ops@corp.example","from_name":"AIStack","use_tls":true`

func TestPutSMTP(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	f := &fakeSMTP{stored: syssettings.SMTP{PasswordSet: true}}
	a := &API{d: Deps{SMTP: f}}

	// Without a password the stored one is kept.
	w := putSMTPBody(t, a, `{`+smtpForm+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Nil(t, f.sets[0].Password)
	var res struct {
		Data syssettings.SMTP `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	require.Equal(t, syssettings.SMTP{Host: "smtp.corp.example", Port: 465, Username: "ops", From: "ops@corp.example", FromName: "AIStack",
		UseTLS: true, PasswordSet: true}, res.Data)

	// A password is written and never logged.
	w = putSMTPBody(t, a, `{`+smtpForm+`,"password":"pa55-CANARY"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "pa55-CANARY", *f.sets[1].Password)
	require.NotContains(t, w.Body.String(), "CANARY")
	require.NotContains(t, buf.String(), "CANARY")
	require.Contains(t, buf.String(), "password_changed=true")

	// Every field but the password is required.
	for _, body := range []string{`{}`, `{"host":"smtp.corp.example","port":465}`, `{` + strings.Replace(smtpForm, `"use_tls":true`, `"use_tls":null`, 1) + `}`, `not json`} {
		w = putSMTPBody(t, a, body)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
		require.Contains(t, w.Body.String(), ReasonInvalidRequest, body)
	}

	// A field out of range is named.
	w = putSMTPBody(t, a, `{`+strings.Replace(smtpForm, `"port":465`, `"port":70000`, 1)+`}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), ReasonSMTPInvalid)
	require.Contains(t, w.Body.String(), `"field":"port"`)
	require.Len(t, f.sets, 2, "refused bodies write nothing")
}
