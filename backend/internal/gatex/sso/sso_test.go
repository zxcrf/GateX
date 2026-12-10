package sso

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/spf13/viper"
)

const testIssuer = "https://portal.example.com/gatex/api/v1/gatex/sso"

func testKeyPEM(t *testing.T, bits int, pkcs8 bool) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	if pkcs8 {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func testIssuerFor(t *testing.T) *Issuer {
	t.Helper()
	i, err := New(Config{Enabled: true, Issuer: testIssuer + "/", SigningKey: testKeyPEM(t, 2048, false),
		Audience: DefaultAudience, TicketTTL: DefaultTicketTTL})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestNewOffReturnsNil(t *testing.T) {
	i, err := New(Config{})
	if err != nil || i != nil {
		t.Fatalf("New(off) = %v, %v", i, err)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	key := testKeyPEM(t, 2048, true)
	base := Config{Enabled: true, Issuer: testIssuer, SigningKey: key, Audience: "aistack", TicketTTL: DefaultTicketTTL}
	cases := map[string]func(c *Config){
		"relative issuer":   func(c *Config) { c.Issuer = "/api/v1/gatex/sso" },
		"wrong issuer path": func(c *Config) { c.Issuer = "https://portal.example.com/sso" },
		"issuer query":      func(c *Config) { c.Issuer = testIssuer + "?a=1" },
		"no key":            func(c *Config) { c.SigningKey = "" },
		"not pem":           func(c *Config) { c.SigningKey = "secret" },
		"short key":         func(c *Config) { c.SigningKey = testKeyPEM(t, 1024, false) },
		"ttl too short":     func(c *Config) { c.TicketTTL = time.Second },
		"ttl too long":      func(c *Config) { c.TicketTTL = 2 * time.Hour },
		"no audience":       func(c *Config) { c.Audience = "" },
	}
	for name, mutate := range cases {
		c := base
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: New accepted %+v", name, c)
		}
	}
	if _, err := New(base); err != nil {
		t.Fatalf("PKCS#8 key refused: %v", err)
	}
}

func TestLoadConfigEscapedNewlines(t *testing.T) {
	v := viper.New()
	v.Set("gatex.sso.enabled", true)
	v.Set("gatex.sso.issuer", testIssuer)
	v.Set("gatex.sso.signing_key", strings.ReplaceAll(testKeyPEM(t, 2048, false), "\n", `\n`))
	v.Set("gatex.sso.ticket_ttl", "2m")
	c, err := LoadConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	if c.Audience != DefaultAudience || c.TicketTTL != 2*time.Minute {
		t.Fatalf("defaults: %+v", c)
	}
	if _, err := New(c); err != nil {
		t.Fatalf("New: %v", err)
	}
}

func TestDiscoveryAndJWKS(t *testing.T) {
	i := testIssuerFor(t)
	d := i.Discovery()
	if d["issuer"] != testIssuer || d["jwks_uri"] != testIssuer+"/jwks" {
		t.Fatalf("discovery: %v", d)
	}
	keys := i.JWKS()["keys"]
	if len(keys) != 1 || keys[0].Kid == "" || keys[0].Alg != "RS256" || keys[0].Use != "sig" {
		t.Fatalf("jwks: %+v", keys)
	}
}

// publicKeyFromJWK rebuilds the key the way a relying party does.
func publicKeyFromJWK(t *testing.T, k JWK) *rsa.PublicKey {
	t.Helper()
	n, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		t.Fatal(err)
	}
	e, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		t.Fatal(err)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
}

func TestSignVerifiesWithPublishedKey(t *testing.T) {
	i := testIssuerFor(t)
	jwk := i.JWKS()["keys"][0]
	now := time.Now()
	raw, exp, err := i.Sign(Subject{UserID: 42, Email: "a@example.com", Name: "A", Role: "platform_admin",
		Team: Team{ID: 7, Code: "root", Name: "Root"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := exp.Sub(now.UTC().Truncate(time.Second)); got != DefaultTicketTTL {
		t.Fatalf("ttl = %s", got)
	}
	var c Claims
	tok, err := jwt.ParseWithClaims(raw, &c, func(tok *jwt.Token) (any, error) {
		if tok.Header["kid"] != jwk.Kid {
			t.Fatalf("kid = %v, want %s", tok.Header["kid"], jwk.Kid)
		}
		return publicKeyFromJWK(t, jwk), nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(testIssuer), jwt.WithAudience(DefaultAudience),
		jwt.WithExpirationRequired())
	if err != nil || !tok.Valid {
		t.Fatalf("verify: %v", err)
	}
	if c.Subject != "42" || c.Email != "a@example.com" || !c.EmailVerified || c.Role != "platform_admin" ||
		c.Team != (Team{ID: 7, Code: "root", Name: "Root"}) || c.ID == "" {
		t.Fatalf("claims: %+v", c)
	}
}

func TestSignRefusesIncompleteSubject(t *testing.T) {
	i := testIssuerFor(t)
	for _, s := range []Subject{
		{Role: "member", Team: Team{ID: 1}},
		{UserID: 1, Team: Team{ID: 1}},
		{UserID: 1, Role: "member"},
	} {
		if _, _, err := i.Sign(s, time.Now()); err == nil {
			t.Errorf("Sign(%+v) succeeded", s)
		}
	}
}
