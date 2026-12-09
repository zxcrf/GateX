package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Publication (models design §2, slice S2).
//
// Publish and Delist record an intent on the model in one GateX transaction
// (the version is frozen there, under the model row lock, as S1 requires) and
// then run Reconcile. Reconcile computes the whole target state from every
// published model plus every pending intent and writes it upstream, under a
// cluster-wide advisory lock, detached from the request (a closed tab neither
// cuts a run short nor loses its outcome).
//
// Source accounts are model providers: the catalog never writes their
// credentials or extras (the provider record owns the model_mapping and the
// Responses WebSocket flags). It binds them to the public group, nothing else;
// a source works when the provider mapping already sends the code to the
// source's upstream model.
//
// A failure stays with what caused it. A source the account cannot serve (the
// provider mapping lacks the code, the account is no longer a provider) or an
// account that cannot be read or written fails the models on it only: a
// queued publication falls back to the published version (or is not served
// yet), a published model keeps its other sources, and every other model
// converges. The failed models keep their intent and show last_publish_error;
// the next Reconcile retries them. A failure of the shared objects (group,
// channel, routes, allowlist) fails the run: every intent is kept, with the
// error.
//
// Order: codes leave the group allowlist first, then accounts (1), channel
// (2) and routes (3) are written, and codes enter the allowlist last (4). When
// nothing is added the middle steps run in reverse (routes, channel,
// accounts), as a delist should.

// Publication errors.
var (
	// ErrNotPublishable: the version cannot be served (no enabled source, a
	// price missing); data.field names what.
	ErrNotPublishable = errors.New("gatex catalog: the model cannot be published yet")
	// ErrReconcileFailed: the intent is recorded but upstream did not reach the
	// target state; the model carries last_publish_error and a retry converges.
	ErrReconcileFailed = errors.New("gatex catalog: the public gateway could not be updated")
	// ErrNoUpstream: publication is not wired (no upstream services).
	ErrNoUpstream = errors.New("gatex catalog: publication is not available")
	// ErrAccessConflict: a name of the model (its code or an alias) is an
	// allowlist candidate form of another served model's name (or the
	// reverse), and the two models are not both open, so the allowlist could
	// not tell them apart (AccessConflictError names both).
	ErrAccessConflict = errors.New("gatex catalog: a name of the model is a variant of another served model's name, and the two are not both open")
	// ErrForeignPublicObject: upstream has a group or channel under GateX's
	// public name that GateX did not make; rename it, GateX will not take it.
	ErrForeignPublicObject = errors.New("gatex catalog: an upstream group or channel already uses GateX's public name and was not made by GateX")
)

// AccessConflictError names the served code a publication or access change
// collides with.
type AccessConflictError struct {
	Code  string
	Other string
}

func (e *AccessConflictError) Error() string {
	return fmt.Sprintf("gatex catalog: %s and %s are variants of one model name, and their models are not both open", e.Code, e.Other)
}

func (e *AccessConflictError) Unwrap() error { return ErrAccessConflict }

// ModelFailures says which models a reconciliation could not apply (the rest
// converged). Errs maps a model id to its cause.
type ModelFailures struct {
	Errs map[int64]error
}

func (e *ModelFailures) Error() string {
	return fmt.Sprintf("gatex catalog: %d model(s) could not be applied", len(e.Errs))
}

// Pending actions.
const (
	PendingPublish = "publish"
	PendingDelist  = "delist"
)

// Names of the upstream objects GateX owns. PublicMarker is written into
// their descriptions: an object found by name is adopted only when its
// description carries it (or the first S2 wording, legacyPublicMarker).
const (
	PublicGroupName = "gatex-public"
	// SubscriptionGroupName is the group of the first subscription plan (订阅,
	// migrations gatex_0028 and gatex_0031): the same catalog as the public
	// group, of upstream's subscription type, so a key bound to it is billed
	// against the member's subscription quota instead of the balance. Every
	// plan's group name starts with it (SubscriptionGroupNameFor).
	SubscriptionGroupName = "gatex-public-sub"
	PublicChannelName     = "gatex-public"
	PublicMarker          = "[gatex:public-gateway]"
	legacyPublicMarker    = "由 GateX 发布对账维护"
)

// ReconcileTimeout bounds one reconciliation, which runs detached from the
// request that started it.
const ReconcileTimeout = 2 * time.Minute

func madeByGateX(description string) bool {
	return strings.Contains(description, PublicMarker) || strings.Contains(description, legacyPublicMarker)
}

// GatewayState is the gatex_public_gateway row.
type GatewayState struct {
	GroupID *int64
	// SubGroupID is the first subscription plan's group (SubscriptionGroupName),
	// kept for the version before plans.
	SubGroupID       *int64
	ChannelID        *int64
	Summary          Summary
	DesiredRev       int64
	AppliedRev       int64
	LastError        string
	LastReconciledAt *time.Time
	// PendingModels counts models with an unapplied intent.
	PendingModels int
	// PendingPlans counts subscription plans whose group is not made yet.
	PendingPlans int
}

// ReconcileResult says what one reconciliation did.
type ReconcileResult struct {
	// Changes lists every upstream write, in order ("" none: already converged).
	Changes []string
	// Published / Delisted are the model ids whose intent was applied.
	Published []int64
	Delisted  []int64
	// Failed maps the model ids that could not be applied to the reason shown
	// on them (last_publish_error).
	Failed map[int64]string
}

// Publish queues the model's draft (or, for a delisted model without a newer
// draft, its published version) for publication and reconciles. The version is
// frozen at once, so later edits start a new draft. On a reconciliation
// failure the error wraps ErrReconcileFailed and the model shows
// last_publish_error.
func (s *Service) Publish(ctx context.Context, actorMemberID, id, rowVersion int64) (*Detail, error) {
	if s.up == nil {
		return nil, ErrNoUpstream
	}
	// Account reads happen before the model row is locked (as in S1).
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.RowVersion != rowVersion {
		return nil, ErrStale
	}
	v := d.Draft
	if v == nil {
		v = d.Published
	}
	if v == nil {
		return nil, fmt.Errorf("gatex catalog: model %d has no version", id)
	}
	if err := s.publishable(ctx, &d.Model, v); err != nil {
		return nil, err
	}
	err = s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		vid := m.DraftVersionID
		if vid == nil {
			vid = m.PublishedVersionID
		}
		if vid == nil || *vid != v.ID {
			return false, ErrStale // the draft changed since it was checked
		}
		if err := accessConflict(ctx, tx, m.ID, m.Code, m.Access); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1 AND frozen_at IS NULL`, *vid); err != nil {
			return false, mapPG(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET pending_action = 'publish', pending_version_id = $2, last_publish_error = ''
WHERE id = $1`, m.ID, *vid); err != nil {
			return false, mapPG(err)
		}
		return true, bumpDesired(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	return s.afterIntent(ctx, id)
}

