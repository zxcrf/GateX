package catalog

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The pure half of publication (slice S2): what the upstream public gateway
// should look like for a set of published models, and whether each source
// account can serve its part. No I/O here; publish.go applies it.
//
// Every source account is a model provider (a gatex_providers row,
// ownership.go): its credentials and extras belong to the provider record and
// the catalog never writes them. A source works when the mapping already sends
// the code to the source's upstream model.

// NoModelsSentinel is the group allowlist entry used while nothing is
// published. Upstream refuses an enabled allowlist with no entries and treats a
// disabled one as "everything", so the closed state needs an entry that no
// catalog code can equal (':' is not allowed in codes, validCode).
const NoModelsSentinel = "gatex:none"

// ErrNotInProviderMapping: the provider account's model_mapping does not send
// the code to the source's upstream model. The catalog writes no mapping; add
// the model to the provider first.
var ErrNotInProviderMapping = errors.New("gatex catalog: the provider account's model mapping does not serve this code as the source names it")

// TargetModel is one model as it should be served.
type TargetModel struct {
	ModelID     int64
	Code        string
	Platform    string
	Access      string
	BillingMode string
	Prices      Prices
	// Sources are the enabled sources, by account.
	Sources []TargetSource
	// Aliases are the model's other public names (映射), served with it: a
	// route that rewrites them to Code, Code's price and Code's access.
	Aliases []string
	// Pending: this is a queued publication (the pending version), not yet
	// applied. Fallback is the published version it replaces (nil: the model
	// was never served); a failed pending version falls back to it.
	Pending  bool
	Fallback *TargetModel
}

// Names are every public name of the model: its code, then its aliases.
func (m TargetModel) Names() []string {
	return append([]string{m.Code}, m.Aliases...)
}

// TargetSource is one enabled source of a target model.
type TargetSource struct {
	AccountID int64
	Upstream  string
}

// Target is the whole desired state: every model that is (or is about to be)
// served upstream, sorted by code, whatever its access (routes, prices and the
// account binding exist for granted models too). Who may call a granted model
// is decided per request by the member grants hook
// (server/middleware/gatex_model_grants.go), which replaces the group
// allowlist with the caller's own.
type Target struct {
	Models []TargetModel
}

// Allowlist is the group allowlist of the target: the names (codes and their
// aliases) open to everybody only. It is the fail-closed backstop: where the
// hook is absent or bypassed (an upstream listing that reads the group
// directly), a granted name is not on it. Upstream compares and stores the
// allowlist without regard to case (normalizeGroupModelAllowlist keeps the
// first of two case variants), so an alias that differs from its code by case
// only is left out: the code admits it. Empty -> the sentinel.
func (t Target) Allowlist() []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if k := strings.ToLower(name); !seen[k] {
			seen[k] = true
			out = append(out, name)
		}
	}
	for _, m := range t.Models {
		if m.Access == AccessAll {
			add(m.Code)
		}
	}
	for _, m := range t.Models {
		if m.Access == AccessAll {
			for _, a := range m.Aliases {
				add(a)
			}
		}
	}
	if len(out) == 0 {
		return []string{NoModelsSentinel}
	}
	sort.Strings(out)
	return out
}

// RouteWant is the composite route one public name needs: an exact route to
// the model's platform that sends Upstream (the model's code) on.
type RouteWant struct {
	Platform string
	Upstream string
}

// RouteWants is, per public name (code or alias, compared with case as the
// composite resolver does), the route it needs.
func (t Target) RouteWants() map[string]RouteWant {
	out := map[string]RouteWant{}
	for _, m := range t.Models {
		for _, name := range m.Names() {
			out[name] = RouteWant{Platform: m.Platform, Upstream: m.Code}
		}
	}
	return out
}

// AliasesOf is alias -> code for every alias served.
func (t Target) AliasesOf() map[string]string {
	out := map[string]string{}
	for _, m := range t.Models {
		for _, a := range m.Aliases {
			if a != m.Code {
				out[a] = m.Code
			}
		}
	}
	return out
}

