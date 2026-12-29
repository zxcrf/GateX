package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Accounts is the part of upstream's admin service (service.AdminService) the
// providers use.
type Accounts interface {
	CreateAccount(ctx context.Context, input *service.CreateAccountInput) (*service.Account, error)
	UpdateAccount(ctx context.Context, id int64, input *service.UpdateAccountInput) (*service.Account, error)
	GetAccount(ctx context.Context, id int64) (*service.Account, error)
	GetAccountsByIDs(ctx context.Context, ids []int64) ([]*service.Account, error)
	ListAccountsForSchedulerScoreFilter(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) ([]service.Account, error)
	DeleteAccount(ctx context.Context, id int64) error
	ClearAccountError(ctx context.Context, id int64) (*service.Account, error)
	SetAccountSchedulable(ctx context.Context, id int64, schedulable bool) (*service.Account, error)
}

// Drafts creates catalog drafts (catalog.Service).
type Drafts interface {
	Create(ctx context.Context, actorMemberID int64, in catalog.CreateInput) (*catalog.Detail, error)
}

// Catalog is the model catalog's publication as the providers see it
// (catalog.LockPublish and catalog.PublishedCodesOnAccount).
type Catalog interface {
	// WithPublishLock runs fn in a transaction that holds the publication
	// lock: no reconciliation runs while fn does. The transaction commits when
	// fn returns nil and rolls back otherwise.
	WithPublishLock(ctx context.Context, fn func(tx *sql.Tx) error) error
	// PublishedCodesOnAccount is code -> upstream model of every catalog code
	// published or queued for publication with the account as a source, read
	// through q (the lock's transaction, or the database).
	PublishedCodesOnAccount(ctx context.Context, q catalog.Querier, accountID int64) (map[string]string, error)
}

// RecoveryCacheCleaner clears Redis and in-process scheduling caches after
// Recover clears the account's database state (service.RateLimitService).
type RecoveryCacheCleaner interface {
	GatexClearRecoveredCaches(ctx context.Context, accountID int64)
}

// Service onboards and edits providers.
type Service struct {
	db              *sql.DB
	accounts        Accounts
	drafts          Drafts
	catalog         Catalog
	fetcher         ModelFetcher
	recoveryCleaner RecoveryCacheCleaner
	log             *slog.Logger
	hookMu          sync.RWMutex
	onChange        []func(context.Context)
}

// SetRecoveryCacheCleaner installs the cache cleaner run after Recover.
func (s *Service) SetRecoveryCacheCleaner(c RecoveryCacheCleaner) {
	s.recoveryCleaner = c
}

// SetChangeHook installs the hook run after provider creation, update, or
// recovery (nil removes it). It runs synchronously, detached from the request.
func (s *Service) SetChangeHook(fn func(context.Context)) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if fn == nil {
		s.onChange = nil
		return
	}
	s.onChange = []func(context.Context){fn}
}

// AddChangeHook registers an additional change hook without clearing existing ones.
func (s *Service) AddChangeHook(fn func(context.Context)) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.onChange = append(s.onChange, fn)
}

func (s *Service) notifyChange(ctx context.Context) {
	s.hookMu.RLock()
	hooks := make([]func(context.Context), len(s.onChange))
	copy(hooks, s.onChange)
	s.hookMu.RUnlock()
	if len(hooks) == 0 {
		return
	}
	detached := context.WithoutCancel(ctx)
	for _, fn := range hooks {
		if fn != nil {
			fn(detached)
		}
	}
}

// New builds the service. drafts may be nil (CreateDrafts then fails each
// draft); cat may be nil (no catalog: nothing is published, and an edit runs
// in a plain transaction).
func New(db *sql.DB, accounts Accounts, drafts Drafts, cat Catalog, log *slog.Logger) (*Service, error) {
	if db == nil || accounts == nil {
		return nil, errors.New("gatex providers: missing dependency")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: db, accounts: accounts, drafts: drafts, catalog: cat, log: log}, nil
}