// Delist queues the removal of a published model (or cancels a publication
// that never completed) and reconciles.
func (s *Service) Delist(ctx context.Context, actorMemberID, id, rowVersion int64) (*Detail, error) {
	if s.up == nil {
		return nil, ErrNoUpstream
	}
	err := s.write(ctx, id, rowVersion, actorMemberID, func(tx *sql.Tx, m *Model) (bool, error) {
		var pending sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT pending_action FROM gatex_models WHERE id = $1`, m.ID).Scan(&pending); err != nil {
			return false, mapPG(err)
		}
		switch {
		case m.Status == StatusPublished:
			if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET pending_action = 'delist', pending_version_id = NULL, last_publish_error = ''
WHERE id = $1`, m.ID); err != nil {
				return false, mapPG(err)
			}
		case pending.String == PendingPublish:
			// Never reached the gateway (or only partly): drop the intent; the
			// reconciliation removes whatever it had written.
			if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET pending_action = NULL, pending_version_id = NULL, last_publish_error = ''
WHERE id = $1`, m.ID); err != nil {
				return false, mapPG(err)
			}
		default:
			return false, ErrInvalidTransition
		}
		return true, bumpDesired(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	return s.afterIntent(ctx, id)
}

// afterIntent reconciles and returns the model. The model's own failure (or a
// failure of the whole run) is returned wrapped in ErrReconcileFailed, with
// the intent kept; another model's failure is not this one's.
func (s *Service) afterIntent(ctx context.Context, id int64) (*Detail, error) {
	_, rerr := s.Reconcile(ctx)
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	var mf *ModelFailures
	if errors.As(rerr, &mf) {
		if e, ok := mf.Errs[id]; ok {
			return d, fmt.Errorf("%w: %w", ErrReconcileFailed, e)
		}
		return d, nil
	}
	return d, rerr
}

// publishable checks that a version can be served: at least one enabled
// source on a live API key account of the model's platform, and the prices
// upstream needs (a per-request price for per-request/image/video billing; the
// four token prices for token billing, so the channel never bills a catalog
// code, or its cache tokens, by a guessed default). A source on an account
// that is not a provider, or whose provider mapping does not send the code to
// the source's upstream model, is refused here too, before anything is frozen.
func (s *Service) publishable(ctx context.Context, m *Model, v *Version) error {
	if v.BillingMode == BillingToken {
		for _, p := range []struct {
			key string
			v   *float64
		}{{"input_price", v.Prices.InputPrice}, {"output_price", v.Prices.OutputPrice},
			{"cache_read_price", v.Prices.CacheReadPrice}, {"cache_write_price", v.Prices.CacheWritePrice}} {
			if p.v == nil {
				return fmt.Errorf("%w: %w", ErrNotPublishable, invalid("prices."+p.key, "required to publish"))
			}
		}
	} else if v.Prices.PerRequestPrice == nil {
		return fmt.Errorf("%w: %w", ErrNotPublishable, invalid("prices.per_request_price", "required to publish"))
	}
	var srcs []SourceInput
	var fallbackIDs []int64
	primaryCount := 0
	for _, x := range v.Sources {
		if x.Enabled {
			role := normalizeSourceRole(x.SourceRole)
			srcs = append(srcs, SourceInput{
				AccountID:        x.AccountID,
				UpstreamModel:    x.UpstreamModel,
				Enabled:          true,
				SourceRole:       role,
				FallbackPriority: x.FallbackPriority,
			})
			if role == RoleFallback {
				fallbackIDs = append(fallbackIDs, x.AccountID)
			} else {
				primaryCount++
			}
		}
	}
	if primaryCount == 0 {
		return fmt.Errorf("%w: %w", ErrNotPublishable, invalid("sources", "at least one enabled primary source is required to publish"))
	}
	accs := newAccountSet(s.accounts, s.db)
	if err := accs.check(ctx, m.Platform, srcs); err != nil {
		return err
	}
	if err := s.checkOverflowFallbackSources(ctx, accs, srcs); err != nil {
		return err
	}
	for _, x := range srcs {
		if up, ok := mappingOf(accs.byID[x.AccountID].Credentials)[m.Code]; !ok || up != x.UpstreamModel {
			return sourceErr(x.AccountID, ErrNotInProviderMapping)
		}
	}
	if len(fallbackIDs) > 0 {
		if fn := s.fallbackCheck.Load(); fn != nil {
			if err := (*fn)(ctx, m.ID, fallbackIDs); err != nil {
				return err
			}
		}
	}
	return nil
}

// accessConflict refuses a code that the group allowlist cannot tell apart
// from a name of another served model (published, or queued for publication)
// unless both models are open to everybody: upstream's allowlist also admits
// candidate forms of an entry (the Claude -thinking suffix, an OpenAI
// reasoning-effort suffix, a models/ prefix; service.GroupModelAllowlist.Allows),
// so a granted code could be reached through a public one, the reverse, or
// one granted model through another one's holders.
//
// Every name of the model counts (its code and its aliases), against every
// name of the other served models (theirs too).
func accessConflict(ctx context.Context, q querier, modelID int64, code, access string) error {
	// Serialise with every other check-then-write of the same kind (a write
	// skew would let two models each pass against the other's old access).
	if err := lockNames(ctx, q); err != nil {
		return fmt.Errorf("gatex catalog: access conflicts: %w", err)
	}
	own, err := aliasNames(ctx, q, []int64{modelID})
	if err != nil {
		return err
	}
	return servedNameConflict(ctx, q, modelID, append([]string{code}, own[modelID]...), access, 0)
}

// servedNameConflict compares names (of model modelID, whose access is
// access) with every name of the other served models, except the alias row
// skipAlias (an alias being moved to modelID: it leaves its old model). Two
// models open to everybody may share candidate forms (anybody may call
// either); any other pair may not. The caller holds lockNames (it is taken
// again here, harmlessly).
func servedNameConflict(ctx context.Context, q querier, modelID int64, names []string, access string, skipAlias int64) error {
	if err := lockNames(ctx, q); err != nil {
		return fmt.Errorf("gatex catalog: access conflicts: %w", err)
	}
	rows, err := q.QueryContext(ctx, `SELECT m.code, m.access FROM gatex_models m
WHERE m.id <> $1 AND (m.status = 'published' OR m.pending_action = 'publish')
UNION ALL
SELECT a.alias, m.access FROM gatex_model_aliases a JOIN gatex_models m ON m.id = a.model_id
WHERE m.id <> $1 AND (m.status = 'published' OR m.pending_action = 'publish') AND a.id <> $2
ORDER BY 1`, modelID, skipAlias)
	if err != nil {
		return fmt.Errorf("gatex catalog: access conflicts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var other, otherAccess string
		if err := rows.Scan(&other, &otherAccess); err != nil {
			return err
		}
		if access == AccessAll && otherAccess == AccessAll {
			continue
		}
		for _, name := range names {
			if candidateForms(name, other) {
				return &AccessConflictError{Code: name, Other: other}
			}
		}
	}
	return rows.Err()
}

// dropConflicts is the last line against a variant collision (the checks at
// publish and access time can be raced, or a code can be renamed under a
// pending publication): every granted model of the target that is a candidate
// form of another model (open, or granted too) is taken out of the target and
// comes back as failed with an AccessConflictError, so the group serves
// neither it nor its route. The granted side is dropped, both sides when both
// are granted: failing closed. Two open models may share candidate forms.
func dropConflicts(t Target) (Target, map[int64]error) {
	bad := map[int64]error{}
	clash := func(a, b TargetModel) (string, string, bool) {
		for _, an := range a.Names() {
			for _, bn := range b.Names() {
				if candidateForms(an, bn) {
					return an, bn, true
				}
			}
		}
		return "", "", false
	}
	for i, a := range t.Models {
		for _, b := range t.Models[i+1:] {
			if a.Access == AccessAll && b.Access == AccessAll {
				continue
			}
			an, bn, ok := clash(a, b)
			if !ok {
				continue
			}
			if a.Access != AccessAll && bad[a.ModelID] == nil {
				bad[a.ModelID] = &AccessConflictError{Code: an, Other: bn}
			}
			if b.Access != AccessAll && bad[b.ModelID] == nil {
				bad[b.ModelID] = &AccessConflictError{Code: bn, Other: an}
			}
		}
	}
	if len(bad) == 0 {
		return t, nil
	}
	var out Target
	for _, m := range t.Models {
		if _, drop := bad[m.ModelID]; !drop {
			out.Models = append(out.Models, m)
		}
	}
	return out, bad
}

// candidateForms reports whether either code passes an allowlist that lists
// only the other.
func candidateForms(a, b string) bool {
	return service.GroupModelAllowlist{Enabled: true, Models: []string{b}}.Allows(a) ||
		service.GroupModelAllowlist{Enabled: true, Models: []string{a}}.Allows(b)
}

func bumpDesired(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE gatex_public_gateway SET desired_rev = desired_rev + 1, updated_at = NOW() WHERE id = 1`)
	return mapPG(err)
}

/* ---------------- state ---------------- */

// Gateway reads the public gateway row and the number of pending intents.
func (s *Service) Gateway(ctx context.Context) (*GatewayState, error) {
	return readGateway(ctx, s.db)
}

func readGateway(ctx context.Context, q querier) (*GatewayState, error) {
	var st GatewayState
	var gid, sgid, cid sql.NullInt64
	var sum []byte
	var at sql.NullTime
	err := q.QueryRowContext(ctx, `SELECT group_id, sub_group_id, channel_id, applied_summary, desired_rev, applied_rev, last_error, last_reconciled_at,
  (SELECT COUNT(*) FROM gatex_models WHERE pending_action IS NOT NULL),
  (SELECT COUNT(*) FROM gatex_subscription_plans WHERE group_id IS NULL)
FROM gatex_public_gateway WHERE id = 1`).Scan(&gid, &sgid, &cid, &sum, &st.DesiredRev, &st.AppliedRev, &st.LastError, &at, &st.PendingModels, &st.PendingPlans)
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: read public gateway: %w", err)
	}
	st.GroupID, st.SubGroupID, st.ChannelID = nullID(gid), nullID(sgid), nullID(cid)
	if at.Valid {
		t := at.Time
		st.LastReconciledAt = &t
	}
	if err := json.Unmarshal(sum, &st.Summary); err != nil {
		return nil, fmt.Errorf("gatex catalog: applied summary: %w", err)
	}
	return &st, nil
}

