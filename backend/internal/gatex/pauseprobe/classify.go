// Package pauseprobe ends an upstream account's pause early when the upstream
// is fine again: 30 s into a pause written for a transient upstream failure it
// runs the account's connection test (upstream's AccountTestService) with a
// model the account serves, and when that succeeds it ends exactly the pause it
// disproved. A failed probe changes nothing; the next one is 30 s later, and
// the pause still ends when it would have. Pauses that stand for an upstream
// quota window, an error or an administrator's decision are never probed.
//
// Which pauses are probed (the PR's table, and docs/gatex/followups.md):
//
//	overload_until (529)                                   probed
//	temp_unschedulable: a temp-unsched rule hit, a stream
//	  timeout, the OpenAI API-key health breaker, an
//	  upstream transport (proxy/network) failure, an
//	  OpenAI 403 temporary cooldown (OpenAI accounts)      probed
//	rate_limit_reset_at written by the 429 fallback (no
//	  reset time from the upstream; noted in Redis)          probed
//	extra.model_rate_limits: a model-scoped temp-unsched
//	  rule hit, a Bedrock throttling 429                     probed (that model)
//	everything else: status error / disabled, a manual
//	  pause (schedulable = false), an expired account, an
//	  account quota, an upstream rate-limit window (5h/7d,
//	  Codex, Gemini, Fable, Grok, Cline, Command Code...),
//	  a balance or plan exhaustion, a credential failure,
//	  model not found                                        never
//
// An account whose account-level pauses mix the two kinds is not probed: the
// probe could not lift the one that stays.
package pauseprobe

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Kind is a kind of pause the probe can end.
type Kind string

const (
	// KindOverload: overload_until, the 529 cooldown.
	KindOverload Kind = "overload"
	// KindTempUnsched: temp_unschedulable_until with a transient reason.
	KindTempUnsched Kind = "temp_unschedulable"
	// KindRateLimit: rate_limit_reset_at written by the 429 fallback.
	KindRateLimit Kind = "rate_limit_fallback"
	// KindModel: one model's extra.model_rate_limits entry with a transient reason.
	KindModel Kind = "model_rate_limit"
)

// The reasons upstream writes for the transient pauses (ratelimit_service.go,
// openai_apikey_health_breaker.go, gateway_upstream_transport_error.go,
// openai_upstream_transport_error.go, ratelimit_bedrock.go). A reason not
// recognised here is never probed, so a rename upstream fails safe.
const (
	reasonStreamTimeout    = "stream_timeout"
	reasonHealthBreaker    = "openai_apikey_health_breaker"
	reasonTransportPrefix  = "upstream transport error (proxy/network):"
	reasonBedrockThrottled = "bedrock_throttling"
)

// Pause is one pause the probe may end.
type Pause struct {
	Kind Kind
	// Scope is the model key of a model rate limit ("" otherwise).
	Scope string
	// Until is when the pause ends on its own; the clear compares it.
	Until time.Time
	// Reason is temp_unschedulable_reason, or the model limit's reason.
	Reason string
	// Class says which transient failure it is (rule, stream_timeout,
	// health_breaker, transport_error, bedrock_throttling, 529, 429_fallback).
	Class string
	// Start is when the pause began; zero when the row does not say (the
	// worker then uses when it first saw the pause).
	Start time.Time
}

// Plan is what an account's row says about probing it.
type Plan struct {
	// Skip says why the account is not probed at all ("" = it may be).
	Skip string
	// Account are the probeable account-level pauses; Models the probeable
	// model rate limits. Both empty and Skip "" = nothing to probe.
	Account []Pause
	Models  []Pause
	// Blocked are the models under a rate limit the probe never ends: a probe
	// must not use them.
	Blocked map[string]bool
}

// Empty reports whether there is nothing to probe.
func (p Plan) Empty() bool { return p.Skip == "" && len(p.Account) == 0 && len(p.Models) == 0 }