// inTx runs fn in a transaction holding the publication lock (a plain
// transaction without a catalog).
func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if s.catalog != nil {
		return s.catalog.WithPublishLock(ctx, fn)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex providers: begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("gatex providers: commit: %w", err)
	}
	return nil
}

// published reads the account's published codes through q (none without a
// catalog).
func (s *Service) published(ctx context.Context, q catalog.Querier, accountID int64) (map[string]string, error) {
	if s.catalog == nil {
		return map[string]string{}, nil
	}
	codes, err := s.catalog.PublishedCodesOnAccount(ctx, q, accountID)
	if err != nil {
		return nil, fmt.Errorf("gatex providers: read published codes: %w", err)
	}
	if codes == nil {
		codes = map[string]string{}
	}
	return codes, nil
}

// Provider is an upstream account with its GateX metadata.
type Provider struct {
	Account *service.Account
	Row     *Row
	Kind    string
	Models  []Model
	// Published: the catalog codes published from the account (code -> upstream).
	// They cannot be removed nor sent elsewhere by an edit.
	Published map[string]string
	// Protocol is the OpenAI protocol ("" off openai).
	Protocol string
	// FillMissingUser: Chat Completions requests without a user message are
	// sent with an empty one (CreateInput.FillMissingUser).
	FillMissingUser bool
	// ReasoningMappings maps upstream chat model IDs to per-condition outbound
	// reasoning parameter rewrite rules.
	ReasoningMappings map[string]reasoning.Config
}

// Version is the provider's edit version: an edit sends it back and fails
// with ErrChanged when it is stale.
func (p *Provider) Version() string { return versionOf(p.Row.UpdatedAt) }

