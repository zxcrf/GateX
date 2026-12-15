package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type loginReq struct {
	Email                 string `json:"email" binding:"required,max=254"`
	Password              string `json:"password" binding:"required,max=1024"`
	TurnstileToken        string `json:"turnstile_token" binding:"max=4096"`
	TencentCaptchaTicket  string `json:"tencent_captcha_ticket" binding:"max=4096"`
	TencentCaptchaRandstr string `json:"tencent_captcha_randstr" binding:"max=4096"`
	// The built-in arithmetic CAPTCHA (gatex.login_captcha = math).
	CaptchaID     string `json:"captcha_id" binding:"max=128"`
	CaptchaAnswer string `json:"captcha_answer" binding:"max=16"`
	// The second factor, asked for here only under the shared sign-in.
	TOTPCode string `json:"totp_code" binding:"max=32"`
}

func (r loginReq) hasCaptcha() bool {
	return r.TurnstileToken != "" || r.TencentCaptchaTicket != "" || r.TencentCaptchaRandstr != ""
}

func (a *API) login(c *gin.Context) {
	var req loginReq
	if !bindJSON(c, &req) {
		return
	}
	ctx := c.Request.Context()
	// The trusted client IP: the one the session binding and the audit log use
	// (server.trusted_proxies / the forwarded-IP switch), never a raw header.
	ip, ok := clientIP(c)
	if !ok {
		return
	}
	info := a.d.Captcha.Info(ctx)

	// ChallengePassed is set only after a verifier accepted a proof. In math
	// mode every login carries the built-in CAPTCHA (spent here, before the
	// password is looked at, and not counted as a login failure); upstream's
	// Turnstile/Tencent fields are ignored then, and the failure-pressure
	// challenge is satisfied by it. Otherwise upstream's verifier is used, and
	// only when a provider is configured at all.
	passed := false
	if a.d.MathCaptcha != nil {
		if !a.verifyMathCaptcha(c, req.CaptchaID, req.CaptchaAnswer) {
			return
		}
		passed = true
	} else if info.Provider != "" && req.hasCaptcha() {
		proof := service.CaptchaProof{TurnstileToken: req.TurnstileToken, TencentTicket: req.TencentCaptchaTicket, TencentRandstr: req.TencentCaptchaRandstr}
		if err := a.d.Captcha.Verify(ctx, proof, ip); err != nil {
			response.ErrorFrom(c, err)
			c.Abort()
			return
		}
		passed = true
	}

	res, err := a.d.Auth.Login(ctx, authsvc.LoginInput{Email: req.Email, Password: req.Password, ClientIP: ip, ChallengePassed: passed,
		TOTPCode: strings.TrimSpace(req.TOTPCode)})
	if err != nil {
		if errors.Is(err, authsvc.ErrChallengeRequired) {
			a.challengeRequired(c, info)
			return
		}
		fail(c, err, nil)
		return
	}
	if res.Memberships == nil {
		res.Memberships = []authsvc.MembershipView{}
	}
	if res.Shared != nil {
		a.d.SharedSession.SetCookies(c.Writer, res.Shared)
	}
	response.Success(c, res)
}

// challengeRequired is the 403 body that tells the frontend to render a CAPTCHA.
func (a *API) challengeRequired(c *gin.Context, info CaptchaInfo) {
	m := MapError(authsvc.ErrChallengeRequired)
	provider := info.Provider
	if provider == "" {
		provider = "none"
	}
	meta := map[string]string{"challenge_required": "true", "provider": provider}
	data := gin.H{"challenge_required": true, "provider": provider}
	if info.SiteKey != "" {
		meta["site_key"] = info.SiteKey
		data["site_key"] = info.SiteKey
	}
	for k, v := range info.Extra {
		meta[k] = v
		data[k] = v
	}
	c.AbortWithStatusJSON(m.Status, response.Response{Code: m.Status, Message: m.Message, Reason: m.Reason, Metadata: meta, Data: data})
}

func (a *API) memberships(c *gin.Context) {
	ms, err := a.d.Auth.Memberships(c.Request.Context(), sessionToken(c))
	if err != nil {
		fail(c, err, nil)
		return
	}
	if ms == nil {
		ms = []authsvc.MembershipView{}
	}
	response.Success(c, ms)
}

