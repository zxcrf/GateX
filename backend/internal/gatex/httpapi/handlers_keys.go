package httpapi

import (
	"errors"
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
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
	sc := scopeOf(c)
	gov := c.Query("governance")
	switch gov {
	case "", "key_policy", "vip", "key_queue":
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid governance filter")
		return
	}
	if !sc.Platform && (gov == "vip" || gov == "key_queue") {
		failReason(c, http.StatusForbidden, ReasonForbidden, "platform admin only")
		return
	}
	if gov != "" {
		q.ApplyGovernanceFilter = true
		switch gov {
		case "key_policy":
			if a.d.RateLimits != nil {
				q.GovernanceKeyIDs = a.d.RateLimits.BoundKeyIDs()
			}
		case "vip", "key_queue":
			if a.d.QoS != nil {
				q.GovernanceKeyIDs, q.GovernanceGatexUserIDs = a.d.QoS.Snapshot().GovernanceKeyFilter(gov)
			}
		}
	}
	ks, total, err := a.d.Team.ListTeamKeys(c.Request.Context(), sc.Actor, id, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	dtos := a.enrichTeamKeys(c.Request.Context(), ks, sc.Platform)
	response.Paginated(c, dtos, int64(total), pg.Page, pg.Size)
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
	sc := scopeOf(c)
	k, err := a.d.Team.SetKeyStatus(c.Request.Context(), sc.Actor, id, req.Status)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, a.enrichTeamKeys(c.Request.Context(), []teamsvc.KeyView{*k}, sc.Platform)[0])
}

type importKeyReq struct {
	Name    string  `json:"name" binding:"required,max=100"`
	Key     string  `json:"key" binding:"required,max=128"`
	GroupID int64   `json:"group_id" binding:"required,gt=0"`
	Quota   float64 `json:"quota" binding:"gte=0"`
}

// importKey creates a key with a given value for a member (platform only), to
// carry keys over from another system. 201 when created, 200 when the member
// already holds that key. The value is never echoed back.
func (a *API) importKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req importKeyReq
	if !bindJSON(c, &req) {
		return
	}
	sc := scopeOf(c)
	k, created, err := a.d.Team.ImportKey(c.Request.Context(), sc.Actor, teamsvc.ImportKeyInput{
		MemberID: id, Name: req.Name, Key: req.Key, GroupID: req.GroupID, Quota: req.Quota})
	if err != nil {
		fail(c, err, nil)
		return
	}
	dto := a.enrichTeamKeys(c.Request.Context(), []teamsvc.KeyView{*k}, sc.Platform)[0]
	if created {
		response.Created(c, dto)
		return
	}
	response.Success(c, dto)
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
	createMemberReq
	TeamID int64 `json:"team_id" binding:"required,min=1"`
}

func (a *API) createUser(c *gin.Context) {
	var req createUserReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.CreatePerson(c.Request.Context(), scopeOf(c).Actor, req.input(req.TeamID))
	if res != nil && a.d.QoS != nil {
		a.d.QoS.ScheduleChanged()
	}
	createdMember(c, res, err)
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
	qText, ok := queryText(c, "q", teamsvc.MaxMemberQueryLen)
	if !ok {
		return
	}
	sc := scopeOf(c)
	gov := c.Query("governance")
	switch gov {
	case "", "explicit_policy", "vip", "conflict":
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid governance filter")
		return
	}
	if !sc.Platform && gov == "vip" {
		failReason(c, http.StatusForbidden, ReasonForbidden, "platform admin only")
		return
	}
	ctx := c.Request.Context()
	actor := sc.Actor
	lq := teamsvc.MemberLimitsQuery{Subtree: sub, Query: qText, Page: pg.store()}
	if gov == "conflict" {
		ls, total, err := a.listMemberLimitsConflict(ctx, actor, id, lq, pg)
		if err != nil {
			fail(c, err, nil)
			return
		}
		response.Paginated(c, a.enrichMemberLimits(ctx, ls, sc.Platform), int64(total), pg.Page, pg.Size)
		return
	}
	switch gov {
	case "explicit_policy":
		lq.ApplyIDFilter = true
		if a.d.RateLimits != nil {
			lq.NativeUserIDs = a.d.RateLimits.BoundMemberNativeIDs()
		}
	case "vip":
		lq.ApplyIDFilter = true
		if a.d.QoS != nil {
			lq.GatexUserIDs = a.d.QoS.Snapshot().VIPGatexUserIDs()
		}
	}
	ls, total, err := a.d.Team.ListMemberLimitsQuery(ctx, actor, id, lq)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, a.enrichMemberLimits(ctx, ls, sc.Platform), int64(total), pg.Page, pg.Size)
}