// intent is one model's contribution to the target, as read by Reconcile.
type intent struct {
	modelID   int64
	code      string
	action    string // "", publish, delist
	pendingID int64  // the pending version (publish)
}

// loadTarget reads the target from the catalog: published models keep their
// published version unless a delist is pending; a pending publish serves the
// pending version, falling back to the published one. Models for granted
// members are served like the others (Target). codes maps every model read to
// its code.
func loadTarget(ctx context.Context, q querier) (Target, []intent, map[int64]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, code, platform, access, status, published_version_id, pending_action, pending_version_id
FROM gatex_models WHERE status = 'published' OR pending_action IS NOT NULL ORDER BY code`)
	if err != nil {
		return Target{}, nil, nil, err
	}
	type row struct {
		m        TargetModel
		status   string
		pub, pv  sql.NullInt64
		action   sql.NullString
		serve    int64
		fallback int64
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.m.ModelID, &r.m.Code, &r.m.Platform, &r.m.Access, &r.status, &r.pub, &r.action, &r.pv); err != nil {
			_ = rows.Close()
			return Target{}, nil, nil, err
		}
		rs = append(rs, r)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return Target{}, nil, nil, err
	}
	var ids []int64
	var intents []intent
	codes := make(map[int64]string, len(rs))
	for i := range rs {
		r := &rs[i]
		codes[r.m.ModelID] = r.m.Code
		in := intent{modelID: r.m.ModelID, code: r.m.Code, action: r.action.String}
		published := r.status == StatusPublished && r.pub.Valid
		switch {
		case r.action.String == PendingDelist:
		case r.action.String == PendingPublish && r.pv.Valid:
			r.serve, in.pendingID = r.pv.Int64, r.pv.Int64
			if published && r.pub.Int64 != r.pv.Int64 {
				r.fallback = r.pub.Int64
			}
		case published:
			r.serve = r.pub.Int64
		}
		for _, id := range []int64{r.serve, r.fallback} {
			if id != 0 {
				ids = append(ids, id)
			}
		}
		intents = append(intents, in)
	}
	vs, err := loadVersions(ctx, q, ids)
	if err != nil {
		return Target{}, nil, nil, err
	}
	mids := make([]int64, 0, len(rs))
	for i := range rs {
		mids = append(mids, rs[i].m.ModelID)
	}
	aliases, err := aliasNames(ctx, q, mids)
	if err != nil {
		return Target{}, nil, nil, err
	}
	for i := range rs {
		rs[i].m.Aliases = aliases[rs[i].m.ModelID]
	}
	build := func(base TargetModel, v *Version) TargetModel {
		m := base
		m.BillingMode, m.Prices, m.Sources = v.BillingMode, v.Prices, nil
		for _, x := range v.Sources {
			if x.Enabled {
				m.Sources = append(m.Sources, TargetSource{AccountID: x.AccountID, Upstream: x.UpstreamModel})
			}
		}
		return m
	}
	var t Target
	for _, r := range rs {
		v := vs[r.serve]
		if r.serve == 0 || v == nil {
			continue
		}
		m := build(r.m, v)
		m.Pending = r.action.String == PendingPublish
		if fv := vs[r.fallback]; r.fallback != 0 && fv != nil {
			f := build(r.m, fv)
			m.Fallback = &f
		}
		t.Models = append(t.Models, m)
	}
	sort.Slice(t.Models, func(i, j int) bool { return t.Models[i].Code < t.Models[j].Code })
	return t, intents, codes, nil
}

/* ---------------- reconcile ---------------- */

// Reconcile brings upstream to the target state and records it. Safe to call
// at any time and from several instances (an in-process mutex, then a
// cluster-wide advisory lock on a dedicated connection; upstream's own writes
// use other pooled connections, and only one per process waits for the lock).
// It runs detached from ctx's cancellation, bounded by ReconcileTimeout, and
// records its outcome on the models and the gateway whatever happens. Models
// that could not be applied come back as a ModelFailures (wrapped in
// ErrReconcileFailed); the others converged.
func (s *Service) Reconcile(ctx context.Context) (*ReconcileResult, error) {
	if s.up == nil {
		return nil, ErrNoUpstream
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ReconcileTimeout)
	defer cancel()
	// What the public group serves (or its id) may have changed: the member
	// grants snapshot reloads once the lock is released.
	defer s.notifyChange(ctx)
	s.reconMu.Lock()
	defer s.reconMu.Unlock()
	res := &ReconcileResult{}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return res, s.recordFailure(ctx, s.db, nil, nil, nil, stepErr("reconcile connection", err))
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1::int4, $2::int4)`, PublishLockNamespace, PublishLockKey); err != nil {
		return res, s.recordFailure(ctx, s.db, nil, nil, nil, stepErr("reconcile lock", err))
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1::int4, $2::int4)`, PublishLockNamespace, PublishLockKey)
	}()

	st, err := readGateway(ctx, conn)
	if err != nil {
		return res, s.recordFailure(ctx, conn, nil, nil, nil, stepErr("read public gateway", err))
	}
	target, intents, codes, err := loadTarget(ctx, conn)
	if err != nil {
		return res, s.recordFailure(ctx, conn, nil, nil, nil, stepErr("read catalog", err))
	}
	plans, err := loadPlans(ctx, conn)
	if err != nil {
		return res, s.recordFailure(ctx, conn, nil, nil, nil, stepErr("read subscription plans", err))
	}
	target, conflicts := dropConflicts(target)
	failed := map[int64]error{}
	for id, e := range conflicts {
		failed[id] = e
	}
	r := &reconciler{s: s, conn: conn, st: st, target: target, codes: codes, res: res, specs: specsOf(plans),
		accts: map[int64]*acctState{}, srcFail: map[srcKey]error{}, failed: failed,
		next: Summary{Routes: map[string]string{}, Pricing: map[string]PricingSummary{}, Aliases: map[string]string{}, Accounts: map[string]AccountSummary{}}}
	if rerr := r.run(ctx); rerr != nil {
		r.report()
		return res, s.recordFailure(ctx, conn, intents, r.failed, codes, rerr)
	}
	r.report()
	if err := s.recordOutcome(ctx, conn, st.DesiredRev, r, intents); err != nil {
		return res, s.recordFailure(ctx, conn, intents, r.failed, codes, stepErr("record outcome", err))
	}
	if len(r.failed) > 0 {
		return res, fmt.Errorf("%w: %w", ErrReconcileFailed, &ModelFailures{Errs: r.failed})
	}
	return res, nil
}

// recordFailure keeps every intent and stamps the error on the gateway and on
// the models with an intent (a model's own failure, when it has one, else the
// run's). intents nil (the catalog could not be read): every model with an
// intent. It runs detached from cancellation and returns cause wrapped in
// ErrReconcileFailed.
func (s *Service) recordFailure(ctx context.Context, q querier, intents []intent, failed map[int64]error, codes map[int64]string, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	msg := truncate(PublicMessage(cause), 1000)
	if _, err := q.ExecContext(ctx, `UPDATE gatex_public_gateway SET last_error = $1, updated_at = NOW() WHERE id = 1`, msg); err != nil {
		s.log.Error("gatex catalog: record reconcile failure", "error", err)
	}
	if intents == nil {
		if _, err := q.ExecContext(ctx, `UPDATE gatex_models SET last_publish_error = $1 WHERE pending_action IS NOT NULL`, msg); err != nil {
			s.log.Error("gatex catalog: record publish errors", "error", err)
		}
	}
	for _, in := range intents {
		if in.action == "" {
			continue
		}
		m := msg
		if e := failed[in.modelID]; e != nil {
			m = truncate(PublicMessage(e), 1000)
		}
		if _, err := q.ExecContext(ctx, `UPDATE gatex_models SET last_publish_error = $2 WHERE id = $1 AND pending_action IS NOT NULL`, in.modelID, m); err != nil {
			s.log.Error("gatex catalog: record publish error", "model_id", in.modelID, "error", err)
		}
	}
	s.log.Error("gatex catalog: reconcile failed", "error", cause, "models_failed", len(failed))
	return fmt.Errorf("%w: %w", ErrReconcileFailed, cause)
}

// recordOutcome records a run that got through every shared step: the intents
// of the models that converged are applied (each only if it is still the same
// intent: a newer one waits for its own run), the failed models keep theirs
// and show why, and the summary (GateX's ownership record) is stored. The
// gateway counts as converged (applied_rev, no last_error) only when nothing
// failed. One transaction on the lock connection.
func (s *Service) recordOutcome(ctx context.Context, conn *sql.Conn, desired int64, r *reconciler, intents []intent) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	raw, err := json.Marshal(r.next)
	if err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res := r.res
	for _, in := range intents {
		if _, bad := r.failed[in.modelID]; bad {
			continue
		}
		var n int64
		switch in.action {
		case PendingPublish:
			x, err := tx.ExecContext(ctx, `UPDATE gatex_models SET status = 'published', published_version_id = pending_version_id,
  pending_action = NULL, pending_version_id = NULL, last_publish_error = '', published_at = NOW(),
  row_version = row_version + 1, updated_at = NOW()
