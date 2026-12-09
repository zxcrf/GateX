package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

func (a *API) listUsers(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	f := store.ListUsersFilter{Search: strings.TrimSpace(c.Query("search"))}
	if len(f.Search) > 100 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid search")
		return
	}
	switch s := c.Query("status"); s {
	case "":
	case domain.StatusActive, domain.StatusDisabled:
		f.Status = s
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid status")
		return
	}
	ps, total, err := a.d.Team.ListPeople(c.Request.Context(), scopeOf(c).Actor, f, pg.store())
	if err != nil {
		fail(c, err, nil)
		return
	}
	items := mapSlice(ps, toPersonListItem)
	if a.d.QoS != nil && len(items) > 0 {
		userIDs := make([]int64, len(items))
		for i := range items {
			userIDs[i] = items[i].ID
		}
		vips, err := a.d.QoS.UserVIPMap(c.Request.Context(), userIDs)
		if err != nil {
			fail(c, err, nil)
			return
		}
		for i := range items {
			if st, ok := vips[items[i].ID]; ok {
				items[i].IsVIP = st.IsVIP
				items[i].VIPGrantedAt = st.VIPGrantedAt
			}
		}
	}
	response.Paginated(c, items, int64(total), pg.Page, pg.Size)
}

func (a *API) userMemberships(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	vs, err := a.d.Team.ListPersonMemberships(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, mapSlice(vs, toMemberView))
}

func (a *API) forceLogoutUser(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	res, err := a.d.Team.ForceLogoutPerson(c.Request.Context(), scopeOf(c).Actor, id)
	if res != nil {
		logRowFailures(c, res.Failed)
	}
	if err != nil {
		fail(c, err, toPersonLogout(res))
		return
	}
	response.Success(c, toPersonLogout(res))
}

type patchUserReq struct {
	Status string `json:"status" binding:"required,oneof=active disabled"`
}

func (a *API) patchUser(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req patchUserReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := a.d.Team.SetPersonStatus(c.Request.Context(), scopeOf(c).Actor, id, req.Status)
	if err != nil {
		fail(c, err, personStatusData(res))
		return
	}
	response.Success(c, personStatusData(res))
}

func personStatusData(r *teamsvc.PersonStatusResult) any {
	if r == nil {
		return nil
	}
	return personStatusDTO{AdminRowUntouched: r.AdminRowUntouched, SkippedProtected: r.SkippedProtected}
}

type resetPasswordReq struct {
	TempPassword string `json:"temp_password" binding:"max=200"`
}

func (a *API) resetPassword(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req resetPasswordReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	pw, err := a.d.Team.ResetPersonPassword(c.Request.Context(), scopeOf(c).Actor, id, req.TempPassword)
	if err != nil {
		// A partial failure still carries the password (202): it is shown only
		// here and the old one no longer works.
		var inc *teamsvc.PasswordResetIncompleteError
		if pw != "" && errors.As(err, &inc) {
			logRowFailures(c, inc.Failed)
			slog.Warn("gatex: password reset incomplete", "request_id", requestID(c), "route", c.FullPath(),
				"error", logredact.RedactText(err.Error()))
			fail(c, err, resetPasswordDTO{TempPassword: pw, Failed: mapSlice(inc.Failed, toLogoutFailure)})
			return
		}
		fail(c, err, nil)
		return
	}
	// Shown once; the person must change it at the next login.
	response.Success(c, resetPasswordDTO{TempPassword: pw, SessionsRevoked: true, Failed: []rowFailureDTO{}})
}

type mintReq struct {
	Amount         float64 `json:"amount" binding:"required,gt=0,lte=1000000000"`
	Notes          string  `json:"notes" binding:"max=500"`
	IdempotencyKey string  `json:"idempotency_key" binding:"max=100"`
}

func (a *API) mint(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req mintReq
	if !bindJSON(c, &req) {
		return
	}
	key, err := idempotencyKey(c.GetHeader("Idempotency-Key"), req.IdempotencyKey)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "the Idempotency-Key header and idempotency_key disagree")
		return
	}
	t, err := a.d.Team.Mint(c.Request.Context(), scopeOf(c).Actor, teamsvc.MintInput{
		MemberID: id, Amount: req.Amount, Notes: strings.TrimSpace(req.Notes), IdempotencyKey: key})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toLedger(t))
}

// deduct takes balance off a member's upstream row (POST /admin/members/:id/deduct),
// the counterpart of mint; same body and idempotency rules.
func (a *API) deduct(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req mintReq
	if !bindJSON(c, &req) {
		return
	}
	key, err := idempotencyKey(c.GetHeader("Idempotency-Key"), req.IdempotencyKey)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "the Idempotency-Key header and idempotency_key disagree")
		return
	}
	t, err := a.d.Team.Deduct(c.Request.Context(), scopeOf(c).Actor, teamsvc.DeductInput{
		MemberID: id, Amount: req.Amount, Notes: strings.TrimSpace(req.Notes), IdempotencyKey: key})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toLedger(t))
}

