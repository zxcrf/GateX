package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Service is the admin-facing layer over the guard DAO. It owns the invariants
// the database cannot express on its own — a regex that actually compiles, the
// budget of full-text scans, the existence of an API key, the two guard keys
// inside an account's extra map — and leaves every other call a pass-through.
//
// It imports nothing from internal/service, so the guard stays a leaf package
// the request path can depend on.
type Service struct {
	st       *Store
	accounts AccountStore
	keys     APIKeyLookup
	// rt is the hot-reloaded snapshot the engine evaluates against. It is
	// always non-nil: a Service built without options still gets a runtime, it
	// just never starts its background loops.
	rt *Runtime
	// audit writes the bypass trail off the request path; retention deletes the
	// rows past the policy's window. Both are started by Start.
	audit     *AuditWorker
	retention *retentionWorker
	// GATEX-HOOK: field cache
	// fc remembers the fields a previous request already proved clean, so a
	// multi-turn conversation does not re-scan its whole history on every turn.
	fc *FieldCache
	// ownCacheRedis is the cache's private client when the shared one does not
	// honour context deadlines. It is closed by Stop.
	ownCacheRedis *redis.Client
}

// NewService builds a Service. accounts and keys are optional ports: a
// deployment without the upstream account adapter still serves the rule and
// policy console, and the account methods then report
// ErrAccountStoreUnavailable instead of panicking on a nil interface.
//
// opts is variadic so every batch 1B caller keeps compiling unchanged.
func NewService(st *Store, accounts AccountStore, keys APIKeyLookup, opts ...RuntimeOptions) *Service {
	var o RuntimeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	o.defaults()
	svc := &Service{st: st, accounts: accounts, keys: keys, rt: NewRuntime(st, o)}
	svc.audit = NewAuditWorker(st, o, o.Logger)
	svc.retention = NewRetentionWorker(st, svc.currentPolicy, o, o.Logger)
	// GATEX-HOOK: field cache
	// The cache shares the runtime's Redis and logger: without a broker it
	// degrades to the in-process L1, which is the whole benefit for a single
	// instance deployment.
	//
	// It needs a client that honours context deadlines. Upstream's shared client
	// leaves ContextTimeoutEnabled off, so L2ReadTimeout would not cut a blocked
	// read short and a slow Redis could stall the request path for the client's
	// own read timeout (3s by default). Clone the options the way the rate
	// limiter does, and close the clone in Stop.
	cacheRedis := o.Redis
	if o.Redis != nil && !o.Redis.Options().ContextTimeoutEnabled {
		ro := *o.Redis.Options()
		ro.ContextTimeoutEnabled = true
		svc.ownCacheRedis = redis.NewClient(&ro)
		cacheRedis = svc.ownCacheRedis
	}
	svc.fc = NewFieldCache(FieldCacheOptions{Redis: cacheRedis, Logger: o.Logger})
	return svc
}

// GATEX-HOOK: field cache
// FieldCache exposes the clean-field cache so the gateway middleware can ask it
// before it spends the scan budget on a text it has already graded.
func (s *Service) FieldCache() *FieldCache {
	if s == nil {
		return nil
	}
	return s.fc
}

// GATEX-HOOK: field cache
// Versions returns the rule-set and policy versions the engine is currently
// serving. The field cache keys on both: a new rule set or a new policy makes
// every cached verdict stale, and the pair is what tells the two apart.
//
// The rule-set version is the one EvalResult carries (snap.Rules.SnapshotVersion),
// not the published-snapshot counter: the cache must key on the same generation
// the engine graded against, or a write and a later read would disagree.
func (s *Service) Versions() (snapVer, policyVer int64) {
	if s == nil || s.rt == nil {
		return 0, 0
	}
	snap := s.rt.Snapshot()
	if snap == nil {
		return 0, 0
	}
	if snap.Rules == nil {
		return 0, snap.Policy.PolicyVersion
	}
	return snap.Rules.SnapshotVersion, snap.Policy.PolicyVersion
}

// currentPolicy is what the retention worker reads each round. It returns the
// zero policy (and therefore the default window) before the first snapshot.
func (s *Service) currentPolicy() Policy {
	if p, ok := s.Policy(); ok {
		return p
	}
	return Policy{}
}

