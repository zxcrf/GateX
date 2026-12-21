package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Accounts reads upstream accounts; service.AdminService satisfies it. The
// catalog never writes through it.
type Accounts interface {
	GetAccountsByIDs(ctx context.Context, ids []int64) ([]*service.Account, error)
	ListAccountsForSchedulerScoreFilter(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) ([]service.Account, error)
}

// Service is the catalog. Every method is for the platform administrator; the
// HTTP layer enforces that.
type Service struct {
	db       *sql.DB
	accounts Accounts
	// up writes the public gateway (nil: publication unavailable, ErrNoUpstream).
	up                    Upstream
	log                   *slog.Logger
	reconMu               sync.Mutex
	hookMu                sync.RWMutex
	onChange              []func(context.Context)
	fallbackCheck         atomic.Pointer[func(context.Context, int64, []int64) error]
	overflowFallbackCheck atomic.Pointer[func(context.Context) (bool, error)]
}

// SetChangeHook replaces the change hooks with fn (nil removes all hooks).
// Hooks run synchronously, detached from the request.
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

// SetFallbackCheck registers an optional validator invoked during publishable
// when the model defines enabled fallback accounts.
func (s *Service) SetFallbackCheck(fn func(ctx context.Context, modelID int64, fallbackAccountIDs []int64) error) {
	if fn == nil {
		s.fallbackCheck.Store(nil)
		return
	}
	s.fallbackCheck.Store(&fn)
}

// SetOverflowFallbackChecker registers an optional predicate reporting whether
// any enabled QoS queue configures overflow_mode = 'fallback'.
func (s *Service) SetOverflowFallbackChecker(fn func(ctx context.Context) (bool, error)) {
	if fn == nil {
		s.overflowFallbackCheck.Store(nil)
		return
	}
	s.overflowFallbackCheck.Store(&fn)
}

