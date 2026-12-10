//go:build integration

package gatex_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type ratePolicy struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	IsDefault    bool   `json:"is_default"`
	MemberCount  int    `json:"member_count"`
	KeyCount     int    `json:"key_count"`
	RequestRules []rule `json:"request_rules"`
	TokenRules   []rule `json:"token_rules"`
	// Scheduled periods (rate_schedules_integration_test.go).
	Schedules      []schedule `json:"schedules"`
	Timezone       string     `json:"timezone"`
	ActiveSchedule *int       `json:"active_schedule"`
}

type rule struct {
	Limit         int64 `json:"limit"`
	WindowSeconds int   `json:"window_seconds"`
}

type rateBinding struct {
	ID           int64  `json:"id"`
	PolicyID     int64  `json:"policy_id"`
	PolicyName   string `json:"policy_name"`
	TargetType   string `json:"target_type"`
	TargetID     int64  `json:"target_id"`
	NativeUserID int64  `json:"native_user_id"`
	KeyName      string `json:"key_name"`
	Email        string `json:"email"`
	TeamName     string `json:"team_name"`
	Gone         bool   `json:"gone"`
}

type rateEnv struct {
	*env
	adm *session
}

// rateClock pins the windows 20s before a minute boundary, so a test never
// straddles one (miniredis only expires keys when told to).
func rateClock() time.Time { return time.Unix(1_700_000_020, 0) }

func newRateEnv(t *testing.T) *rateEnv {
	e := newEnv(t, envOpts{opt: gatex.Options{RateLimits: gatex.RateLimitOptions{Now: rateClock}}})
	return &rateEnv{env: e, adm: e.admin()}
}

const radm = base + "/admin"

func (r *rateEnv) createPolicy(body gin.H) ratePolicy {
	r.t.Helper()
	res := r.do("POST", radm+"/rate-policies", r.adm.jwt, body)
	require.Equal(r.t, 201, res.Status, res.raw)
	var p ratePolicy
	res.into(r.t, &p)
	return p
}

func (r *rateEnv) bind(typ string, target, policy int64) rateBinding {
	r.t.Helper()
	res := r.do("PUT", radm+"/rate-bindings", r.adm.jwt, gin.H{"target_type": typ, "target_id": target, "policy_id": policy})
	require.Equal(r.t, 200, res.Status, res.raw)
	var b rateBinding
	res.into(r.t, &b)
	return b
}

func (r *rateEnv) key(native int64, name string) int64 {
	r.t.Helper()
	var id int64
	require.NoError(r.t, r.db.QueryRow(`INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, $2, $3, 'active') RETURNING id`,
		native, fmt.Sprintf("sk-rate-%s-%d", name, time.Now().UnixNano()), name).Scan(&id))
	return id
}

