//go:build integration

package catalog_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeUpstream is an in-memory upstream with the semantics publication relies
// on (an enabled allowlist needs an entry, a group-ids update replaces the
// list, extra updates merge, duplicate channel names are refused). It shares
// the account store with fakeAccounts, so the catalog's reads and the
// reconciliation's writes see the same accounts.
type fakeUpstream struct {
	acc *fakeAccounts

	mu       sync.Mutex
	nextID   int64
	groups   map[int64]*service.Group
	routes   map[int64]*service.CompositeModelRoute
	channels map[int64]*service.Channel

	// failOn: the named operation fails (with failErr) the given number of times.
	failOn  map[string]int
	failErr error
	// writes counts every write; inFlight / maxInFlight detect overlapping
	// reconciliations; delay widens the window.
	writes      atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64
	delay       time.Duration
	// hook runs at the start of every call (outside the locks), e.g. to edit
	// an account behind GateX's back or cancel a request in mid-run.
	hook func(op string)
	// broken: accounts whose reads fail.
	broken map[int64]error
	// credWrites counts account updates that carried more than group ids.
	credWrites atomic.Int64
}

// wsExtraKey is upstream's Responses WebSocket v2 flag on an OpenAI API key
// account: the provider record's, never written by the catalog.
const wsExtraKey = "openai_apikey_responses_websockets_v2_enabled"

func newFakeUpstream(acc *fakeAccounts) *fakeUpstream {
	return &fakeUpstream{acc: acc, nextID: 100, groups: map[int64]*service.Group{},
		routes: map[int64]*service.CompositeModelRoute{}, channels: map[int64]*service.Channel{}, failOn: map[string]int{}}
}

func (u *fakeUpstream) failNext(op string, n int, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.failOn[op] = n
	u.failErr = err
}

// enter marks one upstream call; it returns the injected failure, if any.
func (u *fakeUpstream) enter(op string, write bool) (func(), error) {
	if h := u.hook; h != nil {
		h(op)
	}
	n := u.inFlight.Add(1)
	for {
		m := u.maxInFlight.Load()
		if n <= m || u.maxInFlight.CompareAndSwap(m, n) {
			break
		}
	}
	if u.delay > 0 {
		time.Sleep(u.delay)
	}
	done := func() { u.inFlight.Add(-1) }
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.failOn[op] > 0 {
		u.failOn[op]--
		return done, u.failErr
	}
	if write {
		u.writes.Add(1)
	}
	return done, nil
}

func (u *fakeUpstream) id() int64 {
	u.nextID++
	return u.nextID
}

func copyAccount(a *service.Account) *service.Account {
	cp := *a
	cp.Credentials = deepCopy(a.Credentials)
	cp.Extra = deepCopy(a.Extra)
	cp.GroupIDs = append([]int64{}, a.GroupIDs...)
	return &cp
}

func deepCopy(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if inner, ok := v.(map[string]any); ok {
			v = deepCopy(inner)
		}
		out[k] = v
	}
	return out
}

func (u *fakeUpstream) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	done, err := u.enter("GetAccount", false)
	defer done()
	if err != nil {
		return nil, err
	}
	if err := u.broken[id]; err != nil {
		return nil, err
	}
	u.acc.mu.Lock()
	defer u.acc.mu.Unlock()
	a := u.acc.byID[id]
	if a == nil {
		return nil, service.ErrAccountNotFound
	}
	return copyAccount(a), nil
}

func (u *fakeUpstream) UpdateAccount(_ context.Context, id int64, in *service.UpdateAccountInput) (*service.Account, error) {
	done, err := u.enter("UpdateAccount", true)
	defer done()
	if err != nil {
		return nil, err
	}
	u.acc.mu.Lock()
	defer u.acc.mu.Unlock()
	a := u.acc.byID[id]
	if a == nil {
		return nil, service.ErrAccountNotFound
	}
	rest := *in
	rest.GroupIDs, rest.SkipMixedChannelCheck = nil, false
	if !reflect.DeepEqual(rest, service.UpdateAccountInput{}) {
		// The catalog writes group membership only (credentials belong to the
		// provider record); anything else here is a bug.
		u.credWrites.Add(1)
		return nil, errors.New("fake upstream: the catalog sent more than group membership")
	}
	if in.GroupIDs != nil {
		a.GroupIDs = append([]int64{}, (*in.GroupIDs)...)
	}
	return copyAccount(a), nil
}

