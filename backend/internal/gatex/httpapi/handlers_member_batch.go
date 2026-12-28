package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

const (
	AuditActionMemberMove        = "gatex.team.members.move"
	AuditActionMemberBatchMove   = "gatex.team.members.batch_move"
	AuditActionMemberBatchMint   = "gatex.admin.members.batch_mint"
	AuditActionMemberBatchGrant  = "gatex.team.members.batch_transfer"
	AuditActionMemberBatchLimits = "gatex.team.members.batch_limits"
	AuditActionMemberBatchStatus = "gatex.team.members.batch_status"
)

type activeKeyBriefDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	GroupID   *int64 `json:"group_id"`
	GroupName string `json:"group_name"`
}

func toActiveKeyBrief(k store.ActiveKeyBrief) activeKeyBriefDTO {
	return activeKeyBriefDTO{ID: k.ID, Name: k.Name, GroupID: k.GroupID, GroupName: k.GroupName}
}

type groupBriefDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type moveMissingGroupDTO struct {
	GroupID   int64    `json:"group_id"`
	GroupName string   `json:"group_name"`
	KeyNames  []string `json:"key_names"`
}

type movePrecheckItemDTO struct {
	MemberID        int64                 `json:"member_id"`
	Email           string                `json:"email"`
	DisplayName     string                `json:"display_name"`
	CurrentTeamName string                `json:"current_team_name"`
	CurrentTeamCode string                `json:"current_team_code"`
	CurrentRole     string                `json:"current_role"`
	NextRole        string                `json:"next_role"`
	Status          string                `json:"status"`
	Balance         float64               `json:"balance"`
	ActiveKeys      []activeKeyBriefDTO   `json:"active_keys"`
	OK              bool                  `json:"ok"`
	BlockCode       string                `json:"block_code,omitempty"`
	MissingGroups   []moveMissingGroupDTO `json:"missing_groups"`
}

type movePrecheckResp struct {
	TargetTeam   teamDTO               `json:"target_team"`
	TargetGroups []groupBriefDTO       `json:"target_groups"`
	Items        []movePrecheckItemDTO `json:"items"`
	PassCount    int                   `json:"pass_count"`
	BlockCount   int                   `json:"block_count"`
}

type batchMemberOutcomeDTO struct {
	MemberID    int64  `json:"member_id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	Code        string `json:"code"`
	Before      string `json:"before,omitempty"`
	After       string `json:"after,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

type batchResultResp struct {
	Succeeded []batchMemberOutcomeDTO `json:"succeeded"`
	Skipped   []batchMemberOutcomeDTO `json:"skipped"`
	Failed    []batchMemberOutcomeDTO `json:"failed"`
}

func toBatchOutcome(o teamsvc.BatchMemberOutcome) batchMemberOutcomeDTO {
	return batchMemberOutcomeDTO{
		MemberID: o.MemberID, Email: o.Email, DisplayName: o.DisplayName,
		Status: o.Outcome, Code: o.Code, Before: o.Before, After: o.After, Detail: o.Detail,
	}
}

func toBatchResult(r *teamsvc.BatchResult) batchResultResp {
	if r == nil {
		return batchResultResp{Succeeded: []batchMemberOutcomeDTO{}, Skipped: []batchMemberOutcomeDTO{}, Failed: []batchMemberOutcomeDTO{}}
	}
	return batchResultResp{
		Succeeded: mapSlice(r.Succeeded, toBatchOutcome),
		Skipped:   mapSlice(r.Skipped, toBatchOutcome),
		Failed:    mapSlice(r.Failed, toBatchOutcome),
	}
}

type batchMoveReq struct {
	MemberIDs    []int64 `json:"member_ids" binding:"required,min=1,max=50,dive,gt=0"`
	TargetTeamID int64   `json:"target_team_id" binding:"required,gt=0"`
	RolePolicy   string  `json:"role_policy" binding:"omitempty,oneof=keep team_member team_admin"`
}

type singleMoveReq struct {
	TargetTeamID int64  `json:"target_team_id" binding:"required,gt=0"`
	RolePolicy   string `json:"role_policy" binding:"omitempty,oneof=keep team_member team_admin"`
}

func (a *API) precheckMoveMembers(c *gin.Context) {
	var req batchMoveReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.PrecheckMoveMembers(c.Request.Context(), scopeOf(c).Actor, teamsvc.MoveMembersInput{
		MemberIDs: req.MemberIDs, TargetTeamID: req.TargetTeamID, RolePolicy: req.RolePolicy,
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := movePrecheckResp{
		TargetTeam:   toTeam(res.TargetTeam),
		TargetGroups: mapSlice(res.TargetGroups, func(g teamsvc.GroupBrief) groupBriefDTO { return groupBriefDTO{ID: g.ID, Name: g.Name} }),
		Items: mapSlice(res.Items, func(it teamsvc.MovePrecheckItem) movePrecheckItemDTO {
			return movePrecheckItemDTO{
				MemberID: it.MemberID, Email: it.Email, DisplayName: it.DisplayName,
				CurrentTeamName: it.CurrentTeamName, CurrentTeamCode: it.CurrentTeamCode,
				CurrentRole: it.CurrentRole, NextRole: it.NextRole, Status: it.Status,
				Balance:    it.Balance,
				ActiveKeys: mapSlice(it.ActiveKeys, toActiveKeyBrief),
				OK:         it.OK, BlockCode: it.BlockCode,
				MissingGroups: mapSlice(it.MissingGroups, func(g teamsvc.MoveMissingGroup) moveMissingGroupDTO {
					return moveMissingGroupDTO{GroupID: g.GroupID, GroupName: g.GroupName, KeyNames: strs(g.KeyNames)}
				}),
			}
		}),
		PassCount:  res.PassCount,
		BlockCount: res.BlockCount,
	}
	response.Success(c, out)
}

func (a *API) moveMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req singleMoveReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberMove)
	v, err := a.d.Team.MoveMember(c.Request.Context(), scopeOf(c).Actor, id, req.TargetTeamID, req.RolePolicy)
	if v != nil && a.d.QoS != nil {
		a.d.QoS.ScheduleChanged()
	}
	if err != nil {
		if errors.Is(err, teamsvc.ErrProjectionPending) && v != nil {
			fail(c, err, toMemberView(*v))
			return
		}
		fail(c, err, nil)
		return
	}
	response.Success(c, toMemberView(*v))
}

func (a *API) batchMoveMembers(c *gin.Context) {
	var req batchMoveReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberBatchMove)
	res, err := a.d.Team.BatchMoveMembers(c.Request.Context(), scopeOf(c).Actor, teamsvc.MoveMembersInput{
		MemberIDs: req.MemberIDs, TargetTeamID: req.TargetTeamID, RolePolicy: req.RolePolicy,
	})
	if res != nil && len(res.Succeeded) > 0 && a.d.QoS != nil {
		a.d.QoS.ScheduleChanged()
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toBatchResult(res))
}