func TestRatePolicyCRUD(t *testing.T) {
	r := newRateEnv(t)

	// Validation detail is shown.
	res := r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": "bad", "request_rules": []rule{{10, 60}, {20, 60}}})
	require.Equal(t, 400, res.Status, res.raw)
	require.Equal(t, "GATEX_RATE_INVALID_POLICY", res.Reason)
	require.Contains(t, res.Msg, "same window")
	res = r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": "bad", "token_rules": []rule{{10, 86401}}})
	require.Equal(t, 400, res.Status, res.raw)
	res = r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": "   "})
	require.Equal(t, 400, res.Status, res.raw)
	res = r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": "six", "request_rules": []rule{{1, 1}, {1, 2}, {1, 3}, {1, 4}, {1, 5}, {1, 6}}})
	require.Equal(t, 400, res.Status, res.raw)

	std := r.createPolicy(gin.H{"name": "标准", "description": "默认", "request_rules": []rule{{600, 3600}, {60, 60}},
		"token_rules": []rule{{100000, 60}}, "is_default": true})
	require.True(t, std.IsDefault)
	require.Equal(t, []rule{{60, 60}, {600, 3600}}, std.RequestRules, "sorted by window")

	res = r.do("POST", radm+"/rate-policies", r.adm.jwt, gin.H{"name": " 标准 "})
	require.Equal(t, 409, res.Status, res.raw)
	require.Equal(t, "GATEX_RATE_POLICY_NAME_TAKEN", res.Reason)

	// Taking the default moves it.
	strict := r.createPolicy(gin.H{"name": "Strict", "request_rules": []rule{{5, 60}}, "is_default": true})
	var list []ratePolicy
	res = r.do("GET", radm+"/rate-policies", r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	res.into(t, &list)
	require.Len(t, list, 2)
	require.Equal(t, strict.ID, list[0].ID, "default first")
	require.True(t, list[0].IsDefault)
	require.False(t, list[1].IsDefault)

	// Update (full replace), names compare case-insensitively.
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, std.ID), r.adm.jwt, gin.H{"name": "STRICT"})
	require.Equal(t, 409, res.Status, res.raw)
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, std.ID), r.adm.jwt, gin.H{"name": "标准", "token_rules": []rule{{5000, 60}}})
	require.Equal(t, 200, res.Status, res.raw)
	var upd ratePolicy
	res.into(t, &upd)
	require.Empty(t, upd.RequestRules)
	require.Equal(t, []rule{{5000, 60}}, upd.TokenRules)
	require.False(t, upd.IsDefault)
	// is_default left out keeps the flag; false clears it.
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, strict.ID), r.adm.jwt, gin.H{"name": "Strict", "request_rules": []rule{{6, 60}}})
	require.Equal(t, 200, res.Status, res.raw)
	res.into(t, &upd)
	require.True(t, upd.IsDefault, "omitted is_default keeps the default")
	require.Equal(t, []rule{{6, 60}}, upd.RequestRules)
	res = r.do("PUT", fmt.Sprintf("%s/rate-policies/%d", radm, strict.ID), r.adm.jwt, gin.H{"name": "Strict", "is_default": false})
	require.Equal(t, 200, res.Status, res.raw)
	res.into(t, &upd)
	require.False(t, upd.IsDefault)
	res = r.do("PUT", radm+"/rate-policies/999999", r.adm.jwt, gin.H{"name": "x"})
	require.Equal(t, 404, res.Status, res.raw)
	res = r.do("GET", radm+"/rate-policies/999999", r.adm.jwt, nil)
	require.Equal(t, 404, res.Status, res.raw)

	// A bound policy cannot be deleted.
	team := r.createTeam(r.adm, r.adm.teamID, "alpha")
	m := r.createMember(r.adm, team, "m@example.com", "team_member")
	b := r.bind("member", m.MemberID, std.ID)
	res = r.do("DELETE", fmt.Sprintf("%s/rate-policies/%d", radm, std.ID), r.adm.jwt, nil)
	require.Equal(t, 409, res.Status, res.raw)
	require.Equal(t, "GATEX_RATE_POLICY_IN_USE", res.Reason)
	res = r.do("DELETE", fmt.Sprintf("%s/rate-bindings/%d", radm, b.ID), r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	res = r.do("DELETE", fmt.Sprintf("%s/rate-bindings/%d", radm, b.ID), r.adm.jwt, nil)
	require.Equal(t, 404, res.Status, res.raw)
	res = r.do("DELETE", fmt.Sprintf("%s/rate-policies/%d", radm, std.ID), r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	res = r.do("DELETE", fmt.Sprintf("%s/rate-policies/%d", radm, std.ID), r.adm.jwt, nil)
	require.Equal(t, 404, res.Status, res.raw)

	// Platform administrator only: a team admin is refused on every route.
	ta := r.createMember(r.adm, team, "ta@example.com", "team_admin")
	ts := r.firstLogin(ta)
	for _, rt := range [][2]string{{"GET", "/rate-policies"}, {"POST", "/rate-policies"}, {"PUT", "/rate-bindings"}, {"GET", "/rate-limits/effective?member_id=1"}} {
		res = r.do(rt[0], radm+rt[1], ts.jwt, gin.H{"name": "x"})
		require.Equal(t, 403, res.Status, "%s %s: %s", rt[0], rt[1], res.raw)
	}
}

func TestRateBindings(t *testing.T) {
	r := newRateEnv(t)
	p1 := r.createPolicy(gin.H{"name": "p1", "request_rules": []rule{{10, 60}}})
	p2 := r.createPolicy(gin.H{"name": "p2", "token_rules": []rule{{1000, 60}}})
	alpha := r.createTeam(r.adm, r.adm.teamID, "alpha")
	beta := r.createTeam(r.adm, r.adm.teamID, "beta")
	ann := r.createMember(r.adm, alpha, "ann@example.com", "team_member")
	ann2 := r.createMember(r.adm, beta, "ann@example.com", "team_member") // same person, second member row
	require.False(t, ann2.NewPerson)
	require.NotEqual(t, ann.NativeUserID, ann2.NativeUserID)
	key := r.key(ann.NativeUserID, "ann-laptop")

	bm := r.bind("member", ann.MemberID, p1.ID)
	require.Equal(t, ann.NativeUserID, bm.NativeUserID)
	require.Equal(t, "ann@example.com", bm.Email)
	require.Equal(t, "alpha", bm.TeamName)
	bk := r.bind("api_key", key, p2.ID)
	require.Equal(t, "ann-laptop", bk.KeyName)
	require.Equal(t, "ann@example.com", bk.Email, "a key shows its owner")
	require.Equal(t, ann.NativeUserID, bk.NativeUserID)

	// Rebinding replaces (same binding row, new policy).
	again := r.bind("member", ann.MemberID, p2.ID)
	require.Equal(t, bm.ID, again.ID)
	require.Equal(t, p2.ID, again.PolicyID)

	// Missing targets and policies.
	for _, c := range []struct {
		typ            string
		target, policy int64
		status         int
	}{
		{"member", 999999, p1.ID, 404},
		{"api_key", 999999, p1.ID, 404},
		{"member", ann2.MemberID, 999999, 404},
		{"team", ann2.MemberID, p1.ID, 400},
	} {
		res := r.do("PUT", radm+"/rate-bindings", r.adm.jwt, gin.H{"target_type": c.typ, "target_id": c.target, "policy_id": c.policy})
		require.Equal(t, c.status, res.Status, "%+v %s", c, res.raw)
	}
	// A removed member and a deleted key cannot be bound.
	res := r.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, ann2.MemberID), r.adm.jwt, nil)
	require.Contains(t, []int{200, 202}, res.Status, res.raw)
	res = r.do("PUT", radm+"/rate-bindings", r.adm.jwt, gin.H{"target_type": "member", "target_id": ann2.MemberID, "policy_id": p1.ID})
	require.Equal(t, 404, res.Status, res.raw)
	gone := r.key(ann.NativeUserID, "old")
	_, err := r.db.Exec(`UPDATE api_keys SET deleted_at = NOW() WHERE id = $1`, gone)
	require.NoError(t, err)
	res = r.do("PUT", radm+"/rate-bindings", r.adm.jwt, gin.H{"target_type": "api_key", "target_id": gone, "policy_id": p1.ID})
	require.Equal(t, 404, res.Status, res.raw)

	// Listing, filters and search.
	list := func(q string) ([]rateBinding, int) {
		res := r.do("GET", radm+"/rate-bindings"+q, r.adm.jwt, nil)
		require.Equal(t, 200, res.Status, res.raw)
		var page struct {
			Items []rateBinding `json:"items"`
			Total int           `json:"total"`
		}
		res.into(t, &page)
		return page.Items, page.Total
	}
	items, total := list("")
	require.Equal(t, 2, total)
	require.Len(t, items, 2)
	_, total = list("?target_type=api_key")
	require.Equal(t, 1, total)
	_, total = list(fmt.Sprintf("?policy_id=%d", p1.ID))
	require.Equal(t, 0, total)
	_, total = list("?search=LAPTOP")
	require.Equal(t, 1, total)
	_, total = list("?search=ann%40")
	require.Equal(t, 2, total, "the member and the key of the owner")
	_, total = list("?search=%25")
	require.Equal(t, 0, total, "LIKE wildcards are literal")
	res = r.do("GET", radm+"/rate-bindings?target_type=team", r.adm.jwt, nil)
	require.Equal(t, 400, res.Status, res.raw)

	// Policy counts.
	res = r.do("GET", fmt.Sprintf("%s/rate-policies/%d", radm, p2.ID), r.adm.jwt, nil)
	var pu ratePolicy
	res.into(t, &pu)
	require.Equal(t, 1, pu.MemberCount)
	require.Equal(t, 1, pu.KeyCount)

	// A key deleted after binding shows as gone.
	_, err = r.db.Exec(`UPDATE api_keys SET deleted_at = NOW() WHERE id = $1`, key)
	require.NoError(t, err)
	items, _ = list("?target_type=api_key")
	require.True(t, items[0].Gone)
}

