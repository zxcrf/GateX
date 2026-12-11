package higressimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Team is the part of the team service the sync uses (*teamsvc.Service).
type Team interface {
	CreateMember(ctx context.Context, a teamsvc.Actor, in teamsvc.CreateMemberInput) (*teamsvc.CreateMemberResult, error)
	ListMembers(ctx context.Context, a teamsvc.Actor, teamID int64, q teamsvc.MemberQuery) ([]teamsvc.MemberView, int, error)
	ImportKey(ctx context.Context, a teamsvc.Actor, in teamsvc.ImportKeyInput) (*teamsvc.KeyView, bool, error)
	// ScopeImportedKey limits a key to the codes it reached in Higress, keeping
	// those its member may call here (Key 级模型限定).
	ScopeImportedKey(ctx context.Context, a teamsvc.Actor, keyID int64, codes []string) (kept, dropped []string, err error)
}

// Grants is the part of the model grants the sync uses (*grants.Service).
type Grants interface {
	GrantableModels(ctx context.Context, a teamsvc.Actor) ([]grants.GrantableModel, error)
	Grant(ctx context.Context, a teamsvc.Actor, actorMemberID, modelID int64, memberIDs []int64) (int, error)
}

// configs and staging are the two stores, as the service needs them.
type configs interface {
	load(ctx context.Context) (Config, bool, error)
	save(ctx context.Context, c Config) error
}

type staging interface {
	merge(ctx context.Context, keys []StagedKey) (ExtractResult, error)
	list(ctx context.Context, f ListFilter) ([]KeyRow, int, error)
	get(ctx context.Context, id int64) (KeyRow, error)
	summary(ctx context.Context) (Summary, error)
	resolve(ctx context.Context, id int64, status, keyName, email, displayName, decision string, models []string) (KeyRow, error)
	resolveBulk(ctx context.Context, issue, status, decision string, acceptable []string) (int, error)
	retryFailed(ctx context.Context) (int, error)
	readyBatch(ctx context.Context, maxPeople int) ([]KeyRow, error)
	countReady(ctx context.Context) (int, error)
	record(ctx context.Context, done, failed []outcome) error
}

// ErrBusy: an extraction or a sync is running on this instance.
var ErrBusy = errors.New("higressimport: an extraction or a sync is already running")

// ErrNotConfigured: the connection and the target were not saved yet.
var ErrNotConfigured = errors.New("higressimport: save the connection and the target team first")

// Service is the Higress import.
type Service struct {
	cfg    configs
	keys   staging
	source Source
	team   Team
	grants Grants
	// retryWait is how long a key import waits before it is tried again for a
	// member created a moment ago (its group may not be projected yet).
	retryWait time.Duration
	mu        sync.Mutex // one extraction or sync at a time on this instance
}

// New builds the service. grants may be nil (no model grants are made).
func New(db *sql.DB, team Team, g Grants) *Service {
	return &Service{cfg: configStore{db: db}, keys: keyStore{db: db}, source: MySQLSource{}, team: team, grants: g, retryWait: 500 * time.Millisecond}
}

// View is what the page opens with.
type View struct {
	Config  ConfigView `json:"config"`
	Summary Summary    `json:"summary"`
}

func (s *Service) View(ctx context.Context) (View, error) {
	c, ok, err := s.cfg.load(ctx)
	if err != nil {
		return View{}, err
	}
	sum, err := s.keys.summary(ctx)
	if err != nil {
		return View{}, err
	}
	return View{Config: c.view(ok), Summary: sum}, nil
}

// SetConfig saves the connection and the target.
func (s *Service) SetConfig(ctx context.Context, in ConfigInput) (ConfigView, error) {
	cur, _, err := s.cfg.load(ctx)
	if err != nil {
		return ConfigView{}, err
	}
	next, err := cur.merge(in, false)
	if err != nil {
		return ConfigView{}, err
	}
	if next.Password == "" {
		return ConfigView{}, invalid("password", "is required")
	}
	if err := s.cfg.save(ctx, next); err != nil {
		return ConfigView{}, err
	}
	return next.view(true), nil
}

