// Package subplans is GateX's subscription plans (订阅套餐 / 档位: Plus, Pro,
// Max ...), migration gatex_0029. A plan is one upstream group of the
// subscription type that the catalog reconciliation serves like the public
// group; plans differ only in their daily / weekly / monthly quota. A member
// holds one plan at a time. Assigning another plan follows the large AI
// vendors: a higher plan replaces the current one at once (a new period, the
// usage windows start again), a lower one waits for the current subscription
// to end (a pending change, applied by RunDue, cancelable until then). The
// member's subscription keys follow the plan they hold.
package subplans

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Errors the HTTP layer maps.
var (
	ErrNotFound       = errors.New("subscription plan not found")
	ErrInvalid        = errors.New("invalid subscription plan request")
	ErrNameTaken      = errors.New("a plan with this name exists")
	ErrDisabled       = errors.New("the plan is disabled")
	ErrNotReady       = errors.New("the plan's group is not made yet: publish a model in the catalog first")
	ErrInUse          = errors.New("the plan is in use: disable it instead")
	ErrUnavailable    = errors.New("subscriptions are not available")
	ErrChangeNotFound = errors.New("no pending plan change")
	// ErrHoldsPlan: restoring would give a member a second plan.
	ErrHoldsPlan = errors.New("the member holds another plan")
	// ErrReplaced: the subscription was replaced by a plan change.
	ErrReplaced = errors.New("the subscription was replaced by a plan change")
)

// invalid wraps ErrInvalid with what is wrong.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Limits are bounds of the API, not of upstream.
const (
	MaxNameRunes   = 32
	MaxLimit       = 100_000_000.0
	MaxValidity    = service.MaxValidityDays
	MaxAssignUsers = 1000
	MaxNotesRunes  = 500
	// dueAhead applies a downgrade this long before the subscription it
	// replaces ends, so the member is never left without a plan in between.
	dueAhead = 30 * time.Second
)

// Plan is one subscription plan. Limits are in yuan (nil = no limit).
type Plan struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Tier         int      `json:"tier"`
	DailyLimit   *float64 `json:"daily_limit"`
	WeeklyLimit  *float64 `json:"weekly_limit"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	// GroupName is the upstream group's name (gatex-public-sub[-id]): rows that
	// carry only a group name are named by it.
	GroupName string    `json:"group_name"`
	GroupID   *int64    `json:"group_id"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// ActiveSubscriptions counts the members holding it now (admin list only).
	ActiveSubscriptions int `json:"active_subscriptions"`
	// PendingDowngrades counts the members scheduled to move to it.
	PendingDowngrades int `json:"pending_downgrades"`
}

// Subscriptions is upstream's subscription service (assignment, term, revoke).
type Subscriptions interface {
	AssignSubscription(ctx context.Context, in *service.AssignSubscriptionInput) (*service.UserSubscription, error)
	ExtendSubscription(ctx context.Context, id int64, days int) (*service.UserSubscription, error)
	RevokeSubscription(ctx context.Context, id int64) error
	RestoreSubscription(ctx context.Context, id int64) (*service.UserSubscription, error)
}

// Admin is the part of upstream's admin service plans write through: a
// group's quota, a key's group.
type Admin interface {
	UpdateGroup(ctx context.Context, id int64, in *service.UpdateGroupInput) (*service.Group, error)
	AdminUpdateAPIKeyGroupID(ctx context.Context, keyID int64, groupID *int64) (*service.AdminUpdateAPIKeyGroupIDResult, error)
}

// Catalog makes the plans' groups (a reconciliation; none before the first
// publication).
type Catalog interface {
	ConvergePlans(ctx context.Context) error
}

// Service is the plans and their assignment.
type Service struct {
	db      *sql.DB
	admin   Admin
	catalog Catalog
	subs    atomic.Pointer[Subscriptions]
	log     *slog.Logger
	now     func() time.Time
}

// New builds the service; Subscriptions comes later (UseSubscriptions): until
// then assigning answers ErrUnavailable.
func New(db *sql.DB, admin Admin, cat Catalog, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: db, admin: admin, catalog: cat, log: log, now: time.Now}
}

// UseSubscriptions installs upstream's subscription service.
func (s *Service) UseSubscriptions(subs Subscriptions) {
	if subs != nil {
		s.subs.Store(&subs)
	}
}

func (s *Service) subscriptions() (Subscriptions, error) {
	if p := s.subs.Load(); p != nil {
		return *p, nil
	}
	return nil, ErrUnavailable
}

/* ---------------- plans ---------------- */

