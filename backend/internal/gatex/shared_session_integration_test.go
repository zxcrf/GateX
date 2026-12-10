//go:build integration

package gatex_test

import (
	"crypto/sha256"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// aistackUser reads an access token as AIStack's modules/auth does (HS256,
// issuer, expiry, subject = users.id) and returns that user's e-mail.
func (e *env) aistackUser(access string) string {
	e.t.Helper()
	var c jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(access, &c, func(*jwt.Token) (any, error) { return []byte(aistackKey), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("token-nexus"), jwt.WithExpirationRequired())
	require.NoError(e.t, err)
	var email string
	require.NoError(e.t, e.db.QueryRow(`SELECT email FROM users WHERE id = $1`, c.Subject).Scan(&email))
	return email
}

// aistackLogin is the access token AIStack would put in its cookie.
func (e *env) aistackLogin(email string, key string, exp time.Duration) []*http.Cookie {
	e.t.Helper()
	var id string
	require.NoError(e.t, e.db.QueryRow(`SELECT id FROM users WHERE email = $1`, email).Scan(&id))
	now := time.Now()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": "token-nexus", "sub": id, "iat": now.Unix(),
		"nbf": now.Add(-time.Hour).Unix(), "exp": now.Add(exp).Unix(), "amr": []string{"pwd"}}).SignedString([]byte(key))
	require.NoError(e.t, err)
	return []*http.Cookie{{Name: sharedsession.DefaultAccessCookie, Value: raw}}
}

func cookieNamed(cs []*http.Cookie, name string) *http.Cookie {
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// A login in GateX is one in AIStack, and the other way round.
func TestSharedSession(t *testing.T) {
	e := newEnv(t, envOpts{shared: true})
	s := e.admin()
	require.Equal(t, authsvc.SharedSessionToken, s.gxs)
	require.Equal(t, "gxm_"+strconv.FormatInt(s.memberID, 10), s.jwt)
	require.Empty(t, s.refresh)
	cs := e.jar[s.jwt]
	access, refresh := cookieNamed(cs, "token_nexus_access"), cookieNamed(cs, "token_nexus_refresh")
	require.NotNil(t, access)
	require.NotNil(t, refresh)
	for _, c := range cs {
		require.True(t, c.HttpOnly && c.Secure)
		require.Equal(t, "/", c.Path)
		require.Equal(t, http.SameSiteLaxMode, c.SameSite)
	}
	require.Equal(t, adminEmail, e.aistackUser(access.Value))
	sum := sha256.Sum256([]byte(refresh.Value))
	require.Equal(t, 1, e.count(`SELECT count(*) FROM auth_refresh_tokens WHERE token_hash = $1 AND revoked_at IS NULL`, sum[:]),
		"AIStack can renew it")

	// GateX's pages, upstream's routes and the admin routes all take it.
	require.Equal(t, 200, e.do("GET", base+"/team/context", s.jwt, nil).Status)
	st, id := e.whoami(s.jwt)
	require.Equal(t, 200, st)
	require.Equal(t, s.native, id)
	require.Equal(t, 200, e.do("GET", "/api/v1/admin/ping", s.jwt, nil).Status)

	// The header alone, or the cookie alone, opens nothing.
	saved := e.jar
	e.jar = map[string][]*http.Cookie{}
	require.Equal(t, 401, e.do("GET", base+"/team/context", s.jwt, nil).Status)
	require.Equal(t, 401, e.do("GET", base+"/auth/me", s.gxs, nil).Status)
	with := func(list []*http.Cookie) opt {
		return func(r *http.Request) {
			for _, c := range list {
				r.AddCookie(c)
			}
		}
	}
	require.Equal(t, 401, e.do("GET", base+"/team/context", "", nil, with(cs)).Status)
	require.Equal(t, 401, e.do("GET", base+"/auth/me", "", nil, with(cs)).Status)
	require.Equal(t, 401, e.do("POST", base+"/auth/logout", "", nil, with(cs)).Status)

	// A sign-in made in AIStack.
	require.Equal(t, 200, e.do("GET", base+"/team/context", s.jwt, nil, with(e.aistackLogin(adminEmail, aistackKey, time.Minute))).Status)
	r := e.do("GET", base+"/auth/me", s.gxs, nil, with(e.aistackLogin(adminEmail, aistackKey, time.Minute)))
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, adminEmail, r.field(t, "email"))
	require.Equal(t, 401, e.do("GET", base+"/team/context", s.jwt, nil, with(e.aistackLogin(adminEmail, aistackKey, -time.Minute))).Status, "expired")
	require.Equal(t, 401, e.do("GET", base+"/team/context", s.jwt, nil, with(e.aistackLogin(adminEmail, "another-key-another-key-another-key", time.Minute))).Status, "another key")
	e.jar = saved

	// Upstream's own access tokens are over.
	u, err := e.users.GetByID(t.Context(), s.native)
	require.NoError(t, err)
	pair, err := e.auth.GenerateTokenPair(t.Context(), u, "some-family")
	require.NoError(t, err)
	st, _ = e.whoami(pair.AccessToken)
	require.Equal(t, 401, st)
	_, err = e.auth.RefreshTokenPair(t.Context(), pair.RefreshToken)
	require.ErrorIs(t, err, service.ErrRefreshTokenInvalid, "or a browser signed in before the switch never gets to the sign-in page")
}

