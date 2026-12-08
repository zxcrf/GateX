package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

// Aliases (映射, migration gatex_0024): the names an older gateway gave a
// standard model, kept with their case (GLM-5.3, Qwen38-27b).
//
// Calling an alias is calling its model. Publication serves an alias exactly
// while it serves the model: an exact composite route that rewrites the
// request to the model's code (upstream's composite middleware rewrites the
// body before any handler reads it, so account choice, the forwarded upstream
// model, usage_logs.model and the live in-flight view all carry the code, and
// usage_logs.requested_model the alias), a channel price equal to the model's
// (the public channel bills by the requested name), and the model's access (the
// group allowlist when the model is open to everybody, the member grants
// snapshot otherwise). An alias has no sources, prices or versions.
//
// Names: an alias may not equal another model's code or another alias without
// regard to case (the allowlist compares without case), nor its own model's
// code exactly; a case variant of its own code is allowed (the composite route
// compares with case, so GLM-5.3 needs its own route to reach glm-5.3). While
// the model is served an alias may not be an allowlist variant of a served
// name with other access (accessConflict). Alias writes lock the model row(s)
// first and then the public gateway row, in the same order as publication.

// Alias errors.
var (
	// ErrAliasInvalid: an alias name is malformed (AliasError says which and why).
	ErrAliasInvalid = errors.New("gatex catalog: invalid alias")
	// ErrAliasConflict: the name is already a name of another model, or an
	// allowlist variant of a served name with other access (AliasError).
	ErrAliasConflict = errors.New("gatex catalog: the alias collides with another model name")
	// ErrAliasTargetInvalid: the model an alias points at does not exist (an
	// alias only ever points at a standard model).
	ErrAliasTargetInvalid = errors.New("gatex catalog: an alias must point to an existing standard model")
	// ErrAliasNotFound: no alias with this id.
	ErrAliasNotFound = errors.New("gatex catalog: alias not found")
	// ErrAliasStale: the row_version the write was based on is not the current one.
	ErrAliasStale = errors.New("gatex catalog: the alias was changed in the meantime")
)

// Limits.
const (
	MaxAliasLen          = 128
	MaxAliasesPerRequest = 50
	MaxAliasesPerModel   = 100
)

// AliasError reasons. Conflicts (ErrAliasConflict): taken, own_code, variant.
// Invalid names (ErrAliasInvalid): the others.
const (
	AliasReasonTaken      = "taken"    // the name shares its key (nameKey) with another model's code or another alias
	AliasReasonOwnCode    = "own_code" // the name is the model's own code
	AliasReasonVariant    = "variant"  // an allowlist variant of another served model's name, unless both models are open
	AliasReasonFormat     = "format"
	AliasReasonGemini     = "gemini_slash"
	AliasReasonDuplicate  = "duplicate"
	AliasReasonEmpty      = "empty"
	AliasReasonTooMany    = "too_many"
	AliasReasonModelLimit = "model_limit"
)

// AliasError names the alias an alias error is about (empty for a request
// that names none). It wraps ErrAliasInvalid or ErrAliasConflict.
type AliasError struct {
	Alias  string
	Reason string
	// With is the name it collides with (conflicts only).
	With string
	Err  error
}

func (e *AliasError) Error() string {
	if e.With != "" {
		return fmt.Sprintf("%v: %q (%s, %s)", e.Err, e.Alias, e.Reason, e.With)
	}
	return fmt.Sprintf("%v: %q (%s)", e.Err, e.Alias, e.Reason)
}

func (e *AliasError) Unwrap() error { return e.Err }

func aliasInvalid(alias, reason string) error {
	return &AliasError{Alias: alias, Reason: reason, Err: ErrAliasInvalid}
}

func aliasConflict(alias, reason, with string) error {
	return &AliasError{Alias: alias, Reason: reason, With: with, Err: ErrAliasConflict}
}

// Alias states: whether calls to the alias are served now.
const (
	// AliasActive: the model is served and the last reconciliation applied the alias.
	AliasActive = "active"
	// AliasPending: the model is served; the alias waits for a reconciliation
	// (or the last one failed: the gateway shows the error).
	AliasPending = "pending"
	// AliasTargetDraft: the model was never published; the alias answers like
	// an unknown model.
	AliasTargetDraft = "target_draft"
	// AliasTargetDelisted: the model is delisted; the alias answers like an
	// unknown model.
	AliasTargetDelisted = "target_delisted"
)