func versionOf(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// NeedsRecovery: the account is in error (a failed connection test leaves it
// so for good) or in a temporary state (rate limit, overload, temporary pause,
// a model rate limit) that Recover clears now. A manual pause (schedulable
// off) is not: the list's schedulable switch undoes it. A disabled account
// never needs recovery.
func (p *Provider) NeedsRecovery() bool { return needsRecovery(p.Account, time.Now()) }

// isDisabled: switched off upstream (inactive; anything but active or error).
func isDisabled(a *service.Account) bool {
	return a.Status != service.StatusActive && a.Status != service.StatusError
}

func later(t *time.Time, now time.Time) bool { return t != nil && t.After(now) }

func needsRecovery(a *service.Account, now time.Time) bool {
	if a == nil || isDisabled(a) {
		return false
	}
	if a.Status == service.StatusError || later(a.RateLimitResetAt, now) || later(a.OverloadUntil, now) || later(a.TempUnschedulableUntil, now) {
		return true
	}
	limits, _ := a.Extra["model_rate_limits"].(map[string]any)
	for _, v := range limits {
		m, _ := v.(map[string]any)
		raw, _ := m["rate_limit_reset_at"].(string)
		if t, err := time.Parse(time.RFC3339, raw); err == nil && t.After(now) {
			return true
		}
	}
	return false
}

func providerOf(a *service.Account, row *Row, published map[string]string) *Provider {
	p := &Provider{Account: a, Row: row, Kind: row.Kind, Published: published, Protocol: protocolOf(a.Platform, a.Credentials, a.Extra),
		FillMissingUser: fillMissingUserOf(a.Extra), ReasoningMappings: reasoningMappingsOf(a.Extra)}
	if p.Published == nil {
		p.Published = map[string]string{}
	}
	p.Models = modelsOf(row, a.Credentials)
	return p
}

/* ---------------- rows ---------------- */

const rowCols = `account_id, kind, vendor, vendor_name, models, metrics_url, region, performance_tier, ttft_p99_threshold_ms, max_data_level, created_at, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanRow(r scanner) (*Row, error) {
	var row Row
	var models []byte
	if err := r.Scan(&row.AccountID, &row.Kind, &row.Vendor, &row.VendorName, &models, &row.MetricsURL,
		&row.Region, &row.PerformanceTier, &row.TTFTP99ThresholdMs, &row.MaxDataLevel,
		&row.CreatedAt, &row.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(models, &row.Models); err != nil {
		// The migration's CHECK keeps the shape; a row that still fails to
		// decode is a fault, not "no managed models" (an edit would then
		// silently let go of every managed key).
		return nil, fmt.Errorf("gatex providers: account %d: models: %w", row.AccountID, err)
	}
	return &row, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// row reads an account's provider row (ErrNotFound without one: the account
// is not a provider). forUpdate locks it for the rest of q's transaction.
func (s *Service) row(ctx context.Context, q rowQuerier, accountID int64, forUpdate bool) (*Row, error) {
	query := `SELECT ` + rowCols + ` FROM gatex_providers WHERE account_id = $1`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	row, err := scanRow(q.QueryRowContext(ctx, query, accountID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex providers: read row: %w", err)
	}
	return row, nil
}

// rows reads the rows of the given accounts (all rows when ids is nil).
func (s *Service) rows(ctx context.Context, ids []int64) (map[int64]*Row, error) {
	q := `SELECT ` + rowCols + ` FROM gatex_providers`
	var args []any
	if ids != nil {
		if len(ids) == 0 {
			return map[int64]*Row{}, nil
		}
		q += ` WHERE account_id = ANY($1)`
		args = append(args, pq.Array(ids))
	}
	rs, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("gatex providers: read rows: %w", err)
	}
	defer func() { _ = rs.Close() }()
	out := map[int64]*Row{}
	for rs.Next() {
		row, err := scanRow(rs)
		if err != nil {
			return nil, fmt.Errorf("gatex providers: read rows: %w", err)
		}
		out[row.AccountID] = row
	}
	return out, rs.Err()
}

func (s *Service) account(ctx context.Context, id int64) (*service.Account, error) {
	a, err := s.accounts.GetAccount(ctx, id)
	if err != nil {
		if errors.Is(err, service.ErrAccountNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if a == nil {
		return nil, ErrNotFound
	}
	return a, nil
}

/* ---------------- reads ---------------- */

// Get returns one provider (ErrNotFound for an account without a row).
func (s *Service) Get(ctx context.Context, id int64) (*Provider, error) {
	row, err := s.row(ctx, s.db, id, false)
	if err != nil {
		return nil, err
	}
	a, err := s.account(ctx, id)
	if err != nil {
		return nil, err
	}
	pub, err := s.published(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	return providerOf(a, row, pub), nil
}

// ListFilter narrows List. Platform, Type, Status, Search and GroupID have
// upstream's account list semantics (Status includes the runtime states
// rate_limited, temp_unschedulable and unschedulable; GroupID
// service.AccountListGroupUngrouped = no group). Kind is a provider kind.
type ListFilter struct {
	Kind     string
	Platform string
	Type     string
	Status   string
	Search   string
	GroupID  int64
	// SortBy: name (default), status, priority, last_used_at or created_at.
	SortBy   string
	SortDesc bool
}

// SortKeys are the accepted ListFilter.SortBy values.
var SortKeys = []string{"name", "status", "priority", "last_used_at", "created_at"}

// List returns one page of providers. Upstream's filter selects the accounts
// (all of them: a GateX installation has tens, not thousands); accounts
// without a provider row are left out, and the kind filter, the sort and the
// page are applied here. The published codes are read for the page (the edit
// form locks them).
func (s *Service) List(ctx context.Context, f ListFilter, limit, offset int) ([]*Provider, int, error) {
	if f.Kind != "" && f.Kind != KindSelfHosted && f.Kind != KindVendor {
		return nil, 0, invalid("kind", "self_hosted or vendor")
	}
	if f.SortBy == "" {
		f.SortBy = "name"
	}
	if !contains(SortKeys, f.SortBy) {
		return nil, 0, invalid("sort_by", "unknown sort key")
	}
	accs, err := s.accounts.ListAccountsForSchedulerScoreFilter(ctx, f.Platform, f.Type, f.Status, f.Search, f.GroupID, "")
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.rows(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	all := make([]*Provider, 0, len(accs))
	for i := range accs {
		row := rows[accs[i].ID]
		if row == nil || (f.Kind != "" && row.Kind != f.Kind) {
			continue
		}
		all = append(all, providerOf(&accs[i], row, nil))
	}
	sortProviders(all, f.SortBy, f.SortDesc)
	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if limit <= 0 || end > total {
		end = total
	}
	page := all[offset:end]
	for _, p := range page {
		if p.Published, err = s.published(ctx, s.db, p.Account.ID); err != nil {
			return nil, 0, err
		}
	}
	return page, total, nil
}

func sortProviders(ps []*Provider, by string, desc bool) {
	less := func(a, b *service.Account) int {
		switch by {
		case "status":
			return strings.Compare(a.Status, b.Status)
		case "priority":
			return a.Priority - b.Priority
		case "last_used_at":
			return compareTime(a.LastUsedAt, b.LastUsedAt)
		case "created_at":
			return a.CreatedAt.Compare(b.CreatedAt)
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}
	sort.SliceStable(ps, func(i, j int) bool {
		c := less(ps[i].Account, ps[j].Account)
		if c == 0 {
			return ps[i].Account.ID < ps[j].Account.ID
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
}

// compareTime orders nil (never) first.
func compareTime(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
}

/* ---------------- writes ---------------- */

const defaultConcurrency = 3
const defaultPriority = 1

// Create onboards an account: upstream's account with no group, then its
// provider row in the same call. When the row cannot be stored the account is
// deleted again. No lock: nothing is published from an account that does not
// exist yet, and until its row exists it is no provider and no catalog source.
//
// The catalog drafts (CreateDrafts) are made afterwards, one per model; a
// draft that fails (its code is taken, say) does not undo the account.
func (s *Service) Create(ctx context.Context, actorMemberID int64, in CreateInput) (*Provider, []DraftResult, error) {
	mode, err := in.normalize()
	if err != nil {
		return nil, nil, err
	}
	creds := map[string]any{"base_url": in.BaseURL, "model_mapping": mergeMapping(nil, nil, in.Models)}
	if in.APIKey != "" {
		creds["api_key"] = in.APIKey
	}
	if mode != "" {
		creds["account_mode"] = mode
	}
	var extra map[string]any
	proto := in.OpenAIProtocol
	if in.Platform == service.PlatformOpenAI {
		if proto == "" {
			proto = defaultProtocol(in.BaseURL)
		}
		withProtocolCreds(creds, proto)
		extra = openAIExtra(nil, proto, in.BaseURL)
		withFillMissingUser(extra, proto, in.FillMissingUser)
	}
	if len(in.ReasoningMappings) > 0 {
		if extra == nil {
			extra = map[string]any{}
		}
		if err := withReasoningMappings(extra, in.Platform, proto, in.ReasoningMappings); err != nil {
			return nil, nil, invalid("reasoning_mappings", err.Error())
		}
	}
	input := &service.CreateAccountInput{Name: in.Name, Platform: in.Platform, Type: service.AccountTypeAPIKey,
		Credentials: creds, Extra: extra, Concurrency: defaultConcurrency, Priority: defaultPriority,
		LoadFactor: in.Schedule.LoadFactor, SkipDefaultGroupBind: true}
	if in.Schedule.Concurrency != nil {
		input.Concurrency = *in.Schedule.Concurrency
	}
	if in.Schedule.Priority != nil {
		input.Priority = *in.Schedule.Priority
	}
	if input.LoadFactor != nil && *input.LoadFactor == 0 {
		input.LoadFactor = nil
	}
	if in.Schedule.ProxyID != nil && *in.Schedule.ProxyID > 0 {
		input.ProxyID = in.Schedule.ProxyID
	}
	acc, err := s.create(ctx, actorMemberID, input, in)
	if err != nil {
		return nil, nil, err
	}
	var drafts []DraftResult
	if in.CreateDrafts {
		drafts = s.createDrafts(ctx, actorMemberID, acc.ID, in)
	}
	s.notifyChange(ctx)
	p, err := s.Get(ctx, acc.ID)
	if err != nil {
		return nil, nil, err
	}
	return p, drafts, nil
}

// create writes the account and its row.
func (s *Service) create(ctx context.Context, actorMemberID int64, input *service.CreateAccountInput, in CreateInput) (*service.Account, error) {
	acc, err := s.accounts.CreateAccount(ctx, input)
	if err != nil {
		return nil, err
	}
	row := &Row{
		AccountID:          acc.ID,
		Kind:               in.Kind,
		Vendor:             in.Vendor,
		VendorName:         in.VendorName,
		Models:             metasOf(in.Models),
		MetricsURL:         in.MetricsURL,
		Region:             in.Region,
		PerformanceTier:    in.PerformanceTier,
		TTFTP99ThresholdMs: in.TTFTP99ThresholdMs,
		MaxDataLevel:       in.MaxDataLevel,
	}
	if err := s.insertRow(ctx, row, actorMemberID); err != nil {
		// Detached: the request may be gone, the orphan must not stay.
		if derr := s.accounts.DeleteAccount(context.WithoutCancel(ctx), acc.ID); derr != nil {
			s.log.Error("gatex providers: created account left without its provider row", "account_id", acc.ID, "error", err, "delete_error", derr)
			return nil, fmt.Errorf("%w (account %d): %v", ErrCreateIncomplete, acc.ID, err)
		}
		return nil, err
	}
	return acc, nil
}

func (s *Service) createDrafts(ctx context.Context, actorMemberID, accountID int64, in CreateInput) []DraftResult {
	out := make([]DraftResult, 0, len(in.Models))
	for _, m := range in.Models {
		r := DraftResult{Code: m.Code}
		if s.drafts == nil {
			r.Err = errors.New("gatex providers: the catalog is not available")
			out = append(out, r)
			continue
		}
		display := m.Code
		if in.Kind == KindSelfHosted {
			display = in.Name
		}
		d, err := s.drafts.Create(ctx, actorMemberID, catalog.CreateInput{Code: m.Code, Platform: in.Platform,
			Version: catalog.VersionInput{DisplayName: display, Vendor: in.VendorName, ModelType: m.ModelType, ContextWindow: m.ContextWindow},
			Sources: []catalog.SourceInput{{AccountID: accountID, UpstreamModel: m.Upstream, Enabled: true}}})
		if err != nil {
			r.Err = err
		} else {
			r.ModelID = d.ID
		}
		out = append(out, r)
	}
	return out
}

func (s *Service) insertRow(ctx context.Context, row *Row, actorMemberID int64) error {
	models, err := json.Marshal(row.Models)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO gatex_providers (
  account_id, kind, vendor, vendor_name, models, metrics_url,
  region, performance_tier, ttft_p99_threshold_ms, max_data_level,
  created_by_member_id, updated_by_member_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)`,
		row.AccountID, row.Kind, row.Vendor, row.VendorName, models, row.MetricsURL,
		row.Region, row.PerformanceTier, row.TTFTP99ThresholdMs, row.MaxDataLevel,
		nullable(actorMemberID)); err != nil {
		return fmt.Errorf("gatex providers: store row: %w", err)
	}
	return nil
}

