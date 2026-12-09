// Package higressimport carries the consumers of a Higress AI gateway (people,
// their API keys with the values, and which models each key may call) over to
// GateX: an extraction reads them from the Higress MySQL database into a
// staging table and flags what needs a decision, the platform administrator
// decides, and a sync creates members, keys and model grants through GateX's
// own services. See docs/gatex/higress-import.md.
package higressimport

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Row is one line of the Higress query: one key on one model route.
type Row struct {
	Model, Consumer, App, Key, User, Phone, Creator string
}

// Statuses of a staged key.
const (
	StatusReady  = "ready"  // goes to GateX on the next sync
	StatusHold   = "hold"   // flagged, waits for a decision
	StatusSkip   = "skip"   // decided: not carried over
	StatusDone   = "done"   // carried over
	StatusFailed = "failed" // the last sync stopped at it
)

// Issues of a staged key. Every issue but the Informational ones puts the key
// on hold.
const (
	IssueNoUser       = "no_user"       // no user linked to the key at all
	IssueNoPhone      = "no_phone"      // a user name but no phone number (no email can be made)
	IssueBadPhone     = "bad_phone"     // the phone number is not an 11-digit mobile number
	IssueMultiOwner   = "multi_owner"   // the same key is linked to several phone numbers
	IssueNameConflict = "name_conflict" // one phone number carries several user names
	IssueScopeDiffers = "scope_differs" // the person's keys do not reach the same models
	IssueBadKey       = "bad_key"       // the value does not pass GateX's key rules
)

// Issues lists every issue, in the order the page shows them.
var Issues = []string{IssueScopeDiffers, IssueNoUser, IssueNoPhone, IssueBadPhone, IssueMultiOwner, IssueNameConflict, IssueBadKey}

// Informational are the issues that only inform: the key is carried over as it
// is. scope_differs: each key keeps its own models as its model scope (Key 级
// 模型限定), so a person whose keys reached different models is carried over
// without merging them.
var Informational = []string{IssueScopeDiffers}

// blocking reports whether one of issues puts a key on hold.
func blocking(issues []string) bool {
	for _, i := range issues {
		if !slices.Contains(Informational, i) {
			return true
		}
	}
	return false
}

const (
	// MaxKeyNameRunes is GateX's limit of a key name.
	MaxKeyNameRunes = 100
	// DefaultEmailDomain makes <phone>@139.com.
	DefaultEmailDomain = "139.com"
	fallbackKeyName    = "Higress Key"
)

// StagedKey is one distinct key with everything Higress says about it.
type StagedKey struct {
	Key, Consumer, App, KeyName, User, Phone, Creator string
	Email, DisplayName                                string
	Models                                            []string
	Issues                                            []string
	Status                                            string
}

var (
	phoneRE = regexp.MustCompile(`^1\d{10}$`)
	// GateX's custom key rule (service.APIKeyService.ValidateCustomKey).
	keyRE = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

// ValidKey reports whether GateX accepts the value as a key.
func ValidKey(v string) bool { return keyRE.MatchString(v) }

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Analyze folds the rows into one staged key per distinct value and flags what
// needs a decision. The rule it applies: one phone number is one person, one
// person becomes one GateX member (email <phone>@<domain>, display name the
// user name) holding all of that person's keys. The member is granted the
// models of all its keys, and each key is limited to its own models (its model
// scope), so a person whose keys reach different models is carried over as it
// is: those keys are flagged scope_differs, for information only.
func Analyze(rows []Row, emailDomain string) []StagedKey {
	if emailDomain == "" {
		emailDomain = DefaultEmailDomain
	}
	type agg struct {
		models, consumers, apps, users, phones, creators map[string]bool
	}
	byKey := map[string]*agg{}
	var order []string
	for _, r := range rows {
		a := byKey[r.Key]
		if a == nil {
			a = &agg{map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}}
			byKey[r.Key] = a
			order = append(order, r.Key)
		}
		a.models[r.Model], a.consumers[r.Consumer], a.apps[r.App] = true, true, true
		a.users[r.User], a.phones[r.Phone], a.creators[r.Creator] = true, true, true
	}
	slices.Sort(order)

	keys := make([]StagedKey, 0, len(order))
	for _, v := range order {
		a := byKey[v]
		consumers, apps, users, phones := sortedSet(a.consumers), sortedSet(a.apps), sortedSet(a.users), sortedSet(a.phones)
		k := StagedKey{Key: v, Consumer: strings.Join(consumers, ","), App: strings.Join(apps, ","),
			Creator: strings.Join(sortedSet(a.creators), ","), Models: sortedSet(a.models), Issues: []string{}}
		switch {
		case len(apps) > 0:
			k.KeyName = apps[0]
		case len(consumers) > 0:
			k.KeyName = consumers[0]
		default:
			k.KeyName = fallbackKeyName
		}
		k.KeyName = truncateRunes(k.KeyName, MaxKeyNameRunes)
		if len(users) > 0 {
			k.User = users[0]
		}
		switch {
		case len(phones) == 0 && len(users) == 0:
			k.Issues = append(k.Issues, IssueNoUser)
		case len(phones) == 0:
			k.Issues = append(k.Issues, IssueNoPhone)
		case len(phones) > 1:
			k.Phone = strings.Join(phones, ",")
			k.Issues = append(k.Issues, IssueMultiOwner)
		default:
			k.Phone = phones[0]
			if !phoneRE.MatchString(k.Phone) {
				k.Issues = append(k.Issues, IssueBadPhone)
			} else {
				k.Email = k.Phone + "@" + emailDomain
			}
			if len(users) > 1 {
				k.User = strings.Join(users, ",")
				k.Issues = append(k.Issues, IssueNameConflict)
			}
		}
		k.DisplayName = k.User
		if k.DisplayName == "" || len(users) > 1 {
			k.DisplayName = k.Phone
		}
		if !ValidKey(v) {
			k.Issues = append(k.Issues, IssueBadKey)
		}
		keys = append(keys, k)
	}

	// Per person (phone number): the same models on every key, one user name.
	type person struct {
		scopes, names map[string]bool
	}
	people := map[string]*person{}
	single := func(k StagedKey) bool { return k.Phone != "" && !slices.Contains(k.Issues, IssueMultiOwner) }
	for _, k := range keys {
		if !single(k) {
			continue
		}
		p := people[k.Phone]
		if p == nil {
			p = &person{map[string]bool{}, map[string]bool{}}
			people[k.Phone] = p
		}
		p.scopes[strings.Join(k.Models, "\x00")] = true
		for _, u := range strings.Split(k.User, ",") {
			p.names[u] = true
		}
	}
	for i := range keys {
		k := &keys[i]
		if single(*k) {
			p := people[k.Phone]
			if len(p.scopes) > 1 {
				k.Issues = append(k.Issues, IssueScopeDiffers)
			}
			if len(sortedSet(p.names)) > 1 && !slices.Contains(k.Issues, IssueNameConflict) {
				k.Issues = append(k.Issues, IssueNameConflict)
			}
		}
		k.Status = StatusReady
		if blocking(k.Issues) {
			k.Status = StatusHold
		}
	}
	return keys
}

// MaskKey shows enough of a key value to recognise it, never the whole value.
func MaskKey(v string) string {
	if len(v) <= 8 {
		return "****"
	}
	return v[:4] + "…" + v[len(v)-4:]
}