WHERE id = $1 AND pending_action = 'publish' AND pending_version_id = $2`, in.modelID, in.pendingID)
			if err != nil {
				return mapPG(err)
			}
			if n, _ = x.RowsAffected(); n == 1 {
				res.Published = append(res.Published, in.modelID)
			}
		case PendingDelist:
			x, err := tx.ExecContext(ctx, `UPDATE gatex_models SET status = 'delisted', pending_action = NULL, last_publish_error = '',
  row_version = row_version + 1, updated_at = NOW()
WHERE id = $1 AND pending_action = 'delist'`, in.modelID)
			if err != nil {
				return mapPG(err)
			}
			if n, _ = x.RowsAffected(); n == 1 {
				res.Delisted = append(res.Delisted, in.modelID)
			}
		}
	}
	failedIDs := make([]int64, 0, len(r.failed))
	for id, e := range r.failed {
		failedIDs = append(failedIDs, id)
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET last_publish_error = $2 WHERE id = $1`, id, truncate(PublicMessage(e), 1000)); err != nil {
			return mapPG(err)
		}
	}
	// A model without an intent that served fine this time loses an old error.
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_models SET last_publish_error = ''
WHERE pending_action IS NULL AND last_publish_error <> '' AND NOT (id = ANY($1))`, pq.Array(failedIDs)); err != nil {
		return mapPG(err)
	}
	if len(r.failed) == 0 {
		_, err = tx.ExecContext(ctx, `UPDATE gatex_public_gateway SET applied_summary = $1, applied_rev = GREATEST(applied_rev, $2),
  last_error = '', last_reconciled_at = NOW(), updated_at = NOW() WHERE id = 1`, string(raw), desired)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE gatex_public_gateway SET applied_summary = $1, last_error = $2,
  last_reconciled_at = NOW(), updated_at = NOW() WHERE id = 1`, string(raw), truncate(failureSummary(r.failed, r.codes), 1000))
	}
	if err != nil {
		return mapPG(err)
	}
	return tx.Commit()
}