// Alias is one alias with a read-time view of its model.
type Alias struct {
	ID         int64
	Alias      string
	ModelID    int64
	RowVersion int64
	CreatedAt  time.Time
	UpdatedAt  time.Time

	TargetCode          string
	TargetPlatform      string
	TargetStatus        string
	TargetAccess        string
	TargetPendingAction string
	TargetDisplayName   string
	State               string
}

var aliasRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// validAlias checks an alias for its model's platform: the code characters
// plus upper case ('/' not on gemini, as for codes).
func validAlias(name, platform string) error {
	if !aliasRe.MatchString(name) {
		return aliasInvalid(name, AliasReasonFormat)
	}
	if platform == domain.PlatformGemini && strings.Contains(name, "/") {
		return aliasInvalid(name, AliasReasonGemini)
	}
	return nil
}

// normalizeAliasNames trims the names and refuses an empty list, too many
// names, and two names with one key (nameKey: the same without regard to case,
// or claude-* spellings that differ by '.' and '-').
func normalizeAliasNames(names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if seen[nameKey(n)] {
			return nil, aliasInvalid(n, AliasReasonDuplicate)
		}
		seen[nameKey(n)] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, aliasInvalid("", AliasReasonEmpty)
	}
	if len(out) > MaxAliasesPerRequest {
		return nil, aliasInvalid("", AliasReasonTooMany)
	}
	return out, nil
}

// served reports whether publication serves (or is about to serve) the model
// (nil: a model that is gone).
func served(m *Model) bool {
	return m != nil && (m.Status == StatusPublished || m.PendingAction == PendingPublish)
}

/* ---------------- reads ---------------- */

const aliasSelect = `SELECT a.id, a.alias, a.model_id, a.row_version, a.created_at, a.updated_at,
  m.code, m.platform, m.status, m.access, COALESCE(m.pending_action, ''), COALESCE(v.display_name, '')
FROM gatex_model_aliases a
JOIN gatex_models m ON m.id = a.model_id
LEFT JOIN gatex_model_versions v ON v.id = COALESCE(m.published_version_id, m.draft_version_id)`

// loadAliases reads aliases (cond on a and m) with their state.
func loadAliases(ctx context.Context, q querier, cond string, args ...any) ([]Alias, error) {
	applied, err := appliedAliases(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, aliasSelect+` WHERE `+cond+` ORDER BY lower(a.alias)`, args...)
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: aliases: %w", err)
	}
	var out []Alias
	for rows.Next() {
		var a Alias
		if err := rows.Scan(&a.ID, &a.Alias, &a.ModelID, &a.RowVersion, &a.CreatedAt, &a.UpdatedAt, &a.TargetCode,
			&a.TargetPlatform, &a.TargetStatus, &a.TargetAccess, &a.TargetPendingAction, &a.TargetDisplayName); err != nil {
			_ = rows.Close()
			return nil, err
		}
		a.State = aliasState(&a, applied)
		out = append(out, a)
	}
	return out, firstErr(rows.Err(), rows.Close())
}

// aliasState says whether calls to the alias are served now (applied: the
// last reconciliation's alias -> code).
func aliasState(a *Alias, applied map[string]string) string {
	live := a.TargetStatus == StatusPublished || a.TargetPendingAction == PendingPublish
	switch {
	case live && applied[a.Alias] == a.TargetCode:
		return AliasActive
	case live:
		return AliasPending
	case a.TargetStatus == StatusDelisted:
		return AliasTargetDelisted
	default:
		return AliasTargetDraft
	}
}

// appliedAliases reads what the last reconciliation applied (alias -> code).
func appliedAliases(ctx context.Context, q querier) (map[string]string, error) {
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT COALESCE(applied_summary->'aliases', '{}'::jsonb) FROM gatex_public_gateway WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: applied aliases: %w", err)
	}
	out := map[string]string{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("gatex catalog: applied aliases: %w", err)
	}
	return out, nil
}