// credsWithoutSecrets copies credentials without the sensitive keys: upstream
// keeps a stored secret the update does not carry (MergePreservingSensitiveCreds),
// so a write that has no new key never sends one.
func credsWithoutSecrets(creds map[string]any) map[string]any {
	out := make(map[string]any, len(creds)+3)
	for k, v := range creds {
		out[k] = v
	}
	for _, k := range service.SensitiveCredentialKeys {
		delete(out, k)
	}
	return out
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// undo restores what upd changed on the account (before is the account as it
// was) after the provider row could not follow. A secret is sent back only if
// upd replaced it. When the undo fails too, the error is ErrEditIncomplete.
func (s *Service) undo(ctx context.Context, before *service.Account, upd *service.UpdateAccountInput, cause error) error {
	back := &service.UpdateAccountInput{SkipMixedChannelCheck: true}
	if upd.Name != "" {
		back.Name = before.Name
	}
	if upd.Credentials != nil {
		back.Credentials = copyMap(before.Credentials)
		if _, replaced := upd.Credentials["api_key"]; !replaced {
			back.Credentials = credsWithoutSecrets(before.Credentials)
		}
	}
	if upd.Extra != nil {
		back.Extra = copyMap(before.Extra)
	}
	if upd.ProxyID != nil {
		v := int64(0)
		if before.ProxyID != nil {
			v = *before.ProxyID
		}
		back.ProxyID = &v
	}
	if upd.Priority != nil {
		v := before.Priority
		back.Priority = &v
	}
	if upd.Concurrency != nil {
		v := before.Concurrency
		back.Concurrency = &v
	}
	if upd.LoadFactor != nil {
		v := 0
		if before.LoadFactor != nil {
			v = *before.LoadFactor
		}
		back.LoadFactor = &v
	}
	if _, err := s.accounts.UpdateAccount(context.WithoutCancel(ctx), before.ID, back); err != nil {
		s.log.Error("gatex providers: account changed but its provider row was not, and the change could not be undone",
			"account_id", before.ID, "error", cause, "undo_error", err)
		return fmt.Errorf("%w (account %d): %v", ErrEditIncomplete, before.ID, cause)
	}
	return cause
}

func scheduleInput(sc Schedule) *service.UpdateAccountInput {
	return &service.UpdateAccountInput{Priority: sc.Priority, Concurrency: sc.Concurrency, LoadFactor: sc.LoadFactor, ProxyID: sc.ProxyID}
}

// Update edits a provider; the platform and the kind never change. A
// scheduling-only edit (Credentials false) writes the account alone.
//
// A full edit runs in a transaction holding the publication lock (inTx). In
// it: the row, locked, must still have the version read (ErrChanged); the
// published codes are read (ErrCodePublished when the edit would remove one
// or change its upstream model); the account is written upstream, then the
// row. When the row cannot be written or the transaction cannot commit, the
// account write is undone.
func hasRoutingUpdate(in UpdateInput) bool {
	return in.Region != nil || in.PerformanceTier != nil || in.TTFTP99ThresholdMs != nil || in.MaxDataLevel != nil
}

func hasScheduleUpdate(sc Schedule) bool {
	return sc.Priority != nil || sc.Concurrency != nil || sc.LoadFactor != nil || sc.ProxyID != nil
}

func mergeRoutingAttrs(row *Row, in UpdateInput) (region, tier string, ttftMs, dataLevel int) {
	region, tier, ttftMs, dataLevel = row.Region, row.PerformanceTier, row.TTFTP99ThresholdMs, row.MaxDataLevel
	if region == "" {
		region = RegionInternal
	}
	if tier == "" {
		tier = TierNormal
	}
	if in.Region != nil {
		region = strings.TrimSpace(*in.Region)
	}
	if in.PerformanceTier != nil {
		tier = strings.TrimSpace(*in.PerformanceTier)
	}
	if in.TTFTP99ThresholdMs != nil {
		ttftMs = *in.TTFTP99ThresholdMs
	}
	if in.MaxDataLevel != nil {
		dataLevel = *in.MaxDataLevel
	}
	return region, tier, ttftMs, dataLevel
}

func (s *Service) Update(ctx context.Context, actorMemberID, id int64, in UpdateInput) (*Provider, error) {
	if err := validSchedule(in.Schedule); err != nil {
		return nil, err
	}
	if !in.Credentials {
		row, err := s.row(ctx, s.db, id, false)
		if err != nil {
			return nil, err
		}
		if _, err := s.account(ctx, id); err != nil {
			return nil, err
		}
		routingUpdate := hasRoutingUpdate(in)
		var region, tier string
		var ttftMs, dataLevel int
		if routingUpdate {
			region, tier, ttftMs, dataLevel = mergeRoutingAttrs(row, in)
			if err := validRoutingAttrs(region, tier, ttftMs, dataLevel); err != nil {
				return nil, err
			}
		}
		if hasScheduleUpdate(in.Schedule) || !routingUpdate {
			if _, err := s.accounts.UpdateAccount(ctx, id, scheduleInput(in.Schedule)); err != nil {
				return nil, err
			}
		}
		if routingUpdate {
			if err := s.updateRoutingAttrs(ctx, id, actorMemberID, region, tier, ttftMs, dataLevel); err != nil {
				return nil, err
			}
		}
		s.notifyChange(ctx)
		return s.Get(ctx, id)
	}
	version, err := parseVersion(in.Version)
	if err != nil {
		return nil, err
	}
	// written is the account as it was and the write made, once made; undone
	// says the write was already undone inside the transaction.
	var before *service.Account
	var written *service.UpdateAccountInput
	undone := false
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		row, err := s.row(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !row.UpdatedAt.Equal(version) {
			return ErrChanged
		}
		acc, err := s.account(ctx, id)
		if err != nil {
			return err
		}
		upd, ci, err := s.edit(ctx, tx, acc, row, in)
		if err != nil {
			return err
		}
		if _, err := s.accounts.UpdateAccount(ctx, id, upd); err != nil {
			return err
		}
		before, written = acc, upd
		if err := s.updateRow(ctx, tx, id, version, actorMemberID, ci); err != nil {
			undone = true
			return s.undo(ctx, acc, upd, err)
		}
		return nil
	})
	if err != nil {
		if written != nil && !undone {
			// The account was written but the row did not commit.
			return nil, s.undo(ctx, before, written, err)
		}
		return nil, err
	}
	s.notifyChange(ctx)
	return s.Get(ctx, id)
}

