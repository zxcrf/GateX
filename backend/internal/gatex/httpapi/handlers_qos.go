package httpapi

import (
	"errors"
	"net/http"
	"runtime"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Scenario QoS queues, VIP lists, templates, and per-model overrides:
// - Platform administrator only under /api/v1/gatex/admin
// - Team-scoped read-only summary under /api/v1/gatex/team (RequireTeamAdmin).

func (a *API) registerQoS(ad gin.IRouter, mgr gin.IRoutes) {
	if a.d.QoS == nil {
		return
	}

	g := ad.Group("/qos")
	g.GET("/settings", a.getQoSSettings)
	g.PUT("/settings", a.putQoSSettings)
	g.GET("/metrics", a.getQoSMetrics)

	g.GET("/queues", a.listQoSQueues)
	g.POST("/queues", a.createQoSQueue)
	g.GET("/queues/:id", a.getQoSQueue)
	g.PUT("/queues/:id", a.updateQoSQueue)
	g.PATCH("/queues/:id/status", a.setQoSQueueStatus)
	g.DELETE("/queues/:id", a.deleteQoSQueue)
	g.POST("/queues/:id/keys", a.bindQoSQueueKeys)
	g.DELETE("/queues/:id/keys/:key_id", a.unbindQoSQueueKey)
	g.POST("/queues/:id/users", a.bindQoSQueueUsers)
	g.DELETE("/queues/:id/users/:user_id", a.unbindQoSQueueUser)

	g.GET("/keys", a.listQoSKeys)
	g.GET("/users", a.listQoSUsers)
	g.GET("/templates", a.listQoSTemplates)
	g.POST("/templates", a.createQoSTemplate)
	g.PUT("/templates/:id", a.updateQoSTemplate)
	g.DELETE("/templates/:id", a.deleteQoSTemplate)

	g.GET("/vips", a.listQoSVIPs)
	g.GET("/models/:id/overrides", a.getQoSModelOverrides)
	g.PUT("/models/:id/overrides", a.putQoSModelOverrides)

	ad.PATCH("/users/:id/vip", a.setUserVIP)
	ad.PUT("/api-keys/:id/qos", a.setAPIKeyQoS)

	if mgr != nil {
		mgr.GET("/qos/summary", a.teamQoSSummary)
	}
}

func qosFail(c *gin.Context, err error) {
	var data any
	var ie *qos.InputError
	if errors.As(err, &ie) {
		data = gin.H{"field": ie.Field, "reason": ie.Reason}
	}
	fail(c, err, data)
}

/* ---------------- Request Payloads ---------------- */

type qosSettingsReq struct {
	GlobalMode string `json:"global_mode" binding:"required"`
}

type qosQueueCreateReq struct {
	Code            string  `json:"code" binding:"required"`
	Name            string  `json:"name" binding:"required"`
	Description     string  `json:"description"`
	TemplateID      *int64  `json:"template_id"`
	Priority        int     `json:"priority"`
	MaxWaitSeconds  int     `json:"max_wait_seconds"`
	WaitDepthMode   string  `json:"wait_depth_mode"`
	WaitDepthValue  *int    `json:"wait_depth_value"`
	OverflowMode    string  `json:"overflow_mode"`
	MinPct          int     `json:"min_pct"`
	MaxPct          int     `json:"max_pct"`
	HardReserve     bool    `json:"hard_reserve"`
	PerKeyMax       int     `json:"per_key_max"`
	PerUserMax      int     `json:"per_user_max"`
	GroupTag        string  `json:"group_tag"`
	RoutingPolicyID *int64  `json:"routing_policy_id"`
	ProfileISL      int     `json:"profile_isl"`
	ProfileOSL      int     `json:"profile_osl"`
	ProfileCacheHit int     `json:"profile_cache_hit_pct"`
	Enabled         *bool   `json:"enabled"`
	APIKeyIDs       []int64 `json:"api_key_ids"`

	// BillingMultiplier: 0.10..10.00 (up to 2 decimal places); omitted means 1.0.
	BillingMultiplier *float64 `json:"billing_multiplier"`
}

func (r qosQueueCreateReq) input() qos.CreateQueueInput {
	return qos.CreateQueueInput{
		Code:            r.Code,
		Name:            r.Name,
		Description:     r.Description,
		TemplateID:      r.TemplateID,
		Priority:        r.Priority,
		MaxWaitSeconds:  r.MaxWaitSeconds,
		WaitDepthMode:   r.WaitDepthMode,
		WaitDepthValue:  r.WaitDepthValue,
		OverflowMode:    r.OverflowMode,
		MinPct:          r.MinPct,
		MaxPct:          r.MaxPct,
		HardReserve:     r.HardReserve,
		PerKeyMax:       r.PerKeyMax,
		PerUserMax:      r.PerUserMax,
		GroupTag:        r.GroupTag,
		RoutingPolicyID: r.RoutingPolicyID,
		ProfileISL:      r.ProfileISL,
		ProfileOSL:      r.ProfileOSL,
		ProfileCacheHit: r.ProfileCacheHit,
		Enabled:         r.Enabled,
		APIKeyIDs:       r.APIKeyIDs,

		BillingMultiplier: r.BillingMultiplier,
	}
}

type qosQueueUpdateReq struct {
	Code            *string `json:"code"`
	Name            string  `json:"name" binding:"required"`
	Description     string  `json:"description"`
	TemplateID      *int64  `json:"template_id"`
	Priority        int     `json:"priority"`
	MaxWaitSeconds  int     `json:"max_wait_seconds"`
	WaitDepthMode   *string `json:"wait_depth_mode"`
	WaitDepthValue  *int    `json:"wait_depth_value"`
	OverflowMode    string  `json:"overflow_mode"`
	MinPct          *int    `json:"min_pct"`
	MaxPct          int     `json:"max_pct"`
	HardReserve     bool    `json:"hard_reserve"`
	PerKeyMax       int     `json:"per_key_max"`
	PerUserMax      int     `json:"per_user_max"`
	GroupTag        string  `json:"group_tag"`
	RoutingPolicyID *int64  `json:"routing_policy_id"`
	ProfileISL      int     `json:"profile_isl"`
	ProfileOSL      int     `json:"profile_osl"`
	ProfileCacheHit int     `json:"profile_cache_hit_pct"`

	// BillingMultiplier: 0.10..10.00 (up to 2 decimal places); omitted keeps the queue's current one.
	BillingMultiplier *float64 `json:"billing_multiplier"`
}

func (r qosQueueUpdateReq) input() qos.UpdateQueueInput {
	return qos.UpdateQueueInput{
		Code:            r.Code,
		Name:            r.Name,
		Description:     r.Description,
		TemplateID:      r.TemplateID,
		Priority:        r.Priority,
		MaxWaitSeconds:  r.MaxWaitSeconds,
		WaitDepthMode:   r.WaitDepthMode,
		WaitDepthValue:  r.WaitDepthValue,
		OverflowMode:    r.OverflowMode,
		MinPct:          r.MinPct,
		MaxPct:          r.MaxPct,
		HardReserve:     r.HardReserve,
		PerKeyMax:       r.PerKeyMax,
		PerUserMax:      r.PerUserMax,
		GroupTag:        r.GroupTag,
		RoutingPolicyID: r.RoutingPolicyID,
		ProfileISL:      r.ProfileISL,
		ProfileOSL:      r.ProfileOSL,
		ProfileCacheHit: r.ProfileCacheHit,

		BillingMultiplier: r.BillingMultiplier,
	}
}

type qosQueueStatusReq struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

type qosBindKeysReq struct {
	APIKeyIDs []int64 `json:"api_key_ids"`
	Mode      string  `json:"mode"`
}

type qosBindUsersReq struct {
	UserIDs []int64 `json:"user_ids"`
	Mode    string  `json:"mode"`
}

type qosTemplateCreateReq struct {
	Code                   string `json:"code" binding:"required"`
	Name                   string `json:"name" binding:"required"`
	Description            string `json:"description"`
	DefaultPriority        int    `json:"default_priority"`
	DefaultMaxWaitSeconds  int    `json:"default_max_wait_seconds"`
	DefaultWaitDepthMode   string `json:"default_wait_depth_mode"`
	DefaultWaitDepthValue  *int   `json:"default_wait_depth_value"`
	DefaultPerUserMax      int    `json:"default_per_user_max"`
	DefaultOverflowMode    string `json:"default_overflow_mode"`
	DefaultRoutingPolicyID *int64 `json:"default_routing_policy_id"`
	DefaultProfileISL      int    `json:"default_profile_isl"`
	DefaultProfileOSL      int    `json:"default_profile_osl"`
	DefaultProfileCacheHit int    `json:"default_profile_cache_hit_pct"`
	DefaultMinPct          int    `json:"default_min_pct"`
	DefaultMaxPct          int    `json:"default_max_pct"`
}

func (r qosTemplateCreateReq) input() qos.CreateTemplateInput {
	return qos.CreateTemplateInput{
		Code:                   r.Code,
		Name:                   r.Name,
		Description:            r.Description,
		DefaultPriority:        r.DefaultPriority,
		DefaultMaxWaitSeconds:  r.DefaultMaxWaitSeconds,
		DefaultWaitDepthMode:   r.DefaultWaitDepthMode,
		DefaultWaitDepthValue:  r.DefaultWaitDepthValue,
		DefaultPerUserMax:      r.DefaultPerUserMax,
		DefaultOverflowMode:    r.DefaultOverflowMode,
		DefaultRoutingPolicyID: r.DefaultRoutingPolicyID,
		DefaultProfileISL:      r.DefaultProfileISL,
		DefaultProfileOSL:      r.DefaultProfileOSL,
		DefaultProfileCacheHit: r.DefaultProfileCacheHit,
		DefaultMinPct:          r.DefaultMinPct,
		DefaultMaxPct:          r.DefaultMaxPct,
	}
}

type qosTemplateUpdateReq struct {
	Code                   *string `json:"code"`
	Name                   string  `json:"name" binding:"required"`
	Description            string  `json:"description"`
	DefaultPriority        int     `json:"default_priority"`
	DefaultMaxWaitSeconds  int     `json:"default_max_wait_seconds"`
	DefaultWaitDepthMode   *string `json:"default_wait_depth_mode"`
	DefaultWaitDepthValue  *int    `json:"default_wait_depth_value"`
	DefaultPerUserMax      int     `json:"default_per_user_max"`
	DefaultOverflowMode    string  `json:"default_overflow_mode"`
	DefaultRoutingPolicyID *int64  `json:"default_routing_policy_id"`
	DefaultProfileISL      int     `json:"default_profile_isl"`
	DefaultProfileOSL      int     `json:"default_profile_osl"`
	DefaultProfileCacheHit int     `json:"default_profile_cache_hit_pct"`
	DefaultMinPct          int     `json:"default_min_pct"`
	DefaultMaxPct          int     `json:"default_max_pct"`
}

func (r qosTemplateUpdateReq) input() qos.UpdateTemplateInput {
	return qos.UpdateTemplateInput{
		Code:                   r.Code,
		Name:                   r.Name,
		Description:            r.Description,
		DefaultPriority:        r.DefaultPriority,
		DefaultMaxWaitSeconds:  r.DefaultMaxWaitSeconds,
		DefaultWaitDepthMode:   r.DefaultWaitDepthMode,
		DefaultWaitDepthValue:  r.DefaultWaitDepthValue,
		DefaultPerUserMax:      r.DefaultPerUserMax,
		DefaultOverflowMode:    r.DefaultOverflowMode,
		DefaultRoutingPolicyID: r.DefaultRoutingPolicyID,
		DefaultProfileISL:      r.DefaultProfileISL,
		DefaultProfileOSL:      r.DefaultProfileOSL,
		DefaultProfileCacheHit: r.DefaultProfileCacheHit,
		DefaultMinPct:          r.DefaultMinPct,
		DefaultMaxPct:          r.DefaultMaxPct,
	}
}

type qosUserVIPReq struct {
	IsVIP *bool `json:"is_vip" binding:"required"`
}

type qosAPIKeyUpdateReq struct {
	QueueID           *int64 `json:"queue_id"`
	IsVIP             *bool  `json:"is_vip"`
	PerKeyMaxOverride *int   `json:"per_key_max_override"`
	ClearPerKeyMax    bool   `json:"clear_per_key_max"`
	RoutingPolicyID   *int64 `json:"routing_policy_id"`
}

type qosModelOverrideItemReq struct {
	QueueID        int64   `json:"queue_id" binding:"required"`
	MinPct         int     `json:"min_pct"`
	MaxPct         int     `json:"max_pct"`
	WaitDepthMode  *string `json:"wait_depth_mode"`
	WaitDepthValue *int    `json:"wait_depth_value"`
}

type qosModelOverridesReq struct {
	RowVersion         int64                     `json:"row_version" binding:"required"`
	QoSOverrideEnabled *bool                     `json:"qos_override_enabled" binding:"required"`
	Overrides          []qosModelOverrideItemReq `json:"overrides"`
}

/* ---------------- Handlers ---------------- */

func (a *API) getQoSSettings(c *gin.Context) {
	st, err := a.d.QoS.GetSettings(c.Request.Context())
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, st)
}