// memberLimitsRow is a list row: the limits plus the rate-limit policy that
// applies to the member's upstream row (read-only here; set by the platform
// administrator on 限流策略).
func (a *API) memberLimitsRow(l teamsvc.MemberLimits) memberLimitsDTO {
	d := toMemberLimits(l)
	if a.d.RateLimits != nil {
		if e := a.d.RateLimits.PolicyOfUser(l.Member.NativeUserID); e.Policy != nil {
			d.RatePolicy = &ratePolicyRefDTO{ID: e.Policy.ID, Name: e.Policy.Name, Source: string(e.Source)}
		}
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
	sc := scopeOf(c)
	l, err := a.d.Team.ResetMemberQuotaWindow(c.Request.Context(), sc.Actor, id, req.Platform, req.Window)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, a.enrichMemberLimits(c.Request.Context(), []teamsvc.MemberLimits{*l}, sc.Platform)[0])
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
	sc := scopeOf(c)
	l, err := a.d.Team.SetMemberLimits(c.Request.Context(), sc.Actor, id, in)
	if err != nil {
		// A stale limits_version: the refusal carries the current item.
		var changed *teamsvc.LimitsChangedError
		if errors.As(err, &changed) && changed.Current != nil {
			fail(c, err, a.enrichMemberLimits(c.Request.Context(), []teamsvc.MemberLimits{*changed.Current}, sc.Platform)[0])
			return
		}
		fail(c, err, nil)
		return
	}
	response.Success(c, a.enrichMemberLimits(c.Request.Context(), []teamsvc.MemberLimits{*l}, sc.Platform)[0])
}

// memberLimits: GET /team/members/:id/limits, one item of the limits list (rate_policy included).
func (a *API) memberLimits(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sc := scopeOf(c)
	l, err := a.d.Team.GetMemberLimits(c.Request.Context(), sc.Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, a.enrichMemberLimits(c.Request.Context(), []teamsvc.MemberLimits{*l}, sc.Platform)[0])
}

// InvalidateKeyAppCache drops the cached dashboard answers labelled with a
// key's application name: the business board (biz:) and the usage pivot
// (pivot:). teamsvc.SetKeyApp calls it through gatex.Module, so every write
// path invalidates — this handler's PUT and external sync's batch rename alike.
func (a *API) InvalidateKeyAppCache() {
	if a == nil {
		return
	}
	a.dash.invalidatePrefix(businessCachePrefix)
	a.dash.invalidatePrefix(pivotCachePrefix)
}

// keyAppReq names the application of a key; "" removes the name.
type keyAppReq struct {
	AppName *string `json:"app_name" binding:"required"`
}

// putKeyApp names the application a key belongs to (Key 应用名): the key's
// owner for their own key, an administrator for the keys in scope
// (teamsvc.SetKeyApp).
func (a *API) putKeyApp(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req keyAppReq
	if !bindJSON(c, &req) {
		return
	}
	name, err := a.d.Team.SetKeyApp(c.Request.Context(), scopeOf(c).Actor, id, *req.AppName)
	if err != nil {
		fail(c, err, nil)
		return
	}
	// SetKeyApp dropped the cached rows labelled with the application name
	// (InvalidateKeyAppCache), so the new name is read at once.
	response.Success(c, gin.H{"api_key_id": id, "app_name": name})
}

// keyAppDTO is one named key of the caller.
type keyAppDTO struct {
	APIKeyID int64  `json:"api_key_id"`
	AppName  string `json:"app_name"`
}

// ownKeyApps answers the application names of the caller's own keys (the
// keys page reads the keys themselves from upstream).
func (a *API) ownKeyApps(c *gin.Context) {
	apps, err := a.d.Team.OwnKeyApps(c.Request.Context(), scopeOf(c).Actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make([]keyAppDTO, 0, len(apps))
	for id, name := range apps {
		out = append(out, keyAppDTO{APIKeyID: id, AppName: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].APIKeyID < out[j].APIKeyID })
	response.Success(c, out)
}
