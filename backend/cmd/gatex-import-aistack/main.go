// Command gatex-import-aistack carries AIStack's people, wallet balances, API
// keys (with their values, so callers change nothing) and API key rate-limit
// policies over to GateX, through both systems' HTTP APIs.
//
// It only plans unless -apply is given. A run can be repeated: members are
// found by email, keys by value, policies by name, and balance mints carry
// idempotency keys. See docs/gatex/aistack-import.md.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type config struct {
	aistackURL, gatexURL string
	team, group          int64
	opt                  options
	apply                bool
	out                  string
}

func parseFlags() (config, error) {
	var c config
	flag.StringVar(&c.aistackURL, "aistack-url", "https://aistack.token-go.click/token", "AIStack site URL (the API is <url>/api/v1)")
	flag.StringVar(&c.gatexURL, "gatex-url", "", "GateX site URL (the API is <url>/api/v1/gatex)")
	flag.Int64Var(&c.team, "team-id", 0, "GateX team the people join (as team members)")
	flag.Int64Var(&c.group, "group-id", 0, "GateX group of the imported keys: the public gateway group (gatex-public), or one granted to the team")
	flag.Float64Var(&c.opt.BalanceRate, "balance-rate", 0, "GateX balance units per 1 CNY (wallets and key quotas)")
	flag.Float64Var(&c.opt.CreditsPerCNY, "credits-per-cny", 10000, "AIStack credits per 1 CNY (key quotas)")
	flag.StringVar(&c.opt.DefaultPolicy, "default-policy", "Tier1", "AIStack policy that becomes GateX's default (\"\" for none)")
	flag.BoolVar(&c.opt.SkipBalances, "skip-balances", false, "do not carry wallet balances over")
	flag.BoolVar(&c.apply, "apply", false, "write to GateX (without it the run only plans)")
	flag.StringVar(&c.out, "out", "", "directory for the report and the temporary passwords (required with -apply)")
	flag.Parse()
	switch {
	case c.gatexURL == "" || c.team <= 0 || c.group <= 0:
		return c, errors.New("-gatex-url, -team-id and -group-id are required")
	case c.opt.BalanceRate <= 0:
		return c, errors.New("-balance-rate is required (GateX balance units per 1 CNY)")
	case c.apply && c.out == "":
		return c, errors.New("-out is required with -apply")
	}
	return c, nil
}

func env(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("environment variable %s is not set", name)
	}
	return v, nil
}

func run() error {
	cfg, err := parseFlags()
	if err != nil {
		return err
	}
	account, err := env("AISTACK_ACCOUNT")
	if err != nil {
		return err
	}
	password, err := env("AISTACK_PASSWORD")
	if err != nil {
		return err
	}
	token, err := env("GATEX_TOKEN")
	if err != nil {
		return err
	}
	ctx := context.Background()

	src, err := newAIStackClient(cfg.aistackURL, account, password)
	if err != nil {
		return err
	}
	if err := src.login(ctx); err != nil {
		return err
	}
	data, err := src.fetch(ctx)
	if err != nil {
		return err
	}
	p, err := buildPlan(data, cfg.opt)
	if err != nil {
		return err
	}

	gx := newGateXClient(cfg.gatexURL, token)
	groups, err := gx.teamGroups(ctx, cfg.team)
	if err != nil {
		return fmt.Errorf("read the groups of team %d: %w", cfg.team, err)
	}
	if !slices.Contains(groups, cfg.group) {
		// Every member may bind the public gateway group (gatex-public) without a
		// grant; any other group must be granted to the team, or each key fails
		// with GROUP_NOT_ALLOWED.
		fmt.Printf("Note: team %d holds no grant of group %d; that is only right for the public gateway group (gatex-public).\n\n", cfg.team, cfg.group)
	}
	existingPolicies, err := gx.policies(ctx)
	if err != nil {
		return fmt.Errorf("read rate policies: %w", err)
	}
	if err := checkPolicies(p, existingPolicies); err != nil {
		return err
	}
	members, err := gx.members(ctx, cfg.team)
	if err != nil {
		return fmt.Errorf("read the members of team %d: %w", cfg.team, err)
	}
	byEmail := map[string]gxMember{}
	for _, m := range members {
		byEmail[strings.ToLower(m.Person.Email)] = m
	}

	printPlan(p, cfg, existingPolicies, byEmail)
	if !cfg.apply {
		fmt.Println("\nPlan only. Run again with -apply -out <dir> to write to GateX.")
		return nil
	}
	return apply(ctx, cfg, p, src, gx, existingPolicies, byEmail)
}

