//go:build integration

package gatex_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strconv"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sso"
)

const ssoTestIssuer = "https://portal.example.com/gatex/api/v1/gatex/sso"

func newSSOEnv(t *testing.T) *env {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	issuer, err := sso.New(sso.Config{Enabled: true, Issuer: ssoTestIssuer, SigningKey: pemKey,
		Audience: sso.DefaultAudience, TicketTTL: sso.DefaultTicketTTL})
	require.NoError(t, err)
	return newEnv(t, envOpts{opt: gatex.Options{SSO: issuer}})
}

// verifyTicket checks a ticket the way AIStack does: discovery, then the key
// of the JWKS named by the ticket's kid, RS256 only, issuer and audience.
func (e *env) verifyTicket(raw string) sso.Claims {
	e.t.Helper()
	d := e.do("GET", base+"/sso/.well-known/openid-configuration", "", nil)
	require.Equal(e.t, 200, d.Status, d.raw)
	var disc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	require.NoError(e.t, json.Unmarshal([]byte(d.raw), &disc))
	require.Equal(e.t, ssoTestIssuer, disc.Issuer)
	require.Equal(e.t, ssoTestIssuer+"/jwks", disc.JWKSURI)
	// RFC 8414 form (AIStack's federation module): /.well-known/openid-configuration + issuer path.
	rfc := e.do("GET", "/.well-known/openid-configuration/gatex/api/v1/gatex/sso", "", nil)
	require.Equal(e.t, 200, rfc.Status, rfc.raw)
	require.JSONEq(e.t, d.raw, rfc.raw)

	k := e.do("GET", base+"/sso/jwks", "", nil)
	require.Equal(e.t, 200, k.Status, k.raw)
	var set struct {
		Keys []sso.JWK `json:"keys"`
	}
	require.NoError(e.t, json.Unmarshal([]byte(k.raw), &set))

	var c sso.Claims
	_, err := jwt.ParseWithClaims(raw, &c, func(tok *jwt.Token) (any, error) {
		for _, key := range set.Keys {
			if key.Kid == tok.Header["kid"] {
				n, _ := base64.RawURLEncoding.DecodeString(key.N)
				ex, _ := base64.RawURLEncoding.DecodeString(key.E)
				return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(ex).Int64())}, nil
			}
		}
		return nil, jwt.ErrTokenUnverifiable
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(ssoTestIssuer), jwt.WithAudience(sso.DefaultAudience),
		jwt.WithExpirationRequired())
	require.NoError(e.t, err)
	return c
}

func TestSSOTicketForPlatformAdmin(t *testing.T) {
	e := newSSOEnv(t)
	s := e.admin()

	r := e.do("POST", base+"/team/sso/ticket", s.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var d struct {
		Token string `json:"token"`
	}
	r.into(t, &d)
	c := e.verifyTicket(d.Token)

	require.Equal(t, "platform_admin", c.Role)
	require.Equal(t, s.teamID, c.Team.ID)
	require.Equal(t, "root", c.Team.Code)
	require.Equal(t, adminEmail, c.Email)
	require.True(t, c.EmailVerified)
	var gatexUserID int64
	require.NoError(t, e.svcDB.QueryRow(`SELECT gatex_user_id FROM gatex_members WHERE id = $1`, s.memberID).Scan(&gatexUserID))
	require.Equal(t, strconv.FormatInt(gatexUserID, 10), c.Subject)
}

func TestSSOTicketRefusesTeamMembers(t *testing.T) {
	e := newSSOEnv(t)
	adm := e.admin()
	team := e.createTeam(adm, adm.teamID, "sso-team")
	for _, role := range []string{"team_admin", "team_member"} {
		m := e.createMember(adm, team, role+"@example.com", role)
		s := e.firstLogin(m)
		r := e.do("POST", base+"/team/sso/ticket", s.jwt, nil)
		require.Equal(t, 403, r.Status, "%s: %s", role, r.raw)
	}
	require.Equal(t, 401, e.do("POST", base+"/team/sso/ticket", "", nil).Status)
}

func TestSSORoutesAbsentWhenOff(t *testing.T) {
	e := newEnv(t, envOpts{})
	s := e.admin()
	require.Equal(t, 404, e.do("GET", base+"/sso/jwks", "", nil).Status)
	require.Equal(t, 404, e.do("GET", base+"/sso/.well-known/openid-configuration", "", nil).Status)
	require.Equal(t, 404, e.do("GET", "/.well-known/openid-configuration/gatex/api/v1/gatex/sso", "", nil).Status)
	require.Equal(t, 404, e.do("POST", base+"/team/sso/ticket", s.jwt, nil).Status)
}