// A membership id is no secret: it only works with its owner's sign-in.
func TestSharedSessionMembershipIsTheCallers(t *testing.T) {
	e := newEnv(t, envOpts{shared: true})
	adm := e.admin()
	team := e.createTeam(adm, adm.teamID, "shared-team")
	m := e.createMember(adm, team, "shared-ta@example.com", "team_admin")
	s := e.firstLogin(m)
	require.Equal(t, 200, e.do("GET", base+"/team/context", s.jwt, nil).Status)

	e.jar[adm.jwt], e.jar[s.jwt] = e.jar[s.jwt], e.jar[adm.jwt]
	require.Equal(t, 401, e.do("GET", base+"/team/context", adm.jwt, nil).Status, "a member with the administrator's membership id")
	require.Equal(t, 401, e.do("GET", "/api/v1/admin/ping", adm.jwt, nil).Status)
	require.Equal(t, 401, e.do("GET", base+"/team/context", s.jwt, nil).Status)
	e.jar[adm.jwt], e.jar[s.jwt] = e.jar[s.jwt], e.jar[adm.jwt]

	for _, bad := range []string{"gxm_0", "gxm_-1", "gxm_x", "gxm_"} {
		e.jar[bad] = e.jar[s.jwt]
		require.Equal(t, 401, e.do("GET", base+"/team/context", bad, nil).Status, bad)
	}

	// Disabled, in AIStack or here: out at once, although the token is good.
	_, err := e.db.Exec(`UPDATE users SET status = 'disabled' WHERE email = 'shared-ta@example.com'`)
	require.NoError(t, err)
	require.Equal(t, 401, e.do("GET", base+"/team/context", s.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", base+"/team/context", adm.jwt, nil).Status)
}

func TestSharedSessionRefreshLogoutPassword(t *testing.T) {
	e := newEnv(t, envOpts{shared: true})
	adm := e.admin()
	team := e.createTeam(adm, adm.teamID, "shared-pw")
	m := e.createMember(adm, team, "shared-pw@example.com", "team_member")
	s := e.firstLogin(m)
	first := e.jar[s.jwt]
	active := func() int {
		return e.count(`SELECT count(*) FROM auth_refresh_tokens t JOIN users u ON u.id = t.user_id
			WHERE u.email = 'shared-pw@example.com' AND t.revoked_at IS NULL AND t.expires_at > now() + interval '1 minute'`)
	}
	e.jar[s.gxs] = first

	// Renewing: new cookies, and the old refresh token stays good for a moment
	// (AIStack's page may be renewing with it right now), but not for long.
	before := active()
	require.Equal(t, 200, e.do("POST", base+"/auth/refresh", s.gxs, nil).Status)
	second := e.jar[s.gxs]
	require.NotEqual(t, cookieNamed(first, "token_nexus_refresh").Value, cookieNamed(second, "token_nexus_refresh").Value)
	require.Equal(t, before, active())
	e.jar[s.gxs] = first
	require.Equal(t, 200, e.do("POST", base+"/auth/refresh", s.gxs, nil).Status, "within the grace")
	_, err := e.db.Exec(`UPDATE auth_refresh_tokens SET expires_at = now() - interval '1 second' WHERE expires_at < now() + interval '1 minute'`)
	require.NoError(t, err)
	e.jar[s.gxs] = first
	r := e.do("POST", base+"/auth/refresh", s.gxs, nil)
	require.Equal(t, 401, r.Status, "after it")
	require.Empty(t, r.Header.Values("Set-Cookie"), "a refusal leaves the cookies alone")

	// A new password ends every sign-in, and the caller keeps one.
	e.jar[s.gxs] = second
	r = e.do("POST", base+"/auth/change-password", s.gxs, gin.H{"old": goodPW, "new": "another-horse-22"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 1, active())
	third := e.jar[s.gxs]
	e.jar[s.gxs] = second
	require.Equal(t, 401, e.do("POST", base+"/auth/refresh", s.gxs, nil).Status)

	// Logout.
	e.jar[s.gxs] = third
	r = e.do("POST", base+"/auth/logout", s.gxs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 0, active())
	for _, c := range e.jar[s.gxs] {
		require.Less(t, c.MaxAge, 0, c.Name)
	}

	// Forced out by an administrator.
	require.Equal(t, 200, e.login("shared-pw@example.com", "another-horse-22").Status)
	require.Equal(t, 1, active())
	r = e.do("POST", base+"/team/members/"+strconv.FormatInt(s.memberID, 10)+"/force-logout", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 0, active())
}

// A second factor is asked for at login: that sign-in opens AIStack too.
func TestSharedSessionTOTP(t *testing.T) {
	e := newEnv(t, envOpts{shared: true})
	e.totp.set(e.adminNative())
	n := e.count(`SELECT count(*) FROM auth_refresh_tokens`)
	r := e.login(adminEmail, adminPW)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "TOTP_REQUIRED", r.Reason)
	require.Empty(t, r.Header.Values("Set-Cookie"))
	body := gin.H{"email": adminEmail, "password": adminPW, "totp_code": "000000"}
	require.Equal(t, "TOTP_INVALID", e.do("POST", base+"/auth/login", "", body).Reason)
	require.Equal(t, n, e.count(`SELECT count(*) FROM auth_refresh_tokens`))
	body["totp_code"] = totpCode
	require.Equal(t, 200, e.do("POST", base+"/auth/login", "", body).Status)
	require.NotEqual(t, "TOTP_REQUIRED", e.login("admin@aistack.gatex", "wrong-password-1").Reason, "only after the password")
}