// checkPolicies refuses a GateX policy with the same name but other rules.
func checkPolicies(p *plan, existing []gxPolicy) error {
	for _, pp := range p.Policies {
		for _, e := range existing {
			if strings.EqualFold(e.Name, pp.Name) && (!rulesEqual(e.RequestRules, pp.RequestRules) || !rulesEqual(e.TokenRules, pp.TokenRules)) {
				return fmt.Errorf("GateX already has a policy %q with other rules: rename or remove it first", e.Name)
			}
		}
	}
	return nil
}

func rulesEqual(a, b []Rule) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(r Rule) string { return fmt.Sprintf("%d/%d", r.Limit, r.WindowSeconds) }
	as, bs := make([]string, len(a)), make([]string, len(b))
	for i := range a {
		as[i], bs[i] = key(a[i]), key(b[i])
	}
	slices.Sort(as)
	slices.Sort(bs)
	return slices.Equal(as, bs)
}

func findPolicy(ps []gxPolicy, name string) (gxPolicy, bool) {
	for _, e := range ps {
		if strings.EqualFold(e.Name, name) {
			return e, true
		}
	}
	return gxPolicy{}, false
}

func printPlan(p *plan, cfg config, existing []gxPolicy, byEmail map[string]gxMember) {
	fmt.Printf("AIStack -> GateX team %d, key group %d, %g GateX units per CNY\n\n", cfg.team, cfg.group, cfg.opt.BalanceRate)
	fmt.Println("Rate policies:")
	for _, pp := range p.Policies {
		state := "create"
		if _, ok := findPolicy(existing, pp.Name); ok {
			state = "exists"
		}
		def := ""
		if pp.IsDefault {
			def = " (default)"
		}
		fmt.Printf("  %-10s %-7s requests %v tokens %v%s\n", pp.Name, state, pp.RequestRules, pp.TokenRules, def)
	}
	newUsers, totalCNY, totalMint := 0, 0.0, 0.0
	for _, u := range p.Users {
		if _, ok := byEmail[u.Email]; !ok {
			newUsers++
		}
		totalCNY += u.BalanceCNY
		for _, m := range u.Mint {
			totalMint += m
		}
	}
	fmt.Printf("\nPeople: %d (%d new to the team, %d already members)\n", len(p.Users), newUsers, len(p.Users)-newUsers)
	fmt.Printf("Balances: %.2f CNY -> %.2f GateX units", totalCNY, totalMint)
	if cfg.opt.SkipBalances {
		fmt.Print(" (skipped: -skip-balances)")
	}
	fmt.Println()
	bound, quota := 0, 0
	for _, k := range p.Keys {
		if k.Policy != "" {
			bound++
		}
		if k.Quota > 0 {
			quota++
		}
	}
	fmt.Printf("Keys: %d (%d with a rate policy, %d with a quota)\n", len(p.Keys), bound, quota)
	if len(p.Warnings) > 0 {
		fmt.Printf("\nWarnings (%d):\n", len(p.Warnings))
		for _, w := range p.Warnings {
			fmt.Println("  -", w)
		}
	}
}

// report is what the run did, written to <out>/report-<time>.json. It holds no
// key values and no passwords.
type report struct {
	StartedAt time.Time         `json:"started_at"`
	Policies  map[string]int64  `json:"policies"`
	Members   map[string]int64  `json:"members"`
	Keys      map[string]int64  `json:"keys"`
	Created   map[string]int    `json:"created"`
	Failures  []string          `json:"failures"`
	Warnings  []string          `json:"warnings"`
	Notes     map[string]string `json:"notes"`
}

