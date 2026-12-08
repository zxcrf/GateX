package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Plan is one subscription plan (订阅套餐, gatex_subscription_plans, migration
// gatex_0029) as the catalog serves it: an upstream group of the subscription
// type, kept equal to the public group (allowlist, routes, the channel
// binding, the source accounts), whose quota is the plan's. Plans differ only
// in their quota.
type Plan struct {
	ID   int64
	Name string
	// GroupName is the upstream group made for it (SubscriptionGroupName for
	// the first plan, the one gatex_public_gateway.sub_group_id names).
	GroupName string
	GroupID   *int64
	Limits    Limits
}

// Limits are a plan's daily / weekly / monthly quota in yuan (upstream's
// groups.*_limit_usd: GateX bills in CNY); nil = no limit. Upstream enforces a
// limit only when it is above 0 (Group.HasDailyLimit).
type Limits struct {
	Daily, Weekly, Monthly *float64
}

// SubscriptionGroupNameFor is the upstream group name of plan id: the first
// plan made takes SubscriptionGroupName (a rollback to the version before
// plans finds it), the others a name of their own.
func SubscriptionGroupNameFor(planID int64, first bool) string {
	if first {
		return SubscriptionGroupName
	}
	return SubscriptionGroupName + "-" + strconv.FormatInt(planID, 10)
}

// loadPlans reads every plan, by id.
func loadPlans(ctx context.Context, q querier) ([]Plan, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, group_name, group_id, daily_limit, weekly_limit, monthly_limit
FROM gatex_subscription_plans ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: read subscription plans: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Plan
	for rows.Next() {
		var p Plan
		var gid sql.NullInt64
		var d, w, m sql.NullFloat64
		if err := rows.Scan(&p.ID, &p.Name, &p.GroupName, &gid, &d, &w, &m); err != nil {
			return nil, fmt.Errorf("gatex catalog: read subscription plans: %w", err)
		}
		p.GroupID = nullID(gid)
		p.Limits = Limits{Daily: nullFloat(d), Weekly: nullFloat(w), Monthly: nullFloat(m)}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gatex catalog: read subscription plans: %w", err)
	}
	return out, nil
}

func nullFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}

// matches reports whether group g enforces these limits.
func (l Limits) matches(g *service.Group) bool {
	return limitEq(l.Daily, g.DailyLimitUSD) && limitEq(l.Weekly, g.WeeklyLimitUSD) && limitEq(l.Monthly, g.MonthlyLimitUSD)
}

// limitEq compares two limits as upstream enforces them: nil, 0 and below
// are all "no limit"; amounts compare to the column's 8 decimals.
func limitEq(a, b *float64) bool {
	on := func(x *float64) bool { return x != nil && *x > 0 }
	if !on(a) || !on(b) {
		return on(a) == on(b)
	}
	return math.Abs(*a-*b) < 5e-9
}

// ForUpdate is the limits as upstream's UpdateGroupInput takes them: a
// negative amount clears a limit (normalizeLimit), nil would leave it as is.
func (l Limits) ForUpdate() (d, w, m *float64) {
	set := func(x *float64) *float64 {
		v := -1.0
		if x != nil {
			v = *x
		}
		return &v
	}
	return set(l.Daily), set(l.Weekly), set(l.Monthly)
}

// String is the limits for steps and drift: "daily 30 / weekly - / monthly 600".
func (l Limits) String() string {
	f := func(x *float64) string {
		if x == nil || *x <= 0 {
			return "-"
		}
		return strconv.FormatFloat(*x, 'f', -1, 64)
	}
	return "daily " + f(l.Daily) + " / weekly " + f(l.Weekly) + " / monthly " + f(l.Monthly)
}

func groupLimits(g *service.Group) Limits {
	return Limits{Daily: g.DailyLimitUSD, Weekly: g.WeeklyLimitUSD, Monthly: g.MonthlyLimitUSD}
}

// groupSpec is one group that serves the catalog: the public group (plan nil)
// or a plan's.
type groupSpec struct {
	name, subscriptionType, description string
	// what names the group in steps and drift ("public group", "plan Pro
	// group"); label in changes ("group", "plan Pro group").
	what, label string
	plan        *Plan
}

const (
	publicGroupDescription = "GateX 模型目录的公共分组，由 GateX 发布对账维护，请勿手工修改。" + PublicMarker
	planGroupDescription   = "GateX 订阅套餐的分组：与公共分组相同的模型，按会员订阅的日/周/月额度计费（套餐与额度在 GateX 账单 & 充值 → 订阅里管理）。由 GateX 发布对账维护，请勿手工修改。" + PublicMarker
)

// specsOf is the groups that serve the catalog: the public group, then one per
// plan, by plan id.
func specsOf(plans []Plan) []groupSpec {
	out := []groupSpec{{name: PublicGroupName, subscriptionType: service.SubscriptionTypeStandard,
		description: publicGroupDescription, what: "public group", label: "group"}}
	for i := range plans {
		p := &plans[i]
		l := fmt.Sprintf("plan %s group", p.Name)
		out = append(out, groupSpec{name: p.GroupName, subscriptionType: service.SubscriptionTypeSubscription,
			description: planGroupDescription, what: l, label: l, plan: p})
	}
	return out
}

// ConvergePlans makes the groups of subscription plans that have none yet:
// a reconciliation, when the catalog is served already (before the first
// publication there is nothing to serve, and that publication makes them).
// It fails when a plan is still without its group afterwards.
func (s *Service) ConvergePlans(ctx context.Context) error {
	if s.up == nil {
		return ErrNoUpstream
	}
	st, err := readGateway(ctx, s.db)
	if err != nil {
		return err
	}
	if st.GroupID == nil || st.PendingPlans == 0 {
		return nil
	}
	if _, err := s.Reconcile(ctx); err != nil {
		var mf *ModelFailures
		if !errors.As(err, &mf) {
			return err
		}
		// Some models failed, the shared steps (the groups) went through.
	}
	if st, err = readGateway(ctx, s.db); err != nil {
		return err
	}
	if st.PendingPlans > 0 {
		return fmt.Errorf("gatex catalog: %d subscription plan(s) still without a group: %s", st.PendingPlans, st.LastError)
	}
	return nil
}
