package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

func (a *API) teamKeys(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	q := teamsvc.KeyQuery{Page: pg.store()}
	if q.Subtree, ok = queryBool(c, "subtree"); !ok {
		return
	}
	if q.Query, ok = queryText(c, "q", teamsvc.MaxMemberQueryLen); !ok {
		return
	}
	if q.MemberID, ok = queryID(c, "member_id"); !ok {
		return
	}
	if q.GroupID, ok = queryID(c, "group_id"); !ok {
		return
	}
	switch q.Status = c.Query("status"); q.Status {
	case "", "active", "inactive", "disabled", "quota_exhausted", "expired":
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid status")
		return
	}
	ks, total, err := a.d.Team.ListTeamKeys(c.Request.Context(), scopeOf(c).Actor, id, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(ks, toKey), int64(total), pg.Page, pg.Size)
}

// patchKeyReq carries the only thing a team admin may change on a member's key.
type patchKeyReq struct {
	Status string `json:"status" binding:"required,oneof=active inactive"`
}

func (a *API) patchKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchKeyReq
	if !bindJSON(c, &req) {
		return
	}
	k, err := a.d.Team.SetKeyStatus(c.Request.Context(), scopeOf(c).Actor, id, req.Status)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toKey(*k))
}

// Audit actions of the platform administrator's writes to members' keys. The
// audit row (upstream's audit middleware on /admin) carries the request body
// with the key value redacted; the log line next to it names the fields the
// request set and the IP lists before and after. Neither ever carries the value.
const (
	AuditActionKeyCreate = "gatex.key.create"
	AuditActionKeyUpdate = "gatex.key.update"
	AuditActionKeyDelete = "gatex.key.delete"
)

// importKeyReq: POST /admin/members/:id/keys. key is optional: without it the
// server generates the value and answers it once.
type importKeyReq struct {
	Name        string     `json:"name" binding:"required,max=100"`
	Key         string     `json:"key" binding:"max=128"`
	GroupID     int64      `json:"group_id" binding:"required,gt=0"`
	Quota       float64    `json:"quota" binding:"gte=0"`
	ExpiresAt   *time.Time `json:"expires_at"`
	IPWhitelist []string   `json:"ip_whitelist"`
	IPBlacklist []string   `json:"ip_blacklist"`
	RateLimit5h float64    `json:"rate_limit_5h" binding:"gte=0"`
	RateLimit1d float64    `json:"rate_limit_1d" binding:"gte=0"`
	RateLimit7d float64    `json:"rate_limit_7d" binding:"gte=0"`
	// Models limits the key to these catalog codes within its member's models
	// (empty or absent: not limited).
	Models []string `json:"models"`
}

// createdKeyDTO is a key as created: the generated value rides along once.
type createdKeyDTO struct {
	keyDTO
	// Key is set only when the server generated the value. It is not shown
	// again by this endpoint; the member sees it on their own key page.
	Key string `json:"key,omitempty"`
}

// importKey creates a key for a member (platform only): with a given value, to
// carry keys over from another system (201 when created, 200 when the member
// already holds that key, which is then left as it is; the value is never
// echoed back), or with a value the server generates (201, the value answered
// once in "key").
func (a *API) importKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req importKeyReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionKeyCreate)
	r, err := a.d.Team.CreateMemberKey(c.Request.Context(), scopeOf(c).Actor, teamsvc.ImportKeyInput{
		MemberID: id, Name: req.Name, Key: req.Key, GroupID: req.GroupID, Quota: req.Quota,
		ExpiresAt: req.ExpiresAt, IPWhitelist: req.IPWhitelist, IPBlacklist: req.IPBlacklist,
		RateLimit5h: req.RateLimit5h, RateLimit1d: req.RateLimit1d, RateLimit7d: req.RateLimit7d,
		Models: req.Models})
	if err != nil {
		fail(c, err, keyModelsData(err))
		return
	}
	if !r.Created {
		response.Success(c, toKey(*r.View))
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: member key created", "audit", true, "action", AuditActionKeyCreate,
		"actor_user_id", subject.UserID, "member_id", r.View.MemberID, "key_id", r.View.ID,
		"generated", r.Value != "", "ip_whitelist", r.View.IPWhitelist, "ip_blacklist", r.View.IPBlacklist,
		"models", strs(r.View.Models), "request_id", requestID(c))
	response.Created(c, createdKeyDTO{keyDTO: toKey(*r.View), Key: r.Value})
}