// failureSummary is the gateway's last_error for a run in which models failed:
// "code: reason; ...", by code.
func failureSummary(failed map[int64]error, codes map[int64]string) string {
	parts := make([]string, 0, len(failed))
	for id, e := range failed {
		code := codes[id]
		if code == "" {
			code = fmt.Sprintf("model %d", id)
		}
		parts = append(parts, code+": "+PublicMessage(e))
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

// srcKey names one source of one model version: the model, the account and
// the upstream model it is asked for there.
type srcKey struct {
	model    int64
	account  int64
	upstream string
}

// acctState is one account as the run sees it.
type acctState struct {
	a       *service.Account // nil: the account is gone
	rec     AccountSummary   // the last record of it (zero: none)
	hasRec  bool
	managed bool
	// err: the account could not be read or written; it is left as it is and
	// the models on it fail.
	err  error
	plan accountPlan
}

type reconciler struct {
	s      *Service
	conn   *sql.Conn
	st     *GatewayState
	target Target // from the catalog
	eff    Target // what is served this run (failures settled)
	codes  map[int64]string
	next   Summary
	res    *ReconcileResult
	// specs are the groups that serve the catalog: specs[0] the public group
	// (balance), then one per subscription plan. gs are those groups as last
	// read or written, index for index. They are kept equal: allowlist,
	// routes, channel binding, source accounts.
	specs []groupSpec
	gs    []*service.Group

	ids     []int64 // the accounts to visit, sorted
	accts   map[int64]*acctState
	srcFail map[srcKey]error
	failed  map[int64]error // model id -> why it could not be applied
}

func (r *reconciler) change(format string, args ...any) {
	r.res.Changes = append(r.res.Changes, fmt.Sprintf(format, args...))
}

// failModel records a model's first failure.
func (r *reconciler) failModel(id int64, err error) {
	if _, ok := r.failed[id]; !ok {
		r.failed[id] = err
	}
}

// report copies the failures into the result.
func (r *reconciler) report() {
	if len(r.failed) == 0 {
		return
	}
	r.res.Failed = make(map[int64]string, len(r.failed))
	for id, e := range r.failed {
		r.res.Failed[id] = PublicMessage(e)
	}
}

func (r *reconciler) run(ctx context.Context) error {
	if err := r.ensureGateway(ctx); err != nil {
		return err
	}
	if err := r.readAccounts(ctx); err != nil {
		return err
	}
	want := r.eff.Allowlist()
	// Close first: codes that must leave the allowlist leave before anything
	// they depend on is removed. A group the run just made starts closed (the
	// sentinel) and opens last like the other.
	adds := false
	for i, g := range r.gs {
		cur := g.ModelAllowlist.Models
		kept := intersect(cur, want)
		if len(kept) == 0 {
			kept = []string{NoModelsSentinel}
		}
		if err := r.setAllowlist(ctx, i, kept); err != nil {
			return stepErr(r.groupLabel(i)+" allowlist (close)", err)
		}
		adds = adds || r.adds(cur, want)
	}
	if adds {
		r.accounts(ctx)
		// An account that could not be written leaves its queued models out
		// (or on their published version) for the rest of the run.
		r.settle()
		want = r.eff.Allowlist()
		// An alias moving to another model never bills one model's calls at
		// the other's lower price: its price entry is the higher of the two
		// until its route is rewritten, or (billing modes differ) its route
		// goes first and the alias is refused until both are written again.
		rt := r.eff.RetargetsFrom(r.st.Summary)
		if len(rt.Unroute) > 0 {
			if err := r.unroute(ctx, rt.Unroute); err != nil {
				return err
			}
		}
		if err := r.channel(ctx, rt.Hold); err != nil {
			return err
		}
		if err := r.routes(ctx); err != nil {
			return err
		}
		if len(rt.Hold) > 0 {
			if err := r.channel(ctx, nil); err != nil {
				return err
			}
		}
	} else {
		if err := r.routes(ctx); err != nil {
			return err
		}
		if err := r.channel(ctx, nil); err != nil {
			return err
		}
		r.accounts(ctx)
	}
	// Open last.
	for i := range r.gs {
		if err := r.setAllowlist(ctx, i, want); err != nil {
			return stepErr(r.groupLabel(i)+" allowlist (open)", err)
		}
	}
	r.next.Allowlist = want
	return nil
}

// groupLabel names gs[i] in steps and changes.
func (r *reconciler) groupLabel(i int) string { return r.specs[i].label }

// groupIDs are the ids of gs, the public group first.
func (r *reconciler) groupIDs() []int64 {
	out := make([]int64, 0, len(r.gs))
	for _, g := range r.gs {
		out = append(out, g.ID)
	}
	return out
}

// adds reports whether the target adds anything: a name to the allowlist, or
// a route (or an alias's new model), a price or a source account that is not
// applied yet.
func (r *reconciler) adds(cur, want []string) bool {
	if len(minus(want, cur)) > 0 {
		return true
	}
	prev := r.st.Summary
	for name, w := range r.eff.RouteWants() {
		if _, ok := prev.Routes[name]; !ok || prev.routeUpstream(name) != w.Upstream {
			return true
		}
	}
	for name, w := range r.eff.PricingWants() {
		if p, ok := prev.Pricing[name]; !ok || p.BillingMode != w.BillingMode || !p.Prices.Equal(w.Prices) {
			return true
		}
	}
	for id := range r.eff.AccountWants() {
		if _, ok := prev.Accounts[accountKey(id)]; !ok {
			return true
		}
	}
	return false
}

// failedSources is, for one model version, the accounts whose source failed.
func (r *reconciler) failedSources(m TargetModel) map[int64]error {
	bad := map[int64]error{}
	for _, x := range m.Sources {
		if st := r.accts[x.AccountID]; st != nil && st.err != nil {
			bad[x.AccountID] = st.err
			continue
		}
		if e, ok := r.srcFail[srcKey{m.ModelID, x.AccountID, x.Upstream}]; ok {
			bad[x.AccountID] = e
		}
	}
	return bad
}

func firstByAccount(bad map[int64]error) error {
	var ids []int64
	for id := range bad {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return bad[ids[0]]
}

// settle computes what is served this run from the catalog's target and the
// failures known so far. A model with a failed source fails; a queued version
// falls back to the published one (or, never published, is not served yet);
// what is served keeps only its working sources.
func (r *reconciler) settle() {
	r.eff = Target{}
	for _, m := range r.target.Models {
		v := m
		bad := r.failedSources(v)
		if len(bad) > 0 {
			r.failModel(v.ModelID, firstByAccount(bad))
			if v.Pending {
				if v.Fallback == nil {
					continue
				}
				v = *v.Fallback
				bad = r.failedSources(v)
			}
			var keep []TargetSource
			for _, x := range v.Sources {
				if _, b := bad[x.AccountID]; !b {
					keep = append(keep, x)
				}
			}
			v.Sources = keep
		}
		r.eff.Models = append(r.eff.Models, v)
	}
}

// readAccounts reads every account the run may touch (sources of every
// version in play, the accounts GateX has a record of, the accounts in the
// public group) and plans each one, until the served target stops changing:
// a source that cannot be served is dropped (settle), which changes what the
// other accounts are asked for. Nothing is written here.
func (r *reconciler) readAccounts(ctx context.Context) error {
	var inGroup []int64
	for i, g := range r.gs {
		ids, err := r.s.groupAccountIDs(ctx, g.ID)
		if err != nil {
			return stepErr("read "+r.specs[i].what+" accounts", err)
		}
		inGroup = append(inGroup, ids...)
	}
	idset := map[int64]bool{}
	for _, m := range r.target.Models {
		for _, x := range m.Sources {
			idset[x.AccountID] = true
		}
		if m.Fallback != nil {
			for _, x := range m.Fallback.Sources {
				idset[x.AccountID] = true
			}
		}
	}
	for k := range r.st.Summary.Accounts {
		var id int64
		if _, err := fmt.Sscan(k, &id); err == nil && id > 0 {
			idset[id] = true
		}
	}
	for _, id := range inGroup {
		idset[id] = true
	}
	for id := range idset {
		r.ids = append(r.ids, id)
	}
	sort.Slice(r.ids, func(i, j int) bool { return r.ids[i] < r.ids[j] })
	managed, err := managedAccounts(ctx, r.conn, r.ids)
	if err != nil {
		return stepErr("read provider accounts", err)
	}
	for _, id := range r.ids {
		st := &acctState{managed: managed[id]}
		st.rec, st.hasRec = r.st.Summary.Accounts[accountKey(id)]
		a, err := r.s.up.GetAccount(ctx, id)
		switch {
		case errors.Is(err, service.ErrAccountNotFound):
		case err != nil:
			st.err = sourceErr(id, stepErr("read account", err))
		default:
			st.a = a
		}
		r.accts[id] = st
	}
	for guard := 0; guard < 1000; guard++ {
		r.settle()
		wants := r.eff.AccountWants()
		byCode := map[string]int64{}
		for _, m := range r.eff.Models {
			byCode[m.Code] = m.ModelID
		}
		grew := false
		for _, id := range r.ids {
			st := r.accts[id]
			if st.a == nil || st.err != nil {
				continue
			}
			st.plan = planAccount(mappingOf(st.a.Credentials), st.managed, wants[id])
			for code, e := range st.plan.failed {
				k := srcKey{byCode[code], id, wants[id][code]}
				if _, seen := r.srcFail[k]; !seen {
					r.srcFail[k] = sourceErr(id, e)
					grew = true
				}
			}
		}
		if !grew {
			return nil
		}
	}
	return errors.New("gatex catalog: account planning did not settle")
}

// ensureGateway makes sure the public group and its channel exist with the
// settings publication relies on. The group is created on the first
// reconciliation (never by SQL) and its id stored at once; creating (or
// adopting) it also queues every member row for projection, which adds it to
// their allowed groups (models design §4 M0). A group or channel GateX made
// but did not record (a run that stopped in between) is found by name and
// adopted; a recorded one that was deleted is replaced.
func (r *reconciler) ensureGateway(ctx context.Context) error {
	up := r.s.up
	r.gs = make([]*service.Group, len(r.specs))
	for i := range r.specs {
		g, err := r.ensureGroup(ctx, i)
		if err != nil {
			return err
		}
		r.gs[i] = g
	}
	r.next.GroupID = r.gs[0].ID
	for i, sp := range r.specs[1:] {
		gid := r.gs[i+1].ID
		r.next.PlanGroupIDs = append(r.next.PlanGroupIDs, gid)
		if sp.name == SubscriptionGroupName {
			r.next.SubGroupID = gid
		}
	}

	var ch *service.Channel
	if r.st.ChannelID != nil {
		got, err := up.GetChannel(ctx, *r.st.ChannelID)
		switch {
		case errors.Is(err, service.ErrChannelNotFound):
			r.change("channel %d is gone", *r.st.ChannelID)
		case err != nil:
			return stepErr(fmt.Sprintf("read public channel %d", *r.st.ChannelID), err)
		default:
			ch = got
		}
	}
	if ch == nil {
		found, err := up.FindChannelByName(ctx, PublicChannelName)
		if err != nil {
			return stepErr("find public channel", err)
		}
		switch {
		case found != nil && !madeByGateX(found.Description):
			return stepErr(fmt.Sprintf("public channel %d", found.ID), ErrForeignPublicObject)
		case found != nil:
			ch = found
			r.change("channel %d adopted", ch.ID)
		default:
			ch, err = up.CreateChannel(ctx, &service.CreateChannelInput{
				Name:               PublicChannelName,
				Description:        "GateX 模型目录的定价渠道，由 GateX 发布对账维护，请勿手工修改。" + PublicMarker,
				GroupIDs:           r.groupIDs(),
				BillingModelSource: service.BillingModelSourceRequested,
				RestrictModels:     true,
			})
			if err != nil {
				return stepErr("create public channel", err)
			}
			r.change("channel %d created", ch.ID)
		}
		if _, err := r.conn.ExecContext(ctx, `UPDATE gatex_public_gateway SET channel_id = $1, updated_at = NOW() WHERE id = 1`, ch.ID); err != nil {
			return stepErr(fmt.Sprintf("store public channel %d", ch.ID), err)
		}
		r.st.ChannelID = &ch.ID
	}
	r.next.ChannelID = ch.ID
	return nil
}

// ensureGroup makes sure gs[i] exists with the settings publication relies
// on: found by its stored id, else adopted by name (a run that stopped before
// recording it), else created; its id is recorded at once. A plan's group
// enforces the plan's quota (daily / weekly / monthly limits): made with it,
// restored when it differs.
func (r *reconciler) ensureGroup(ctx context.Context, i int) (*service.Group, error) {
	up := r.s.up
	spec := r.specs[i]
	stored := r.st.GroupID
	if spec.plan != nil {
		stored = spec.plan.GroupID
	}
	var g *service.Group
	if stored != nil {
		got, err := up.GetGroup(ctx, *stored)
		switch {
		case errors.Is(err, service.ErrGroupNotFound):
			r.change("%s %d is gone", r.groupLabel(i), *stored)
		case err != nil:
			return nil, stepErr(fmt.Sprintf("read %s %d", spec.what, *stored), err)
		default:
			g = got
		}
	}
	if g == nil {
		found, err := up.FindGroupByName(ctx, spec.name)
		if err != nil {
			return nil, stepErr("find "+spec.what, err)
		}
		switch {
		case found != nil && (!madeByGateX(found.Description) || found.Platform != service.PlatformComposite):
			return nil, stepErr(fmt.Sprintf("%s %d", spec.what, found.ID), ErrForeignPublicObject)
		case found != nil:
			g = found
			r.change("%s %d adopted", r.groupLabel(i), g.ID)
		default:
			in := &service.CreateGroupInput{
				Name:                  spec.name,
				Description:           spec.description,
				Platform:              service.PlatformComposite,
				RateMultiplier:        1,
				IsExclusive:           true,
				SubscriptionType:      spec.subscriptionType,
				AllowMessagesDispatch: true,
				ModelAllowlist:        service.GroupModelAllowlist{Enabled: true, Models: []string{NoModelsSentinel}},
			}
			if spec.plan != nil {
				in.DailyLimitUSD, in.WeeklyLimitUSD, in.MonthlyLimitUSD = spec.plan.Limits.Daily, spec.plan.Limits.Weekly, spec.plan.Limits.Monthly
			}
			g, err = up.CreateGroup(ctx, in)
			if err != nil {
				return nil, stepErr("create "+spec.what, err)
			}
			r.change("%s %d created", r.groupLabel(i), g.ID)
		}
		if err := r.storeGroup(ctx, i, g.ID); err != nil {
			return nil, err
		}
		id := g.ID
		if spec.plan == nil {
			r.st.GroupID = &id
		} else {
			spec.plan.GroupID = &id
		}
	}
	gid := g.ID
	quota := spec.plan != nil && !spec.plan.Limits.matches(g)
	if !g.AllowMessagesDispatch || g.RateMultiplier != 1 || g.Status != service.StatusActive || !g.ModelAllowlist.Enabled || len(g.ModelPricing) > 0 ||
		groupType(g) != spec.subscriptionType || quota {
		t, one := true, 1.0
		al := g.ModelAllowlist
		if !al.Enabled || len(al.Models) == 0 {
			al = service.GroupModelAllowlist{Enabled: true, Models: []string{NoModelsSentinel}}
		}
		in := &service.UpdateGroupInput{AllowMessagesDispatch: &t, RateMultiplier: &one, Status: service.StatusActive, ModelAllowlist: &al}
		if len(g.ModelPricing) > 0 {
			// The group's own prices override the channel's (the catalog's).
			none := []service.ChannelModelPricing{}
			in.ModelPricing = &none
		}
		if groupType(g) != spec.subscriptionType {
			// A key on the public group is billed by balance, on a plan's group
			// by subscription: the type is what tells them.
			in.SubscriptionType = spec.subscriptionType
		}
		if quota {
			in.DailyLimitUSD, in.WeeklyLimitUSD, in.MonthlyLimitUSD = spec.plan.Limits.ForUpdate()
		}
		var err error
		if g, err = up.UpdateGroup(ctx, gid, in); err != nil {
			return nil, stepErr(spec.what+" settings", err)
		}
		r.change("%s %d settings restored", r.groupLabel(i), gid)
	}
	return g, nil
}

// groupType is a group's subscription type (upstream reads "" as standard).
func groupType(g *service.Group) string {
	if g.SubscriptionType == "" {
		return service.SubscriptionTypeStandard
	}
	return g.SubscriptionType
}

// storeGroup records gs[i]'s id on the lock connection. The public group's
// also queues every member row, in the same transaction: projection adds it
// to their allowed groups (models design §4 M0). A plan's group needs no
// projection: a member binds a key to it with an active subscription. The
// first plan's group (SubscriptionGroupName) is also the gateway's
// sub_group_id, for the version before plans.
func (r *reconciler) storeGroup(ctx context.Context, i int, gid int64) error {
	if sp := r.specs[i]; sp.plan != nil {
		if _, err := r.conn.ExecContext(ctx, `UPDATE gatex_subscription_plans SET group_id = $1, updated_at = NOW() WHERE id = $2`, gid, sp.plan.ID); err != nil {
			return stepErr(fmt.Sprintf("store %s %d", sp.what, gid), err)
		}
		if sp.name == SubscriptionGroupName {
			if _, err := r.conn.ExecContext(ctx, `UPDATE gatex_public_gateway SET sub_group_id = $1, updated_at = NOW() WHERE id = 1`, gid); err != nil {
				return stepErr(fmt.Sprintf("store %s %d", sp.what, gid), err)
			}
		}
		return nil
	}

	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_public_gateway SET group_id = $1, updated_at = NOW() WHERE id = 1`, gid); err != nil {
		return stepErr(fmt.Sprintf("store public group %d", gid), err)
	}
	if err := store.EnqueueAllMembers(ctx, tx, "public_gateway_created"); err != nil {
		return stepErr("queue member projection", err)
	}
	return tx.Commit()
}

func (r *reconciler) setAllowlist(ctx context.Context, i int, models []string) error {
	cur := r.gs[i]
	if sameStringSet(cur.ModelAllowlist.Models, models) && cur.ModelAllowlist.Enabled {
		return nil
	}
	al := service.GroupModelAllowlist{Enabled: true, Models: append([]string{}, models...)}
	g, err := r.s.up.UpdateGroup(ctx, cur.ID, &service.UpdateGroupInput{ModelAllowlist: &al})
	if err != nil {
		return err
	}
	r.gs[i] = g
	r.change("%s allowlist = %s", r.groupLabel(i), strings.Join(models, ","))
	return nil
}

// accounts writes every account as planned: a source account is in the
// public groups (gs); every other account leaves them. An account that cannot be written fails the
// models on it (accountFailed) and the others go on.
func (r *reconciler) accounts(ctx context.Context) {
	wants := r.eff.AccountWants()
	for _, id := range r.ids {
		st := r.accts[id]
		switch {
		case st.err != nil:
			r.accountFailed(id, st, wants[id], st.err)
		case st.a == nil:
			if len(wants[id]) > 0 {
				r.s.log.Warn("gatex catalog: a source account is gone; its models are served by their other sources", "account_id", id)
			}
			if err := r.persistAccount(ctx, id, AccountSummary{}, false); err != nil {
				r.accountFailed(id, st, wants[id], sourceErr(id, stepErr("record account", err)))
			}
		default:
			if err := r.writeAccount(ctx, id, st, wants[id]); err != nil {
				r.accountFailed(id, st, wants[id], err)
			}
		}
	}
}

// accountFailed keeps the account's last record and fails every model it
// serves.
func (r *reconciler) accountFailed(id int64, st *acctState, want map[string]string, err error) {
	if st.hasRec {
		r.next.Accounts[accountKey(id)] = st.rec
	}
	byCode := map[string]int64{}
	for _, m := range r.eff.Models {
		byCode[m.Code] = m.ModelID
	}
	for code, up := range want {
		mid, ok := byCode[code]
		if !ok {
			continue
		}
		r.failModel(mid, err)
		r.srcFail[srcKey{mid, id, up}] = err
	}
	r.s.log.Error("gatex catalog: account not reconciled", "account_id", id, "error", err)
}

// writeAccount applies one account's plan. It writes only the group binding
// (the account's group list, read again just before, with the public group
// added or removed): never credentials or extras, which belong to the provider
// record (including the Responses WebSocket flags).
func (r *reconciler) writeAccount(ctx context.Context, id int64, st *acctState, want map[string]string) error {
	up := r.s.up
	gids := r.groupIDs()
	needs := len(want) > 0
	differs := false
	for _, gid := range gids {
		differs = differs || containsID(st.a.GroupIDs, gid) != needs
	}
	if differs {
		fresh, err := up.GetAccount(ctx, id)
		if err != nil {
			return sourceErr(id, stepErr("read account", err))
		}
		groups := fresh.GroupIDs
		for _, gid := range gids {
			groups = withoutID(groups, gid)
		}
		if needs {
			groups = append(groups, gids...)
		}
		if _, err := up.UpdateAccount(ctx, id, &service.UpdateAccountInput{GroupIDs: &groups, SkipMixedChannelCheck: true}); err != nil {
			return sourceErr(id, stepErr("update account groups", err))
		}
		r.change("account %d: public group=%v", id, needs)
	}
	sum := st.plan.sum
	if needs {
		r.next.Accounts[accountKey(id)] = sum
	}
	// Record it at once: a later step may fail, and drift must know the
	// account was bound.
	if err := r.persistAccount(ctx, id, sum, needs); err != nil {
		return sourceErr(id, stepErr("record account", err))
	}
	return nil
}

// persistAccount writes one account's part of the applied summary at once
// (keep=false drops it: the account is no longer a source).
func (r *reconciler) persistAccount(ctx context.Context, id int64, sum AccountSummary, keep bool) error {
	key := accountKey(id)
	if !keep {
		_, err := r.conn.ExecContext(ctx, `UPDATE gatex_public_gateway SET applied_summary = applied_summary #- ARRAY['accounts', $1::text]
WHERE id = 1 AND applied_summary->'accounts' ? $1::text`, key)
		return err
	}
	raw, err := json.Marshal(sum)
	if err != nil {
		return err
	}
	_, err = r.conn.ExecContext(ctx, `UPDATE gatex_public_gateway SET applied_summary = applied_summary ||
  jsonb_build_object('accounts', COALESCE(applied_summary->'accounts', '{}'::jsonb) || jsonb_build_object($1::text, $2::jsonb))
WHERE id = 1`, key, string(raw))
	return err
}

// channel: restricted to the catalog codes, billed by the requested model, one
// pricing entry per code, no channel-level mapping, bound to the group only.
// hold overrides the price of the names in it (Retarget.Hold).
func (r *reconciler) channel(ctx context.Context, hold map[string]PricingSummary) error {
	up := r.s.up
	cid := r.next.ChannelID
	ch, err := up.GetChannel(ctx, cid)
	if err != nil {
		return stepErr(fmt.Sprintf("read public channel %d", cid), err)
	}
	prices := r.eff.PricingWants()
	for name, p := range hold {
		prices[name] = p
	}
	want := pricingList(prices)
	for name, p := range prices {
		r.next.Pricing[name] = p
	}
	groups := r.groupIDs()
	if channelMatches(ch, groups, r.next.Pricing) {
		return nil
	}
	t := true
	if _, err := up.UpdateChannel(ctx, cid, &service.UpdateChannelInput{
		Status: service.StatusActive, GroupIDs: &groups, RestrictModels: &t,
		BillingModelSource: service.BillingModelSourceRequested, ModelPricing: &want,
		ModelMapping: map[string]map[string]string{},
	}); err != nil {
		return stepErr("update public channel", err)
	}
	r.change("channel %d: %d prices", cid, len(want))
	return nil
}

// channelMatches compares a channel with the wanted settings and pricing.
func channelMatches(ch *service.Channel, gids []int64, pricing map[string]PricingSummary) bool {
	if ch.Status != service.StatusActive || !ch.RestrictModels || ch.BillingModelSource != service.BillingModelSourceRequested {
		return false
	}
	if !sameIDSet(ch.GroupIDs, gids) {
		return false
	}
	for _, m := range ch.ModelMapping {
		if len(m) > 0 {
			return false
		}
	}
	return len(pricingDiff(ch.ModelPricing, pricing)) == 0
}

// pricingDiff lists the codes whose channel pricing differs from the wanted
// one (missing, extra, or other values).
func pricingDiff(have []service.ChannelModelPricing, want map[string]PricingSummary) []string {
	got := map[string]service.ChannelModelPricing{}
	var out []string
	for _, p := range have {
		if len(p.Models) != 1 {
			out = append(out, strings.Join(p.Models, "+"))
			continue
		}
		got[p.Models[0]] = p
	}
	for code, w := range want {
		p, ok := got[code]
		if !ok || p.Platform != w.Platform || string(p.BillingMode) != w.BillingMode || len(p.Intervals) > 0 ||
			!(Prices{InputPrice: p.InputPrice, OutputPrice: p.OutputPrice, CacheWritePrice: p.CacheWritePrice,
				CacheReadPrice: p.CacheReadPrice, PerRequestPrice: p.PerRequestPrice,
				TimePricing: timePricingOf(p.TimePricing)}).Equal(w.Prices) {
			out = append(out, code)
		}
	}
	for code := range got {
		if _, ok := want[code]; !ok {
			out = append(out, code)
		}
	}
	sort.Strings(out)
	return out
}

// routes: one enabled exact route per public name to the model's platform (a
// name without a route is a 400 in a composite group): a code's route sends
// the code on, an alias's route rewrites the request to its model's code
// (upstream's composite middleware does it before any handler reads the
// body). Nothing else.
func (r *reconciler) routes(ctx context.Context) error {
	want := r.eff.RouteWants()
	for i, g := range r.gs {
		if err := r.routesOf(ctx, i, g.ID, want); err != nil {
			return err
		}
	}
	for name, w := range want {
		r.next.Routes[name] = w.Platform
	}
	for alias, code := range r.eff.AliasesOf() {
		r.next.Aliases[alias] = code
	}
	return nil
}

// routesOf makes one group's routes the wanted ones. The subscription
// group's steps and changes say so; the public group's keep their words.
func (r *reconciler) routesOf(ctx context.Context, i int, gid int64, want map[string]RouteWant) error {
	up := r.s.up
	on := ""
	if i > 0 {
		on = " (" + r.groupLabel(i) + ")"
	}
	have, err := up.ListCompositeRoutes(ctx, gid)
	if err != nil {
		return stepErr("list routes"+on, err)
	}
	done := map[string]bool{}
	for _, rt := range have {
		w, ok := want[rt.PublicModel]
		switch {
		case ok && !done[rt.PublicModel] && routeMatches(rt, w.Platform, w.Upstream):
			done[rt.PublicModel] = true
		case ok && !done[rt.PublicModel]:
			if _, err := up.UpdateCompositeRoute(ctx, gid, rt.ID, routeInput(rt.PublicModel, w)); err != nil {
				return stepErr("update route "+rt.PublicModel+on, err)
			}
			done[rt.PublicModel] = true
			r.change("route %s updated%s", rt.PublicModel, on)
		default:
			if err := up.DeleteCompositeRoute(ctx, gid, rt.ID); err != nil {
				return stepErr("delete route "+rt.PublicModel+on, err)
			}
			r.change("route %s deleted%s", rt.PublicModel, on)
		}
	}
	for _, name := range sortedKeys(want) {
		if done[name] {
			continue
		}
		if _, err := up.CreateCompositeRoute(ctx, gid, routeInput(name, want[name])); err != nil {
			return stepErr("create route "+name+on, err)
		}
		r.change("route %s created%s", name, on)
	}
	return nil
}

// unroute deletes the routes of names (Retarget.Unroute), nothing else: the
// composite group refuses a name without a route.
func (r *reconciler) unroute(ctx context.Context, names map[string]bool) error {
	up := r.s.up
	for i, g := range r.gs {
		on := ""
		if i > 0 {
			on = " (" + r.groupLabel(i) + ")"
		}
		have, err := up.ListCompositeRoutes(ctx, g.ID)
		if err != nil {
			return stepErr("list routes"+on, err)
		}
		for _, rt := range have {
			if !names[rt.PublicModel] {
				continue
			}
			if err := up.DeleteCompositeRoute(ctx, g.ID, rt.ID); err != nil {
				return stepErr("delete route "+rt.PublicModel+on, err)
			}
			r.change("route %s deleted while %s moves to another billing mode%s", rt.PublicModel, rt.PublicModel, on)
		}
	}
	return nil
}

func routeInput(name string, w RouteWant) service.CompositeRouteInput {
	notes := "GateX 模型目录"
	if w.Upstream != name {
		notes = "GateX 模型目录映射 → " + w.Upstream
	}
	return service.CompositeRouteInput{PublicModel: name, MatchType: service.CompositeRouteMatchExact, TargetPlatform: w.Platform,
		UpstreamModel: w.Upstream, Endpoint: service.CompositeRouteEndpointAny, Enabled: true, Notes: notes}
}

func routeMatches(rt service.CompositeModelRoute, platform, upstream string) bool {
	return rt.MatchType == service.CompositeRouteMatchExact && rt.TargetPlatform == platform && rt.Enabled &&
		rt.UpstreamModel == upstream && rt.Endpoint == service.CompositeRouteEndpointAny
}

// groupAccountIDs lists the accounts bound to a group, through upstream's
// account listing (any platform, type and status).
func (s *Service) groupAccountIDs(ctx context.Context, gid int64) ([]int64, error) {
	accs, err := s.accounts.ListAccountsForSchedulerScoreFilter(ctx, "", "", "", "", gid, "")
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(accs))
	for i := range accs {
		out = append(out, accs[i].ID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

/* ---------------- drift ---------------- */

// Drift compares what the last reconciliation applied with upstream now. It
// never writes. Nothing to compare (no gateway yet) is no drift.
func (s *Service) Drift(ctx context.Context) ([]Drift, error) {
	if s.up == nil {
		return nil, ErrNoUpstream
	}
	st, err := readGateway(ctx, s.db)
	if err != nil {
		return nil, err
	}
	if st.GroupID == nil {
		return []Drift{}, nil
	}
	sum := st.Summary
	out := []Drift{}
	plans, err := loadPlans(ctx, s.db)
	if err != nil {
		return nil, err
	}
	// Every group that serves the catalog: the public group, then each
	// subscription plan's once a run made it.
	all := specsOf(plans)
	gids := []int64{*st.GroupID}
	specs := []groupSpec{all[0]}
	for _, sp := range all[1:] {
		if sp.plan.GroupID != nil {
			gids = append(gids, *sp.plan.GroupID)
			specs = append(specs, sp)
		}
	}
	for i, gid := range gids {
		what := specs[i].what
		g, err := s.up.GetGroup(ctx, gid)
		if err != nil {
			out = append(out, driftf("group", fmt.Sprint(gid), "%s unreadable: %s", what, PublicMessage(err)))
			if i == 0 {
				return out, nil
			}
			continue
		}
		if g.Status != service.StatusActive {
			out = append(out, driftf("group", fmt.Sprint(gid), "status is %s", g.Status))
		}
		if !g.AllowMessagesDispatch {
			out = append(out, driftf("group", fmt.Sprint(gid), "allow_messages_dispatch is off"))
		}
		if g.RateMultiplier != 1 {
			out = append(out, driftf("group", fmt.Sprint(gid), "rate_multiplier is %v", g.RateMultiplier))
		}
		if len(g.ModelPricing) > 0 {
			out = append(out, driftf("group", fmt.Sprint(gid), "has %d model price(s) of its own, which override the catalog's", len(g.ModelPricing)))
		}
		if groupType(g) != specs[i].subscriptionType {
			out = append(out, driftf("group", fmt.Sprint(gid), "subscription type is %s, the %s is %s", groupType(g), what, specs[i].subscriptionType))
		}
		if p := specs[i].plan; p != nil && !p.Limits.matches(g) {
			out = append(out, driftf("group", fmt.Sprint(gid), "quota is %s, the plan's is %s", groupLimits(g), p.Limits))
		}
		if sum.Allowlist != nil && (!g.ModelAllowlist.Enabled || !sameStringSet(g.ModelAllowlist.Models, sum.Allowlist)) {
			out = append(out, driftf("group", fmt.Sprint(gid), "allowlist is %v (enabled=%v), applied %v", g.ModelAllowlist.Models, g.ModelAllowlist.Enabled, sum.Allowlist))
		}
	}
	if st.ChannelID != nil {
		ch, err := s.up.GetChannel(ctx, *st.ChannelID)
		switch {
		case err != nil:
			out = append(out, driftf("channel", fmt.Sprint(*st.ChannelID), "public channel unreadable: %s", PublicMessage(err)))
		default:
			if ch.Status != service.StatusActive || !ch.RestrictModels || ch.BillingModelSource != service.BillingModelSourceRequested {
				out = append(out, driftf("channel", fmt.Sprint(ch.ID), "settings changed (status %s, restrict %v, billing source %s)", ch.Status, ch.RestrictModels, ch.BillingModelSource))
			}
			if !sameIDSet(ch.GroupIDs, gids) {
				out = append(out, driftf("channel", fmt.Sprint(ch.ID), "bound to groups %v", ch.GroupIDs))
			}
			for p, m := range ch.ModelMapping {
				if len(m) > 0 {
					out = append(out, driftf("channel", fmt.Sprint(ch.ID), "has a %s model mapping", p))
				}
			}
			if sum.Pricing != nil {
				for _, code := range pricingDiff(ch.ModelPricing, sum.Pricing) {
					out = append(out, driftf("pricing", code, "channel price differs from the catalog"))
				}
			}
		}
	}
	for i, gid := range gids {
		in := ""
		if i > 0 {
			in = " in the " + specs[i].what
		}
		routes, err := s.up.ListCompositeRoutes(ctx, gid)
		if err != nil {
			out = append(out, driftf("route", fmt.Sprint(gid), "routes unreadable: %s", PublicMessage(err)))
			continue
		}
		seen := map[string]bool{}
		for _, rt := range routes {
			p, ok := sum.Routes[rt.PublicModel]
			switch {
			case !ok:
				out = append(out, driftf("route", rt.PublicModel, "route not made by GateX%s", in))
			case !routeMatches(rt, p, sum.routeUpstream(rt.PublicModel)) || seen[rt.PublicModel]:
				out = append(out, driftf("route", rt.PublicModel, "route changed%s", in))
			}
			seen[rt.PublicModel] = true
		}
		for code := range sum.Routes {
			if !seen[code] {
				out = append(out, driftf("route", code, "route missing%s", in))
			}
		}
	}
	for i, gid := range gids {
		inGroup, err := s.groupAccountIDs(ctx, gid)
		if err != nil {
			return nil, err
		}
		for _, id := range inGroup {
			if _, ok := sum.Accounts[accountKey(id)]; !ok {
				out = append(out, driftf("account", accountKey(id), "in the %s but not a catalog source", specs[i].what))
			}
		}
	}
	for key, as := range sum.Accounts {
		var id int64
		_, _ = fmt.Sscan(key, &id)
		a, err := s.up.GetAccount(ctx, id)
		if err != nil {
			out = append(out, driftf("account", key, "unreadable: %s", PublicMessage(err)))
			continue
		}
		for i, gid := range gids {
			if !containsID(a.GroupIDs, gid) {
				out = append(out, driftf("account", key, "not in the %s", specs[i].what))

			}
		}
		cur := mappingOf(a.Credentials)
		for code, upm := range as.Uses {
			if v, ok := cur[code]; !ok || v != upm {
				out = append(out, driftf("account", key, "provider mapping %s is %q, the catalog uses %q", code, v, upm))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Ref != out[j].Ref {
			return out[i].Ref < out[j].Ref
		}
		return out[i].Detail < out[j].Detail
	})
	return out, nil
}

// stuckWatch tells a publication that stopped converging from one in
// progress: an intent or an unapplied revision seen on two checks in a row
// with no progress (applied_rev unchanged) in between, i.e. for longer than
// one interval.
type stuckWatch struct {
	seen    bool
	applied int64
}

func (w *stuckWatch) observe(st *GatewayState) bool {
	if st.PendingModels == 0 && st.DesiredRev <= st.AppliedRev {
		w.seen = false
		return false
	}
	if !w.seen || w.applied != st.AppliedRev {
		w.seen, w.applied = true, st.AppliedRev
		return false
	}
	return true
}

// WatchDrift checks the public gateway every interval until ctx ends and logs
// what it finds: drift from upstream, and a publication stuck for longer than
// one interval. It never writes.
func (s *Service) WatchDrift(ctx context.Context, interval time.Duration) {
	if s.up == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	var stuck stuckWatch
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if st, err := readGateway(ctx, s.db); err == nil {
			if stuck.observe(st) {
				s.log.Warn("ALERT: gatex publication is stuck; open 模型目录 and run 重新对账", "pending_models", st.PendingModels,
					"desired_rev", st.DesiredRev, "applied_rev", st.AppliedRev, "last_error", st.LastError)
			}
		} else if ctx.Err() == nil {
			s.log.Error("gatex catalog: gateway check failed", "error", err)
		}
		ds, err := s.Drift(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("gatex catalog: drift check failed", "error", err)
			}
			continue
		}
		if len(ds) > 0 {
			s.log.Warn("ALERT: gatex public gateway drift; open 模型目录 and run 重新对账", "count", len(ds), "first", ds[0].Kind+" "+ds[0].Ref+": "+ds[0].Detail)
		}
	}
}

/* ---------------- helpers ---------------- */

func intersect(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if in[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func minus(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	return out
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	return len(minus(a, b)) == 0 && len(minus(b, a)) == 0
}

// sameIDSet reports whether two id lists hold the same ids (each once).
func sameIDSet(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for _, id := range b {
		if !containsID(a, id) {
			return false
		}
	}
	return true
}

func containsID(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func withoutID(ids []int64, id int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

// truncate cuts s to at most n bytes on a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