type subjectView struct {
	Type         string        `json:"type"`
	ID           int64         `json:"id"`
	NativeUserID int64         `json:"native_user_id"`
	Source       string        `json:"source"`
	Policy       *ratePolicy   `json:"policy"`
	BindingID    int64         `json:"binding_id"`
	RequestUsage []usageOfRule `json:"request_usage"`
	TokenUsage   []usageOfRule `json:"token_usage"`
}

type usageOfRule struct {
	Limit int64 `json:"limit"`
	Used  int64 `json:"used"`
}

func (r *rateEnv) effective(q string) (member, key *subjectView) {
	r.t.Helper()
	res := r.do("GET", radm+"/rate-limits/effective?"+q, r.adm.jwt, nil)
	require.Equal(r.t, 200, res.Status, res.raw)
	var v struct {
		Member *subjectView `json:"member"`
		APIKey *subjectView `json:"api_key"`
	}
	res.into(r.t, &v)
	return v.Member, v.APIKey
}

// billing builds upstream's billing service over the test database and Redis,
// as the gateway uses it before every request.
func (r *rateEnv) billing() *service.BillingCacheService {
	r.t.Helper()
	svc := service.NewBillingCacheService(repository.NewBillingCache(r.rdb), r.users, nil, nil, nil, nil, &config.Config{}, nil)
	r.t.Cleanup(svc.Stop)
	return svc
}

