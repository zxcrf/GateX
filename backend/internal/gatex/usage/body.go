package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// The stored request and response bodies of one request (the request log,
// package reqlog, in Elasticsearch), reached from its metadata row in
// PostgreSQL: a usage record (usage_logs) or a failed request (ops_error_logs).
// They are far more sensitive than the row, so the rule is narrower than the
// record's own: the owner of the request, a team admin whose scope holds the
// owner's member row (only while the operator allows it), and the platform
// admin. Everyone else gets domain.ErrNotFound, exactly like a row that does
// not exist.

var (
	// ErrBodyDisabled: the request log is off (or misconfigured) on this server.
	ErrBodyDisabled = errors.New("gatex usage: the request log is disabled")
	// ErrBodyNoDetail: this kind of request never has a stored body (usage rows
	// of WebSocket turns, video, audio, realtime, standalone web search, ...;
	// error rows without a client request id or an API key owner).
	ErrBodyNoDetail = errors.New("gatex usage: this kind of request has no stored body")
	// ErrBodyNotRecorded: the record could have a body but none is stored
	// (dropped, not written yet, or past its retention).
	ErrBodyNotRecorded = errors.New("gatex usage: no body was recorded for this request")
	// ErrBodyUnavailable: the store of the bodies could not be read.
	ErrBodyUnavailable = errors.New("gatex usage: the request log store is unavailable")
	// ErrBodyBusy: other large bodies are being read (reqlog's read budget);
	// try again shortly.
	ErrBodyBusy = errors.New("gatex usage: too many large bodies are being read")
)

// Why RecordBody answered domain.ErrNotFound. The causes are for the server's
// own log only: a client must never be able to tell them apart.
const (
	BodyCauseMissing  = "record_missing"
	BodyCauseRefused  = "not_allowed"
	BodyCauseMismatch = "document_mismatch"
)

// bodyNotFound is domain.ErrNotFound with its cause attached.
type bodyNotFound struct{ cause string }

func (e *bodyNotFound) Error() string { return domain.ErrNotFound.Error() }
func (e *bodyNotFound) Unwrap() error { return domain.ErrNotFound }

// BodyNotFoundCause returns the cause of a not-found answer of RecordBody
// ("" when err carries none).
func BodyNotFoundCause(err error) string {
	var e *bodyNotFound
	if errors.As(err, &e) {
		return e.cause
	}
	return ""
}

// BodyFetcher reads one stored document; *reqlog.Service implements it.
type BodyFetcher interface {
	Fetch(ctx context.Context, id string, at time.Time) (*reqlog.Document, error)
}

// BodyAccess configures RecordBody. The zero value means "disabled".
type BodyAccess struct {
	// Fetcher is nil while the request log is off.
	Fetcher BodyFetcher
	// TeamAdminRead lets team admins read the bodies of members in their scope.
	TeamAdminRead bool
}

// SetBodyAccess installs the configuration; the module calls it once at startup.
func (s *Service) SetBodyAccess(a BodyAccess) { s.body.Store(&a) }

// BodyAccess reports whether stored bodies can be read at all and whether team
// admins may read their members' bodies.
func (s *Service) BodyAccess() (enabled, teamAdminRead bool) {
	a := s.body.Load()
	if a == nil {
		return false, false
	}
	return a.Fetcher != nil, a.TeamAdminRead
}

// BodyCaller is who asks for a body.
type BodyCaller struct {
	// ScopePath is the path of the caller's team (the root for the platform).
	ScopePath string
	Platform  bool
	TeamAdmin bool
	// NativeUserID is the caller's own upstream user in the current team.
	NativeUserID int64
}

// How a caller was allowed to read a body (BodyRead.Access, and the audit entry).
const (
	BodyAccessPlatform  = "platform"
	BodyAccessSelf      = "self"
	BodyAccessTeamAdmin = "team_admin"
)

