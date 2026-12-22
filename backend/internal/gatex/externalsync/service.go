package externalsync

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	maxAccountBytes    = 128
	maxKeyNameRunes    = 100
	defaultRetryWait   = 500 * time.Millisecond
	keyImportRetryMax  = 3
	initialMintNoteTag = "gatex:external_sync_initial_balance"
)

// TeamService is the subset of *teamsvc.Service used by external sync.
type TeamService interface {
	CreateTeam(ctx context.Context, a teamsvc.Actor, parentID int64, code, name string) (*domain.Team, error)
	RenameTeam(ctx context.Context, a teamsvc.Actor, id int64, name string) error
	MoveTeam(ctx context.Context, a teamsvc.Actor, id, newParentID int64) error
	SetTeamStatus(ctx context.Context, a teamsvc.Actor, id int64, status string) (*teamsvc.TeamStatusResult, error)
	DeleteTeam(ctx context.Context, a teamsvc.Actor, id int64) (*teamsvc.PurgeReport, error)
	SetTeamGroups(ctx context.Context, a teamsvc.Actor, teamID int64, groupIDs []int64) (*teamsvc.GrantResult, error)
	CreateMember(ctx context.Context, a teamsvc.Actor, in teamsvc.CreateMemberInput) (*teamsvc.CreateMemberResult, error)
	SetMemberStatus(ctx context.Context, a teamsvc.Actor, id int64, status string) error
	RemoveMember(ctx context.Context, a teamsvc.Actor, id int64) (*teamsvc.RemoveResult, error)
	SetPersonStatus(ctx context.Context, a teamsvc.Actor, userID int64, status string) (*teamsvc.PersonStatusResult, error)
	Mint(ctx context.Context, a teamsvc.Actor, in teamsvc.MintInput) (*domain.BalanceTransfer, error)
	ImportKey(ctx context.Context, a teamsvc.Actor, in teamsvc.ImportKeyInput) (*teamsvc.KeyView, bool, error)
	SetKeyStatus(ctx context.Context, a teamsvc.Actor, keyID int64, status string) (*teamsvc.KeyView, error)
	SetKeyApp(ctx context.Context, a teamsvc.Actor, keyID int64, name string) (string, error)
}

// StoreReader is the subset of *store.Store used by external sync.
type StoreReader interface {
	GetTeamByCode(ctx context.Context, code string) (*domain.Team, error)
	GetTeamByIDRaw(ctx context.Context, id int64) (*domain.Team, error)
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	GetUserByIDRaw(ctx context.Context, id int64) (*domain.User, error)
	SetUserDisplayName(ctx context.Context, id int64, name string) error
	GetMemberByTeamUserRaw(ctx context.Context, teamID, gatexUserID int64) (*domain.Member, error)
	GetMemberByNativeUserIDRaw(ctx context.Context, nativeUserID int64) (*domain.Member, error)
}

// APIKeyManager is the subset of *service.APIKeyService used for existing key
// lookup, in-place update, and deletion.
type APIKeyManager interface {
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
	Update(ctx context.Context, id int64, userID int64, req service.UpdateAPIKeyRequest) (*service.APIKey, error)
	Delete(ctx context.Context, id int64, userID int64) error
}

// AdminResolver finds a native admin user id for ledger attribution.
type AdminResolver interface {
	GetFirstAdmin(ctx context.Context) (*service.User, error)
}

// PublicGroupResolver exposes the public gateway group id (*grants.Service).
type PublicGroupResolver interface {
	PublicGroup() (int64, string, bool)
}

// Deps holds collaborators of Service.
type Deps struct {
	DB                 *sql.DB
	Team               TeamService
	Store              StoreReader
	APIKeys            APIKeyManager
	Admins             AdminResolver
	PublicGroup        PublicGroupResolver
	Logs               LogStore
	LogPruner          LogPruner
	LogCleanupInterval time.Duration
	Now                func() time.Time
	OnMemberChange     func(context.Context)
	KeyLocks           KeyLockCleaner
	Logger             *slog.Logger
	RetryWait          time.Duration
}

// Service implements POST /api/v1/external-sync.
type Service struct {
	sources            []compiledSource
	byName             map[string]*compiledSource
	team               TeamService
	store              StoreReader
	apiKeys            APIKeyManager
	admins             AdminResolver
	publicGroup        PublicGroupResolver
	logs               LogStore
	pruner             LogPruner
	logRetentionDays   int
	logCleanupInterval time.Duration
	now                func() time.Time
	onMemberChange     func(context.Context)
	keyLocks           KeyLockCleaner
	log                *slog.Logger
	retryWait          time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// New validates cfg and builds a Service.
func New(cfg Config, d Deps) (*Service, error) {
	compiled, err := compileConfig(cfg)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]*compiledSource, len(compiled))
	for i := range compiled {
		byName[compiled[i].cfg.Name] = &compiled[i]
	}
	logs := d.Logs
	if logs == nil && d.DB != nil {
		logs = pgLogStore{db: d.DB}
	}
	pruner := d.LogPruner
	if pruner == nil && d.DB != nil {
		pruner = pgLogStore{db: d.DB}
	}
	keyLocks := d.KeyLocks
	if keyLocks == nil && d.DB != nil {
		keyLocks = pgKeyLockCleaner{db: d.DB}
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	rw := d.RetryWait
	if rw <= 0 {
		rw = defaultRetryWait
	}
	cleanupInterval := d.LogCleanupInterval
	if cleanupInterval <= 0 {
		cleanupInterval = DefaultLogCleanupInterval
	}
	nowFn := d.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		sources:            compiled,
		byName:             byName,
		team:               d.Team,
		store:              d.Store,
		apiKeys:            d.APIKeys,
		admins:             d.Admins,
		publicGroup:        d.PublicGroup,
		logs:               logs,
		pruner:             pruner,
		logRetentionDays:   cfg.EffectiveLogRetentionDays(),
		logCleanupInterval: cleanupInterval,
		now:                nowFn,
		onMemberChange:     d.OnMemberChange,
		keyLocks:           keyLocks,
		log:                log,
		retryWait:          rw,
	}, nil
}

