package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// Target types of a binding.
const (
	TargetMember = "member"
	TargetAPIKey = "api_key"
)

// Errors of the policy store (mapped to HTTP in httpapi).
var (
	ErrNameTaken      = errors.New("ratelimit: a policy with this name already exists")
	ErrPolicyInUse    = errors.New("ratelimit: the policy still has bindings")
	ErrPolicyNotFound = errors.New("ratelimit: policy not found")
	ErrTargetNotFound = errors.New("ratelimit: the member or key does not exist")
	ErrInvalidTarget  = errors.New("ratelimit: invalid binding target")
	// ErrDefaultConflict: another policy took the default flag concurrently.
	ErrDefaultConflict = errors.New("ratelimit: another policy became the default at the same time")
)

// PolicyUse is a policy with the number of its bindings.
type PolicyUse struct {
	Policy
	Members int
	Keys    int
}

// Binding is one subject bound to a policy, with what the list shows of it.
type Binding struct {
	ID         int64
	PolicyID   int64
	PolicyName string
	TargetType string
	// TargetID is the GateX member id or the upstream API key id.
	TargetID int64
	// NativeUserID is the member row (upstream user) of a member target, or the
	// key's owner row. 0 when unknown.
	NativeUserID int64
	// For a member: the person and team; for a key: its name and the owner.
	KeyName      string
	Email        string
	DisplayName  string
	TeamID       int64
	TeamName     string
	MemberStatus string
	// Gone: the member was removed or the key deleted (the binding is inert).
	Gone      bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BindingFilter narrows ListBindings. Zero values mean "any".
type BindingFilter struct {
	PolicyID   int64
	TargetType string
	Search     string // email, display name, key name (case-insensitive substring)
}

// pgStore is the SQL side.
type pgStore struct{ db *sql.DB }

const policyCols = `p.id, p.name, p.description, p.request_rules, p.token_rules, p.schedules, p.timezone, p.is_default, p.created_at, p.updated_at`

func scanPolicy(sc interface{ Scan(...any) error }, extra ...any) (*Policy, error) {
	var p Policy
	var req, tok, sched []byte
	dst := append([]any{&p.ID, &p.Name, &p.Description, &req, &tok, &sched, &p.Timezone, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt}, extra...)
	if err := sc.Scan(dst...); err != nil {
		return nil, err
	}
	// A hand-edited list that does not parse reads as no rules (the snapshot
	// logs it); an administrator can still see and fix the policy.
	_ = applyStored(&p, req, tok, sched)
	return &p, nil
}

// applyStored sets p's rules, periods and zone from the stored columns
// (p.Timezone already scanned). Whatever does not parse or validate is left
// empty (no rules, no periods) and the error says what it was. A zone that
// does not resolve takes the periods with it: read in some other zone they
// would switch at the wrong hour, and differently per replica.
func applyStored(p *Policy, req, tok, sched []byte) error {
	r, rerr := parseRules(req, tok)
	if rerr != nil {
		r = Rules{Request: []Rule{}, Token: []Rule{}}
	}
	p.Rules = r
	sc, serr := parseSchedules(sched)
	if serr != nil {
		sc = []Schedule{}
	}
	var zerr error
	if p.Timezone != "" {
		if p.loc, zerr = LoadZone(p.Timezone); zerr != nil {
			sc = []Schedule{}
		}
	}
	p.Schedules = sc
	return errors.Join(rerr, serr, zerr)
}

// badPolicy reports a stored policy whose rules cannot be applied.
type badPolicy func(p *Policy, err error)

// loadSnapshot reads every policy and binding (small tables) and the member
// rows the default policy may apply to. A policy whose stored rules or periods
// do not parse or validate (a hand edit) is loaded without them and reported
// to bad; the rest load as usual.
func (s *pgStore) loadSnapshot(ctx context.Context, bad badPolicy) (*snapshot, error) {
	snap := emptySnapshot()
	rows, err := s.db.QueryContext(ctx, `SELECT `+policyCols+` FROM gatex_rate_policies p`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p Policy
		var req, tok, sched []byte
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &req, &tok, &sched, &p.Timezone, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if perr := applyStored(&p, req, tok, sched); perr != nil && bad != nil {
			bad(&p, perr)
		}
		snap.policies[p.ID] = &p
		if p.IsDefault {
			snap.def = p.ID
		}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	// The default applies only to upstream users behind a live GateX member
	// row, never to an upstream account GateX does not manage.
	rows, err = s.db.QueryContext(ctx, `SELECT native_user_id FROM gatex_members WHERE deleted_at IS NULL AND status <> 'removed'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var native int64
		if err := rows.Scan(&native); err != nil {
			_ = rows.Close()
			return nil, err
		}
		snap.active[native] = struct{}{}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	// Bindings of removed members and deleted keys are inert.
	rows, err = s.db.QueryContext(ctx, `SELECT b.policy_id, b.target_type, COALESCE(m.native_user_id, 0), COALESCE(k.id, 0)
FROM gatex_rate_bindings b
LEFT JOIN gatex_members m ON m.id = b.member_id AND m.deleted_at IS NULL AND m.status <> 'removed'
LEFT JOIN api_keys k ON k.id = b.api_key_id AND k.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var pid, native, key int64
		var typ string
		if err := rows.Scan(&pid, &typ, &native, &key); err != nil {
			_ = rows.Close()
			return nil, err
		}
		switch {
		case typ == TargetMember && native > 0:
			snap.members[native] = pid
		case typ == TargetAPIKey && key > 0:
			snap.keys[key] = pid
		}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	return snap, nil
}

// parseRules decodes and validates the two stored rule lists.
func parseRules(req, tok []byte) (Rules, error) {
	var r Rules
	var err error
	if r.Request, err = unmarshalRules(req); err != nil {
		return Rules{}, fmt.Errorf("request_rules: %w", err)
	}
	if r.Token, err = unmarshalRules(tok); err != nil {
		return Rules{}, fmt.Errorf("token_rules: %w", err)
	}
	return r.Normalize()
}

func closeRows(rows *sql.Rows) error {
	err := rows.Err()
	if cerr := rows.Close(); err == nil {
		err = cerr
	}
	return err
}

func (s *pgStore) listPolicies(ctx context.Context) ([]PolicyUse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+policyCols+`,
  (SELECT COUNT(*) FROM gatex_rate_bindings b WHERE b.policy_id = p.id AND b.target_type = 'member'),
  (SELECT COUNT(*) FROM gatex_rate_bindings b WHERE b.policy_id = p.id AND b.target_type = 'api_key')
FROM gatex_rate_policies p ORDER BY p.is_default DESC, lower(p.name), p.id`)
	if err != nil {
		return nil, err
	}
	out := []PolicyUse{}
	for rows.Next() {
		var u PolicyUse
		p, err := scanPolicy(rows, &u.Members, &u.Keys)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		u.Policy = *p
		out = append(out, u)
	}
	return out, closeRows(rows)
}

func (s *pgStore) getPolicy(ctx context.Context, id int64) (*PolicyUse, error) {
	var u PolicyUse
	p, err := scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyCols+`,
  (SELECT COUNT(*) FROM gatex_rate_bindings b WHERE b.policy_id = p.id AND b.target_type = 'member'),
  (SELECT COUNT(*) FROM gatex_rate_bindings b WHERE b.policy_id = p.id AND b.target_type = 'api_key')
FROM gatex_rate_policies p WHERE p.id = $1`, id), &u.Members, &u.Keys)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, err
	}
	u.Policy = *p
	return &u, nil
}