const planCols = `p.id, p.name, p.tier, p.daily_limit, p.weekly_limit, p.monthly_limit, p.group_name, p.group_id, p.disabled_at IS NOT NULL, p.created_at, p.updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanPlan(r scanner, extra ...any) (*Plan, error) {
	var p Plan
	var d, w, m sql.NullFloat64
	var gid sql.NullInt64
	if err := r.Scan(append([]any{&p.ID, &p.Name, &p.Tier, &d, &w, &m, &p.GroupName, &gid, &p.Disabled, &p.CreatedAt, &p.UpdatedAt}, extra...)...); err != nil {
		return nil, err
	}
	p.DailyLimit, p.WeeklyLimit, p.MonthlyLimit = nf(d), nf(w), nf(m)
	if gid.Valid {
		v := gid.Int64
		p.GroupID = &v
	}
	return &p, nil
}

func nf(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}

// List is every plan by tier, with how many members hold it and how many are
// scheduled to move to it.
func (s *Service) List(ctx context.Context) ([]Plan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+planCols+`,
  (SELECT COUNT(*) FROM user_subscriptions us WHERE p.group_id IS NOT NULL AND us.group_id = p.group_id
     AND us.deleted_at IS NULL AND us.status = 'active' AND us.expires_at > NOW()),
  (SELECT COUNT(*) FROM gatex_subscription_changes c WHERE c.to_plan_id = p.id AND c.status = 'pending')
FROM gatex_subscription_plans p ORDER BY p.tier, p.id`)
	if err != nil {
		return nil, fmt.Errorf("gatex plans: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Plan{}
	for rows.Next() {
		var active, pending int
		p, err := scanPlan(rows, &active, &pending)
		if err != nil {
			return nil, fmt.Errorf("gatex plans: list: %w", err)
		}
		p.ActiveSubscriptions, p.PendingDowngrades = active, pending
		out = append(out, *p)
	}
	return out, rows.Err()
}

// Get reads one plan.
func (s *Service) Get(ctx context.Context, id int64) (*Plan, error) {
	p, err := scanPlan(s.db.QueryRowContext(ctx, `SELECT `+planCols+` FROM gatex_subscription_plans p WHERE p.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex plans: get: %w", err)
	}
	return p, nil
}

// LimitsInput is a plan's quota as written: nil = no limit.
type LimitsInput struct {
	Daily, Weekly, Monthly *float64
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n == 0 || n > MaxNameRunes {
		return "", invalid("name must be 1 to %d characters", MaxNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", invalid("name must not contain control characters")
		}
	}
	return name, nil
}

// validLimit: nil (no limit) or an amount above 0 with at most two decimals.
// Upstream treats 0 as "no limit", so 0 is refused rather than misread.
func validLimit(field string, v *float64) error {
	if v == nil {
		return nil
	}
	x := *v
	if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 || x > MaxLimit || math.Abs(x*100-math.Round(x*100)) > 1e-6 {
		return invalid("%s must be empty (no limit) or an amount above 0 with at most two decimals", field)
	}
	return nil
}

func (l LimitsInput) validate() error {
	for _, f := range []struct {
		name string
		v    *float64
	}{{"daily_limit", l.Daily}, {"weekly_limit", l.Weekly}, {"monthly_limit", l.Monthly}} {
		if err := validLimit(f.name, f.v); err != nil {
			return err
		}
	}
	return nil
}

func isUnique(err error, constraint string) bool {
	var pe *pq.Error
	return errors.As(err, &pe) && pe.Code == "23505" && (constraint == "" || pe.Constraint == constraint)
}

// CreateResult is a new plan and whether its group could be made now
// (GroupError: why not; the next publication or startup makes it).
type CreateResult struct {
	Plan       *Plan
	GroupError error
}