// Start launches the periodic expired sync-log cleanup loop when enabled.
func (s *Service) Start() {
	if s == nil || s.pruner == nil || s.logRetentionDays <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	bg, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancel = cancel
	s.done = done
	go s.cleanupLoop(bg, done)
}

// Stop halts the background log cleanup loop and waits up to ctx.
func (s *Service) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.cancel = nil
	s.done = nil
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) cleanupLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.logCleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if _, err := s.PruneLogs(pctx); err != nil && ctx.Err() == nil {
			s.log.Warn("externalsync: sync log cleanup failed", "error", err)
		}
		cancel()
	}
}

// PruneLogs removes expired rows from gatex_external_sync_logs in bounded
// multi-node-safe batches matching the configured retention period.
func (s *Service) PruneLogs(ctx context.Context) (int64, error) {
	if s == nil || s.pruner == nil || s.logRetentionDays < 0 {
		return 0, nil
	}
	cutoff := s.now().AddDate(0, 0, -s.logRetentionDays)
	var total int64
	for i := 0; i < defaultLogCleanupMaxBatch; i++ {
		if ctx.Err() != nil {
			break
		}
		n, err := s.pruner.PruneBefore(ctx, cutoff, defaultLogCleanupBatch)
		if err != nil {
			return total, err
		}
		total += n
		if n < defaultLogCleanupBatch {
			break
		}
	}
	return total, nil
}

// Authenticate checks bearerToken against every configured source token using
// constant-time comparison and returns the bound source name.
func (s *Service) Authenticate(bearerToken string) (string, bool) {
	if s == nil || bearerToken == "" {
		return "", false
	}
	var matched string
	found := false
	raw := []byte(bearerToken)
	for i := range s.sources {
		for _, tok := range s.sources[i].cfg.Tokens {
			if subtle.ConstantTimeCompare(raw, []byte(tok)) == 1 && !found {
				matched = s.sources[i].cfg.Name
				found = true
			}
		}
	}
	return matched, found
}

type itemError struct {
	code string
	msg  string
}

func (e *itemError) Error() string { return e.code + ": " + e.msg }

func newItemErr(code, format string, args ...any) *itemError {
	return &itemError{code: code, msg: fmt.Sprintf(format, args...)}
}

// Sync processes one delta or full batch in fixed order: teams -> users -> keys.
// Whole-request errors return *InvalidRequestError (HTTP 400). Item-level errors
// are isolated into resp.Failed so valid items in the batch still succeed.
func (s *Service) Sync(ctx context.Context, sourceName, requestID string, req SyncRequest) (SyncResponse, error) {
	began := time.Now()
	src, ok := s.byName[sourceName]
	if !ok {
		return SyncResponse{}, errors.New("externalsync: unknown source")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = ModeDelta
	}
	if mode != ModeDelta && mode != ModeFull {
		return SyncResponse{}, &InvalidRequestError{Field: "mode", Message: "mode must be delta or full"}
	}
	total := len(req.Teams) + len(req.Users) + len(req.Keys)
	if total < 1 || total > MaxItemsPerRequest {
		return SyncResponse{}, &InvalidRequestError{Field: "items", Message: fmt.Sprintf("total items in one request must be 1 to %d", MaxItemsPerRequest)}
	}

	resp := SyncResponse{
		Source: src.cfg.Name,
		Mode:   mode,
		Succeeded: SucceededKeys{
			Teams: []string{},
			Users: []string{},
			Keys:  []string{},
		},
		Failed: []FailedItem{},
	}

	root, err := s.store.GetTeamByCode(ctx, domain.RootCode)
	if err != nil {
		return resp, fmt.Errorf("externalsync: load root team: %w", err)
	}
	var adminNativeID int64
	if s.admins != nil {
		if admin, aerr := s.admins.GetFirstAdmin(ctx); aerr == nil && admin != nil && admin.ID > 0 {
			adminNativeID = admin.ID
		}
	}
	actor := teamsvc.PlatformActor(root.Path, adminNativeID)

	recordFail := func(entity string, idx int, id string, err error) {
		var ie *itemError
		if errors.As(err, &ie) {
			resp.Failed = append(resp.Failed, FailedItem{
				Entity:       entity,
				Index:        idx,
				ID:           id,
				ErrorCode:    ie.code,
				ErrorMessage: ie.msg,
			})
			return
		}
		resp.Failed = append(resp.Failed, FailedItem{
			Entity:       entity,
			Index:        idx,
			ID:           id,
			ErrorCode:    ErrCodeInternal,
			ErrorMessage: describeErr(err),
		})
	}

	var memberChanged bool

	// 1. Teams
	for i, item := range req.Teams {
		code := strings.TrimSpace(item.Code)
		if err := s.syncTeam(ctx, actor, root, src, item); err != nil {
			recordFail(EntityTeam, i, code, err)
			continue
		}
		resp.Succeeded.Teams = append(resp.Succeeded.Teams, code)
	}

	// 2. Users
	for i, item := range req.Users {
		displayID := strings.TrimSpace(item.Account)
		changed, err := s.syncUser(ctx, actor, root, src, item)
		if err != nil {
			recordFail(EntityUser, i, displayID, err)
			continue
		}
		if changed {
			memberChanged = true
		}
		resp.Succeeded.Users = append(resp.Succeeded.Users, strings.ToLower(displayID))
	}

	// 3. Keys
	for i, item := range req.Keys {
		idForResp, changed, err := s.syncKey(ctx, actor, root, src, item)
		if err != nil {
			recordFail(EntityKey, i, idForResp, err)
			continue
		}
		if changed {
			memberChanged = true
		}
		resp.Succeeded.Keys = append(resp.Succeeded.Keys, idForResp)
	}

	if memberChanged && s.onMemberChange != nil {
		s.onMemberChange(ctx)
	}

	resp.Summary = SyncSummary{
		Total:     total,
		Succeeded: len(resp.Succeeded.Teams) + len(resp.Succeeded.Users) + len(resp.Succeeded.Keys),
		Failed:    len(resp.Failed),
	}
	resp.ElapsedMS = time.Since(began).Milliseconds()

	if s.logs != nil {
		if lerr := s.logs.Write(ctx, LogEntry{
			RequestID: requestID,
			Source:    resp.Source,
			Mode:      resp.Mode,
			Total:     resp.Summary.Total,
			Succeeded: resp.Summary.Succeeded,
			Failed:    resp.Summary.Failed,
			Errors:    resp.Failed,
			ElapsedMS: resp.ElapsedMS,
		}); lerr != nil {
			s.log.Warn("externalsync: failed to persist sync log", "source", resp.Source, "request_id", requestID, "error", lerr)
		}
	}

	return resp, nil
}