func (r *rateEnv) fund(native int64) {
	r.t.Helper()
	_, err := r.db.Exec(`UPDATE gatex_gateway_users SET balance = 100 WHERE id = $1`, native)
	require.NoError(r.t, err)
}

func TestRateEffectiveAndEnforcement(t *testing.T) {
	r := newRateEnv(t)
	alpha := r.createTeam(r.adm, r.adm.teamID, "alpha")
	beta := r.createTeam(r.adm, r.adm.teamID, "beta")
	ann := r.createMember(r.adm, alpha, "ann@example.com", "team_member")
	ann2 := r.createMember(r.adm, beta, "ann@example.com", "team_member")
	bob := r.createMember(r.adm, alpha, "bob@example.com", "team_member")
	for _, n := range []int64{ann.NativeUserID, ann2.NativeUserID, bob.NativeUserID} {
		r.fund(n)
	}
	key := r.key(ann.NativeUserID, "ann-key")
	key2 := r.key(ann.NativeUserID, "ann-key-2")

	def := r.createPolicy(gin.H{"name": "default", "request_rules": []rule{{3, 60}}, "is_default": true})
	vip := r.createPolicy(gin.H{"name": "vip", "request_rules": []rule{{100, 60}}, "token_rules": []rule{{1000, 3600}}})
	keyPol := r.createPolicy(gin.H{"name": "key", "request_rules": []rule{{2, 60}}})
	r.bind("member", ann.MemberID, vip.ID)
	r.bind("api_key", key, keyPol.ID)

	// Effective views.
	m, k := r.effective(fmt.Sprintf("member_id=%d", bob.MemberID))
	require.Nil(t, k)
	require.Equal(t, "default", m.Source)
	require.Equal(t, def.ID, m.Policy.ID)
	require.Zero(t, m.BindingID)
	m, k = r.effective(fmt.Sprintf("api_key_id=%d", key))
	require.Equal(t, "binding", k.Source)
	require.Equal(t, keyPol.ID, k.Policy.ID)
	require.Equal(t, "binding", m.Source, "the owner's member row applies too")
	require.Equal(t, vip.ID, m.Policy.ID)
	require.Equal(t, ann.MemberID, m.ID)
	_, k = r.effective(fmt.Sprintf("api_key_id=%d", key2))
	require.Equal(t, "none", k.Source, "keys never fall back to the default")
	res := r.do("GET", radm+"/rate-limits/effective?member_id=1&api_key_id=2", r.adm.jwt, nil)
	require.Equal(t, 400, res.Status)
	res = r.do("GET", radm+"/rate-limits/effective", r.adm.jwt, nil)
	require.Equal(t, 400, res.Status)
	res = r.do("GET", radm+"/rate-limits/effective?member_id=999999", r.adm.jwt, nil)
	require.Equal(t, 404, res.Status)

	ctx := context.Background()
	billing := r.billing()
	admit := func(native, keyID int64) error {
		return billing.CheckBillingEligibility(ctx, &service.User{ID: native}, &service.APIKey{ID: keyID, UserID: native}, nil, nil, "")
	}

	// bob: the default, 3 per minute (the 429 carries the window's Retry-After).
	for i := 0; i < 3; i++ {
		require.NoError(t, admit(bob.NativeUserID, 0))
	}
	err := admit(bob.NativeUserID, 0)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	retry, ok := service.GatexRateLimitRetryAfter(err)
	require.True(t, ok)
	require.True(t, retry >= 1 && retry <= 60, "retry %d", retry)

	// ann's key: 2 per minute even though her member row allows 100; her other
	// key still works, and both count against the member row.
	require.NoError(t, admit(ann.NativeUserID, key))
	require.NoError(t, admit(ann.NativeUserID, key))
	err = admit(ann.NativeUserID, key)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	var ae *infraerrors.ApplicationError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, "api_key", ae.Metadata["subject"])
	require.NoError(t, admit(ann.NativeUserID, key2))

	// The same person in another team is a separate member row: the default.
	for i := 0; i < 3; i++ {
		require.NoError(t, admit(ann2.NativeUserID, 0))
	}
	require.ErrorIs(t, admit(ann2.NativeUserID, 0), service.ErrGatexRateLimited)

	// Tokens are counted after the request: the one that crosses 1000 passed,
	// the next is refused. AddTokens is what the billing hook calls.
	r.module.RateLimits.AddTokens(ctx, ann.NativeUserID, key2, 999)
	require.NoError(t, admit(ann.NativeUserID, key2))
	r.module.RateLimits.AddTokens(ctx, ann.NativeUserID, key2, 400)
	err = admit(ann.NativeUserID, key2)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	require.True(t, errors.As(err, &ae))
	require.Equal(t, "token", ae.Metadata["kind"])
	require.Equal(t, "member", ae.Metadata["subject"])

	m, _ = r.effective(fmt.Sprintf("member_id=%d", ann.MemberID))
	require.Equal(t, int64(1399), m.TokenUsage[0].Used)
	require.Equal(t, int64(4), m.RequestUsage[0].Used, "two through key, two through key2; refusals are not counted")

	// A later turn of an OpenAI WebSocket session goes through the same limiter.
	require.ErrorIs(t, service.GatexCheckRateLimitTurn(ctx, &service.APIKey{ID: key2, UserID: ann.NativeUserID}), service.ErrGatexRateLimited)

	// Changing the binding applies at once on this instance.
	r.bind("member", bob.MemberID, vip.ID)
	require.NoError(t, admit(bob.NativeUserID, 0))

	// Unbinding: a member falls back to the default, a key to nothing.
	_, k = r.effective(fmt.Sprintf("api_key_id=%d", key))
	res = r.do("DELETE", fmt.Sprintf("%s/rate-bindings/%d", radm, k.BindingID), r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	_, k = r.effective(fmt.Sprintf("api_key_id=%d", key))
	require.Equal(t, "none", k.Source)
	m, _ = r.effective(fmt.Sprintf("member_id=%d", bob.MemberID))
	res = r.do("DELETE", fmt.Sprintf("%s/rate-bindings/%d", radm, m.BindingID), r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	require.ErrorIs(t, admit(bob.NativeUserID, 0), service.ErrGatexRateLimited, "back on the default, already spent")

	// Redis down: everything is let through.
	r.mr.Close()
	for i := 0; i < 2; i++ {
		require.NoError(t, r.module.RateLimits.Admit(ctx, bob.NativeUserID, 0))
		require.NoError(t, service.GatexCheckRateLimitTurn(ctx, &service.APIKey{ID: key2, UserID: ann.NativeUserID}))
	}
}

// The default applies only to upstream users behind a live GateX member row;
// a removed member's binding is inert; the team limits list shows the policy
// that applies to each row.
func TestRateDefaultScopeAndInertBindings(t *testing.T) {
	r := newRateEnv(t)
	team := r.createTeam(r.adm, r.adm.teamID, "alpha")
	m := r.createMember(r.adm, team, "m@example.com", "team_member")
	gone := r.createMember(r.adm, team, "gone@example.com", "team_member")
	var outsider int64
	require.NoError(t, r.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('outsider@synthetic.test', 'x', 'user') RETURNING id`).Scan(&outsider))
	for _, n := range []int64{m.NativeUserID, gone.NativeUserID, outsider} {
		r.fund(n)
	}
	def := r.createPolicy(gin.H{"name": "default", "request_rules": []rule{{1, 60}}, "is_default": true})
	tight := r.createPolicy(gin.H{"name": "tight", "request_rules": []rule{{1, 60}}})
	r.bind("member", gone.MemberID, tight.ID)

	ctx := context.Background()
	billing := r.billing()
	admit := func(native int64) error {
		return billing.CheckBillingEligibility(ctx, &service.User{ID: native}, nil, nil, nil, "")
	}
	for i := 0; i < 3; i++ {
		require.NoError(t, admit(outsider), "no GateX member row: the default does not apply")
	}
	require.NoError(t, admit(m.NativeUserID))
	require.ErrorIs(t, admit(m.NativeUserID), service.ErrGatexRateLimited, "a member row gets the default")

	// The team limits list names the policy of each row (read-only there).
	res := r.do("GET", fmt.Sprintf("%s/team/teams/%d/limits?page_size=50", base, team), r.adm.jwt, nil)
	require.Equal(t, 200, res.Status, res.raw)
	var page struct {
		Items []struct {
			ID         int64 `json:"id"`
			RatePolicy *struct {
				ID     int64  `json:"id"`
				Name   string `json:"name"`
				Source string `json:"source"`
			} `json:"rate_policy"`
		} `json:"items"`
	}
	res.into(t, &page)
	seen := map[int64]string{}
	for _, it := range page.Items {
		require.NotNil(t, it.RatePolicy, "member %d", it.ID)
		seen[it.ID] = it.RatePolicy.Name + "/" + it.RatePolicy.Source
	}
	require.Equal(t, "default/default", seen[m.MemberID])
	require.Equal(t, "tight/binding", seen[gone.MemberID])
	_ = def

	// A removed member: its binding is inert and the default does not apply.
	rm := r.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, gone.MemberID), r.adm.jwt, nil)
	require.True(t, rm.Status == 200 || rm.Status == 202, rm.raw)
	require.NoError(t, r.module.RateLimits.Reload(ctx))
	for i := 0; i < 3; i++ {
		require.NoError(t, r.module.RateLimits.Admit(ctx, gone.NativeUserID, 0), "removed member row: no limits")
	}
}

// A change made on one instance reaches another through the shared change
// counter (and, failing that, the periodic reload).
func TestRatePolicyChangeReachesOtherInstances(t *testing.T) {
	r := newRateEnv(t)
	team := r.createTeam(r.adm, r.adm.teamID, "alpha")
	m := r.createMember(r.adm, team, "m@example.com", "team_member")
	other, err := gatex.New(context.Background(), r.deps, gatex.Options{DrainInterval: time.Hour,
		RateLimits: gatex.RateLimitOptions{PollInterval: 20 * time.Millisecond, Now: rateClock}})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		other.Stop(ctx)
	})
	ctx := context.Background()
	require.NoError(t, other.RateLimits.Admit(ctx, m.NativeUserID, 0))

	p := r.createPolicy(gin.H{"name": "one", "request_rules": []rule{{1, 60}}})
	r.bind("member", m.MemberID, p.ID)
	require.Eventually(t, func() bool {
		v, err := other.RateLimits.Effective(ctx, "member", m.MemberID)
		return err == nil && v.Member.Policy != nil && v.Member.Policy.ID == p.ID
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, other.RateLimits.Admit(ctx, m.NativeUserID, 0))
	require.ErrorIs(t, other.RateLimits.Admit(ctx, m.NativeUserID, 0), service.ErrGatexRateLimited, "the counters are shared")
}

// Simple mode: the policies can be managed but the gateway does not enforce them.
func TestRateLimitsNotEnforcedInSimpleMode(t *testing.T) {
	r := newRateEnv(t)
	team := r.createTeam(r.adm, r.adm.teamID, "alpha")
	m := r.createMember(r.adm, team, "m@example.com", "team_member")
	p := r.createPolicy(gin.H{"name": "one", "request_rules": []rule{{1, 60}}})
	r.bind("member", m.MemberID, p.ID)
	ctx := context.Background()
	require.NoError(t, service.GatexCheckRateLimitTurn(ctx, &service.APIKey{UserID: m.NativeUserID}))
	require.Error(t, service.GatexCheckRateLimitTurn(ctx, &service.APIKey{UserID: m.NativeUserID}), "standard mode enforces")

	// The standard-mode module goes away (uninstalling its limiter); a
	// simple-mode one over the same data installs none.
	r.module.Stop(ctx)
	d := r.deps
	cfg := *d.Config
	cfg.RunMode = config.RunModeSimple
	d.Config = &cfg
	simple, err := gatex.New(ctx, d, gatex.Options{DrainInterval: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() {
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		simple.Stop(sctx)
	})
	for i := 0; i < 3; i++ {
		require.NoError(t, service.GatexCheckRateLimitTurn(ctx, &service.APIKey{UserID: m.NativeUserID}))
	}
	// Still manageable: the effective view shows the binding.
	v, err := simple.RateLimits.Effective(ctx, "member", m.MemberID)
	require.NoError(t, err)
	require.Equal(t, p.ID, v.Member.Policy.ID)
}