func checkAllowlist(al service.GroupModelAllowlist) error {
	if al.Enabled && len(al.Models) == 0 {
		return infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ALLOWLIST", "model allowlist cannot be enabled with an empty model list")
	}
	return nil
}

func copyGroup(g *service.Group) *service.Group {
	cp := *g
	cp.ModelAllowlist.Models = append([]string{}, g.ModelAllowlist.Models...)
	cp.ModelPricing = append([]service.ChannelModelPricing{}, g.ModelPricing...)
	cp.DailyLimitUSD, cp.WeeklyLimitUSD, cp.MonthlyLimitUSD = fakeLimit(g.DailyLimitUSD), fakeLimit(g.WeeklyLimitUSD), fakeLimit(g.MonthlyLimitUSD)
	return &cp
}

// fakeLimit is upstream's normalizeLimit: nil or negative = no limit (a copy).
func fakeLimit(x *float64) *float64 {
	if x == nil || *x < 0 {
		return nil
	}
	v := *x
	return &v
}

func (u *fakeUpstream) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	done, err := u.enter("GetGroup", false)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	g := u.groups[id]
	if g == nil {
		return nil, service.ErrGroupNotFound
	}
	return copyGroup(g), nil
}

func (u *fakeUpstream) FindGroupByName(_ context.Context, name string) (*service.Group, error) {
	done, err := u.enter("FindGroupByName", false)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, g := range u.groups {
		if g.Name == name {
			return copyGroup(g), nil
		}
	}
	return nil, nil
}

func (u *fakeUpstream) CreateGroup(_ context.Context, in *service.CreateGroupInput) (*service.Group, error) {
	done, err := u.enter("CreateGroup", true)
	defer done()
	if err != nil {
		return nil, err
	}
	if err := checkAllowlist(in.ModelAllowlist); err != nil {
		return nil, err
	}
	if in.RateMultiplier <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "INVALID_RATE_MULTIPLIER", "rate multiplier must be positive")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, g := range u.groups {
		if g.Name == in.Name {
			return nil, service.ErrGroupExists
		}
	}
	g := &service.Group{ID: u.id(), Name: in.Name, Description: in.Description, Platform: in.Platform, RateMultiplier: in.RateMultiplier, IsExclusive: in.IsExclusive,
		Status: service.StatusActive, AllowMessagesDispatch: in.AllowMessagesDispatch, ModelAllowlist: in.ModelAllowlist, SubscriptionType: in.SubscriptionType,
		DailyLimitUSD: fakeLimit(in.DailyLimitUSD), WeeklyLimitUSD: fakeLimit(in.WeeklyLimitUSD), MonthlyLimitUSD: fakeLimit(in.MonthlyLimitUSD)}
	u.groups[g.ID] = g
	return copyGroup(g), nil
}

func (u *fakeUpstream) UpdateGroup(_ context.Context, id int64, in *service.UpdateGroupInput) (*service.Group, error) {
	done, err := u.enter("UpdateGroup", true)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	g := u.groups[id]
	if g == nil {
		return nil, service.ErrGroupNotFound
	}
	if in.ModelPricing != nil {
		g.ModelPricing = append([]service.ChannelModelPricing{}, (*in.ModelPricing)...)
	}
	if in.ModelAllowlist != nil {
		if err := checkAllowlist(*in.ModelAllowlist); err != nil {
			return nil, err
		}
		g.ModelAllowlist = service.GroupModelAllowlist{Enabled: in.ModelAllowlist.Enabled, Models: append([]string{}, in.ModelAllowlist.Models...)}
	}
	if in.AllowMessagesDispatch != nil {
		g.AllowMessagesDispatch = *in.AllowMessagesDispatch
	}
	if in.RateMultiplier != nil {
		g.RateMultiplier = *in.RateMultiplier
	}
	if in.Status != "" {
		g.Status = in.Status
	}
	if in.SubscriptionType != "" {
		g.SubscriptionType = in.SubscriptionType
	}
	if in.DailyLimitUSD != nil {
		g.DailyLimitUSD = fakeLimit(in.DailyLimitUSD)
	}
	if in.WeeklyLimitUSD != nil {
		g.WeeklyLimitUSD = fakeLimit(in.WeeklyLimitUSD)
	}
	if in.MonthlyLimitUSD != nil {
		g.MonthlyLimitUSD = fakeLimit(in.MonthlyLimitUSD)
	}
	return copyGroup(g), nil

}