func (a *API) contain(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	res, err := a.d.Team.ContainTamperedAdminRow(c.Request.Context(), scopeOf(c).Actor, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, containDTO{Demoted: res.Demoted, Status: res.Status, SessionsRevoked: res.SessionsRevoked, PasswordRotated: res.PasswordRotated})
}

type resolvedPersonDTO struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Deleted     bool   `json:"deleted"`
}

type resolvedTeamDTO struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

type resolvedDTO struct {
	NativeUserID int64  `json:"native_user_id"`
	MemberID     int64  `json:"member_id"`
	MemberStatus string `json:"member_status"`
	// MemberPurged: the member row is purged or claimed for purge.
	MemberPurged bool              `json:"member_purged"`
	Person       resolvedPersonDTO `json:"person"`
	Team         resolvedTeamDTO   `json:"team"`
}

type resolveResp struct {
	Resolved []resolvedDTO `json:"resolved"`
	Unknown  []int64       `json:"unknown"`
}

func toResolved(r store.ResolvedNativeUser) resolvedDTO {
	return resolvedDTO{NativeUserID: r.NativeUserID, MemberID: r.MemberID, MemberStatus: r.MemberStatus, MemberPurged: r.MemberPurged,
		Person: resolvedPersonDTO{ID: r.PersonID, Email: r.PersonEmail, DisplayName: r.PersonDisplayName, Deleted: r.PersonDeleted},
		Team:   resolvedTeamDTO{ID: r.TeamID, Code: r.TeamCode, Name: r.TeamName, Path: r.TeamPath, Deleted: r.TeamDeleted}}
}

// resolveNativeUsers maps upstream user ids to their person and team (platform
// only). A read: GET ?ids=1,2,3 (comma-separated). The parameter is required;
// an empty value is an empty question.
func (a *API) resolveNativeUsers(c *gin.Context) {
	raw, given := c.GetQuery("ids")
	if !given {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "ids is required")
		return
	}
	ids := []int64{}
	if raw = strings.TrimSpace(raw); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid ids")
				return
			}
			ids = append(ids, id)
		}
	}
	res, err := a.d.Team.ResolveNativeUsers(c.Request.Context(), scopeOf(c).Actor, ids)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, resolveResp{Resolved: mapSlice(res.Resolved, toResolved), Unknown: res.Unknown})
}

// nativeUserMatchDTO is one upstream user found by searchNativeUsers: its own
// address, and the member row, person and team behind it (null: an upstream
// user GateX does not manage).
type nativeUserMatchDTO struct {
	NativeUserID int64        `json:"native_user_id"`
	Email        string       `json:"email"`
	Deleted      bool         `json:"deleted"`
	Resolved     *resolvedDTO `json:"resolved"`
}

func toNativeUserMatch(m store.NativeUserMatch) nativeUserMatchDTO {
	out := nativeUserMatchDTO{NativeUserID: m.NativeUserID, Email: m.NativeEmail, Deleted: m.NativeDeleted}
	if m.MemberID != 0 {
		r := toResolved(m.ResolvedNativeUser)
		out.Resolved = &r
	}
	return out
}

// searchNativeUsers finds upstream users by the person's e-mail or display
// name, or the upstream address or username (platform only): the user filter
// of the platform-wide call and error lists. A read: GET ?q=; an empty q finds
// nothing.
func (a *API) searchNativeUsers(c *gin.Context) {
	rows, err := a.d.Team.SearchNativeUsers(c.Request.Context(), scopeOf(c).Actor, c.Query("q"))
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, mapSlice(rows, toNativeUserMatch))
}

type reconcileReq struct {
	ScopePath       string `json:"scope_path" binding:"max=200"`
	ContainTampered bool   `json:"contain_tampered"`
}

func (a *API) reconcile(c *gin.Context) {
	var req reconcileReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	actor := scopeOf(c).Actor
	path := req.ScopePath
	if path == "" {
		path = actor.Scope()
	} else if err := domain.ValidatePath(path); err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid scope_path")
		return
	}
	rep, err := a.d.Team.ReconcileWith(c.Request.Context(), actor, path, teamsvc.ReconcileOptions{ContainTampered: req.ContainTampered})
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toReconcile(rep))
}

func (a *API) pending(c *gin.Context) {
	st, err := a.d.Team.PendingStats(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, pendingDTO{Count: st.Count, OldestAgeSeconds: st.OldestAge.Seconds(), MaxAttempts: st.MaxAttempts})
}

type drainReq struct {
	Limit int `json:"limit" binding:"gte=0,lte=1000"`
}

// defaultDrainLimit is the batch size of one manual drain.
const defaultDrainLimit = 200

func (a *API) drain(c *gin.Context) {
	var req drainReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	if req.Limit == 0 {
		req.Limit = defaultDrainLimit
	}
	rep, err := a.d.Team.DrainPending(c.Request.Context(), req.Limit)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, drainDTO{Attempted: rep.Attempted, Drained: rep.Drained, Failed: rep.Failed, Remaining: rep.Remaining, OldestAgeSeconds: rep.OldestAge.Seconds()})
}

func (a *API) preflight(c *gin.Context) {
	ws := a.d.Preflight(c.Request.Context())
	if ws == nil {
		ws = []WarningDTO{}
	}
	response.Success(c, ws)
}
