package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Member model grants (slice S3), under /team for team admins and the
// platform admin: the /team group's guards apply and its audit middleware
// records every write (gatex.team.model_grants.members.create / .delete).
func (a *API) registerGrants(mgr gin.IRoutes) {
	if a.d.Grants == nil {
		return
	}
	mgr.GET("/model-grants", a.grantableModels)
	mgr.GET("/model-grants/:model_id/members", a.grantHolders)
	mgr.POST("/model-grants/:model_id/members", a.grantMembers)
	mgr.DELETE("/model-grants/:model_id/members/:member_id", a.revokeMember)
}

// ownModelAliases is GET /team/me/model-aliases (every team identity): the
// aliases (映射) the caller may call through the public group, each with its
// standard model's code, from the caller's own projection (the one the gateway
// admits and the model plaza lists): a granted model's aliases reach its
// holders only. group_id is the public group (null while it does not exist),
// subscription_group_ids the subscription plans' groups (订阅套餐: the same
// catalog, billed against subscriptions), by plan id; subscription_group_id
// the first of them (null: none), as the page before plans read it. 503 while
// the snapshot is not loaded.
func (a *API) ownModelAliases(c *gin.Context) {
	items, ready := a.d.Grants.OwnAliases(scopeOf(c).Detail.NativeUserID)
	if !ready {
		failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "model access is not loaded yet, retry shortly")
		return
	}
	var group, sub *int64
	if id, _, known := a.d.Grants.PublicGroup(); known && id > 0 {
		group = &id
	}
	subs, _ := a.d.Grants.SubscriptionGroups()
	if subs == nil {
		subs = []int64{}
	}
	if len(subs) > 0 {
		sub = &subs[0]
	}
	response.Success(c, gin.H{"group_id": group, "subscription_group_id": sub, "subscription_group_ids": subs, "items": items})

}

type grantableModelDTO struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	DisplayName string `json:"display_name"`
	Platform    string `json:"platform"`
	Status      string `json:"status"`
	Holders     int    `json:"holders"`
}

type grantHolderDTO struct {
	MemberID      int64     `json:"member_id"`
	Email         string    `json:"email"`
	DisplayName   string    `json:"display_name"`
	TeamID        int64     `json:"team_id"`
	TeamName      string    `json:"team_name"`
	MemberStatus  string    `json:"member_status"`
	Effective     bool      `json:"effective"`
	GrantedByName string    `json:"granted_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

type grantMembersReq struct {
	MemberIDs []int64 `json:"member_ids" binding:"required"`
}

func (a *API) grantableModels(c *gin.Context) {
	ms, err := a.d.Grants.GrantableModels(c.Request.Context(), scopeOf(c).Actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make([]grantableModelDTO, 0, len(ms))
	for _, m := range ms {
		out = append(out, grantableModelDTO(m))
	}
	response.Success(c, gin.H{"items": out})
}

func (a *API) grantHolders(c *gin.Context) {
	id, ok := pathID(c, "model_id")
	if !ok {
		return
	}
	hs, err := a.d.Grants.Holders(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make([]grantHolderDTO, 0, len(hs))
	for _, h := range hs {
		out = append(out, grantHolderDTO(h))
	}
	response.Success(c, gin.H{"items": out})
}

func (a *API) grantMembers(c *gin.Context) {
	id, ok := pathID(c, "model_id")
	if !ok {
		return
	}
	var req grantMembersReq
	if !bindJSON(c, &req) {
		return
	}
	s := scopeOf(c)
	var actorMember int64
	if s.Detail != nil {
		actorMember = s.Detail.ID
	}
	added, err := a.d.Grants.Grant(c.Request.Context(), s.Actor, actorMember, id, req.MemberIDs)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"added": added})
}

func (a *API) revokeMember(c *gin.Context) {
	id, ok := pathID(c, "model_id")
	if !ok {
		return
	}
	member, ok := pathID(c, "member_id")
	if !ok {
		return
	}
	removed, err := a.d.Grants.Revoke(c.Request.Context(), scopeOf(c).Actor, id, member)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"removed": removed})
}
