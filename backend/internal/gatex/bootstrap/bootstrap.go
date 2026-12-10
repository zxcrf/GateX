// Package bootstrap creates the GateX root team, the first team admins and
// their memberships. It writes with plain SQL on purpose: it is called from
// internal/setup, so it imports only database/sql and gatex/domain (no store,
// no Ent) to keep that package light and avoid import cycles.
package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// DefaultRootName is the root team name used when none is given.
const DefaultRootName = "总部"

// BackfillLockID is the key of the transaction-scoped advisory lock taken by
// EnsureBackfill. It is the ASCII bytes "GATEX" followed by 0x00 0x00 0x01
// (0x4741544558000001). Postgres advisory locks share one key space per
// database, so it must differ from every other key in use:
//   - repository.migrationsAdvisoryLockID = 694208311321144027 (0x09a252c7f46baadb)
//   - securityaudit keys 579147893221901921 / ...922 (0x08098bf0bfe84661, ...62)
//
// Both are far from 0x4741544558000001 (= 5134477706984947713), and the
// migration runner uses the session-level pg_try_advisory_lock while this one is
// transaction-level, so they would not interact even in the same key space.
const BackfillLockID int64 = 0x4741544558000001

// ErrNoAdmin is returned by EnsureBackfill when the database has no live
// upstream admin row; nothing is changed.
var ErrNoAdmin = errors.New("gatex bootstrap: no upstream admin user")

// ErrNoUsableAdmin is returned by EnsureBackfill when an initial backfill would
// map zero admins (every admin was skipped). Everything, including the root
// team, is rolled back so the install never ends with a root nobody administers.
var ErrNoUsableAdmin = errors.New("gatex bootstrap: no upstream admin could be mapped")

// ErrEmailTaken is returned by CreateRoot when a GateX user with the admin's
// email already exists; an existing person is never reused.
var ErrEmailTaken = errors.New("gatex bootstrap: email belongs to an existing GateX person")

// DBTX is the subset of *sql.Tx / *sql.DB the bootstrap needs.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RootInput describes the first admin. NativeUserID must already exist in
// users (same transaction).
type RootInput struct {
	NativeUserID int64
	Email        string // real email; stored normalised
	PasswordHash string // the upstream admin row's bcrypt hash
	RootName     string // default DefaultRootName
}

// Created identifies the rows written for one admin.
type Created struct {
	RootTeamID   int64
	GatexUserID  int64
	MemberID     int64
	NativeUserID int64
	Email        string // normalised
}

// CreateRoot inserts the root team, a GateX user with the same password hash
// and a team_admin membership bound to NativeUserID. It never commits: the
// caller's transaction owns atomicity (the has-team constraint is deferred to
// commit, so the order of the inserts does not matter).
func CreateRoot(ctx context.Context, tx DBTX, in RootInput) (*Created, error) {
	email, err := checkEmail(in.Email)
	if err != nil {
		return nil, err
	}
	name := in.RootName
	if name == "" {
		name = DefaultRootName
	}
	if err := domain.ValidateTeamName(name); err != nil {
		return nil, err
	}
	taken, err := userExists(ctx, tx, email)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, fmt.Errorf("%w: %s", ErrEmailTaken, email)
	}
	teamID, err := insertRoot(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	userID, err := insertUser(ctx, tx, email, in.PasswordHash)
	if err != nil {
		return nil, err
	}
	memberID, err := insertMember(ctx, tx, userID, teamID, in.NativeUserID)
	if err != nil {
		return nil, err
	}
	if err := recordCompliance(ctx, tx, in.NativeUserID); err != nil {
		return nil, err
	}
	return &Created{RootTeamID: teamID, GatexUserID: userID, MemberID: memberID, NativeUserID: in.NativeUserID, Email: email}, nil
}

// Skipped is an admin that could not be mapped.
type Skipped struct {
	NativeUserID int64
	Email        string
	Reason       string
}

// BackfillResult reports what EnsureBackfill did. It never carries password
// hashes.
type BackfillResult struct {
	RootTeamID      int64
	RootCreated     bool
	UsersCreated    []int64 // gatex_users ids
	MembersCreated  []int64 // gatex_members ids
	AlreadyMapped   []int64 // admin native ids that already had a member
	SkippedInvalid  []Skipped
	NothingToChange bool
	// UnmappedAdmins lists live upstream admins without a member record when the
	// root already existed. They are only reported, never mapped: mapping is an
	// explicit platform-admin action.
	UnmappedAdmins []Skipped
}

type adminRow struct {
	id     int64
	email  string
	hash   string
	mapped bool
}