// PolicyInput is the writable part of a policy.
type PolicyInput struct {
	Name        string
	Description string
	Rules       Rules
	Schedules   []Schedule
	// Timezone: the IANA zone the periods are read in; "" = the server's zone
	// (stored by name either way).
	Timezone  string
	IsDefault bool
	// KeepDefault: on an update, leave the default flag as it is (IsDefault is
	// ignored). PUT without is_default sends this.
	KeepDefault bool
	// KeepSchedules: on an update, leave the scheduled periods and their zone
	// as they are (Schedules and Timezone are ignored); on a create, none. PUT
	// without schedules sends this, so a client that predates them never
	// wipes them.
	KeepSchedules bool
}

func (s *pgStore) savePolicy(ctx context.Context, id int64, in PolicyInput) (int64, error) {
	req, err := marshalRules(in.Rules.Request)
	if err != nil {
		return 0, err
	}
	tok, err := marshalRules(in.Rules.Token)
	if err != nil {
		return 0, err
	}
	sched, err := marshalSchedules(in.Schedules)
	if err != nil {
		return 0, err
	}
	keepSched := in.KeepSchedules && id != 0
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	keep := in.KeepDefault && id != 0
	if in.IsDefault && !keep {
		// One default at a time: taking the flag moves it here.
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_rate_policies SET is_default = FALSE, updated_at = NOW() WHERE is_default AND id <> $1`, id); err != nil {
			return 0, err
		}
	}
	if id == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO gatex_rate_policies (name, description, request_rules, token_rules, schedules, timezone, is_default)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, in.Name, in.Description, req, tok, sched, in.Timezone, in.IsDefault).Scan(&id)
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE gatex_rate_policies SET name = $2, description = $3, request_rules = $4, token_rules = $5,
  is_default = CASE WHEN $7 THEN is_default ELSE $6 END,
  schedules = CASE WHEN $10 THEN schedules ELSE $8 END,
  timezone = CASE WHEN $10 THEN timezone ELSE $9 END, updated_at = NOW() WHERE id = $1`, id, in.Name, in.Description, req, tok, in.IsDefault, keep, sched, in.Timezone, keepSched)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return 0, ErrPolicyNotFound
			}
		}
	}
	if err != nil {
		return 0, mapPQ(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, mapPQ(err)
	}
	return id, nil
}

