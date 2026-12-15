//go:build integration

package gatex_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// planRow is a plan as GET /admin/subscription-plans gives it.
type planRow struct {
	ID                  int64    `json:"id"`
	Name                string   `json:"name"`
	Tier                int      `json:"tier"`
	DailyLimit          *float64 `json:"daily_limit"`
	WeeklyLimit         *float64 `json:"weekly_limit"`
	MonthlyLimit        *float64 `json:"monthly_limit"`
	GroupID             *int64   `json:"group_id"`
	Disabled            bool     `json:"disabled"`
	ActiveSubscriptions int      `json:"active_subscriptions"`
	PendingDowngrades   int      `json:"pending_downgrades"`
}

// assignRow is one member's result of POST /admin/subscription-plans/:id/assign.
type assignRow struct {
	UserID         int64      `json:"user_id"`
	Action         string     `json:"action"`
	SubscriptionID int64      `json:"subscription_id"`
	ExpiresAt      *time.Time `json:"expires_at"`
	FromPlanID     int64      `json:"from_plan_id"`
	EffectiveAt    *time.Time `json:"effective_at"`
	CanceledChange bool       `json:"canceled_change"`
	KeysMoved      int        `json:"keys_moved"`
	Error          string     `json:"error"`
}

type changeRow struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	Kind               string     `json:"kind"`
	Status             string     `json:"status"`
	FromSubscriptionID int64      `json:"from_subscription_id"`
	FromPlanID         *int64     `json:"from_plan_id"`
	ToPlanID           int64      `json:"to_plan_id"`
	ToSubscriptionID   *int64     `json:"to_subscription_id"`
	ValidityDays       int        `json:"validity_days"`
	EffectiveAt        *time.Time `json:"effective_at"`
	AppliedAt          *time.Time `json:"applied_at"`
	LastError          string     `json:"last_error"`
}

func (k *keysEnv) createPlan(name string, limits map[string]any) planRow {
	k.t.Helper()
	body := map[string]any{"name": name}
	for f, v := range limits {
		body[f] = v
	}
	r := k.call("POST", "/admin/subscription-plans", k.adm, body)
	require.Equal(k.t, 200, r.Status, r.raw)
	var p struct {
		Plan       planRow `json:"plan"`
		GroupError string  `json:"group_error"`
	}
	r.into(k.t, &p)
	require.Empty(k.t, p.GroupError)
	return p.Plan
}

