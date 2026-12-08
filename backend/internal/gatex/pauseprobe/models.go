package pauseprobe

import (
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Candidate is a model the account serves: the name a request asks for and the
// upstream model it reaches.
type Candidate struct {
	Requested string
	Upstream  string
}

// MappingCandidates are the models the account's own model mapping lists
// (credentials.model_mapping as stored, without platform defaults), wildcards
// left out. Used when the catalog names none for the account.
func MappingCandidates(a *service.Account) []Candidate {
	if a == nil {
		return nil
	}
	raw, _ := a.Credentials["model_mapping"].(map[string]any)
	out := make([]Candidate, 0, len(raw))
	for k, v := range raw {
		up, _ := v.(string)
		k, up = strings.TrimSpace(k), strings.TrimSpace(up)
		if k == "" || up == "" || strings.Contains(k, "*") || strings.Contains(up, "*") {
			continue
		}
		out = append(out, Candidate{Requested: k, Upstream: up})
	}
	sortCandidates(out)
	return out
}

func sortCandidates(c []Candidate) {
	sort.Slice(c, func(i, j int) bool {
		if c[i].Requested != c[j].Requested {
			return c[i].Requested < c[j].Requested
		}
		return c[i].Upstream < c[j].Upstream
	})
}

// probeModel is the model to ask the account test for so that the test reaches
// c.Upstream. The test maps the model it is given through the account's
// mapping on some platforms and not on others, so the upstream name is used
// when the mapping leaves it as it is, the requested name when the mapping
// takes it to the upstream one; otherwise the candidate is not used.
func probeModel(a *service.Account, c Candidate) (string, bool) {
	if a.GetMappedModel(c.Upstream) == c.Upstream {
		return c.Upstream, true
	}
	if a.GetMappedModel(c.Requested) == c.Upstream {
		return c.Requested, true
	}
	return "", false
}

// blockedView is a copy of a whose model rate limits are only the ones the
// probe never ends: a model it limits must not be probed.
func blockedView(a *service.Account, blocked map[string]bool) *service.Account {
	cp := *a
	limits, _ := a.Extra["model_rate_limits"].(map[string]any)
	kept := map[string]any{}
	for scope, v := range limits {
		if blocked[scope] {
			kept[scope] = v
		}
	}
	cp.Extra = map[string]any{"model_rate_limits": kept}
	return &cp
}

// choice is the model a probe asks for and the model scopes it can end.
type choice struct {
	Model    string
	Upstream string
	// Covers: the due model pauses (by scope) a success on this model ends.
	Covers map[string]bool
}

// covers reports whether a probe on model, for candidate c, tests model scope.
// The model rate limits key a model by the mapped name (the 429 paths) or by
// the name the request asked for (a model-scoped temp-unsched rule hit); both
// reach the same upstream model.
func covers(a *service.Account, c Candidate, model, scope string) bool {
	return scope == c.Upstream || scope == c.Requested || scope == model || a.GetMappedModel(model) == scope
}

// pickModel chooses the model to probe account a with. want is the model
// scope that must be covered ("" = any model, for an account-level pause);
// dueModels are the due model pauses, which a pick should also cover when it
// can. Models under a limit the probe never ends are not used. ok false: no
// model the account serves fits.
func pickModel(a *service.Account, cands []Candidate, blocked map[string]bool, want string, dueModels []Pause) (choice, bool) {
	view := blockedView(a, blocked)
	best, bestN, found := choice{}, -1, false
	for _, c := range cands {
		model, ok := probeModel(a, c)
		if !ok || blocked[c.Requested] || blocked[c.Upstream] || blocked[model] || view.GetModelRateLimitRemainingTime(model) > 0 {
			continue
		}
		if want != "" && !covers(a, c, model, want) {
			continue
		}
		cov := map[string]bool{}
		for _, p := range dueModels {
			if covers(a, c, model, p.Scope) {
				cov[p.Scope] = true
			}
		}
		if len(cov) > bestN {
			best, bestN, found = choice{Model: model, Upstream: c.Upstream, Covers: cov}, len(cov), true
		}
	}
	return best, found
}
