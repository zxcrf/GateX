package guard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/lib/pq"
	"unicode/utf8"
)

const ruleCols = `id, rule_type, category, name, pattern, detector_code, anchor_prefix, match_mode,
       action, mask_style, mask_replacement, data_level, priority, enabled, source, remark, version,
       created_at, updated_at, created_by, updated_by`

// ruleInsertCols is the column list of every rule INSERT; version, created_at and
// updated_at take their column defaults.

const ruleInsertCols = `rule_type, category, name, pattern, detector_code, anchor_prefix, match_mode,
       action, mask_style, mask_replacement, data_level, priority, enabled, source, remark,
       created_by, updated_by`

// ruleInsertColCount is the number of columns in ruleInsertCols.

const ruleInsertColCount = 17

func scanRule(r scanner) (Rule, error) {
	var (
		ru      Rule
		created sql.NullInt64
		updated sql.NullInt64
	)
	if err := r.Scan(&ru.ID, &ru.RuleType, &ru.Category, &ru.Name, &ru.Pattern, &ru.DetectorCode,
		&ru.AnchorPrefix, &ru.MatchMode, &ru.Action, &ru.MaskStyle, &ru.MaskReplacement, &ru.DataLevel,
		&ru.Priority, &ru.Enabled, &ru.Source, &ru.Remark, &ru.Version, &ru.CreatedAt, &ru.UpdatedAt,
		&created, &updated); err != nil {
		return Rule{}, err
	}
	if created.Valid {
		ru.CreatedBy = &created.Int64
	}
	if updated.Valid {
		ru.UpdatedBy = &updated.Int64
	}
	ru.CreatedAt = ru.CreatedAt.UTC()
	ru.UpdatedAt = ru.UpdatedAt.UTC()
	return ru, nil
}

// normalizeRule validates the enums, applies the column defaults and
// canonicalises the pattern. The defaults are applied here, not left to the
// column DEFAULT, because every write path names the column explicitly: an
// empty category would otherwise be stored as ” and an empty mask_replacement
// would make a masking rule delete the text it was meant to hide.
//
// The cross-column invariants mirror the table's CHECK constraints, so a bad
// row is rejected before it can fail a whole batch.

func normalizeRule(r Rule) (Rule, error) {
	switch r.RuleType {
	case RuleTypeKeyword, RuleTypeWhitelist, RuleTypeBuiltin, RuleTypeRegex:
	default:
		return Rule{}, fmt.Errorf("%w: rule_type %q", ErrInvalidInput, r.RuleType)
	}
	if !r.Action.valid() {
		return Rule{}, fmt.Errorf("%w: action %q", ErrInvalidInput, r.Action)
	}
	if r.Action == ActionHardFilter {
		return Rule{}, fmt.Errorf("%w: hard_filter is a policy disposition, not a rule action", ErrInvalidInput)
	}
	if r.Category == "" {
		r.Category = "general"
	}
	if r.MaskReplacement == "" {
		r.MaskReplacement = "***"
	}
	if r.MatchMode == "" {
		r.MatchMode = MatchModeAuto
	}
	if !r.MatchMode.valid() {
		return Rule{}, fmt.Errorf("%w: match_mode %q", ErrInvalidInput, r.MatchMode)
	}
	if r.MaskStyle == "" {
		r.MaskStyle = MaskStyleReplace
	}
	if !r.MaskStyle.valid() {
		return Rule{}, fmt.Errorf("%w: mask_style %q", ErrInvalidInput, r.MaskStyle)
	}
	if r.Source == "" {
		r.Source = RuleSourceManual
		if r.RuleType == RuleTypeBuiltin {
			r.Source = RuleSourceBuiltin
		}
	}
	if !r.Source.valid() {
		return Rule{}, fmt.Errorf("%w: source %q", ErrInvalidInput, r.Source)
	}
	if r.DataLevel < 1 || r.DataLevel > 7 {
		return Rule{}, fmt.Errorf("%w: data_level %d is not in 1..7", ErrInvalidInput, r.DataLevel)
	}
	// A content-moderation rule carries no business level: it is a disposition, not
	// a classification. Forcing 1 here rather than in each caller means an import of
	// the archived lexicon, which still ships level 5, lands at 1 as well.
	if IsContentModerationCategory(r.Category) {
		r.DataLevel = 1
	}
	// Lower wins, so an unset priority must not become 0 and outrank the seeded
	// critical rules (private_key is 1).
	if r.Priority == 0 {
		r.Priority = 100
	}
	if r.Priority < 0 {
		return Rule{}, fmt.Errorf("%w: priority %d is negative", ErrInvalidInput, r.Priority)
	}
	r.Pattern = NormalizePattern(r.RuleType, r.Pattern)
	if r.RuleType == RuleTypeBuiltin {
		if !r.DetectorCode.valid() {
			return Rule{}, fmt.Errorf("%w: detector_code %q", ErrInvalidInput, r.DetectorCode)
		}
		if r.Pattern != "" {
			return Rule{}, fmt.Errorf("%w: a builtin rule has no pattern", ErrInvalidInput)
		}
		if r.AnchorPrefix != "" {
			return Rule{}, fmt.Errorf("%w: only a regex rule has an anchor_prefix", ErrInvalidInput)
		}
		return r, nil
	}
	if r.Pattern == "" {
		return Rule{}, fmt.Errorf("%w: a %s rule needs a pattern", ErrInvalidInput, r.RuleType)
	}
	if n := utf8.RuneCountInString(r.Pattern); n > 500 {
		return Rule{}, fmt.Errorf("%w: pattern is %d characters, the limit is 500", ErrInvalidInput, n)
	}
	if r.AnchorPrefix != "" && r.RuleType != RuleTypeRegex {
		return Rule{}, fmt.Errorf("%w: only a regex rule has an anchor_prefix", ErrInvalidInput)
	}
	if r.RuleType == RuleTypeWhitelist && r.Action != ActionAllow {
		return Rule{}, fmt.Errorf("%w: a whitelist rule must allow", ErrInvalidInput)
	}
	if r.RuleType != RuleTypeWhitelist && r.Action == ActionAllow {
		return Rule{}, fmt.Errorf("%w: only a whitelist rule may allow", ErrInvalidInput)
	}
	return r, nil
}

