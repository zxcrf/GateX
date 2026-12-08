package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Source records, as AIStack's admin API returns them (only the fields used).

type srcUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

type srcWallet struct {
	OwnerType    string `json:"owner_type"`
	OwnerID      string `json:"owner_id"`
	Currency     string `json:"currency"`
	BalanceMinor int64  `json:"balance_minor"`
}

type srcRule struct {
	Limit         int64 `json:"limit"`
	WindowSeconds int   `json:"windowSeconds"`
}

type srcPolicy struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	RequestRules []srcRule `json:"requestRules"`
	TokenRules   []srcRule `json:"tokenRules"`
	IsDefault    bool      `json:"isDefault"`
}

type srcKey struct {
	ID              string   `json:"id"`
	UserID          string   `json:"userId"`
	Name            string   `json:"name"`
	MaskedKey       string   `json:"maskedKey"`
	Source          string   `json:"source"`
	Status          string   `json:"status"`
	QuotaCredits    *float64 `json:"quotaCredits"`
	TrafficPolicyID string   `json:"trafficPolicyId"`
	ProductName     string   `json:"productName"`
	LimitState      struct {
		User any `json:"user"`
	} `json:"trafficLimitState"`
}

type source struct {
	Users    []srcUser
	Wallets  []srcWallet
	Policies []srcPolicy
	Keys     []srcKey
}

// Rule is a GateX rate rule (POST /admin/rate-policies).
type Rule struct {
	Limit         int64 `json:"limit"`
	WindowSeconds int   `json:"window_seconds"`
}

type policyPlan struct {
	SourceID     string
	Name         string
	Description  string
	RequestRules []Rule
	TokenRules   []Rule
	IsDefault    bool
}

type userPlan struct {
	SourceID    string
	Email       string
	DisplayName string
	// BalanceCNY is the AIStack wallet balance; Mint is what GateX gets
	// (BalanceCNY x balance rate), split in pieces the mint route accepts.
	BalanceCNY float64
	Mint       []float64
}

type keyPlan struct {
	SourceID  string
	Email     string
	Name      string
	MaskedKey string
	// Quota in GateX units (0 = none).
	Quota float64
	// Policy is the AIStack policy name the key is bound to ("" = none).
	Policy string
	// Product is the AIStack subscription the key belonged to, if any.
	Product string
}

type plan struct {
	Policies []policyPlan
	Users    []userPlan
	Keys     []keyPlan
	Warnings []string
}

type options struct {
	BalanceRate   float64 // GateX balance units per 1 CNY
	CreditsPerCNY float64 // AIStack credits per 1 CNY
	DefaultPolicy string  // AIStack policy name that becomes the GateX default ("" = none)
	SkipBalances  bool
}

// maxMint is the largest amount POST /admin/members/:id/mint accepts.
const maxMint = 1e9

// maxBalance: upstream's balance column is DECIMAL(20,8), so a balance must
// stay below 10^12.
const maxBalance = 1e12

// truncate keeps the first n runes.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func round8(v float64) float64 { return math.Round(v*1e8) / 1e8 }

// splitMint cuts an amount into pieces of at most maxMint.
func splitMint(amount float64) []float64 {
	var out []float64
	for amount > 0 {
		piece := math.Min(amount, maxMint)
		out = append(out, round8(piece))
		amount = round8(amount - piece)
	}
	return out
}

func convertRules(in []srcRule) []Rule {
	out := make([]Rule, 0, len(in))
	for _, r := range in {
		out = append(out, Rule(r))
	}
	return out
}