// GetAlias reads one alias.
func (s *Service) GetAlias(ctx context.Context, id int64) (*Alias, error) {
	as, err := loadAliases(ctx, s.db, `a.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(as) == 0 {
		return nil, ErrAliasNotFound
	}
	return &as[0], nil
}

// ModelAliases lists the aliases of one model.
func (s *Service) ModelAliases(ctx context.Context, modelID int64) ([]Alias, error) {
	return loadAliases(ctx, s.db, `a.model_id = $1`, modelID)
}

// aliasNames reads the alias names of the models, sorted without regard to case.
func aliasNames(ctx context.Context, q querier, ids []int64) (map[int64][]string, error) {
	out := map[int64][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT model_id, alias FROM gatex_model_aliases WHERE model_id = ANY($1) ORDER BY lower(alias)`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: alias names: %w", err)
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[id] = append(out[id], name)
	}
	return out, firstErr(rows.Err(), rows.Close())
}

/* ---------------- writes ---------------- */

// CreateAliases adds names as aliases of the model, all or none, and (when the
// model is served) reconciles. On a reconciliation failure the aliases are kept
// and the error wraps ErrReconcileFailed.
func (s *Service) CreateAliases(ctx context.Context, actorMemberID, modelID int64, names []string) ([]Alias, error) {
	names, err := normalizeAliasNames(names)
	if err != nil {
		return nil, err
	}
	var ids []int64
	var live bool
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		ms, err := lockTargets(ctx, tx, modelID)
		if err != nil {
			return err
		}
		m := ms[modelID]
		for _, n := range names {
			if err := validAlias(n, m.Platform); err != nil {
				return err
			}
		}
		if err := lockNames(ctx, tx); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_model_aliases WHERE model_id = $1`, modelID).Scan(&have); err != nil {
			return err
		}
		if have+len(names) > MaxAliasesPerModel {
			return aliasInvalid("", AliasReasonModelLimit)
		}
		live = served(m)
		for _, n := range names {
			if err := checkAliasName(ctx, tx, n, m, 0); err != nil {
				return err
			}
			if live {
				if err := aliasAccessConflict(ctx, tx, m, n, 0); err != nil {
					return err
				}
			}
			var id int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO gatex_model_aliases (alias, model_id, created_by_member_id, updated_by_member_id)
VALUES ($1, $2, $3, $3) RETURNING id`, n, modelID, nullable(actorMemberID)).Scan(&id); err != nil {
				return mapAliasPG(err, n)
			}
			ids = append(ids, id)
		}
		if live {
			return bumpDesired(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rerr := s.afterAliasWrite(ctx, live, modelID)
	out, err := loadAliases(ctx, s.db, `a.id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	return out, rerr
}

// UpdateAlias points the alias at another model. Pointing it at the model it
// already names writes nothing.
func (s *Service) UpdateAlias(ctx context.Context, actorMemberID, id, rowVersion, modelID int64) (*Alias, error) {
	cur, err := s.GetAlias(ctx, id)
	if err != nil {
		return nil, err
	}
	if cur.RowVersion != rowVersion {
		return nil, ErrAliasStale
	}
	if cur.ModelID == modelID {
		return cur, nil
	}
	var live bool
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		ms, err := lockTargets(ctx, tx, modelID, cur.ModelID)
		if err != nil {
			return err
		}
		a, err := lockAlias(ctx, tx, id, rowVersion, cur.ModelID)
		if err != nil {
			return err
		}
		m := ms[modelID]
		if err := validAlias(a, m.Platform); err != nil {
			return err
		}
		if err := lockNames(ctx, tx); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_model_aliases WHERE model_id = $1`, modelID).Scan(&have); err != nil {
			return err
		}
		if have+1 > MaxAliasesPerModel {
			return aliasInvalid(a, AliasReasonModelLimit)
		}
		if err := checkAliasName(ctx, tx, a, m, id); err != nil {
			return err
		}
		if served(m) {
			if err := aliasAccessConflict(ctx, tx, m, a, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_model_aliases SET model_id = $2, row_version = row_version + 1, updated_at = NOW(),
  updated_by_member_id = $3 WHERE id = $1`, id, modelID, nullable(actorMemberID)); err != nil {
			return mapAliasPG(err, a)
		}
		live = served(m) || served(ms[cur.ModelID])
		if live {
			return bumpDesired(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Judged by the model the alias now names only: the old model's own
	// failure (a queued version, a source) is the old model's, shown on it.
	rerr := s.afterAliasWrite(ctx, live, modelID)
	out, err := s.GetAlias(ctx, id)
	if err != nil {
		return nil, err
	}
	return out, rerr
}

// DeleteAlias removes an alias (and, when its model is served, its route,
// price and allowlist entry).
func (s *Service) DeleteAlias(ctx context.Context, id, rowVersion int64) error {
	cur, err := s.GetAlias(ctx, id)
	if err != nil {
		return err
	}
	if cur.RowVersion != rowVersion {
		return ErrAliasStale
	}
	var live bool
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		ms, err := lockTargets(ctx, tx, cur.ModelID)
		if err != nil {
			if errors.Is(err, ErrAliasTargetInvalid) {
				return ErrAliasNotFound // the model (and with it the alias) was deleted
			}
			return err
		}
		if _, err := lockAlias(ctx, tx, id, rowVersion, cur.ModelID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_aliases WHERE id = $1`, id); err != nil {
			return err
		}
		live = served(ms[cur.ModelID])
		if live {
			return bumpDesired(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.afterAliasWrite(ctx, live, cur.ModelID)
}

// afterAliasWrite tells the member grants snapshot and, when a served model's
// names changed, reconciles. The write is judged by one model, the one whose
// names it changed (for a moved alias, the model it now names): any other
// model's failure is not this write's, nor that model's own failure while it
// is still served: a queued version that could not be applied falls back to
// the published one, which carries the model's aliases, so the write is in
// effect (the failure shows on the model).
// The snapshot hears of the write first, on every instance, as with SetAccess:
// an alias that moved is withheld from everybody at once (its applied route
// still names the old model) instead of after the slower, fallible
// reconciliation.
func (s *Service) afterAliasWrite(ctx context.Context, live bool, model int64) error {
	s.notifyChange(ctx)
	if !live || s.up == nil {
		return nil
	}
	_, rerr := s.Reconcile(ctx) // notifies the snapshot again
	var mf *ModelFailures
	if errors.As(rerr, &mf) {
		e, ok := mf.Errs[model]
		if !ok {
			return nil
		}
		served, err := s.appliedServes(ctx, model)
		if err != nil {
			return err
		}
		if !served {
			return fmt.Errorf("%w: %w", ErrReconcileFailed, e)
		}
		return nil
	}
	return rerr
}

// appliedServes reports whether the last reconciliation applied a route for
// the model's code (it is served, maybe on its published version).
func (s *Service) appliedServes(ctx context.Context, modelID int64) (bool, error) {
	var served bool
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(jsonb_exists(g.applied_summary->'routes', m.code), false)
FROM gatex_models m, gatex_public_gateway g WHERE m.id = $1 AND g.id = 1`, modelID).Scan(&served)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return served, err
}

// lockTargets locks the models (FOR SHARE, by id) an alias write reads: they
// cannot be deleted, published or have their access changed meanwhile. The
// first id is the target; a missing target is ErrAliasTargetInvalid.
func lockTargets(ctx context.Context, tx *sql.Tx, ids ...int64) (map[int64]*Model, error) {
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	out := map[int64]*Model{}
	for _, id := range sorted {
		if _, done := out[id]; done {
			continue
		}
		var m Model
		err := scanModel(tx.QueryRowContext(ctx, `SELECT `+modelCols+` FROM gatex_models m WHERE m.id = $1 FOR SHARE`, id), &m)
		if errors.Is(err, sql.ErrNoRows) {
			if id == ids[0] {
				return nil, ErrAliasTargetInvalid
			}
			continue
		}
		if err != nil {
			return nil, mapPG(err)
		}
		out[id] = &m
	}
	return out, nil
}

// lockAlias locks an alias row and checks it is still the one read (version
// and model); it returns the alias name.
func lockAlias(ctx context.Context, tx *sql.Tx, id, rowVersion, modelID int64) (string, error) {
	var name string
	var rv, mid int64
	err := tx.QueryRowContext(ctx, `SELECT alias, row_version, model_id FROM gatex_model_aliases WHERE id = $1 FOR UPDATE`, id).Scan(&name, &rv, &mid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAliasNotFound
	}
	if err != nil {
		return "", err
	}
	if rv != rowVersion || mid != modelID {
		return "", ErrAliasStale
	}
	return name, nil
}

// lockNames serialises every check-then-write of public names (codes and
// aliases) and of access with each other: the public gateway row, which
// accessConflict locks too. Take it after any model row.
func lockNames(ctx context.Context, q querier) error {
	if _, err := q.ExecContext(ctx, `SELECT 1 FROM gatex_public_gateway WHERE id = 1 FOR UPDATE`); err != nil {
		return fmt.Errorf("gatex catalog: name lock: %w", err)
	}
	return nil
}

// checkAliasName refuses a name that shares its key (nameKey) with another
// model's code or another alias, or that is exactly the model's own code.
// Another spelling of the model's own code passes (priced by the code). self
// is the alias's own id when it exists already.
func checkAliasName(ctx context.Context, q querier, name string, m *Model, self int64) error {
	rows, err := q.QueryContext(ctx, `SELECT id, code FROM gatex_models WHERE gatex_name_key(code) = gatex_name_key($1) ORDER BY id`, name)
	if err != nil {
		return err
	}
	var clash error
	for rows.Next() {
		var id int64
		var code string
		if err := rows.Scan(&id, &code); err != nil {
			_ = rows.Close()
			return err
		}
		switch {
		case id != m.ID && clash == nil:
			clash = aliasConflict(name, AliasReasonTaken, code)
		case id == m.ID && code == name:
			clash = aliasConflict(name, AliasReasonOwnCode, code)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if clash != nil {
		return clash
	}
	var other string
	err = q.QueryRowContext(ctx, `SELECT alias FROM gatex_model_aliases WHERE gatex_name_key(alias) = gatex_name_key($1) AND id <> $2`, name, self).Scan(&other)
	switch {
	case err == nil:
		return aliasConflict(name, AliasReasonTaken, other)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	return nil
}

// aliasAccessConflict refuses an alias of a served model that the group
// allowlist could not tell apart from a served name with other access. self is
// the alias row being moved to m (0 for a new alias): its current name is not
// another model's any more.
func aliasAccessConflict(ctx context.Context, q querier, m *Model, name string, self int64) error {
	err := servedNameConflict(ctx, q, m.ID, []string{name}, m.Access, self)
	var ac *AccessConflictError
	if errors.As(err, &ac) {
		return aliasConflict(name, AliasReasonVariant, ac.Other)
	}
	return err
}

// codeAliasClash refuses a code that shares its key (nameKey) with an alias of
// another model or another model's code, or that is exactly an alias of its own
// model (self; 0 for a new model). It wraps ErrCodeTaken.
func codeAliasClash(ctx context.Context, q querier, code string, self int64) error {
	var alias string
	var mid int64
	err := q.QueryRowContext(ctx, `SELECT alias, model_id FROM gatex_model_aliases WHERE gatex_name_key(alias) = gatex_name_key($1)`, code).Scan(&alias, &mid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case mid != self || alias == code:
		return fmt.Errorf("%w: %w", ErrCodeTaken, aliasConflict(alias, AliasReasonTaken, code))
	}
	var other string
	err = q.QueryRowContext(ctx, `SELECT code FROM gatex_models WHERE gatex_name_key(code) = gatex_name_key($1) AND code <> $1 AND id <> $2
ORDER BY id LIMIT 1`, code, self).Scan(&other)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return fmt.Errorf("%w: %w", ErrCodeTaken, &CodeKeyError{Other: other})
}

// CodeKeyError: a code that shares its key (nameKey) with another model's
// code, such as claude-x.1 and claude-x-1 (one price entry upstream).
type CodeKeyError struct{ Other string }

func (e *CodeKeyError) Error() string {
	return "gatex catalog: one price key with model code " + e.Other
}

// mapAliasPG turns the alias constraint violations into alias errors.
func mapAliasPG(err error, name string) error {
	var pe *pq.Error
	if errors.As(err, &pe) {
		switch {
		case pe.Code == "23505" && pe.Constraint == "gatex_model_aliases_name_key":
			// Another alias with this key won a race; its spelling is not known here.
			return aliasConflict(name, AliasReasonTaken, "")
		case pe.Code == "23503":
			return ErrAliasTargetInvalid
		case pe.Code == "23514":
			return aliasInvalid(name, AliasReasonFormat)
		}
	}
	return mapPG(err)
}