// EnsureBackfill bootstraps GateX on an existing install. It is idempotent and
// safe to call concurrently: everything runs in one transaction behind
// pg_advisory_xact_lock(BackfillLockID).
//
//   - Root team exists: nothing is created or mapped (a later admin must never be
//     tied automatically to a person someone else could have created). Unmapped
//     live admins are listed in UnmappedAdmins.
//   - No root yet: the root is created and every live admin with a valid email is
//     mapped as root team_admin through a NEW GateX user; an existing GateX user
//     is never reused (the admin is skipped). If no admin could be mapped the
//     whole transaction is rolled back and ErrNoUsableAdmin is returned (with
//     the result, so the caller can log SkippedInvalid).
//   - No live admin at all: ErrNoAdmin, nothing changed.
//
// Rows with role 'user' are never written.
func EnsureBackfill(ctx context.Context, db *sql.DB) (res *BackfillResult, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex bootstrap: begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, BackfillLockID); err != nil {
		return nil, fmt.Errorf("gatex bootstrap: advisory lock: %w", err)
	}

	admins, err := listAdmins(ctx, tx)
	if err != nil {
		return nil, err
	}
	if len(admins) == 0 {
		err = ErrNoAdmin
		return nil, err
	}

	res = &BackfillResult{}
	var rootID int64
	switch e := tx.QueryRowContext(ctx, `SELECT id FROM gatex_teams WHERE kind = 'root'`).Scan(&rootID); {
	case e == nil:
		res.RootTeamID, res.NothingToChange = rootID, true
		for _, a := range admins {
			if a.mapped {
				res.AlreadyMapped = append(res.AlreadyMapped, a.id)
			} else {
				res.UnmappedAdmins = append(res.UnmappedAdmins, Skipped{NativeUserID: a.id, Email: a.email, Reason: "not mapped; map explicitly"})
			}
		}
		err = commit(tx)
		return res, err
	case errors.Is(e, sql.ErrNoRows):
	default:
		err = fmt.Errorf("gatex bootstrap: find root: %w", e)
		return nil, err
	}

	if rootID, err = insertRoot(ctx, tx, DefaultRootName); err != nil {
		return nil, err
	}
	res.RootTeamID, res.RootCreated = rootID, true
	for _, a := range admins {
		email, vErr := checkEmail(a.email)
		if vErr != nil {
			res.SkippedInvalid = append(res.SkippedInvalid, Skipped{NativeUserID: a.id, Email: a.email, Reason: vErr.Error()})
			continue
		}
		taken, tErr := userExists(ctx, tx, email)
		if tErr != nil {
			err = tErr
			return nil, err
		}
		if taken {
			res.SkippedInvalid = append(res.SkippedInvalid, Skipped{NativeUserID: a.id, Email: a.email, Reason: "email belongs to an existing GateX person"})
			continue
		}
		userID, uErr := insertUser(ctx, tx, email, a.hash)
		if uErr != nil {
			err = uErr
			return nil, err
		}
		memberID, mErr := insertMember(ctx, tx, userID, rootID, a.id)
		if mErr != nil {
			err = mErr
			return nil, err
		}
		if cErr := recordCompliance(ctx, tx, a.id); cErr != nil {
			err = cErr
			return nil, err
		}
		res.UsersCreated = append(res.UsersCreated, userID)
		res.MembersCreated = append(res.MembersCreated, memberID)
	}
	if len(res.MembersCreated) == 0 {
		err = ErrNoUsableAdmin
		return res, err
	}
	err = commit(tx)
	return res, err
}

func listAdmins(ctx context.Context, tx *sql.Tx) ([]adminRow, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT u.id, u.email, u.password_hash, EXISTS (SELECT 1 FROM gatex_members m WHERE m.native_user_id = u.id)
FROM gatex_gateway_users u WHERE u.role = 'admin' AND u.deleted_at IS NULL ORDER BY u.id`)
	if err != nil {
		return nil, fmt.Errorf("gatex bootstrap: list admins: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []adminRow
	for rows.Next() {
		var a adminRow
		if err := rows.Scan(&a.id, &a.email, &a.hash, &a.mapped); err != nil {
			return nil, fmt.Errorf("gatex bootstrap: scan admin: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gatex bootstrap: list admins: %w", err)
	}
	return out, nil
}

func checkEmail(raw string) (string, error) {
	if err := domain.ValidateEmail(raw); err != nil {
		return "", fmt.Errorf("admin email %q cannot be used for the GateX team system (needs a normal address such as name@example.com, no spaces or invisible characters, domain with a dot): %w", raw, err)
	}
	return domain.NormalizeEmail(raw), nil
}

// insertRoot allocates the team id first so path ('/<id>/') is known, exactly
// as store.CreateRootTeam does.
func insertRoot(ctx context.Context, tx DBTX, name string) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence('teams', 'gatex_id'))`).Scan(&id); err != nil {
		return 0, fmt.Errorf("gatex bootstrap: allocate root id: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_teams (id, code, name, parent_id, kind, path, depth)
VALUES ($1, $2, $3, NULL, 'root', $4, 0)`, id, domain.RootCode, name, domain.RootPath(id)); err != nil {
		return 0, fmt.Errorf("gatex bootstrap: insert root team: %w", err)
	}
	return id, nil
}

func insertUser(ctx context.Context, tx DBTX, email, hash string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
INSERT INTO gatex_users (email, password_hash) VALUES ($1, $2) RETURNING id`, email, hash).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("gatex bootstrap: insert user: %w", err)
	}
	return id, nil
}

func userExists(ctx context.Context, tx DBTX, email string) (bool, error) {
	var one int
	switch e := tx.QueryRowContext(ctx, `SELECT 1 FROM gatex_users WHERE email = $1 AND deleted_at IS NULL`, email).Scan(&one); {
	case e == nil:
		return true, nil
	case errors.Is(e, sql.ErrNoRows):
		return false, nil
	default:
		return false, fmt.Errorf("gatex bootstrap: find user: %w", e)
	}
}

func insertMember(ctx context.Context, tx DBTX, userID, teamID, nativeID int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
VALUES ($1, $2, 'team_admin', $3) RETURNING id`, userID, teamID, nativeID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("gatex bootstrap: insert member: %w", err)
	}
	return id, nil
}

func commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("gatex bootstrap: commit: %w", err)
	}
	return nil
}
