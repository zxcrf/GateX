//go:build unit

package externalsync

import (
	"context"
	"errors"
	"fmt"
	"html"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type fakeEnv struct {
	nextTeamID   int64
	nextUserID   int64
	nextMemberID int64
	nextNativeID int64
	nextKeyID    int64

	teams    map[int64]*domain.Team
	users    map[int64]*domain.User
	members  map[int64]*domain.Member
	keys     map[int64]*service.APIKey
	apps     map[int64]string
	locks    map[int64]bool
	minted   map[int64]float64
	mintCnt  map[int64]int
	mintKeys map[string]struct{}
	groups   map[int64][]int64
	logs     []LogEntry
	pubGID   int64
	adminID  int64

	deleteTeamErr       map[int64]error
	createMemberHook    func(in teamsvc.CreateMemberInput) error
	importKeyErr        error
	lastMintIdemKey     string
	pruneCounts         []int64
	pruneCalls          atomic.Int32
	onMemberChangeCalls atomic.Int32
}

func newFakeEnv() *fakeEnv {
	e := &fakeEnv{
		nextTeamID:    10,
		nextUserID:    100,
		nextMemberID:  200,
		nextNativeID:  300,
		nextKeyID:     500,
		teams:         map[int64]*domain.Team{},
		users:         map[int64]*domain.User{},
		members:       map[int64]*domain.Member{},
		keys:          map[int64]*service.APIKey{},
		apps:          map[int64]string{},
		locks:         map[int64]bool{},
		minted:        map[int64]float64{},
		mintCnt:       map[int64]int{},
		mintKeys:      map[string]struct{}{},
		groups:        map[int64][]int64{},
		pubGID:        77,
		adminID:       1,
		deleteTeamErr: map[int64]error{},
	}
	e.teams[1] = &domain.Team{ID: 1, Code: "root", Name: "Root", Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/", Depth: 0}
	parent := int64(1)
	e.teams[2] = &domain.Team{ID: 2, Code: "default-team", Name: "Default", ParentID: &parent, Kind: domain.KindBusiness, Status: domain.StatusActive, Path: "/1/2/", Depth: 1}
	return e
}

func (e *fakeEnv) GetTeamByCode(_ context.Context, code string) (*domain.Team, error) {
	for _, t := range e.teams {
		if t.Code == code && t.DeletedAt == nil {
			cp := *t
			return &cp, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (e *fakeEnv) GetTeamByIDRaw(_ context.Context, id int64) (*domain.Team, error) {
	t, ok := e.teams[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := *t
	return &cp, nil
}

func (e *fakeEnv) CreateTeam(_ context.Context, _ teamsvc.Actor, parentID int64, code, name string) (*domain.Team, error) {
	parent, ok := e.teams[parentID]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if parent.Status != domain.StatusActive {
		return nil, domain.ErrTeamDisabled
	}
	if parent.Depth+1 > domain.MaxTeamDepth {
		return nil, domain.ErrDepthExceeded
	}
	id := e.nextTeamID
	e.nextTeamID++
	pid := parentID
	t := &domain.Team{
		ID:       id,
		Code:     code,
		Name:     name,
		ParentID: &pid,
		Kind:     domain.KindBusiness,
		Status:   domain.StatusActive,
		Path:     fmt.Sprintf("%s%d/", parent.Path, id),
		Depth:    parent.Depth + 1,
	}
	e.teams[id] = t
	cp := *t
	return &cp, nil
}

func (e *fakeEnv) RenameTeam(_ context.Context, _ teamsvc.Actor, id int64, name string) error {
	e.teams[id].Name = name
	return nil
}

func (e *fakeEnv) MoveTeam(_ context.Context, _ teamsvc.Actor, id, newParentID int64) error {
	pid := newParentID
	p := e.teams[newParentID]
	e.teams[id].ParentID = &pid
	e.teams[id].Path = fmt.Sprintf("%s%d/", p.Path, id)
	e.teams[id].Depth = p.Depth + 1
	return nil
}

func (e *fakeEnv) SetTeamStatus(_ context.Context, _ teamsvc.Actor, id int64, status string) (*teamsvc.TeamStatusResult, error) {
	e.teams[id].Status = status
	return &teamsvc.TeamStatusResult{}, nil
}

func (e *fakeEnv) DeleteTeam(_ context.Context, _ teamsvc.Actor, id int64) (*teamsvc.PurgeReport, error) {
	if err := e.deleteTeamErr[id]; err != nil {
		return nil, err
	}
	for _, m := range e.members {
		if m.TeamID == id && m.Status != domain.StatusRemoved {
			return nil, domain.ErrHasMembers
		}
	}
	now := time.Now()
	e.teams[id].DeletedAt = &now
	return &teamsvc.PurgeReport{}, nil
}

func (e *fakeEnv) SetTeamGroups(_ context.Context, _ teamsvc.Actor, teamID int64, groupIDs []int64) (*teamsvc.GrantResult, error) {
	e.groups[teamID] = append([]int64(nil), groupIDs...)
	return &teamsvc.GrantResult{Granted: groupIDs}, nil
}

func (e *fakeEnv) GetUserByEmail(_ context.Context, email string) (*domain.User, error) {
	norm := domain.NormalizeEmail(email)
	for _, u := range e.users {
		if u.Email == norm && u.DeletedAt == nil {
			cp := *u
			return &cp, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (e *fakeEnv) GetUserByIDRaw(_ context.Context, id int64) (*domain.User, error) {
	u, ok := e.users[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (e *fakeEnv) SetUserDisplayName(_ context.Context, id int64, name string) error {
	e.users[id].DisplayName = name
	return nil
}

func (e *fakeEnv) GetMemberByTeamUserRaw(_ context.Context, teamID, gatexUserID int64) (*domain.Member, error) {
	for _, m := range e.members {
		if m.TeamID == teamID && m.GatexUserID == gatexUserID {
			cp := *m
			return &cp, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (e *fakeEnv) GetMemberByNativeUserIDRaw(_ context.Context, nativeUserID int64) (*domain.Member, error) {
	for _, m := range e.members {
		if m.NativeUserID == nativeUserID {
			cp := *m
			return &cp, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (e *fakeEnv) CreateMember(_ context.Context, _ teamsvc.Actor, in teamsvc.CreateMemberInput) (*teamsvc.CreateMemberResult, error) {
	if e.createMemberHook != nil {
		if err := e.createMemberHook(in); err != nil {
			return nil, err
		}
	}
	t := e.teams[in.TeamID]
	if !in.AllowDisabledTeam && t.Status != domain.StatusActive {
		return nil, domain.ErrTeamDisabled
	}
	email := domain.NormalizeEmail(in.Email)
	u, _ := e.GetUserByEmail(context.Background(), email)
	newPerson := false
	if u == nil {
		uid := e.nextUserID
		e.nextUserID++
		nu := &domain.User{ID: uid, Email: email, DisplayName: in.DisplayName, Status: domain.StatusActive}
		e.users[uid] = nu
		u = nu
		newPerson = true
	}
	for _, m := range e.members {
		if m.TeamID == in.TeamID && m.GatexUserID == u.ID && m.Status == domain.StatusRemoved {
			m.Status = domain.StatusActive
			m.UpdatedAt = time.Now().UTC()
			return &teamsvc.CreateMemberResult{
				Member:      *m,
				Person:      teamsvc.PersonInfo{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Status: u.Status},
				Reactivated: true,
			}, nil
		}
	}
	mid := e.nextMemberID
	e.nextMemberID++
	nid := e.nextNativeID
	e.nextNativeID++
	m := &domain.Member{
		ID:           mid,
		GatexUserID:  u.ID,
		TeamID:       in.TeamID,
		Role:         in.Role,
		NativeUserID: nid,
		Status:       domain.StatusActive,
	}
	e.members[mid] = m
	return &teamsvc.CreateMemberResult{
		Member:    *m,
		Person:    teamsvc.PersonInfo{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Status: u.Status},
		NewPerson: newPerson,
	}, nil
}

func (e *fakeEnv) SetMemberStatus(_ context.Context, _ teamsvc.Actor, id int64, status string) error {
	e.members[id].Status = status
	return nil
}

func (e *fakeEnv) RemoveMember(_ context.Context, _ teamsvc.Actor, id int64) (*teamsvc.RemoveResult, error) {
	e.members[id].Status = domain.StatusRemoved
	return &teamsvc.RemoveResult{}, nil
}

func (e *fakeEnv) SetPersonStatus(_ context.Context, _ teamsvc.Actor, userID int64, status string) (*teamsvc.PersonStatusResult, error) {
	e.users[userID].Status = status
	return &teamsvc.PersonStatusResult{}, nil
}

func (e *fakeEnv) Mint(_ context.Context, _ teamsvc.Actor, in teamsvc.MintInput) (*domain.BalanceTransfer, error) {
	e.lastMintIdemKey = in.IdempotencyKey
	if in.IdempotencyKey != "" {
		if _, dup := e.mintKeys[in.IdempotencyKey]; dup {
			return &domain.BalanceTransfer{Amount: in.Amount}, nil
		}
		e.mintKeys[in.IdempotencyKey] = struct{}{}
	}
	e.minted[in.MemberID] += in.Amount
	e.mintCnt[in.MemberID]++
	return &domain.BalanceTransfer{Amount: in.Amount}, nil
}

func (e *fakeEnv) ImportKey(_ context.Context, _ teamsvc.Actor, in teamsvc.ImportKeyInput) (*teamsvc.KeyView, bool, error) {
	if e.importKeyErr != nil {
		return nil, false, e.importKeyErr
	}
	m := e.members[in.MemberID]
	if !in.AllowDisabled {
		if m.Status != domain.StatusActive {
			return nil, false, fmt.Errorf("%w: member is not live", domain.ErrInvalidState)
		}
	} else if m.Status != domain.StatusActive && m.Status != domain.StatusDisabled {
		return nil, false, fmt.Errorf("%w: member is removed", domain.ErrInvalidState)
	}
	for _, k := range e.keys {
		if k.Key == in.Key {
			if k.UserID == m.NativeUserID {
				return &teamsvc.KeyView{ID: k.ID, Name: k.Name, Status: k.Status}, false, nil
			}
			return nil, false, service.ErrAPIKeyExists
		}
	}
	kid := e.nextKeyID
	e.nextKeyID++
	gid := in.GroupID
	k := &service.APIKey{
		ID:      kid,
		UserID:  m.NativeUserID,
		Key:     in.Key,
		Name:    html.EscapeString(in.Name),
		GroupID: &gid,
		Status:  service.StatusAPIKeyActive,
	}
	e.keys[kid] = k
	return &teamsvc.KeyView{ID: kid, Name: k.Name, Status: k.Status}, true, nil
}

func (e *fakeEnv) SetKeyStatus(_ context.Context, _ teamsvc.Actor, keyID int64, status string) (*teamsvc.KeyView, error) {
	k := e.keys[keyID]
	k.Status = status
	if status == teamsvc.KeyStatusInactive {
		e.locks[keyID] = true
	} else {
		delete(e.locks, keyID)
	}
	return &teamsvc.KeyView{ID: k.ID, Name: k.Name, Status: k.Status}, nil
}

func (e *fakeEnv) SetKeyApp(_ context.Context, _ teamsvc.Actor, keyID int64, name string) (string, error) {
	if name == "" {
		delete(e.apps, keyID)
	} else {
		e.apps[keyID] = name
	}
	return name, nil
}

func (e *fakeEnv) GetByKey(_ context.Context, key string) (*service.APIKey, error) {
	for _, k := range e.keys {
		if k.Key == key {
			cp := *k
			return &cp, nil
		}
	}
	return nil, service.ErrAPIKeyNotFound
}

func (e *fakeEnv) Update(_ context.Context, id int64, userID int64, req service.UpdateAPIKeyRequest) (*service.APIKey, error) {
	k, ok := e.keys[id]
	if !ok || k.UserID != userID {
		return nil, service.ErrAPIKeyNotFound
	}
	if req.Name != nil {
		k.Name = html.EscapeString(*req.Name)
	}
	cp := *k
	return &cp, nil
}

func (e *fakeEnv) Delete(_ context.Context, id int64, userID int64) error {
	k, ok := e.keys[id]
	if !ok || k.UserID != userID {
		return service.ErrAPIKeyNotFound
	}
	if e.locks[id] {
		return teamsvc.ErrKeyAdminLocked
	}
	delete(e.keys, id)
	return nil
}

func (e *fakeEnv) ClearKeyLock(_ context.Context, apiKeyID int64) error {
	delete(e.locks, apiKeyID)
	return nil
}

func (e *fakeEnv) GetFirstAdmin(_ context.Context) (*service.User, error) {
	return &service.User{ID: e.adminID}, nil
}

func (e *fakeEnv) PublicGroup() (int64, string, bool) {
	return e.pubGID, "gatex-public", e.pubGID > 0
}

func (e *fakeEnv) Write(_ context.Context, entry LogEntry) error {
	e.logs = append(e.logs, entry)
	return nil
}

func (e *fakeEnv) PruneBefore(_ context.Context, _ time.Time, _ int) (int64, error) {
	idx := int(e.pruneCalls.Add(1)) - 1
	if idx < len(e.pruneCounts) {
		return e.pruneCounts[idx], nil
	}
	return 0, nil
}

func newTestService(t *testing.T, env *fakeEnv, initialBalance *float64) (*Service, string) {
	t.Helper()
	keyB64, _ := genAESKeyB64(t)
	cfg := Config{
		Enabled: true,
		Sources: []SourceConfig{{
			Name:           "upstream-gw",
			Tokens:         []string{"sync_secret_token"},
			EncryptionKeys: []string{keyB64},
			DefaultTeamID:  2,
			InitialBalance: initialBalance,
		}},
	}
	svc, err := New(cfg, Deps{
		Team:        env,
		Store:       env,
		APIKeys:     env,
		Admins:      env,
		PublicGroup: env,
		Logs:        env,
		KeyLocks:    env,
		RetryWait:   time.Millisecond,
	})
	require.NoError(t, err)
	return svc, keyB64
}

func TestSyncEndToEndLifecycle(t *testing.T) {
	env := newFakeEnv()
	svc, keyB64 := newTestService(t, env, nil)
	ctx := context.Background()

	plainKey := "sk-upstream-9f8e7d6c5b4a3210fedcba98"
	encKey, err := Encrypt(keyB64, plainKey)
	require.NoError(t, err)
	app1 := "smart-cs"

	// 1. Self-contained create: auto-creates team, user (@aistack.com), mints default 1e8, imports key + app_name.
	resp, err := svc.Sync(ctx, "upstream-gw", "req-1", SyncRequest{
		Mode: ModeFull,
		Keys: []KeySyncItem{{
			Op:      OpUpsert,
			APIKey:  encKey,
			Name:    "客服生产Key",
			AppName: &app1,
			Status:  "active",
			User:    &InlineUser{Account: "13800138000", DisplayName: "张三"},
			Team:    &InlineTeam{Code: "dept-ai", Name: "AI研发部"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	require.Equal(t, []string{MaskKey(plainKey)}, resp.Succeeded.Keys)
	require.Empty(t, resp.Failed)

	u, err := env.GetUserByEmail(ctx, "13800138000@aistack.com")
	require.NoError(t, err)
	require.Equal(t, "张三", u.DisplayName)
	tm, err := env.GetTeamByCode(ctx, "dept-ai")
	require.NoError(t, err)
	m, err := env.GetMemberByTeamUserRaw(ctx, tm.ID, u.ID)
	require.NoError(t, err)
	require.Equal(t, DefaultInitialBalance, env.minted[m.ID])
	require.Equal(t, 1, env.mintCnt[m.ID])

	k, err := env.GetByKey(ctx, plainKey)
	require.NoError(t, err)
	origKeyID := k.ID
	require.Equal(t, "smart-cs", env.apps[k.ID])

	// 2. Re-sync with different IV & updated name, cleared app_name, and inactive status (preserves api_key_id, no double mint).
	encKey2, err := Encrypt(keyB64, plainKey)
	require.NoError(t, err)
	require.NotEqual(t, encKey, encKey2)
	emptyApp := ""
	resp, err = svc.Sync(ctx, "upstream-gw", "req-2", SyncRequest{
		Keys: []KeySyncItem{{
			Op:      OpUpsert,
			APIKey:  encKey2,
			Name:    "客服新名称",
			AppName: &emptyApp,
			Status:  "disabled",
			User:    &InlineUser{Account: "13800138000"},
			Team:    &InlineTeam{Code: "dept-ai"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	k, err = env.GetByKey(ctx, plainKey)
	require.NoError(t, err)
	require.Equal(t, origKeyID, k.ID, "update must preserve api_key_id")
	require.Equal(t, "客服新名称", k.Name)
	require.Equal(t, teamsvc.KeyStatusInactive, k.Status)
	_, hasApp := env.apps[k.ID]
	require.False(t, hasApp)
	require.Equal(t, 1, env.mintCnt[m.ID], "must not mint initial balance twice")

	// 3. Re-enable key and then delete it while admin-locked (ClearKeyLock allows delete).
	resp, err = svc.Sync(ctx, "upstream-gw", "req-3", SyncRequest{
		Keys: []KeySyncItem{{Op: OpDisable, APIKey: encKey2}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.True(t, env.locks[origKeyID])

	resp, err = svc.Sync(ctx, "upstream-gw", "req-4", SyncRequest{
		Keys: []KeySyncItem{{Op: OpDelete, APIKey: encKey}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	_, err = env.GetByKey(ctx, plainKey)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)

	// 4. Plaintext is now freed and can be recreated for another user.
	resp, err = svc.Sync(ctx, "upstream-gw", "req-5", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: encKey,
			Name:   "重建Key",
			User:   &InlineUser{Account: "lisi@corp.com"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	_, err = env.GetUserByEmail(ctx, "lisi@corp.com")
	require.NoError(t, err)
}

func TestSyncPartialFailuresAndSecretSafety(t *testing.T) {
	env := newFakeEnv()
	svc, keyB64 := newTestService(t, env, nil)
	ctx := context.Background()

	validPlain := "sk-valid-key-value-1234567890"
	validEnc, err := Encrypt(keyB64, validPlain)
	require.NoError(t, err)
	shortEnc, err := Encrypt(keyB64, "too-short")
	require.NoError(t, err)
	badEnc := "enc:v1:AAAA" // invalid/truncated ciphertext

	resp, err := svc.Sync(ctx, "upstream-gw", "req-partial", SyncRequest{
		Teams: []TeamSyncItem{
			{Op: OpUpsert, Code: "dept-good", Name: "Good Team"},
			{Op: OpUpsert, Code: "ROOT", Name: "Invalid Team"},
		},
		Users: []UserSyncItem{
			{Op: OpUpsert, Account: "ZhangSan", DisplayName: "张三"},
			{Op: OpUpsert, Account: "zhang san", DisplayName: "Bad Space"},
		},
		Keys: []KeySyncItem{
			{Op: OpUpsert, APIKey: validEnc, Name: "Good Key", User: &InlineUser{Account: "zhangsan"}},
			{Op: OpUpsert, APIKey: badEnc, Name: "Bad Cipher"},
			{Op: OpUpsert, APIKey: shortEnc, Name: "Short Key", User: &InlineUser{Account: "zhangsan"}},
			// Owner conflict: same key assigned to someone else
			{Op: OpUpsert, APIKey: validEnc, Name: "Conflict", User: &InlineUser{Account: "otheruser"}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 8, Succeeded: 3, Failed: 5}, resp.Summary)
	require.Equal(t, []string{"dept-good"}, resp.Succeeded.Teams)
	require.Equal(t, []string{"zhangsan"}, resp.Succeeded.Users)
	require.Equal(t, []string{MaskKey(validPlain)}, resp.Succeeded.Keys)

	require.Len(t, resp.Failed, 5)
	require.Equal(t, FailedItem{Entity: EntityTeam, Index: 1, ID: "ROOT", ErrorCode: ErrCodeInvalidTeamCode, ErrorMessage: resp.Failed[0].ErrorMessage}, resp.Failed[0])
	require.Equal(t, EntityUser, resp.Failed[1].Entity)
	require.Equal(t, 1, resp.Failed[1].Index)
	require.Equal(t, ErrCodeInvalidField, resp.Failed[1].ErrorCode)
	require.Equal(t, FailedItem{Entity: EntityKey, Index: 1, ID: EncryptedKeyMask, ErrorCode: ErrCodeKeyDecryptFailed, ErrorMessage: resp.Failed[2].ErrorMessage}, resp.Failed[2])
	require.Equal(t, EntityKey, resp.Failed[3].Entity)
	require.Equal(t, 2, resp.Failed[3].Index)
	require.Equal(t, MaskKey("too-short"), resp.Failed[3].ID)
	require.Equal(t, ErrCodeBadKeyFormat, resp.Failed[3].ErrorCode)
	require.Equal(t, EntityKey, resp.Failed[4].Entity)
	require.Equal(t, 3, resp.Failed[4].Index)
	require.Equal(t, ErrCodeKeyOwnerConflict, resp.Failed[4].ErrorCode)

	// Log table entry must never contain plaintext or full ciphertext.
	require.Len(t, env.logs, 1)
	logStr := fmt.Sprintf("%+v", env.logs[0])
	require.NotContains(t, logStr, validPlain)
	require.NotContains(t, logStr, validEnc)
	require.NotContains(t, logStr, shortEnc)
}

func TestSyncTeamDeleteAndUserOps(t *testing.T) {
	env := newFakeEnv()
	zero := 0.0
	svc, _ := newTestService(t, env, &zero)
	ctx := context.Background()

	// Create team -> create user in team -> deleting team with live member falls back to disable.
	resp, err := svc.Sync(ctx, "upstream-gw", "r1", SyncRequest{
		Teams: []TeamSyncItem{{Op: OpUpsert, Code: "dept-ops", Name: "Ops"}},
		Users: []UserSyncItem{{Op: OpUpsert, Account: "opsuser", TeamCode: "dept-ops"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)

	resp, err = svc.Sync(ctx, "upstream-gw", "r2", SyncRequest{
		Teams: []TeamSyncItem{{Op: OpDelete, Code: "dept-ops"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	tm, err := env.GetTeamByCode(ctx, "dept-ops")
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, tm.Status)

	// Disable user globally and remove from team first, then delete the empty team.
	resp, err = svc.Sync(ctx, "upstream-gw", "r3", SyncRequest{
		Users: []UserSyncItem{
			{Op: OpDisable, Account: "OPSUSER"},
			{Op: OpDelete, Account: "opsuser", TeamCode: "dept-ops"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	u, err := env.GetUserByEmail(ctx, "opsuser@aistack.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, u.Status)

	resp, err = svc.Sync(ctx, "upstream-gw", "r4", SyncRequest{
		Teams: []TeamSyncItem{{Op: OpDelete, Code: "dept-ops"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	_, err = env.GetTeamByCode(ctx, "dept-ops")
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Initial balance was explicitly 0, so nothing was minted.
	require.Empty(t, env.minted)
}

func TestSyncRequestValidationErrors(t *testing.T) {
	env := newFakeEnv()
	svc, _ := newTestService(t, env, nil)
	ctx := context.Background()

	_, err := svc.Sync(ctx, "upstream-gw", "r", SyncRequest{})
	var ie *InvalidRequestError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "items", ie.Field)

	tooMany := make([]TeamSyncItem, MaxItemsPerRequest+1)
	_, err = svc.Sync(ctx, "upstream-gw", "r", SyncRequest{Teams: tooMany})
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "items", ie.Field)

	_, err = svc.Sync(ctx, "upstream-gw", "r", SyncRequest{Mode: "invalid", Teams: []TeamSyncItem{{Code: "ab", Name: "AB"}}})
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "mode", ie.Field)
}

func TestSyncReactivatedMemberReMintsInitialBalance(t *testing.T) {
	env := newFakeEnv()
	svc, _ := newTestService(t, env, nil)
	ctx := context.Background()

	// 1. Initial upsert creates member and mints DefaultInitialBalance once.
	resp, err := svc.Sync(ctx, "upstream-gw", "r1", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "rehire@corp.com", DisplayName: "Rehire User"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	u, err := env.GetUserByEmail(ctx, "rehire@corp.com")
	require.NoError(t, err)
	m, err := env.GetMemberByTeamUserRaw(ctx, 2, u.ID)
	require.NoError(t, err)
	require.Equal(t, 1, env.mintCnt[m.ID])
	require.Equal(t, DefaultInitialBalance, env.minted[m.ID])

	// 2. Idempotent second upsert does not mint again.
	resp, err = svc.Sync(ctx, "upstream-gw", "r2", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "rehire@corp.com", DisplayName: "Rehire User V2"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, 1, env.mintCnt[m.ID])

	// 3. Disable and re-enable (still not removed) does not mint again.
	resp, err = svc.Sync(ctx, "upstream-gw", "r3", SyncRequest{
		Users: []UserSyncItem{{Op: OpDisable, Account: "rehire@corp.com"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	resp, err = svc.Sync(ctx, "upstream-gw", "r4", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "rehire@corp.com", Status: domain.StatusActive}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, 1, env.mintCnt[m.ID])

	// 4. Delete (removed -> teamsvc reclaims full balance) and re-upsert (Reactivated=true) re-mints once.
	resp, err = svc.Sync(ctx, "upstream-gw", "r5", SyncRequest{
		Users: []UserSyncItem{{Op: OpDelete, Account: "rehire@corp.com"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	resp, err = svc.Sync(ctx, "upstream-gw", "r6", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "rehire@corp.com", Status: domain.StatusActive}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, 2, env.mintCnt[m.ID])
	require.Equal(t, 2*DefaultInitialBalance, env.minted[m.ID])

	// 5. Subsequent upsert after reactivation does not mint again.
	resp, err = svc.Sync(ctx, "upstream-gw", "r7", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "rehire@corp.com", DisplayName: "Rehire User V3"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, 2, env.mintCnt[m.ID])
}

func TestSyncImportKeyRetryRespectsContextCancel(t *testing.T) {
	env := newFakeEnv()
	keyB64, _ := genAESKeyB64(t)
	cfg := Config{
		Enabled: true,
		Sources: []SourceConfig{{
			Name:           "upstream-gw",
			Tokens:         []string{"sync_secret_token"},
			EncryptionKeys: []string{keyB64},
			DefaultTeamID:  2,
		}},
	}
	svc, err := New(cfg, Deps{
		Team:        env,
		Store:       env,
		APIKeys:     env,
		Admins:      env,
		PublicGroup: env,
		Logs:        env,
		KeyLocks:    env,
		RetryWait:   500 * time.Millisecond,
	})
	require.NoError(t, err)

	env.importKeyErr = errors.New("transient projection delay")
	encKey, err := Encrypt(keyB64, "sk-cancel-retry-key-1234567890")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	resp, err := svc.Sync(ctx, "upstream-gw", "req-cancel", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: encKey,
			Name:   "CancelKey",
			User:   &InlineUser{Account: "canceluser"},
		}},
	})
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Equal(t, 1, resp.Summary.Failed)
	require.Less(t, elapsed, 200*time.Millisecond)
}

func TestSyncConcurrentReactivationIdempotency(t *testing.T) {
	env := newFakeEnv()
	svc, _ := newTestService(t, env, nil)
	ctx := context.Background()

	// Create, delete, and reactivate -> deterministic reactivation idempotency key.
	_, err := svc.Sync(ctx, "upstream-gw", "c1", SyncRequest{Users: []UserSyncItem{{Op: OpUpsert, Account: "race@corp.com"}}})
	require.NoError(t, err)
	u, err := env.GetUserByEmail(ctx, "race@corp.com")
	require.NoError(t, err)
	m, err := env.GetMemberByTeamUserRaw(ctx, 2, u.ID)
	require.NoError(t, err)
	_, err = svc.Sync(ctx, "upstream-gw", "c2", SyncRequest{Users: []UserSyncItem{{Op: OpDelete, Account: "race@corp.com"}}})
	require.NoError(t, err)
	_, err = svc.Sync(ctx, "upstream-gw", "c3", SyncRequest{Users: []UserSyncItem{{Op: OpUpsert, Account: "race@corp.com"}}})
	require.NoError(t, err)
	require.True(t, len(env.lastMintIdemKey) > 0)
	require.Contains(t, env.lastMintIdemKey, fmt.Sprintf("extsync-reactivate-%d-", m.ID))
	require.Equal(t, 2, env.mintCnt[m.ID])

	// Repeated mint with the exact same reactivation key is deduplicated by ledger idempotency.
	_, err = env.Mint(ctx, teamsvc.Actor{}, teamsvc.MintInput{MemberID: m.ID, Amount: DefaultInitialBalance, IdempotencyKey: env.lastMintIdemKey})
	require.NoError(t, err)
	require.Equal(t, 2, env.mintCnt[m.ID])

	// Delete again, then simulate a concurrent winner completing CreateMember first and returning ErrCannotAddPerson.
	_, err = svc.Sync(ctx, "upstream-gw", "c4", SyncRequest{Users: []UserSyncItem{{Op: OpDelete, Account: "race@corp.com"}}})
	require.NoError(t, err)
	env.createMemberHook = func(in teamsvc.CreateMemberInput) error {
		// Concurrent request flipped the removed member back to active right before returning conflict.
		env.members[m.ID].Status = domain.StatusActive
		return teamsvc.ErrCannotAddPerson
	}
	resp, err := svc.Sync(ctx, "upstream-gw", "c5", SyncRequest{Users: []UserSyncItem{{Op: OpUpsert, Account: "race@corp.com"}}})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, 2, env.mintCnt[m.ID], "loser of concurrent reactivation must adopt existing active member without double-minting")
}

func TestSyncCallsOnMemberChangeOncePerBatch(t *testing.T) {
	env := newFakeEnv()
	keyB64, _ := genAESKeyB64(t)
	cfg := Config{
		Enabled: true,
		Sources: []SourceConfig{{
			Name:           "upstream-gw",
			Tokens:         []string{"sync_secret_token"},
			EncryptionKeys: []string{keyB64},
			DefaultTeamID:  2,
		}},
	}
	svc, err := New(cfg, Deps{
		Team:           env,
		Store:          env,
		APIKeys:        env,
		Admins:         env,
		PublicGroup:    env,
		Logs:           env,
		KeyLocks:       env,
		OnMemberChange: func(context.Context) { env.onMemberChangeCalls.Add(1) },
	})
	require.NoError(t, err)
	ctx := context.Background()

	encKey, err := Encrypt(keyB64, "sk-notify-once-key-1234567890")
	require.NoError(t, err)
	resp, err := svc.Sync(ctx, "upstream-gw", "n1", SyncRequest{
		Users: []UserSyncItem{
			{Op: OpUpsert, Account: "u1@corp.com"},
			{Op: OpUpsert, Account: "u2@corp.com"},
		},
		Keys: []KeySyncItem{
			{Op: OpUpsert, APIKey: encKey, Name: "K1", User: &InlineUser{Account: "u1@corp.com"}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, int32(1), env.onMemberChangeCalls.Load())

	// Idempotent replay with no new/reactivated member or created/deleted key does NOT notify again.
	resp, err = svc.Sync(ctx, "upstream-gw", "n2", SyncRequest{
		Users: []UserSyncItem{{Op: OpUpsert, Account: "u1@corp.com"}},
		Keys:  []KeySyncItem{{Op: OpUpsert, APIKey: encKey, Name: "K1", User: &InlineUser{Account: "u1@corp.com"}}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)
	require.Equal(t, int32(1), env.onMemberChangeCalls.Load())
}

func TestPruneLogsBatchedAndDisabled(t *testing.T) {
	env := newFakeEnv()
	keyB64, _ := genAESKeyB64(t)
	mkSvc := func(retention int, interval time.Duration) *Service {
		cfg := Config{
			Enabled:          true,
			LogRetentionDays: retention,
			Sources: []SourceConfig{{
				Name:           "upstream-gw",
				Tokens:         []string{"sync_secret_token"},
				EncryptionKeys: []string{keyB64},
				DefaultTeamID:  2,
			}},
		}
		svc, err := New(cfg, Deps{
			Team:               env,
			Store:              env,
			APIKeys:            env,
			Logs:               env,
			LogPruner:          env,
			LogCleanupInterval: interval,
		})
		require.NoError(t, err)
		return svc
	}

	// Drains full batch (2000) and stops on partial batch (350).
	env.pruneCounts = []int64{defaultLogCleanupBatch, 350}
	svc := mkSvc(30, 15*time.Millisecond)
	deleted, err := svc.PruneLogs(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(defaultLogCleanupBatch+350), deleted)
	require.Equal(t, int32(2), env.pruneCalls.Load())

	// Periodic loop starts and stops cleanly under -race.
	svc.Start()
	require.Eventually(t, func() bool { return env.pruneCalls.Load() >= 3 }, time.Second, 10*time.Millisecond)
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	svc.Stop(stopCtx)

	// Disabled (-1) does not invoke pruner.
	before := env.pruneCalls.Load()
	disabledSvc := mkSvc(-1, 10*time.Millisecond)
	deleted, err = disabledSvc.PruneLogs(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(0), deleted)
	disabledSvc.Start()
	time.Sleep(30 * time.Millisecond)
	disabledSvc.Stop(context.Background())
	require.Equal(t, before, env.pruneCalls.Load())
}

func TestSyncKeyForDisabledMemberAndDisabledTeam(t *testing.T) {
	env := newFakeEnv()
	svc, keyB64 := newTestService(t, env, nil)
	ctx := context.Background()

	enc := func(plain string) string {
		t.Helper()
		c, err := Encrypt(keyB64, plain)
		require.NoError(t, err)
		return c
	}

	// 1. Pre-existing disabled member -> key upsert succeeds, member stays disabled, key created.
	resp, err := svc.Sync(ctx, "upstream-gw", "d1", SyncRequest{
		Teams: []TeamSyncItem{{Op: OpUpsert, Code: "team-active", Name: "Active Team", Status: domain.StatusActive}},
		Users: []UserSyncItem{{Op: OpUpsert, Account: "huming", DisplayName: "胡明", TeamCode: "team-active", Status: domain.StatusDisabled}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, resp.Summary.Failed)

	u1, err := env.GetUserByEmail(ctx, "huming@aistack.com")
	require.NoError(t, err)
	tmActive, err := env.GetTeamByCode(ctx, "team-active")
	require.NoError(t, err)
	m1, err := env.GetMemberByTeamUserRaw(ctx, tmActive.ID, u1.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, m1.Status)

	k1Plain := "sk-disabled-member-existing-0001"
	resp, err = svc.Sync(ctx, "upstream-gw", "d2", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: enc(k1Plain),
			Name:   "历史停用成员Key",
			User:   &InlineUser{Account: "huming", DisplayName: "胡明", Status: domain.StatusDisabled},
			Team:   &InlineTeam{Code: "team-active"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	m1, _ = env.GetMemberByTeamUserRaw(ctx, tmActive.ID, u1.ID)
	require.Equal(t, domain.StatusDisabled, m1.Status)
	k1, err := env.GetByKey(ctx, k1Plain)
	require.NoError(t, err)
	require.Equal(t, m1.NativeUserID, k1.UserID)

	// 2. New disabled user + key in single self-contained upsert -> succeeds, member disabled, balance minted once.
	k2Plain := "sk-disabled-member-new-key-0002"
	resp, err = svc.Sync(ctx, "upstream-gw", "d3", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: enc(k2Plain),
			Name:   "新停用成员Key",
			User:   &InlineUser{Account: "zhangxy", DisplayName: "张学友", Status: domain.StatusDisabled},
			Team:   &InlineTeam{Code: "team-active"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	u2, err := env.GetUserByEmail(ctx, "zhangxy@aistack.com")
	require.NoError(t, err)
	m2, err := env.GetMemberByTeamUserRaw(ctx, tmActive.ID, u2.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, m2.Status)
	require.Equal(t, 1, env.mintCnt[m2.ID])
	require.Equal(t, DefaultInitialBalance, env.minted[m2.ID])
	k2, err := env.GetByKey(ctx, k2Plain)
	require.NoError(t, err)
	require.Equal(t, m2.NativeUserID, k2.UserID)

	// 3. New disabled team + member + key in single upsert -> succeeds, team disabled, member created + balance minted.
	k3Plain := "sk-disabled-team-new-key-0003"
	resp, err = svc.Sync(ctx, "upstream-gw", "d4", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: enc(k3Plain),
			Name:   "停用团队新Key",
			User:   &InlineUser{Account: "cs-agent-1", DisplayName: "客服1", Status: domain.StatusActive},
			Team:   &InlineTeam{Code: "group-12", Name: "客服组", Status: domain.StatusDisabled},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	tmDis, err := env.GetTeamByCode(ctx, "group-12")
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, tmDis.Status)
	u3, err := env.GetUserByEmail(ctx, "cs-agent-1@aistack.com")
	require.NoError(t, err)
	m3, err := env.GetMemberByTeamUserRaw(ctx, tmDis.ID, u3.ID)
	require.NoError(t, err)
	require.Equal(t, 1, env.mintCnt[m3.ID])
	require.Equal(t, DefaultInitialBalance, env.minted[m3.ID])
	k3, err := env.GetByKey(ctx, k3Plain)
	require.NoError(t, err)
	require.Equal(t, m3.NativeUserID, k3.UserID)

	// 4. Pre-existing disabled team + new member + key -> succeeds, team stays disabled, member created + balance minted.
	k4Plain := "sk-disabled-team-preexisting-0004"
	resp, err = svc.Sync(ctx, "upstream-gw", "d5", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: enc(k4Plain),
			Name:   "停用团队已有组Key",
			User:   &InlineUser{Account: "cs-agent-2", DisplayName: "客服2", Status: domain.StatusActive},
			Team:   &InlineTeam{Code: "group-12", Status: domain.StatusDisabled},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	tmDis, _ = env.GetTeamByCode(ctx, "group-12")
	require.Equal(t, domain.StatusDisabled, tmDis.Status)
	u4, err := env.GetUserByEmail(ctx, "cs-agent-2@aistack.com")
	require.NoError(t, err)
	m4, err := env.GetMemberByTeamUserRaw(ctx, tmDis.ID, u4.ID)
	require.NoError(t, err)
	require.Equal(t, 1, env.mintCnt[m4.ID])
	require.Equal(t, DefaultInitialBalance, env.minted[m4.ID])
	k4, err := env.GetByKey(ctx, k4Plain)
	require.NoError(t, err)
	require.Equal(t, m4.NativeUserID, k4.UserID)

	// 5. Disabled team + disabled user + key.status = inactive -> succeeds, key is inactive and locked.
	k5Plain := "sk-disabled-team-user-inactive-0005"
	resp, err = svc.Sync(ctx, "upstream-gw", "d6", SyncRequest{
		Keys: []KeySyncItem{{
			Op:     OpUpsert,
			APIKey: enc(k5Plain),
			Name:   "停用团队停用用户停用Key",
			Status: teamsvc.KeyStatusInactive,
			User:   &InlineUser{Account: "cs-agent-3", DisplayName: "客服3", Status: domain.StatusDisabled},
			Team:   &InlineTeam{Code: "group-12", Status: domain.StatusDisabled},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, SyncSummary{Total: 1, Succeeded: 1, Failed: 0}, resp.Summary)
	k5, err := env.GetByKey(ctx, k5Plain)
	require.NoError(t, err)
	require.Equal(t, teamsvc.KeyStatusInactive, k5.Status)
	require.True(t, env.locks[k5.ID])
	u5, err := env.GetUserByEmail(ctx, "cs-agent-3@aistack.com")
	require.NoError(t, err)
	m5, err := env.GetMemberByTeamUserRaw(ctx, tmDis.ID, u5.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, m5.Status)
}

func TestDescribeErrStripsInternalPrefixes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"gatex: invalid state transition: member is not live", "invalid state transition: member is not live"},
		{"teamsvc: key import is not available", "key import is not available"},
		{"externalsync: unknown source", "unknown source"},
		{"sub2api: something failed", "something failed"},
		{"GateX: teamsvc: nested internal error", "nested internal error"},
		{"plain external error message", "plain external error message"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, describeErr(errors.New(tc.in)), tc.in)
	}
}
