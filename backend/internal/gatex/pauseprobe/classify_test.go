//go:build unit

package pauseprobe

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func at(d time.Duration) *time.Time { t := t0.Add(d); return &t }

func baseAccount() *service.Account {
	return &service.Account{ID: 7, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Extra: map[string]any{}, Credentials: map[string]any{}}
}

func stateReason(t *testing.T, st service.TempUnschedState) string {
	t.Helper()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// modelLimit is an extra.model_rate_limits entry as the repository writes it,
// limited a minute before t0.
func modelLimit(reset time.Time, reason string) map[string]any {
	return modelLimitSince(t0.Add(-time.Minute), reset, reason)
}

func modelLimitSince(since, reset time.Time, reason string) map[string]any {
	m := map[string]any{"rate_limited_at": since.UTC().Format(time.RFC3339), "rate_limit_reset_at": reset.UTC().Format(time.RFC3339)}
	if reason != "" {
		m["reason"] = reason
	}
	return m
}

func TestClassifyProbeable(t *testing.T) {
	rule := service.TempUnschedState{UntilUnix: t0.Add(10 * time.Minute).Unix(), TriggeredAtUnix: t0.Add(-time.Minute).Unix(),
		StatusCode: 503, MatchedKeyword: "overloaded", RuleIndex: 0, Scope: service.TempUnschedScopeAccount}
	stream := service.TempUnschedState{UntilUnix: t0.Add(5 * time.Minute).Unix(), TriggeredAtUnix: t0.Add(-40 * time.Second).Unix(),
		MatchedKeyword: "stream_timeout", RuleIndex: -1}
	breaker := service.TempUnschedState{UntilUnix: t0.Add(5 * time.Minute).Unix(), TriggeredAtUnix: t0.Unix(),
		MatchedKeyword: "openai_apikey_health_breaker", RuleIndex: -1}

	cases := []struct {
		name      string
		edit      func(a *service.Account)
		fallback  bool
		wantKinds []Kind
		wantClass []string
		wantStart []bool // whether the row says when the pause began
	}{
		{"529 overload", func(a *service.Account) { a.OverloadUntil = at(10 * time.Minute) }, false,
			[]Kind{KindOverload}, []string{"529"}, []bool{false}},
		{"temp-unsched rule", func(a *service.Account) {
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(10*time.Minute), stateReason(t, rule)
		}, false, []Kind{KindTempUnsched}, []string{"rule"}, []bool{true}},
		{"stream timeout", func(a *service.Account) {
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(5*time.Minute), stateReason(t, stream)
		}, false, []Kind{KindTempUnsched}, []string{"stream_timeout"}, []bool{true}},
		{"health breaker", func(a *service.Account) {
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(5*time.Minute), stateReason(t, breaker)
		}, false, []Kind{KindTempUnsched}, []string{"health_breaker"}, []bool{true}},
		{"transport error", func(a *service.Account) {
			a.TempUnschedulableUntil = at(time.Minute)
			a.TempUnschedulableReason = "upstream transport error (proxy/network): dial tcp: i/o timeout"
		}, false, []Kind{KindTempUnsched}, []string{"transport_error"}, []bool{false}},
		{"openai 403 cooldown on openai account", func(a *service.Account) {
			a.Platform = service.PlatformOpenAI
			a.TempUnschedulableUntil = at(5 * time.Minute)
			a.TempUnschedulableReason = service.GatexOpenAI403CooldownReasonPrefix + "1/3): Access forbidden (403): Invalid authentication credentials"
		}, false, []Kind{KindTempUnsched}, []string{"openai_403_cooldown"}, []bool{false}},
		{"429 without reset time", func(a *service.Account) {
			a.RateLimitedAt, a.RateLimitResetAt = at(-10*time.Second), at(5*time.Minute)
		}, true, []Kind{KindRateLimit}, []string{"429_fallback"}, []bool{true}},
		{"overload and fallback 429 together", func(a *service.Account) {
			a.OverloadUntil = at(10 * time.Minute)
			a.RateLimitedAt, a.RateLimitResetAt = at(-10*time.Second), at(5*time.Minute)
		}, true, []Kind{KindRateLimit, KindOverload}, []string{"429_fallback", "529"}, []bool{true, false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := baseAccount()
			tc.edit(a)
			p := Classify(a, tc.fallback, t0)
			if p.Skip != "" {
				t.Fatalf("skip %q, want a probe", p.Skip)
			}
			if len(p.Account) != len(tc.wantKinds) {
				t.Fatalf("account pauses %+v, want kinds %v", p.Account, tc.wantKinds)
			}
			for i, ps := range p.Account {
				if ps.Kind != tc.wantKinds[i] || ps.Class != tc.wantClass[i] || ps.Start.IsZero() == tc.wantStart[i] {
					t.Fatalf("pause %d = %+v, want kind %s class %s start known %v", i, ps, tc.wantKinds[i], tc.wantClass[i], tc.wantStart[i])
				}
			}
		})
	}
}

func TestClassifyNeverProbed(t *testing.T) {
	threshold := `{"source":"account_scheduling_threshold","until_unix":1890000000,"error_message":"5h 80% used"}`
	cases := []struct {
		name     string
		edit     func(a *service.Account)
		fallback bool
		skip     string
	}{
		{"error status", func(a *service.Account) { a.Status = service.StatusError; a.OverloadUntil = at(time.Minute) }, false, "status_error"},
		{"disabled", func(a *service.Account) { a.Status = service.StatusDisabled; a.OverloadUntil = at(time.Minute) }, false, "status_disabled"},
		{"manual pause", func(a *service.Account) { a.Schedulable = false; a.OverloadUntil = at(time.Minute) }, false, "manual_pause"},
		{"expired", func(a *service.Account) {
			a.AutoPauseOnExpired, a.ExpiresAt, a.OverloadUntil = true, at(-time.Hour), at(time.Minute)
		}, false, "expired"},
		{"upstream rate-limit window (5h/7d, Codex, Gemini...)", func(a *service.Account) {
			a.RateLimitedAt, a.RateLimitResetAt = at(-time.Minute), at(3*time.Hour)
		}, false, "rate_limit_window"},
		{"rate-limit window mixed with a 529", func(a *service.Account) {
			a.RateLimitedAt, a.RateLimitResetAt, a.OverloadUntil = at(-time.Minute), at(3*time.Hour), at(time.Minute)
		}, false, "rate_limit_window"},
		{"plain-text temp reason (balance, credentials...)", func(a *service.Account) {
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(30*time.Minute), "grok payment required"
		}, false, "temp_unschedulable_other"},
		{"scheduling threshold (quota window)", func(a *service.Account) {
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(30*time.Minute), threshold
		}, false, "temp_unschedulable_other"},
		{"non-probeable temp mixed with a 529", func(a *service.Account) {
			a.OverloadUntil = at(time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = at(30*time.Minute), "grok free usage exhausted"
		}, false, "temp_unschedulable_other"},
		{"account quota used up (额度用尽) with a 529", func(a *service.Account) {
			a.Extra["quota_limit"], a.Extra["quota_used"] = 10.0, 10.0
			a.OverloadUntil = at(time.Minute)
		}, false, "account_quota"},
		{"openai 403 cooldown on non-openai account", func(a *service.Account) {
			a.Platform = service.PlatformAnthropic
			a.TempUnschedulableUntil = at(5 * time.Minute)
			a.TempUnschedulableReason = service.GatexOpenAI403CooldownReasonPrefix + "1/3): Access forbidden (403): forbidden"
		}, false, "temp_unschedulable_other"},
		{"openai error status never probed", func(a *service.Account) {
			a.Platform = service.PlatformOpenAI
			a.Status = service.StatusError
			a.TempUnschedulableUntil = at(5 * time.Minute)
			a.TempUnschedulableReason = service.GatexOpenAI403CooldownReasonPrefix + "3/3): Access forbidden (403): forbidden"
		}, false, "status_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := baseAccount()
			tc.edit(a)
			p := Classify(a, tc.fallback, t0)
			if p.Skip != tc.skip || len(p.Account) != 0 {
				t.Fatalf("plan %+v, want skip %q and no pause", p, tc.skip)
			}
		})
	}
}

func TestClassifyEndedPausesAreNothing(t *testing.T) {
	a := baseAccount()
	a.OverloadUntil = at(-time.Second)
	a.RateLimitedAt, a.RateLimitResetAt = at(-time.Hour), at(-time.Minute)
	a.TempUnschedulableUntil, a.TempUnschedulableReason = at(0), "upstream transport error (proxy/network): x"
	a.Extra["model_rate_limits"] = map[string]any{"m": modelLimit(t0.Add(-time.Second), "bedrock_throttling")}
	if p := Classify(a, false, t0); !p.Empty() || p.Skip != "" {
		t.Fatalf("plan %+v, want empty", p)
	}
}

func TestClassifyModelLimits(t *testing.T) {
	ruleModel := service.TempUnschedState{UntilUnix: t0.Add(10 * time.Minute).Unix(), MatchedKeyword: "overloaded", RuleIndex: 2,
		Scope: service.TempUnschedScopeModel, Model: "claude-a"}
	a := baseAccount()
	a.Extra["model_rate_limits"] = map[string]any{
		"claude-a":       modelLimit(t0.Add(10*time.Minute), stateReason(t, ruleModel)),
		"claude-b":       modelLimit(t0.Add(5*time.Minute), "bedrock_throttling"),
		"claude-fable-5": modelLimit(t0.Add(48*time.Hour), ""), // Anthropic 7d_oi window
		"gpt-x":          modelLimit(t0.Add(time.Hour), "openai_codex_spark_rate_limit"),
		"old":            modelLimit(t0.Add(-time.Minute), "bedrock_throttling"),
	}
	p := Classify(a, false, t0)
	if p.Skip != "" || len(p.Account) != 0 || len(p.Models) != 2 {
		t.Fatalf("plan %+v, want two model pauses", p)
	}
	if p.Models[0].Scope != "claude-a" || p.Models[0].Class != "rule" || p.Models[1].Scope != "claude-b" || p.Models[1].Class != "bedrock_throttling" {
		t.Fatalf("model pauses %+v", p.Models)
	}
	if p.Models[0].Start.IsZero() || !p.Models[0].Until.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("model pause times %+v", p.Models[0])
	}
	if !p.Blocked["claude-fable-5"] || !p.Blocked["gpt-x"] || p.Blocked["old"] || p.Blocked["claude-a"] {
		t.Fatalf("blocked %v", p.Blocked)
	}
}

func TestTempStateNeedsRuleIndexAndNoSource(t *testing.T) {
	if _, ok := tempState(`{"until_unix":1890000000,"error_message":"x"}`); ok {
		t.Fatal("a state without rule_index must not parse as a rule hit")
	}
	if _, ok := tempState(`{"source":"x","until_unix":1890000000,"rule_index":0}`); ok {
		t.Fatal("a source payload must not parse as a rule hit")
	}
	if _, ok := tempState(`{"until_unix":1890000000,"rule_index":1}`); !ok {
		t.Fatal("a rule hit must parse")
	}
}