// patchMemberKeyReq: PATCH /admin/keys/:id. Absent or null leaves a field as it
// is; an empty IP list clears it; expires_at "" removes the expiry, an RFC3339
// time sets it (upstream's own convention for the key update).
type patchMemberKeyReq struct {
	Name        *string   `json:"name" binding:"omitempty,max=100"`
	GroupID     *int64    `json:"group_id" binding:"omitempty,gt=0"`
	Quota       *float64  `json:"quota" binding:"omitempty,gte=0"`
	ExpiresAt   *string   `json:"expires_at"`
	IPWhitelist *[]string `json:"ip_whitelist"`
	IPBlacklist *[]string `json:"ip_blacklist"`
	RateLimit5h *float64  `json:"rate_limit_5h" binding:"omitempty,gte=0"`
	RateLimit1d *float64  `json:"rate_limit_1d" binding:"omitempty,gte=0"`
	RateLimit7d *float64  `json:"rate_limit_7d" binding:"omitempty,gte=0"`
	// Models replaces the key's model scope; [] removes it.
	Models *[]string `json:"models"`
}

// patchMemberKey changes a member's key (platform only); never its status
// (PATCH /team/keys/:id) or value.
func (a *API) patchMemberKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchMemberKeyReq
	if !bindJSON(c, &req) {
		return
	}
	in := teamsvc.KeyUpdate{Name: req.Name, GroupID: req.GroupID, Quota: req.Quota,
		IPWhitelist: req.IPWhitelist, IPBlacklist: req.IPBlacklist,
		RateLimit5h: req.RateLimit5h, RateLimit1d: req.RateLimit1d, RateLimit7d: req.RateLimit7d,
		Models: req.Models}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			in.ClearExpiration = true
		} else {
			t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "expires_at must be an RFC3339 time or empty")
				return
			}
			in.ExpiresAt = &t
		}
	}
	middleware.SetAuditAction(c, AuditActionKeyUpdate)
	k, change, err := a.d.Team.UpdateMemberKey(c.Request.Context(), scopeOf(c).Actor, id, in)
	if err != nil {
		fail(c, err, keyModelsData(err))
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	attrs := []any{"audit", true, "action", AuditActionKeyUpdate,
		"actor_user_id", subject.UserID, "member_id", change.MemberID, "key_id", change.KeyID, "fields", change.Fields,
		"ip_whitelist_before", change.IPWhitelistBefore, "ip_whitelist_after", change.IPWhitelistAfter,
		"ip_blacklist_before", change.IPBlacklistBefore, "ip_blacklist_after", change.IPBlacklistAfter}
	if req.Models != nil {
		attrs = append(attrs, "models_before", change.ModelsBefore, "models_after", change.ModelsAfter)
	}
	slog.Info("gatex: member key updated", append(attrs, "request_id", requestID(c))...)
	response.Success(c, toKey(*k))
}

// keyModelsData names the models a key scope was refused for, so the form can
// point at them.
func keyModelsData(err error) any {
	var km *teamsvc.KeyModelsError
	if errors.As(err, &km) {
		return gin.H{"models": km.Models}
	}
	return nil
}

// ownKeyModels: GET /team/me/key-models, the model scopes of the caller's own
// keys ({"<key id>": [codes]}; a key without one is absent and may call every
// model its owner may).
func (a *API) ownKeyModels(c *gin.Context) {
	m, err := a.d.Team.OwnKeyModels(c.Request.Context(), scopeOf(c).Actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make(map[string][]string, len(m))
	for id, codes := range m {
		out[strconv.FormatInt(id, 10)] = codes
	}
	response.Success(c, gin.H{"keys": out})
}

// memberCallableModels: GET /admin/members/:id/models, the catalog codes the
// member may call now (the choices of a key's model scope; platform only).
func (a *API) memberCallableModels(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	codes, err := a.d.Team.MemberCallableModels(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"models": codes})
}

// deleteMemberKey deletes a member's key (platform only). The answer is the
// key as it was.
func (a *API) deleteMemberKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	middleware.SetAuditAction(c, AuditActionKeyDelete)
	k, err := a.d.Team.DeleteMemberKey(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: member key deleted", "audit", true, "action", AuditActionKeyDelete,
		"actor_user_id", subject.UserID, "member_id", k.MemberID, "key_id", k.ID,
		"ip_whitelist_before", k.IPWhitelist, "ip_blacklist_before", k.IPBlacklist,
		"models_before", strs(k.Models), "request_id", requestID(c))
	response.Success(c, toKey(*k))
}

// ownTransfers is the caller's own ledger; open to team members.
func (a *API) ownTransfers(c *gin.Context) {
	// The range is start/end. Older clients sent from/to, which would be
	// ignored and answer with every row: refuse them instead.
	for _, old := range []string{"from", "to"} {
		if _, given := c.GetQuery(old); given {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "unknown parameter "+old+": use start and end")
			return
		}
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	f, ok := ledgerFilter(c, "start", "end")
	if !ok {
		return
	}
	ts, total, err := a.d.Team.ListOwnTransfers(c.Request.Context(), scopeOf(c).Actor, f, pg.store())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(ts, toOwnTransfer), int64(total), pg.Page, pg.Size)
}

type createUserReq struct {
	Email        string `json:"email" binding:"required,max=254"`
	DisplayName  string `json:"display_name" binding:"max=100"`
	TempPassword string `json:"temp_password" binding:"max=200"`
}