func normalizeOp(raw string) (string, error) {
	op := strings.ToLower(strings.TrimSpace(raw))
	if op == "" {
		return OpUpsert, nil
	}
	switch op {
	case OpUpsert, OpDisable, OpDelete:
		return op, nil
	default:
		return "", newItemErr(ErrCodeInvalidField, "op must be upsert, disable or delete")
	}
}

func normalizeEntityStatus(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	if st == "" {
		return "", nil
	}
	if st == domain.StatusActive || st == domain.StatusDisabled {
		return st, nil
	}
	return "", newItemErr(ErrCodeInvalidField, "status must be active or disabled")
}

func normalizeKeyStatus(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	switch st {
	case "":
		return "", nil
	case teamsvc.KeyStatusActive:
		return teamsvc.KeyStatusActive, nil
	case teamsvc.KeyStatusInactive, service.StatusAPIKeyDisabled:
		return teamsvc.KeyStatusInactive, nil
	default:
		return "", newItemErr(ErrCodeInvalidField, "status must be active or inactive")
	}
}

// normalizeAccount validates the unified account identifier (spec §3.2):
// 1..128 bytes, valid UTF-8, no whitespace/control/format characters,
// case-insensitive. Non-email accounts append @<emailDomain>.
func normalizeAccount(raw, emailDomain string) (normAccount, email, defaultDisplay string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", newItemErr(ErrCodeInvalidField, "account is required")
	}
	if len(s) > maxAccountBytes || !utf8.ValidString(s) {
		return "", "", "", newItemErr(ErrCodeInvalidField, "account must be 1 to %d bytes of valid UTF-8", maxAccountBytes)
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Zs, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "", "", "", newItemErr(ErrCodeInvalidField, "account must not contain whitespace or control characters")
		}
	}
	normAccount = strings.ToLower(s)
	if strings.ContainsRune(normAccount, '@') {
		email = domain.NormalizeEmail(normAccount)
		defaultDisplay = normAccount[:strings.IndexByte(normAccount, '@')]
	} else {
		email = domain.NormalizeEmail(normAccount + "@" + emailDomain)
		defaultDisplay = normAccount
	}
	if err := domain.ValidateEmail(email); err != nil {
		return "", "", "", newItemErr(ErrCodeInvalidField, "account does not form a valid email identifier")
	}
	return normAccount, email, truncateRunes(defaultDisplay, domain.MaxNameLen), nil
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func (s *Service) defaultTeam(ctx context.Context, src *compiledSource) (*domain.Team, error) {
	if src.cfg.DefaultTeamID > 0 {
		t, err := s.store.GetTeamByIDRaw(ctx, src.cfg.DefaultTeamID)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && t.DeletedAt != nil) {
			return nil, newItemErr(ErrCodeTeamNotFound, "default team %d not found", src.cfg.DefaultTeamID)
		}
		return t, err
	}
	t, err := s.store.GetTeamByCode(ctx, src.cfg.DefaultTeamCode)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, newItemErr(ErrCodeTeamNotFound, "default team %q not found", src.cfg.DefaultTeamCode)
	}
	return t, err
}