// RecordAuditEvent queues one bypass-audit row. It never blocks: a full queue
// drops the row and counts it, because the request path must not wait for the
// audit trail.
func (s *Service) RecordAuditEvent(ev AuditEvent) {
	if s == nil || s.audit == nil {
		return
	}
	s.audit.Enqueue(ev)
}

const (
	// MaxUnanchoredRegex caps the enabled regex rules that carry no anchor
	// prefix. Each one forces the engine to scan the whole request text, so an
	// unbounded number of them turns every request into a linear pile of scans.
	MaxUnanchoredRegex = 50
	// MaxBatchImport caps one word-list import. A larger file is a client bug or
	// a runaway export, and the whole batch is one transaction.
	MaxBatchImport = 10_000
	// MaxEventRangeDays caps the audit window one query may span. The events
	// table is the largest of the five and is only indexed by created_at, so an
	// unbounded range is a sequential scan of the whole retention period.
	MaxEventRangeDays = 93
	// MaxEventGroupRangeDays caps the window of the grouped audit view. A group
	// is an aggregate over dedup_key, so one page of groups reads every row of
	// the window before it folds them; the detail view's 93 days would turn one
	// page into a scan of the whole retention period.
	MaxEventGroupRangeDays = 7
	// MaxEventUserIDs caps the user_ids query parameter of one audit query. It is
	// a caller-supplied list, unrelated to the person-derived bound below:
	// resolving names for a derived set goes through ResolveNativeUsers, which
	// takes teamsvc.MaxResolveIDs per call, so the handler batches that lookup.
	MaxEventUserIDs = 200
	// MaxEventUserIDsDerived caps the user-id set a person_id filter derives.
	// The user_ids query parameter stays at MaxEventUserIDs; this larger bound
	// exists because a person's history is not a caller-supplied list, and a
	// truncated filter would silently answer a narrower question than the one
	// asked.
	MaxEventUserIDsDerived = 1000
)

// GetPolicy reads the single global policy row.
func (s *Service) GetPolicy(ctx context.Context) (Policy, error) {
	return s.st.GetPolicy(ctx)
}

// UpdatePolicy writes the editable part of the policy under the optimistic lock
// expectedVersion.
func (s *Service) UpdatePolicy(ctx context.Context, actorUserID int64, in PolicyInput, expectedVersion int64) (Policy, error) {
	p := Policy{
		Enabled:                   in.Enabled,
		FailMode:                  in.FailMode,
		SensitiveLevelThreshold:   in.SensitiveLevelThreshold,
		SensitiveDefaultAction:    in.SensitiveDefaultAction,
		RecalculateLevelAfterMask: in.RecalculateLevelAfterMask,
		HeaderLevelEnabled:        in.HeaderLevelEnabled,
		HeaderLevelName:           in.HeaderLevelName,
		PIIEnabled:                in.PIIEnabled,
		AttachmentEnabled:         in.AttachmentEnabled,
		Attachment:                in.Attachment,
		BlockHTTPStatus:           in.BlockHTTPStatus,
		BlockMessage:              in.BlockMessage,
		AuditSampleRate:           in.AuditSampleRate,
		AuditRetentionDays:        in.AuditRetentionDays,
		AuditExcerptMode:          in.AuditExcerptMode,
		// PolicyVersion, ActiveSnapshotVersion and UpdatedAt stay zero on
		// purpose: the DAO bumps the version itself, PublishSnapshot is the only
		// writer of the active snapshot, and updated_at is NOW() in the UPDATE.
		// Filling them here would either be ignored or, for the snapshot, let a
		// console edit move the version every instance aligns on.
		UpdatedBy: actorPtr(actorUserID),
	}
	// attachment_config is a jsonb column with an array check: json.Marshal
	// writes null for a nil slice and the write would then be rejected. An empty
	// list is the honest value for "no prefixes configured".
	if p.Attachment.MIMEPrefixes == nil {
		p.Attachment.MIMEPrefixes = []string{}
	}
	if p.Attachment.Extensions == nil {
		p.Attachment.Extensions = []string{}
	}
	// An omitted mode means "keep the column default", not "no mode": the column
	// is NOT NULL with a CHECK, so an empty string would be rejected by the
	// database rather than stored. A caller that does send a value is validated
	// by the store, which refuses anything outside the three modes.
	if p.AuditExcerptMode == "" {
		p.AuditExcerptMode = ExcerptMaskedContext
	}
	out, err := s.st.UpdatePolicy(ctx, p, expectedVersion)
	if err != nil {
		return Policy{}, err
	}
	// Reload before returning, so the instance that took the edit serves it on
	// the very next request. Notify only wakes the reload loop, which runs on
	// another goroutine: without this, a request that arrives in between is
	// graded by the previous policy — and for audit_excerpt_mode that means a
	// deployment that just switched to strict_redacted still stores raw text.
	//
	// A reload failure is not an edit failure: the row is committed and the
	// previous snapshot stays in force, which is the same trade the reload loop
	// makes. The other instances still converge on their own poll.
	if err := s.rt.Reload(ctx); err != nil {
		s.rt.log.Warn("gatex: guard policy saved but the local snapshot did not reload",
			"policy_version", out.PolicyVersion, "error", err)
	}
	// Best effort: the row is committed, so a broker that is down must not turn
	// a successful edit into an error.
	s.rt.Notify(ctx, "policy")
	return out, nil
}

