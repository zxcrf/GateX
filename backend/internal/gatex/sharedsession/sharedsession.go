// Package sharedsession is the sign-in GateX and AIStack share when they use one
// database and one host name: whoever signs a person in writes the same two
// cookies, and both read them.
//
// The format is AIStack's (its modules/auth): an HS256 access token whose
// subject is users.id, in one HttpOnly cookie, and a single-use refresh token,
// kept as a SHA-256 hash in auth_refresh_tokens, in another. So AIStack needs no
// change to accept a sign-in made here, nor GateX to accept one made there.
//
// Configuration (config.yaml gatex.shared_session.*, or the env
// GATEX_SHARED_SESSION_*); every value must be AIStack's own auth.* value:
//
//	enabled              false by default
//	signing_key          AIStack's auth.signing_key
//	issuer               default "token-nexus"
//	access_ttl           default 15m
//	refresh_ttl          default 720h
//	cookie_name          default "token_nexus_access"
//	refresh_cookie_name  default "token_nexus_refresh"
//	cookie_secure        default true; false only for plain-HTTP development
package sharedsession

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/spf13/viper"
)

const (
	DefaultIssuer        = "token-nexus"
	DefaultAccessTTL     = 15 * time.Minute
	DefaultRefreshTTL    = 720 * time.Hour
	DefaultAccessCookie  = "token_nexus_access"
	DefaultRefreshCookie = "token_nexus_refresh"
	minKeyBytes          = 32
	// refreshGrace is how long a refresh token still works after GateX renewed
	// with it: AIStack's page in the same browser may be renewing at that moment
	// with the same cookie, and AIStack signs the browser out when that fails.
	refreshGrace = 30 * time.Second
)

// ErrInvalid: no such sign-in, or it is over.
var ErrInvalid = errors.New("sharedsession: not signed in")

// Config is gatex.shared_session.
type Config struct {
	Enabled       bool
	SigningKey    string
	Issuer        string
	AccessTTL     time.Duration
	RefreshTTL    time.Duration
	AccessCookie  string
	RefreshCookie string
	CookieSecure  bool
}