func (s *Service) ensureTeam(ctx context.Context, actor teamsvc.Actor, root *domain.Team, src *compiledSource, code, name, parentCode, status string) (*domain.Team, error) {
	code = strings.TrimSpace(code)
	if err := domain.ValidateNewTeamCode(code); err != nil {
		return nil, newItemErr(ErrCodeInvalidTeamCode, "invalid team code %q", code)
	}
	name = strings.TrimSpace(name)
	status, err := normalizeEntityStatus(status)
	if err != nil {
		return nil, err
	}
	parentCode = strings.TrimSpace(parentCode)

	existing, err := s.store.GetTeamByCode(ctx, code)
	switch {
	case err == nil:
		if name != "" {
			if err := domain.ValidateTeamName(name); err != nil {
				return nil, newItemErr(ErrCodeInvalidField, "team name must be 1 to %d characters", domain.MaxNameLen)
			}
			if existing.Name != name {
				if err := s.team.RenameTeam(ctx, actor, existing.ID, name); err != nil {
					return nil, mapTeamErr(err)
				}
				existing.Name = name
			}
		}
		if parentCode != "" {
			parent, perr := s.store.GetTeamByCode(ctx, parentCode)
			if errors.Is(perr, domain.ErrNotFound) {
				return nil, newItemErr(ErrCodeTeamNotFound, "parent team %q not found", parentCode)
			}
			if perr != nil {
				return nil, perr
			}
			if existing.ParentID == nil || *existing.ParentID != parent.ID {
				if err := s.team.MoveTeam(ctx, actor, existing.ID, parent.ID); err != nil {
					return nil, mapTeamErr(err)
				}
				existing.ParentID = &parent.ID
			}
		}
		if status != "" && existing.Status != status {
			if _, err := s.team.SetTeamStatus(ctx, actor, existing.ID, status); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return nil, mapTeamErr(err)
			}
			existing.Status = status
		}
		return existing, nil

	case errors.Is(err, domain.ErrNotFound):
		if name == "" {
			name = code
		}
		if err := domain.ValidateTeamName(name); err != nil {
			return nil, newItemErr(ErrCodeInvalidField, "team name must be 1 to %d characters", domain.MaxNameLen)
		}
		parentID := root.ID
		if src.cfg.DefaultParentID > 0 {
			parentID = src.cfg.DefaultParentID
		}
		if parentCode != "" {
			parent, perr := s.store.GetTeamByCode(ctx, parentCode)
			if errors.Is(perr, domain.ErrNotFound) {
				return nil, newItemErr(ErrCodeTeamNotFound, "parent team %q not found", parentCode)
			}
			if perr != nil {
				return nil, perr
			}
			parentID = parent.ID
		}
		created, cerr := s.team.CreateTeam(ctx, actor, parentID, code, name)
		if cerr != nil {
			return nil, mapTeamErr(cerr)
		}
		if src.cfg.GroupID > 0 && !s.isPublicGroup(src.cfg.GroupID) {
			if _, gerr := s.team.SetTeamGroups(ctx, actor, created.ID, []int64{src.cfg.GroupID}); gerr != nil && !errors.Is(gerr, teamsvc.ErrProjectionPending) {
				return nil, gerr
			}
		}
		if status == domain.StatusDisabled {
			if _, serr := s.team.SetTeamStatus(ctx, actor, created.ID, domain.StatusDisabled); serr != nil && !errors.Is(serr, teamsvc.ErrProjectionPending) {
				return nil, mapTeamErr(serr)
			}
			created.Status = domain.StatusDisabled
		}
		return created, nil

	default:
		return nil, err
	}
}

func (s *Service) isPublicGroup(groupID int64) bool {
	if s.publicGroup == nil {
		return false
	}
	pubID, _, known := s.publicGroup.PublicGroup()
	return known && pubID == groupID
}

func (s *Service) syncTeam(ctx context.Context, actor teamsvc.Actor, root *domain.Team, src *compiledSource, item TeamSyncItem) error {
	op, err := normalizeOp(item.Op)
	if err != nil {
		return err
	}
	code := strings.TrimSpace(item.Code)
	if err := domain.ValidateNewTeamCode(code); err != nil {
		return newItemErr(ErrCodeInvalidTeamCode, "invalid team code %q", code)
	}
	switch op {
	case OpUpsert:
		if strings.TrimSpace(item.Name) == "" {
			return newItemErr(ErrCodeInvalidField, "team name is required for upsert")
		}
		_, err := s.ensureTeam(ctx, actor, root, src, code, item.Name, item.ParentCode, item.Status)
		return err
	case OpDisable:
		t, err := s.store.GetTeamByCode(ctx, code)
		if errors.Is(err, domain.ErrNotFound) {
			return newItemErr(ErrCodeTeamNotFound, "team %q not found", code)
		}
		if err != nil {
			return err
		}
		if t.Status != domain.StatusDisabled {
			if _, err := s.team.SetTeamStatus(ctx, actor, t.ID, domain.StatusDisabled); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return mapTeamErr(err)
			}
		}
		return nil
	case OpDelete:
		t, err := s.store.GetTeamByCode(ctx, code)
		if errors.Is(err, domain.ErrNotFound) {
			return newItemErr(ErrCodeTeamNotFound, "team %q not found", code)
		}
		if err != nil {
			return err
		}
		_, derr := s.team.DeleteTeam(ctx, actor, t.ID)
		if derr == nil {
			return nil
		}
		var balanceHeld *teamsvc.BalanceHeldError
		if errors.Is(derr, domain.ErrHasMembers) || errors.Is(derr, domain.ErrHasChildren) || errors.As(derr, &balanceHeld) {
			if t.Status != domain.StatusDisabled {
				if _, serr := s.team.SetTeamStatus(ctx, actor, t.ID, domain.StatusDisabled); serr != nil && !errors.Is(serr, teamsvc.ErrProjectionPending) {
					return mapTeamErr(serr)
				}
			}
			return nil
		}
		return mapTeamErr(derr)
	default:
		return newItemErr(ErrCodeInvalidField, "unsupported op")
	}
}