// ListRules returns one page of the console list and the total the filter
// matches.
func (s *Service) ListRules(ctx context.Context, filter RuleFilter, page Page) ([]Rule, int, error) {
	return s.st.ListRules(ctx, filter, page)
}

// RuleSummary aggregates the rule store by type and, for keyword rules, by
// category. The console reads it on every visit to the rules tab.
func (s *Service) RuleSummary(ctx context.Context) (RuleSummary, error) {
	return s.st.RuleSummary(ctx)
}

// GetRule reads one rule.
func (s *Service) GetRule(ctx context.Context, id int64) (Rule, error) {
	return s.st.GetRule(ctx, id)
}

// CreateRule inserts a rule. A builtin rule is refused: those rows are seeded by
// the migration and bound to a Go recogniser, so a hand-made one would be loaded
// by every instance, match nothing, and could not be deleted afterwards.
func (s *Service) CreateRule(ctx context.Context, actorUserID int64, in RuleInput) (Rule, error) {
	if in.RuleType == RuleTypeBuiltin {
		return Rule{}, fmt.Errorf("%w: builtin rules are seeded by the migration", ErrBuiltinRuleProtected)
	}
	r, err := validateRuleShape(ruleFromInput(in))
	if err != nil {
		return Rule{}, err
	}
	r.CreatedBy = actorPtr(actorUserID)
	r.UpdatedBy = actorPtr(actorUserID)
	add := 0
	if isUnanchoredRegex(r) {
		add = 1
	}
	// Nothing is replaced by an insert, so no pattern is excluded from the count.
	if err := s.checkUnanchoredCap(ctx, []string{}, add); err != nil {
		return Rule{}, err
	}
	return s.st.CreateRule(ctx, r)
}

// UpdateRule writes the mutable columns of a rule. A builtin rule may be edited
// (its action, level and priority are tunable); the DAO refuses a change of
// rule_type or detector_code, which would be a delete plus a create.
func (s *Service) UpdateRule(ctx context.Context, actorUserID int64, id int64, in RuleInput) (Rule, error) {
	// The stored pattern is what the cap must stop counting: the row is about to
	// be replaced, so counting it would make an edit of an unanchored regex fail
	// once the budget is full.
	cur, err := s.st.GetRule(ctx, id)
	if err != nil {
		return Rule{}, err
	}
	r, err := validateRuleShape(ruleFromInput(in))
	if err != nil {
		return Rule{}, err
	}
	r.ID = id
	// Version is the optimistic lock the caller read; the DAO compares it under
	// a row lock.
	r.Version = in.Version
	r.UpdatedBy = actorPtr(actorUserID)
	add := 0
	if isUnanchoredRegex(r) {
		add = 1
	}
	if err := s.checkUnanchoredCap(ctx, []string{cur.Pattern}, add); err != nil {
		return Rule{}, err
	}
	return s.st.UpdateRule(ctx, r)
}

// DeleteRule removes a non-builtin rule.
func (s *Service) DeleteRule(ctx context.Context, id int64) error {
	return s.st.DeleteRule(ctx, id)
}

// BatchDeleteRules removes up to the DAO's batch limit of non-builtin rules and
// returns how many rows it removed.
func (s *Service) BatchDeleteRules(ctx context.Context, ids []int64) (int64, error) {
	return s.st.BatchDeleteRules(ctx, ids)
}