// edit validates a full edit of acc against its row and the published codes
// (read through q) and builds the account write.
func (s *Service) edit(ctx context.Context, q catalog.Querier, acc *service.Account, row *Row, in UpdateInput) (*service.UpdateAccountInput, CreateInput, error) {
	mode := strings.TrimSpace(in.AccountMode)
	if mode == "" {
		mode = acc.GetCredential("account_mode") // the stored mode stays
	}
	region, tier, ttftMs, dataLevel := mergeRoutingAttrs(row, in)
	fill := fillMissingUserOf(acc.Extra) // the stored switch stays
	if in.FillMissingUser != nil {
		fill = *in.FillMissingUser
	}
	proto := strings.TrimSpace(in.OpenAIProtocol)
	if acc.Platform == service.PlatformOpenAI && proto == "" {
		proto = protocolOf(acc.Platform, acc.Credentials, acc.Extra)
	}
	var mappings map[string]reasoning.Config
	if in.ReasoningMappings != nil {
		mappings = *in.ReasoningMappings
	} else if acc.Platform != service.PlatformOpenAI || proto != ProtocolPassthrough {
		mappings = filterReasoningMappingsToChatModels(reasoningMappingsOf(acc.Extra), in.Models)
	}
	ci := CreateInput{Kind: row.Kind, Name: in.Name, Platform: acc.Platform, AccountMode: mode, OpenAIProtocol: proto,
		FillMissingUser: fill, ReasoningMappings: mappings, Vendor: in.Vendor, VendorName: in.VendorName, BaseURL: in.BaseURL, APIKey: in.APIKey, MetricsURL: in.MetricsURL,
		Region: region, PerformanceTier: tier, TTFTP99ThresholdMs: ttftMs, MaxDataLevel: dataLevel,
		Models: in.Models, Schedule: in.Schedule}
	if strings.TrimSpace(ci.APIKey) == "" {
		ci.APIKey = "kept" // validated as present; the stored key is kept below
	}
	mode, err := ci.normalize()
	if err != nil {
		return nil, ci, err
	}
	pub, err := s.published(ctx, q, acc.ID)
	if err != nil {
		return nil, ci, err
	}
	if codes := publishedConflicts(pub, mappingOf(acc.Credentials), row.Models, ci.Models); len(codes) > 0 {
		return nil, ci, &PublishedError{Codes: codes}
	}

	creds := credsWithoutSecrets(acc.Credentials)
	current, _ := acc.Credentials["model_mapping"].(map[string]any)
	creds["model_mapping"] = mergeMapping(current, row.Models, ci.Models)
	creds["base_url"] = ci.BaseURL
	if key := strings.TrimSpace(in.APIKey); key != "" {
		creds["api_key"] = key
	}
	if mode != "" {
		creds["account_mode"] = mode
	}
	upd := scheduleInput(in.Schedule)
	upd.Name = ci.Name
	upd.Credentials = creds
	next := copyMap(acc.Extra)
	if acc.Platform == service.PlatformOpenAI {
		withProtocolCreds(creds, proto)
		next = openAIExtra(next, proto, ci.BaseURL)
		withFillMissingUser(next, proto, ci.FillMissingUser)
	}
	if err := withReasoningMappings(next, acc.Platform, proto, ci.ReasoningMappings); err != nil {
		return nil, ci, invalid("reasoning_mappings", err.Error())
	}
	if (len(acc.Extra) > 0 || len(next) > 0) && !reflect.DeepEqual(next, acc.Extra) {
		upd.Extra = next
	}
	return upd, ci, nil
}

