package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

type contextResp struct {
	Member    selectedMemberCtx `json:"member"`
	Team      teamViewCtx       `json:"team"`
	Role      string            `json:"role"`
	Platform  bool              `json:"platform"`
	ScopeRoot int64             `json:"scope_root"`
	// RequestLog tells the UI whether stored request bodies can be read.
	RequestLog requestLogCaps `json:"request_log"`
	// HigressImport: the Higress import is switched on in the configuration
	// (gatex.higress_import.enabled) and the caller is the platform
	// administrator, so the console shows 「Higress 迁移」.
	HigressImport bool `json:"higress_import"`
}

type selectedMemberCtx struct {
	ID           int64  `json:"id"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	NativeUserID int64  `json:"native_user_id"`
}

type teamViewCtx struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
	Path string `json:"path"`
}

func (a *API) context(c *gin.Context) {
	sc := scopeOf(c)
	res, err := a.d.Team.Context(c.Request.Context(), sc.Actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := contextResp{Role: res.Role, Platform: res.Platform, RequestLog: a.requestLogCaps(sc),
		HigressImport: res.Platform && a.d.HigressImport != nil}
	if res.ScopeRoot != nil {
		out.ScopeRoot = res.ScopeRoot.ID
	}
	// The caller's own row: the service reports it for team members; the
	// platform admin's comes from the scope resolution (root-team admin row).
	m, t := res.Member, res.Team
	if m == nil && sc.Detail != nil {
		m, t = &sc.Detail.Member, &sc.Detail.Team
	}
	if m != nil {
		out.Member = selectedMemberCtx{ID: m.ID, Role: m.Role, Status: m.Status, NativeUserID: m.NativeUserID}
	}
	if t != nil {
		out.Team = teamViewCtx{ID: t.ID, Code: t.Code, Name: t.Name, Path: t.Path}
	}
	response.Success(c, out)
}

func (a *API) listTeams(c *gin.Context) {
	ts, err := a.d.Team.ListTeamSummaries(c.Request.Context(), scopeOf(c).Actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, mapSlice(ts, toTeamListItem))
}

type createTeamReq struct {
	ParentID int64  `json:"parent_id" binding:"required,gt=0"`
	Code     string `json:"code" binding:"required,max=64"`
	Name     string `json:"name" binding:"required,max=100"`
}

func (a *API) createTeam(c *gin.Context) {
	var req createTeamReq
	if !bindJSON(c, &req) {
		return
	}
	t, err := a.d.Team.CreateTeam(c.Request.Context(), scopeOf(c).Actor, req.ParentID, strings.TrimSpace(req.Code), strings.TrimSpace(req.Name))
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Created(c, toTeam(*t))
}

func (a *API) getTeam(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	t, err := a.d.Team.GetTeam(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toTeam(*t))
}

type patchTeamReq struct {
	Name   *string `json:"name" binding:"omitempty,min=1,max=100"`
	Status *string `json:"status" binding:"omitempty,oneof=active disabled"`
}

type patchTeamResp struct {
	teamDTO
	SkippedProtected int `json:"skipped_protected,omitempty"`
}

// patchTeam changes exactly one of name or status per call, so that each
// request is one service call and cannot half-apply.
func (a *API) patchTeam(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchTeamReq
	if !bindJSON(c, &req) {
		return
	}
	if (req.Name == nil) == (req.Status == nil) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "provide exactly one of name or status")
		return
	}
	ctx, actor := c.Request.Context(), scopeOf(c).Actor
	var skipped int
	var err error
	if req.Name != nil {
		err = a.d.Team.RenameTeam(ctx, actor, id, strings.TrimSpace(*req.Name))
	} else {
		var res *teamsvc.TeamStatusResult
		res, err = a.d.Team.SetTeamStatus(ctx, actor, id, *req.Status)
		if res != nil {
			skipped = res.SkippedProtected
		}
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	t, err := a.d.Team.GetTeam(ctx, actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, patchTeamResp{teamDTO: toTeam(*t), SkippedProtected: skipped})
}

type moveTeamReq struct {
	NewParentID int64 `json:"new_parent_id" binding:"required,gt=0"`
}

func (a *API) moveTeam(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req moveTeamReq
	if !bindJSON(c, &req) {
		return
	}
	if err := a.d.Team.MoveTeam(c.Request.Context(), scopeOf(c).Actor, id, req.NewParentID); err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{})
}

func (a *API) deleteTeam(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	rep, err := a.d.Team.DeleteTeam(c.Request.Context(), scopeOf(c).Actor, id)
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

func statusFilter(c *gin.Context) (store.StatusFilter, bool) {
	switch s := c.Query("status"); s {
	case "":
		return store.NonRemoved, true
	case "all":
		return store.AllStatuses, true
	case domain.StatusActive, domain.StatusDisabled, domain.StatusRemoved:
		return store.OnlyStatus(s), true
	}
	failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid status")
	return store.StatusFilter{}, false
}

func (a *API) listMembers(c *gin.Context) {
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
	sf, ok := statusFilter(c)
	if !ok {
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(q) > teamsvc.MaxMemberQueryLen || !utf8.ValidString(q) || strings.ContainsRune(q, 0) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid q")
		return
	}
	role := c.Query("role")
	if role != "" && !domain.ValidRole(role) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid role")
		return
	}
	vs, total, err := a.d.Team.ListMembers(c.Request.Context(), scopeOf(c).Actor, id,
		teamsvc.MemberQuery{Subtree: sub, Status: sf, Query: q, Role: role, Page: pg.store()})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(vs, toMemberView), int64(total), pg.Page, pg.Size)
}

type createMemberReq struct {
	Email        string `json:"email" binding:"required,max=254"`
	DisplayName  string `json:"display_name" binding:"max=100"`
	Role         string `json:"role" binding:"omitempty,oneof=team_admin team_member"`
	TempPassword string `json:"temp_password" binding:"max=200"`
}

func (a *API) createMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req createMemberReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.CreateMember(c.Request.Context(), scopeOf(c).Actor, req.input(id))
	if res != nil && a.d.QoS != nil {
		a.d.QoS.ScheduleChanged()
	}
	createdMember(c, res, err)
}

func (r createMemberReq) input(teamID int64) teamsvc.CreateMemberInput {
	return teamsvc.CreateMemberInput{TeamID: teamID, Email: strings.TrimSpace(r.Email),
		DisplayName: strings.TrimSpace(r.DisplayName), Role: r.Role, TempPassword: r.TempPassword}
}

// createdMember answers a member creation.
func createdMember(c *gin.Context, res *teamsvc.CreateMemberResult, err error) {
	if err != nil {
		if res != nil && res.TempPassword != "" {
			// The person exists and the password is shown only here: a retry
			// would take the existing-person path. The service enqueued the
			// projection in the creating transaction (teamsvc members.go,
			// createMembership), so the row converges; answer 202 with the data.
			if !errors.Is(err, teamsvc.ErrProjectionPending) {
				slog.Warn("gatex: member created but the follow-up step failed", "request_id", requestID(c),
					"route", c.FullPath(), "error", logredact.RedactText(err.Error()))
				err = &teamsvc.ProjectionPendingError{Err: err}
			}
			fail(c, err, toCreateMember(res))
			return
		}
		if errors.Is(err, teamsvc.ErrProjectionPending) && res != nil {
			fail(c, err, toCreateMember(res))
			return
		}
		fail(c, err, nil)
		return
	}
	response.Created(c, toCreateMember(res))
}

func (a *API) getMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	v, err := a.d.Team.GetMember(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toMemberView(*v))
}

type patchMemberReq struct {
	Role   *string `json:"role" binding:"omitempty,oneof=team_admin team_member"`
	Status *string `json:"status" binding:"omitempty,oneof=active disabled"`
}

func (a *API) patchMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchMemberReq
	if !bindJSON(c, &req) {
		return
	}
	if (req.Role == nil) == (req.Status == nil) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "provide exactly one of role or status")
		return
	}
	ctx, actor := c.Request.Context(), scopeOf(c).Actor
	var err error
	if req.Role != nil {
		err = a.d.Team.SetMemberRole(ctx, actor, id, *req.Role)
	} else {
		err = a.d.Team.SetMemberStatus(ctx, actor, id, *req.Status)
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	v, err := a.d.Team.GetMember(ctx, actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toMemberView(*v))
}

func (a *API) removeMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	res, err := a.d.Team.RemoveMember(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		if held := heldData(err); held != nil { // a hold that has not settled
			fail(c, err, held)
			return
		}
		fail(c, err, removeData(res))
		return
	}
	response.Success(c, removeData(res))
}

func removeData(r *teamsvc.RemoveResult) any {
	if r == nil {
		return nil
	}
	return removeResultDTO{PersonDisabled: r.PersonDisabled, AdminRowUntouched: r.AdminRowUntouched, ReclaimedAmount: r.Reclaimed}
}

func (a *API) forceLogoutMember(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Team.ForceLogoutMember(c.Request.Context(), scopeOf(c).Actor, id); err != nil {
		fail(c, err, nil)
		return
	}
	if a.d.SharedSession != nil {
		if err := a.d.SharedSession.RevokeMember(c.Request.Context(), id); err != nil {
			fail(c, err, nil)
			return
		}
	}
	response.Success(c, gin.H{})
}

func (a *API) memberKeys(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	sc := scopeOf(c)
	ks, total, err := a.d.Team.ListMemberKeys(c.Request.Context(), sc.Actor, id, pg.Page, pg.Size)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, a.enrichTeamKeys(c.Request.Context(), ks, sc.Platform), total, pg.Page, pg.Size)
}

type balanceReq struct {
	Amount         float64 `json:"amount" binding:"required,gt=0,lte=1000000000"`
	Direction      string  `json:"direction" binding:"required,oneof=grant reclaim"`
	Notes          string  `json:"notes" binding:"max=500"`
	IdempotencyKey string  `json:"idempotency_key" binding:"max=100"`
}

// idempotencyKey merges the standard Idempotency-Key header with the body
// field. They may both be sent when equal; different values are ambiguous and
// rejected rather than silently preferring one.
func idempotencyKey(header, body string) (string, error) {
	header, body = strings.TrimSpace(header), strings.TrimSpace(body)
	switch {
	case header != "" && body != "" && header != body:
		return "", errors.New("conflicting idempotency keys")
	case header != "":
		return header, nil
	}
	return body, nil
}

func (a *API) memberBalance(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req balanceReq
	if !bindJSON(c, &req) {
		return
	}
	key, err := idempotencyKey(c.GetHeader("Idempotency-Key"), req.IdempotencyKey)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "the Idempotency-Key header and idempotency_key disagree")
		return
	}
	t, err := a.d.Team.Transfer(c.Request.Context(), scopeOf(c).Actor, teamsvc.TransferInput{
		MemberID: id, Amount: req.Amount, Direction: req.Direction, Notes: strings.TrimSpace(req.Notes), IdempotencyKey: key})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toLedger(t))
}

// transferFilter reads from/to; a date-only "to" is inclusive of that day.
func transferFilter(c *gin.Context) (store.TransferFilter, bool) {
	return ledgerFilter(c, "from", "to")
}

// ledgerFilter is transferFilter with the names of the two bounds. Every ledger
// listing also takes kind (transfer|reclaim|mint|deduct), which the service validates.
func ledgerFilter(c *gin.Context, fromName, toName string) (store.TransferFilter, bool) {
	f := store.TransferFilter{Kind: c.Query("kind")}
	loc := queryLocation(c)
	if raw := c.Query(fromName); raw != "" {
		t, _, err := parseTimeParam(raw, loc)
		if err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+fromName)
			return f, false
		}
		f.From = &t
	}
	if raw := c.Query(toName); raw != "" {
		t, dateOnly, err := parseTimeParam(raw, loc)
		if err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+toName)
			return f, false
		}
		if dateOnly {
			t = t.AddDate(0, 0, 1)
		}
		f.To = &t
	}
	return f, true
}

func (a *API) memberTransfers(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	f, ok := transferFilter(c)
	if !ok {
		return
	}
	ts, total, err := a.d.Team.ListMemberTransfers(c.Request.Context(), scopeOf(c).Actor, id, f, pg.store())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(ts, toTransferView), int64(total), pg.Page, pg.Size)
}

func (a *API) teamTransfers(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	f, ok := transferFilter(c)
	if !ok {
		return
	}
	ts, total, err := a.d.Team.ListTransfers(c.Request.Context(), scopeOf(c).Actor, id, f, pg.store())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Paginated(c, mapSlice(ts, toTransferView), int64(total), pg.Page, pg.Size)
}

func (a *API) getGroups(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	gs, err := a.d.Team.GetTeamGroups(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, mapSlice(gs, toTeamGroup))
}

type putGroupsReq struct {
	GroupIDs []int64 `json:"group_ids" binding:"required,max=1000,dive,gt=0"`
}

func (a *API) putGroups(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req putGroupsReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.SetTeamGroups(c.Request.Context(), scopeOf(c).Actor, id, req.GroupIDs)
	if res != nil {
		logRowFailures(c, res.Failed)
	}
	if err != nil {
		fail(c, err, toGrantResult(res))
		return
	}
	response.Success(c, toGrantResult(res))
}

// defaultUsageWindow applies when start and end are both absent.
const defaultUsageWindow = 30 * 24 * time.Hour

func (a *API) teamUsage(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	start, end, ok := usageRange(c, false, queryLocation(c))
	if !ok {
		return
	}
	res, err := a.d.Usage.TeamUsage(c.Request.Context(), scopeOf(c).Actor.Scope(), scopeOf(c).Platform, id, sub, start, end)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) teamCounts(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	m, err := a.d.Team.Counts(c.Request.Context(), scopeOf(c).Actor, id, sub)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, m)
}