func (s *Service) ensureMember(ctx context.Context, actor teamsvc.Actor, src *compiledSource, team *domain.Team, email, displayName, status string) (*domain.Member, *domain.User, bool, bool, error) {
	if err := domain.ValidateDisplayName(displayName); err != nil {
		return nil, nil, false, false, newItemErr(ErrCodeInvalidField, "display_name must be at most %d characters", domain.MaxNameLen)
	}
	user, err := s.store.GetUserByEmail(ctx, email)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, nil, false, false, err
	}

	var member *domain.Member
	fresh := false
	reactivated := false
	needsInitialMint := false
	tryRecoverConcurrentMember := func() bool {
		curUser := user
		if curUser == nil {
			u, uerr := s.store.GetUserByEmail(ctx, email)
			if uerr != nil {
				return false
			}
			curUser = u
		}
		recheck, merr := s.store.GetMemberByTeamUserRaw(ctx, team.ID, curUser.ID)
		if merr != nil || recheck == nil || recheck.Status == domain.StatusRemoved {
			return false
		}
		user = curUser
		member = recheck
		fresh = false
		reactivated = false
		needsInitialMint = false
		return true
	}

	if user == nil {
		res, cerr := s.team.CreateMember(ctx, actor, teamsvc.CreateMemberInput{
			TeamID:            team.ID,
			Email:             email,
			DisplayName:       displayName,
			Role:              domain.RoleTeamMember,
			AllowDisabledTeam: true,
		})
		if cerr != nil && (errors.Is(cerr, teamsvc.ErrCannotAddPerson) || errors.Is(cerr, domain.ErrInvalidState)) && tryRecoverConcurrentMember() {
			// Concurrent request created or reactivated this member first; adopt without double-minting.
		} else if (cerr != nil && !errors.Is(cerr, teamsvc.ErrProjectionPending)) || res == nil || res.Member.ID == 0 {
			if cerr == nil {
				cerr = errors.New("member creation returned empty result")
			}
			return nil, nil, false, false, mapMemberErr(cerr)
		} else {
			m := res.Member
			member = &m
			user = &domain.User{
				ID:          res.Person.ID,
				Email:       res.Person.Email,
				DisplayName: res.Person.DisplayName,
				Status:      res.Person.Status,
			}
			fresh = true
			needsInitialMint = true
		}
	} else {
		if displayName != "" && user.DisplayName != displayName {
			if uerr := s.store.SetUserDisplayName(ctx, user.ID, displayName); uerr != nil {
				return nil, nil, false, false, uerr
			}
			user.DisplayName = displayName
		}
		existing, merr := s.store.GetMemberByTeamUserRaw(ctx, team.ID, user.ID)
		switch {
		case merr == nil && existing.Status != domain.StatusRemoved:
			member = existing
		case merr == nil || errors.Is(merr, domain.ErrNotFound):
			res, cerr := s.team.CreateMember(ctx, actor, teamsvc.CreateMemberInput{
				TeamID:            team.ID,
				Email:             email,
				DisplayName:       displayName,
				Role:              domain.RoleTeamMember,
				AllowDisabledTeam: true,
			})
			if cerr != nil && (errors.Is(cerr, teamsvc.ErrCannotAddPerson) || errors.Is(cerr, domain.ErrInvalidState)) && tryRecoverConcurrentMember() {
				// Concurrent request created or reactivated this member first; adopt without double-minting.
			} else if (cerr != nil && !errors.Is(cerr, teamsvc.ErrProjectionPending)) || res == nil || res.Member.ID == 0 {
				if cerr == nil {
					cerr = errors.New("member creation returned empty result")
				}
				return nil, nil, false, false, mapMemberErr(cerr)
			} else {
				m := res.Member
				member = &m
				fresh = !res.Reactivated
				reactivated = res.Reactivated
				// teamsvc.RemoveMember reclaims 100% of a removed member's balance, so a
				// reactivated member always starts back at 0 and needs initial balance re-minted.
				needsInitialMint = true
			}
		default:
			return nil, nil, false, false, merr
		}
	}

	if needsInitialMint && src.initialBalance > 0 {
		mintIn := teamsvc.MintInput{
			MemberID: member.ID,
			Amount:   src.initialBalance,
			Notes:    initialMintNoteTag,
		}
		if s.admins != nil {
			if admin, aerr := s.admins.GetFirstAdmin(ctx); aerr == nil && admin != nil && admin.ID > 0 {
				if !reactivated {
					mintIn.IdempotencyKey = fmt.Sprintf("extsync-init-%d", member.ID)
				} else if !member.UpdatedAt.IsZero() {
					mintIn.IdempotencyKey = fmt.Sprintf("extsync-reactivate-%d-%d", member.ID, member.UpdatedAt.UnixNano())
				}
			}
		}
		if _, merr := s.team.Mint(ctx, actor, mintIn); merr != nil && !errors.Is(merr, teamsvc.ErrProjectionPending) {
			return nil, nil, false, false, fmt.Errorf("mint initial balance: %w", merr)
		}
	}

	if status == domain.StatusDisabled {
		if member.Status != domain.StatusDisabled {
			if err := s.team.SetMemberStatus(ctx, actor, member.ID, domain.StatusDisabled); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return nil, nil, false, false, mapMemberErr(err)
			}
			member.Status = domain.StatusDisabled
		}
	} else if status == domain.StatusActive {
		if user.Status == domain.StatusDisabled {
			if _, err := s.team.SetPersonStatus(ctx, actor, user.ID, domain.StatusActive); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return nil, nil, false, false, mapMemberErr(err)
			}
			user.Status = domain.StatusActive
		}
		if member.Status != domain.StatusActive {
			if err := s.team.SetMemberStatus(ctx, actor, member.ID, domain.StatusActive); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return nil, nil, false, false, mapMemberErr(err)
			}
			member.Status = domain.StatusActive
		}
	}
	return member, user, fresh, fresh || reactivated, nil
}

