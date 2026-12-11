package higressimport

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

type memConfigs struct {
	c  Config
	ok bool
}

func (m *memConfigs) load(context.Context) (Config, bool, error) {
	if !m.ok {
		return defaultConfig(), false, nil
	}
	return m.c, true, nil
}
func (m *memConfigs) save(_ context.Context, c Config) error { m.c, m.ok = c, true; return nil }

// memStaging keeps the staged keys in memory with the rules of keyStore.
type memStaging struct {
	rows []*KeyRow
	next int64
}

func (m *memStaging) find(key string) *KeyRow {
	for _, r := range m.rows {
		if r.key == key {
			return r
		}
	}
	return nil
}

func (m *memStaging) merge(_ context.Context, keys []StagedKey) (ExtractResult, error) {
	res := ExtractResult{Keys: len(keys)}
	for _, k := range keys {
		cur := m.find(k.Key)
		switch {
		case cur == nil:
			m.next++
			cur = &KeyRow{ID: m.next, key: k.Key}
			m.rows = append(m.rows, cur)
			res.New++
		case (cur.Status == StatusReady || cur.Status == StatusHold) && !cur.Edited:
			res.Refreshed++
		default:
			res.Kept++
			continue
		}
		cur.KeyMasked, cur.Status, cur.Issues, cur.KeyName, cur.Email = MaskKey(k.Key), k.Status, k.Issues, k.KeyName, k.Email
		cur.DisplayName, cur.Models, cur.UserName, cur.PhoneNumber = k.DisplayName, k.Models, k.User, k.Phone
	}
	return res, nil
}

func (m *memStaging) list(_ context.Context, f ListFilter) ([]KeyRow, int, error) {
	var out []KeyRow
	for _, r := range m.rows {
		if f.Status == "" || r.Status == f.Status {
			out = append(out, *r)
		}
	}
	return out, len(out), nil
}

func (m *memStaging) get(_ context.Context, id int64) (KeyRow, error) {
	for _, r := range m.rows {
		if r.ID == id {
			return *r, nil
		}
	}
	return KeyRow{}, ErrNotFound
}

func (m *memStaging) summary(context.Context) (Summary, error) {
	s := Summary{Total: len(m.rows), ByStatus: map[string]int{}, ByIssue: map[string]int{}}
	for _, r := range m.rows {
		s.ByStatus[r.Status]++
	}
	return s, nil
}

func (m *memStaging) resolve(_ context.Context, id int64, status, keyName, email, displayName, decision string, models []string) (KeyRow, error) {
	for _, r := range m.rows {
		if r.ID == id && r.Status != StatusDone {
			r.Status, r.KeyName, r.Email, r.DisplayName, r.Decision, r.Models, r.Edited, r.Error = status, keyName, email, displayName, decision, models, true, ""
			return *r, nil
		}
	}
	return KeyRow{}, ErrNotFound
}

func (m *memStaging) resolveBulk(_ context.Context, issue, status, decision string, acceptable []string) (int, error) {
	n := 0
	for _, r := range m.rows {
		if r.Status != StatusHold || !slices.Contains(r.Issues, issue) {
			continue
		}
		if status == StatusReady {
			ok := r.Email != "" && r.DisplayName != "" && r.KeyName != ""
			for _, i := range r.Issues {
				ok = ok && slices.Contains(acceptable, i)
			}
			if !ok {
				continue
			}
		}
		r.Status, r.Decision, r.Edited = status, decision, true
		n++
	}
	return n, nil
}

func (m *memStaging) retryFailed(context.Context) (int, error) {
	n := 0
	for _, r := range m.rows {
		if r.Status == StatusFailed {
			r.Status = StatusReady
			n++
		}
	}
	return n, nil
}

func (m *memStaging) readyBatch(_ context.Context, maxPeople int) ([]KeyRow, error) {
	var emails []string
	for _, r := range m.rows {
		if e := strings.ToLower(r.Email); r.Status == StatusReady && !slices.Contains(emails, e) {
			emails = append(emails, e)
		}
	}
	slices.Sort(emails)
	if len(emails) > maxPeople {
		emails = emails[:maxPeople]
	}
	var out []KeyRow
	for _, e := range emails {
		for _, r := range m.rows {
			if r.Status == StatusReady && strings.ToLower(r.Email) == e {
				out = append(out, *r)
			}
		}
	}
	return out, nil
}

