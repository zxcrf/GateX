package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/audit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/calltrace"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// Reasons that are not carried by a service error.
const (
	ReasonNotFound                = "GATEX_NOT_FOUND"
	ReasonUnavailable             = "GATEX_UNAVAILABLE"
	ReasonInvalidRequest          = "GATEX_INVALID_REQUEST"
	ReasonBodyTooLarge            = "GATEX_BODY_TOO_LARGE"
	ReasonSessionInvalid          = "GATEX_SESSION_INVALID"
	ReasonForbidden               = "GATEX_FORBIDDEN"
	ReasonNotMember               = "GATEX_NOT_A_MEMBER"
	ReasonJWTRequired             = "GATEX_JWT_REQUIRED"
	ReasonPending                 = "GATEX_PROJECTION_PENDING"
	ReasonRevocationOpen          = "GATEX_REVOCATION_OPEN"
	ReasonPurgeIncomplete         = "GATEX_PURGE_INCOMPLETE"
	ReasonLogoutIncomplete        = "GATEX_LOGOUT_INCOMPLETE"
	ReasonPasswordResetIncomplete = "GATEX_PASSWORD_RESET_INCOMPLETE"
	ReasonRequestLogDisabled      = "GATEX_REQUEST_LOG_DISABLED"
	ReasonRequestLogNoDetail      = "GATEX_REQUEST_LOG_NO_DETAIL"
	ReasonRequestLogNotRecorded   = "GATEX_REQUEST_LOG_NOT_RECORDED"
	ReasonRequestLogUnavailable   = "GATEX_REQUEST_LOG_UNAVAILABLE"
	ReasonRequestLogBusy          = "GATEX_REQUEST_LOG_BUSY"
	ReasonJobScheduleNotFound     = "GATEX_JOB_SCHEDULE_NOT_FOUND"
	ReasonJobNotFound             = "GATEX_JOB_NOT_FOUND"
	ReasonJobNotRetryable         = "GATEX_JOB_NOT_RETRYABLE"
	reasonInternal                = "INTERNAL_ERROR"
)

// errKind selects how an entry is rendered.
type errKind int

const (
	kindPlain      errKind = iota
	kindRetryable          // 503 + Retry-After
	kindPending            // 202, the change is recorded
	kindWithReport         // 500 carrying the service's report as data
	kindWithData           // an ordinary refusal that carries data explaining it (not logged)
)

type errEntry struct {
	err    error
	status int
	reason string
	msg    string
	kind   errKind
}