func (s *Service) syncUser(ctx context.Context, actor teamsvc.Actor, root *domain.Team, src *compiledSource, item UserSyncItem) (bool, error) {
	op, err := normalizeOp(item.Op)
	if err != nil {
		return false, err
	}
	_, email, defaultDisplay, err := normalizeAccount(item.Account, src.cfg.EmailDomain)
	if err != nil {
		return false, err
	}
	status, err := normalizeEntityStatus(item.Status)
	if err != nil {
		return false, err
	}
	teamCode := strings.TrimSpace(item.TeamCode)
	if teamCode != "" {
		if err := domain.ValidateNewTeamCode(teamCode); err != nil {
			return false, newItemErr(ErrCodeInvalidTeamCode, "invalid team code %q", teamCode)
		}
	}

	switch op {
	case OpUpsert:
		displayName := strings.TrimSpace(item.DisplayName)
		if displayName == "" {
			// Preserve an existing user's display name when omitted.
			if u, uerr := s.store.GetUserByEmail(ctx, email); errors.Is(uerr, domain.ErrNotFound) || (uerr == nil && u.DisplayName == "") {
				displayName = defaultDisplay
			}
		}
		var team *domain.Team
		if teamCode == "" {
			team, err = s.defaultTeam(ctx, src)
		} else {
			team, err = s.ensureTeam(ctx, actor, root, src, teamCode, item.TeamName, "", "")
		}
		if err != nil {
			return false, err
		}
		_, _, _, changed, err := s.ensureMember(ctx, actor, src, team, email, displayName, status)
		return changed, err

	case OpDisable:
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, domain.ErrNotFound) {
			return false, newItemErr(ErrCodeUserNotFound, "user %q not found", strings.ToLower(strings.TrimSpace(item.Account)))
		}
		if err != nil {
			return false, err
		}
		if teamCode == "" {
			if user.Status != domain.StatusDisabled {
				if _, err := s.team.SetPersonStatus(ctx, actor, user.ID, domain.StatusDisabled); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
					return false, mapMemberErr(err)
				}
			}
			return false, nil
		}
		team, err := s.store.GetTeamByCode(ctx, teamCode)
		if errors.Is(err, domain.ErrNotFound) {
			return false, newItemErr(ErrCodeTeamNotFound, "team %q not found", teamCode)
		}
		if err != nil {
			return false, err
		}
		member, err := s.store.GetMemberByTeamUserRaw(ctx, team.ID, user.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, newItemErr(ErrCodeUserNotFound, "user %q not in team %q", strings.ToLower(strings.TrimSpace(item.Account)), teamCode)
		}
		if err != nil {
			return false, err
		}
		if member.Status == domain.StatusRemoved {
			return false, newItemErr(ErrCodeMemberRemoved, "member is removed")
		}
		if member.Status != domain.StatusDisabled {
			if err := s.team.SetMemberStatus(ctx, actor, member.ID, domain.StatusDisabled); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
				return false, mapMemberErr(err)
			}
		}
		return false, nil

	case OpDelete:
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, domain.ErrNotFound) {
			return false, newItemErr(ErrCodeUserNotFound, "user %q not found", strings.ToLower(strings.TrimSpace(item.Account)))
		}
		if err != nil {
			return false, err
		}
		var team *domain.Team
		if teamCode == "" {
			team, err = s.defaultTeam(ctx, src)
		} else {
			team, err = s.store.GetTeamByCode(ctx, teamCode)
			if errors.Is(err, domain.ErrNotFound) {
				return false, newItemErr(ErrCodeTeamNotFound, "team %q not found", teamCode)
			}
		}
		if err != nil {
			return false, err
		}
		member, err := s.store.GetMemberByTeamUserRaw(ctx, team.ID, user.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, newItemErr(ErrCodeUserNotFound, "user %q not in team %q", strings.ToLower(strings.TrimSpace(item.Account)), team.Code)
		}
		if err != nil {
			return false, err
		}
		if member.Status == domain.StatusRemoved {
			return false, nil
		}
		if _, err := s.team.RemoveMember(ctx, actor, member.ID); err != nil && !errors.Is(err, teamsvc.ErrProjectionPending) {
			return false, mapMemberErr(err)
		}
		return true, nil

	default:
		return false, newItemErr(ErrCodeInvalidField, "unsupported op")
	}
}

func (s *Service) resolveKeyGroupID(src *compiledSource) (int64, error) {
	if src.cfg.GroupID > 0 {
		return src.cfg.GroupID, nil
	}
	if s.publicGroup != nil {
		if gid, _, known := s.publicGroup.PublicGroup(); known && gid > 0 {
			return gid, nil
		}
	}
	return 0, newItemErr(ErrCodeInternal, "no public gateway group available; publish a model or configure group_id")
}