func (a *API) putQoSSettings(c *gin.Context) {
	var req qosSettingsReq
	if !bindJSON(c, &req) {
		return
	}
	st, err := a.d.QoS.SetGlobalMode(c.Request.Context(), actorMemberID(c), req.GlobalMode)
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, st)
}

func (a *API) getQoSMetrics(c *gin.Context) {
	snap := a.d.QoS.Metrics(c.Request.Context())
	snap.RuntimeGoroutines = runtime.NumGoroutine()
	if a.d.RoutingHealthDropped != nil {
		snap.HealthDroppedSamples = a.d.RoutingHealthDropped()
	}
	if snap.Models == nil {
		snap.Models = []qos.ModelMetrics{}
	}
	for i := range snap.Models {
		if snap.Models[i].Queues == nil {
			snap.Models[i].Queues = []qos.QueueMetrics{}
		}
	}
	response.Success(c, snap)
}

func (a *API) listQoSQueues(c *gin.Context) {
	items, err := a.d.QoS.ListQueues(c.Request.Context())
	if err != nil {
		qosFail(c, err)
		return
	}
	if items == nil {
		items = []qos.Queue{}
	}
	response.Success(c, items)
}

func (a *API) getQoSQueue(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	q, err := a.d.QoS.GetQueue(c.Request.Context(), id)
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, q)
}