// nameKey is the key public names (codes and aliases) are compared by:
// upstream's channel pricing key (service.GatexPricingNameKey; gatex_name_key()
// in SQL), trimmed, lower case, and for claude-* names '.' read as '-'. Two
// names with one key are one price entry upstream, and a channel listing both
// is refused (MODEL_PATTERN_CONFLICT), which would stop every reconciliation.
func nameKey(name string) string { return service.GatexPricingNameKey(name) }

// PricingWants is, per priced name, the channel pricing it needs: the code's,
// and the same for every alias, so a call billed by the requested name (the
// public channel's billing source) pays the model's price. Channel pricing is
// looked up by nameKey and upstream refuses two entries with one key, so an
// alias that shares its key with a priced name (another spelling of its own
// code: the only such alias the catalog accepts) is priced by that name.
func (t Target) PricingWants() map[string]PricingSummary {
	out := map[string]PricingSummary{}
	seen := map[string]bool{}
	for _, m := range t.Models {
		seen[nameKey(m.Code)] = true
		out[m.Code] = PricingSummary{Platform: m.Platform, BillingMode: m.BillingMode, Prices: m.Prices}
	}
	for _, m := range t.Models {
		for _, a := range m.Aliases {
			if k := nameKey(a); !seen[k] {
				seen[k] = true
				out[a] = PricingSummary{Platform: m.Platform, BillingMode: m.BillingMode, Prices: m.Prices}
			}
		}
	}
	return out
}

// Codes is every target code, sorted.
func (t Target) Codes() []string {
	out := make([]string, 0, len(t.Models))
	for _, m := range t.Models {
		out = append(out, m.Code)
	}
	sort.Strings(out)
	return out
}

// AccountWants is, per source account, the code -> upstream model entries the
// target needs its mapping to hold.
func (t Target) AccountWants() map[int64]map[string]string {
	out := map[int64]map[string]string{}
	for _, m := range t.Models {
		for _, s := range m.Sources {
			if out[s.AccountID] == nil {
				out[s.AccountID] = map[string]string{}
			}
			out[s.AccountID][m.Code] = s.Upstream
		}
	}
	return out
}

// Retarget is how an alias that moves to another model is priced while its
// route still sends the old code on (correctness/security review 中3). The
// public channel bills by the requested name, so the alias's one price entry
// bills calls served by the old model until its route is rewritten, and by
// the new model after.
type Retarget struct {
	// Hold: the price entry while both models may serve the alias, the higher
	// of the two (each price the larger), written before the route; the new
	// price follows the route.
	Hold map[string]PricingSummary
	// Unroute: aliases whose two models bill in different modes (no entry is
	// above both): the route is removed first, so the alias is refused until
	// its new price and route are written.
	Unroute map[string]bool
}

// RetargetsFrom compares the target with the applied summary: every alias
// priced on its own (PricingWants) whose applied route sent another code on.
func (t Target) RetargetsFrom(prev Summary) Retarget {
	out := Retarget{Hold: map[string]PricingSummary{}, Unroute: map[string]bool{}}
	want := t.PricingWants()
	for alias, code := range t.AliasesOf() {
		if _, routed := prev.Routes[alias]; !routed || prev.routeUpstream(alias) == code {
			continue
		}
		next, priced := want[alias]
		old, had := prev.Pricing[alias]
		if !priced || !had {
			continue
		}
		if hold, ok := higherPrice(old, next); ok {
			out.Hold[alias] = hold
		} else {
			out.Unroute[alias] = true
		}
	}
	return out
}

