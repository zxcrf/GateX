package httpapi

import (
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/sso"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// registerSSO mounts the OpenID issuer (public) and the ticket endpoint (on
// the /team chain). Nothing is mounted when SSO is off.
//
// The provider metadata answers at both places relying parties look for it:
// issuer + /.well-known/openid-configuration (OpenID Connect Discovery) and
// /.well-known/openid-configuration + issuer path at the site root (RFC 8414
// form, which AIStack's federation module uses).
func (a *API) registerSSO(site, root, tm gin.IRouter) {
	if a.d.SSO == nil {
		return
	}
	// Plain JSON, not the response envelope: these are read by OIDC libraries.
	discovery := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, a.d.SSO.Discovery())
	}
	root.GET("/sso/.well-known/openid-configuration", discovery)
	if u, err := url.Parse(a.d.SSO.IssuerURL()); err == nil {
		site.GET("/.well-known/openid-configuration"+u.Path, discovery)
	}
	root.GET("/sso/jwks", func(c *gin.Context) {
		c.JSON(http.StatusOK, a.d.SSO.JWKS())
	})
	tm.POST("/sso/ticket", a.ssoTicket)
}

type ssoTicketResp struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ssoTicket signs a ticket for the caller in the team the session selected.
// The Portal asks for a new one after a team switch.
//
// Only platform administrators get one for now: the Portal shows AIStack to
// them alone, and a ticket makes AIStack create the user and its team.
func (a *API) ssoTicket(c *gin.Context) {
	sc := scopeOf(c)
	if !sc.Platform || sc.Detail == nil {
		failReason(c, http.StatusForbidden, ReasonForbidden, "single sign-on is only available to platform administrators")
		return
	}
	d := sc.Detail
	token, exp, err := a.d.SSO.Sign(sso.Subject{
		UserID: d.User.ID,
		Email:  d.User.Email,
		Name:   d.User.DisplayName,
		Role:   roleOf(sc),
		Team:   sso.Team{ID: d.Team.ID, Code: d.Team.Code, Name: d.Team.Name},
	}, time.Now())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, ssoTicketResp{Token: token, ExpiresAt: exp})
}

// roleOf is the caller's GateX role in the selected team.
func roleOf(sc Scope) string {
	if sc.Platform {
		return "platform_admin"
	}
	return sc.Detail.Member.Role
}