func (a *API) createQoSQueue(c *gin.Context) {
	var req qosQueueCreateReq
	if !bindJSON(c, &req) {
		return
	}
	q, err := a.d.QoS.CreateQueue(c.Request.Context(), actorMemberID(c), req.input())
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Created(c, q)
}

func (a *API) updateQoSQueue(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosQueueUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	q, err := a.d.QoS.UpdateQueue(c.Request.Context(), actorMemberID(c), id, req.input())
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, q)
}

func (a *API) setQoSQueueStatus(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosQueueStatusReq
	if !bindJSON(c, &req) {
		return
	}
	q, err := a.d.QoS.SetQueueEnabled(c.Request.Context(), actorMemberID(c), id, *req.Enabled)
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, q)
}

func (a *API) deleteQoSQueue(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.QoS.DeleteQueue(c.Request.Context(), id); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func (a *API) bindQoSQueueKeys(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosBindKeysReq
	if !bindJSON(c, &req) {
		return
	}
	keyIDs := req.APIKeyIDs
	if keyIDs == nil {
		keyIDs = []int64{}
	}
	if err := a.d.QoS.BindQueueKeys(c.Request.Context(), actorMemberID(c), id, qos.BindKeysInput{
		APIKeyIDs: keyIDs,
		Mode:      req.Mode,
	}); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"bound": true})
}