// errTable is the single mapping from service errors to HTTP. Entries are
// matched in order with errors.Is, so a specific error must precede the more
// general error it also matches (ErrIdempotencyConflict before
// domain.ErrConflict, ErrRevocationOpen before ErrProjectionPending before
// ErrProjectionIncomplete, ...). errors_test.go fails when an exported Err*
// variable of the service packages is missing here.
var errTable = []errEntry{
	// --- teamsvc: projection outcomes (before the generic ones they also match)
	{err: teamsvc.ErrRevocationOpen, status: http.StatusInternalServerError, reason: ReasonRevocationOpen, msg: "a revoked grant is still active on some rows; see the report", kind: kindWithReport},
	{err: teamsvc.ErrPurgeIncomplete, status: http.StatusInternalServerError, reason: ReasonPurgeIncomplete, msg: "the team purge is incomplete; run it again or reconcile", kind: kindWithReport},
	{err: teamsvc.ErrLogoutIncomplete, status: http.StatusInternalServerError, reason: ReasonLogoutIncomplete, msg: "the forced logout is incomplete; run it again", kind: kindWithReport},
	{err: teamsvc.ErrPasswordResetIncomplete, status: http.StatusAccepted, reason: ReasonPasswordResetIncomplete, msg: "the password was changed but some sessions could not be ended; run force-logout", kind: kindPending},
	{err: teamsvc.ErrProjectionPending, status: http.StatusAccepted, reason: ReasonPending, msg: "the change is recorded and will converge", kind: kindPending},
	{err: teamsvc.ErrProjectionIncomplete, status: http.StatusInternalServerError, reason: "GATEX_PROJECTION_INCOMPLETE", msg: "the change is recorded but could not be applied to every row; reconcile"},

	// --- teamsvc: forbidden family (403)
	{err: teamsvc.ErrNotTeamAdmin, status: http.StatusForbidden, reason: "GATEX_NOT_TEAM_ADMIN", msg: "team administrator required"},
	{err: teamsvc.ErrPlatformOnly, status: http.StatusForbidden, reason: "GATEX_PLATFORM_ONLY", msg: "platform administrator only"},
	{err: teamsvc.ErrSelfTarget, status: http.StatusForbidden, reason: "GATEX_SELF_TARGET", msg: "you cannot target yourself"},
	{err: teamsvc.ErrOwnTeam, status: http.StatusForbidden, reason: "GATEX_OWN_TEAM", msg: "you cannot target your own team"},
	{err: teamsvc.ErrEscalation, status: http.StatusForbidden, reason: "GATEX_ESCALATION", msg: "groups exceed your own team's grants"},
	{err: teamsvc.ErrRootReserved, status: http.StatusForbidden, reason: "GATEX_ROOT_RESERVED", msg: "reserved for platform administrators"},
	{err: teamsvc.ErrForbidden, status: http.StatusForbidden, reason: ReasonForbidden, msg: "forbidden"},

	// --- teamsvc: conflicts and validation
	{err: teamsvc.ErrIdempotencyConflict, status: http.StatusConflict, reason: "GATEX_IDEMPOTENCY_CONFLICT", msg: "the idempotency key was used with different parameters"},
	{err: teamsvc.ErrUpstreamEmailTaken, status: http.StatusConflict, reason: "GATEX_SYNTHETIC_EMAIL_CONFLICT", msg: "the generated account address (team code plus email) is already taken"},
	{err: teamsvc.ErrPersonExists, status: http.StatusConflict, reason: "GATEX_PERSON_EXISTS", msg: "a person with this email already exists"},
	{err: teamsvc.ErrPersonHasBalance, status: http.StatusConflict, reason: "GATEX_PERSON_HAS_BALANCE", msg: "a removed membership still holds balance; reclaim it first", kind: kindWithData},
	{err: teamsvc.ErrMemberHasFrozenBalance, status: http.StatusConflict, reason: "GATEX_MEMBER_HAS_FROZEN_BALANCE", msg: "the member has a frozen balance that has not settled yet; try again later", kind: kindWithData},
	{err: teamsvc.ErrKeyAdminLocked, status: http.StatusForbidden, reason: teamsvc.KeyAdminLockedReason, msg: "this key was disabled by an administrator"},
	{err: teamsvc.ErrKeyImportUnavailable, status: http.StatusServiceUnavailable, reason: "GATEX_KEY_IMPORT_UNAVAILABLE", msg: "key import is not available"},
	{err: teamsvc.ErrTeamHasBalance, status: http.StatusConflict, reason: "GATEX_TEAM_HAS_BALANCE", msg: "a member of the team still holds balance; reclaim it first", kind: kindWithData},
	{err: teamsvc.ErrPersonHasMemberships, status: http.StatusConflict, reason: "GATEX_PERSON_HAS_MEMBERSHIPS", msg: "the person still has memberships; remove them first"},
	{err: teamsvc.ErrQuotasUnavailable, status: http.StatusServiceUnavailable, reason: "GATEX_PLATFORM_QUOTAS_UNAVAILABLE", msg: "the platform quota service is not available"},
	{err: teamsvc.ErrLimitsChanged, status: http.StatusConflict, reason: "GATEX_LIMITS_CHANGED", msg: "the member's limits were changed in the meantime; review the current values and try again", kind: kindWithData},
	{err: teamsvc.ErrQuotaNotFound, status: http.StatusNotFound, reason: "GATEX_PLATFORM_QUOTA_NOT_FOUND", msg: "the member has no quota for this platform"},
	{err: teamsvc.ErrCannotAddPerson, status: http.StatusConflict, reason: "GATEX_CANNOT_ADD_PERSON", msg: "this person cannot be added to the team"},
	{err: teamsvc.ErrPlatformAdminHolder, status: http.StatusConflict, reason: "GATEX_PLATFORM_ADMIN_HOLDER", msg: "a platform administrator cannot be demoted, disabled or removed through GateX"},
	{err: teamsvc.ErrTamperedAdminRow, status: http.StatusConflict, reason: "GATEX_TAMPERED_ADMIN_ROW", msg: "the member's upstream row has the admin role; fix it upstream first"},
	{err: teamsvc.ErrInsufficientBalance, status: http.StatusConflict, reason: "GATEX_INSUFFICIENT_BALANCE", msg: "insufficient balance"},
	{err: teamsvc.ErrRecipientBalanceNegative, status: http.StatusConflict, reason: "GATEX_RECIPIENT_BALANCE_NEGATIVE", msg: "the recipient's balance would remain negative"},
	{err: teamsvc.ErrMemberBalanceInsufficient, status: http.StatusConflict, reason: "GATEX_MEMBER_BALANCE_INSUFFICIENT", msg: "the member's balance is lower than the deduction"},
	{err: teamsvc.ErrInvalidInput, status: http.StatusBadRequest, reason: "GATEX_INVALID_INPUT", msg: "invalid input"},
	{err: teamsvc.ErrLockInTransaction, status: http.StatusInternalServerError, reason: reasonInternal, msg: "internal error"},

	// --- Portal menu
	{err: portalmenu.ErrInvalidInput, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid portal menu item"},
	{err: portalmenu.ErrHasChildren, status: http.StatusConflict, reason: "GATEX_PORTAL_MENU_HAS_CHILDREN", msg: "delete the menu group's children first"},

	// --- domain
	{err: domain.ErrNotFound, status: http.StatusNotFound, reason: ReasonNotFound, msg: "not found"},
	{err: domain.ErrRetryable, status: http.StatusServiceUnavailable, reason: "GATEX_RETRY", msg: "concurrent update, please retry", kind: kindRetryable},
	{err: domain.ErrInvalidTeamCode, status: http.StatusBadRequest, reason: "GATEX_INVALID_TEAM_CODE", msg: "invalid team code"},
	{err: domain.ErrReservedTeamCode, status: http.StatusBadRequest, reason: "GATEX_RESERVED_TEAM_CODE", msg: "this team code is reserved"},
	{err: domain.ErrInvalidEmail, status: http.StatusBadRequest, reason: "GATEX_INVALID_EMAIL", msg: "invalid email"},
	{err: domain.ErrEmailTooLong, status: http.StatusBadRequest, reason: "GATEX_EMAIL_TOO_LONG", msg: "the generated account address exceeds 255 characters"},
	{err: domain.ErrInvalidPath, status: http.StatusInternalServerError, reason: reasonInternal, msg: "internal error"},
	{err: domain.ErrDepthExceeded, status: http.StatusBadRequest, reason: "GATEX_DEPTH_EXCEEDED", msg: "team depth exceeds the maximum"},
	{err: domain.ErrCycle, status: http.StatusBadRequest, reason: "GATEX_CYCLE", msg: "a team cannot be moved under itself or its descendant"},
	{err: domain.ErrHasChildren, status: http.StatusConflict, reason: "GATEX_HAS_CHILDREN", msg: "the team has child teams"},
	{err: domain.ErrHasMembers, status: http.StatusConflict, reason: "GATEX_HAS_MEMBERS", msg: "the team has members"},
	{err: domain.ErrRootImmutable, status: http.StatusForbidden, reason: "GATEX_ROOT_IMMUTABLE", msg: "operation not allowed on the root team"},
	{err: domain.ErrImmutable, status: http.StatusInternalServerError, reason: reasonInternal, msg: "internal error"},
	{err: domain.ErrNoTeam, status: http.StatusConflict, reason: "GATEX_NO_TEAM", msg: "a person must keep at least one team"},
	{err: domain.ErrInvalidState, status: http.StatusConflict, reason: "GATEX_INVALID_STATE", msg: "invalid state transition"},
	{err: domain.ErrInvalidReference, status: http.StatusBadRequest, reason: "GATEX_INVALID_REFERENCE", msg: "a referenced object does not exist"},
	{err: domain.ErrTeamDisabled, status: http.StatusConflict, reason: "GATEX_TEAM_DISABLED", msg: "the team is disabled"},
	{err: domain.ErrTeamDeleted, status: http.StatusConflict, reason: "GATEX_TEAM_DELETED", msg: "the team is deleted"},
	{err: domain.ErrInvalidName, status: http.StatusBadRequest, reason: "GATEX_INVALID_NAME", msg: "invalid name"},
	{err: domain.ErrInvalidAmount, status: http.StatusBadRequest, reason: "GATEX_INVALID_AMOUNT", msg: "invalid amount"},
	{err: domain.ErrInvalidKind, status: http.StatusBadRequest, reason: "GATEX_INVALID_KIND", msg: "invalid transfer kind"},
	{err: domain.ErrInvalidGroups, status: http.StatusBadRequest, reason: "GATEX_INVALID_GROUPS", msg: "some groups do not exist or are deleted"},
	{err: domain.ErrConflict, status: http.StatusConflict, reason: "GATEX_CONFLICT", msg: "conflict"},

	// --- authsvc
	{err: authsvc.ErrInvalidCredentials, status: http.StatusUnauthorized, reason: "INVALID_CREDENTIALS", msg: "invalid email or password"},
	{err: authsvc.ErrSessionInvalid, status: http.StatusUnauthorized, reason: ReasonSessionInvalid, msg: "session is invalid or expired"},
	{err: authsvc.ErrTooManyAttempts, status: http.StatusTooManyRequests, reason: "GATEX_TOO_MANY_ATTEMPTS", msg: "too many attempts, please try again later"},
	{err: authsvc.ErrChallengeRequired, status: http.StatusForbidden, reason: "GATEX_CHALLENGE_REQUIRED", msg: "verification challenge required"},
	{err: authsvc.ErrTooManySessions, status: http.StatusTooManyRequests, reason: "GATEX_TOO_MANY_SESSIONS", msg: "too many team sessions, log out and in again"},
	{err: authsvc.ErrMemberNotFound, status: http.StatusNotFound, reason: "GATEX_MEMBER_NOT_FOUND", msg: "membership not found"},
	{err: authsvc.ErrPasswordChangeRequired, status: http.StatusForbidden, reason: "PASSWORD_CHANGE_REQUIRED", msg: "password change required"},
	{err: authsvc.ErrBackendMode, status: http.StatusConflict, reason: "GATEX_BACKEND_MODE", msg: "backend mode is enabled; team login is unavailable"},
	{err: authsvc.ErrTOTPRequired, status: http.StatusBadRequest, reason: "TOTP_REQUIRED", msg: "totp code required"},
	{err: authsvc.ErrTOTPInvalid, status: http.StatusBadRequest, reason: "TOTP_INVALID", msg: "invalid totp code"},
	{err: authsvc.ErrWrongOldPassword, status: http.StatusBadRequest, reason: "INVALID_OLD_PASSWORD", msg: "old password is incorrect"},
	{err: authsvc.ErrInvalidPassword, status: http.StatusBadRequest, reason: "INVALID_PASSWORD", msg: "password must be 8 to 72 bytes"},
	{err: authsvc.ErrPasswordUnchanged, status: http.StatusBadRequest, reason: "PASSWORD_UNCHANGED", msg: "new password must differ from the old one"},
	{err: authsvc.ErrClientIPRequired, status: http.StatusInternalServerError, reason: reasonInternal, msg: "internal error"},

	// --- session
	{err: session.ErrNotFound, status: http.StatusUnauthorized, reason: ReasonSessionInvalid, msg: "session is invalid or expired"},
	{err: session.ErrTooManyFamilies, status: http.StatusTooManyRequests, reason: "GATEX_TOO_MANY_SESSIONS", msg: "too many team sessions, log out and in again"},

	// --- usage
	{err: usage.ErrInvalidRange, status: http.StatusBadRequest, reason: "GATEX_INVALID_RANGE", msg: "end must be after start"},
	{err: usage.ErrRangeTooLarge, status: http.StatusBadRequest, reason: "GATEX_RANGE_TOO_LARGE", msg: "the time range exceeds 93 days"},
	{err: usage.ErrRollupWindowUnsupported, status: http.StatusBadRequest, reason: "GATEX_ROLLUP_WINDOW_UNSUPPORTED", msg: "the rollup summary cannot bucket this window exactly: use a whole-hour time zone and an hour-aligned range"},
	{err: usage.ErrHourlyRangeTooLarge, status: http.StatusBadRequest, reason: "GATEX_HOURLY_RANGE_TOO_LARGE", msg: "hourly buckets are limited to a range of 7 days"},
	{err: usage.ErrMinuteRangeTooLarge, status: http.StatusBadRequest, reason: "GATEX_MINUTE_RANGE_TOO_LARGE", msg: "minute buckets are limited to a range of 24 hours"},
	{err: usage.ErrInvalidGranularity, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "granularity must be day, hour or minute"},
	{err: usage.ErrProvidersRangeTooLarge, status: http.StatusBadRequest, reason: "GATEX_PROVIDERS_RANGE_TOO_LARGE", msg: "the provider distribution is limited to a range of 31 days"},
	{err: usage.ErrModelRequired, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "model is required"},
	{err: usage.ErrInvalidRanking, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid ranking query: check dim, usage, sort_by, sort_order, page and page_size"},
	{err: usage.ErrInvalidPivot, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid pivot query: check dim, period, sort_by, sort_order, page, page_size, team_id and unassigned"},
	{err: usage.ErrInvalidBusinessQuery, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid business board query: check period, date, dept_sort, key_mode, the limits and q"},
	{err: usage.ErrQueryTimeout, status: http.StatusServiceUnavailable, reason: "GATEX_USAGE_QUERY_TIMEOUT", msg: "the query took too long; narrow the time range or the filters"},
	{err: usage.ErrInvalidCursor, status: http.StatusBadRequest, reason: "GATEX_INVALID_CURSOR", msg: "invalid cursor"},
	{err: usage.ErrInvalidFilter, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid filter"},
	{err: usage.ErrBodyDisabled, status: http.StatusNotFound, reason: ReasonRequestLogDisabled, msg: "the request log is not enabled"},
	{err: usage.ErrBodyNoDetail, status: http.StatusNotFound, reason: ReasonRequestLogNoDetail, msg: "this kind of request has no stored detail"},
	{err: usage.ErrBodyNotRecorded, status: http.StatusNotFound, reason: ReasonRequestLogNotRecorded, msg: "no detail was recorded for this request"},
	{err: usage.ErrBodyUnavailable, status: http.StatusServiceUnavailable, reason: ReasonRequestLogUnavailable, msg: "the request log store is unavailable; try again later", kind: kindRetryable},
	{err: usage.ErrBodyBusy, status: http.StatusServiceUnavailable, reason: ReasonRequestLogBusy, msg: "too many request details are being read; try again shortly", kind: kindRetryable},

	// --- catalog
	// A reconciliation failure first: it wraps the step's cause, which may be a
	// source error. data carries the model (its last_publish_error) and the
	// account the step was about.
	{err: catalog.ErrReconcileFailed, status: http.StatusBadGateway, reason: "GATEX_MODEL_PUBLISH_FAILED", msg: "the public gateway could not be updated; the change is kept and a retry completes it", kind: kindWithData},
	{err: catalog.ErrNoUpstream, status: http.StatusServiceUnavailable, reason: "GATEX_MODEL_PUBLISH_UNAVAILABLE", msg: "publication is not available on this server"},
	{err: catalog.ErrNotPublishable, status: http.StatusBadRequest, reason: "GATEX_MODEL_NOT_PUBLISHABLE", msg: "the model cannot be published yet", kind: kindWithData},
	{err: catalog.ErrNotInProviderMapping, status: http.StatusBadRequest, reason: "GATEX_MODEL_SOURCE_NOT_IN_PROVIDER", msg: "the provider account does not serve this code with the source's upstream model; add the model to the provider first", kind: kindWithData},
	{err: catalog.ErrAccessConflict, status: http.StatusConflict, reason: "GATEX_MODEL_ACCESS_CONFLICT", msg: "a code or alias of the model is a variant of another served model's name and the two are not both open; the group allowlist could not tell them apart", kind: kindWithData},
	// A reconciliation cause: it reaches a handler wrapped in ErrReconcileFailed
	// (matched first, 502); listed for completeness.
	{err: catalog.ErrForeignPublicObject, status: http.StatusConflict, reason: "GATEX_PUBLIC_NAME_TAKEN", msg: "an upstream group or channel already uses GateX's public name; rename it"},
	{err: catalog.ErrModelNotFound, status: http.StatusNotFound, reason: "GATEX_MODEL_NOT_FOUND", msg: "model not found"},
	{err: catalog.ErrStale, status: http.StatusConflict, reason: "GATEX_MODEL_CHANGED", msg: "the model was changed in the meantime; reload and try again"},
	{err: catalog.ErrCodeTaken, status: http.StatusConflict, reason: "GATEX_MODEL_CODE_TAKEN", msg: "another model already uses this code", kind: kindWithData},
	// Aliases (映射): data.field "aliases" (or "model_id"), data.alias, data.reason
	// and, for a conflict, data.conflict_with. After ErrCodeTaken: a code taken
	// by an alias is a code error.
	{err: catalog.ErrAliasConflict, status: http.StatusConflict, reason: "GATEX_ALIAS_CONFLICT", msg: "the alias is already a name of another model, or a variant of one and the two models are not both open", kind: kindWithData},
	{err: catalog.ErrAliasInvalid, status: http.StatusBadRequest, reason: "GATEX_ALIAS_INVALID", msg: "invalid alias", kind: kindWithData},
	{err: catalog.ErrAliasTargetInvalid, status: http.StatusBadRequest, reason: "GATEX_ALIAS_TARGET_INVALID", msg: "an alias must point to an existing standard model", kind: kindWithData},
	{err: catalog.ErrAliasNotFound, status: http.StatusNotFound, reason: "GATEX_ALIAS_NOT_FOUND", msg: "alias not found"},
	{err: catalog.ErrAliasStale, status: http.StatusConflict, reason: "GATEX_ALIAS_CHANGED", msg: "the alias was changed in the meantime; reload and try again"},
	{err: catalog.ErrCodeLocked, status: http.StatusConflict, reason: "GATEX_MODEL_CODE_LOCKED", msg: "code and platform cannot change after the model was published"},
	{err: catalog.ErrVersionFrozen, status: http.StatusConflict, reason: "GATEX_MODEL_VERSION_FROZEN", msg: "the version was published in the meantime; reload and try again"},
	// Source errors carry data.account_id (the row they are about); checked
	// before ErrInvalidInput, which an invalid source also wraps.
	{err: catalog.ErrSourceExists, status: http.StatusConflict, reason: "GATEX_MODEL_SOURCE_EXISTS", msg: "the account is already a source of this model", kind: kindWithData},
	{err: catalog.ErrSourceNotFound, status: http.StatusNotFound, reason: "GATEX_MODEL_SOURCE_NOT_FOUND", msg: "source not found", kind: kindWithData},
	{err: catalog.ErrAccountNotFound, status: http.StatusBadRequest, reason: "GATEX_MODEL_ACCOUNT_NOT_FOUND", msg: "a source account does not exist", kind: kindWithData},
	{err: catalog.ErrAccountUnsupported, status: http.StatusBadRequest, reason: "GATEX_MODEL_ACCOUNT_UNSUPPORTED", msg: "only API key accounts can serve catalog models", kind: kindWithData},
	{err: catalog.ErrPlatformMismatch, status: http.StatusBadRequest, reason: "GATEX_MODEL_PLATFORM_MISMATCH", msg: "a source account is on another platform than the model", kind: kindWithData},
	{err: catalog.ErrAccountNotProvider, status: http.StatusBadRequest, reason: "GATEX_MODEL_ACCOUNT_NOT_PROVIDER", msg: "only model provider accounts can serve catalog models", kind: kindWithData},
	{err: catalog.ErrFallbackTargetInvalid, status: http.StatusBadRequest, reason: "GATEX_CATALOG_FALLBACK_TARGET_INVALID", msg: "invalid cross-model fallback target"},
	{err: catalog.ErrInvalidInput, status: http.StatusBadRequest, reason: "GATEX_MODEL_INVALID", msg: "invalid model field", kind: kindWithData},
	{err: catalog.ErrTooManySources, status: http.StatusBadRequest, reason: "GATEX_MODEL_TOO_MANY_SOURCES", msg: "a model has at most 50 sources"},
	{err: catalog.ErrNotDeletable, status: http.StatusConflict, reason: "GATEX_MODEL_NOT_DELETABLE", msg: "only a draft that was never published or a delisted model, with no publication or delist in progress, can be deleted"},
	{err: catalog.ErrInvalidTransition, status: http.StatusConflict, reason: "GATEX_MODEL_INVALID_STATE", msg: "this status change is not allowed now"},

	// --- usage audit
	{err: audit.ErrUnavailable, status: http.StatusConflict, reason: "GATEX_AUDIT_UNAVAILABLE", msg: "the request log is off; there is nothing to audit"},
	{err: audit.ErrNotReviewable, status: http.StatusConflict, reason: "GATEX_AUDIT_NO_MODEL", msg: "no review model is set"},
	{err: audit.ErrBusy, status: http.StatusConflict, reason: "GATEX_AUDIT_BUSY", msg: "this source is being reviewed already"},
	{err: audit.ErrNotFound, status: http.StatusNotFound, reason: "GATEX_AUDIT_NOT_FOUND", msg: "not found"},
	{err: audit.ErrInvalid, status: http.StatusBadRequest, reason: "GATEX_AUDIT_INVALID", msg: "invalid audit field", kind: kindWithData},
	{err: audit.ErrLLM, status: http.StatusBadGateway, reason: "GATEX_AUDIT_MODEL_FAILED", msg: "the review model did not answer", kind: kindWithData},

	// --- providers
	{err: providers.ErrNotFound, status: http.StatusNotFound, reason: "GATEX_PROVIDER_NOT_FOUND", msg: "provider not found"},
	{err: providers.ErrInvalidInput, status: http.StatusBadRequest, reason: "GATEX_PROVIDER_INVALID", msg: "invalid provider field", kind: kindWithData},
	{err: providers.ErrCodePublished, status: http.StatusConflict, reason: "GATEX_PROVIDER_CODE_PUBLISHED", msg: "a code published in the model catalog from this account cannot be removed or sent to another upstream model; delist it or change its source first", kind: kindWithData},
	{err: providers.ErrChanged, status: http.StatusConflict, reason: "GATEX_PROVIDER_CHANGED", msg: "the provider was changed in the meantime; reload it and try again"},
	{err: providers.ErrDisabled, status: http.StatusConflict, reason: "GATEX_PROVIDER_DISABLED", msg: "the account is disabled; enable it instead of recovering it"},
	{err: providers.ErrDiscoverUnavailable, status: http.StatusServiceUnavailable, reason: "GATEX_PROVIDER_DISCOVERY_UNAVAILABLE", msg: "reading the upstream's models is not available on this server"},
	{err: providers.ErrDiscoverUnsupported, status: http.StatusUnprocessableEntity, reason: "GATEX_PROVIDER_DISCOVERY_UNSUPPORTED", msg: "this platform has no model list to read; add the models by hand"},
	{err: providers.ErrDiscoverConfig, status: http.StatusUnprocessableEntity, reason: "GATEX_PROVIDER_DISCOVERY_CONFIG", msg: "the Base URL or API Key cannot be used to read models; check the address and the key"},
	{err: providers.ErrDiscoverAuth, status: http.StatusBadGateway, reason: "GATEX_PROVIDER_DISCOVERY_AUTH", msg: "the upstream refused the API Key"},
	{err: providers.ErrDiscoverNoList, status: http.StatusBadGateway, reason: "GATEX_PROVIDER_DISCOVERY_NO_LIST", msg: "the upstream has no model list endpoint; add the models by hand"},
	{err: providers.ErrDiscoverTimeout, status: http.StatusGatewayTimeout, reason: "GATEX_PROVIDER_DISCOVERY_TIMEOUT", msg: "the upstream did not answer in time"},
	{err: providers.ErrDiscoverUnreachable, status: http.StatusBadGateway, reason: "GATEX_PROVIDER_DISCOVERY_UNREACHABLE", msg: "the upstream could not be reached or gave no usable model list"},
	{err: providers.ErrDiscoverUpstream, status: http.StatusBadGateway, reason: "GATEX_PROVIDER_DISCOVERY_UPSTREAM", msg: "the upstream answered with an error"},
	{err: providers.ErrCreateIncomplete, status: http.StatusInternalServerError, reason: "GATEX_PROVIDER_CREATE_INCOMPLETE", msg: "the account was created upstream but could not be recorded nor removed again; it is not a provider (its id is in the server log)"},
	{err: providers.ErrEditIncomplete, status: http.StatusInternalServerError, reason: "GATEX_PROVIDER_EDIT_INCOMPLETE", msg: "the account was changed upstream but its provider record was not, and the change could not be undone; check the account"},

	// --- ratelimit (ErrInvalidPolicy is rendered with its detail by failRate)
	// --- member model grants
	{err: grants.ErrModelNotFound, status: http.StatusNotFound, reason: "GATEX_GRANT_MODEL_NOT_FOUND", msg: "model not found"},
	{err: grants.ErrNotGrantable, status: http.StatusConflict, reason: "GATEX_GRANT_MODEL_OPEN", msg: "the model is open to every member; set its access to granted first"},
	{err: grants.ErrMemberNotFound, status: http.StatusNotFound, reason: "GATEX_GRANT_MEMBER_NOT_FOUND", msg: "member not found"},
	{err: grants.ErrInvalidInput, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid grant request"},
	{err: ratelimit.ErrInvalidPolicy, status: http.StatusBadRequest, reason: "GATEX_RATE_INVALID_POLICY", msg: "invalid rate-limit policy"},
	{err: ratelimit.ErrNameTaken, status: http.StatusConflict, reason: "GATEX_RATE_POLICY_NAME_TAKEN", msg: "a policy with this name already exists"},
	{err: ratelimit.ErrDefaultConflict, status: http.StatusConflict, reason: "GATEX_RATE_DEFAULT_CONFLICT", msg: "another policy became the default at the same time; reload and retry"},
	{err: ratelimit.ErrPolicyInUse, status: http.StatusConflict, reason: "GATEX_RATE_POLICY_IN_USE", msg: "the policy is still bound to members or keys; unbind them first"},
	{err: ratelimit.ErrPolicyNotFound, status: http.StatusNotFound, reason: "GATEX_RATE_POLICY_NOT_FOUND", msg: "rate-limit policy not found"},
	{err: ratelimit.ErrTargetNotFound, status: http.StatusNotFound, reason: "GATEX_RATE_TARGET_NOT_FOUND", msg: "the member or key does not exist"},
	{err: ratelimit.ErrInvalidTarget, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid binding target"},

	// --- routing policies
	{err: routing.ErrPolicyNotFound, status: http.StatusNotFound, reason: "GATEX_ROUTING_POLICY_NOT_FOUND", msg: "routing policy not found"},
	{err: routing.ErrPolicyCodeTaken, status: http.StatusConflict, reason: "GATEX_ROUTING_POLICY_CODE_TAKEN", msg: "a routing policy with this code already exists"},
	{err: routing.ErrPolicyNameTaken, status: http.StatusConflict, reason: "GATEX_ROUTING_POLICY_NAME_TAKEN", msg: "a routing policy with this name already exists"},
	{err: routing.ErrPolicyInUse, status: http.StatusConflict, reason: "GATEX_ROUTING_POLICY_IN_USE", msg: "routing policy is still referenced by active queues or templates", kind: kindWithData},
	{err: routing.ErrPolicyBuiltinLocked, status: http.StatusConflict, reason: "GATEX_ROUTING_POLICY_BUILTIN_LOCKED", msg: "built-in policy code cannot be changed or deleted"},
	{err: routing.ErrDefaultCannotDisable, status: http.StatusConflict, reason: "GATEX_ROUTING_DEFAULT_CANNOT_DISABLE", msg: "the default routing policy cannot be disabled or deleted"},
	{err: routing.ErrInvalidInput, status: http.StatusBadRequest, reason: "GATEX_INVALID_INPUT", msg: "invalid routing policy input", kind: kindWithData},

	// --- scenario qos queues
	{err: qos.ErrQueueNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_QUEUE_NOT_FOUND", msg: "qos queue not found"},
	{err: qos.ErrQueueCodeTaken, status: http.StatusConflict, reason: "GATEX_QOS_QUEUE_CODE_TAKEN", msg: "a qos queue with this code already exists"},
	{err: qos.ErrQueueNameTaken, status: http.StatusConflict, reason: "GATEX_QOS_QUEUE_NAME_TAKEN", msg: "a qos queue with this name already exists"},
	{err: qos.ErrDefaultQueueLocked, status: http.StatusConflict, reason: "GATEX_QOS_DEFAULT_QUEUE_LOCKED", msg: "default queue cannot be disabled, deleted, or modified in min_pct"},
	{err: qos.ErrMinPctExceeded, status: http.StatusConflict, reason: "GATEX_QOS_MIN_PCT_EXCEEDED", msg: "sum of enabled non-default queue min_pct exceeds 100"},
	{err: qos.ErrTemplateNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_TEMPLATE_NOT_FOUND", msg: "qos template not found"},
	{err: qos.ErrTemplateCodeTaken, status: http.StatusConflict, reason: "GATEX_QOS_TEMPLATE_CODE_TAKEN", msg: "a qos template with this code already exists"},
	{err: qos.ErrTemplateNameTaken, status: http.StatusConflict, reason: "GATEX_QOS_TEMPLATE_NAME_TAKEN", msg: "a qos template with this name already exists"},
	{err: qos.ErrPolicyNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_POLICY_NOT_FOUND", msg: "routing policy not found"},
	{err: qos.ErrUserNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_USER_NOT_FOUND", msg: "user not found"},
	{err: qos.ErrAPIKeyNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_API_KEY_NOT_FOUND", msg: "api key not found"},
	{err: qos.ErrModelNotFound, status: http.StatusNotFound, reason: "GATEX_QOS_MODEL_NOT_FOUND", msg: "catalog model not found"},
	{err: qos.ErrModelChanged, status: http.StatusConflict, reason: "GATEX_QOS_MODEL_CHANGED", msg: "catalog model was changed concurrently; reload and try again"},
	{err: qos.ErrFallbackSourceUnlimited, status: http.StatusConflict, reason: "GATEX_QOS_FALLBACK_SOURCE_UNLIMITED", msg: "overflow_mode fallback requires all enabled fallback sources to configure concurrency > 0"},
	{err: qos.ErrInvalidInput, status: http.StatusBadRequest, reason: "GATEX_QOS_INVALID_INPUT", msg: "invalid qos input", kind: kindWithData},

	// --- call trace
	{err: calltrace.ErrForbidden, status: http.StatusForbidden, reason: "GATEX_CALL_TRACE_FORBIDDEN", msg: "call trace belongs to another team"},
	{err: calltrace.ErrNotFound, status: http.StatusNotFound, reason: "GATEX_CALL_TRACE_NOT_FOUND", msg: "call trace not found"},
	{err: calltrace.ErrInvalidSamplingMode, status: http.StatusBadRequest, reason: "GATEX_CALL_TRACE_INVALID_SAMPLING_MODE", msg: "sampling_mode must be all, abnormal, or off"},

	// --- platform job queue (gatex/jobs operation surface)
	{err: jobs.ErrUnknownSchedule, status: http.StatusNotFound, reason: ReasonJobScheduleNotFound, msg: "schedule not found"},
	{err: jobs.ErrJobNotFound, status: http.StatusNotFound, reason: ReasonJobNotFound, msg: "job not found"},
	{err: jobs.ErrJobNotRetryable, status: http.StatusConflict, reason: ReasonJobNotRetryable, msg: "the job cannot be made runnable again; reload it and try again"},
	{err: jobs.ErrDisabled, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the job queue is disabled on this server"},
	{err: jobs.ErrNotStarted, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the job queue is not started"},
	{err: jobs.ErrInvalidArgument, status: http.StatusBadRequest, reason: ReasonInvalidRequest, msg: "invalid job operation parameter"},

	// --- bootstrap
	{err: bootstrap.ErrNoAdmin, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the team system is not available"},
	{err: bootstrap.ErrNoUsableAdmin, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the team system is not available"},
	{err: bootstrap.ErrEmailTaken, status: http.StatusConflict, reason: "GATEX_CONFLICT", msg: "conflict"},

	// --- upstream errors that reach the handlers through authsvc
	{err: service.ErrTotpTooManyAttempts, status: http.StatusTooManyRequests, reason: "TOTP_TOO_MANY_ATTEMPTS", msg: "too many verification attempts, please try again later"},

	// --- request lifecycle
	{err: context.DeadlineExceeded, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the request timed out"},
	{err: context.Canceled, status: http.StatusServiceUnavailable, reason: ReasonUnavailable, msg: "the request was cancelled"},
}

// Mapped is the HTTP rendering of an error.
type Mapped struct {
	Status int
	Reason string
	// Message is safe to show to the client.
	Message string
	Kind    errKind
	// Known is false for errors that are not in the table (rendered as 500).
	Known bool
}

// MapError resolves err through the table.
func MapError(err error) Mapped {
	for i := range errTable {
		e := &errTable[i]
		if errors.Is(err, e.err) {
			return Mapped{Status: e.status, Reason: e.reason, Message: e.msg, Kind: e.kind, Known: true}
		}
	}
	// A typed upstream error below 500 is user-facing by design: keep its status
	// and reason, and use only the typed error's own message (never a wrapped
	// cause). Everything else stays a generic 500.
	var ae *infraerrors.ApplicationError
	if errors.As(err, &ae) && ae.Code >= 400 && ae.Code < 500 && ae.Reason != "" {
		return Mapped{Status: int(ae.Code), Reason: ae.Reason, Message: ae.Message, Known: true}
	}
	return Mapped{Status: http.StatusInternalServerError, Reason: reasonInternal, Message: "internal error"}
}

func requestID(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	id, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	return id
}

// fail renders err and aborts. data is the service's partial result: it is
// attached for the outcomes that carry a report (pending, revocation open,
// purge incomplete) and dropped for everything else.
func fail(c *gin.Context, err error, data any) {
	m := MapError(err)
	body := response.Response{Code: m.Status, Message: m.Message, Reason: m.Reason}
	switch m.Kind {
	case kindPending:
		if data == nil {
			data = gin.H{}
		}
		body.Code = 0
		body.Data = data
		c.AbortWithStatusJSON(m.Status, body)
		return
	case kindWithReport:
		slog.Error("gatex: incomplete operation", "reason", m.Reason, "request_id", requestID(c), "route", c.FullPath(), "error", logredact.RedactText(err.Error()))
		body.Data = data
	case kindWithData:
		body.Data = data
	case kindRetryable:
		c.Header("Retry-After", "1")
	}
	var memberErr *grants.MemberError
	if errors.As(err, &memberErr) {
		// A grant request stopped at this member (the dialog marks it).
		body.Metadata = map[string]string{"member_id": strconv.FormatInt(memberErr.MemberID, 10)}
	}
	if errors.Is(err, authsvc.ErrTooManyAttempts) {
		// The throttle reports when the window allows another attempt.
		var ae *infraerrors.ApplicationError
		if errors.As(err, &ae) {
			if secs := ae.Metadata[authsvc.RetryAfterMetadataKey]; secs != "" {
				c.Header("Retry-After", secs)
				body.Metadata = map[string]string{authsvc.RetryAfterMetadataKey: secs}
			}
		}
	}
	if !m.Known {
		rid := requestID(c)
		slog.Error("gatex: unhandled error", "request_id", rid, "method", c.Request.Method, "route", c.FullPath(), "error", logredact.RedactText(err.Error()))
		if rid != "" {
			body.Metadata = map[string]string{"request_id": rid}
		}
	}
	c.AbortWithStatusJSON(m.Status, body)
}

// failReason renders a fixed error outside the service error vocabulary.
func failReason(c *gin.Context, status int, reason, msg string) {
	c.AbortWithStatusJSON(status, response.Response{Code: status, Message: msg, Reason: reason})
}