func (s *pgStore) deletePolicy(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM gatex_rate_policies WHERE id = $1`, id)
	if err != nil {
		return mapPQ(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrPolicyNotFound
	}
	return nil
}

// mapPQ turns constraint violations into the store's errors.
func mapPQ(err error) error {
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) {
		return err
	}
	switch pqErr.Code {
	case "23505":
		if strings.Contains(pqErr.Constraint, "name") {
			return ErrNameTaken
		}
		if strings.Contains(pqErr.Constraint, "default") {
			return ErrDefaultConflict
		}
		return fmt.Errorf("%w: %s", domain.ErrConflict, pqErr.Constraint)
	case "23503":
		if pqErr.Table == "gatex_rate_bindings" || strings.Contains(pqErr.Constraint, "policy") {
			return ErrPolicyInUse
		}
	case "40001", "40P01":
		return domain.ErrRetryable
	}
	return err
}

// target is a resolved binding target.
type target struct {
	memberID     int64
	keyID        int64
	nativeUserID int64 // the member row, or the key's owner
}

// resolveTarget checks that the member (not removed) or key (not deleted)
// exists.
func (s *pgStore) resolveTarget(ctx context.Context, typ string, id int64) (target, error) {
	if id <= 0 {
		return target{}, ErrInvalidTarget
	}
	var t target
	var err error
	switch typ {
	case TargetMember:
		t.memberID = id
		err = s.db.QueryRowContext(ctx, `SELECT native_user_id FROM gatex_members WHERE id = $1 AND deleted_at IS NULL AND status <> 'removed'`, id).Scan(&t.nativeUserID)
	case TargetAPIKey:
		t.keyID = id
		err = s.db.QueryRowContext(ctx, `SELECT user_id FROM api_keys WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&t.nativeUserID)
	default:
		return target{}, ErrInvalidTarget
	}
	if errors.Is(err, sql.ErrNoRows) {
		return target{}, ErrTargetNotFound
	}
	return t, err
}