// Create adds a plan above the others. Its group is made at once when the
// catalog serves already (else by the first publication).
func (s *Service) Create(ctx context.Context, name string, l LimitsInput) (*CreateResult, error) {
	name, err := validName(name)
	if err != nil {
		return nil, err
	}
	if err := l.validate(); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// One writer at a time: the tier and the group name depend on the others.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE gatex_subscription_plans IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, fmt.Errorf("gatex plans: lock: %w", err)
	}
	var id int64
	var tier int
	var firstTaken bool
	if err := tx.QueryRowContext(ctx, `SELECT nextval('gatex_subscription_plans_id_seq'),
  COALESCE((SELECT MAX(tier) FROM gatex_subscription_plans), 0) + 1,
  EXISTS (SELECT 1 FROM gatex_subscription_plans WHERE group_name = $1)`, catalog.SubscriptionGroupName).Scan(&id, &tier, &firstTaken); err != nil {
		return nil, fmt.Errorf("gatex plans: create: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gatex_subscription_plans (id, name, tier, daily_limit, weekly_limit, monthly_limit, group_name)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, name, tier, l.Daily, l.Weekly, l.Monthly, catalog.SubscriptionGroupNameFor(id, !firstTaken))
	if isUnique(err, "gatex_subscription_plans_name_uidx") {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, fmt.Errorf("gatex plans: create: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	res := &CreateResult{}
	if s.catalog != nil {
		res.GroupError = s.catalog.ConvergePlans(ctx)
		if res.GroupError != nil {
			s.log.Warn("gatex plans: group not made yet", "plan_id", id, "error", res.GroupError)
		}
	}
	if res.Plan, err = s.Get(ctx, id); err != nil {
		return nil, err
	}
	return res, nil
}

// Patch is a plan edit: nil fields stay. Limits, when given, replace all
// three (nil inside = no limit).
type Patch struct {
	Name     *string
	Limits   *LimitsInput
	Disabled *bool
}

// Update edits a plan. A new quota is written to the plan's group in the same
// step (the row is not changed when upstream refuses it).
func (s *Service) Update(ctx context.Context, id int64, p Patch) (*Plan, error) {
	if p.Name != nil {
		n, err := validName(*p.Name)
		if err != nil {
			return nil, err
		}
		p.Name = &n
	}
	if p.Limits != nil {
		if err := p.Limits.validate(); err != nil {
			return nil, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := scanPlan(tx.QueryRowContext(ctx, `SELECT `+planCols+` FROM gatex_subscription_plans p WHERE p.id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex plans: update: %w", err)
	}
	if p.Name != nil {
		_, err := tx.ExecContext(ctx, `UPDATE gatex_subscription_plans SET name = $2, updated_at = NOW() WHERE id = $1`, id, *p.Name)
		if isUnique(err, "gatex_subscription_plans_name_uidx") {
			return nil, ErrNameTaken
		}
		if err != nil {
			return nil, fmt.Errorf("gatex plans: update: %w", err)
		}
	}
	if p.Disabled != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_subscription_plans SET disabled_at = CASE WHEN $2 THEN COALESCE(disabled_at, NOW()) END,
  updated_at = NOW() WHERE id = $1`, id, *p.Disabled); err != nil {
			return nil, fmt.Errorf("gatex plans: update: %w", err)
		}
	}
	if p.Limits != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_subscription_plans SET daily_limit = $2, weekly_limit = $3, monthly_limit = $4,
  updated_at = NOW() WHERE id = $1`, id, p.Limits.Daily, p.Limits.Weekly, p.Limits.Monthly); err != nil {
			return nil, fmt.Errorf("gatex plans: update: %w", err)
		}
		if cur.GroupID != nil && s.admin != nil {
			l := catalog.Limits{Daily: p.Limits.Daily, Weekly: p.Limits.Weekly, Monthly: p.Limits.Monthly}
			in := &service.UpdateGroupInput{}
			in.DailyLimitUSD, in.WeeklyLimitUSD, in.MonthlyLimitUSD = l.ForUpdate()
			if _, err := s.admin.UpdateGroup(ctx, *cur.GroupID, in); err != nil {
				return nil, fmt.Errorf("gatex plans: write the quota to group %d: %w", *cur.GroupID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Reorder sets the tiers: ids lists every plan, lowest first.
func (s *Service) Reorder(ctx context.Context, ids []int64) ([]Plan, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE gatex_subscription_plans IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, fmt.Errorf("gatex plans: lock: %w", err)
	}
	var all []int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(array_agg(id ORDER BY id), '{}') FROM gatex_subscription_plans`).Scan(pq.Array(&all)); err != nil {
		return nil, fmt.Errorf("gatex plans: reorder: %w", err)
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	if len(ids) != len(all) || len(seen) != len(all) {
		return nil, invalid("ids must list every plan once")
	}
	for _, id := range all {
		if !seen[id] {
			return nil, invalid("ids must list every plan once")
		}
	}
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_subscription_plans SET tier = $2, updated_at = NOW() WHERE id = $1 AND tier <> $2`, id, i+1); err != nil {
			return nil, fmt.Errorf("gatex plans: reorder: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.List(ctx)
}

// Delete removes a plan that was never served (no group made, no change
// names it). A plan in use is disabled instead.
func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM gatex_subscription_plans p WHERE p.id = $1 AND p.group_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM gatex_subscription_changes c WHERE c.to_plan_id = p.id OR c.from_plan_id = p.id)`, id)
	if err != nil {
		return fmt.Errorf("gatex plans: delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return ErrInUse
}
