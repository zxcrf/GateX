package syssettings

import (
	"context"
	"errors"
	"net/mail"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SMTP is the outgoing mail server upstream sends its e-mails through (the
// ops alert e-mails among them), as the 系统设置 page shows it. The password
// is never read back: PasswordSet says whether one is stored.
type SMTP struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	From        string `json:"from"`
	FromName    string `json:"from_name"`
	UseTLS      bool   `json:"use_tls"`
	PasswordSet bool   `json:"password_set"`
}

// SMTPUpdate is a write of the mail server. Every field but the password is
// written as given; Password nil keeps the stored one, a pointer to "" clears it.
type SMTPUpdate struct {
	Host     string
	Port     int
	Username string
	From     string
	FromName string
	UseTLS   bool
	Password *string
}

// ErrInvalidSMTP: a field of an SMTPUpdate is out of range (the message names
// the field, never a value).
var ErrInvalidSMTP = errors.New("syssettings: invalid smtp setting")

// Limits of the mail server fields.
const (
	maxSMTPHost     = 255
	maxSMTPUsername = 255
	maxSMTPFromName = 100
	maxSMTPPassword = 1024
)

func smtpOf(all *service.SystemSettings) SMTP {
	return SMTP{Host: all.SMTPHost, Port: all.SMTPPort, Username: all.SMTPUsername, From: all.SMTPFrom,
		FromName: all.SMTPFromName, UseTLS: all.SMTPUseTLS, PasswordSet: all.SMTPPasswordConfigured}
}

// GetSMTP returns the mail server as stored (upstream's defaults for what was
// never set: port 587, no TLS).
func (s *Service) GetSMTP(ctx context.Context) (SMTP, error) {
	all, err := s.store.GetAllSettings(ctx)
	if err != nil {
		return SMTP{}, err
	}
	return smtpOf(all), nil
}

// Normalize trims the fields and checks them. An empty host is allowed: no
// mail server (upstream then sends nothing).
func (u *SMTPUpdate) Normalize() error {
	u.Host = strings.TrimSpace(u.Host)
	u.Username = strings.TrimSpace(u.Username)
	u.From = strings.TrimSpace(u.From)
	u.FromName = strings.TrimSpace(u.FromName)
	switch {
	case len(u.Host) > maxSMTPHost || strings.ContainsAny(u.Host, " \t\r\n/@"):
		return wrapSMTP("host")
	case u.Port < 1 || u.Port > 65535:
		return wrapSMTP("port")
	case len(u.Username) > maxSMTPUsername || strings.ContainsAny(u.Username, "\r\n"):
		return wrapSMTP("username")
	case len(u.FromName) > maxSMTPFromName || strings.ContainsAny(u.FromName, "\r\n"):
		return wrapSMTP("from_name")
	case u.Password != nil && (len(*u.Password) > maxSMTPPassword || strings.ContainsAny(*u.Password, "\r\n")):
		return wrapSMTP("password")
	}
	if u.From != "" {
		// A bare address: no display name (that is from_name), nothing to inject.
		a, err := mail.ParseAddress(u.From)
		if err != nil || a.Address != u.From || a.Name != "" {
			return wrapSMTP("from")
		}
	}
	return nil
}

// SMTPFieldError names the field an SMTPUpdate was refused for.
type SMTPFieldError struct{ Field string }

func (e *SMTPFieldError) Error() string { return "smtp setting " + e.Field + " is invalid" }
func (e *SMTPFieldError) Unwrap() error { return ErrInvalidSMTP }

func wrapSMTP(field string) error { return &SMTPFieldError{Field: field} }

// SetSMTP writes the mail server (Normalize first) and returns it as stored
// afterwards. Only the SMTP keys are written.
func (s *Service) SetSMTP(ctx context.Context, u SMTPUpdate) (SMTP, error) {
	if err := u.Normalize(); err != nil {
		return SMTP{}, err
	}
	updates := map[string]string{
		service.SettingKeySMTPHost:     u.Host,
		service.SettingKeySMTPPort:     strconv.Itoa(u.Port),
		service.SettingKeySMTPUsername: u.Username,
		service.SettingKeySMTPFrom:     u.From,
		service.SettingKeySMTPFromName: u.FromName,
		service.SettingKeySMTPUseTLS:   strconv.FormatBool(u.UseTLS),
	}
	if u.Password != nil {
		updates[service.SettingKeySMTPPassword] = *u.Password
	}
	stored, err := s.store.GatexSetSettingValues(ctx, updates)
	if err != nil {
		return SMTP{}, err
	}
	if stored != nil {
		return smtpOf(stored), nil
	}
	// The write went through but the read back did not: read again.
	return s.GetSMTP(ctx)
}