type batchBalanceReq struct {
	MemberIDs      []int64 `json:"member_ids" binding:"required,min=1,max=50,dive,gt=0"`
	Amount         float64 `json:"amount" binding:"required,gt=0,lte=1000000000"`
	Notes          string  `json:"notes" binding:"required,max=500"`
	IdempotencyKey string  `json:"idempotency_key" binding:"max=80"`
}

func (a *API) batchMintMembers(c *gin.Context) {
	var req batchBalanceReq
	if !bindJSON(c, &req) {
		return
	}
	key, err := idempotencyKey(c.GetHeader("Idempotency-Key"), req.IdempotencyKey)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "the Idempotency-Key header and idempotency_key disagree")
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberBatchMint)
	res, err := a.d.Team.BatchMint(c.Request.Context(), scopeOf(c).Actor, teamsvc.BatchMintInput{
		MemberIDs: req.MemberIDs, Amount: req.Amount, Notes: strings.TrimSpace(req.Notes), IdempotencyKey: key,
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toBatchResult(res))
}

func (a *API) batchTransferMembers(c *gin.Context) {
	var req batchBalanceReq
	if !bindJSON(c, &req) {
		return
	}
	key, err := idempotencyKey(c.GetHeader("Idempotency-Key"), req.IdempotencyKey)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "the Idempotency-Key header and idempotency_key disagree")
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberBatchGrant)
	res, err := a.d.Team.BatchTransferGrant(c.Request.Context(), scopeOf(c).Actor, teamsvc.BatchTransferInput{
		MemberIDs: req.MemberIDs, Amount: req.Amount, Notes: strings.TrimSpace(req.Notes), IdempotencyKey: key,
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toBatchResult(res))
}

type batchLimitsReq struct {
	MemberIDs   []int64 `json:"member_ids" binding:"required,min=1,max=50,dive,gt=0"`
	Concurrency *int    `json:"concurrency" binding:"omitempty,gte=1,lte=1000000"`
	RPMLimit    *int    `json:"rpm_limit" binding:"omitempty,gte=0,lte=1000000"`
}

func (a *API) batchLimitsMembers(c *gin.Context) {
	var req batchLimitsReq
	if !bindJSON(c, &req) {
		return
	}
	if req.Concurrency == nil && req.RPMLimit == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "provide concurrency or rpm_limit")
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberBatchLimits)
	res, err := a.d.Team.BatchSetLimits(c.Request.Context(), scopeOf(c).Actor, teamsvc.BatchLimitsInput{
		MemberIDs: req.MemberIDs, Concurrency: req.Concurrency, RPMLimit: req.RPMLimit,
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toBatchResult(res))
}

type batchStatusReq struct {
	MemberIDs []int64 `json:"member_ids" binding:"required,min=1,max=50,dive,gt=0"`
	Status    string  `json:"status" binding:"required,oneof=active disabled"`
}

func (a *API) batchStatusMembers(c *gin.Context) {
	var req batchStatusReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionMemberBatchStatus)
	res, err := a.d.Team.BatchSetStatus(c.Request.Context(), scopeOf(c).Actor, teamsvc.BatchStatusInput{
		MemberIDs: req.MemberIDs, Status: req.Status,
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toBatchResult(res))
}

type activeKeysReq struct {
	MemberIDs []int64 `json:"member_ids" binding:"required,min=1,max=50,dive,gt=0"`
}

func (a *API) membersActiveKeys(c *gin.Context) {
	var req activeKeysReq
	if !bindJSON(c, &req) {
		return
	}
	byMember, err := a.d.Team.ActiveKeysForMembers(c.Request.Context(), scopeOf(c).Actor, req.MemberIDs)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make(map[string][]activeKeyBriefDTO, len(byMember))
	for mid, ks := range byMember {
		out[strconv.FormatInt(mid, 10)] = mapSlice(ks, toActiveKeyBrief)
	}
	response.Success(c, out)
}