// SetCategoryEnabled flips the enabled flag of every rule in one category
// and returns how many rows moved. It is the console's per-category switch: a
// word list is browsed and toggled as a whole, not row by row.
//
// actorUserID is both logged and written to updated_by on every row. A bulk flip
// is still an edit, and "who disabled the whole political word list" has to be
// answerable from the table rather than from a log line that has since rotated.
// The rows also bump their version, so an in-flight editor of one of them is
// rejected rather than silently overwritten.
func (s *Service) SetCategoryEnabled(ctx context.Context, actorUserID int64, category string, enabled bool) (int64, error) {
	rows, err := s.st.SetCategoryEnabled(ctx, actorUserID, category, enabled)
	if err != nil {
		return 0, err
	}
	s.rt.log.Info("gatex: guard keyword category toggled",
		"category", category, "enabled", enabled, "rows", rows, "actor", actorUserID)
	return rows, nil
}

// BatchImportRules upserts a word list. The whole batch is validated before the
// first statement, so a single bad row rejects the import instead of leaving it
// half applied; the error names the 1-based row so the console can point at the
// offending line of the uploaded file.
//
// Total is not returned: the HTTP layer derives it as Inserted+Updated, and a
// third counter here would only be a place for the two to disagree.
func (s *Service) BatchImportRules(ctx context.Context, actorUserID int64, items []RuleInput) (BatchResult, error) {
	if len(items) == 0 || len(items) > MaxBatchImport {
		return BatchResult{}, fmt.Errorf("%w: %d rows, the limit is 1..%d", ErrBatchTooLarge, len(items), MaxBatchImport)
	}
	rules := make([]Rule, 0, len(items))
	// patterns is what the cap check excludes: the rows this import replaces.
	patterns := make([]string, 0, len(items))
	unanchored := 0
	for i, in := range items {
		if in.RuleType == RuleTypeBuiltin {
			return BatchResult{}, fmt.Errorf("%w: row %d", ErrBuiltinRuleProtected, i+1)
		}
		r, err := validateRuleShape(ruleFromInput(in))
		if err != nil {
			// Both errors are wrapped: the caller tests ErrInvalidInput for the
			// HTTP status and the inner error for the reason.
			return BatchResult{}, fmt.Errorf("%w: row %d: %w", ErrInvalidInput, i+1, err)
		}
		if r.RuleType == RuleTypeRegex {
			patterns = append(patterns, r.Pattern)
		}
		if isUnanchoredRegex(r) {
			unanchored++
		}
		r.Source = RuleSourceImport
		r.CreatedBy = actorPtr(actorUserID)
		r.UpdatedBy = actorPtr(actorUserID)
		rules = append(rules, r)
	}
	if err := s.checkUnanchoredCap(ctx, patterns, unanchored); err != nil {
		return BatchResult{}, err
	}
	return s.st.BatchUpsertRules(ctx, rules)
}

// ruleFromInput maps the editable columns onto a rule. The audit columns, the
// source and the id are the caller's business, not the input's.
func ruleFromInput(in RuleInput) Rule {
	return Rule{
		RuleType:        in.RuleType,
		Category:        in.Category,
		Name:            in.Name,
		Pattern:         in.Pattern,
		DetectorCode:    in.DetectorCode,
		AnchorPrefix:    in.AnchorPrefix,
		MatchMode:       in.MatchMode,
		Action:          in.Action,
		MaskStyle:       in.MaskStyle,
		MaskReplacement: in.MaskReplacement,
		DataLevel:       in.DataLevel,
		Priority:        in.Priority,
		Enabled:         in.Enabled,
		Remark:          in.Remark,
		Version:         in.Version,
	}
}

// validateRuleShape normalises a rule and compiles its regex. It touches no
// database, so a batch import can name the offending row before anything is
// written.
//
// The compile is not redundant with the DAO's normalisation: the DAO stores the
// pattern as text and PostgreSQL never validates it, so an expression that does
// not compile would be accepted here and then fail to load in every engine
// instance at once.
func validateRuleShape(r Rule) (Rule, error) {
	nr, err := ValidateRule(r)
	if err != nil {
		return Rule{}, err
	}
	if nr.RuleType == RuleTypeRegex {
		if _, err := regexp.Compile(nr.Pattern); err != nil {
			return Rule{}, fmt.Errorf("%w: %v", ErrInvalidRegex, err)
		}
	}
	return nr, nil
}

// isUnanchoredRegex reports whether r is one of the rules the engine has to run
// against the whole text: an enabled regex with no anchor prefix. Each of them
// costs a full scan per request, which is why they are budgeted.
func isUnanchoredRegex(r Rule) bool {
	return r.RuleType == RuleTypeRegex && r.AnchorPrefix == "" && r.Enabled
}

