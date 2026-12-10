// Package sso makes GateX an OpenID Connect issuer for the applications the
// Portal embeds (AIStack first). It publishes a discovery document and a JWKS,
// and signs short-lived RS256 tickets for the caller's current team.
//
// The receiving side validates a ticket with nothing but the discovery
// document: iss must equal the configured issuer, aud the configured audience,
// and the key is the one in the JWKS whose kid the ticket names. AIStack's
// federation module does exactly this for a Bearer token and creates or
// refreshes the local user from the claims, so no database is shared.
//
// Configuration (config.yaml gatex.sso.*, or the env GATEX_SSO_*):
//
//	enabled      false by default; off, no route answers and nothing is signed
//	issuer       public URL that ends with /api/v1/gatex/sso, e.g.
//	             https://example.com/gatex/api/v1/gatex/sso; the receiver
//	             fetches issuer + /.well-known/openid-configuration
//	signing_key  RSA private key, PEM (PKCS#1 or PKCS#8), at least 2048 bits;
//	             every replica must have the same one
//	audience     aud of the tickets, default "aistack"
//	ticket_ttl   lifetime of a ticket, default 5m, between 1m and 1h
package sso

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/spf13/viper"
)

// Path is where the issuer's routes are mounted, under /api/v1 (and under the
// context path, which the server also routes to the API).
const Path = "/api/v1/gatex/sso"

const (
	DefaultAudience  = "aistack"
	DefaultTicketTTL = 5 * time.Minute
	minTicketTTL     = time.Minute
	maxTicketTTL     = time.Hour
	minKeyBits       = 2048
)

// Config is gatex.sso.
type Config struct {
	Enabled    bool
	Issuer     string
	SigningKey string
	Audience   string
	TicketTTL  time.Duration
}

// LoadConfig reads gatex.sso.* from v.
func LoadConfig(v *viper.Viper) (Config, error) {
	c := Config{
		Enabled:    v.GetBool("gatex.sso.enabled"),
		Issuer:     strings.TrimSpace(v.GetString("gatex.sso.issuer")),
		SigningKey: strings.TrimSpace(v.GetString("gatex.sso.signing_key")),
		Audience:   strings.TrimSpace(v.GetString("gatex.sso.audience")),
		TicketTTL:  DefaultTicketTTL,
	}
	if c.Audience == "" {
		c.Audience = DefaultAudience
	}
	if raw := strings.TrimSpace(v.GetString("gatex.sso.ticket_ttl")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("gatex.sso.ticket_ttl: %w", err)
		}
		c.TicketTTL = d
	}
	return c, nil
}

// Issuer signs tickets. A nil *Issuer means SSO is off.
type Issuer struct {
	issuer   string
	audience string
	ttl      time.Duration
	key      *rsa.PrivateKey
	kid      string
}

// New checks c and returns nil, nil when SSO is off.
func New(c Config) (*Issuer, error) {
	if !c.Enabled {
		return nil, nil
	}
	issuer := strings.TrimRight(c.Issuer, "/")
	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("gatex.sso.issuer must be an absolute http(s) URL without credentials, query or fragment")
	}
	if !strings.HasSuffix(u.Path, Path) {
		return nil, fmt.Errorf("gatex.sso.issuer must end with %s", Path)
	}
	if c.Audience == "" {
		return nil, errors.New("gatex.sso.audience is empty")
	}
	if c.TicketTTL < minTicketTTL || c.TicketTTL > maxTicketTTL {
		return nil, fmt.Errorf("gatex.sso.ticket_ttl must be between %s and %s", minTicketTTL, maxTicketTTL)
	}
	key, err := parseKey(c.SigningKey)
	if err != nil {
		return nil, fmt.Errorf("gatex.sso.signing_key: %w", err)
	}
	return &Issuer{issuer: issuer, audience: c.Audience, ttl: c.TicketTTL, key: key, kid: keyID(&key.PublicKey)}, nil
}

func parseKey(raw string) (*rsa.PrivateKey, error) {
	if raw == "" {
		return nil, errors.New("not set")
	}
	// Environment variables often carry the PEM with literal \n.
	raw = strings.ReplaceAll(raw, `\n`, "\n")
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, errors.New("not a PEM block")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else {
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("not an RSA private key (PKCS#1 or PKCS#8)")
		}
		k, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("not an RSA private key")
		}
		key = k
	}
	if key.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("RSA key has %d bits, at least %d are required", key.N.BitLen(), minKeyBits)
	}
	return key, nil
}

// keyID is the RFC 7638 thumbprint of the public key, so the kid changes
// exactly when the key does.
func keyID(pub *rsa.PublicKey) string {
	e := b64(big.NewInt(int64(pub.E)).Bytes())
	n := b64(pub.N.Bytes())
	sum := sha256.Sum256([]byte(`{"e":"` + e + `","kty":"RSA","n":"` + n + `"}`))
	return b64(sum[:])
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// IssuerURL is the configured issuer.
func (i *Issuer) IssuerURL() string { return i.issuer }

// Discovery is the OpenID Provider metadata. Only what a relying party that
// validates Bearer tokens needs is real; GateX has no authorization endpoint.
func (i *Issuer) Discovery() map[string]any {
	return map[string]any{
		"issuer":                                i.issuer,
		"jwks_uri":                              i.issuer + "/jwks",
		"response_types_supported":              []string{"id_token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"claims_supported": []string{"sub", "email", "email_verified", "name", "role", "team",
			"iss", "aud", "exp", "iat", "jti"},
	}
}

// JWK is one public key of the JWKS.
type JWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKS is the key set the receiver verifies tickets with.
func (i *Issuer) JWKS() map[string][]JWK {
	pub := &i.key.PublicKey
	return map[string][]JWK{"keys": {{
		Kty: "RSA", Use: "sig", Alg: "RS256", Kid: i.kid,
		N: b64(pub.N.Bytes()), E: b64(big.NewInt(int64(pub.E)).Bytes()),
	}}}
}

// Team is the team the ticket is for.
type Team struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// Subject is who the ticket is for.
type Subject struct {
	UserID int64 // GateX user (the human), the same in every team
	Email  string
	Name   string
	// Role is the caller's GateX role in this team: platform_admin,
	// team_admin or team_member. The receiver maps platform_admin to its own
	// platform administrator.
	Role string
	Team Team
}

// Claims of a ticket.
type Claims struct {
	jwt.RegisteredClaims
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name,omitempty"`
	Role          string `json:"role"`
	Team          Team   `json:"team"`
}

// Sign issues a ticket for s, valid from now for the configured TTL.
func (i *Issuer) Sign(s Subject, now time.Time) (string, time.Time, error) {
	if s.UserID <= 0 || s.Role == "" || s.Team.ID <= 0 {
		return "", time.Time{}, errors.New("sso: incomplete subject")
	}
	now = now.UTC().Truncate(time.Second)
	exp := now.Add(i.ttl)
	c := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    i.issuer,
			Subject:   fmt.Sprintf("%d", s.UserID),
			Audience:  jwt.ClaimStrings{i.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
		Email: s.Email,
		// GateX accounts are created by administrators with the address the
		// person signs in with; the receiver may link by verified email.
		EmailVerified: s.Email != "",
		Name:          s.Name,
		Role:          s.Role,
		Team:          s.Team,
	}
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	t.Header["kid"] = i.kid
	signed, err := t.SignedString(i.key)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}