// higherPrice is an entry no lower than either: same platform and billing
// mode, each price the larger. ok=false when the modes or platforms differ.
// When the two time pricings differ, each side is taken at its peak (prices x
// its highest multiplier) and the hold has no periods: no lower than either at
// any hour, for the moments the hold lasts.
func higherPrice(a, b PricingSummary) (PricingSummary, bool) {
	if a.Platform != b.Platform || a.BillingMode != b.BillingMode {
		return PricingSummary{}, false
	}
	tp := a.Prices.TimePricing.Clone()
	if !a.Prices.TimePricing.Equal(b.Prices.TimePricing) {
		a.Prices, b.Prices, tp = a.Prices.atPeak(), b.Prices.atPeak(), nil
	}
	hi := func(x, y *float64) *float64 {
		switch {
		case x == nil:
			return y
		case y == nil || *x >= *y:
			return x
		}
		return y
	}
	return PricingSummary{Platform: a.Platform, BillingMode: a.BillingMode, Prices: Prices{
		InputPrice: hi(a.Prices.InputPrice, b.Prices.InputPrice), OutputPrice: hi(a.Prices.OutputPrice, b.Prices.OutputPrice),
		CacheWritePrice: hi(a.Prices.CacheWritePrice, b.Prices.CacheWritePrice),
		CacheReadPrice:  hi(a.Prices.CacheReadPrice, b.Prices.CacheReadPrice),
		PerRequestPrice: hi(a.Prices.PerRequestPrice, b.Prices.PerRequestPrice),
		TimePricing:     tp,
	}}, true
}

// atPeak is the prices times their peak multiplier, without time pricing.
func (p Prices) atPeak() Prices {
	m := p.TimePricing.PeakMultiplier()
	scale := func(v *float64) *float64 {
		if v == nil {
			return nil
		}
		x := *v * m
		return &x
	}
	return Prices{InputPrice: scale(p.InputPrice), OutputPrice: scale(p.OutputPrice), CacheWritePrice: scale(p.CacheWritePrice),
		CacheReadPrice: scale(p.CacheReadPrice), PerRequestPrice: scale(p.PerRequestPrice)}
}

// Pricing is the channel model pricing of the target: one entry per priced
// name (PricingWants), on the model's platform (a composite group's channel
// prices per concrete platform, channel_service.go
// lookupPricingAcrossPlatforms), by name.
func (t Target) Pricing() []service.ChannelModelPricing { return pricingList(t.PricingWants()) }

// pricingList is the channel pricing for a name -> pricing map, by name.
func pricingList(want map[string]PricingSummary) []service.ChannelModelPricing {
	out := make([]service.ChannelModelPricing, 0, len(want))
	for _, name := range sortedKeys(want) {
		p := want[name]
		out = append(out, service.ChannelModelPricing{
			Platform:        p.Platform,
			Models:          []string{name},
			BillingMode:     service.BillingMode(p.BillingMode),
			InputPrice:      p.Prices.InputPrice,
			OutputPrice:     p.Prices.OutputPrice,
			CacheWritePrice: p.Prices.CacheWritePrice,
			CacheReadPrice:  p.Prices.CacheReadPrice,
			PerRequestPrice: p.Prices.PerRequestPrice,
			TimePricing:     p.Prices.TimePricing.channel(),
		})
	}
	return out
}

// Summary is what the last reconciliation applied upstream
// (gatex_public_gateway.applied_summary): the reference for drift. Routes and
// Pricing are keyed by public name (codes and aliases); Aliases says which
// names are aliases and of which code (their route sends the code on).
type Summary struct {
	GroupID int64 `json:"group_id"`
	// SubGroupID is the first subscription plan's group (SubscriptionGroupName),
	// as the version before plans reads it; PlanGroupIDs every plan's group, by
	// plan id. They are served like GroupID.
	SubGroupID   int64   `json:"sub_group_id,omitempty"`
	PlanGroupIDs []int64 `json:"plan_group_ids,omitempty"`

	ChannelID int64                     `json:"channel_id"`
	Allowlist []string                  `json:"allowlist"`
	Routes    map[string]string         `json:"routes"`            // name -> target platform
	Pricing   map[string]PricingSummary `json:"pricing"`           // name -> pricing
	Aliases   map[string]string         `json:"aliases,omitempty"` // alias -> code
	Accounts  map[string]AccountSummary `json:"accounts"`          // account id -> what the catalog relies on
}

// routeUpstream is the model a summary's route for name sends on.
func (s Summary) routeUpstream(name string) string {
	if code, ok := s.Aliases[name]; ok {
		return code
	}
	return name
}

