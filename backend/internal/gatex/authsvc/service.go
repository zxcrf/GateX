package authsvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// AuthAPI is the part of *service.AuthService used here.
type AuthAPI interface {
	GenerateTokenPair(ctx context.Context, user *service.User, familyID string) (*service.TokenPair, error)
	RevokeSessionFamily(ctx context.Context, familyID string) error
	RevokeAllUserSessions(ctx context.Context, userID int64) error
	HashPassword(password string) (string, error)
	CheckPassword(password, hashedPassword string) bool
}

// NativeUsers is the part of service.UserRepository used here (the repository
// itself satisfies it).
type NativeUsers interface {
	GetByID(ctx context.Context, id int64) (*service.User, error)
	Update(ctx context.Context, user *service.User, fields service.UserUpdateFields) error
}

// Settings is the part of *service.SettingService used here.
type Settings interface {
	IsBackendModeEnabled(ctx context.Context) bool
	IsSessionBindingEnabled(ctx context.Context) bool
}

// Totp is the part of *service.TotpService used here.
type Totp interface {
	IsTotpEnabledForUser(ctx context.Context, userID int64) (bool, error)
	VerifyCode(ctx context.Context, userID int64, code string) error
}

// RefreshTokens is the part of service.RefreshTokenCache used here.
type RefreshTokens interface {
	GetRefreshToken(ctx context.Context, tokenHash string) (*service.RefreshTokenData, error)
}

// Deps are the collaborators of Service. All are required.
type Deps struct {
	Store         *store.Store
	Sessions      *session.Store
	Redis         redis.Cmdable
	Auth          AuthAPI
	Users         NativeUsers
	Settings      Settings
	Totp          Totp
	RefreshTokens RefreshTokens
	// Throttle is optional; the zero value selects DefaultThrottle.
	Throttle ThrottleConfig
	// ChallengeDisabled turns the CAPTCHA step off: Login never returns
	// ErrChallengeRequired. The hard blocks, the per-email delay and the
	// in-flight cap still apply.
	ChallengeDisabled bool
	// Shared is the sign-in shared with AIStack. Optional: without it GateX
	// keeps sessions of its own (Sessions).
	Shared *sharedsession.Manager
}

// Service is the GateX authentication service.
type Service struct {
	Deps
	thr       throttle
	thrCfg    ThrottleConfig
	dummyHash string
}

const (
	minPasswordBytes = 8
	maxPasswordBytes = 72
	changePwMax      = 5
)

// New validates deps and prepares the constant-time dummy hash.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Sessions == nil || d.Redis == nil || d.Auth == nil || d.Users == nil ||
		d.Settings == nil || d.Totp == nil || d.RefreshTokens == nil {
		return nil, errors.New("authsvc: missing dependency")
	}
	cfg := d.Throttle
	if cfg == (ThrottleConfig{}) {
		cfg = DefaultThrottle
	}
	if cfg.ChallengeAfter == 0 {
		cfg.ChallengeAfter = DefaultThrottle.ChallengeAfter
	}
	if cfg.MaxInFlight == 0 {
		cfg.MaxInFlight = DefaultThrottle.MaxInFlight
	}
	if cfg.Window <= 0 || cfg.PerPair <= 0 || cfg.PerIP <= 0 || cfg.EmailDelayAfter <= 0 || cfg.EmailDelay <= 0 || cfg.ChallengeAfter <= 0 || cfg.MaxInFlight <= 0 {
		return nil, errors.New("authsvc: invalid throttle config")
	}
	noise, err := randHex(16)
	if err != nil {
		return nil, err
	}
	dummy, err := d.Auth.HashPassword("dummy-" + noise)
	if err != nil {
		return nil, fmt.Errorf("authsvc: dummy hash: %w", err)
	}
	return &Service{Deps: d, thr: throttle{rdb: d.Redis, window: cfg.Window}, thrCfg: cfg, dummyHash: dummy}, nil
}