func (s *Service) syncKey(ctx context.Context, actor teamsvc.Actor, root *domain.Team, src *compiledSource, item KeySyncItem) (string, bool, error) {
	op, err := normalizeOp(item.Op)
	if err != nil {
		return EncryptedKeyMask, false, err
	}
	plain, err := src.cipher.Decrypt(item.APIKey)
	if err != nil {
		return EncryptedKeyMask, false, newItemErr(ErrCodeKeyDecryptFailed, "api key decryption failed")
	}
	masked := MaskKey(plain)
	if !ValidPlainAPIKey(plain) {
		return masked, false, newItemErr(ErrCodeBadKeyFormat, "api key must be 16 to 128 bytes of [A-Za-z0-9_.-]")
	}

	switch op {
	case OpUpsert:
		normStatus, err := normalizeKeyStatus(item.Status)
		if err != nil {
			return masked, false, err
		}
		name := strings.TrimSpace(item.Name)
		if name != "" && (!utf8.ValidString(name) || utf8.RuneCountInString(name) > maxKeyNameRunes) {
			return masked, false, newItemErr(ErrCodeInvalidField, "key name must be 1 to %d characters", maxKeyNameRunes)
		}
		var appName *string
		if item.AppName != nil {
			normApp, aerr := teamsvc.NormalizeKeyAppName(*item.AppName)
			if aerr != nil {
				return masked, false, newItemErr(ErrCodeInvalidField, "invalid app_name")
			}
			appName = &normApp
		}

		existing, err := s.apiKeys.GetByKey(ctx, plain)
		switch {
		case err == nil:
			if err := s.verifyKeyOwnership(ctx, src, existing, item); err != nil {
				return masked, false, err
			}
			if name != "" && existing.Name != name && existing.Name != html.EscapeString(name) {
				n := name
				if _, uerr := s.apiKeys.Update(ctx, existing.ID, existing.UserID, service.UpdateAPIKeyRequest{Name: &n}); uerr != nil {
					return masked, false, uerr
				}
			}
			if appName != nil {
				if _, aerr := s.team.SetKeyApp(ctx, actor, existing.ID, *appName); aerr != nil {
					return masked, false, aerr
				}
			}
			if normStatus != "" && existing.Status != normStatus {
				if _, serr := s.team.SetKeyStatus(ctx, actor, existing.ID, normStatus); serr != nil {
					return masked, false, mapMemberErr(serr)
				}
			}
			return masked, false, nil

		case errors.Is(err, service.ErrAPIKeyNotFound):
			if item.User == nil || strings.TrimSpace(item.User.Account) == "" {
				return masked, false, newItemErr(ErrCodeInvalidField, "user.account is required when creating a new api key")
			}
			_, email, defaultDisplay, aerr := normalizeAccount(item.User.Account, src.cfg.EmailDomain)
			if aerr != nil {
				return masked, false, aerr
			}
			userStatus, serr := normalizeEntityStatus(item.User.Status)
			if serr != nil {
				return masked, false, serr
			}
			if name == "" && appName != nil && *appName != "" {
				name = *appName
			}
			if name == "" {
				return masked, false, newItemErr(ErrCodeInvalidField, "key name is required when creating a new api key")
			}

			var team *domain.Team
			if item.Team == nil || strings.TrimSpace(item.Team.Code) == "" {
				team, err = s.defaultTeam(ctx, src)
			} else {
				team, err = s.ensureTeam(ctx, actor, root, src, item.Team.Code, item.Team.Name, item.Team.ParentCode, item.Team.Status)
			}
			if err != nil {
				return masked, false, err
			}

			displayName := strings.TrimSpace(item.User.DisplayName)
			if displayName == "" {
				if u, uerr := s.store.GetUserByEmail(ctx, email); errors.Is(uerr, domain.ErrNotFound) || (uerr == nil && u.DisplayName == "") {
					displayName = defaultDisplay
				}
			}
			member, _, fresh, memberChanged, merr := s.ensureMember(ctx, actor, src, team, email, displayName, userStatus)
			if merr != nil {
				return masked, memberChanged, merr
			}
			groupID, gerr := s.resolveKeyGroupID(src)
			if gerr != nil {
				return masked, memberChanged, gerr
			}

			var view *teamsvc.KeyView
			var ierr error
			for attempt := 0; ; attempt++ {
				view, _, ierr = s.team.ImportKey(ctx, actor, teamsvc.ImportKeyInput{
					MemberID:      member.ID,
					Name:          name,
					Key:           plain,
					GroupID:       groupID,
					AllowDisabled: true,
				})
				if ierr == nil || !fresh || errors.Is(ierr, service.ErrAPIKeyExists) || attempt >= keyImportRetryMax || ctx.Err() != nil {
					break
				}
				timer := time.NewTimer(time.Duration(attempt+1) * s.retryWait)
				select {
				case <-ctx.Done():
					timer.Stop()
					ierr = ctx.Err()
				case <-timer.C:
				}
				if ctx.Err() != nil {
					break
				}
			}
			if ierr != nil {
				if errors.Is(ierr, service.ErrAPIKeyExists) {
					return masked, memberChanged, newItemErr(ErrCodeKeyOwnerConflict, "api key already belongs to another owner")
				}
				return masked, memberChanged, mapMemberErr(ierr)
			}
			if appName != nil && *appName != "" {
				if _, aerr := s.team.SetKeyApp(ctx, actor, view.ID, *appName); aerr != nil {
					return masked, true, aerr
				}
			}
			if normStatus == teamsvc.KeyStatusInactive {
				if _, serr := s.team.SetKeyStatus(ctx, actor, view.ID, teamsvc.KeyStatusInactive); serr != nil {
					return masked, true, mapMemberErr(serr)
				}
			}
			return masked, true, nil

		default:
			return masked, false, err
		}

	case OpDisable:
		existing, err := s.apiKeys.GetByKey(ctx, plain)
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			return masked, false, newItemErr(ErrCodeKeyNotFound, "api key not found")
		}
		if err != nil {
			return masked, false, err
		}
		if existing.Status != teamsvc.KeyStatusInactive {
			if _, err := s.team.SetKeyStatus(ctx, actor, existing.ID, teamsvc.KeyStatusInactive); err != nil {
				return masked, false, mapMemberErr(err)
			}
		}
		return masked, false, nil

	case OpDelete:
		existing, err := s.apiKeys.GetByKey(ctx, plain)
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			return masked, false, newItemErr(ErrCodeKeyNotFound, "api key not found")
		}
		if err != nil {
			return masked, false, err
		}
		if s.keyLocks != nil {
			if err := s.keyLocks.ClearKeyLock(ctx, existing.ID); err != nil {
				return masked, false, err
			}
		}
		if err := s.apiKeys.Delete(ctx, existing.ID, existing.UserID); err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				return masked, false, newItemErr(ErrCodeKeyNotFound, "api key not found")
			}
			return masked, false, err
		}
		return masked, true, nil

	default:
		return masked, false, newItemErr(ErrCodeInvalidField, "unsupported op")
	}
}