// Which kind of row a body was reached from (BodyRead.Source, and the audit entry).
const (
	BodySourceUsage = "usage_record"
	BodySourceError = "error_record"
)

// BodyRead is a stored document together with the row it belongs to.
type BodyRead struct {
	Source      string // BodySourceUsage or BodySourceError
	RecordID    int64  // usage_logs.id or ops_error_logs.id
	RequestID   string // usage_logs.request_id, or ops_error_logs.client_request_id
	OwnerUserID int64  // whose data was read
	APIKeyID    int64
	CreatedAt   time.Time
	Access      string
	Document    *reqlog.Document
}

type bodyRow struct {
	id, userID, apiKeyID int64
	requestID            string
	createdAt            time.Time
}

// RecordBody returns the stored body of usage record id for caller.
//
// Order: the feature switch; then the authorisation (platform: any row; the
// caller's own row; a team admin, when allowed, for a row that Record would
// show it), where every refusal is domain.ErrNotFound; then, for a caller that
// may see the row, the kind of request (ErrBodyNoDetail), the fetch
// (ErrBodyNotRecorded / ErrBodyUnavailable) and the check that the document
// really belongs to the row (domain.ErrNotFound otherwise).
func (s *Service) RecordBody(ctx context.Context, caller BodyCaller, id int64) (*BodyRead, error) {
	access := s.body.Load()
	if access == nil || access.Fetcher == nil {
		return nil, ErrBodyDisabled
	}
	row, err := s.bodyRow(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &BodyRead{Source: BodySourceUsage, RecordID: row.id, RequestID: row.requestID, OwnerUserID: row.userID, APIKeyID: row.apiKeyID, CreatedAt: row.createdAt}
	inScope := func() (bool, error) {
		// The single-statement scope check of Record: the owner must be a member
		// row inside the caller's scope and not an upstream-admin row.
		if _, err := s.Record(ctx, caller.ScopePath, false, id); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}
	if err := authorizeBody(caller, access, row.userID, inScope, out); err != nil {
		return nil, err
	}

	// From here on the caller is allowed to see the row, so telling it what kind
	// of row it is reveals nothing new.
	docID, ok := reqlog.UsageDocumentID(row.requestID)
	if !ok {
		return nil, ErrBodyNoDetail
	}
	return s.fetchBody(ctx, access, docID, row, out)
}

// ErrorBody returns the stored body of the failed request ops_error_logs.id =
// id for caller, under the same rule as RecordBody: the platform admin, the
// owner of the request, a team admin (when allowed) whose scope holds the
// owner's member row. A row without an owner or a client request id has no
// body (ErrBodyNoDetail, told only to a caller that may see the row: the
// platform admin).
func (s *Service) ErrorBody(ctx context.Context, caller BodyCaller, id int64) (*BodyRead, error) {
	access := s.body.Load()
	if access == nil || access.Fetcher == nil {
		return nil, ErrBodyDisabled
	}
	row, err := s.errorBodyRow(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &BodyRead{Source: BodySourceError, RecordID: row.id, RequestID: row.requestID, OwnerUserID: row.userID, APIKeyID: row.apiKeyID, CreatedAt: row.createdAt}
	inScope := func() (bool, error) { return s.errorRowInScope(ctx, caller.ScopePath, id) }
	if err := authorizeBody(caller, access, row.userID, inScope, out); err != nil {
		return nil, err
	}
	docID := strings.TrimSpace(row.requestID)
	if docID == "" || row.userID <= 0 {
		return nil, ErrBodyNoDetail
	}
	return s.fetchBody(ctx, access, docID, row, out)
}

// authorizeBody decides who may read the body of a row owned by owner (an
// upstream user id, 0 when the row has none) and records how in out.Access.
// Every refusal is domain.ErrNotFound. inScope is asked only for a team admin.
func authorizeBody(caller BodyCaller, access *BodyAccess, owner int64, inScope func() (bool, error), out *BodyRead) error {
	switch {
	case caller.Platform:
		out.Access = BodyAccessPlatform
	case caller.NativeUserID > 0 && owner > 0 && owner == caller.NativeUserID:
		out.Access = BodyAccessSelf
	case caller.TeamAdmin && access.TeamAdminRead && owner > 0:
		ok, err := inScope()
		if err != nil {
			return err
		}
		if !ok {
			return &bodyNotFound{BodyCauseRefused}
		}
		out.Access = BodyAccessTeamAdmin
	default:
		return &bodyNotFound{BodyCauseRefused}
	}
	return nil
}

// fetchBody reads the document of docID and checks that it is the row's. The
// document it returns holds reqlog's read budget until the caller releases it
// (reqlog.Document.Release).
func (s *Service) fetchBody(ctx context.Context, access *BodyAccess, docID string, row *bodyRow, out *BodyRead) (*BodyRead, error) {
	doc, err := access.Fetcher.Fetch(ctx, docID, row.createdAt)
	switch {
	case errors.Is(err, reqlog.ErrNotRecorded):
		return nil, ErrBodyNotRecorded
	case errors.Is(err, reqlog.ErrBusy):
		return nil, ErrBodyBusy
	case err != nil:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrBodyUnavailable, err)
	}
	// A document under this id that was written for another user or key is not
	// this row's body. An error row may have no key (apiKeyID 0): the user
	// decides alone then.
	if doc.UserID != row.userID || (row.apiKeyID > 0 && doc.APIKeyID != row.apiKeyID) {
		doc.Release()
		return nil, &bodyNotFound{BodyCauseMismatch}
	}
	out.Document = doc
	return out, nil
}

// errorBodyRow reads the few columns of an ops_error_logs row that ErrorBody
// decides on. user_id and api_key_id are NULL for requests that never
// authenticated (0 here).
func (s *Service) errorBodyRow(ctx context.Context, id int64) (*bodyRow, error) {
	var r bodyRow
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT e.id, COALESCE(e.user_id, 0), COALESCE(e.api_key_id, 0),
       COALESCE(e.client_request_id, ''), e.created_at
FROM ops_error_logs e WHERE e.id = $1`, id).Scan(&r.id, &r.userID, &r.apiKeyID, &r.requestID, &r.createdAt)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &bodyNotFound{BodyCauseMissing}
	}
	if err != nil {
		return nil, fmt.Errorf("gatex usage: error body: %w", err)
	}
	r.createdAt = r.createdAt.UTC()
	return &r, nil
}

// errorRowInScope is recordScopeQuery's rule for an ops_error_logs row: its
// upstream user is a member row (soft-deleted ones included) of a team under
// scopePath, and not an upstream-admin row.
func (s *Service) errorRowInScope(ctx context.Context, scopePath string, id int64) (bool, error) {
	if domain.ValidatePath(scopePath) != nil {
		return false, nil
	}
	var found bool
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM ops_error_logs e
  JOIN gatex_members m ON m.native_user_id = e.user_id
  JOIN gatex_teams t ON t.id = m.team_id
  WHERE e.id = $1 AND t.path LIKE $2 || '%'
    AND NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin'))`, id, scopePath).Scan(&found)
	})
	if err != nil {
		return false, fmt.Errorf("gatex usage: error body scope: %w", err)
	}
	return found, nil
}

// bodyRow reads the few columns of a usage row that RecordBody decides on.
func (s *Service) bodyRow(ctx context.Context, id int64) (*bodyRow, error) {
	var r bodyRow
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT ul.id, ul.user_id, ul.api_key_id, COALESCE(ul.request_id, ''), ul.created_at
FROM usage_logs ul WHERE ul.id = $1`, id).Scan(&r.id, &r.userID, &r.apiKeyID, &r.requestID, &r.createdAt)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &bodyNotFound{BodyCauseMissing}
	}
	if err != nil {
		return nil, fmt.Errorf("gatex usage: record body: %w", err)
	}
	r.createdAt = r.createdAt.UTC()
	return &r, nil
}