// parseVersion reads an edit's version; a full edit needs one.
func parseVersion(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, invalid("version", "required: the provider's version as read")
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, invalid("version", "the provider's version as read")
	}
	return t, nil
}

func (s *Service) updateRoutingAttrs(ctx context.Context, id, actorMemberID int64, region, tier string, ttftMs, dataLevel int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE gatex_providers SET region = $2, performance_tier = $3,
  ttft_p99_threshold_ms = $4, max_data_level = $5,
  updated_by_member_id = $6, updated_at = GREATEST(NOW(), updated_at + INTERVAL '1 microsecond')
WHERE account_id = $1`,
		id, region, tier, ttftMs, dataLevel, nullable(actorMemberID))
	if err != nil {
		return fmt.Errorf("gatex providers: store routing attrs: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// updateRow writes the edited row in tx if its version is still the one read;
// the new version is always later than the old one.
func (s *Service) updateRow(ctx context.Context, tx *sql.Tx, id int64, version time.Time, actorMemberID int64, ci CreateInput) error {
	models, err := json.Marshal(metasOf(ci.Models))
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE gatex_providers SET vendor = $2, vendor_name = $3, models = $4, metrics_url = $5,
  region = $6, performance_tier = $7, ttft_p99_threshold_ms = $8, max_data_level = $9,
  updated_by_member_id = $10, updated_at = GREATEST(NOW(), updated_at + INTERVAL '1 microsecond')
WHERE account_id = $1 AND updated_at = $11`,
		id, ci.Vendor, ci.VendorName, models, ci.MetricsURL,
		ci.Region, ci.PerformanceTier, ci.TTFTP99ThresholdMs, ci.MaxDataLevel,
		nullable(actorMemberID), version)
	if err != nil {
		return fmt.Errorf("gatex providers: store row: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrChanged
	}
	return nil
}

// Recover clears a provider's error or temporary state (upstream's
// ClearAccountError: error, rate limits, overload, temporary pause) and, when
// it was in error (which also switched scheduling off), switches scheduling
// back on. A disabled account is refused (ErrDisabled); an account with
// nothing to recover is returned unchanged (a manual pause stays).
func (s *Service) Recover(ctx context.Context, id int64) (*Provider, error) {
	if _, err := s.row(ctx, s.db, id, false); err != nil {
		return nil, err
	}
	a, err := s.account(ctx, id)
	if err != nil {
		return nil, err
	}
	if isDisabled(a) {
		return nil, ErrDisabled
	}
	if !needsRecovery(a, time.Now()) {
		return s.Get(ctx, id)
	}
	if _, err := s.accounts.ClearAccountError(ctx, id); err != nil {
		return nil, err
	}
	if a.Status == service.StatusError && !a.Schedulable {
		if _, err := s.accounts.SetAccountSchedulable(ctx, id, true); err != nil {
			return nil, err
		}
	}
	if s.recoveryCleaner != nil {
		s.recoveryCleaner.GatexClearRecoveredCaches(ctx, id)
	}
	s.notifyChange(ctx)
	return s.Get(ctx, id)
}

func nullable(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}