func (m *memStaging) countReady(context.Context) (int, error) {
	n := 0
	for _, r := range m.rows {
		if r.Status == StatusReady {
			n++
		}
	}
	return n, nil
}

func (m *memStaging) byID(id int64) *KeyRow {
	for _, r := range m.rows {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (m *memStaging) record(_ context.Context, done, failed []outcome) error {
	for _, o := range done {
		r := m.byID(o.id)
		member, key := o.memberID, o.keyID
		r.Status, r.MemberID, r.KeyID, r.Warning, r.Error = StatusDone, &member, &key, o.warning, ""
	}
	for _, o := range failed {
		r := m.byID(o.id)
		r.Status, r.Error = StatusFailed, o.failure
	}
	return nil
}

type fakeSource struct {
	rows     []Row
	err      error
	checked  Config
	checkErr error
}

func (f *fakeSource) Fetch(context.Context, Config) ([]Row, error) { return f.rows, f.err }
func (f *fakeSource) Check(_ context.Context, c Config) error      { f.checked = c; return f.checkErr }

// fakeTeam is a team with members by email and keys by value.
type fakeTeam struct {
	mu        sync.Mutex // the sync calls it from several workers
	members   map[string]teamsvc.MemberView
	names     map[string]string
	keys      map[string]int64 // value -> member id
	keyNames  map[string]string
	nextID    int64
	refuseKey map[string]error
	pending   bool // CreateMember answers with a pending projection
	keyTries  int
	failFirst int              // the first n key imports fail (a group not projected yet)
	keyIDs    map[string]int64 // value -> key id
	// callable: the codes a member may call here (lower case); scopes: key id
	// -> the scope written; refuseScope fails the scope write.
	callable    map[string]bool
	scopes      map[int64][]string
	refuseScope error
}

func newFakeTeam() *fakeTeam {
	return &fakeTeam{members: map[string]teamsvc.MemberView{}, names: map[string]string{}, keys: map[string]int64{},
		keyNames: map[string]string{}, nextID: 100, refuseKey: map[string]error{}, keyIDs: map[string]int64{},
		callable: map[string]bool{"qwen3.8-28b": true, "ocr-base64": true, "public-chat": true}, scopes: map[int64][]string{}}
}

// ScopeImportedKey keeps the callable codes (written in lower case, as the
// catalog would answer them) and drops the rest.
func (f *fakeTeam) ScopeImportedKey(_ context.Context, _ teamsvc.Actor, keyID int64, codes []string) ([]string, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuseScope != nil {
		return nil, nil, f.refuseScope
	}
	var kept, dropped []string
	for _, c := range codes {
		if f.callable[strings.ToLower(c)] {
			kept = append(kept, strings.ToLower(c))
		} else {
			dropped = append(dropped, c)
		}
	}
	if len(kept) > 0 {
		f.scopes[keyID] = kept
	}
	return kept, dropped, nil
}

func (f *fakeTeam) CreateMember(_ context.Context, _ teamsvc.Actor, in teamsvc.CreateMemberInput) (*teamsvc.CreateMemberResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.members[in.Email]; ok {
		return nil, errors.New("cannot add")
	}
	f.nextID++
	mv := teamsvc.MemberView{Member: domain.Member{ID: f.nextID, TeamID: in.TeamID, Status: domain.StatusActive}, Person: teamsvc.PersonInfo{Email: in.Email}}
	f.members[in.Email], f.names[in.Email] = mv, in.DisplayName
	res := &teamsvc.CreateMemberResult{Member: mv.Member, TempPassword: "pw-" + in.Email, NewPerson: true}
	if f.pending {
		return res, teamsvc.ErrProjectionPending
	}
	return res, nil
}

func (f *fakeTeam) ListMembers(_ context.Context, _ teamsvc.Actor, _ int64, q teamsvc.MemberQuery) ([]teamsvc.MemberView, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []teamsvc.MemberView
	for email, m := range f.members {
		if strings.Contains(email, q.Query) {
			out = append(out, m)
		}
	}
	return out, len(out), nil
}

func (f *fakeTeam) ImportKey(_ context.Context, _ teamsvc.Actor, in teamsvc.ImportKeyInput) (*teamsvc.KeyView, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keyTries++
	if f.keyTries <= f.failFirst {
		return nil, false, errors.New("group not allowed yet")
	}
	if err := f.refuseKey[in.Key]; err != nil {
		return nil, false, err
	}
	if owner, ok := f.keys[in.Key]; ok {
		if owner != in.MemberID {
			return nil, false, errors.New("api key already exists")
		}
		return &teamsvc.KeyView{ID: f.keyIDs[in.Key]}, false, nil
	}
	f.keys[in.Key], f.keyNames[in.Key] = in.MemberID, in.Name
	f.keyIDs[in.Key] = int64(9000 + len(f.keyIDs) + 1)
	return &teamsvc.KeyView{ID: f.keyIDs[in.Key]}, true, nil
}

type fakeGrants struct {
	models  []grants.GrantableModel
	granted map[int64][]int64 // model -> members
	refuse  map[int64]error
}

func (f *fakeGrants) GrantableModels(context.Context, teamsvc.Actor) ([]grants.GrantableModel, error) {
	return f.models, nil
}

func (f *fakeGrants) Grant(_ context.Context, _ teamsvc.Actor, _ int64, modelID int64, members []int64) (int, error) {
	if err := f.refuse[modelID]; err != nil {
		return 0, err
	}
	f.granted[modelID] = append(f.granted[modelID], members...)
	return len(members), nil
}

type fixture struct {
	svc    *Service
	cfg    *memConfigs
	keys   *memStaging
	source *fakeSource
	team   *fakeTeam
	grants *fakeGrants
}

func newFixture() *fixture {
	f := &fixture{cfg: &memConfigs{}, keys: &memStaging{}, source: &fakeSource{}, team: newFakeTeam(),
		grants: &fakeGrants{granted: map[int64][]int64{}, refuse: map[int64]error{},
			models: []grants.GrantableModel{{ID: 7, Code: "Qwen3.8-28B"}, {ID: 9, Code: "ocr-base64"}}}}
	f.svc = &Service{cfg: f.cfg, keys: f.keys, source: f.source, team: f.team, grants: f.grants}
	return f
}

func (f *fixture) configure(t *testing.T) {
	t.Helper()
	pw := "secret"
	_, err := f.svc.SetConfig(context.Background(), ConfigInput{Host: "10.0.0.8", Port: 3306, Username: "reader", Password: &pw,
		Database: "higress", TeamID: 4, GroupID: 2, ModelMap: map[string]string{"qwen2.5-72b": "qwen3.8-28b", "deepseek-v3": ""}})
	require.NoError(t, err)
}

func (f *fixture) syncAll(t *testing.T) SyncResult {
	t.Helper()
	var total SyncResult
	for range 50 {
		res, err := f.svc.Sync(context.Background(), teamsvc.Actor{}, 1)
		require.NoError(t, err)
		total.MembersCreated += res.MembersCreated
		total.KeysCreated += res.KeysCreated
		total.KeysExisting += res.KeysExisting
		total.KeysFailed += res.KeysFailed
		total.KeysScoped += res.KeysScoped
		total.KeysUnscoped += res.KeysUnscoped
		total.Grants += res.Grants
		total.Passwords = append(total.Passwords, res.Passwords...)
		if res.Remaining == 0 {
			return total
		}
	}
	t.Fatal("the sync never finished")
	return total
}

var sampleRows = []Row{
	{Model: "Qwen2.5-72B", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001"},
	{Model: "ocr-base64", App: "质检应用", Key: keyA, User: "张三", Phone: "13800000001"},
	{Model: "Qwen2.5-72B", App: "客服助手", Key: keyB, User: "李四", Phone: "13800000002"},
	{Model: "Qwen2.5-72B", App: "报表助手", Key: keyC, User: "李四", Phone: "13800000002"},
	{Model: "deepseek-v3", App: "报表助手", Key: keyC, User: "李四", Phone: "13800000002"},
	{Model: "whisper-asr", App: "老系统", Key: keyD},
}

// The password is stored, never shown; a save without one needs a stored one.
func TestSetConfigKeepsThePasswordOutOfTheView(t *testing.T) {
	f := newFixture()
	_, err := f.svc.SetConfig(context.Background(), ConfigInput{Host: "10.0.0.8", Port: 3306, Username: "reader", Database: "higress", TeamID: 4, GroupID: 2})
	var ie *InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "password", ie.Field)

	f.configure(t)
	v, err := f.svc.View(context.Background())
	require.NoError(t, err)
	require.True(t, v.Config.Configured)
	require.True(t, v.Config.HasPassword)
	require.Equal(t, "secret", f.cfg.c.Password)

	// The connection test uses the stored password when the form sends none.
	require.NoError(t, f.svc.Test(context.Background(), ConfigInput{Host: "10.0.0.9", Port: 3306, Username: "reader", Database: "higress"}))
	require.Equal(t, "secret", f.source.checked.Password)
	require.Equal(t, "10.0.0.9", f.source.checked.Host)
	require.Equal(t, "10.0.0.8", f.cfg.c.Host, "a test saves nothing")
}

func TestExtractNeedsAConfigAndPassesSourceErrorsOn(t *testing.T) {
	f := newFixture()
	_, err := f.svc.Extract(context.Background())
	require.ErrorIs(t, err, ErrNotConfigured)
	f.configure(t)
	f.source.err = &SourceError{Message: "query failed: MySQL error 1054: Unknown column 'rel.user_name' in 'field list'"}
	_, err = f.svc.Extract(context.Background())
	var se *SourceError
	require.ErrorAs(t, err, &se)
	require.Contains(t, se.Message, "rel.user_name")
}

// Extract, decide, sync: the flagged keys wait, the rest goes over; every
// person ends as one member with its keys and the grants its models need, and
// every key is limited to its own models.
func TestExtractResolveSync(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = sampleRows
	res, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	require.Equal(t, ExtractResult{Rows: 6, Keys: 4, New: 4}, res)
	require.Equal(t, StatusReady, f.keys.find(keyA).Status)
	// 李四's keys reach different models: said, not held.
	require.Equal(t, []string{IssueScopeDiffers}, f.keys.find(keyB).Issues)
	require.Equal(t, StatusReady, f.keys.find(keyB).Status)
	require.Equal(t, StatusReady, f.keys.find(keyC).Status)
	require.Equal(t, []string{IssueNoUser}, f.keys.find(keyD).Issues)
	require.Equal(t, StatusHold, f.keys.find(keyD).Status)

	// The administrator moves 李四's report key to a member of its own, and
	// skips the key nobody is linked to.
	c, d := f.keys.find(keyC), f.keys.find(keyD)
	_, err = f.svc.Resolve(context.Background(), c.ID, Decision{Status: StatusReady, KeyName: c.KeyName, Email: "13800000002-2@139.com", DisplayName: "李四（报表）", Models: c.Models})
	require.NoError(t, err)
	_, err = f.svc.Resolve(context.Background(), d.ID, Decision{Status: StatusSkip, Note: "不迁移"})
	require.NoError(t, err)

	first := f.syncAll(t)
	require.Equal(t, 3, first.MembersCreated)
	require.Equal(t, 3, first.KeysCreated)
	require.Equal(t, []NewPassword{
		{Email: "13800000001@139.com", DisplayName: "张三", TempPassword: "pw-13800000001@139.com"},
		{Email: "13800000002-2@139.com", DisplayName: "李四（报表）", TempPassword: "pw-13800000002-2@139.com"},
		{Email: "13800000002@139.com", DisplayName: "李四", TempPassword: "pw-13800000002@139.com"},
	}, first.Passwords)
	zhang := f.team.members["13800000001@139.com"].Member.ID
	li, li2 := f.team.members["13800000002@139.com"].Member.ID, f.team.members["13800000002-2@139.com"].Member.ID
	require.Equal(t, "张三", f.team.names["13800000001@139.com"])
	require.Equal(t, zhang, f.team.keys[keyA])
	require.Equal(t, "质检应用", f.team.keyNames[keyA])
	require.Equal(t, li, f.team.keys[keyB])
	require.Equal(t, li2, f.team.keys[keyC])
	// Qwen2.5-72B is renamed by the model map; ocr-base64 matches by its code.
	require.ElementsMatch(t, []int64{zhang, li, li2}, f.grants.granted[7])
	require.Equal(t, []int64{zhang}, f.grants.granted[9])
	a := f.keys.find(keyA)
	require.Equal(t, StatusDone, a.Status)
	require.Equal(t, zhang, *a.MemberID)
	// Each key reaches what it reached in Higress, mapped to GateX codes.
	require.Equal(t, []string{"qwen3.8-28b", "ocr-base64"}, f.team.scopes[f.team.keyIDs[keyA]])
	require.Equal(t, []string{"qwen3.8-28b"}, f.team.scopes[f.team.keyIDs[keyB]])
	require.Equal(t, []string{"qwen3.8-28b"}, f.team.scopes[f.team.keyIDs[keyC]])
	// deepseek-v3 is left out by the model map: no grant, no scope, no warning.
	require.Empty(t, f.keys.find(keyC).Warning)
	require.Equal(t, StatusSkip, f.keys.find(keyD).Status)
	require.NotContains(t, f.team.keys, keyD)

	// Extracting again touches nothing that was decided or carried over.
	again, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	require.Equal(t, 4, again.Kept)
	require.Equal(t, StatusDone, f.keys.find(keyA).Status)
	require.Equal(t, "13800000002-2@139.com", f.keys.find(keyC).Email)
}

// A model GateX has no grant for is not an error: the key goes over and says so.
func TestSyncWarnsAboutModelsWithoutGrant(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{{Model: "whisper-asr", App: "语音", Key: keyA, User: "张三", Phone: "13800000001"}}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	res := f.syncAll(t)
	a := f.keys.find(keyA)
	require.Equal(t, StatusDone, a.Status)
	// Nothing of it is callable here either: the key is left unlimited, and says so.
	require.Equal(t, "no grant made for: whisper-asr; not limited to its models (none of them is callable here): it reaches every model of its member", a.Warning)
	require.Empty(t, f.team.scopes)
	require.Equal(t, 1, res.KeysUnscoped)
}

// Key 级模型限定: a person's keys keep reaching what each reached in Higress
// (not the union): the member is granted every model, each key is limited to
// its own. A model not callable here is left out of the scope and said; a
// scope that cannot be written fails the key, and a retry writes it.
func TestSyncScopesEachKeyToItsOwnModels(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{
		{Model: "Qwen2.5-72B", App: "质检", Key: keyA, User: "张三", Phone: "13800000001"},
		{Model: "ocr-base64", App: "识别", Key: keyB, User: "张三", Phone: "13800000001"},
		{Model: "public-chat", App: "识别", Key: keyB, User: "张三", Phone: "13800000001"},
		{Model: "whisper-asr", App: "识别", Key: keyB, User: "张三", Phone: "13800000001"},
		{Model: "ocr-base64", App: "报表", Key: keyC, User: "李四", Phone: "13800000002"},
	}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusReady, f.keys.find(keyA).Status, "scope_differs holds nothing")
	require.Equal(t, StatusReady, f.keys.find(keyB).Status)
	f.team.refuseScope = errors.New("database is down")

	res := f.syncAll(t)
	require.Equal(t, 2, res.MembersCreated)
	require.Equal(t, 3, res.KeysCreated)
	require.Equal(t, 3, res.KeysFailed, "the keys exist, but are not limited yet")
	require.Equal(t, "model scope: database is down", f.keys.find(keyA).Error)

	f.team.refuseScope = nil
	n, err := f.svc.RetryFailed(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, n)
	retry := f.syncAll(t)
	require.Zero(t, retry.KeysCreated)
	require.Equal(t, 3, retry.KeysExisting)
	require.Equal(t, 3, retry.KeysScoped)
	zhang := f.team.members["13800000001@139.com"].Member.ID
	require.Equal(t, zhang, f.team.keys[keyA])
	require.Equal(t, zhang, f.team.keys[keyB])
	require.Equal(t, []string{"qwen3.8-28b"}, f.team.scopes[f.team.keyIDs[keyA]])
	require.Equal(t, []string{"ocr-base64", "public-chat"}, f.team.scopes[f.team.keyIDs[keyB]])
	require.Equal(t, []string{"ocr-base64"}, f.team.scopes[f.team.keyIDs[keyC]])
	require.Contains(t, f.grants.granted[7], zhang)
	b := f.keys.find(keyB)
	require.Equal(t, StatusDone, b.Status)
	require.Contains(t, b.Warning, "not callable here, left out of its models: whisper-asr")
	require.Empty(t, f.keys.find(keyA).Warning)
}

// A refused key fails alone with the reason; a failed grant fails the member's
// keys, so the gap shows; a retry finishes both without creating anything twice.
func TestSyncFailuresAreRecordedAndRetried(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{
		{Model: "ocr-base64", App: "a", Key: keyA, User: "张三", Phone: "13800000001"},
		{Model: "ocr-base64", App: "b", Key: keyB, User: "张三", Phone: "13800000001"},
		{Model: "Qwen2.5-72B", App: "c", Key: keyC, User: "李四", Phone: "13800000002"},
	}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	f.team.refuseKey[keyB] = errors.New("api key already exists")
	f.grants.refuse[7] = errors.New("model is not grantable")

	res := f.syncAll(t)
	require.Equal(t, 2, res.KeysFailed)
	require.Equal(t, StatusDone, f.keys.find(keyA).Status)
	require.Equal(t, "key: api key already exists", f.keys.find(keyB).Error)
	require.Contains(t, f.keys.find(keyC).Error, "grant model 7: model is not grantable")
	require.Equal(t, StatusFailed, f.keys.find(keyC).Status)

	// Nothing is retried until asked.
	idle, err := f.svc.Sync(context.Background(), teamsvc.Actor{}, 1)
	require.NoError(t, err)
	require.Zero(t, idle.People)

	delete(f.team.refuseKey, keyB)
	delete(f.grants.refuse, 7)
	n, err := f.svc.RetryFailed(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	retry := f.syncAll(t)
	require.Zero(t, retry.MembersCreated, "the members exist already")
	require.Empty(t, retry.Passwords)
	require.Equal(t, 1, retry.KeysCreated)
	require.Equal(t, 1, retry.KeysExisting)
	require.Equal(t, StatusDone, f.keys.find(keyB).Status)
	require.Equal(t, StatusDone, f.keys.find(keyC).Status)
}

// A removed member is not brought back silently; a member whose projection is
// still pending exists, and its key is tried again until its group is there.
func TestSyncRemovedMemberAndPendingProjection(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{
		{Model: "ocr-base64", App: "a", Key: keyA, User: "张三", Phone: "13800000001"},
		{Model: "ocr-base64", App: "c", Key: keyC, User: "李四", Phone: "13800000002"},
	}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	f.team.members["13800000002@139.com"] = teamsvc.MemberView{Member: domain.Member{ID: 55, Status: domain.StatusRemoved},
		Person: teamsvc.PersonInfo{Email: "13800000002@139.com"}}
	f.team.pending, f.team.failFirst = true, 2

	res := f.syncAll(t)
	require.Equal(t, 1, res.MembersCreated)
	require.Len(t, res.Passwords, 1)
	require.Equal(t, StatusDone, f.keys.find(keyA).Status)
	require.Equal(t, 3, f.team.keyTries, "two refusals, one success, then 李四 is never tried")
	require.Contains(t, f.keys.find(keyC).Error, "removed member")
	require.NotContains(t, f.team.keys, keyC)
}

// What cannot work is refused when it is set ready, with the field to correct.
func TestResolveValidation(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{
		{Model: "ocr-base64", App: "a", Key: "short-key", User: "张三", Phone: "13800000001"},
		{Model: "ocr-base64", App: "b", Key: keyB},
		{Model: "ocr-base64", App: "c", Key: keyC, User: "王五", Phone: "13800000003"},
	}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	short, b := f.keys.find("short-key"), f.keys.find(keyB)
	field := func(err error) string {
		var ie *InvalidError
		require.ErrorAs(t, err, &ie)
		return ie.Field
	}
	_, err = f.svc.Resolve(context.Background(), short.ID, Decision{Status: StatusReady, KeyName: "a", Email: "13800000001@139.com", DisplayName: "张三"})
	require.Equal(t, "status", field(err))
	_, err = f.svc.Resolve(context.Background(), b.ID, Decision{Status: StatusReady, KeyName: "b", Email: "", DisplayName: "某人"})
	require.Equal(t, "email", field(err))
	_, err = f.svc.Resolve(context.Background(), b.ID, Decision{Status: StatusReady, KeyName: "b", Email: "someone@139.com"})
	require.Equal(t, "display_name", field(err))
	_, err = f.svc.Resolve(context.Background(), b.ID, Decision{Status: StatusReady, Email: "someone@139.com", DisplayName: "某人"})
	require.Equal(t, "key_name", field(err))
	_, err = f.svc.Resolve(context.Background(), b.ID, Decision{Status: "done"})
	require.Equal(t, "status", field(err))
	_, err = f.svc.Resolve(context.Background(), 999, Decision{Status: StatusSkip})
	require.ErrorIs(t, err, ErrNotFound)

	row, err := f.svc.Resolve(context.Background(), b.ID, Decision{Status: StatusReady, KeyName: " b ", Email: " Someone@139.com ", DisplayName: "某人", Models: []string{"ocr-base64", " ", "ocr-base64"}})
	require.NoError(t, err)
	require.Equal(t, "someone@139.com", row.Email)
	require.Equal(t, "b", row.KeyName)
	require.Equal(t, []string{"ocr-base64"}, row.Models)
	require.True(t, row.Edited)

	// A key that was carried over is closed.
	f.syncAll(t)
	c := f.keys.find(keyC)
	require.Equal(t, StatusDone, c.Status)
	_, err = f.svc.Resolve(context.Background(), c.ID, Decision{Status: StatusSkip})
	require.Equal(t, "status", field(err))
}

// With thousands of keys the flagged ones are decided about by issue: what
// needs no correction is accepted at once, the rest can only be skipped at once.
func TestResolveBulk(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.source.rows = []Row{
		// two people whose phone number carries two user names (and whose
		// keys reach different models, which holds nothing)
		{Model: "ocr-base64", App: "a1", Key: keyA, User: "张三", Phone: "13800000001"},
		{Model: "Qwen2.5-72B", App: "a2", Key: keyB, User: "张三丰", Phone: "13800000001"},
		{Model: "ocr-base64", App: "b1", Key: keyC, User: "李四", Phone: "13800000002"},
		{Model: "ocr-base64", App: "b2", Key: keyD, User: "李四四", Phone: "13800000002"},
		// the same, but this key's value is refused as well
		{Model: "ocr-base64", App: "c1", Key: "short-key", User: "王五", Phone: "13800000003"},
		{Model: "Qwen2.5-72B", App: "c2", Key: keyE, User: "王五五", Phone: "13800000003"},
		// nobody linked
		{Model: "ocr-base64", App: "d1", Key: keyF},
		{Model: "ocr-base64", App: "d2", Key: keyG},
	}
	_, err := f.svc.Extract(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{IssueScopeDiffers, IssueNameConflict}, f.keys.find(keyA).Issues)
	require.Equal(t, StatusHold, f.keys.find(keyA).Status, "held by the name conflict")

	n, err := f.svc.ResolveBulk(context.Background(), IssueNameConflict, StatusReady, "客户确认合并")
	require.NoError(t, err)
	require.Equal(t, 5, n, "every key but the one with a refused value")
	require.Equal(t, StatusReady, f.keys.find(keyA).Status)
	require.Equal(t, "客户确认合并", f.keys.find(keyA).Decision)
	require.True(t, f.keys.find(keyA).Edited)
	require.Equal(t, StatusHold, f.keys.find("short-key").Status)

	// A key without an owner cannot be carried over in bulk, only skipped.
	_, err = f.svc.ResolveBulk(context.Background(), IssueNoUser, StatusReady, "")
	var ie *InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "status", ie.Field)
	n, err = f.svc.ResolveBulk(context.Background(), IssueNoUser, StatusSkip, "客户确认不迁移")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Equal(t, StatusSkip, f.keys.find(keyF).Status)

	_, err = f.svc.ResolveBulk(context.Background(), "nonsense", StatusSkip, "")
	require.ErrorAs(t, err, &ie)
	_, err = f.svc.ResolveBulk(context.Background(), IssueNoUser, StatusHold, "")
	require.ErrorAs(t, err, &ie)

	// What was accepted goes over: three people, five keys.
	res := f.syncAll(t)
	require.Equal(t, 3, res.MembersCreated)
	require.Equal(t, 5, res.KeysCreated)
}

// One extraction or sync at a time.
func TestBusy(t *testing.T) {
	f := newFixture()
	f.configure(t)
	f.svc.mu.Lock()
	_, err := f.svc.Extract(context.Background())
	require.ErrorIs(t, err, ErrBusy)
	_, err = f.svc.Sync(context.Background(), teamsvc.Actor{}, 1)
	require.ErrorIs(t, err, ErrBusy)
	f.svc.mu.Unlock()
}