// LoadConfig reads gatex.shared_session.* from v.
func LoadConfig(v *viper.Viper) (Config, error) {
	const p = "gatex.shared_session."
	str := func(key, def string) string {
		if s := strings.TrimSpace(v.GetString(p + key)); s != "" {
			return s
		}
		return def
	}
	dur := func(key string, def time.Duration) (time.Duration, error) {
		raw := str(key, "")
		if raw == "" {
			return def, nil
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("%s%s: %w", p, key, err)
		}
		return d, nil
	}
	c := Config{
		Enabled:       v.GetBool(p + "enabled"),
		SigningKey:    str("signing_key", ""),
		Issuer:        str("issuer", DefaultIssuer),
		AccessCookie:  str("cookie_name", DefaultAccessCookie),
		RefreshCookie: str("refresh_cookie_name", DefaultRefreshCookie),
		CookieSecure:  !strings.EqualFold(str("cookie_secure", "true"), "false"),
	}
	var err error
	if c.AccessTTL, err = dur("access_ttl", DefaultAccessTTL); err != nil {
		return Config{}, err
	}
	if c.RefreshTTL, err = dur("refresh_ttl", DefaultRefreshTTL); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validate() error {
	switch {
	case len(c.SigningKey) < minKeyBytes:
		return fmt.Errorf("gatex.shared_session.signing_key must have at least %d bytes (AIStack's auth.signing_key)", minKeyBytes)
	case c.Issuer == "", c.AccessCookie == "", c.RefreshCookie == "", c.AccessCookie == c.RefreshCookie:
		return errors.New("gatex.shared_session: issuer, cookie_name and refresh_cookie_name must be set and differ")
	case c.AccessTTL < time.Minute || c.AccessTTL > 24*time.Hour:
		return errors.New("gatex.shared_session.access_ttl must be between 1m and 24h")
	case c.RefreshTTL < c.AccessTTL:
		return errors.New("gatex.shared_session.refresh_ttl must not be shorter than access_ttl")
	}
	return nil
}

// Tokens is one sign-in as the browser holds it.
type Tokens struct {
	Access           string
	AccessExpiresAt  time.Time
	Refresh          string
	RefreshExpiresAt time.Time
}

// Manager issues and reads shared sign-ins. A nil *Manager means the feature is off.
type Manager struct {
	c  Config
	db *sql.DB
}

// New checks c and that the database is the shared one. It returns nil, nil
// when the feature is off.
func New(ctx context.Context, c Config, db *sql.DB) (*Manager, error) {
	if !c.Enabled {
		return nil, nil
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	var ok bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('auth_refresh_tokens') IS NOT NULL`).Scan(&ok); err != nil {
		return nil, fmt.Errorf("gatex.shared_session: %w", err)
	}
	if !ok {
		return nil, errors.New("gatex.shared_session is on, but this is not AIStack's database (no auth_refresh_tokens)")
	}
	// Fails here, not at someone's login, when the role may not write the table.
	for _, p := range []string{"SELECT", "INSERT", "UPDATE"} {
		if err := db.QueryRowContext(ctx, `SELECT has_table_privilege('auth_refresh_tokens', $1)`, p).Scan(&ok); err != nil {
			return nil, fmt.Errorf("gatex.shared_session: %w", err)
		}
		if !ok {
			return nil, fmt.Errorf("gatex.shared_session: the database role may not %s auth_refresh_tokens", p)
		}
	}
	return &Manager{c: c, db: db}, nil
}

type claims struct {
	jwt.RegisteredClaims
	AMR []string `json:"amr,omitempty"`
}

// execer is *sql.DB or *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (m *Manager) issue(ctx context.Context, x execer, user uuid.UUID, amr string) (*Tokens, error) {
	now := time.Now().UTC()
	t := &Tokens{AccessExpiresAt: now.Add(m.c.AccessTTL), RefreshExpiresAt: now.Add(m.c.RefreshTTL)}
	var err error
	t.Access, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims{AMR: []string{amr}, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: m.c.Issuer, Subject: user.String(), IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(t.AccessExpiresAt),
	}}).SignedString([]byte(m.c.SigningKey))
	if err != nil {
		return nil, fmt.Errorf("sharedsession: sign: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("sharedsession: random: %w", err)
	}
	t.Refresh = base64.RawURLEncoding.EncodeToString(raw)
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("sharedsession: id: %w", err)
	}
	if _, err := x.ExecContext(ctx, `INSERT INTO auth_refresh_tokens (id, user_id, token_hash, auth_source, expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'local', $4, $5, $5)`, id, user, hash(t.Refresh), t.RefreshExpiresAt, now); err != nil {
		return nil, fmt.Errorf("sharedsession: store: %w", err)
	}
	return t, nil
}

func hash(refresh string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(refresh)))
	return sum[:]
}

// Issue signs in the person with this GateX number.
func (m *Manager) Issue(ctx context.Context, gatexUserID int64) (*Tokens, error) {
	var user uuid.UUID
	err := m.db.QueryRowContext(ctx, `SELECT id FROM users WHERE gatex_id = $1 AND status = 'active' AND deleted_at IS NULL`, gatexUserID).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("sharedsession: load person: %w", err)
	}
	return m.issue(ctx, m.db, user, "pwd")
}

// Person returns the GateX number of the person an access token names.
func (m *Manager) Person(ctx context.Context, access string) (int64, error) {
	var c claims
	if _, err := jwt.ParseWithClaims(access, &c, func(*jwt.Token) (any, error) { return []byte(m.c.SigningKey), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(m.c.Issuer), jwt.WithExpirationRequired()); err != nil {
		return 0, ErrInvalid
	}
	user, err := uuid.Parse(c.Subject)
	if err != nil {
		return 0, ErrInvalid
	}
	var id int64
	err = m.db.QueryRowContext(ctx, `SELECT gatex_id FROM users WHERE id = $1 AND status = 'active' AND deleted_at IS NULL`, user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrInvalid
	}
	if err != nil {
		return 0, fmt.Errorf("sharedsession: load person: %w", err)
	}
	return id, nil
}

// Refresh exchanges a refresh token for a new sign-in. The old one ends after
// refreshGrace.
func (m *Manager) Refresh(ctx context.Context, refresh string) (*Tokens, error) {
	if refresh == "" {
		return nil, ErrInvalid
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("sharedsession: refresh: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id, user uuid.UUID
	err = tx.QueryRowContext(ctx, `SELECT t.id, t.user_id FROM auth_refresh_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND t.expires_at > now() AND u.status = 'active' AND u.deleted_at IS NULL
		FOR UPDATE OF t`, hash(refresh)).Scan(&id, &user)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("sharedsession: refresh: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_refresh_tokens SET expires_at = LEAST(expires_at, now() + make_interval(secs => $2)), updated_at = now()
		WHERE id = $1`, id, refreshGrace.Seconds()); err != nil {
		return nil, fmt.Errorf("sharedsession: refresh: %w", err)
	}
	t, err := m.issue(ctx, tx, user, "refresh")
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("sharedsession: refresh: %w", err)
	}
	return t, nil
}

