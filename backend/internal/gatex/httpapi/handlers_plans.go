package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/subplans"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Subscription plans (订阅套餐, gatex_0031). The platform administrator
// manages them and assigns them under /admin; every team identity reads the
// plans (names for labels) and its own pending change under /team.
const (
	ReasonPlanNameTaken   = "GATEX_PLAN_NAME_TAKEN"
	ReasonPlanDisabled    = "GATEX_PLAN_DISABLED"
	ReasonPlanNotReady    = "GATEX_PLAN_NOT_READY"
	ReasonPlanInUse       = "GATEX_PLAN_IN_USE"
	ReasonPlanHeld        = "GATEX_PLAN_HELD"
	ReasonPlanReplaced    = "GATEX_SUBSCRIPTION_REPLACED"
	ReasonPlanUnavailable = "GATEX_PLANS_UNAVAILABLE"
)

func (a *API) registerPlansAdmin(ad gin.IRoutes) {
	if a.d.Plans == nil {
		return
	}
	ad.GET("/subscription-plans", a.listPlans)
	ad.POST("/subscription-plans", a.createPlan)
	ad.POST("/subscription-plans/reorder", a.reorderPlans)
	ad.PATCH("/subscription-plans/:id", a.patchPlan)
	ad.DELETE("/subscription-plans/:id", a.deletePlan)
	ad.POST("/subscription-plans/:id/assign", a.assignPlan)
	ad.GET("/subscription-changes", a.listPlanChanges)
	ad.DELETE("/subscription-changes/:id", a.cancelPlanChange)
	ad.POST("/subscriptions/:id/restore", a.restoreSubscription)
}

func (a *API) registerPlansTeam(tm gin.IRoutes) {
	if a.d.Plans == nil {
		return
	}
	tm.GET("/subscription-plans", a.teamPlans)
	tm.GET("/me/subscription-change", a.ownPlanChange)
}

func planFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, subplans.ErrNotFound):
		failReason(c, http.StatusNotFound, ReasonNotFound, "subscription plan not found")
	case errors.Is(err, subplans.ErrChangeNotFound):
		failReason(c, http.StatusNotFound, ReasonNotFound, "no pending plan change")
	case errors.Is(err, subplans.ErrInvalid):
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, err.Error())
	case errors.Is(err, subplans.ErrNameTaken):
		failReason(c, http.StatusConflict, ReasonPlanNameTaken, err.Error())
	case errors.Is(err, subplans.ErrDisabled):
		failReason(c, http.StatusConflict, ReasonPlanDisabled, err.Error())
	case errors.Is(err, subplans.ErrNotReady):
		failReason(c, http.StatusConflict, ReasonPlanNotReady, err.Error())
	case errors.Is(err, subplans.ErrInUse):
		failReason(c, http.StatusConflict, ReasonPlanInUse, err.Error())
	case errors.Is(err, subplans.ErrHoldsPlan):
		failReason(c, http.StatusConflict, ReasonPlanHeld, err.Error())
	case errors.Is(err, subplans.ErrReplaced):
		failReason(c, http.StatusConflict, ReasonPlanReplaced, err.Error())
	case errors.Is(err, subplans.ErrUnavailable):
		failReason(c, http.StatusServiceUnavailable, ReasonPlanUnavailable, err.Error())
	default:
		fail(c, err, nil)
	}
}

func (a *API) listPlans(c *gin.Context) {
	ps, err := a.d.Plans.List(c.Request.Context())
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"items": ps})
}

// teamPlans is every plan without the counts: what the pages need to name a
// subscription's plan (by group_id) and to show its quota.
func (a *API) teamPlans(c *gin.Context) {
	ps, err := a.d.Plans.List(c.Request.Context())
	if err != nil {
		planFail(c, err)
		return
	}
	for i := range ps {
		ps[i].ActiveSubscriptions, ps[i].PendingDowngrades = 0, 0
	}
	response.Success(c, gin.H{"items": ps})
}

// limitsReq is a plan's quota: each field null (no limit) or an amount in yuan.
type limitsReq struct {
	DailyLimit   *float64 `json:"daily_limit"`
	WeeklyLimit  *float64 `json:"weekly_limit"`
	MonthlyLimit *float64 `json:"monthly_limit"`
}