func (s *Service) checkOverflowFallbackSources(ctx context.Context, accs *accountSet, srcs []SourceInput) error {
	fn := s.overflowFallbackCheck.Load()
	if fn == nil {
		return nil
	}
	var unlimitedFB bool
	for _, x := range srcs {
		if x.Enabled && normalizeSourceRole(x.SourceRole) == RoleFallback {
			acc := accs.byID[x.AccountID]
			if acc == nil || acc.Concurrency <= 0 {
				unlimitedFB = true
				break
			}
		}
	}
	if !unlimitedFB {
		return nil
	}
	hasQueue, err := (*fn)(ctx)
	if err != nil {
		return err
	}
	if hasQueue {
		return invalid("sources", "fallback_concurrency_required")
	}
	return nil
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

// New builds the service. up may be nil (publication then answers
// ErrNoUpstream); log nil means slog.Default().
func New(db *sql.DB, accounts Accounts, up Upstream, log *slog.Logger) (*Service, error) {
	if db == nil || accounts == nil {
		return nil, errors.New("gatex catalog: missing dependency")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: db, accounts: accounts, up: up, log: log}, nil
}

/* ---------------- reads ---------------- */

const modelCols = `m.id, m.code, m.platform, m.status, m.access, m.draft_version_id, m.published_version_id,
  m.last_publish_error, m.row_version, m.created_at, m.updated_at, m.pending_action, m.pending_version_id, m.published_at,
  m.capped_cm, m.qos_mode, m.qos_override_enabled`

const versionCols = `v.id, v.model_id, v.version_no, v.display_name, v.vendor, v.model_type, v.context_window,
  v.description, v.billing_mode, v.prices, v.frozen_at, v.created_at, v.updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanModel(r scanner, m *Model) error {
	var draft, pub, pv sql.NullInt64
	var action sql.NullString
	var at sql.NullTime
	if err := r.Scan(&m.ID, &m.Code, &m.Platform, &m.Status, &m.Access, &draft, &pub,
		&m.LastPublishError, &m.RowVersion, &m.CreatedAt, &m.UpdatedAt, &action, &pv, &at,
		&m.CappedCM, &m.QoSMode, &m.QoSOverrideEnabled); err != nil {
		return err
	}
	if m.QoSMode == "" {
		m.QoSMode = QoSModeInherit
	}
	m.DraftVersionID = nullID(draft)
	m.PublishedVersionID = nullID(pub)
	m.PendingAction = action.String
	m.PendingVersionID = nullID(pv)
	if at.Valid {
		t := at.Time
		m.PublishedAt = &t
	}
	return nil
}

func scanVersion(r scanner, v *Version) error {
	var prices []byte
	var frozen sql.NullTime
	if err := r.Scan(&v.ID, &v.ModelID, &v.No, &v.DisplayName, &v.Vendor, &v.ModelType, &v.ContextWindow,
		&v.Description, &v.BillingMode, &prices, &frozen, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return err
	}
	if frozen.Valid {
		t := frozen.Time
		v.FrozenAt = &t
	}
	if err := json.Unmarshal(prices, &v.Prices); err != nil {
		return fmt.Errorf("gatex catalog: version %d prices: %w", v.ID, err)
	}
	return nil
}

func nullID(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// shownVersion is the version a list row shows: the published one, else the draft.
func shownVersion(m *Model) *int64 {
	if m.PublishedVersionID != nil {
		return m.PublishedVersionID
	}
	return m.DraftVersionID
}

// PendingDraft reports a draft that differs from the published version. Writes
// drop a draft whose content returns to the published one, so a separate
// draft version always is a real difference.
func PendingDraft(m *Model) bool {
	return m.DraftVersionID != nil && m.PublishedVersionID != nil && *m.DraftVersionID != *m.PublishedVersionID
}

// Deletable reports a model Delete accepts: one that is not served and has no
// intent left to apply, i.e. a never-published draft or a delisted model.
func Deletable(m *Model) bool {
	if m.PendingAction != "" {
		return false
	}
	return (m.Status == StatusDraft && m.PublishedVersionID == nil) || m.Status == StatusDelisted
}

// List returns one page of catalog rows (standard models and aliases, or one
// kind), newest change first, and the total.
func (s *Service) List(ctx context.Context, f ListFilter, pg Page) ([]ListItem, int, error) {
	f.Search = strings.TrimSpace(f.Search)
	if f.Platform != "" {
		if err := validPlatform(f.Platform); err != nil {
			return nil, 0, err
		}
	}
	if f.Status != "" && !validStatus(f.Status) {
		return nil, 0, invalid("status", "unknown status")
	}
	if f.Kind != "" && f.Kind != KindStandard && f.Kind != KindAlias {
		return nil, 0, invalid("kind", "must be standard or alias")
	}
	if pg.Limit <= 0 {
		pg.Limit = 20
	}
	var parts []string
	if f.Kind != KindAlias {
		parts = append(parts, `SELECT 's' AS kind, m.id, m.updated_at
FROM gatex_models m LEFT JOIN gatex_model_versions v ON v.id = COALESCE(m.published_version_id, m.draft_version_id)
WHERE ($1 = '' OR m.platform = $1) AND ($2 = '' OR m.status = $2)
  AND ($3 = '' OR m.code ILIKE $3 ESCAPE '\' OR v.display_name ILIKE $3 ESCAPE '\' OR v.vendor ILIKE $3 ESCAPE '\')`)
	}
	if f.Kind != KindStandard {
		parts = append(parts, `SELECT 'a' AS kind, a.id, a.updated_at
FROM gatex_model_aliases a JOIN gatex_models m ON m.id = a.model_id
WHERE ($1 = '' OR m.platform = $1) AND ($2 = '' OR m.status = $2)
  AND ($3 = '' OR a.alias ILIKE $3 ESCAPE '\' OR m.code ILIKE $3 ESCAPE '\')`)
	}
	rowsSQL := strings.Join(parts, "\nUNION ALL\n")
	like := ""
	if f.Search != "" {
		like = "%" + escapeLike(f.Search) + "%"
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+rowsSQL+`) r`, f.Platform, f.Status, like).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("gatex catalog: count: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT kind, id FROM (`+rowsSQL+`) r
ORDER BY updated_at DESC, id DESC, kind LIMIT $4 OFFSET $5`, f.Platform, f.Status, like, pg.Limit, pg.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("gatex catalog: list: %w", err)
	}
	type ref struct {
		kind string
		id   int64
	}
	var refs []ref
	var mids, aids []int64
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.kind, &r.id); err != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("gatex catalog: list scan: %w", err)
		}
		refs = append(refs, r)
		if r.kind == "a" {
			aids = append(aids, r.id)
		} else {
			mids = append(mids, r.id)
		}
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, 0, err
	}
	models, err := s.listModels(ctx, mids)
	if err != nil {
		return nil, 0, err
	}
	aliases := map[int64]*Alias{}
	if len(aids) > 0 {
		as, err := loadAliases(ctx, s.db, `a.id = ANY($1)`, pq.Array(aids))
		if err != nil {
			return nil, 0, err
		}
		for i := range as {
			aliases[as[i].ID] = &as[i]
		}
	}
	items := make([]ListItem, 0, len(refs))
	for _, r := range refs {
		switch {
		case r.kind == "a" && aliases[r.id] != nil:
			items = append(items, ListItem{Alias: aliases[r.id]})
		case r.kind == "s" && models[r.id] != nil:
			items = append(items, *models[r.id])
		}
	}
	return items, total, nil
}

// Platforms returns the platform of each model code or alias found in the
// catalog. Unknown codes are absent from the map.
func (s *Service) Platforms(ctx context.Context, codes []string) (map[string]string, error) {
	out := map[string]string{}
	if len(codes) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT m.code, m.platform FROM gatex_models m WHERE m.code = ANY($1)
UNION ALL
SELECT a.alias, m.platform FROM gatex_model_aliases a JOIN gatex_models m ON m.id = a.model_id WHERE a.alias = ANY($1)`, pq.Array(codes))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: platforms: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var code, platform string
		if err := rows.Scan(&code, &platform); err != nil {
			return nil, fmt.Errorf("gatex catalog: platforms scan: %w", err)
		}
		out[code] = platform
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gatex catalog: platforms: %w", err)
	}
	return out, nil
}