// buildPlan turns the AIStack records into what GateX should hold. It never
// fails on one bad record: those are skipped with a warning.
func buildPlan(src source, o options) (*plan, error) {
	if o.BalanceRate <= 0 || o.CreditsPerCNY <= 0 {
		return nil, fmt.Errorf("balance rate and credits per CNY must be positive")
	}
	p := &plan{}
	warn := func(format string, a ...any) { p.Warnings = append(p.Warnings, fmt.Sprintf(format, a...)) }

	policyName := map[string]string{}
	seenPolicy := map[string]bool{}
	defaultFound := o.DefaultPolicy == ""
	for _, sp := range src.Policies {
		name := strings.TrimSpace(sp.Name)
		if name == "" || seenPolicy[strings.ToLower(name)] {
			warn("policy %s: empty or duplicate name %q, skipped", sp.ID, sp.Name)
			continue
		}
		seenPolicy[strings.ToLower(name)] = true
		isDefault := strings.EqualFold(name, o.DefaultPolicy)
		defaultFound = defaultFound || isDefault
		policyName[sp.ID] = name
		p.Policies = append(p.Policies, policyPlan{SourceID: sp.ID, Name: name, Description: truncate(sp.Description, 500),
			RequestRules: convertRules(sp.RequestRules), TokenRules: convertRules(sp.TokenRules), IsDefault: isDefault})
	}
	if !defaultFound {
		return nil, fmt.Errorf("default policy %q is not among the AIStack policies", o.DefaultPolicy)
	}

	balance := map[string]float64{}
	for _, w := range src.Wallets {
		if w.OwnerType != "" && w.OwnerType != "personal" {
			continue
		}
		if w.Currency != "CNY" {
			warn("wallet of user %s is in %s, not CNY: balance skipped", w.OwnerID, w.Currency)
			continue
		}
		balance[w.OwnerID] += float64(w.BalanceMinor) / 100
	}

	emailOf := map[string]string{}
	seenEmail := map[string]bool{}
	for _, u := range src.Users {
		email := strings.ToLower(strings.TrimSpace(u.Email))
		switch {
		case u.Status != "active":
			warn("user %s (%s): status %q, skipped with its keys", u.ID, email, u.Status)
			continue
		case email == "" || !strings.Contains(email, "@"):
			warn("user %s (%s): no email, skipped with its keys", u.ID, u.Username)
			continue
		case seenEmail[email]:
			warn("user %s: email %s appears twice, second one skipped", u.ID, email)
			continue
		}
		seenEmail[email] = true
		emailOf[u.ID] = email
		name := strings.TrimSpace(u.DisplayName)
		if name == "" {
			name = u.Username
		}
		up := userPlan{SourceID: u.ID, Email: email, DisplayName: truncate(name, 100), BalanceCNY: balance[u.ID]}
		if !o.SkipBalances && up.BalanceCNY > 0 {
			if amount := round8(up.BalanceCNY * o.BalanceRate); amount >= maxBalance {
				warn("user %s (%s): balance %.2f CNY is %.2f GateX units, above what GateX can hold (10^12); balance skipped", u.ID, email, up.BalanceCNY, amount)
			} else {
				up.Mint = splitMint(amount)
			}
		}
		if up.BalanceCNY < 0 {
			warn("user %s (%s): negative balance %.2f CNY not carried over", u.ID, email, up.BalanceCNY)
		}
		p.Users = append(p.Users, up)
	}

	for _, k := range src.Keys {
		email, ok := emailOf[k.UserID]
		switch {
		case !ok:
			warn("key %s (%s): owner %s not imported, skipped", k.ID, k.Name, k.UserID)
			continue
		case k.Status != "active":
			warn("key %s (%s): status %q, skipped", k.ID, k.Name, k.Status)
			continue
		}
		kp := keyPlan{SourceID: k.ID, Email: email, Name: truncate(strings.TrimSpace(k.Name), 100), MaskedKey: k.MaskedKey,
			Product: k.ProductName}
		if kp.Name == "" {
			kp.Name = "AIStack key"
		}
		if k.QuotaCredits != nil && *k.QuotaCredits > 0 {
			kp.Quota = round8(*k.QuotaCredits / o.CreditsPerCNY * o.BalanceRate)
		}
		if k.TrafficPolicyID != "" {
			name, ok := policyName[k.TrafficPolicyID]
			if !ok {
				warn("key %s (%s): policy %s unknown, imported without a policy", k.ID, k.Name, k.TrafficPolicyID)
			}
			kp.Policy = name
		}
		if k.LimitState.User != nil {
			warn("key %s (%s): AIStack has a user-level limit for its owner; not carried over", k.ID, k.Name)
		}
		if kp.Product != "" {
			warn("key %s (%s): was the dedicated key of subscription %q; imported as an ordinary key (billed from balance)", k.ID, k.Name, kp.Product)
		}
		p.Keys = append(p.Keys, kp)
	}
	sort.SliceStable(p.Users, func(i, j int) bool { return p.Users[i].Email < p.Users[j].Email })
	return p, nil
}

func keyChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// maskParts splits AIStack's masked key ("sk-tn_···amRc") into its visible
// ends: the filler is the first run of characters a key cannot contain.
func maskParts(masked string) (prefix, suffix string, ok bool) {
	start := strings.IndexFunc(masked, func(r rune) bool { return !keyChar(r) })
	if start <= 0 {
		return "", "", false
	}
	end := strings.IndexFunc(masked[start:], keyChar)
	if end < 0 {
		return "", "", false
	}
	suffix = masked[start+end:]
	return masked[:start], suffix, suffix != "" && strings.IndexFunc(suffix, func(r rune) bool { return !keyChar(r) }) < 0
}

// matchesMask reports whether a revealed value fits the masked form.
func matchesMask(value, masked string) bool {
	pre, suf, ok := maskParts(masked)
	return ok && strings.HasPrefix(value, pre) && strings.HasSuffix(value, suf)
}