// bind binds the target to the policy, replacing an earlier binding of it.
func (s *pgStore) bind(ctx context.Context, typ string, t target, policyID int64) (int64, error) {
	var id int64
	var err error
	if typ == TargetMember {
		err = s.db.QueryRowContext(ctx, `INSERT INTO gatex_rate_bindings (policy_id, target_type, member_id) VALUES ($1, 'member', $2)
ON CONFLICT (member_id) WHERE member_id IS NOT NULL DO UPDATE SET policy_id = EXCLUDED.policy_id, updated_at = NOW()
RETURNING id`, policyID, t.memberID).Scan(&id)
	} else {
		err = s.db.QueryRowContext(ctx, `INSERT INTO gatex_rate_bindings (policy_id, target_type, api_key_id) VALUES ($1, 'api_key', $2)
ON CONFLICT (api_key_id) WHERE api_key_id IS NOT NULL DO UPDATE SET policy_id = EXCLUDED.policy_id, updated_at = NOW()
RETURNING id`, policyID, t.keyID).Scan(&id)
	}
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23503" {
			if strings.Contains(pqErr.Constraint, "member") {
				return 0, ErrTargetNotFound
			}
			return 0, ErrPolicyNotFound
		}
		return 0, mapPQ(err)
	}
	return id, nil
}

func (s *pgStore) unbind(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM gatex_rate_bindings WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// bindingSelect joins what the list shows. A key's owner is found through its
// member row (one upstream user = at most one member).
const bindingSelect = `SELECT b.id, b.policy_id, p.name, b.target_type, COALESCE(b.member_id, b.api_key_id),
  COALESCE(m.native_user_id, k.user_id, 0), COALESCE(k.name, ''),
  COALESCE(u.email, ''), COALESCE(u.display_name, ''), COALESCE(t.id, 0), COALESCE(t.name, ''), COALESCE(m.status, ''),
  CASE WHEN b.target_type = 'member' THEN m.id IS NULL OR m.deleted_at IS NOT NULL OR m.status = 'removed'
       ELSE k.id IS NULL OR k.deleted_at IS NOT NULL END,
  b.created_at, b.updated_at
FROM gatex_rate_bindings b
JOIN gatex_rate_policies p ON p.id = b.policy_id
LEFT JOIN api_keys k ON k.id = b.api_key_id
LEFT JOIN gatex_members m ON m.id = b.member_id OR (b.member_id IS NULL AND m.native_user_id = k.user_id)
LEFT JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_teams t ON t.id = m.team_id`

func scanBinding(sc interface{ Scan(...any) error }) (Binding, error) {
	var b Binding
	err := sc.Scan(&b.ID, &b.PolicyID, &b.PolicyName, &b.TargetType, &b.TargetID, &b.NativeUserID, &b.KeyName,
		&b.Email, &b.DisplayName, &b.TeamID, &b.TeamName, &b.MemberStatus, &b.Gone, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

func (s *pgStore) listBindings(ctx context.Context, f BindingFilter, limit, offset int) ([]Binding, int, error) {
	where := []string{"TRUE"}
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.PolicyID > 0 {
		where = append(where, "b.policy_id = "+arg(f.PolicyID))
	}
	if f.TargetType != "" {
		where = append(where, "b.target_type = "+arg(f.TargetType))
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := arg("%" + escapeLike(strings.ToLower(q)) + "%")
		where = append(where, "(lower(COALESCE(u.email,'')) LIKE "+like+" OR lower(COALESCE(u.display_name,'')) LIKE "+like+
			" OR lower(COALESCE(k.name,'')) LIKE "+like+")")
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+bindingSelect+` WHERE `+cond+`) x`, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, bindingSelect+` WHERE `+cond+` ORDER BY b.updated_at DESC, b.id DESC LIMIT `+arg(limit)+` OFFSET `+arg(offset), args...)
	if err != nil {
		return nil, 0, err
	}
	out := []Binding{}
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		out = append(out, b)
	}
	return out, total, closeRows(rows)
}

func (s *pgStore) getBinding(ctx context.Context, id int64) (*Binding, error) {
	b, err := scanBinding(s.db.QueryRowContext(ctx, bindingSelect+` WHERE b.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// bindingOf returns the binding of a target, or nil.
func (s *pgStore) bindingOf(ctx context.Context, typ string, id int64) (*Binding, error) {
	col := "b.member_id"
	if typ == TargetAPIKey {
		col = "b.api_key_id"
	}
	b, err := scanBinding(s.db.QueryRowContext(ctx, bindingSelect+` WHERE `+col+` = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// memberOfNative returns the member id of an upstream user row (0 = none).
func (s *pgStore) memberOfNative(ctx context.Context, native int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM gatex_members WHERE native_user_id = $1`, native).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