func (a *API) unbindQoSQueueKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	keyID, ok := pathID(c, "key_id")
	if !ok {
		return
	}
	if err := a.d.QoS.UnbindQueueKey(c.Request.Context(), actorMemberID(c), id, keyID); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"unbound": true})
}

func (a *API) listQoSKeys(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid search")
		return
	}
	var teamID int64
	if raw := strings.TrimSpace(c.Query("team_id")); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid team_id")
			return
		}
		teamID = v
	}
	var queueID *int64
	if raw := strings.TrimSpace(c.Query("queue_id")); raw != "" {
		if raw == "0" {
			var zero int64
			queueID = &zero
		} else {
			v, ok := parseID(raw)
			if !ok {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid queue_id")
				return
			}
			queueID = &v
		}
	}
	unbound := false
	switch raw := strings.TrimSpace(strings.ToLower(c.Query("unbound"))); raw {
	case "", "0", "false":
	case "1", "true":
		unbound = true
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid unbound flag")
		return
	}
	var assignableForQueueID int64
	if raw := strings.TrimSpace(c.Query("assignable_for_queue_id")); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid assignable_for_queue_id")
			return
		}
		assignableForQueueID = v
	}

	items, total, err := a.d.QoS.ListBindableKeys(c.Request.Context(), qos.KeyQuery{
		TeamID:               teamID,
		QueueID:              queueID,
		Unbound:              unbound,
		AssignableForQueueID: assignableForQueueID,
		Search:               search,
		Page:                 pg.Page,
		PageSize:             pg.Size,
	})
	if err != nil {
		qosFail(c, err)
		return
	}
	if items == nil {
		items = []qos.BindableKey{}
	}
	response.Paginated(c, items, int64(total), pg.Page, pg.Size)
}