func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("authsvc: random: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// PersonView is a GateX user without credentials.
type PersonView struct {
	ID                 int64      `json:"id"`
	Email              string     `json:"email"`
	DisplayName        string     `json:"display_name"`
	MustChangePassword bool       `json:"must_change_password"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
}

// TeamView is the team part of a membership.
type TeamView struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// MembershipView is one team the person can log into.
type MembershipView struct {
	MemberID     int64    `json:"member_id"`
	Role         string   `json:"role"`
	Status       string   `json:"status"`
	NativeUserID int64    `json:"native_user_id"`
	Team         TeamView `json:"team"`
}

func personView(u *domain.User) PersonView {
	return PersonView{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName,
		MustChangePassword: u.MustChangePassword, LastLoginAt: u.LastLoginAt}
}

func membershipView(d domain.MemberDetail) MembershipView {
	return MembershipView{MemberID: d.ID, Role: d.Role, Status: d.Status, NativeUserID: d.NativeUserID,
		Team: TeamView{ID: d.Team.ID, Code: d.Team.Code, Name: d.Team.Name, Path: d.Team.Path}}
}

func (s *Service) rawMemberships(ctx context.Context, personID int64) ([]domain.MemberDetail, error) {
	ds, err := s.Store.ListLiveMembershipsByUser(ctx, personID)
	if err != nil {
		return nil, fmt.Errorf("authsvc: list memberships: %w", err)
	}
	return ds, nil
}

// memberships lists the memberships a person may select (see selectable).
func (s *Service) memberships(ctx context.Context, personID int64) ([]MembershipView, error) {
	ds, err := s.rawMemberships(ctx, personID)
	if err != nil {
		return nil, err
	}
	out := make([]MembershipView, 0, len(ds))
	for _, d := range ds {
		ok, err := s.selectable(ctx, d.NativeUserID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, membershipView(d))
		}
	}
	return out, nil
}

// selectable reports whether a team login may mint a token for the upstream row.
// A row with upstream role admin is selectable only if it is the genuine
// platform-admin row: a promoted synthetic row would otherwise yield an
// admin-role token through GateX, which skips the upstream guard by design.
// Missing or inactive rows are not selectable either.
func (s *Service) selectable(ctx context.Context, nativeID int64) (bool, error) {
	u, err := s.Users.GetByID(ctx, nativeID)
	if errors.Is(err, service.ErrUserNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("authsvc: load native row: %w", err)
	}
	if !u.IsActive() {
		return false, nil
	}
	if u.Role != service.RoleAdmin {
		return true, nil
	}
	ok, err := IsPlatformAdminRow(ctx, s.Store, u)
	if err != nil {
		return false, fmt.Errorf("authsvc: classify native row: %w", err)
	}
	return ok, nil
}

// LoginInput is a login attempt. ClientIP feeds the throttle only; the session
// binding comes from the request context (service.WithSessionBinding).
type LoginInput struct {
	Email    string
	Password string
	ClientIP string
	// ChallengePassed is set by the HTTP layer after it verified a CAPTCHA for
	// this attempt. It only matters under ErrChallengeRequired pressure.
	ChallengePassed bool
	// TOTPCode: see loginTOTP (shared sign-in only).
	TOTPCode string
}

// LoginResult is a successful login. SessionToken is shown once.
type LoginResult struct {
	SessionToken string           `json:"session_token"`
	ExpiresAt    time.Time        `json:"expires_at"`
	User         PersonView       `json:"user"`
	Memberships  []MembershipView `json:"memberships"`
	// Shared is the sign-in to store in cookies (shared sign-in only).
	Shared *sharedsession.Tokens `json:"-"`
}

// Login authenticates a person. Wrong password, unknown email, disabled and
// soft-deleted people all return ErrInvalidCredentials after one bcrypt compare.
// in.ClientIP must be the trusted client address (see ErrClientIPRequired).
func (s *Service) Login(ctx context.Context, in LoginInput) (*LoginResult, error) {
	email := domain.NormalizeEmail(in.Email)
	ip, err := NormalizeClientIP(in.ClientIP)
	if err != nil {
		return nil, err
	}
	// Per-email pressure: a fixed delay for every attempt, so timing reveals
	// nothing about whether the attempt would have succeeded.
	n, err := s.thr.count(ctx, emailKey(email))
	if err != nil {
		return nil, err
	}
	if !s.ChallengeDisabled && n > s.thrCfg.ChallengeAfter && !in.ChallengePassed {
		return nil, ErrChallengeRequired
	}
	if n > s.thrCfg.EmailDelayAfter {
		release, ok, err := s.thr.acquire(ctx, inflightKey(email), s.thrCfg.MaxInFlight)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, tooManyAttempts(s.thrCfg.EmailDelay)
		}
		defer release()
		if err := sleepCtx(ctx, s.thrCfg.EmailDelay); err != nil {
			return nil, err
		}
	}
	limits := loginLimits(s.thrCfg, email, ip)
	wait, err := s.thr.blockedFor(ctx, limits)
	if err != nil {
		return nil, err
	}
	if wait > 0 {
		return nil, tooManyAttempts(wait)
	}

	user, err := s.Store.GetUserByEmail(ctx, email)
	hash := s.dummyHash
	switch {
	case err == nil:
		hash = user.PasswordHash
	case errors.Is(err, domain.ErrNotFound):
		user = nil
	default:
		return nil, fmt.Errorf("authsvc: load user: %w", err)
	}
	pw := in.Password
	if len(pw) > maxPasswordBytes {
		pw, hash, user = "x", s.dummyHash, nil // bcrypt rejects it anyway; keep the compare cost
	}
	ok := s.Auth.CheckPassword(pw, hash)
	if user == nil || !ok || user.Status != domain.StatusActive || user.DeletedAt != nil {
		if err := s.thr.fail(ctx, limits[0].key, limits[1].key, emailKey(email)); err != nil {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	}

	if s.Shared != nil {
		if err := s.loginTOTP(ctx, user.ID, in.TOTPCode); err != nil {
			return nil, err
		}
	}
	if err := s.Store.SetUserLastLogin(ctx, user.ID, time.Now()); err != nil {
		return nil, fmt.Errorf("authsvc: last login: %w", err)
	}
	ms, err := s.memberships(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if s.Shared != nil {
		t, err := s.Shared.Issue(ctx, user.ID)
		if errors.Is(err, sharedsession.ErrInvalid) { // disabled meanwhile
			return nil, ErrInvalidCredentials
		}
		if err != nil {
			return nil, err
		}
		s.thr.clear(ctx, limits[0].key)
		return &LoginResult{SessionToken: SharedSessionToken, ExpiresAt: t.RefreshExpiresAt, User: personView(user), Memberships: ms, Shared: t}, nil
	}
	// The epoch is derived from the hash that was just verified, so a password
	// change that lands after this point leaves the new session stale and
	// Authenticate rejects it.
	token, sess, err := s.Sessions.Create(ctx, user.ID, service.SessionBindingFromContext(ctx).Hash(), PasswordEpoch(user.PasswordHash))
	if err != nil {
		return nil, err
	}
	s.thr.clear(ctx, limits[0].key)
	return &LoginResult{SessionToken: token, ExpiresAt: sess.ExpiresAt, User: personView(user), Memberships: ms}, nil
}

// LoginPressure reports the per-email failure state, for the HTTP layer to
// decide on a CAPTCHA.
func (s *Service) LoginPressure(ctx context.Context, email string) (Pressure, error) {
	n, err := s.thr.count(ctx, emailKey(domain.NormalizeEmail(email)))
	if err != nil {
		return Pressure{}, err
	}
	return Pressure{EmailFailures: n, Delayed: n > s.thrCfg.EmailDelayAfter, ChallengeRequired: !s.ChallengeDisabled && n > s.thrCfg.ChallengeAfter}, nil
}

// PasswordEpoch fingerprints a GateX password hash. A session records it at
// login and is rejected by Authenticate once the person's hash no longer
// matches.
func PasswordEpoch(passwordHash string) string {
	h := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(h[:16])
}

// Principal is an authenticated GateX session.
type Principal struct {
	Session *session.Session
	Person  PersonView
	user    *domain.User
}

// Authenticate resolves a session credential to its live person. A session whose
// person was disabled or deleted, or whose binding no longer matches, is revoked
// (with its upstream families) and reported as ErrSessionInvalid.
func (s *Service) Authenticate(ctx context.Context, token string) (*Principal, error) {
	if s.Shared != nil {
		return s.authenticateShared(ctx, token)
	}
	sess, err := s.Sessions.Get(ctx, token)
	if errors.Is(err, session.ErrNotFound) {
		return nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, err
	}
	user, err := s.Store.GetUserByIDRaw(ctx, sess.GatexUserID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("authsvc: load person: %w", err)
	}
	if err != nil || user.DeletedAt != nil || user.Status != domain.StatusActive ||
		sess.Epoch != PasswordEpoch(user.PasswordHash) || s.bindingMismatch(ctx, sess) {
		if rerr := s.revokeSession(ctx, token); rerr != nil {
			slog.Error("gatex revoke of invalid session failed", "session", sess.ID, "error", rerr)
		}
		return nil, ErrSessionInvalid
	}
	return &Principal{Session: sess, Person: personView(user), user: user}, nil
}

func (s *Service) bindingMismatch(ctx context.Context, sess *session.Session) bool {
	if sess.BindingHash == "" || !s.Settings.IsSessionBindingEnabled(ctx) {
		return false
	}
	cur := service.SessionBindingFromContext(ctx).Hash()
	return cur != "" && cur != sess.BindingHash
}

// Memberships lists the live teams of the session's person.
func (s *Service) Memberships(ctx context.Context, token string) ([]MembershipView, error) {
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return nil, err
	}
	return s.memberships(ctx, p.Person.ID)
}

// Me returns the session's person.
func (s *Service) Me(ctx context.Context, token string) (*PersonView, error) {
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return nil, err
	}
	return &p.Person, nil
}

// UpdateMe changes the person's display name.
func (s *Service) UpdateMe(ctx context.Context, token, displayName string) (*PersonView, error) {
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := domain.ValidateDisplayName(displayName); err != nil {
		return nil, err
	}
	if err := s.Store.SetUserDisplayName(ctx, p.Person.ID, displayName); err != nil {
		return nil, fmt.Errorf("authsvc: update display name: %w", err)
	}
	v := p.Person
	v.DisplayName = displayName
	return &v, nil
}

// Logout revokes the session and every upstream family minted through it.
// Unknown or already revoked sessions succeed. If an upstream revocation fails
// the session is kept and the error returned, so the call can be retried.
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.revokeSession(ctx, token)
}

func (s *Service) revokeSession(ctx context.Context, token string) error {
	sess, err := s.Sessions.Get(ctx, token)
	if errors.Is(err, session.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.revokeFamilies(ctx, sess.Families); err != nil {
		return err
	}
	late, err := s.Sessions.Revoke(ctx, token)
	if err != nil {
		return err
	}
	return s.revokeFamilies(ctx, late) // families recorded after the first read
}

func (s *Service) revokeFamilies(ctx context.Context, fams []string) error {
	var errs []error
	for _, f := range fams {
		if err := s.Auth.RevokeSessionFamily(ctx, f); err != nil {
			errs = append(errs, fmt.Errorf("authsvc: revoke family: %w", err))
		}
	}
	return errors.Join(errs...)
}

// ForceLogoutResult reports what ForceLogout could not do.
type ForceLogoutResult struct {
	// AdminRowUntouched is true when the person holds a genuine platform-admin
	// upstream row: its hash is not rotated, so access tokens already issued
	// for it stay valid until they expire (its refresh tokens are revoked).
	AdminRowUntouched bool
}

// ForceLogout ends everything a person has: all GateX sessions and their
// upstream families, every refresh token of the person's upstream rows, and,
// for every row that is not a genuine platform-admin row, the row's password
// hash is rotated to a fresh unusable one so already issued access tokens stop
// validating at once. Platform-admin rows are never rotated (see
// ForceLogoutResult). Call it after disabling a person and after an admin
// password reset. The caller (HTTP/team service) must authorise the actor.
func (s *Service) ForceLogout(ctx context.Context, gatexUserID int64) (ForceLogoutResult, error) {
	var res ForceLogoutResult
	fams, err := s.Sessions.RevokeUser(ctx, gatexUserID, "")
	if err != nil {
		return res, err
	}
	errs := []error{s.revokeFamilies(ctx, fams)}
	if s.Shared != nil {
		errs = append(errs, s.Shared.RevokeUser(ctx, gatexUserID))
	}
	ms, err := s.Store.ListMembersByUser(ctx, gatexUserID, store.AllStatuses)
	if err != nil {
		return res, errors.Join(append(errs, fmt.Errorf("authsvc: list members: %w", err))...)
	}
	for _, m := range ms {
		admin, err := s.killNativeRow(ctx, m.NativeUserID)
		res.AdminRowUntouched = res.AdminRowUntouched || admin
		errs = append(errs, err)
	}
	return res, errors.Join(errs...)
}

// HoldsPlatformAdminRow reports whether the person has a genuine platform-admin
// upstream row. The team service must refuse to disable such a person (409):
// the row keeps working upstream, so a disable would be a half state. Demoting a
// platform admin is out of MVP scope.
func (s *Service) HoldsPlatformAdminRow(ctx context.Context, gatexUserID int64) (bool, error) {
	rows, err := s.platformAdminRows(ctx, gatexUserID)
	return len(rows) > 0, err
}

// IsPlatformAdminRow is the package predicate bound to this service's store.
func (s *Service) IsPlatformAdminRow(ctx context.Context, native *service.User) (bool, error) {
	return IsPlatformAdminRow(ctx, s.Store, native)
}

func (s *Service) platformAdminRows(ctx context.Context, gatexUserID int64) ([]*service.User, error) {
	ms, err := s.Store.ListMembersByUser(ctx, gatexUserID, store.AllStatuses)
	if err != nil {
		return nil, fmt.Errorf("authsvc: list members: %w", err)
	}
	var rows []*service.User
	for _, m := range ms {
		u, err := s.Users.GetByID(ctx, m.NativeUserID)
		if errors.Is(err, service.ErrUserNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("authsvc: load native row: %w", err)
		}
		ok, err := IsPlatformAdminRow(ctx, s.Store, u)
		if err != nil {
			return nil, fmt.Errorf("authsvc: classify native row: %w", err)
		}
		if ok {
			rows = append(rows, u)
		}
	}
	return rows, nil
}

// killNativeRow revokes the row's refresh tokens and rotates its hash unless it
// is a platform-admin row (reported as adminRow).
func (s *Service) killNativeRow(ctx context.Context, nativeID int64) (adminRow bool, err error) {
	u, err := s.Users.GetByID(ctx, nativeID)
	if errors.Is(err, service.ErrUserNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("authsvc: load native row: %w", err)
	}
	adminRow, err = IsPlatformAdminRow(ctx, s.Store, u)
	if err != nil {
		return false, fmt.Errorf("authsvc: classify native row: %w", err)
	}
	var errs []error
	if !adminRow {
		if h, herr := s.unusableHash(); herr != nil {
			errs = append(errs, herr)
		} else {
			u.PasswordHash = h
			if uerr := s.Users.Update(ctx, u, service.UserUpdateFields{PasswordHash: true}); uerr != nil {
				errs = append(errs, fmt.Errorf("authsvc: rotate native hash: %w", uerr))
			}
		}
	}
	if err := s.Auth.RevokeAllUserSessions(ctx, nativeID); err != nil {
		errs = append(errs, fmt.Errorf("authsvc: revoke native sessions: %w", err))
	}
	return adminRow, errors.Join(errs...)
}

// unusableHash returns a bcrypt hash of 32 random bytes that nobody knows.
func (s *Service) unusableHash() (string, error) {
	noise, err := randHex(32)
	if err != nil {
		return "", err
	}
	h, err := s.Auth.HashPassword(noise)
	if err != nil {
		return "", fmt.Errorf("authsvc: hash: %w", err)
	}
	return h, nil
}