func (u *fakeUpstream) ListCompositeRoutes(_ context.Context, groupID int64) ([]service.CompositeModelRoute, error) {
	done, err := u.enter("ListCompositeRoutes", false)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []service.CompositeModelRoute
	for _, r := range u.routes {
		if r.GroupID == groupID {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func normRoute(in service.CompositeRouteInput) service.CompositeRouteInput {
	if in.UpstreamModel == "" && in.MatchType == service.CompositeRouteMatchExact {
		in.UpstreamModel = in.PublicModel
	}
	if in.Endpoint == "" {
		in.Endpoint = service.CompositeRouteEndpointAny
	}
	return in
}

func (u *fakeUpstream) CreateCompositeRoute(_ context.Context, groupID int64, in service.CompositeRouteInput) (*service.CompositeModelRoute, error) {
	done, err := u.enter("CreateCompositeRoute", true)
	defer done()
	if err != nil {
		return nil, err
	}
	in = normRoute(in)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.groups[groupID] == nil {
		return nil, errors.New("group not found")
	}
	r := &service.CompositeModelRoute{ID: u.id(), GroupID: groupID, PublicModel: in.PublicModel, MatchType: in.MatchType,
		TargetPlatform: in.TargetPlatform, UpstreamModel: in.UpstreamModel, Endpoint: in.Endpoint, Priority: in.Priority,
		Enabled: in.Enabled, Notes: in.Notes}
	u.routes[r.ID] = r
	cp := *r
	return &cp, nil
}

func (u *fakeUpstream) UpdateCompositeRoute(_ context.Context, groupID, routeID int64, in service.CompositeRouteInput) (*service.CompositeModelRoute, error) {
	done, err := u.enter("UpdateCompositeRoute", true)
	defer done()
	if err != nil {
		return nil, err
	}
	in = normRoute(in)
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.routes[routeID]
	if r == nil || r.GroupID != groupID {
		return nil, errors.New("route not found")
	}
	r.PublicModel, r.MatchType, r.TargetPlatform, r.UpstreamModel, r.Endpoint, r.Priority, r.Enabled, r.Notes =
		in.PublicModel, in.MatchType, in.TargetPlatform, in.UpstreamModel, in.Endpoint, in.Priority, in.Enabled, in.Notes
	cp := *r
	return &cp, nil
}

func (u *fakeUpstream) DeleteCompositeRoute(_ context.Context, groupID, routeID int64) error {
	done, err := u.enter("DeleteCompositeRoute", true)
	defer done()
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.routes[routeID]
	if r == nil || r.GroupID != groupID {
		return errors.New("route not found")
	}
	delete(u.routes, routeID)
	return nil
}

func copyChannel(c *service.Channel) *service.Channel {
	cp := *c
	cp.GroupIDs = append([]int64{}, c.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing{}, c.ModelPricing...)
	return &cp
}

func (u *fakeUpstream) GetChannel(_ context.Context, id int64) (*service.Channel, error) {
	done, err := u.enter("GetChannel", false)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c := u.channels[id]
	if c == nil {
		return nil, service.ErrChannelNotFound
	}
	return copyChannel(c), nil
}

func (u *fakeUpstream) FindChannelByName(_ context.Context, name string) (*service.Channel, error) {
	done, err := u.enter("FindChannelByName", false)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, c := range u.channels {
		if c.Name == name {
			return copyChannel(c), nil
		}
	}
	return nil, nil
}

func (u *fakeUpstream) CreateChannel(_ context.Context, in *service.CreateChannelInput) (*service.Channel, error) {
	done, err := u.enter("CreateChannel", true)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, c := range u.channels {
		if c.Name == in.Name {
			return nil, service.ErrChannelExists
		}
	}
	c := &service.Channel{ID: u.id(), Name: in.Name, Description: in.Description, Status: service.StatusActive, GroupIDs: append([]int64{}, in.GroupIDs...),
		ModelPricing: in.ModelPricing, ModelMapping: in.ModelMapping, BillingModelSource: in.BillingModelSource, RestrictModels: in.RestrictModels}
	u.channels[c.ID] = c
	return copyChannel(c), nil
}

func (u *fakeUpstream) UpdateChannel(_ context.Context, id int64, in *service.UpdateChannelInput) (*service.Channel, error) {
	done, err := u.enter("UpdateChannel", true)
	defer done()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	c := u.channels[id]
	if c == nil {
		return nil, service.ErrChannelNotFound
	}
	if in.Status != "" {
		c.Status = in.Status
	}
	if in.GroupIDs != nil {
		c.GroupIDs = append([]int64{}, (*in.GroupIDs)...)
	}
	if in.ModelPricing != nil {
		c.ModelPricing = append([]service.ChannelModelPricing{}, (*in.ModelPricing)...)
	}
	if in.ModelMapping != nil {
		c.ModelMapping = in.ModelMapping
	}
	if in.BillingModelSource != "" {
		c.BillingModelSource = in.BillingModelSource
	}
	if in.RestrictModels != nil {
		c.RestrictModels = *in.RestrictModels
	}
	return copyChannel(c), nil
}

/* ---------------- views for assertions ---------------- */

func (u *fakeUpstream) group(id int64) service.Group {
	u.mu.Lock()
	defer u.mu.Unlock()
	return *copyGroup(u.groups[id])
}

func (u *fakeUpstream) routeMap(groupID int64) map[string]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]string{}
	for _, r := range u.routes {
		if r.GroupID == groupID {
			out[r.PublicModel] = r.TargetPlatform
		}
	}
	return out
}

func (u *fakeUpstream) channel(id int64) service.Channel {
	u.mu.Lock()
	defer u.mu.Unlock()
	return *copyChannel(u.channels[id])
}

func (u *fakeUpstream) pricedCodes(id int64) []string {
	var out []string
	for _, p := range u.channel(id).ModelPricing {
		out = append(out, fmt.Sprintf("%s/%s", p.Platform, p.Models[0]))
	}
	sort.Strings(out)
	return out
}

func (u *fakeUpstream) account(id int64) service.Account {
	u.acc.mu.Lock()
	defer u.acc.mu.Unlock()
	return *copyAccount(u.acc.byID[id])
}

func (u *fakeUpstream) mapping(id int64) map[string]any {
	m, _ := u.account(id).Credentials["model_mapping"].(map[string]any)
	return m
}

// editAccount changes an account behind GateX's back (an admin edit).
func (u *fakeUpstream) editAccount(id int64, fn func(a *service.Account)) {
	u.acc.mu.Lock()
	defer u.acc.mu.Unlock()
	fn(u.acc.byID[id])
}

func (u *fakeUpstream) editGroup(id int64, fn func(g *service.Group)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fn(u.groups[id])
}

func (u *fakeUpstream) editChannel(id int64, fn func(c *service.Channel)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fn(u.channels[id])
}

// deleteGroup removes a group (upstream soft-deletes: it reads as not found).
func (u *fakeUpstream) deleteGroup(id int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.groups, id)
	for rid, r := range u.routes {
		if r.GroupID == id {
			delete(u.routes, rid)
		}
	}
}

func (u *fakeUpstream) deleteChannel(id int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.channels, id)
}

func (u *fakeUpstream) routeCount(groupID int64) int {
	return len(u.routeMap(groupID))
}

func (u *fakeUpstream) addRoute(groupID int64, code, platform string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	r := &service.CompositeModelRoute{ID: u.id(), GroupID: groupID, PublicModel: code, MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: platform, UpstreamModel: code, Endpoint: service.CompositeRouteEndpointAny, Enabled: true}
	u.routes[r.ID] = r
}

func (u *fakeUpstream) dropRoute(groupID int64, code string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for id, r := range u.routes {
		if r.GroupID == groupID && r.PublicModel == code {
			delete(u.routes, id)
		}
	}
}