func apply(ctx context.Context, cfg config, p *plan, src *aistackClient, gx *gatexClient,
	existing []gxPolicy, byEmail map[string]gxMember) error {
	if err := os.MkdirAll(cfg.out, 0o700); err != nil {
		return err
	}
	pwPath := filepath.Join(cfg.out, "temp-passwords.csv")
	pwFile, err := os.OpenFile(pwPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = pwFile.Close() }()
	pw := csv.NewWriter(pwFile)

	rep := report{StartedAt: time.Now().UTC(), Policies: map[string]int64{}, Members: map[string]int64{},
		Keys: map[string]int64{}, Created: map[string]int{}, Warnings: p.Warnings, Notes: map[string]string{}}
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		rep.Failures = append(rep.Failures, msg)
		fmt.Println("  FAILED", msg)
	}

	fmt.Println("\n== rate policies")
	for _, pp := range p.Policies {
		if e, ok := findPolicy(existing, pp.Name); ok {
			rep.Policies[pp.Name] = e.ID
			if pp.IsDefault && !e.IsDefault {
				if err := gx.setDefault(ctx, e); err != nil {
					fail("make %s the default: %v", pp.Name, err)
				}
			}
			continue
		}
		created, err := gx.createPolicy(ctx, pp)
		if err != nil {
			fail("policy %s: %v", pp.Name, err)
			continue
		}
		rep.Policies[pp.Name] = created.ID
		rep.Created["policies"]++
		fmt.Printf("  created %s (id %d)\n", pp.Name, created.ID)
	}

	fmt.Println("\n== people and balances")
	for _, u := range p.Users {
		m, ok := byEmail[u.Email]
		if ok && m.Status == "removed" {
			fail("%s: a removed member of the team; restore or remove it first", u.Email)
			continue
		}
		if !ok {
			cm, err := gx.createMember(ctx, cfg.team, u)
			if err != nil {
				fail("member %s: %v", u.Email, err)
				continue
			}
			m = cm.Member
			rep.Created["members"]++
			if cm.TempPassword != "" {
				if err := pw.Write([]string{u.Email, cm.TempPassword}); err != nil {
					return err
				}
				pw.Flush()
				if err := pw.Error(); err != nil {
					return err
				}
			}
			fmt.Printf("  member %s (id %d, new person %v)\n", u.Email, m.ID, cm.NewPerson)
		}
		rep.Members[u.SourceID] = m.ID
		byEmail[u.Email] = m
		for i, amount := range u.Mint {
			idem := fmt.Sprintf("aistack-wallet-%s-%d", u.SourceID, i)
			note := fmt.Sprintf("AIStack wallet balance %.2f CNY (part %d of %d)", u.BalanceCNY, i+1, len(u.Mint))
			if err := gx.mint(ctx, m.ID, amount, note, idem); err != nil {
				fail("mint %s part %d: %v", u.Email, i+1, err)
				break
			}
		}
	}

	fmt.Println("\n== keys")
	for _, k := range p.Keys {
		m, ok := byEmail[k.Email]
		if !ok || m.ID == 0 {
			fail("key %s (%s): owner %s is not a member", k.SourceID, k.Name, k.Email)
			continue
		}
		value, err := src.reveal(ctx, k.SourceID)
		if err != nil {
			fail("key %s (%s): %v", k.SourceID, k.Name, err)
			continue
		}
		if !matchesMask(value, k.MaskedKey) {
			fail("key %s (%s): the revealed value does not match its mask; skipped", k.SourceID, k.Name)
			continue
		}
		var gk gxKey
		var created bool
		for attempt := 0; ; attempt++ {
			gk, created, err = gx.importKey(ctx, m.ID, k.Name, value, cfg.group, k.Quota)
			// A member created a moment ago may not have its group projected yet.
			if err != nil && attempt < 4 && (isReason(err, 403, "GROUP_NOT_ALLOWED") || isReason(err, 503, "")) {
				time.Sleep(time.Duration(attempt+1) * time.Second)
				continue
			}
			break
		}
		if err != nil {
			fail("key %s (%s): %v", k.SourceID, k.Name, err)
			continue
		}
		rep.Keys[k.SourceID] = gk.ID
		if created {
			rep.Created["keys"]++
		}
		if k.Policy != "" {
			pid, ok := rep.Policies[k.Policy]
			if !ok {
				fail("key %s (%s): policy %s was not created", k.SourceID, k.Name, k.Policy)
				continue
			}
			if err := gx.bindKey(ctx, gk.ID, pid); err != nil {
				fail("bind key %s to %s: %v", k.SourceID, k.Policy, err)
				continue
			}
		}
		fmt.Printf("  key %s -> %d (%s)\n", k.Name, gk.ID, map[bool]string{true: "created", false: "already there"}[created])
	}

	rep.Notes["temp_passwords"] = pwPath
	repPath := filepath.Join(cfg.out, "report-"+rep.StartedAt.Format("20060102T150405Z")+".json")
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(repPath, b, 0o600); err != nil {
		return err
	}
	fmt.Printf("\nCreated: %v\nReport: %s\nTemporary passwords (new people only): %s\n", rep.Created, repPath, pwPath)
	if len(rep.Failures) > 0 {
		return fmt.Errorf("%d step(s) failed; fix them and run again (finished steps are skipped)", len(rep.Failures))
	}
	return nil
}