// Revoke ends the sign-in a refresh token belongs to. Unknown tokens succeed.
func (m *Manager) Revoke(ctx context.Context, refresh string) error {
	if refresh == "" {
		return nil
	}
	if _, err := m.db.ExecContext(ctx, `UPDATE auth_refresh_tokens SET revoked_at = now(), updated_at = now()
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash(refresh)); err != nil {
		return fmt.Errorf("sharedsession: revoke: %w", err)
	}
	return nil
}

// RevokeUser ends every sign-in of a person, in GateX and in AIStack. Access
// tokens already issued live on until they expire, unless the person is disabled.
func (m *Manager) RevokeUser(ctx context.Context, gatexUserID int64) error {
	if _, err := m.db.ExecContext(ctx, `UPDATE auth_refresh_tokens SET revoked_at = now(), updated_at = now()
		WHERE user_id = (SELECT id FROM users WHERE gatex_id = $1) AND revoked_at IS NULL`, gatexUserID); err != nil {
		return fmt.Errorf("sharedsession: revoke person: %w", err)
	}
	return nil
}

// RevokeMember is RevokeUser for the person with this GateX membership: the
// sign-in is the person's, not one team's.
func (m *Manager) RevokeMember(ctx context.Context, memberID int64) error {
	if _, err := m.db.ExecContext(ctx, `UPDATE auth_refresh_tokens SET revoked_at = now(), updated_at = now()
		WHERE user_id = (SELECT user_id FROM team_memberships WHERE gatex_id = $1) AND revoked_at IS NULL`, memberID); err != nil {
		return fmt.Errorf("sharedsession: revoke member: %w", err)
	}
	return nil
}

func cookie(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// Access reads the access token of a request ("" without one).
func (m *Manager) Access(r *http.Request) string { return cookie(r, m.c.AccessCookie) }

// RefreshToken reads the refresh token of a request ("" without one).
func (m *Manager) RefreshToken(r *http.Request) string { return cookie(r, m.c.RefreshCookie) }

func (m *Manager) set(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: m.c.CookieSecure, SameSite: http.SameSiteLaxMode})
}

// SetCookies stores a sign-in in the browser.
func (m *Manager) SetCookies(w http.ResponseWriter, t *Tokens) {
	m.set(w, m.c.AccessCookie, t.Access, int(time.Until(t.AccessExpiresAt).Seconds()))
	m.set(w, m.c.RefreshCookie, t.Refresh, int(time.Until(t.RefreshExpiresAt).Seconds()))
}

// ClearCookies signs the browser out.
func (m *Manager) ClearCookies(w http.ResponseWriter) {
	m.set(w, m.c.AccessCookie, "", -1)
	m.set(w, m.c.RefreshCookie, "", -1)
}