type selectTeamReq struct {
	MemberID             int64  `json:"member_id" binding:"required,gt=0"`
	TOTPCode             string `json:"totp_code" binding:"max=32"`
	PreviousRefreshToken string `json:"previous_refresh_token" binding:"max=1024"`
}

type selectedMember struct {
	ID           int64  `json:"id"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	NativeUserID int64  `json:"native_user_id"`
}

type selectTeamResp struct {
	AccessToken  string           `json:"access_token"`
	RefreshToken string           `json:"refresh_token,omitempty"`
	ExpiresIn    int              `json:"expires_in,omitempty"`
	TokenType    string           `json:"token_type"`
	User         *dto.User        `json:"user"`
	Member       selectedMember   `json:"member"`
	Team         authsvc.TeamView `json:"team"`
}

func (a *API) selectTeam(c *gin.Context) {
	var req selectTeamReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Auth.SelectTeam(c.Request.Context(), sessionToken(c), authsvc.SelectTeamInput{
		MemberID: req.MemberID, TOTPCode: strings.TrimSpace(req.TOTPCode), PreviousRefreshToken: req.PreviousRefreshToken})
	if err != nil {
		fail(c, err, nil)
		return
	}
	m := res.Membership
	response.Success(c, selectTeamResp{
		AccessToken:  res.Tokens.AccessToken,
		RefreshToken: res.Tokens.RefreshToken,
		ExpiresIn:    res.Tokens.ExpiresIn,
		TokenType:    "Bearer",
		User:         dto.UserFromService(res.Native),
		Member:       selectedMember{ID: m.MemberID, Role: m.Role, Status: m.Status, NativeUserID: m.NativeUserID},
		Team:         m.Team,
	})
}

func (a *API) logout(c *gin.Context) {
	if m := a.d.SharedSession; m != nil {
		if err := m.Revoke(c.Request.Context(), m.RefreshToken(c.Request)); err != nil {
			fail(c, err, nil)
			return
		}
		m.ClearCookies(c.Writer)
		response.Success(c, gin.H{})
		return
	}
	if err := a.d.Auth.Logout(c.Request.Context(), sessionToken(c)); err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{})
}

// refreshShared renews the sign-in shared with AIStack. A refusal leaves the
// cookies alone: AIStack's page may just have replaced them.
func (a *API) refreshShared(c *gin.Context) {
	m := a.d.SharedSession
	t, err := m.Refresh(c.Request.Context(), m.RefreshToken(c.Request))
	if errors.Is(err, sharedsession.ErrInvalid) {
		err = authsvc.ErrSessionInvalid
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	m.SetCookies(c.Writer, t)
	response.Success(c, gin.H{})
}

type changePasswordReq struct {
	Old string `json:"old" binding:"required,max=1024"`
	New string `json:"new" binding:"required,max=1024"`
}

func (a *API) changePassword(c *gin.Context) {
	var req changePasswordReq
	if !bindJSON(c, &req) {
		return
	}
	if err := a.d.Auth.ChangePassword(c.Request.Context(), sessionToken(c), req.Old, req.New); err != nil {
		fail(c, err, nil)
		return
	}
	if a.d.SharedSession != nil { // it ended every sign-in, this one too
		t, err := a.d.Auth.ReissueShared(c.Request.Context(), sessionToken(c))
		if err != nil {
			fail(c, err, nil)
			return
		}
		a.d.SharedSession.SetCookies(c.Writer, t)
	}
	response.Success(c, gin.H{})
}

func (a *API) me(c *gin.Context) {
	p, err := a.d.Auth.Me(c.Request.Context(), sessionToken(c))
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, p)
}

type updateMeReq struct {
	DisplayName string `json:"display_name" binding:"required,max=100"`
}

func (a *API) updateMe(c *gin.Context) {
	var req updateMeReq
	if !bindJSON(c, &req) {
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid display_name")
		return
	}
	p, err := a.d.Auth.UpdateMe(c.Request.Context(), sessionToken(c), name)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, p)
}