// GetRule reads one rule.

func (s *Store) GetRule(ctx context.Context, id int64) (Rule, error) {
	return queryOne(ctx, s.ex(ctx), scanRule, `SELECT `+ruleCols+` FROM gatex_guard_rules WHERE id = $1`, id)
}

// ListRules returns one page of the console list and the total number of rows
// the filter matches.

func (s *Store) ListRules(ctx context.Context, filter RuleFilter, page Page) ([]Rule, int, error) {
	var (
		conds []string
		args  []any
	)
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if filter.RuleType != nil {
		add("rule_type = $%d", string(*filter.RuleType))
	}
	if filter.Category != "" {
		add("category = $%d", filter.Category)
	}
	if filter.Action != nil {
		add("action = $%d", string(*filter.Action))
	}
	if filter.DataLevel != nil {
		add("data_level = $%d", *filter.DataLevel)
	}
	if filter.Enabled != nil {
		add("enabled = $%d", *filter.Enabled)
	}
	if filter.Keyword != "" {
		args = append(args, "%"+escapeLike(filter.Keyword)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf("(name ILIKE $%d ESCAPE '\\' OR pattern ILIKE $%d ESCAPE '\\')", n, n))
	}
	ex := s.ex(ctx)
	clause := where(conds)
	total, err := queryCount(ctx, ex, `SELECT COUNT(*) FROM gatex_guard_rules`+clause, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := page.norm()
	args = append(args, limit, offset)
	rows, err := queryAll(ctx, ex, scanRule, `SELECT `+ruleCols+` FROM gatex_guard_rules`+clause+
		fmt.Sprintf(` ORDER BY updated_at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// RuleSummary aggregates the rule store by type and, for keyword rules, by
// category. It is one GROUP BY rather than a query per card: the console reads
// it on every visit to the rules tab, and a word list can hold 100k rows.
//
// The four rule types are pre-seeded with a zero value and the category list is
// an empty slice, so the JSON always carries every type and "[]" instead of
// "null": the console must not have to tell "absent" from "zero".
func (s *Store) RuleSummary(ctx context.Context) (RuleSummary, error) {
	out := RuleSummary{
		ByType: map[RuleType]RuleTypeSummary{
			RuleTypeBuiltin:   {},
			RuleTypeRegex:     {},
			RuleTypeKeyword:   {},
			RuleTypeWhitelist: {},
		},
		KeywordCategories: []CategorySummary{},
	}
	rows, err := s.ex(ctx).QueryContext(ctx, `SELECT rule_type, category,
       COUNT(*) AS total,
       COUNT(*) FILTER (WHERE enabled) AS enabled
  FROM gatex_guard_rules
 GROUP BY rule_type, category
 ORDER BY rule_type, total DESC, category`)
	if err != nil {
		return RuleSummary{}, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			ruleType RuleType
			category string
			total    int
			enabled  int
		)
		if err := rows.Scan(&ruleType, &category, &total, &enabled); err != nil {
			return RuleSummary{}, mapErr(err)
		}
		// One rule type spans several categories, so the rows are summed rather
		// than overwritten.
		agg := out.ByType[ruleType]
		agg.Total += total
		agg.Enabled += enabled
		out.ByType[ruleType] = agg
		// Only the word list is browsed by category; a regex or whitelist row
		// carries a category too, but the console has no card for it.
		if ruleType == RuleTypeKeyword {
			out.KeywordCategories = append(out.KeywordCategories,
				CategorySummary{Category: category, Total: total, Enabled: enabled})
		}
	}
	if err := rows.Err(); err != nil {
		return RuleSummary{}, mapErr(err)
	}
	return out, nil
}

// ListAllEnabledRules returns every enabled rule in the order a snapshot is
// built from. The order is part of the checksum contract: two instances that
// load the same rows must produce the same payload, so it must never be relaxed
// to an unordered scan.

func (s *Store) ListAllEnabledRules(ctx context.Context) ([]Rule, error) {
	return queryAll(ctx, s.ex(ctx), scanRule,
		`SELECT `+ruleCols+` FROM gatex_guard_rules WHERE enabled ORDER BY rule_type, priority, id`)
}

// CreateRule inserts a rule and returns it as stored.

func (s *Store) CreateRule(ctx context.Context, r Rule) (Rule, error) {
	// Builtin rows are seeded by the migration and bound to a Go recogniser.
	// A hand-made one would be loaded by every instance, match nothing, and
	// could not be deleted afterwards.
	if r.RuleType == RuleTypeBuiltin {
		return Rule{}, fmt.Errorf("%w: builtin rules are seeded by the migration", ErrBuiltinRuleProtected)
	}
	r, err := normalizeRule(r)
	if err != nil {
		return Rule{}, err
	}
	return queryOne(ctx, s.ex(ctx), scanRule, `INSERT INTO gatex_guard_rules (`+ruleInsertCols+`)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
RETURNING `+ruleCols,
		string(r.RuleType), r.Category, r.Name, r.Pattern, string(r.DetectorCode), r.AnchorPrefix,
		string(r.MatchMode), string(r.Action), string(r.MaskStyle), r.MaskReplacement, r.DataLevel,
		r.Priority, r.Enabled, string(r.Source), r.Remark, nullableInt64(r.CreatedBy),
		nullableInt64(r.UpdatedBy))
}

// UpdateRule writes the mutable columns of a rule. rule_type and detector_code
// are immutable: they decide which unique index the row lives under and which
// recogniser a builtin row binds, so changing them is a delete plus a create.
//
// The row is locked FOR UPDATE first, which serialises two editors of the same
// rule; the version check then only has to reject a caller that read the row
// before the other editor committed.

func (s *Store) UpdateRule(ctx context.Context, r Rule) (Rule, error) {
	r, err := normalizeRule(r)
	if err != nil {
		return Rule{}, err
	}
	var out Rule
	err = s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		cur, err := queryOne(ctx, ex, scanRule,
			`SELECT `+ruleCols+` FROM gatex_guard_rules WHERE id = $1 FOR UPDATE`, r.ID)
		if err != nil {
			return err
		}
		if cur.RuleType != r.RuleType || cur.DetectorCode != r.DetectorCode {
			return fmt.Errorf("%w: rule_type and detector_code are immutable", ErrInvalidInput)
		}
		if cur.Version != r.Version {
			return ErrVersionConflict
		}
		// The row lock already serialised the writers, so the UPDATE needs no
		// version guard of its own.
		out, err = queryOne(ctx, ex, scanRule, `UPDATE gatex_guard_rules
SET category = $2, name = $3, pattern = $4, anchor_prefix = $5, match_mode = $6, action = $7,
    mask_style = $8, mask_replacement = $9, data_level = $10, priority = $11, enabled = $12,
    remark = $13, version = version + 1, updated_at = NOW(), updated_by = $14
WHERE id = $1
RETURNING `+ruleCols,
			r.ID, r.Category, r.Name, r.Pattern, r.AnchorPrefix, string(r.MatchMode), string(r.Action),
			string(r.MaskStyle), r.MaskReplacement, r.DataLevel, r.Priority, r.Enabled, r.Remark,
			nullableInt64(r.UpdatedBy))
		return err
	})
	if err != nil {
		return Rule{}, err
	}
	return out, nil
}

// DeleteRule removes a non-builtin rule. A builtin row is reported as protected
// rather than as missing, so the console can tell the two apart.

func (s *Store) DeleteRule(ctx context.Context, id int64) error {
	ex := s.ex(ctx)
	res, err := ex.ExecContext(ctx, `DELETE FROM gatex_guard_rules WHERE id = $1 AND rule_type <> 'builtin'`, id)
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapErr(err)
	}
	if n > 0 {
		return nil
	}
	var ruleType RuleType
	err = ex.QueryRowContext(ctx, `SELECT rule_type FROM gatex_guard_rules WHERE id = $1`, id).Scan(&ruleType)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	return ErrBuiltinRuleProtected
}

// MaxBatchDeleteRules caps one BatchDeleteRules call. The console deletes a
// page at a time; a larger batch is a client bug, not a bulk operation.
const MaxBatchDeleteRules = 500

// ValidateRule normalises and validates a rule without writing it, so a batch
// import can name the offending row before anything is stored.
//
// It does NOT reject a builtin rule: UpdateRule reuses it to edit the mutable
// columns of a builtin row. CreateRule and BatchImportRules must reject builtin
// themselves.
func ValidateRule(r Rule) (Rule, error) { return normalizeRule(r) }

// BatchDeleteRules removes up to MaxBatchDeleteRules non-builtin rules in one
// transaction. A single builtin id rejects the whole batch: a partial delete
// would leave the console showing a half-applied action.
func (s *Store) BatchDeleteRules(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if len(ids) > MaxBatchDeleteRules {
		return 0, fmt.Errorf("%w: %d ids, the limit is %d", ErrInvalidInput, len(ids), MaxBatchDeleteRules)
	}
	var deleted int64
	err := s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		var builtin int
		if err := ex.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM gatex_guard_rules WHERE id = ANY($1::bigint[]) AND rule_type = 'builtin'`,
			pq.Array(ids)).Scan(&builtin); err != nil {
			return mapErr(err)
		}
		if builtin > 0 {
			return fmt.Errorf("%w: %d builtin rule(s) in the batch", ErrBuiltinRuleProtected, builtin)
		}
		res, err := ex.ExecContext(ctx,
			`DELETE FROM gatex_guard_rules WHERE id = ANY($1::bigint[]) AND rule_type <> 'builtin'`,
			pq.Array(ids))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return mapErr(err)
		}
		deleted = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// SetCategoryEnabled flips the draft enabled flag of every rule in one
// category and reports how many rows moved.
//
// The predicate is the category alone, with no rule_type filter, so it matches
// exactly the rows normalizeRule pins to data_level = 1 and exactly the rows
// gatex_0022 rewrites: one category, one answer on all three paths.
//
// actorUserID is written to updated_by on every row. A bulk flip is still an
// edit, and "who disabled the whole political word list" has to be answerable
// from the table rather than from a log line that has since rotated.
//
// version is bumped the way UpdateRule bumps it, so an editor holding a row read
// before the flip gets ErrVersionConflict instead of overwriting it. No snapshot
// is published here: publication is its own explicit action.
func (s *Store) SetCategoryEnabled(ctx context.Context, actorUserID int64, category string, enabled bool) (int64, error) {
	if category == "" {
		return 0, fmt.Errorf("%w: category is required", ErrInvalidInput)
	}
	res, err := s.ex(ctx).ExecContext(ctx, `UPDATE gatex_guard_rules
SET enabled = $2, updated_by = $3, updated_at = NOW(), version = version + 1
WHERE category = $1`, category, enabled, nullableInt64(actorPtr(actorUserID)))
	if err != nil {
		return 0, mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

// CountEnabledUnanchoredRegex counts the enabled regex rules that carry no
// anchor prefix, ignoring the patterns in excludePatterns (the rows an import
// is about to replace). The engine has to scan the whole text for each of them,
// so the service caps how many may exist.
func (s *Store) CountEnabledUnanchoredRegex(ctx context.Context, excludePatterns []string) (int, error) {
	// pq.Array(nil) renders SQL NULL, and NOT (pattern = ANY(NULL)) is NULL, so
	// a nil slice would filter every row out and the cap would never fire.
	if excludePatterns == nil {
		excludePatterns = []string{}
	}
	var n int
	err := s.ex(ctx).QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_guard_rules
WHERE rule_type = 'regex' AND anchor_prefix = '' AND enabled AND NOT (pattern = ANY($1::text[]))`,
		pq.Array(excludePatterns)).Scan(&n)
	if err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

// ruleKey is the identity a non-builtin rule is unique under.

type ruleKey struct {
	ruleType RuleType
	pattern  string
}

// BatchUpsertRules imports a word list idempotently: a rule that already exists
// under the same (rule_type, pattern) is updated and its version bumped.
//
// Three things happen in Go before the first statement, because the database
// cannot do them here:
//   - builtin rows are refused. The ON CONFLICT target excludes builtin, so a
//     builtin row would not conflict with anything and would be inserted as a
//     second row for a detector code that must be unique.
//   - duplicates inside the batch are collapsed to the last occurrence. The same
//     key twice in one statement is 21000 and fails the whole batch.
//   - the batch is sorted by (rule_type, pattern). Two concurrent imports that
//     take the same rows in opposite orders deadlock (40P01).

func (s *Store) BatchUpsertRules(ctx context.Context, rules []Rule) (BatchResult, error) {
	var res BatchResult
	if len(rules) == 0 {
		return res, nil
	}
	prepared := make([]Rule, 0, len(rules))
	seen := make(map[ruleKey]int, len(rules))
	for _, r := range rules {
		if r.RuleType == RuleTypeBuiltin {
			return BatchResult{}, fmt.Errorf("%w: rule %q", ErrBuiltinRuleProtected, r.Pattern)
		}
		nr, err := normalizeRule(r)
		if err != nil {
			return BatchResult{}, err
		}
		k := ruleKey{ruleType: nr.RuleType, pattern: nr.Pattern}
		if i, ok := seen[k]; ok {
			prepared[i] = nr // the last occurrence wins
			continue
		}
		seen[k] = len(prepared)
		prepared = append(prepared, nr)
	}
	sort.Slice(prepared, func(i, j int) bool {
		if prepared[i].RuleType != prepared[j].RuleType {
			return prepared[i].RuleType < prepared[j].RuleType
		}
		return prepared[i].Pattern < prepared[j].Pattern
	})
	err := s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		for start := 0; start < len(prepared); start += ruleUpsertBatch {
			end := min(start+ruleUpsertBatch, len(prepared))
			inserted, updated, err := upsertRuleChunk(ctx, ex, prepared[start:end])
			if err != nil {
				return err
			}
			res.Inserted += inserted
			res.Updated += updated
		}
		return nil
	})
	if err != nil {
		return BatchResult{}, err
	}
	return res, nil
}

// ruleUpsertBatch is how many rows one INSERT carries: 17 parameters a row keeps
// the statement well under PostgreSQL's 65535 parameter limit.

const ruleUpsertBatch = 500

// ruleUpsertTail updates every mutable column on conflict. It deliberately has
// no DO UPDATE ... WHERE: a WHERE that skips the update also drops the row from
// RETURNING, and the insert/update counters would then miss it.

const ruleUpsertTail = ` ON CONFLICT (rule_type, pattern) WHERE rule_type <> 'builtin' DO UPDATE SET
  category = EXCLUDED.category, name = EXCLUDED.name, anchor_prefix = EXCLUDED.anchor_prefix,
  match_mode = EXCLUDED.match_mode, action = EXCLUDED.action, mask_style = EXCLUDED.mask_style,
  mask_replacement = EXCLUDED.mask_replacement, data_level = EXCLUDED.data_level,
  priority = EXCLUDED.priority, enabled = EXCLUDED.enabled, source = EXCLUDED.source,
  remark = EXCLUDED.remark, version = gatex_guard_rules.version + 1, updated_at = NOW(),
  updated_by = EXCLUDED.updated_by
RETURNING (xmax = 0)`

func upsertRuleChunk(ctx context.Context, ex executor, rows []Rule) (inserted, updated int, err error) {
	var (
		sb   strings.Builder
		args []any
	)
	_, _ = sb.WriteString(`INSERT INTO gatex_guard_rules (` + ruleInsertCols + `) VALUES `)
	for i, r := range rows {
		if i > 0 {
			_, _ = sb.WriteString(", ")
		}
		writeRow(&sb, len(args)+1, ruleInsertColCount, -1)
		args = append(args, string(r.RuleType), r.Category, r.Name, r.Pattern, string(r.DetectorCode),
			r.AnchorPrefix, string(r.MatchMode), string(r.Action), string(r.MaskStyle), r.MaskReplacement,
			r.DataLevel, r.Priority, r.Enabled, string(r.Source), r.Remark, nullableInt64(r.CreatedBy),
			nullableInt64(r.UpdatedBy))
	}
	_, _ = sb.WriteString(ruleUpsertTail)
	rs, err := ex.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return 0, 0, mapErr(err)
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var isInsert bool
		if err := rs.Scan(&isInsert); err != nil {
			return 0, 0, mapErr(err)
		}
		if isInsert {
			inserted++
		} else {
			updated++
		}
	}
	if err := rs.Err(); err != nil {
		return 0, 0, mapErr(err)
	}
	return inserted, updated, nil
}