// HasPlatform reports whether the catalog contains any model of platform.
func (s *Service) HasPlatform(ctx context.Context, platform string) (bool, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gatex_models WHERE platform = $1)`, platform).Scan(&exists); err != nil {
		return false, fmt.Errorf("gatex catalog: has platform: %w", err)
	}
	return exists, nil
}

// listModels reads the list rows of models by id: the shown version with its
// sources, the grant count and the aliases.
func (s *Service) listModels(ctx context.Context, ids []int64) (map[int64]*ListItem, error) {
	out := map[int64]*ListItem{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+modelCols+` FROM gatex_models m WHERE m.id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: list: %w", err)
	}
	for rows.Next() {
		it := &ListItem{}
		if err := scanModel(rows, &it.Model); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("gatex catalog: list scan: %w", err)
		}
		it.PendingDraft = PendingDraft(&it.Model)
		out[it.ID] = it
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	vids := make([]int64, 0, len(out))
	for _, it := range out {
		if v := shownVersion(&it.Model); v != nil {
			vids = append(vids, *v)
		}
	}
	versions, err := loadVersions(ctx, s.db, vids)
	if err != nil {
		return nil, err
	}
	if err := s.decorate(ctx, versions); err != nil {
		return nil, err
	}
	counts, err := s.grantCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	fallbacks, err := s.loadFallbackModels(ctx, s.db, ids)
	if err != nil {
		return nil, err
	}
	names, err := aliasNames(ctx, s.db, ids)
	if err != nil {
		return nil, err
	}
	for id, it := range out {
		it.GrantCount = counts[id]
		it.FallbackModels = fallbacks[id]
		it.Aliases = names[id]
		if v := shownVersion(&it.Model); v != nil {
			it.Version = versions[*v]
		}
		computeCapacity(&it.Model, it.Version)
	}
	return out, nil
}

// Get returns a model with its draft and published versions.
func (s *Service) Get(ctx context.Context, id int64) (*Detail, error) {
	var d Detail
	err := scanModel(s.db.QueryRowContext(ctx, `SELECT `+modelCols+` FROM gatex_models m WHERE m.id = $1`, id), &d.Model)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrModelNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: get: %w", err)
	}
	var ids []int64
	if d.DraftVersionID != nil {
		ids = append(ids, *d.DraftVersionID)
	}
	if d.PublishedVersionID != nil {
		ids = append(ids, *d.PublishedVersionID)
	}
	versions, err := loadVersions(ctx, s.db, ids)
	if err != nil {
		return nil, err
	}
	if err := s.decorate(ctx, versions); err != nil {
		return nil, err
	}
	if d.DraftVersionID != nil {
		d.Draft = versions[*d.DraftVersionID]
	}
	if d.PublishedVersionID != nil {
		d.Published = versions[*d.PublishedVersionID]
	}
	counts, err := s.grantCounts(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	fallbacks, err := s.loadFallbackModels(ctx, s.db, []int64{id})
	if err != nil {
		return nil, err
	}
	d.GrantCount = counts[id]
	d.FallbackModels = fallbacks[id]
	capVer := d.Published
	if capVer == nil {
		capVer = d.Draft
	}
	computeCapacity(&d.Model, capVer)
	names, err := aliasNames(ctx, s.db, []int64{id})
	if err != nil {
		return nil, err
	}
	d.Aliases = names[id]
	return &d, nil
}

