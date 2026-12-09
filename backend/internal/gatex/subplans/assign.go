package subplans

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Actions of an assignment, per member.
const (
	ActionAssigned  = "assigned"  // no plan before: this one, from now
	ActionExtended  = "extended"  // the same plan: its term extended
	ActionUpgraded  = "upgraded"  // a higher plan: switched now, the old one ended
	ActionScheduled = "scheduled" // a lower plan: from the end of the current one
	ActionFailed    = "failed"
)

// AssignResult is what an assignment did for one member (upstream user).
type AssignResult struct {
	UserID int64  `json:"user_id"`
	Action string `json:"action"`
	// SubscriptionID is the subscription the member holds now (not for
	// scheduled, which keeps the current one until EffectiveAt).
	SubscriptionID int64      `json:"subscription_id,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	// FromPlanID is the plan held before (upgraded, scheduled).
	FromPlanID int64 `json:"from_plan_id,omitempty"`
	// EffectiveAt is when a scheduled change applies.
	EffectiveAt *time.Time `json:"effective_at,omitempty"`
	// CanceledChange: a pending change of the member was canceled (the new
	// assignment replaces it).
	CanceledChange bool `json:"canceled_change,omitempty"`
	KeysMoved      int  `json:"keys_moved,omitempty"`
	// Error says why a member failed, or what is left to do after a partial
	// upgrade.
	Error string `json:"error,omitempty"`
}

// Actor is who assigns: the GateX member and its upstream user (upstream
// records it as assigned_by).
type Actor struct {
	MemberID     int64
	NativeUserID int64
}

// AssignInput assigns one plan to members.
type AssignInput struct {
	PlanID       int64
	UserIDs      []int64
	ValidityDays int
	Notes        string
}

// held is the plan a member holds now: their active subscription on a plan's
// group, the highest tier when (exceptionally) there are several.
type held struct {
	subID     int64
	planID    int64
	tier      int
	groupID   int64
	expiresAt time.Time
}

func (s *Service) current(ctx context.Context, q querier, userID int64) (*held, error) {
	var h held
	err := q.QueryRowContext(ctx, `SELECT us.id, p.id, p.tier, us.group_id, us.expires_at
FROM user_subscriptions us JOIN gatex_subscription_plans p ON p.group_id = us.group_id
WHERE us.user_id = $1 AND us.deleted_at IS NULL AND us.status = 'active' AND us.expires_at > NOW()
ORDER BY p.tier DESC, us.expires_at DESC LIMIT 1`, userID).Scan(&h.subID, &h.planID, &h.tier, &h.groupID, &h.expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gatex plans: current plan of user %d: %w", userID, err)
	}
	return &h, nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// LockNamespace keys the per-member advisory lock that orders assignments
// and the downgrade runner (pg_advisory_lock(ns, user)).
const LockNamespace int32 = 0x47585350 // "GXSP"

// withUserLock runs fn holding the member's lock on its own connection.
func (s *Service) withUserLock(ctx context.Context, userID int64, fn func(*sql.Conn) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	key := int32(userID) //nolint:gosec // a lock key: a collision only serialises two members
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1::int4, $2::int4)`, LockNamespace, key); err != nil {
		return fmt.Errorf("gatex plans: lock user %d: %w", userID, err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1::int4, $2::int4)`, LockNamespace, key)
	}()
	return fn(conn)
}

func (in *AssignInput) validate() error {
	if in.ValidityDays < 1 || in.ValidityDays > MaxValidity {
		return invalid("validity_days must be 1 to %d", MaxValidity)
	}
	in.Notes = strings.TrimSpace(in.Notes)
	if utf8.RuneCountInString(in.Notes) > MaxNotesRunes {
		return invalid("notes must be at most %d characters", MaxNotesRunes)
	}
	seen := map[int64]bool{}
	ids := in.UserIDs[:0:0]
	for _, id := range in.UserIDs {
		if id <= 0 {
			return invalid("user_ids must be positive")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > MaxAssignUsers {
		return invalid("user_ids must list 1 to %d members", MaxAssignUsers)
	}
	in.UserIDs = ids
	return nil
}

// Assign gives members a plan, one member at a time (in the order given):
// no plan → assigned; the same plan → extended (a scheduled change of theirs
// is canceled); a higher plan → upgraded now; a lower plan → scheduled for the
// end of the current subscription (replacing a scheduled change of theirs).
// Only GateX members (live member rows) can be given a plan; a member that
// fails does not stop the others.
func (s *Service) Assign(ctx context.Context, actor Actor, in AssignInput) ([]AssignResult, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	subs, err := s.subscriptions()
	if err != nil {
		return nil, err
	}
	plan, err := s.Get(ctx, in.PlanID)
	if err != nil {
		return nil, err
	}
	if plan.Disabled {
		return nil, ErrDisabled
	}
	if plan.GroupID == nil {
		return nil, ErrNotReady
	}
	members, err := s.liveMembers(ctx, in.UserIDs)
	if err != nil {
		return nil, err
	}
	out := make([]AssignResult, 0, len(in.UserIDs))
	for _, uid := range in.UserIDs {
		if !members[uid] {
			out = append(out, AssignResult{UserID: uid, Action: ActionFailed, Error: "not a GateX member"})
			continue
		}
		var r AssignResult
		err := s.withUserLock(ctx, uid, func(conn *sql.Conn) error {
			r = s.assignOne(ctx, conn, subs, actor, plan, uid, in)
			return nil
		})
		if err != nil {
			r = AssignResult{UserID: uid, Action: ActionFailed, Error: err.Error()}
		}
		out = append(out, r)
	}
	return out, nil
}

// liveMembers is which of the upstream users are GateX members now.
func (s *Service) liveMembers(ctx context.Context, ids []int64) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT native_user_id FROM gatex_members
WHERE native_user_id = ANY($1) AND deleted_at IS NULL AND status <> 'removed'`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex plans: members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *Service) assignOne(ctx context.Context, conn *sql.Conn, subs Subscriptions, actor Actor, plan *Plan, uid int64, in AssignInput) AssignResult {
	r := AssignResult{UserID: uid}
	fail := func(err error) AssignResult {
		r.Action, r.Error = ActionFailed, err.Error()
		return r
	}
	cur, err := s.current(ctx, conn, uid)
	if err != nil {
		return fail(err)
	}
	assignNew := func() (*service.UserSubscription, error) {
		return subs.AssignSubscription(ctx, &service.AssignSubscriptionInput{UserID: uid, GroupID: *plan.GroupID,
			ValidityDays: in.ValidityDays, AssignedBy: actor.NativeUserID, Notes: in.Notes})
	}
	switch {
	case cur == nil:
		sub, err := assignNew()
		if err != nil {
			return fail(err)
		}
		r.Action, r.SubscriptionID, r.ExpiresAt = ActionAssigned, sub.ID, &sub.ExpiresAt
		r.CanceledChange = s.cancelPending(ctx, conn, uid, "replaced")
	case cur.planID == plan.ID:
		sub, err := subs.ExtendSubscription(ctx, cur.subID, in.ValidityDays)
		if err != nil {
			return fail(err)
		}
		r.Action, r.SubscriptionID, r.ExpiresAt = ActionExtended, sub.ID, &sub.ExpiresAt
		r.CanceledChange = s.cancelPending(ctx, conn, uid, "renewed")
	case plan.Tier > cur.tier:
		sub, err := assignNew()
		if err != nil {
			return fail(err)
		}
		r.Action, r.SubscriptionID, r.ExpiresAt, r.FromPlanID = ActionUpgraded, sub.ID, &sub.ExpiresAt, cur.planID
		r.KeysMoved = s.moveKeys(ctx, conn, uid, *plan.GroupID, &r)
		r.CanceledChange = s.cancelPending(ctx, conn, uid, "upgraded")
		if _, err := conn.ExecContext(ctx, `INSERT INTO gatex_subscription_changes (user_id, kind, from_subscription_id, from_plan_id, to_plan_id,
  validity_days, notes, status, to_subscription_id, created_by_member_id, assigned_by, applied_at)
VALUES ($1, 'upgrade', $2, $3, $4, $5, $6, 'applied', $7, $8, $9, NOW())`, uid, cur.subID, cur.planID, plan.ID, in.ValidityDays, in.Notes, sub.ID,
			nullIfZero(actor.MemberID), nullIfZero(actor.NativeUserID)); err != nil {
			s.log.Error("gatex plans: record upgrade", "user_id", uid, "error", err)
		}
		// Last: the old plan ends once the keys are on the new one.
		if err := subs.RevokeSubscription(ctx, cur.subID); err != nil {
			r.Error = fmt.Sprintf("the new plan is active, but the previous subscription %d could not be ended (revoke it): %v", cur.subID, err)
		}
		return r
	default:
		var id int64
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fail(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_subscription_changes SET status = 'canceled', cancel_reason = 'replaced',
  canceled_at = NOW(), updated_at = NOW() WHERE user_id = $1 AND status = 'pending'`, uid); err != nil {
			return fail(err)
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO gatex_subscription_changes (user_id, kind, from_subscription_id, from_plan_id, to_plan_id,
  validity_days, notes, created_by_member_id, assigned_by)
VALUES ($1, 'downgrade', $2, $3, $4, $5, $6, $7, $8) RETURNING id`, uid, cur.subID, cur.planID, plan.ID, in.ValidityDays, in.Notes,
			nullIfZero(actor.MemberID), nullIfZero(actor.NativeUserID)).Scan(&id); err != nil {
			return fail(err)
		}
		if err := tx.Commit(); err != nil {
			return fail(err)
		}
		at := cur.expiresAt
		r.Action, r.FromPlanID, r.EffectiveAt = ActionScheduled, cur.planID, &at
		return r
	}
	r.KeysMoved = s.moveKeys(ctx, conn, uid, *plan.GroupID, &r)
	return r
}

func nullIfZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// cancelPending cancels the member's pending change, reporting whether there
// was one.
func (s *Service) cancelPending(ctx context.Context, q querier, uid int64, reason string) bool {
	res, err := q.ExecContext(ctx, `UPDATE gatex_subscription_changes SET status = 'canceled', cancel_reason = $2, canceled_at = NOW(),
  updated_at = NOW() WHERE user_id = $1 AND status = 'pending'`, uid, reason)
	if err != nil {
		s.log.Error("gatex plans: cancel pending change", "user_id", uid, "error", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// moveKeys binds the member's keys that are on another plan's group to
// groupID (the member's subscription keys follow their plan). A key that
// cannot be moved is named in r.Error; it returns how many moved.
func (s *Service) moveKeys(ctx context.Context, q querier, uid, groupID int64, r *AssignResult) int {
	rows, err := q.QueryContext(ctx, `SELECT k.id FROM api_keys k
WHERE k.user_id = $1 AND k.deleted_at IS NULL AND k.group_id <> $2
  AND k.group_id IN (SELECT group_id FROM gatex_subscription_plans WHERE group_id IS NOT NULL)
ORDER BY k.id`, uid, groupID)
	if err != nil {
		r.Error = appendErr(r.Error, fmt.Sprintf("subscription keys not moved: %v", err))
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	n := 0
	for _, id := range ids {
		gid := groupID
		if _, err := s.admin.AdminUpdateAPIKeyGroupID(ctx, id, &gid); err != nil {
			r.Error = appendErr(r.Error, fmt.Sprintf("key %d not moved to the new plan: %v", id, err))
			continue
		}
		n++
	}
	return n
}

func appendErr(have, add string) string {
	if have == "" {
		return add
	}
	return have + "; " + add
}

/* ---------------- changes ---------------- */

// Change is a plan change: an upgrade (applied when assigned) or a downgrade
// (pending until the subscription it replaces ends).
type Change struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	Kind               string     `json:"kind"`
	Status             string     `json:"status"`
	FromSubscriptionID int64      `json:"from_subscription_id"`
	FromPlanID         *int64     `json:"from_plan_id"`
	ToPlanID           int64      `json:"to_plan_id"`
	ToSubscriptionID   *int64     `json:"to_subscription_id"`
	ValidityDays       int        `json:"validity_days"`
	Notes              string     `json:"notes"`
	EffectiveAt        *time.Time `json:"effective_at"`
	AppliedAt          *time.Time `json:"applied_at"`
	LastError          string     `json:"last_error"`
	CreatedAt          time.Time  `json:"created_at"`
}

const changeCols = `c.id, c.user_id, c.kind, c.status, c.from_subscription_id, c.from_plan_id, c.to_plan_id, c.to_subscription_id,
  c.validity_days, c.notes, CASE WHEN c.status = 'pending' THEN us.expires_at END, c.applied_at, c.last_error, c.created_at`

func scanChange(r scanner) (*Change, error) {
	var c Change
	var from, toSub sql.NullInt64
	var eff, applied sql.NullTime
	if err := r.Scan(&c.ID, &c.UserID, &c.Kind, &c.Status, &c.FromSubscriptionID, &from, &c.ToPlanID, &toSub,
		&c.ValidityDays, &c.Notes, &eff, &applied, &c.LastError, &c.CreatedAt); err != nil {
		return nil, err
	}
	if from.Valid {
		v := from.Int64
		c.FromPlanID = &v
	}
	if toSub.Valid {
		v := toSub.Int64
		c.ToSubscriptionID = &v
	}
	if eff.Valid {
		t := eff.Time
		c.EffectiveAt = &t
	}
	if applied.Valid {
		t := applied.Time
		c.AppliedAt = &t
	}
	return &c, nil
}

// Changes are the pending and applied changes that replace (or will replace)
// the given subscriptions: what the subscriptions list shows next to them.
func (s *Service) Changes(ctx context.Context, subscriptionIDs []int64) ([]Change, error) {
	out := []Change{}
	if len(subscriptionIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+changeCols+`
FROM gatex_subscription_changes c LEFT JOIN user_subscriptions us ON us.id = c.from_subscription_id
WHERE c.from_subscription_id = ANY($1) AND c.status IN ('pending', 'applied') ORDER BY c.id`, pq.Array(subscriptionIDs))
	if err != nil {
		return nil, fmt.Errorf("gatex plans: changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		c, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// PendingOf is the member's pending change (nil: none).
func (s *Service) PendingOf(ctx context.Context, userID int64) (*Change, error) {
	c, err := scanChange(s.db.QueryRowContext(ctx, `SELECT `+changeCols+`
FROM gatex_subscription_changes c LEFT JOIN user_subscriptions us ON us.id = c.from_subscription_id
WHERE c.user_id = $1 AND c.status = 'pending'`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// Cancel cancels a pending change (the member keeps their plan; nothing else
// happens when it ends).
func (s *Service) Cancel(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE gatex_subscription_changes SET status = 'canceled', cancel_reason = 'admin',
  canceled_at = NOW(), updated_at = NOW() WHERE id = $1 AND status = 'pending'`, id)
	if err != nil {
		return fmt.Errorf("gatex plans: cancel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrChangeNotFound
	}
	return nil
}

// RunDue applies the downgrades whose subscription ends (within dueAhead):
// the lower plan is assigned for its days and the member's subscription keys
// move to it. A change whose subscription was revoked, or whose member left
// GateX, is canceled. A failure stays pending with last_error and is tried
// again on the next run.
func (s *Service) RunDue(ctx context.Context) (applied int, err error) {
	subs, err := s.subscriptions()
	if err != nil {
		return 0, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.user_id FROM gatex_subscription_changes c
LEFT JOIN user_subscriptions us ON us.id = c.from_subscription_id
WHERE c.status = 'pending' AND (us.id IS NULL OR us.deleted_at IS NOT NULL OR us.status <> 'active' OR us.expires_at <= $1)
ORDER BY c.id LIMIT 100`, s.now().Add(dueAhead))
	if err != nil {
		return 0, fmt.Errorf("gatex plans: due changes: %w", err)
	}
	type due struct{ id, uid int64 }
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.uid); err != nil {
			_ = rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	_ = rows.Close()
	for _, d := range list {
		ok := false
		lerr := s.withUserLock(ctx, d.uid, func(conn *sql.Conn) error {
			var e error
			ok, e = s.applyDue(ctx, conn, subs, d.id)
			return e
		})
		if lerr != nil {
			s.log.Error("gatex plans: apply downgrade", "change_id", d.id, "error", lerr)
			_, _ = s.db.ExecContext(ctx, `UPDATE gatex_subscription_changes SET last_error = $2, updated_at = NOW() WHERE id = $1 AND status = 'pending'`,
				d.id, truncate(lerr.Error(), 1000))
			continue
		}
		if ok {
			applied++
		}
	}
	return applied, nil
}

// applyDue applies one due downgrade under the member's lock (re-read: another
// instance may have applied it).
func (s *Service) applyDue(ctx context.Context, conn *sql.Conn, subs Subscriptions, id int64) (bool, error) {
	var uid, fromSub, toPlan int64
	var days int
	var notes string
	var assignedBy sql.NullInt64
	var gone, member bool
	err := conn.QueryRowContext(ctx, `SELECT c.user_id, c.from_subscription_id, c.to_plan_id, c.validity_days, c.notes, c.assigned_by,
  (us.id IS NULL OR us.deleted_at IS NOT NULL),
  EXISTS (SELECT 1 FROM gatex_members m WHERE m.native_user_id = c.user_id AND m.deleted_at IS NULL AND m.status <> 'removed')
FROM gatex_subscription_changes c LEFT JOIN user_subscriptions us ON us.id = c.from_subscription_id
WHERE c.id = $1 AND c.status = 'pending'`, id).Scan(&uid, &fromSub, &toPlan, &days, &notes, &assignedBy, &gone, &member)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	cancel := func(reason string) (bool, error) {
		_, err := conn.ExecContext(ctx, `UPDATE gatex_subscription_changes SET status = 'canceled', cancel_reason = $2, canceled_at = NOW(),
  updated_at = NOW() WHERE id = $1 AND status = 'pending'`, id, reason)
		return false, err
	}
	switch {
	case gone:
		// Revoking the current subscription ends the member's plan, the
		// scheduled one with it.
		return cancel("revoked")
	case !member:
		return cancel("member_removed")
	}
	plan, err := s.Get(ctx, toPlan)
	if err != nil {
		return false, err
	}
	if plan.GroupID == nil {
		return false, ErrNotReady
	}
	sub, err := subs.AssignSubscription(ctx, &service.AssignSubscriptionInput{UserID: uid, GroupID: *plan.GroupID,
		ValidityDays: days, AssignedBy: assignedBy.Int64, Notes: notes})
	if err != nil {
		return false, err
	}
	r := AssignResult{}
	s.moveKeys(ctx, conn, uid, *plan.GroupID, &r)
	if _, err := conn.ExecContext(ctx, `UPDATE gatex_subscription_changes SET status = 'applied', to_subscription_id = $2, applied_at = NOW(),
  last_error = $3, updated_at = NOW() WHERE id = $1 AND status = 'pending'`, id, sub.ID, truncate(r.Error, 1000)); err != nil {
		return false, err
	}
	s.log.Info("gatex plans: downgrade applied", "change_id", id, "user_id", uid, "plan_id", toPlan, "subscription_id", sub.ID)
	return true, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

/* ---------------- restore ---------------- */

// Restore brings back a revoked subscription, unless it would give the member
// a second plan, or it was replaced by a plan change (an upgrade ends the old
// plan by revoking it: restoring it would undo half of the change).
func (s *Service) Restore(ctx context.Context, subscriptionID int64) (*service.UserSubscription, error) {
	subs, err := s.subscriptions()
	if err != nil {
		return nil, err
	}
	var uid, gid int64
	var onPlan, replaced bool
	err = s.db.QueryRowContext(ctx, `SELECT us.user_id, us.group_id,
  EXISTS (SELECT 1 FROM gatex_subscription_plans p WHERE p.group_id = us.group_id),
  EXISTS (SELECT 1 FROM gatex_subscription_changes c WHERE c.from_subscription_id = us.id AND c.status = 'applied')
FROM user_subscriptions us WHERE us.id = $1`, subscriptionID).Scan(&uid, &gid, &onPlan, &replaced)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrSubscriptionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex plans: restore: %w", err)
	}
	if !onPlan {
		return subs.RestoreSubscription(ctx, subscriptionID)
	}
	if replaced {
		return nil, ErrReplaced
	}
	var out *service.UserSubscription
	err = s.withUserLock(ctx, uid, func(conn *sql.Conn) error {
		cur, err := s.current(ctx, conn, uid)
		if err != nil {
			return err
		}
		if cur != nil && cur.groupID != gid {
			return ErrHoldsPlan
		}
		if out, err = subs.RestoreSubscription(ctx, subscriptionID); err != nil {
			return err
		}
		r := AssignResult{}
		s.moveKeys(ctx, conn, uid, gid, &r)
		if r.Error != "" {
			s.log.Warn("gatex plans: keys after restore", "subscription_id", subscriptionID, "error", r.Error)
		}
		return nil
	})
	return out, err
}