func (s *Service) verifyKeyOwnership(ctx context.Context, src *compiledSource, existing *service.APIKey, item KeySyncItem) error {
	wantUser := item.User != nil && strings.TrimSpace(item.User.Account) != ""
	wantTeam := item.Team != nil && strings.TrimSpace(item.Team.Code) != ""
	if !wantUser && !wantTeam {
		return nil
	}
	member, err := s.store.GetMemberByNativeUserIDRaw(ctx, existing.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return newItemErr(ErrCodeKeyOwnerConflict, "api key belongs to a non-team account")
	}
	if err != nil {
		return err
	}
	if wantUser {
		_, wantEmail, _, aerr := normalizeAccount(item.User.Account, src.cfg.EmailDomain)
		if aerr != nil {
			return aerr
		}
		owner, uerr := s.store.GetUserByIDRaw(ctx, member.GatexUserID)
		if uerr != nil {
			return uerr
		}
		if domain.NormalizeEmail(owner.Email) != wantEmail {
			return newItemErr(ErrCodeKeyOwnerConflict, "api key already belongs to another user; delete before reassigning")
		}
	}
	if wantTeam {
		wantTeamCode := strings.TrimSpace(item.Team.Code)
		if err := domain.ValidateNewTeamCode(wantTeamCode); err != nil {
			return newItemErr(ErrCodeInvalidTeamCode, "invalid team code %q", wantTeamCode)
		}
		team, terr := s.store.GetTeamByIDRaw(ctx, member.TeamID)
		if terr != nil {
			return terr
		}
		if team.Code != wantTeamCode {
			return newItemErr(ErrCodeKeyOwnerConflict, "api key already belongs to another team; delete before reassigning")
		}
	}
	return nil
}

func mapTeamErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrDepthExceeded):
		return newItemErr(ErrCodeTeamDepthExceeded, "team depth exceeds maximum (%d)", domain.MaxTeamDepth)
	case errors.Is(err, domain.ErrTeamDisabled):
		return newItemErr(ErrCodeTeamDisabled, "team or ancestor team is disabled")
	case errors.Is(err, domain.ErrInvalidTeamCode), errors.Is(err, domain.ErrReservedTeamCode):
		return newItemErr(ErrCodeInvalidTeamCode, "%s", describeErr(err))
	case errors.Is(err, domain.ErrInvalidName):
		return newItemErr(ErrCodeInvalidField, "%s", describeErr(err))
	default:
		return err
	}
}

func mapMemberErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrTeamDisabled):
		return newItemErr(ErrCodeTeamDisabled, "team or ancestor team is disabled")
	case errors.Is(err, domain.ErrInvalidState):
		if strings.Contains(strings.ToLower(err.Error()), "removed") {
			return newItemErr(ErrCodeMemberRemoved, "member is removed")
		}
		return newItemErr(ErrCodeInvalidField, "%s", describeErr(err))
	case errors.Is(err, domain.ErrInvalidName), errors.Is(err, domain.ErrInvalidEmail):
		return newItemErr(ErrCodeInvalidField, "%s", describeErr(err))
	default:
		return err
	}
}

var internalErrPrefixes = []string{"gatex: ", "teamsvc: ", "externalsync: ", "sub2api: "}

func describeErr(err error) string {
	msg := err.Error()
	if ae := new(infraerrors.ApplicationError); errors.As(err, &ae) && ae.Reason != "" {
		msg = ae.Reason + ": " + ae.Message
	}
	msg = strings.Join(strings.Fields(msg), " ")
	for {
		lower := strings.ToLower(msg)
		stripped := false
		for _, prefix := range internalErrPrefixes {
			if strings.HasPrefix(lower, prefix) {
				msg = strings.TrimSpace(msg[len(prefix):])
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	if utf8.RuneCountInString(msg) > 200 {
		msg = string([]rune(msg)[:200]) + "…"
	}
	return msg
}