func (a *API) bindQoSQueueUsers(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosBindUsersReq
	if !bindJSON(c, &req) {
		return
	}
	userIDs := req.UserIDs
	if userIDs == nil {
		userIDs = []int64{}
	}
	if err := a.d.QoS.BindQueueUsers(c.Request.Context(), actorMemberID(c), id, qos.BindUsersInput{
		UserIDs: userIDs,
		Mode:    req.Mode,
	}); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"bound": true})
}

func (a *API) unbindQoSQueueUser(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	userID, ok := pathID(c, "user_id")
	if !ok {
		return
	}
	if err := a.d.QoS.UnbindQueueUser(c.Request.Context(), actorMemberID(c), id, userID); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"unbound": true})
}

func (a *API) listQoSUsers(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid search")
		return
	}
	var queueID *int64
	if raw := strings.TrimSpace(c.Query("queue_id")); raw != "" {
		if raw == "0" {
			var zero int64
			queueID = &zero
		} else {
			v, ok := parseID(raw)
			if !ok {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid queue_id")
				return
			}
			queueID = &v
		}
	}
	unbound := false
	switch raw := strings.TrimSpace(strings.ToLower(c.Query("unbound"))); raw {
	case "", "0", "false":
	case "1", "true":
		unbound = true
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid unbound flag")
		return
	}
	var assignableForQueueID int64
	if raw := strings.TrimSpace(c.Query("assignable_for_queue_id")); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid assignable_for_queue_id")
			return
		}
		assignableForQueueID = v
	}

	items, total, err := a.d.QoS.ListBindableUsers(c.Request.Context(), qos.UserQuery{
		QueueID:              queueID,
		Unbound:              unbound,
		AssignableForQueueID: assignableForQueueID,
		Search:               search,
		Page:                 pg.Page,
		PageSize:             pg.Size,
	})
	if err != nil {
		qosFail(c, err)
		return
	}
	if items == nil {
		items = []qos.BindableUser{}
	}
	response.Paginated(c, items, int64(total), pg.Page, pg.Size)
}

func (a *API) listQoSTemplates(c *gin.Context) {
	items, err := a.d.QoS.ListTemplates(c.Request.Context())
	if err != nil {
		qosFail(c, err)
		return
	}
	if items == nil {
		items = []qos.Template{}
	}
	response.Success(c, items)
}

func (a *API) createQoSTemplate(c *gin.Context) {
	var req qosTemplateCreateReq
	if !bindJSON(c, &req) {
		return
	}
	tpl, err := a.d.QoS.CreateTemplate(c.Request.Context(), actorMemberID(c), req.input())
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Created(c, tpl)
}

func (a *API) updateQoSTemplate(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosTemplateUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	tpl, err := a.d.QoS.UpdateTemplate(c.Request.Context(), actorMemberID(c), id, req.input())
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, tpl)
}