// loadFallbackModels loads configured cross-model fallback targets ordered by priority.
func (s *Service) loadFallbackModels(ctx context.Context, q querier, modelIDs []int64) (map[int64][]FallbackModelRef, error) {
	out := make(map[int64][]FallbackModelRef, len(modelIDs))
	if len(modelIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT f.model_id, f.fallback_model_id, m.code, COALESCE(v.display_name, m.code), m.platform, m.status, f.priority
FROM gatex_model_fallback_models f
JOIN gatex_models m ON m.id = f.fallback_model_id
LEFT JOIN gatex_model_versions v ON v.id = COALESCE(m.published_version_id, m.draft_version_id)
WHERE f.model_id = ANY($1)
ORDER BY f.model_id, f.priority ASC, f.fallback_model_id ASC`, pq.Array(modelIDs))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: fallback models: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var mid int64
		var ref FallbackModelRef
		if err := rows.Scan(&mid, &ref.ModelID, &ref.Code, &ref.DisplayName, &ref.Platform, &ref.Status, &ref.Priority); err != nil {
			return nil, fmt.Errorf("gatex catalog: scan fallback model: %w", err)
		}
		out[mid] = append(out[mid], ref)
	}
	return out, rows.Err()
}

// computeCapacity computes PrimaryCM (sum of finite concurrency across enabled
// healthy primary sources) and Passthrough (true only when CappedCM == 0 and
// at least one enabled healthy primary source has unlimited concurrency).
func computeCapacity(m *Model, v *Version) {
	if m == nil {
		return
	}
	sum := 0
	hasUnlimited := false
	if v != nil {
		for _, src := range v.Sources {
			if !src.Enabled || normalizeSourceRole(src.SourceRole) != RolePrimary {
				continue
			}
			if src.Health != "" && src.Health != HealthHealthy {
				continue
			}
			if src.Concurrency > 0 {
				sum += src.Concurrency
			} else {
				hasUnlimited = true
			}
		}
	}
	m.PrimaryCM = sum
	m.Passthrough = m.CappedCM == 0 && hasUnlimited
}

// grantCounts reads how many member grants each model holds.
func (s *Service) grantCounts(ctx context.Context, ids []int64) (map[int64]int, error) {
	out := map[int64]int{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT model_id, COUNT(*) FROM gatex_model_grants WHERE model_id = ANY($1) GROUP BY model_id`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: grant counts: %w", err)
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[id] = n
	}
	return out, firstErr(rows.Err(), rows.Close())
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// loadVersions reads versions and their sources by id (without the account view).
func loadVersions(ctx context.Context, q querier, ids []int64) (map[int64]*Version, error) {
	out := make(map[int64]*Version, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT `+versionCols+` FROM gatex_model_versions v WHERE v.id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: versions: %w", err)
	}
	for rows.Next() {
		v := &Version{}
		if err := scanVersion(rows, v); err != nil {
			_ = rows.Close()
			return nil, err
		}
		v.Sources = []Source{}
		out[v.ID] = v
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = q.QueryContext(ctx, `SELECT version_id, account_id, upstream_model, enabled, source_role, fallback_priority, created_at
FROM gatex_model_sources WHERE version_id = ANY($1)
ORDER BY version_id, CASE WHEN source_role = 'fallback' THEN 1 ELSE 0 END, fallback_priority, id`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: sources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var vid int64
		var src Source
		if err := rows.Scan(&vid, &src.AccountID, &src.UpstreamModel, &src.Enabled, &src.SourceRole, &src.FallbackPriority, &src.CreatedAt); err != nil {
			return nil, err
		}
		src.SourceRole = normalizeSourceRole(src.SourceRole)
		if v := out[vid]; v != nil {
			v.Sources = append(v.Sources, src)
		}
	}
	return out, rows.Err()
}

func loadVersion(ctx context.Context, q querier, id int64) (*Version, error) {
	vs, err := loadVersions(ctx, q, []int64{id})
	if err != nil {
		return nil, err
	}
	v := vs[id]
	if v == nil {
		return nil, fmt.Errorf("gatex catalog: version %d not found", id)
	}
	return v, nil
}

// decorate fills the account view and health of every source (one upstream read).
func (s *Service) decorate(ctx context.Context, versions map[int64]*Version) error {
	seen := map[int64]bool{}
	var ids []int64
	for _, v := range versions {
		for _, src := range v.Sources {
			if !seen[src.AccountID] {
				seen[src.AccountID] = true
				ids = append(ids, src.AccountID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	accs, err := s.accounts.GetAccountsByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("gatex catalog: read accounts: %w", err)
	}
	byID := make(map[int64]*service.Account, len(accs))
	for _, a := range accs {
		if a != nil {
			byID[a.ID] = a
		}
	}
	for _, v := range versions {
		for i := range v.Sources {
			src := &v.Sources[i]
			a := byID[src.AccountID]
			src.Health = HealthOfSource(a, src.UpstreamModel)
			if a != nil {
				src.AccountName, src.AccountPlatform, src.AccountStatus, src.Concurrency = a.Name, a.Platform, a.Status, a.Concurrency
			}
		}
	}
	return nil
}

// HealthOf derives a source's health from its account (nil = gone).
func HealthOf(a *service.Account) string {
	switch {
	case a == nil:
		return HealthMissing
	case a.Status == service.StatusError:
		return HealthError
	case a.Status != service.StatusActive:
		return HealthDisabled
	case !a.IsSchedulable():
		return HealthUnschedulable
	}
	return HealthHealthy
}

// HealthOfSource derives a source's health from its account and upstream_model,
// marking accounts with an active model-scoped rate limit as unschedulable.
func HealthOfSource(a *service.Account, upstreamModel string) string {
	h := HealthOf(a)
	if h != HealthHealthy {
		return h
	}
	if m := strings.TrimSpace(upstreamModel); m != "" && !a.IsSchedulableForModel(m) {
		return HealthUnschedulable
	}
	return HealthHealthy
}

// Candidates lists the model provider accounts (API key, with a
// gatex_providers row) of one platform with the concrete keys of their model
// mapping. Wildcard keys are left out: a source names one model.
func (s *Service) Candidates(ctx context.Context, platform string) ([]Candidate, error) {
	if platform == "" {
		return nil, invalid("platform", "required")
	}
	if err := validPlatform(platform); err != nil {
		return nil, err
	}
	accs, err := s.accounts.ListAccountsForSchedulerScoreFilter(ctx, platform, service.AccountTypeAPIKey, "", "", 0, "")
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: list accounts: %w", err)
	}
	ids := make([]int64, 0, len(accs))
	for i := range accs {
		ids = append(ids, accs[i].ID)
	}
	managed, err := managedAccounts(ctx, s.db, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(accs))
	for i := range accs {
		a := &accs[i]
		if a.IsShadow() || a.Type != service.AccountTypeAPIKey || a.Platform != platform || !managed[a.ID] {
			continue
		}
		out = append(out, Candidate{AccountID: a.ID, Name: a.Name, Platform: a.Platform, Status: a.Status,
			Schedulable: a.Schedulable, Health: HealthOf(a), Models: mappingModels(a.Credentials)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// mappingModels reads the stored credentials.model_mapping (not upstream's
// runtime defaults): key = the model the account is asked for, value = what it
// sends upstream (empty value = the key itself).
func mappingModels(creds map[string]any) []CandidateModel {
	raw, _ := creds["model_mapping"].(map[string]any)
	out := make([]CandidateModel, 0, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		if k == "" || strings.Contains(k, "*") {
			continue
		}
		up, _ := v.(string)
		if up = strings.TrimSpace(up); up == "" || strings.Contains(up, "*") {
			up = k
		}
		out = append(out, CandidateModel{Name: k, Upstream: up})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

/* ---------------- source accounts ---------------- */

// accountSet caches upstream accounts for one write. Writes read the accounts
// they can know in advance before taking the model lock; check reads any it
// still lacks (rare: a platform change that keeps the current sources).
type accountSet struct {
	src     Accounts
	db      querier
	loaded  map[int64]bool
	byID    map[int64]*service.Account
	managed map[int64]bool
}

func newAccountSet(src Accounts, db querier) *accountSet {
	return &accountSet{src: src, db: db, loaded: map[int64]bool{}, byID: map[int64]*service.Account{}, managed: map[int64]bool{}}
}

// load reads the accounts and which of them are model providers.
func (a *accountSet) load(ctx context.Context, srcs []SourceInput) error {
	var ids []int64
	for _, x := range srcs {
		if !a.loaded[x.AccountID] {
			a.loaded[x.AccountID] = true
			ids = append(ids, x.AccountID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	accs, err := a.src.GetAccountsByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("gatex catalog: read accounts: %w", err)
	}
	for _, acc := range accs {
		if acc != nil {
			a.byID[acc.ID] = acc
		}
	}
	managed, err := managedAccounts(ctx, a.db, ids)
	if err != nil {
		return err
	}
	for id := range managed {
		a.managed[id] = true
	}
	return nil
}

// check verifies that every source account exists, is an API key account (not
// a shadow) on the model's platform, and is a model provider; an error names
// the account.
func (a *accountSet) check(ctx context.Context, platform string, srcs []SourceInput) error {
	if err := a.load(ctx, srcs); err != nil {
		return err
	}
	for _, x := range srcs {
		acc := a.byID[x.AccountID]
		switch {
		case acc == nil:
			return sourceErr(x.AccountID, ErrAccountNotFound)
		case acc.Type != service.AccountTypeAPIKey || acc.IsShadow():
			return sourceErr(x.AccountID, ErrAccountUnsupported)
		case acc.Platform != platform:
			return sourceErr(x.AccountID, ErrPlatformMismatch)
		case !a.managed[x.AccountID]:
			return sourceErr(x.AccountID, ErrAccountNotProvider)
		}
	}
	return nil
}

/* ---------------- writes ---------------- */

// Create adds a draft model with its first version and returns it.
func (s *Service) Create(ctx context.Context, actorMemberID int64, in CreateInput) (*Detail, error) {
	in.Code = NormalizeCode(in.Code)
	in.Platform = strings.TrimSpace(in.Platform)
	if in.Access == "" {
		in.Access = AccessAll
	}
	in.Version.normalize()
	if err := firstErr(validPlatform(in.Platform), validCode(in.Code, in.Platform), validAccess(in.Access), in.Version.validate()); err != nil {
		return nil, err
	}
	srcs, err := normalizeSources(in.Sources)
	if err != nil {
		return nil, err
	}
	accs := newAccountSet(s.accounts, s.db)
	if err := accs.check(ctx, in.Platform, srcs); err != nil {
		return nil, err
	}
	if err := s.checkOverflowFallbackSources(ctx, accs, srcs); err != nil {
		return nil, err
	}
	var id int64
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if err := lockNames(ctx, tx); err != nil {
			return err
		}
		if err := codeAliasClash(ctx, tx, in.Code, 0); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO gatex_models (code, platform, access, updated_by_member_id)
VALUES ($1, $2, $3, $4) RETURNING id`, in.Code, in.Platform, in.Access, nullable(actorMemberID)).Scan(&id); err != nil {
			return mapPG(err)
		}
		vid, err := insertVersion(ctx, tx, id, 1, in.Version, actorMemberID)
		if err != nil {
			return err
		}
		if err := insertSources(ctx, tx, vid, srcs); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE gatex_models SET draft_version_id = $2 WHERE id = $1`, id, vid)
		return mapPG(err)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Update replaces the draft (copying the newest version first when there is no
// editable one). Code and platform may change only until the first publication.
// Nothing is written (not even the row version) when nothing changes, and a
// draft that ends up equal to the published version is dropped.
func (s *Service) Update(ctx context.Context, actorMemberID, id int64, in UpdateInput) (*Detail, error) {
	in.Code = NormalizeCode(in.Code)
	in.Platform = strings.TrimSpace(in.Platform)
	in.Version.normalize()
	if err := firstErr(validPlatform(in.Platform), validCode(in.Code, in.Platform), in.Version.validate()); err != nil {
		return nil, err
	}
	accs := newAccountSet(s.accounts, s.db)
	var replace []SourceInput
	if in.Sources != nil {
		var err error
		if replace, err = normalizeSources(*in.Sources); err != nil {
			return nil, err
		}
		if err := accs.load(ctx, replace); err != nil {
			return nil, err
		}
	}
	err := s.write(ctx, id, in.RowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		codeChanged := in.Code != m.Code || in.Platform != m.Platform
		// A publication in flight has passed the variant check for this code.
		if (m.PublishedVersionID != nil || m.PendingAction == PendingPublish) && codeChanged {
			return false, ErrCodeLocked
		}
		cur, err := currentDraft(ctx, tx, m)
		if err != nil {
			return false, err
		}
		_, curSrcs := inputOf(cur)
		want := curSrcs
		if in.Sources != nil {
			want = replace
		}
		contentChanged := !sameContent(cur, in.Version, want)
		if !codeChanged && !contentChanged {
			return false, nil
		}
		// Accounts already on the draft are checked again only when the platform
		// changes: a source whose account vanished upstream must not block
		// editing the rest of the draft (it shows as missing).
		check := want
		if in.Platform == m.Platform {
			check = newSources(want, curSrcs)
		}
		if err := accs.check(ctx, in.Platform, check); err != nil {
			return false, err
		}
		if err := s.checkOverflowFallbackSources(ctx, accs, want); err != nil {
			return false, err
		}
		if codeChanged {
			if err := lockNames(ctx, tx); err != nil {
				return false, err
			}
			if err := codeAliasClash(ctx, tx, in.Code, m.ID); err != nil {
				return false, err
			}
			if in.Platform != m.Platform {
				// The model's aliases follow its platform's rules (no '/' on gemini).
				own, err := aliasNames(ctx, tx, []int64{m.ID})
				if err != nil {
					return false, err
				}
				for _, a := range own[m.ID] {
					if err := validAlias(a, in.Platform); err != nil {
						return false, err
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET code = $2, platform = $3 WHERE id = $1`,
				m.ID, in.Code, in.Platform); err != nil {
				return false, mapPG(err)
			}
		}
		if !contentChanged {
			return true, nil
		}
		vid, err := ensureDraft(ctx, tx, m, actorMemberID)
		if err != nil {
			return false, err
		}
		if err := updateVersion(ctx, tx, vid, in.Version); err != nil {
			return false, err
		}
		if in.Sources != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_sources WHERE version_id = $1`, vid); err != nil {
				return false, mapPG(err)
			}
			if err := insertSources(ctx, tx, vid, replace); err != nil {
				return false, err
			}
		}
		return true, collapseDraft(ctx, tx, m)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// SetAccess sets who may use the model. It is the model's, not a version's:
// it applies at once and creates no draft. Setting the current value writes
// nothing. The member grants snapshot follows at once (the change hook), and a
// change that would leave a name of the model a variant of another served
// model's name, the two not both open, is refused (ErrAccessConflict).
func (s *Service) SetAccess(ctx context.Context, actorMemberID, id, rowVersion int64, access string) (*Detail, error) {
	if err := validAccess(access); err != nil {
		return nil, err
	}
	served, changed := false, false
	err := s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		if m.Access == access {
			return false, nil
		}
		served = m.Status == StatusPublished || m.PendingAction == PendingPublish
		if served {
			if err := accessConflict(ctx, tx, m.ID, m.Code, access); err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET access = $2 WHERE id = $1`, m.ID, access); err != nil {
			return false, mapPG(err)
		}
		changed = true
		if served {
			return true, bumpDesired(ctx, tx)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	// Who may call the model changes with the commit: the member grants
	// snapshot follows at once, before the (slower, fallible) reconciliation
	// that brings the group's fallback allowlist along. A reconciliation
	// failure is returned with the model, whose access is already in force.
	if changed {
		s.notifyChange(ctx)
	}
	if served && s.up != nil {
		return s.afterIntent(ctx, id)
	}
	return s.Get(ctx, id)
}

// UpdateQoS updates per-model concurrency QoS settings (capped_cm, qos_mode,
// qos_override_enabled) on gatex_models using optimistic rowVersion locking.
func (s *Service) UpdateQoS(ctx context.Context, actorMemberID, id int64, in UpdateQoSInput) (*Detail, error) {
	if in.CappedCM != nil && *in.CappedCM < 0 {
		return nil, invalid("capped_cm", "must be non-negative")
	}
	var mode string
	if in.QoSMode != nil {
		mode = strings.ToLower(strings.TrimSpace(*in.QoSMode))
		if !validQoSMode(mode) {
			return nil, invalid("qos_mode", "inherit, off, shadow or enforce")
		}
	}
	changed := false
	err := s.write(ctx, id, in.RowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		nextCap := m.CappedCM
		if in.CappedCM != nil {
			nextCap = *in.CappedCM
		}
		nextMode := m.QoSMode
		if in.QoSMode != nil {
			nextMode = mode
		}
		nextOverride := m.QoSOverrideEnabled
		if in.QoSOverrideEnabled != nil {
			nextOverride = *in.QoSOverrideEnabled
		}
		if nextCap == m.CappedCM && nextMode == m.QoSMode && nextOverride == m.QoSOverrideEnabled {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET capped_cm = $2, qos_mode = $3, qos_override_enabled = $4 WHERE id = $1`,
			m.ID, nextCap, nextMode, nextOverride); err != nil {
			return false, mapPG(err)
		}
		changed = true
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.notifyChange(ctx)
	}
	return s.Get(ctx, id)
}

// SetFallbackModels replaces a model's ordered cross-model fallback target chain.
func (s *Service) SetFallbackModels(ctx context.Context, actorMemberID, id, rowVersion int64, fallbackModelIDs []int64) (*Detail, error) {
	seen := make(map[int64]bool, len(fallbackModelIDs))
	for _, fid := range fallbackModelIDs {
		if fid <= 0 {
			return nil, invalid("fallback_model_ids", "target model id must be positive")
		}
		if fid == id {
			return nil, fmt.Errorf("%w: %w", ErrFallbackTargetInvalid, invalid("fallback_model_ids", "cannot target self"))
		}
		if seen[fid] {
			return nil, invalid("fallback_model_ids", "duplicate fallback model id")
		}
		seen[fid] = true
	}

	changed := false
	err := s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		if len(fallbackModelIDs) > 0 {
			var found int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_models WHERE id = ANY($1)`, pq.Array(fallbackModelIDs)).Scan(&found); err != nil {
				return false, mapPG(err)
			}
			if found != len(fallbackModelIDs) {
				return false, ErrFallbackTargetInvalid
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_fallback_models WHERE model_id = $1`, m.ID); err != nil {
			return false, mapPG(err)
		}
		for idx, fid := range fallbackModelIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO gatex_model_fallback_models (model_id, priority, fallback_model_id) VALUES ($1, $2, $3)`,
				m.ID, idx, fid); err != nil {
				return false, mapPG(err)
			}
		}
		changed = true
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.notifyChange(ctx)
	}
	return s.Get(ctx, id)
}

// AddSource adds one source to the draft.
func (s *Service) AddSource(ctx context.Context, actorMemberID, id, rowVersion int64, src SourceInput) (*Detail, error) {
	src.UpstreamModel = strings.TrimSpace(src.UpstreamModel)
	src.SourceRole = normalizeSourceRole(src.SourceRole)
	if err := validSource(src); err != nil {
		if src.AccountID > 0 {
			return nil, sourceErr(src.AccountID, err)
		}
		return nil, err
	}
	accs := newAccountSet(s.accounts, s.db)
	if err := accs.load(ctx, []SourceInput{src}); err != nil {
		return nil, err
	}
	err := s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		if err := accs.check(ctx, m.Platform, []SourceInput{src}); err != nil {
			return false, err
		}
		if err := s.checkOverflowFallbackSources(ctx, accs, []SourceInput{src}); err != nil {
			return false, err
		}
		vid, err := ensureDraft(ctx, tx, m, actorMemberID)
		if err != nil {
			return false, err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_model_sources WHERE version_id = $1`, vid).Scan(&n); err != nil {
			return false, err
		}
		if n >= MaxSources {
			return false, ErrTooManySources
		}
		if err := insertSources(ctx, tx, vid, []SourceInput{src}); err != nil {
			return false, err
		}
		return true, collapseDraft(ctx, tx, m)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// RemoveSource removes the draft's source on accountID.
func (s *Service) RemoveSource(ctx context.Context, actorMemberID, id, rowVersion, accountID int64) (*Detail, error) {
	err := s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		vid, err := ensureDraft(ctx, tx, m, actorMemberID)
		if err != nil {
			return false, err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_sources WHERE version_id = $1 AND account_id = $2`, vid, accountID)
		if err != nil {
			return false, mapPG(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, sourceErr(accountID, ErrSourceNotFound)
		}
		return true, collapseDraft(ctx, tx, m)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete removes a model that is not served: a draft that was never
// published, or a delisted model (a hard delete, migration gatex_0025). Its
// versions, sources, aliases and member grants go with it, and its code is
// free again. A published model is delisted first; a model whose publication
// or delist is still to be applied (a queued intent, 下架未完成) waits for
// the reconciliation, or has its publication cancelled. The aliases go with it
// rather than block the delete: they are not served while the model is not,
// and an alias means nothing without its model.
func (s *Service) Delete(ctx context.Context, id, rowVersion int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		m, err := lockModel(ctx, tx, id, rowVersion)
		if err != nil {
			return err
		}
		if !Deletable(m) {
			return ErrNotDeletable
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM gatex_models WHERE id = $1`, id)
		return mapPG(err)
	})
}

// write runs fn on the locked model when rowVersion is current; when fn
// changed something it bumps the row version and the update stamp.
//
// Lock order: the model row first, then its versions. Publication (S2) must
// take the model row the same way before it freezes a version.
func (s *Service) write(ctx context.Context, id, rowVersion, actorMemberID int64, fn func(tx *sql.Tx, m *Model) (bool, error)) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		m, err := lockModel(ctx, tx, id, rowVersion)
		if err != nil {
			return err
		}
		changed, err := fn(tx, m)
		if err != nil || !changed {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE gatex_models SET row_version = row_version + 1, updated_at = NOW(),
  updated_by_member_id = $2 WHERE id = $1`, id, nullable(actorMemberID))
		return mapPG(err)
	})
}

func lockModel(ctx context.Context, tx *sql.Tx, id, rowVersion int64) (*Model, error) {
	var m Model
	err := scanModel(tx.QueryRowContext(ctx, `SELECT `+modelCols+` FROM gatex_models m WHERE m.id = $1 FOR UPDATE`, id), &m)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrModelNotFound
	}
	if err != nil {
		return nil, mapPG(err)
	}
	if m.RowVersion != rowVersion {
		return nil, ErrStale
	}
	return &m, nil
}

// currentDraft is the content an edit starts from: the draft version (which is
// the published one when there is no pending draft).
func currentDraft(ctx context.Context, tx *sql.Tx, m *Model) (*Version, error) {
	id := m.DraftVersionID
	if id == nil {
		id = m.PublishedVersionID
	}
	if id == nil {
		return nil, fmt.Errorf("gatex catalog: model %d has no version", m.ID)
	}
	return loadVersion(ctx, tx, *id)
}

// ensureDraft returns the id of the editable draft version, creating it as a
// copy of the newest version (with its sources) when the draft is frozen or
// absent.
func ensureDraft(ctx context.Context, tx *sql.Tx, m *Model, actorMemberID int64) (int64, error) {
	base := m.PublishedVersionID
	if m.DraftVersionID != nil {
		var frozen sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT frozen_at FROM gatex_model_versions WHERE id = $1 FOR UPDATE`, *m.DraftVersionID).Scan(&frozen); err != nil {
			return 0, mapPG(err)
		}
		if !frozen.Valid {
			return *m.DraftVersionID, nil
		}
		base = m.DraftVersionID
	}
	if base == nil {
		return 0, fmt.Errorf("gatex catalog: model %d has no version", m.ID)
	}
	var vid int64
	err := tx.QueryRowContext(ctx, `INSERT INTO gatex_model_versions (model_id, version_no, display_name, vendor, model_type,
  context_window, description, billing_mode, prices, created_by_member_id)
SELECT model_id, (SELECT MAX(version_no) + 1 FROM gatex_model_versions WHERE model_id = $2), display_name, vendor, model_type,
  context_window, description, billing_mode, prices, $3
FROM gatex_model_versions WHERE id = $1 RETURNING id`, *base, m.ID, nullable(actorMemberID)).Scan(&vid)
	if err != nil {
		return 0, mapPG(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO gatex_model_sources (version_id, account_id, upstream_model, enabled, source_role, fallback_priority)
SELECT $2, account_id, upstream_model, enabled, source_role, fallback_priority FROM gatex_model_sources WHERE version_id = $1 ORDER BY id`, *base, vid); err != nil {
		return 0, mapPG(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET draft_version_id = $2 WHERE id = $1`, m.ID, vid); err != nil {
		return 0, mapPG(err)
	}
	m.DraftVersionID = &vid
	return vid, nil
}

// collapseDraft drops a separate, unfrozen draft whose content equals the
// published version: the model points its draft back at the published one, so
// it shows no pending change.
func collapseDraft(ctx context.Context, tx *sql.Tx, m *Model) error {
	if !PendingDraft(m) {
		return nil
	}
	vs, err := loadVersions(ctx, tx, []int64{*m.DraftVersionID, *m.PublishedVersionID})
	if err != nil {
		return err
	}
	draft, pub := vs[*m.DraftVersionID], vs[*m.PublishedVersionID]
	if draft == nil || pub == nil || draft.FrozenAt != nil {
		return nil
	}
	in, srcs := inputOf(draft)
	if !sameContent(pub, in, srcs) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET draft_version_id = published_version_id WHERE id = $1`, m.ID); err != nil {
		return mapPG(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_versions WHERE id = $1`, draft.ID); err != nil {
		return mapPG(err)
	}
	m.DraftVersionID = m.PublishedVersionID
	return nil
}

// newSources is the part of srcs whose account is not among current.
func newSources(srcs, current []SourceInput) []SourceInput {
	have := make(map[int64]bool, len(current))
	for _, x := range current {
		have[x.AccountID] = true
	}
	var out []SourceInput
	for _, x := range srcs {
		if !have[x.AccountID] {
			out = append(out, x)
		}
	}
	return out
}

func insertVersion(ctx context.Context, tx *sql.Tx, modelID int64, no int, v VersionInput, actorMemberID int64) (int64, error) {
	prices, err := json.Marshal(v.Prices)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO gatex_model_versions (model_id, version_no, display_name, vendor, model_type,
  context_window, description, billing_mode, prices, created_by_member_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, modelID, no, v.DisplayName, v.Vendor, v.ModelType,
		v.ContextWindow, v.Description, v.BillingMode, string(prices), nullable(actorMemberID)).Scan(&id)
	return id, mapPG(err)
}

func updateVersion(ctx context.Context, tx *sql.Tx, vid int64, v VersionInput) error {
	prices, err := json.Marshal(v.Prices)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gatex_model_versions SET display_name = $2, vendor = $3, model_type = $4,
  context_window = $5, description = $6, billing_mode = $7, prices = $8, updated_at = NOW() WHERE id = $1`,
		vid, v.DisplayName, v.Vendor, v.ModelType, v.ContextWindow, v.Description, v.BillingMode, string(prices))
	return mapPG(err)
}

func insertSources(ctx context.Context, tx *sql.Tx, vid int64, srcs []SourceInput) error {
	for _, x := range srcs {
		role := normalizeSourceRole(x.SourceRole)
		if _, err := tx.ExecContext(ctx, `INSERT INTO gatex_model_sources (version_id, account_id, upstream_model, enabled, source_role, fallback_priority)
VALUES ($1, $2, $3, $4, $5, $6)`, vid, x.AccountID, x.UpstreamModel, x.Enabled, role, x.FallbackPriority); err != nil {
			if err = mapPG(err); errors.Is(err, ErrSourceExists) {
				return sourceErr(x.AccountID, err)
			}
			return err
		}
	}
	return nil
}

func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex catalog: begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapPG(err)
	}
	return nil
}

// mapPG turns the constraint violations a caller can cause into catalog errors.
func mapPG(err error) error {
	var pe *pq.Error
	if err == nil || !errors.As(err, &pe) {
		return err
	}
	switch {
	case pe.Code == "23505" && pe.Constraint == "gatex_models_code_key":
		return fmt.Errorf("%w: %w", ErrCodeTaken, err)
	case pe.Code == "23505" && pe.Constraint == "gatex_model_sources_version_id_account_id_key":
		return fmt.Errorf("%w: %w", ErrSourceExists, err)
	case pe.Code == "23001" && pe.Constraint == "gatex_models_code_locked":
		return fmt.Errorf("%w: %w", ErrCodeLocked, err)
	case pe.Code == "23001" && pe.Constraint == "gatex_model_version_frozen":
		return fmt.Errorf("%w: %w", ErrVersionFrozen, err)
	}
	return err
}

func nullable(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// escapeLike escapes LIKE metacharacters for use with ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