// PricingSummary is one model's channel pricing as applied.
type PricingSummary struct {
	Platform    string `json:"platform"`
	BillingMode string `json:"billing_mode"`
	Prices      Prices `json:"prices"`
}

// AccountSummary is the catalog's part of one source account: it is in the
// public group, and nothing else of it is written.
type AccountSummary struct {
	// Uses: the provider mapping entries the catalog relies on (code ->
	// upstream model). The provider owns them; drift reports a change.
	Uses map[string]string `json:"uses,omitempty"`
}

func accountKey(id int64) string { return strconv.FormatInt(id, 10) }

// mappingOf reads credentials.model_mapping as strings (non-strings dropped).
func mappingOf(creds map[string]any) map[string]string {
	out := map[string]string{}
	raw, _ := creds["model_mapping"].(map[string]any)
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// accountPlan is what planAccount decided for one source account.
type accountPlan struct {
	sum AccountSummary
	// failed: wanted codes the account cannot serve, with the reason.
	failed map[string]error
}

// planAccount checks one account against what the target wants of it: it
// must be a provider account (managed), and its mapping must send each wanted
// code to the source's upstream model. Nothing is planned to be written but
// the group membership.
func planAccount(cur map[string]string, managed bool, want map[string]string) accountPlan {
	p := accountPlan{failed: map[string]error{}}
	for _, code := range sortedKeys(want) {
		switch v, ok := cur[code]; {
		case !managed:
			p.failed[code] = ErrAccountNotProvider
		case !ok || v != want[code]:
			p.failed[code] = ErrNotInProviderMapping
		default:
			if p.sum.Uses == nil {
				p.sum.Uses = map[string]string{}
			}
			p.sum.Uses[code] = want[code]
		}
	}
	return p
}

// StepError names the reconciliation step that failed.
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string { return e.Step + ": " + e.Err.Error() }

func (e *StepError) Unwrap() error { return e.Err }

func stepErr(step string, err error) error { return &StepError{Step: step, Err: err} }

// PublicMessage is what a reconciliation failure shows on the model and the
// gateway: the step, the account, and the cause only when it is a typed
// client-side upstream error or a catalog error. Anything else (a driver or
// network error, whose text may carry hosts or credentials) reads "upstream
// error"; the full error is in the server log.
func PublicMessage(err error) string {
	var parts []string
	for e := err; e != nil; {
		switch x := e.(type) {
		case *StepError:
			parts = append(parts, x.Step)
			e = x.Err
			continue
		case *SourceError:
			parts = append(parts, "account "+accountKey(x.AccountID))
			e = x.Err
			continue
		}
		// A variant conflict names both sides (catalog names only), so the
		// model's error says which other code or alias it is held against.
		var ac *AccessConflictError
		if errors.As(e, &ac) {
			parts = append(parts, ac.Error())
			break
		}
		var ae *infraerrors.ApplicationError
		if errors.As(e, &ae) && ae.Code >= 400 && ae.Code < 500 && ae.Message != "" {
			parts = append(parts, ae.Message)
			break
		}
		msg := "upstream error"
		for _, known := range publicErrors {
			if errors.Is(e, known) {
				msg = known.Error()
				break
			}
		}
		parts = append(parts, msg)
		break
	}
	return strings.Join(parts, ": ")
}

// publicErrors are the catalog's own reconciliation errors; their text is
// safe to show.
var publicErrors = []error{ErrNotInProviderMapping, ErrAccountNotProvider, ErrForeignPublicObject, ErrAccessConflict, context.DeadlineExceeded}

// Drift is one difference between the applied summary and upstream.
type Drift struct {
	Kind   string `json:"kind"`   // group, channel, route, pricing, account
	Ref    string `json:"ref"`    // code, account id or object id
	Detail string `json:"detail"` // what differs
}

func driftf(kind, ref, format string, args ...any) Drift {
	return Drift{Kind: kind, Ref: ref, Detail: fmt.Sprintf(format, args...)}
}