func (a *API) deleteQoSTemplate(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.QoS.DeleteTemplate(c.Request.Context(), id); err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func (a *API) listQoSVIPs(c *gin.Context) {
	vips, err := a.d.QoS.ListVIPs(c.Request.Context())
	if err != nil {
		qosFail(c, err)
		return
	}
	if vips.Users == nil {
		vips.Users = []qos.VIPUserItem{}
	}
	for i := range vips.Users {
		if vips.Users[i].Teams == nil {
			vips.Users[i].Teams = []string{}
		}
	}
	if vips.Keys == nil {
		vips.Keys = []qos.VIPKeyItem{}
	}
	response.Success(c, vips)
}

func (a *API) setUserVIP(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosUserVIPReq
	if !bindJSON(c, &req) {
		return
	}
	st, err := a.d.QoS.SetUserVIP(c.Request.Context(), id, *req.IsVIP)
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, gin.H{
		"user_id":        st.UserID,
		"is_vip":         st.IsVIP,
		"vip_granted_at": st.VIPGrantedAt,
	})
}

func (a *API) setAPIKeyQoS(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosAPIKeyUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	item, err := a.d.QoS.SetAPIKeyQoS(c.Request.Context(), actorMemberID(c), id, qos.APIKeyQoSInput{
		QueueID:           req.QueueID,
		IsVIP:             req.IsVIP,
		PerKeyMaxOverride: req.PerKeyMaxOverride,
		ClearPerKeyMax:    req.ClearPerKeyMax,
		RoutingPolicyID:   req.RoutingPolicyID,
	})
	if err != nil {
		qosFail(c, err)
		return
	}
	response.Success(c, item)
}

func normalizeModelCapacityDetail(d *qos.ModelCapacityDetail) {
	if d == nil {
		return
	}
	if d.GlobalMode == "" {
		d.GlobalMode = qos.ModeOff
	}
	if d.PrimarySources == nil {
		d.PrimarySources = []qos.ModelPrimarySourceCapacity{}
	}
	if d.Allocations == nil {
		d.Allocations = []qos.ModelOverrideEntry{}
	}
}

func (a *API) getQoSModelOverrides(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	detail, err := a.d.QoS.GetModelCapacityDetail(c.Request.Context(), id)
	if err != nil {
		qosFail(c, err)
		return
	}
	normalizeModelCapacityDetail(detail)
	response.Success(c, detail)
}

func (a *API) putQoSModelOverrides(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req qosModelOverridesReq
	if !bindJSON(c, &req) {
		return
	}
	overrides := make([]qos.ModelOverrideInput, 0, len(req.Overrides))
	for _, ov := range req.Overrides {
		overrides = append(overrides, qos.ModelOverrideInput{
			QueueID:        ov.QueueID,
			MinPct:         ov.MinPct,
			MaxPct:         ov.MaxPct,
			WaitDepthMode:  ov.WaitDepthMode,
			WaitDepthValue: ov.WaitDepthValue,
		})
	}
	detail, err := a.d.QoS.SetModelOverrides(c.Request.Context(), id, qos.SetModelOverridesInput{
		RowVersion:         req.RowVersion,
		QoSOverrideEnabled: *req.QoSOverrideEnabled,
		Overrides:          overrides,
	})
	if err != nil {
		qosFail(c, err)
		return
	}
	normalizeModelCapacityDetail(detail)
	response.Success(c, detail)
}

func (a *API) teamQoSSummary(c *gin.Context) {
	sc := scopeOf(c)
	if sc.Detail == nil || sc.Detail.Team.ID <= 0 {
		failReason(c, http.StatusForbidden, ReasonForbidden, "forbidden")
		return
	}
	summary, err := a.d.QoS.TeamSummary(c.Request.Context(), sc.Detail.Team.ID)
	if err != nil {
		qosFail(c, err)
		return
	}
	if summary.Keys == nil {
		summary.Keys = []qos.TeamKeyQoSInfo{}
	}
	if summary.Models == nil {
		summary.Models = []qos.TeamModelWaterline{}
	}
	response.Success(c, summary)
}