func (k *keysEnv) plans() map[string]planRow {
	k.t.Helper()
	r := k.call("GET", "/admin/subscription-plans", k.adm, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	var p struct {
		Items []planRow `json:"items"`
	}
	r.into(k.t, &p)
	out := map[string]planRow{}
	for _, it := range p.Items {
		out[it.Name] = it
	}
	return out
}

func (k *keysEnv) assign(plan int64, days int, users ...int64) []assignRow {
	k.t.Helper()
	r := k.call("POST", fmt.Sprintf("/admin/subscription-plans/%d/assign", plan), k.adm,
		map[string]any{"user_ids": users, "validity_days": days, "notes": "plans test"})
	require.Equal(k.t, 200, r.Status, r.raw)
	var p struct {
		Items  []assignRow    `json:"items"`
		Counts map[string]int `json:"counts"`
	}
	r.into(k.t, &p)
	require.Len(k.t, p.Items, len(users))
	return p.Items
}

func (k *keysEnv) planChanges(subIDs ...int64) []changeRow {
	k.t.Helper()
	q := ""
	for i, id := range subIDs {
		if i > 0 {
			q += ","
		}
		q += fmt.Sprint(id)
	}
	r := k.call("GET", "/admin/subscription-changes?subscription_ids="+q, k.adm, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	var p struct {
		Items []changeRow `json:"items"`
	}
	r.into(k.t, &p)
	return p.Items
}

// sub is an upstream subscription row as stored.
type subRow struct {
	group     int64
	status    string
	expiresAt time.Time
	deleted   bool
}

func (k *keysEnv) subscription(id int64) subRow {
	k.t.Helper()
	var s subRow
	var del sql.NullTime
	require.NoError(k.t, k.db.QueryRow(`SELECT group_id, status, expires_at, deleted_at FROM user_subscriptions WHERE id = $1`, id).
		Scan(&s.group, &s.status, &s.expiresAt, &del))
	s.deleted = del.Valid
	return s
}

// activeGroups is the groups the user holds an active subscription on.
func (k *keysEnv) activeGroups(native int64) []int64 {
	k.t.Helper()
	rows, err := k.db.Query(`SELECT group_id FROM user_subscriptions WHERE user_id = $1 AND deleted_at IS NULL
AND status = 'active' AND expires_at > NOW() ORDER BY group_id`, native)
	require.NoError(k.t, err)
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var g int64
		require.NoError(k.t, rows.Scan(&g))
		out = append(out, g)
	}
	require.NoError(k.t, rows.Err())
	return out
}

func (k *keysEnv) keyGroup(id int64) *int64 {
	k.t.Helper()
	var g sql.NullInt64
	require.NoError(k.t, k.db.QueryRow(`SELECT group_id FROM api_keys WHERE id = $1`, id).Scan(&g))
	if !g.Valid {
		return nil
	}
	return &g.Int64
}

func groupLimits(t *testing.T, db interface {
	QueryRow(string, ...any) *sql.Row
}, gid int64) [3]*float64 {
	t.Helper()
	var d, w, m sql.NullFloat64
	require.NoError(t, db.QueryRow(`SELECT daily_limit_usd, weekly_limit_usd, monthly_limit_usd FROM groups WHERE id = $1`, gid).Scan(&d, &w, &m))
	out := [3]*float64{}
	for i, v := range []sql.NullFloat64{d, w, m} {
		if v.Valid {
			f := v.Float64
			out[i] = &f
		}
	}
	return out
}

// Before the first publication a plan has no group: it can be edited and
// deleted, not assigned. Its quota is checked (0 is not a limit: upstream
// reads it as none).
func TestSubscriptionPlansBeforePublication(t *testing.T) {
	k := newKeysEnvOpts(t, envOpts{catalogUpstream: true, plans: true})
	require.Empty(t, k.plans(), "a site has no plan until one is made")

	for _, body := range []map[string]any{
		{"name": "Plus", "daily_limit": 0},
		{"name": "Plus", "weekly_limit": -5},
		{"name": "Plus", "monthly_limit": 1.234},
		{"name": " "},
	} {
		r := k.call("POST", "/admin/subscription-plans", k.adm, body)
		require.Equal(t, 400, r.Status, "%v: %s", body, r.raw)
	}
	p := k.createPlan("Plus", map[string]any{"daily_limit": 30})
	require.Nil(t, p.GroupID)
	require.Equal(t, 1, p.Tier)
	r := k.call("POST", "/admin/subscription-plans", k.adm, map[string]any{"name": "plus"})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PLAN_NAME_TAKEN", r.Reason)

	r = k.call("POST", fmt.Sprintf("/admin/subscription-plans/%d/assign", p.ID), k.adm,
		map[string]any{"user_ids": []int64{k.bob.NativeUserID}, "validity_days": 30})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PLAN_NOT_READY", r.Reason)

	// Members read the plans (names and quotas), not the admin routes.
	r = k.call("GET", "/team/subscription-plans", k.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, `"name":"Plus"`)
	require.Equal(t, 403, k.call("GET", "/admin/subscription-plans", k.bs, nil).Status)
	require.Equal(t, 403, k.call("POST", fmt.Sprintf("/admin/subscription-plans/%d/assign", p.ID), k.as,
		map[string]any{"user_ids": []int64{k.bob.NativeUserID}, "validity_days": 30}).Status)

	r = k.call("DELETE", fmt.Sprintf("/admin/subscription-plans/%d", p.ID), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Empty(t, k.plans())
}

// Plans on a published catalog, with the real upstream services: each plan is
// a subscription composite group serving the public group's catalog (the
// same routes and allowlist, one channel pricing all), its quota on the
// group; the web learns the groups with the aliases, the gateway's grant
// projection covers them.
func TestSubscriptionPlansWithTheRealUpstream(t *testing.T) {
	g := newGrantsEnvOpts(t, envOpts{plans: true})
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "secret-x", true)

	var pub int64
	require.NoError(t, g.db.QueryRow(`SELECT group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&pub))
	r := g.call("GET", "/team/me/model-aliases", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"subscription_group_ids":[]`)
	require.Contains(t, string(r.Data), `"subscription_group_id":null`)

	plus := g.createPlan("Plus", map[string]any{"daily_limit": 30, "monthly_limit": 600})
	pro := g.createPlan("Pro", map[string]any{"daily_limit": 100})
	require.NotNil(t, plus.GroupID, "a plan made on a published catalog gets its group at once")
	require.NotNil(t, pro.GroupID)
	require.Equal(t, []int{1, 2}, []int{plus.Tier, pro.Tier})

	for _, c := range []struct {
		p    planRow
		name string
	}{{plus, "gatex-public-sub"}, {pro, fmt.Sprintf("gatex-public-sub-%d", pro.ID)}} {
		var name, subType string
		require.NoError(t, g.db.QueryRow(`SELECT name, subscription_type FROM groups WHERE id = $1 AND deleted_at IS NULL`, *c.p.GroupID).Scan(&name, &subType))
		require.Equal(t, c.name, name)
		require.Equal(t, service.SubscriptionTypeSubscription, subType)
	}
	var pubType string
	require.NoError(t, g.db.QueryRow(`SELECT subscription_type FROM groups WHERE id = $1`, pub).Scan(&pubType))
	require.Equal(t, service.SubscriptionTypeStandard, pubType, "the public group stays the balance group")
	require.Equal(t, [3]*float64{ptrF(30), nil, ptrF(600)}, groupLimits(t, g.db, *plus.GroupID))
	require.Equal(t, [3]*float64{ptrF(100), nil, nil}, groupLimits(t, g.db, *pro.GroupID))
	// The first plan's group is the one a rollback to the single subscription
	// group knows.
	var subGroup sql.NullInt64
	require.NoError(t, g.db.QueryRow(`SELECT sub_group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&subGroup))
	require.Equal(t, *plus.GroupID, subGroup.Int64)

	// The same routes and allowlist on every group, and one channel pricing all.
	routes := func(gid int64) []string {
		rows, err := g.db.Query(`SELECT public_model || '=' || target_platform || '>' || upstream_model FROM composite_model_routes
WHERE group_id = $1 AND deleted_at IS NULL ORDER BY 1`, gid)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}
	allowlist := func(gid int64) string {
		var al string
		require.NoError(t, g.db.QueryRow(`SELECT model_allowlist::text FROM groups WHERE id = $1`, gid).Scan(&al))
		return al
	}
	require.Equal(t, []string{"pub-model=openai>pub-model", "secret-x=openai>secret-x", "secret-y=openai>secret-y"}, routes(pub))
	for _, gid := range []int64{*plus.GroupID, *pro.GroupID} {
		require.Equal(t, routes(pub), routes(gid))
		require.Equal(t, allowlist(pub), allowlist(gid))
	}
	rows, err := g.db.Query(`SELECT group_id FROM channel_groups WHERE channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1) ORDER BY group_id`)
	require.NoError(t, err)
	bound := []int64{}
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		bound = append(bound, id)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	want := []int64{pub, *plus.GroupID, *pro.GroupID}
	slices.Sort(want)
	require.Equal(t, want, bound)
	g.noDrift()

	// The quota: a limit replaced, one cleared (null), 0 refused.
	r = g.call("PATCH", fmt.Sprintf("/admin/subscription-plans/%d", plus.ID), g.adm,
		map[string]any{"limits": map[string]any{"daily_limit": 0, "weekly_limit": nil, "monthly_limit": nil}})
	require.Equal(t, 400, r.Status, r.raw)
	r = g.call("PATCH", fmt.Sprintf("/admin/subscription-plans/%d", plus.ID), g.adm,
		map[string]any{"limits": map[string]any{"daily_limit": 50, "weekly_limit": 200, "monthly_limit": nil}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, [3]*float64{ptrF(50), ptrF(200), nil}, groupLimits(t, g.db, *plus.GroupID))
	g.noDrift()
	// An edit on upstream's side is drift, and a reconcile puts the plan's back.
	_, err = g.db.Exec(`UPDATE groups SET daily_limit_usd = 1 WHERE id = $1`, *pro.GroupID)
	require.NoError(t, err)
	r = g.call("GET", "/admin/catalog/gateway", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, "quota is daily 1 / weekly - / monthly -, the plan's is daily 100 / weekly - / monthly -")
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.Equal(t, [3]*float64{ptrF(100), nil, nil}, groupLimits(t, g.db, *pro.GroupID))
	g.noDrift()

	// The web learns the plans' groups with the aliases (the plaza shows the
	// catalog once, not once per plan), and the gateway knows them.
	require.Eventually(t, func() bool {
		ids, known := g.module.Grants.SubscriptionGroups()
		return known && slices.Equal(ids, []int64{*plus.GroupID, *pro.GroupID})
	}, 5*time.Second, 20*time.Millisecond)
	r = g.call("GET", "/team/me/model-aliases", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var p struct {
		GroupID    *int64  `json:"group_id"`
		SubGroupID *int64  `json:"subscription_group_id"`
		SubGroups  []int64 `json:"subscription_group_ids"`
	}
	r.into(t, &p)
	require.Equal(t, pub, *p.GroupID)
	require.Equal(t, *plus.GroupID, *p.SubGroupID)
	require.Equal(t, []int64{*plus.GroupID, *pro.GroupID}, p.SubGroups)

	// The plaza projects a plan's group like the public group: the granted
	// model reaches its holder only.
	plaza := func(gid int64, native int64) []string {
		models := []service.PlazaModel{}
		for _, n := range g.pricedNames() {
			models = append(models, service.PlazaModel{Name: n, Platform: "openai"})
		}
		names := []string{}
		for _, grp := range servermiddleware.GatexPlazaGroups([]service.PlazaGroup{{ID: gid, Name: "plan", Models: models}}, native) {
			for _, m := range grp.Models {
				names = append(names, m.Name)
			}
		}
		slices.Sort(names)
		return names
	}
	for _, gid := range []int64{*plus.GroupID, *pro.GroupID} {
		require.Equal(t, []string{"pub-model", "secret-x"}, plaza(gid, g.bob.NativeUserID))
		require.Equal(t, []string{"pub-model"}, plaza(gid, g.carol.NativeUserID))
		require.Equal(t, []string{"pub-model"}, plaza(gid, 0))
	}

	// Order is rank: reorder lists every plan.
	r = g.call("POST", "/admin/subscription-plans/reorder", g.adm, map[string]any{"ids": []int64{pro.ID}})
	require.Equal(t, 400, r.Status, r.raw)
	r = g.call("POST", "/admin/subscription-plans/reorder", g.adm, map[string]any{"ids": []int64{pro.ID, plus.ID}})
	require.Equal(t, 200, r.Status, r.raw)
	ps := g.plans()
	require.Equal(t, 1, ps["Pro"].Tier)
	require.Equal(t, 2, ps["Plus"].Tier)

	// A plan with a group stays (its group serves subscriptions); disabling it
	// stops new assignments.
	r = g.call("DELETE", fmt.Sprintf("/admin/subscription-plans/%d", pro.ID), g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PLAN_IN_USE", r.Reason)
	r = g.call("PATCH", fmt.Sprintf("/admin/subscription-plans/%d", pro.ID), g.adm, map[string]any{"disabled": true})
	require.Equal(t, 200, r.Status, r.raw)
	r = g.call("POST", fmt.Sprintf("/admin/subscription-plans/%d/assign", pro.ID), g.adm,
		map[string]any{"user_ids": []int64{g.bob.NativeUserID}, "validity_days": 30})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PLAN_DISABLED", r.Reason)
}

// Changing plans, the way the vendors do it: an upgrade applies now (the old
// plan ends, the new one runs its days from today, the member's subscription
// keys move to it); a downgrade waits for the end of the current term (it can
// be replaced or canceled until then); the same plan extends. A member holds
// one plan: restoring a replaced subscription, or one beside another plan,
// is refused.
func TestSubscriptionPlanChanges(t *testing.T) {
	g := newGrantsEnvOpts(t, envOpts{plans: true})
	ctx := context.Background()
	plus := g.createPlan("Plus", map[string]any{"daily_limit": 30})
	pro := g.createPlan("Pro", map[string]any{"daily_limit": 100})
	bob := g.bob.NativeUserID

	// Not a member: refused for that user only.
	var outsider int64
	require.NoError(t, g.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('outside@example.com', 'x', 'user') RETURNING id`).Scan(&outsider))
	r := g.call("POST", fmt.Sprintf("/admin/subscription-plans/%d/assign", plus.ID), g.adm,
		map[string]any{"user_ids": []int64{bob}, "validity_days": 0})
	require.Equal(t, 400, r.Status, r.raw)

	res := g.assign(plus.ID, 30, bob, outsider)
	require.Equal(t, "assigned", res[0].Action, res[0].Error)
	require.Equal(t, "failed", res[1].Action)
	require.Contains(t, res[1].Error, "not a GateX member")
	plusSub := res[0].SubscriptionID
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), *res[0].ExpiresAt, time.Minute)
	require.Equal(t, []int64{*plus.GroupID}, g.activeGroups(bob))
	require.Empty(t, g.activeGroups(outsider))

	// Bob's key bills his subscription (the key page binds it to his plan).
	gid := *plus.GroupID
	_, err := g.deps.PlanAdmin.AdminUpdateAPIKeyGroupID(ctx, g.bobKey, &gid)
	require.NoError(t, err)

	// The same plan again: extended.
	res = g.assign(plus.ID, 10, bob)
	require.Equal(t, "extended", res[0].Action, res[0].Error)
	require.Equal(t, plusSub, res[0].SubscriptionID)
	require.WithinDuration(t, time.Now().Add(40*24*time.Hour), g.subscription(plusSub).expiresAt, time.Minute)

	// Upgrade: now.
	res = g.assign(pro.ID, 30, bob)
	require.Equal(t, "upgraded", res[0].Action, res[0].Error)
	require.Empty(t, res[0].Error)
	require.Equal(t, plus.ID, res[0].FromPlanID)
	require.Equal(t, 1, res[0].KeysMoved)
	proSub := res[0].SubscriptionID
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), *res[0].ExpiresAt, time.Minute, "the new plan runs its days from today")
	require.True(t, g.subscription(plusSub).deleted, "the old plan ends")
	require.Equal(t, []int64{*pro.GroupID}, g.activeGroups(bob))
	require.Equal(t, *pro.GroupID, *g.keyGroup(g.bobKey))
	ch := g.planChanges(plusSub)
	require.Len(t, ch, 1)
	require.Equal(t, "upgrade", ch[0].Kind)
	require.Equal(t, "applied", ch[0].Status)
	require.Equal(t, proSub, *ch[0].ToSubscriptionID)
	// Restoring the replaced subscription would give bob two plans.
	r = g.call("POST", fmt.Sprintf("/admin/subscriptions/%d/restore", plusSub), g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_SUBSCRIPTION_REPLACED", r.Reason)

	// Downgrade: at the end of the term. Bob keeps Pro until then and sees it.
	res = g.assign(plus.ID, 7, bob)
	require.Equal(t, "scheduled", res[0].Action, res[0].Error)
	require.Equal(t, pro.ID, res[0].FromPlanID)
	require.Zero(t, res[0].SubscriptionID)
	require.WithinDuration(t, g.subscription(proSub).expiresAt, *res[0].EffectiveAt, time.Second)
	require.Equal(t, []int64{*pro.GroupID}, g.activeGroups(bob))
	// Assigning again replaces the scheduled change (one per member).
	res = g.assign(plus.ID, 14, bob)
	require.Equal(t, "scheduled", res[0].Action, res[0].Error)
	var pending, canceled int
	require.NoError(t, g.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE status = 'pending'), COUNT(*) FILTER (WHERE status = 'canceled' AND cancel_reason = 'replaced')
FROM gatex_subscription_changes WHERE user_id = $1`, bob).Scan(&pending, &canceled))
	require.Equal(t, []int{1, 1}, []int{pending, canceled})
	r = g.call("GET", "/team/me/subscription-change", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var own struct {
		Change *changeRow `json:"change"`
	}
	r.into(t, &own)
	require.NotNil(t, own.Change)
	require.Equal(t, "downgrade", own.Change.Kind)
	require.Equal(t, plus.ID, own.Change.ToPlanID)
	require.Equal(t, 14, own.Change.ValidityDays)
	require.WithinDuration(t, g.subscription(proSub).expiresAt, *own.Change.EffectiveAt, time.Second)
	ps := g.plans()
	require.Equal(t, 1, ps["Pro"].ActiveSubscriptions)
	require.Equal(t, 1, ps["Plus"].PendingDowngrades)
	require.Equal(t, 0, ps["Plus"].ActiveSubscriptions)

	// Canceled: bob stays on Pro; nothing happens at the end.
	r = g.call("DELETE", fmt.Sprintf("/admin/subscription-changes/%d", own.Change.ID), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 404, g.call("DELETE", fmt.Sprintf("/admin/subscription-changes/%d", own.Change.ID), g.adm, nil).Status)
	r = g.call("GET", "/team/me/subscription-change", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"change":null`)

	// Scheduled again, it applies when Pro ends: Plus for its days, bob's key
	// on it.
	res = g.assign(plus.ID, 7, bob)
	require.Equal(t, "scheduled", res[0].Action, res[0].Error)
	n, err := g.module.Plans.RunDue(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "not due before the term ends")
	_, err = g.db.Exec(`UPDATE user_subscriptions SET expires_at = NOW() + interval '5 seconds' WHERE id = $1`, proSub)
	require.NoError(t, err)
	n, err = g.module.Plans.RunDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	ch = g.planChanges(proSub)
	require.Len(t, ch, 1)
	require.Equal(t, "downgrade", ch[0].Kind)
	require.Equal(t, "applied", ch[0].Status)
	require.Empty(t, ch[0].LastError)
	newPlus := *ch[0].ToSubscriptionID
	require.Equal(t, *plus.GroupID, g.subscription(newPlus).group)
	require.WithinDuration(t, time.Now().Add(7*24*time.Hour), g.subscription(newPlus).expiresAt, time.Minute)
	require.Equal(t, *plus.GroupID, *g.keyGroup(g.bobKey))
	n, err = g.module.Plans.RunDue(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "applied once")

	// A scheduled change whose subscription is revoked goes with it.
	erin := g.erin.NativeUserID
	res = g.assign(pro.ID, 30, erin)
	require.Equal(t, "assigned", res[0].Action, res[0].Error)
	erinPro := res[0].SubscriptionID
	res = g.assign(plus.ID, 30, erin)
	require.Equal(t, "scheduled", res[0].Action, res[0].Error)
	require.NoError(t, g.subs.RevokeSubscription(ctx, erinPro))
	n, err = g.module.Plans.RunDue(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	var reason string
	require.NoError(t, g.db.QueryRow(`SELECT cancel_reason FROM gatex_subscription_changes WHERE user_id = $1 AND kind = 'downgrade'`, erin).Scan(&reason))
	require.Equal(t, "revoked", reason)
	require.Empty(t, g.activeGroups(erin))

	// Restore: not beside another plan; alone, it comes back.
	res = g.assign(plus.ID, 30, erin)
	require.Equal(t, "assigned", res[0].Action, res[0].Error)
	erinPlus := res[0].SubscriptionID
	r = g.call("POST", fmt.Sprintf("/admin/subscriptions/%d/restore", erinPro), g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PLAN_HELD", r.Reason)
	require.NoError(t, g.subs.RevokeSubscription(ctx, erinPlus))
	r = g.call("POST", fmt.Sprintf("/admin/subscriptions/%d/restore", erinPro), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, []int64{*pro.GroupID}, g.activeGroups(erin))
}