// actorPtr is the audit column value for an actor. 0 means "unknown" (the
// caller had no subject) and is stored as NULL rather than as user 0.
func actorPtr(id int64) *int64 {
	if id <= 0 {
		return nil
	}
	return &id
}

// checkUnanchoredCap enforces MaxUnanchoredRegex: the engine has to scan the
// whole text for every enabled regex rule that carries no anchor prefix. add is
// how many of the rules being written qualify; excludePatterns are the stored
// patterns the write replaces, so an update or an import does not count its own
// rows.
//
// This is a SOFT cap: the count and the write are two statements, so two
// concurrent writers can both pass the check and land one rule over the limit.
// A hard cap would need a table lock on every rule write, which costs more than
// the single extra full-text scan it prevents. add also counts a batch's rows
// before the store dedupes them, so a batch carrying the same pattern twice
// counts it twice — the error is always on the strict side, never the
// permissive one.
func (s *Service) checkUnanchoredCap(ctx context.Context, excludePatterns []string, add int) error {
	if add == 0 {
		return nil
	}
	// An empty slice, never nil: pq encodes a nil slice as SQL NULL, and
	// "NOT (pattern = ANY(NULL))" is NULL, which would silently count zero rows
	// and disable the cap.
	if excludePatterns == nil {
		excludePatterns = []string{}
	}
	n, err := s.st.CountEnabledUnanchoredRegex(ctx, excludePatterns)
	if err != nil {
		return err
	}
	if n+add > MaxUnanchoredRegex {
		return fmt.Errorf("%w: %d enabled, %d more would exceed the limit of %d",
			ErrTooManyUnanchoredRegex, n, add, MaxUnanchoredRegex)
	}
	return nil
}

// PublishSnapshot freezes the current enabled rule set into a new snapshot
// version and points the policy at it.
//
// The payload is nil on purpose: a full word list is tens of megabytes, and
// storing it would push the row into TOAST and make every history read pay for
// it. The checksum is what a restore compares against, and the rule rows
// themselves are the payload. No Redis broadcast is sent either — instances
// notice the new active_snapshot_version on their own poll, so a publication
// never depends on a broker being up.
func (s *Service) PublishSnapshot(ctx context.Context, actorUserID int64, note string) (SnapshotRecord, error) {
	rules, err := s.st.ListAllEnabledRules(ctx)
	if err != nil {
		return SnapshotRecord{}, err
	}
	checksum := ComputeRulesChecksum(rules)
	rec, err := s.st.PublishSnapshot(ctx, len(rules), checksum, nil, note, actorUserID)
	if err != nil {
		return SnapshotRecord{}, err
	}
	s.rt.Notify(ctx, "snapshot")
	// The reload is asynchronous. Wait for it so that a caller which publishes
	// and immediately reads the runtime status, or sends traffic, sees the new
	// snapshot instead of the previous one. A failed reload times out here and
	// is reported by Status, not by this call: the write is already committed.
	s.rt.WaitForSnapshot(ctx, rec.Version, publishWaitTimeout)
	return rec, nil
}

// ListSnapshots returns one page of the publication history, newest first.
func (s *Service) ListSnapshots(ctx context.Context, page Page) ([]SnapshotRecord, int, error) {
	return s.st.ListSnapshots(ctx, page)
}

// ListKeyPolicies returns one page of the per-API-key overrides.
func (s *Service) ListKeyPolicies(ctx context.Context, page Page) ([]KeyPolicy, int, error) {
	return s.st.ListKeyPolicies(ctx, page)
}

// UpsertKeyPolicy writes the override of one API key.
func (s *Service) UpsertKeyPolicy(ctx context.Context, actorUserID int64, kp KeyPolicy) (KeyPolicy, error) {
	// The key lookup is the same optional port as the account store, so it
	// reports the same error: both mean "this deployment has no upstream
	// adapter", and the console shows one message for it.
	if s.keys == nil {
		return KeyPolicy{}, ErrAccountStoreUnavailable
	}
	ok, err := s.keys.Exists(ctx, kp.APIKeyID)
	if err != nil {
		// A database failure is not an absent key: reporting it as not-found
		// would tell the operator to create a key that already exists.
		return KeyPolicy{}, err
	}
	if !ok {
		return KeyPolicy{}, ErrAPIKeyNotFound
	}
	kp.ExemptCategories = normalizeCategories(kp.ExemptCategories)
	kp.UpdatedBy = actorPtr(actorUserID)
	out, err := s.st.UpsertKeyPolicy(ctx, kp)
	if err != nil {
		return KeyPolicy{}, err
	}
	s.rt.Notify(ctx, "key_policy")
	return out, nil
}