func (a *API) createUser(c *gin.Context) {
	var req createUserReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.CreatePerson(c.Request.Context(), scopeOf(c).Actor,
		strings.TrimSpace(req.Email), strings.TrimSpace(req.DisplayName), req.TempPassword)
	if err != nil {
		fail(c, err, nil)
		return
	}
	// Shown once; the person must change it at the first login.
	response.Created(c, createPersonResp{Person: toPerson(res.Person), TempPassword: res.TempPassword})
}

func (a *API) deleteUser(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	rep, err := a.d.Team.DeletePerson(c.Request.Context(), scopeOf(c).Actor, id)
	if rep != nil {
		logRowFailures(c, rep.Failed)
	}
	if err != nil {
		if held := heldData(err); held != nil {
			fail(c, err, held)
			return
		}
		fail(c, err, toPurgeReport(rep))
		return
	}
	response.Success(c, toPurgeReport(rep))
}

// settleMember zeroes the upstream row of a removed member (platform only).
func (a *API) settleMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	res, err := a.d.Team.SettleMember(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, heldData(err))
		return
	}
	response.Success(c, settleDTO{Direction: res.Direction, Amount: res.Amount})
}

func (a *API) teamLimits(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	ls, total, err := a.d.Team.ListMemberLimits(c.Request.Context(), scopeOf(c).Actor, id, sub, pg.store())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(ls, a.memberLimitsRow), int64(total), pg.Page, pg.Size)
}

// memberLimitsRow is a list row: the limits plus the rate-limit policy that
// applies to the member's upstream row (read-only here; set by the platform
// administrator on 限流策略).
func (a *API) memberLimitsRow(l teamsvc.MemberLimits) memberLimitsDTO {
	d := toMemberLimits(l)
	if e := a.d.RateLimits.PolicyOfUser(l.Member.NativeUserID); e.Policy != nil {
		d.RatePolicy = &ratePolicyRefDTO{ID: e.Policy.ID, Name: e.Policy.Name, Source: string(e.Source)}
	}
	return d
}

// platformQuotaReq carries upstream's own field names. A limit that is null or
// absent means "no limit for that window"; 0 means "nothing allowed".
type platformQuotaReq struct {
	Platform        string   `json:"platform"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
}

// patchLimitsReq: platform_quotas, when given, REPLACES all quotas of the member
// (an empty array removes them all); null and absent mean "not given".
type patchLimitsReq struct {
	Concurrency    *int                `json:"concurrency" binding:"omitempty,gte=1"`
	RPMLimit       *int                `json:"rpm_limit" binding:"omitempty,gte=0"`
	PlatformQuotas *[]platformQuotaReq `json:"platform_quotas"`
	// LimitsVersion is optional: the limits_version the change is based on.
	LimitsVersion string `json:"limits_version" binding:"max=64"`
}

type resetQuotaReq struct {
	Platform string `json:"platform" binding:"required"`
	Window   string `json:"window" binding:"required"`
}

// resetMemberQuota zeroes one window's usage of one platform quota of a member.
func (a *API) resetMemberQuota(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req resetQuotaReq
	if !bindJSON(c, &req) {
		return
	}
	l, err := a.d.Team.ResetMemberQuotaWindow(c.Request.Context(), scopeOf(c).Actor, id, req.Platform, req.Window)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toMemberLimits(*l))
}

func (a *API) patchMemberLimits(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchLimitsReq
	if !bindJSON(c, &req) {
		return
	}
	in := teamsvc.LimitsInput{Concurrency: req.Concurrency, RPMLimit: req.RPMLimit, Version: req.LimitsVersion}
	if req.PlatformQuotas != nil {
		qs := make([]teamsvc.PlatformQuotaInput, len(*req.PlatformQuotas))
		for i, q := range *req.PlatformQuotas {
			qs[i] = teamsvc.PlatformQuotaInput{Platform: q.Platform, DailyLimitUSD: q.DailyLimitUSD,
				WeeklyLimitUSD: q.WeeklyLimitUSD, MonthlyLimitUSD: q.MonthlyLimitUSD}
		}
		in.Quotas = &qs
	}
	l, err := a.d.Team.SetMemberLimits(c.Request.Context(), scopeOf(c).Actor, id, in)
	if err != nil {
		// A stale limits_version: the refusal carries the current item.
		var changed *teamsvc.LimitsChangedError
		if errors.As(err, &changed) && changed.Current != nil {
			fail(c, err, toMemberLimits(*changed.Current))
			return
		}
		fail(c, err, nil)
		return
	}
	response.Success(c, toMemberLimits(*l))
}

// memberLimits: GET /team/members/:id/limits, one item of the limits list (rate_policy included).
func (a *API) memberLimits(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	l, err := a.d.Team.GetMemberLimits(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, a.memberLimitsRow(*l))
}