func (l limitsReq) input() subplans.LimitsInput {
	return subplans.LimitsInput{Daily: l.DailyLimit, Weekly: l.WeeklyLimit, Monthly: l.MonthlyLimit}
}

type createPlanReq struct {
	Name string `json:"name"`
	limitsReq
}

func (a *API) createPlan(c *gin.Context) {
	var req createPlanReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Plans.Create(c.Request.Context(), req.Name, req.input())
	if err != nil {
		planFail(c, err)
		return
	}
	out := gin.H{"plan": res.Plan}
	if res.GroupError != nil {
		// Saved; its group is made by the next publication or restart.
		out["group_error"] = res.GroupError.Error()
	}
	response.Success(c, out)
}

// patchPlanReq: absent fields stay. limits, when present, replaces the three
// limits (a null inside = no limit).
type patchPlanReq struct {
	Name     *string    `json:"name"`
	Limits   *limitsReq `json:"limits"`
	Disabled *bool      `json:"disabled"`
}

func (a *API) patchPlan(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchPlanReq
	if !bindJSON(c, &req) {
		return
	}
	p := subplans.Patch{Name: req.Name, Disabled: req.Disabled}
	if req.Limits != nil {
		l := req.Limits.input()
		p.Limits = &l
	}
	plan, err := a.d.Plans.Update(c.Request.Context(), id, p)
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, plan)
}

func (a *API) reorderPlans(c *gin.Context) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if !bindJSON(c, &req) {
		return
	}
	ps, err := a.d.Plans.Reorder(c.Request.Context(), req.IDs)
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"items": ps})
}

func (a *API) deletePlan(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Plans.Delete(c.Request.Context(), id); err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

type assignPlanReq struct {
	UserIDs      []int64 `json:"user_ids"`
	ValidityDays int     `json:"validity_days"`
	Notes        string  `json:"notes"`
}

// assignPlan gives the plan to upstream users (one person in one team each):
// per user what happened (assigned, extended, upgraded, scheduled, failed).
func (a *API) assignPlan(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req assignPlanReq
	if !bindJSON(c, &req) {
		return
	}
	actor := subplans.Actor{}
	if d := scopeOf(c).Detail; d != nil {
		actor.MemberID, actor.NativeUserID = d.ID, d.NativeUserID
	}
	res, err := a.d.Plans.Assign(c.Request.Context(), actor, subplans.AssignInput{PlanID: id, UserIDs: req.UserIDs,
		ValidityDays: req.ValidityDays, Notes: req.Notes})
	if err != nil {
		planFail(c, err)
		return
	}
	counts := map[string]int{}
	for _, r := range res {
		counts[r.Action]++
	}
	response.Success(c, gin.H{"items": res, "counts": counts})
}

// listPlanChanges is the changes of the subscriptions named in
// ?subscription_ids=1,2,3 (at most 200): pending downgrades and applied
// changes, which the subscriptions list shows next to them.
func (a *API) listPlanChanges(c *gin.Context) {
	var ids []int64
	if raw := strings.TrimSpace(c.Query("subscription_ids")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			v, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || v <= 0 {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "subscription_ids must be positive integers")
				return
			}
			ids = append(ids, v)
		}
	}
	if len(ids) > 200 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "at most 200 subscription_ids")
		return
	}
	out, err := a.d.Plans.Changes(c.Request.Context(), ids)
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"items": out})
}

func (a *API) cancelPlanChange(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Plans.Cancel(c.Request.Context(), id); err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"canceled": true})
}

// restoreSubscription is upstream's restore with the plans' rules: a member
// holds one plan, and a subscription a plan change replaced stays replaced.
func (a *API) restoreSubscription(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, err := a.d.Plans.Restore(c.Request.Context(), id)
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"id": sub.ID, "status": sub.Status, "expires_at": sub.ExpiresAt})
}

// ownPlanChange is the caller's pending plan change (null: none).
func (a *API) ownPlanChange(c *gin.Context) {
	d := scopeOf(c).Detail
	if d == nil {
		failReason(c, http.StatusForbidden, ReasonNotMember, "not a member")
		return
	}
	ch, err := a.d.Plans.PendingOf(c.Request.Context(), d.NativeUserID)
	if err != nil {
		planFail(c, err)
		return
	}
	response.Success(c, gin.H{"change": ch})
}