// DeleteKeyPolicy removes the override of one API key.
func (s *Service) DeleteKeyPolicy(ctx context.Context, apiKeyID int64) error {
	if err := s.st.DeleteKeyPolicy(ctx, apiKeyID); err != nil {
		return err
	}
	s.rt.Notify(ctx, "key_policy")
	return nil
}

// normalizeCategories trims, drops the empty entries and dedupes, keeping the
// first occurrence's order. The engine compares these against a rule's category
// verbatim, so " pii" and "pii" would otherwise be two different exemptions and
// one of them would never match.
func normalizeCategories(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, c := range in {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}

// GetAccountCompliance reads the guard's view of one upstream account.
func (s *Service) GetAccountCompliance(ctx context.Context, accountID int64) (AccountCompliance, error) {
	if s.accounts == nil {
		return AccountCompliance{}, ErrAccountStoreUnavailable
	}
	return s.accounts.GetAccountCompliance(ctx, accountID)
}

// UpdateAccountCompliance writes the two guard keys of an account's extra map.
//
// Only guard_max_data_level and guard_is_internal are written: the same JSONB
// carries privacy_mode, the quota_* windows and the codex_* flags, and a write
// that replaced the map would silently reset them. The port merges at key
// level, so the rest of the map is never read or sent back.
func (s *Service) UpdateAccountCompliance(ctx context.Context, accountID int64, maxDataLevel int16, isInternal bool) (AccountCompliance, error) {
	if s.accounts == nil {
		return AccountCompliance{}, ErrAccountStoreUnavailable
	}
	if maxDataLevel < 1 || maxDataLevel > 7 {
		return AccountCompliance{}, fmt.Errorf("%w: max_data_level %d is not in 1..7", ErrInvalidInput, maxDataLevel)
	}
	// Read first so a missing account answers 404 before anything is written.
	if _, err := s.accounts.GetAccountCompliance(ctx, accountID); err != nil {
		return AccountCompliance{}, err
	}
	// Only the two guard keys: the port merges at key level, so every other key
	// in accounts.extra (privacy_mode, quota_*, codex_*, ...) is left alone.
	// int, not int16: the value round-trips through encoding/json, which decodes
	// every number as float64, so the stored form must be the plain integer the
	// rest of the extra map uses.
	if err := s.accounts.UpdateAccountExtra(ctx, accountID, map[string]any{
		ExtraKeyGuardMaxDataLevel: int(maxDataLevel),
		ExtraKeyGuardIsInternal:   isInternal,
	}); err != nil {
		// Both errors are kept: the caller maps ErrAccountUpdateFailed to a 502
		// and still sees the adapter's own error in the chain.
		return AccountCompliance{}, fmt.Errorf("%w: %w", ErrAccountUpdateFailed, err)
	}
	// Re-read instead of patching cur: the adapter owns the canonical form of
	// the map, and Configured is derived from it.
	return s.accounts.GetAccountCompliance(ctx, accountID)
}

// ListEventGroups returns one row per dedup_key: the newest event of the group
// plus how many requests folded into it. It is the grouped view of the audit
// list; the detail view stays on ListEvents.
//
// The grouped view has its own, shorter window (MaxEventGroupRangeDays): the
// aggregate reads every row of the window before it folds them, so the detail
// view's 93 days would make one page of groups a scan of the whole retention
// period.
func (s *Service) ListEventGroups(ctx context.Context, filter EventFilter, page Page) ([]EventGroup, int, error) {
	filter, err := s.normalizeEventFilter(filter)
	if err != nil {
		return nil, 0, err
	}
	filter, err = s.normalizeEventWindow(filter, MaxEventGroupRangeDays)
	if err != nil {
		return nil, 0, err
	}
	return s.st.ListEventGroups(ctx, filter, page)
}

// ListEvents returns one page of the audit trail, newest first.
func (s *Service) ListEvents(ctx context.Context, filter EventFilter, page Page) ([]AuditEvent, int, error) {
	filter, err := s.normalizeEventFilter(filter)
	if err != nil {
		return nil, 0, err
	}
	filter, err = s.normalizeEventWindow(filter, MaxEventRangeDays)
	if err != nil {
		return nil, 0, err
	}
	return s.st.ListEvents(ctx, filter, page)
}

// normalizeEventFilter bounds and disambiguates the user filter both audit views
// share. A set of user ids is bounded and exclusive: the query carries one
// ANY(...) parameter, so an unbounded list would be an unbounded statement, and
// a UserID beside it would narrow the set to nothing. The bound is the derived
// one: the handler already refused a person_id that resolves to more than
// MaxEventUserIDsDerived, and the user_ids parameter is capped at
// MaxEventUserIDs before it reaches here.
func (s *Service) normalizeEventFilter(filter EventFilter) (EventFilter, error) {
	if len(filter.UserIDs) > MaxEventUserIDsDerived {
		return filter, fmt.Errorf("%w: user_ids accepts at most %d ids", ErrInvalidInput, MaxEventUserIDsDerived)
	}
	if len(filter.UserIDs) > 0 {
		filter.UserID = nil
	}
	return filter, nil
}

// normalizeEventWindow bounds the audit query window before it reaches SQL: an
// unbounded range on the largest guard table is a sequential scan. A missing
// endpoint is filled in from the other one, so a caller that passes only "from"
// cannot ask for everything. days is the window of the view being read: the
// detail list and the grouped list do not share one.
func (s *Service) normalizeEventWindow(filter EventFilter, days int) (EventFilter, error) {
	window := time.Duration(days) * 24 * time.Hour
	switch {
	case filter.From == nil && filter.To == nil:
		to := time.Now().UTC()
		from := to.Add(-window)
		filter.From, filter.To = &from, &to
	case filter.From == nil:
		from := filter.To.Add(-window)
		filter.From = &from
	case filter.To == nil:
		to := filter.From.Add(window)
		filter.To = &to
	}
	if !filter.To.After(*filter.From) {
		return filter, fmt.Errorf("%w: to must be later than from", ErrInvalidInput)
	}
	if filter.To.Sub(*filter.From) > window {
		return filter, fmt.Errorf("%w: the range is longer than %d days", ErrInvalidInput, days)
	}
	return filter, nil
}

// GetEvent reads one audit event.
func (s *Service) GetEvent(ctx context.Context, id int64) (AuditEvent, error) {
	return s.st.GetEvent(ctx, id)
}

// The two separators make the stream unambiguous: without them ("ab" + "c") and
// ("a" + "bc") hash the same, and a rule whose pattern ends where the next
// field begins would collide with a different rule.
var (
	checksumFieldSep = []byte{0x00}
	checksumRuleSep  = []byte{0x01}
)

// ComputeRulesChecksum hashes a rule set into the 64-character lowercase hex
// digest a snapshot records.
//
// The fields are written into the hash one at a time, never concatenated into a
// string first: a full word list is tens of megabytes and the point of the
// checksum is to be cheap enough to compute on every publication.
//
// The field list is the detection contract — everything the engine reads to
// decide a hit. Name, Remark, Version, CreatedAt, UpdatedAt, CreatedBy and
// UpdatedBy are excluded, so renaming a rule or bumping its optimistic lock does
// not look like a new rule set. ID is included: it is what tells a deleted and
// re-created rule apart from the original, and every instance shares one
// database, so the ids agree.
func ComputeRulesChecksum(rules []Rule) string {
	h := sha256.New()
	var scratch [20]byte
	field := func(s string) {
		_, _ = io.WriteString(h, s)
		_, _ = h.Write(checksumFieldSep)
	}
	number := func(n int64) {
		_, _ = h.Write(strconv.AppendInt(scratch[:0], n, 10))
		_, _ = h.Write(checksumFieldSep)
	}
	for i, r := range rules {
		if i > 0 {
			_, _ = h.Write(checksumRuleSep)
		}
		number(r.ID)
		field(string(r.RuleType))
		field(r.Category)
		field(r.Pattern)
		field(string(r.DetectorCode))
		field(r.AnchorPrefix)
		field(string(r.MatchMode))
		field(string(r.Action))
		field(string(r.MaskStyle))
		field(r.MaskReplacement)
		number(int64(r.DataLevel))
		number(int64(r.Priority))
	}
	return hex.EncodeToString(h.Sum(nil))
}