// Test connects with what the form holds (the stored password when none is
// typed) and runs the query for one row. Nothing is saved.
func (s *Service) Test(ctx context.Context, in ConfigInput) error {
	cur, _, err := s.cfg.load(ctx)
	if err != nil {
		return err
	}
	c, err := cur.merge(in, true)
	if err != nil {
		return err
	}
	if c.Password == "" {
		return invalid("password", "is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.source.Check(ctx, c)
}

// Extract reads Higress and stages what it finds.
func (s *Service) Extract(ctx context.Context) (ExtractResult, error) {
	if !s.mu.TryLock() {
		return ExtractResult{}, ErrBusy
	}
	defer s.mu.Unlock()
	c, ok, err := s.cfg.load(ctx)
	if err != nil {
		return ExtractResult{}, err
	}
	if !ok {
		return ExtractResult{}, ErrNotConfigured
	}
	fctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	rows, err := s.source.Fetch(fctx, c)
	if err != nil {
		return ExtractResult{}, err
	}
	res, err := s.keys.merge(ctx, Analyze(rows, c.EmailDomain))
	res.Rows = len(rows)
	return res, err
}

// MaxPageSize bounds one page of the list.
const MaxPageSize = 200

func (s *Service) List(ctx context.Context, f ListFilter) ([]KeyRow, int, error) {
	if f.Status != "" && !slices.Contains([]string{StatusReady, StatusHold, StatusSkip, StatusDone, StatusFailed}, f.Status) {
		return nil, 0, invalid("status", "unknown status")
	}
	if f.Issue != "" && !slices.Contains(Issues, f.Issue) {
		return nil, 0, invalid("issue", "unknown issue")
	}
	if f.Limit <= 0 || f.Limit > MaxPageSize {
		f.Limit = 50
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	return s.keys.list(ctx, f)
}

// Decision is what the administrator decides about a staged key.
type Decision struct {
	// Status is ready (carry over with the fields below), skip or hold.
	Status      string
	KeyName     string
	Email       string
	DisplayName string
	Models      []string
	Note        string
}

// Resolve records a decision. Setting a key ready checks everything the sync
// needs, so what cannot work is refused here with the field to correct.
func (s *Service) Resolve(ctx context.Context, id int64, d Decision) (KeyRow, error) {
	cur, err := s.keys.get(ctx, id)
	if err != nil {
		return KeyRow{}, err
	}
	if cur.Status == StatusDone {
		return KeyRow{}, invalid("status", "this key was already carried over")
	}
	d.KeyName, d.Email = strings.TrimSpace(d.KeyName), domain.NormalizeEmail(d.Email)
	d.DisplayName, d.Note = strings.TrimSpace(d.DisplayName), strings.TrimSpace(d.Note)
	models := make([]string, 0, len(d.Models))
	for _, m := range d.Models {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	slices.Sort(models)
	switch {
	case !slices.Contains([]string{StatusReady, StatusSkip, StatusHold}, d.Status):
		return KeyRow{}, invalid("status", "must be ready, skip or hold")
	case utf8.RuneCountInString(d.Note) > 500:
		return KeyRow{}, invalid("decision", "at most 500 characters")
	case len(models) > 500:
		return KeyRow{}, invalid("models", "at most 500 models")
	}
	if d.Status == StatusReady {
		switch {
		case !ValidKey(cur.key):
			return KeyRow{}, invalid("status", "the key value does not pass GateX's rules (16 to 128 letters, digits, _ or -) and cannot be carried over: skip it and issue a new key")
		case d.KeyName == "" || utf8.RuneCountInString(d.KeyName) > MaxKeyNameRunes:
			return KeyRow{}, invalid("key_name", "must be 1 to 100 characters")
		case domain.ValidateEmail(d.Email) != nil:
			return KeyRow{}, invalid("email", "a valid email is required")
		case d.DisplayName == "" || domain.ValidateDisplayName(d.DisplayName) != nil:
			return KeyRow{}, invalid("display_name", "a display name is required")
		}
	}
	return s.keys.resolve(ctx, id, d.Status, d.KeyName, d.Email, d.DisplayName, d.Note, models)
}

// BulkAcceptable are the issues a key can be carried over with as it is: the
// extraction filled in everything, only a confirmation is missing. Every
// other issue needs a correction per key.
var BulkAcceptable = []string{IssueScopeDiffers, IssueNameConflict}

// ResolveBulk decides about every key on hold with the issue at once: ready
// (only for the BulkAcceptable issues, and only the keys with nothing else
// wrong) or skip. It returns how many keys it changed.
func (s *Service) ResolveBulk(ctx context.Context, issue, status, note string) (int, error) {
	note = strings.TrimSpace(note)
	switch {
	case !slices.Contains(Issues, issue):
		return 0, invalid("issue", "unknown issue")
	case status != StatusReady && status != StatusSkip:
		return 0, invalid("status", "must be ready or skip")
	case status == StatusReady && !slices.Contains(BulkAcceptable, issue):
		return 0, invalid("status", "keys with this issue need a correction each and cannot be carried over in bulk")
	case utf8.RuneCountInString(note) > 500:
		return 0, invalid("decision", "at most 500 characters")
	}
	return s.keys.resolveBulk(ctx, issue, status, note, BulkAcceptable)
}

// RetryFailed puts every failed key back to ready.
func (s *Service) RetryFailed(ctx context.Context) (int, error) { return s.keys.retryFailed(ctx) }

// NewPassword is the temporary password of a person the sync created. It is
// returned once and stored nowhere.
type NewPassword struct {
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	TempPassword string `json:"temp_password"`
}

// SyncResult is what one sync round did.
type SyncResult struct {
	People         int `json:"people"`
	MembersCreated int `json:"members_created"`
	KeysCreated    int `json:"keys_created"`
	KeysExisting   int `json:"keys_existing"`
	KeysFailed     int `json:"keys_failed"`
	// KeysScoped keys were limited to their own models; KeysUnscoped ones
	// reached no model callable here and were left unlimited.
	KeysScoped   int           `json:"keys_scoped"`
	KeysUnscoped int           `json:"keys_unscoped"`
	Grants       int           `json:"grants"`
	Passwords    []NewPassword `json:"passwords"`
	// Remaining is how many keys are still ready: call again until it is 0.
	Remaining int `json:"remaining"`
	// TimingMS says where the round's time went, summed over the workers (so it
	// can exceed ElapsedMS): members, keys, grants, record.
	TimingMS  map[string]int64 `json:"timing_ms"`
	ElapsedMS int64            `json:"elapsed_ms"`
}

const (
	// MaxPeoplePerSync bounds one sync round: measured at about 30 people a
	// second, a round answers within ten seconds, well inside a proxy's
	// timeout, and the page shows progress between rounds.
	MaxPeoplePerSync = 200
	// syncWorkers people are carried over at the same time. Creating a member
	// is mostly a password hash (CPU) and a few short transactions.
	syncWorkers = 8
)

// outcome is what the sync made of one staged key.
type outcome struct {
	id       int64
	memberID int64
	keyID    int64
	warning  string
	failure  string // not empty: the key failed, and why
	models   []int64
	// codes are the GateX codes the key reached in Higress (its model scope).
	codes []string
}

func (o *outcome) warn(msg string) {
	if o.warning != "" {
		o.warning += "; "
	}
	o.warning += msg
}

// Sync carries the next ready keys over: per email one member, its keys under
// it, a grant for every model of those keys that needs one, and on every key
// its own models as its model scope (a person's keys keep reaching what each
// reached in Higress, not the union). People are handled in parallel; the
// grants are made per model for everybody at once, then the scopes. A key ends
// as done or failed (with the reason), so calling again until Remaining is 0
// always finishes.
func (s *Service) Sync(ctx context.Context, a teamsvc.Actor, actorMemberID int64) (SyncResult, error) {
	began := time.Now()
	res := SyncResult{Passwords: []NewPassword{}, TimingMS: map[string]int64{}}
	if !s.mu.TryLock() {
		return res, ErrBusy
	}
	defer s.mu.Unlock()
	c, ok, err := s.cfg.load(ctx)
	if err != nil {
		return res, err
	}
	if !ok || c.TeamID <= 0 || c.GroupID <= 0 {
		return res, ErrNotConfigured
	}
	rows, err := s.keys.readyBatch(ctx, MaxPeoplePerSync)
	if err != nil {
		return res, err
	}
	if len(rows) == 0 {
		res.Remaining, err = s.keys.countReady(ctx)
		return res, err
	}
	byCode := map[string]int64{}
	if s.grants != nil {
		ms, err := s.grants.GrantableModels(ctx, a)
		if err != nil {
			return res, fmt.Errorf("read the models that need a grant: %w", err)
		}
		for _, m := range ms {
			byCode[strings.ToLower(m.Code)] = m.ID
		}
	}
	// Who is in the team already: read once, not asked per person.
	t0 := time.Now()
	existing, err := s.teamMembers(ctx, a, c.TeamID)
	if err != nil {
		return res, fmt.Errorf("read the members of the team: %w", err)
	}
	var tMembers, tKeys atomic.Int64
	tMembers.Add(int64(time.Since(t0)))

	// One job per email, handed to the workers.
	var jobs [][]KeyRow
	for start := 0; start < len(rows); {
		end := start + 1
		email := strings.ToLower(strings.TrimSpace(rows[start].Email))
		for end < len(rows) && strings.ToLower(strings.TrimSpace(rows[end].Email)) == email {
			end++
		}
		jobs = append(jobs, rows[start:end])
		start = end
	}
	res.People = len(jobs)
	var (
		mu       sync.Mutex // res and outcomes
		outcomes []outcome
		wg       sync.WaitGroup
		next     atomic.Int64
	)
	for w := 0; w < min(syncWorkers, len(jobs)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(jobs) || ctx.Err() != nil {
					return
				}
				out, pw, counts := s.carryOver(ctx, a, c, jobs[i], existing, byCode, &tMembers, &tKeys)
				mu.Lock()
				outcomes = append(outcomes, out...)
				res.MembersCreated += counts.members
				res.KeysCreated += counts.created
				res.KeysExisting += counts.existing
				if pw != nil {
					res.Passwords = append(res.Passwords, *pw)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	slices.SortFunc(res.Passwords, func(x, y NewPassword) int { return strings.Compare(x.Email, y.Email) })

	// The grants: per model, everybody who needs it, a hundred at a time.
	t0 = time.Now()
	need := map[int64][]int64{}
	for _, o := range outcomes {
		if o.failure != "" {
			continue
		}
		for _, m := range o.models {
			if !slices.Contains(need[m], o.memberID) {
				need[m] = append(need[m], o.memberID)
			}
		}
	}
	lacking := map[int64]string{} // member -> the grant that failed
	models := make([]int64, 0, len(need))
	for m := range need {
		models = append(models, m)
	}
	slices.Sort(models)
	for _, m := range models {
		members := need[m]
		slices.Sort(members)
		for len(members) > 0 {
			batch := members[:min(grants.MaxMembersPerGrant, len(members))]
			members = members[len(batch):]
			if _, err := s.grants.Grant(ctx, a, actorMemberID, m, batch); err != nil {
				msg := fmt.Sprintf("grant model %d: %s", m, describe(err))
				for _, id := range batch {
					lacking[id] = msg
				}
				continue
			}
			res.Grants += len(batch)
		}
	}
	res.TimingMS["grants"] = time.Since(t0).Milliseconds()

	// The model scopes, once the grants are in: each key keeps what it reached
	// in Higress, of what its member may call here.
	t0 = time.Now()
	for i := range outcomes {
		o := &outcomes[i]
		// The keys exist but their owner lacks a model: failed, so it shows.
		if msg := lacking[o.memberID]; o.failure == "" && msg != "" {
			o.failure = msg
		}
		if o.failure != "" || o.keyID <= 0 || len(o.codes) == 0 {
			continue
		}
		kept, dropped, err := s.team.ScopeImportedKey(ctx, a, o.keyID, o.codes)
		switch {
		case err != nil:
			o.failure = "model scope: " + describe(err)
		case len(kept) == 0:
			o.warn("not limited to its models (none of them is callable here): it reaches every model of its member")
			res.KeysUnscoped++
		default:
			if len(dropped) > 0 {
				o.warn("not callable here, left out of its models: " + strings.Join(dropped, ", "))
			}
			res.KeysScoped++
		}
	}
	res.TimingMS["scopes"] = time.Since(t0).Milliseconds()

	// Record what happened to every key, in two statements.
	t0 = time.Now()
	var done, failed []outcome
	for _, o := range outcomes {
		if o.failure != "" {
			failed = append(failed, o)
		} else {
			done = append(done, o)
		}
	}
	res.KeysFailed = len(failed)
	if err := s.keys.record(ctx, done, failed); err != nil {
		return res, err
	}
	res.TimingMS["record"] = time.Since(t0).Milliseconds()
	res.TimingMS["members"] = time.Duration(tMembers.Load()).Milliseconds()
	res.TimingMS["keys"] = time.Duration(tKeys.Load()).Milliseconds()
	res.Remaining, err = s.keys.countReady(ctx)
	res.ElapsedMS = time.Since(began).Milliseconds()
	return res, err
}

// teamMembers reads every member of the team (removed ones too) by email.
func (s *Service) teamMembers(ctx context.Context, a teamsvc.Actor, teamID int64) (map[string]teamsvc.MemberView, error) {
	const page = 100
	out := map[string]teamsvc.MemberView{}
	for offset := 0; ; offset += page {
		ms, total, err := s.team.ListMembers(ctx, a, teamID, teamsvc.MemberQuery{Status: store.AllStatuses, Page: store.Page{Limit: page, Offset: offset}})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			out[strings.ToLower(m.Person.Email)] = m
		}
		if len(ms) < page || offset+page >= total {
			return out, nil
		}
	}
}

type carried struct{ members, created, existing int }

// carryOver handles one email: its member (found or created) and its keys.
// Nothing here touches the staging table; what happened is returned.
func (s *Service) carryOver(ctx context.Context, a teamsvc.Actor, c Config, rows []KeyRow, existing map[string]teamsvc.MemberView,
	byCode map[string]int64, tMembers, tKeys *atomic.Int64) ([]outcome, *NewPassword, carried) {
	var counts carried
	failAll := func(format string, args ...any) ([]outcome, *NewPassword, carried) {
		msg := fmt.Sprintf(format, args...)
		out := make([]outcome, len(rows))
		for i, r := range rows {
			out[i] = outcome{id: r.ID, failure: msg}
		}
		return out, nil, counts
	}
	email := strings.ToLower(strings.TrimSpace(rows[0].Email))
	if email == "" {
		return failAll("no email: fill in the email and the display name")
	}
	var memberID int64
	var fresh bool
	var pw *NewPassword
	if m, ok := existing[email]; ok {
		if m.Member.Status == domain.StatusRemoved {
			return failAll("%s is a removed member of the team: restore it, or use another email", email)
		}
		memberID = m.Member.ID
	} else {
		t0 := time.Now()
		created, err := s.team.CreateMember(ctx, a, teamsvc.CreateMemberInput{TeamID: c.TeamID, Email: email, DisplayName: rows[0].DisplayName})
		tMembers.Add(int64(time.Since(t0)))
		// A projection still pending is not a failure: the member exists.
		if created == nil || created.Member.ID == 0 {
			if err == nil {
				err = errors.New("no member was returned")
			}
			return failAll("member %s: %s", email, describe(err))
		}
		memberID, fresh = created.Member.ID, true
		counts.members++
		if created.TempPassword != "" {
			pw = &NewPassword{Email: email, DisplayName: rows[0].DisplayName, TempPassword: created.TempPassword}
		}
	}

	out := make([]outcome, 0, len(rows))
	t0 := time.Now()
	for _, r := range rows {
		var view *teamsvc.KeyView
		var created bool
		var err error
		for attempt := 0; ; attempt++ {
			view, created, err = s.team.ImportKey(ctx, a, teamsvc.ImportKeyInput{MemberID: memberID, Name: r.KeyName, Key: r.key, GroupID: c.GroupID})
			// A member created a moment ago may not have its group projected yet.
			if err == nil || !fresh || attempt >= 3 || ctx.Err() != nil {
				break
			}
			time.Sleep(time.Duration(attempt+1) * s.retryWait)
		}
		if err != nil {
			out = append(out, outcome{id: r.ID, failure: "key: " + describe(err)})
			continue
		}
		if created {
			counts.created++
		} else {
			counts.existing++
		}
		o := outcome{id: r.ID, memberID: memberID, keyID: view.ID}
		var noGrant []string
		for _, name := range r.Models {
			code, mapped := c.ModelMap[strings.ToLower(name)]
			if !mapped {
				code = name
			}
			if code == "" {
				continue
			}
			if !slices.Contains(o.codes, code) {
				o.codes = append(o.codes, code)
			}
			id, ok := byCode[strings.ToLower(code)]
			if !ok {
				noGrant = append(noGrant, name)
				continue
			}
			o.models = append(o.models, id)
		}
		if len(noGrant) > 0 {
			o.warn("no grant made for: " + strings.Join(noGrant, ", "))
		}
		out = append(out, o)
	}
	tKeys.Add(int64(time.Since(t0)))
	return out, pw, counts
}

// describe words an error for the staged key: short, one line.
func describe(err error) string {
	msg := err.Error()
	// An upstream service error carries a reason and a message: those two are
	// what the administrator needs, not its Go rendering.
	if ae := new(infraerrors.ApplicationError); errors.As(err, &ae) && ae.Reason != "" {
		msg = ae.Reason + ": " + ae.Message
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if utf8.RuneCountInString(msg) > 300 {
		msg = string([]rune(msg)[:300]) + "…"
	}
	return msg
}