// Classify reads the pauses of account a at now. fallback429 says whether its
// running account-level rate limit was written by the 429 fallback.
func Classify(a *service.Account, fallback429 bool, now time.Time) Plan {
	p := Plan{Blocked: map[string]bool{}}
	if a == nil {
		p.Skip = "account_missing"
		return p
	}
	switch {
	case !a.IsActive():
		p.Skip = "status_" + a.Status
		return p
	case !a.Schedulable:
		p.Skip = "manual_pause"
		return p
	case a.IsShadow():
		// A Spark shadow's state follows its usage probe, not its requests.
		p.Skip = "shadow_account"
		return p
	case a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt):
		p.Skip = "expired"
		return p
	case a.SupportsAccountQuota() && a.IsQuotaExceeded():
		p.Skip = "account_quota"
		return p
	}
	running := func(t *time.Time) bool { return t != nil && now.Before(*t) }

	if running(a.RateLimitResetAt) {
		if !fallback429 {
			p.Skip = "rate_limit_window"
			return p
		}
		start := time.Time{}
		if a.RateLimitedAt != nil {
			start = *a.RateLimitedAt
		}
		p.Account = append(p.Account, Pause{Kind: KindRateLimit, Until: *a.RateLimitResetAt, Class: "429_fallback", Start: start})
	}
	if running(a.OverloadUntil) {
		p.Account = append(p.Account, Pause{Kind: KindOverload, Until: *a.OverloadUntil, Class: "529"})
	}
	if running(a.TempUnschedulableUntil) {
		class, start, ok := tempClass(a.Platform, a.TempUnschedulableReason)
		if !ok {
			p.Skip = "temp_unschedulable_" + class
			p.Account = nil
			return p
		}
		p.Account = append(p.Account, Pause{Kind: KindTempUnsched, Until: *a.TempUnschedulableUntil, Reason: a.TempUnschedulableReason, Class: class, Start: start})
	}

	limits, _ := a.Extra["model_rate_limits"].(map[string]any)
	scopes := make([]string, 0, len(limits))
	for scope := range limits {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		entry, _ := limits[scope].(map[string]any)
		resetRaw, _ := entry["rate_limit_reset_at"].(string)
		reset, err := time.Parse(time.RFC3339, resetRaw)
		if err != nil || !now.Before(reset) {
			continue
		}
		reason, _ := entry["reason"].(string)
		class, ok := modelClass(reason)
		if !ok {
			p.Blocked[scope] = true
			continue
		}
		start := time.Time{}
		if at, _ := entry["rate_limited_at"].(string); at != "" {
			if t, err := time.Parse(time.RFC3339, at); err == nil {
				start = t
			}
		}
		p.Models = append(p.Models, Pause{Kind: KindModel, Scope: scope, Until: reset, Reason: reason, Class: class, Start: start})
	}
	return p
}

// tempClass says whether an account-level temp_unschedulable_reason is a
// transient upstream failure, which one, and when it began when it says so.
func tempClass(platform, reason string) (class string, start time.Time, ok bool) {
	if st, isState := tempState(reason); isState {
		if st.TriggeredAtUnix > 0 {
			start = time.Unix(st.TriggeredAtUnix, 0)
		}
		switch {
		case st.MatchedKeyword == reasonStreamTimeout:
			return "stream_timeout", start, true
		case st.MatchedKeyword == reasonHealthBreaker:
			return "health_breaker", start, true
		case st.RuleIndex >= 0:
			return "rule", start, true
		}
		return "other", start, false
	}
	if strings.HasPrefix(reason, reasonTransportPrefix) {
		return "transport_error", time.Time{}, true
	}
	if platform == service.PlatformOpenAI && strings.HasPrefix(reason, service.GatexOpenAI403CooldownReasonPrefix) {
		return "openai_403_cooldown", time.Time{}, true
	}
	return "other", time.Time{}, false
}

// modelClass says whether a model rate limit's reason is a transient upstream
// failure: a model-scoped temp-unsched rule hit, or a Bedrock throttling 429
// (the 429 fallback's cooldown, per model).
func modelClass(reason string) (string, bool) {
	if reason == reasonBedrockThrottled {
		return "bedrock_throttling", true
	}
	if st, isState := tempState(reason); isState && st.Scope == service.TempUnschedScopeModel && st.RuleIndex >= 0 && st.MatchedKeyword != reasonStreamTimeout && st.MatchedKeyword != reasonHealthBreaker {
		return "rule", true
	}
	return "", false
}

// tempState parses the JSON state upstream writes as the reason of a rule hit,
// a stream timeout or the health breaker (TempUnschedState, rule_index always
// written). Other JSON reasons are not one: the account scheduling threshold
// and the other "source" payloads (account_scheduling_threshold_reason.go)
// carry no rule_index, which would read as rule 0.
func tempState(reason string) (service.TempUnschedState, bool) {
	var st service.TempUnschedState
	r := strings.TrimSpace(reason)
	if !strings.HasPrefix(r, "{") {
		return st, false
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r), &keys); err != nil {
		return st, false
	}
	if _, has := keys["rule_index"]; !has {
		return st, false
	}
	if _, has := keys["source"]; has {
		return st, false
	}
	if err := json.Unmarshal([]byte(r), &st); err != nil || st.UntilUnix == 0 {
		return st, false
	}
	return st, true
}
