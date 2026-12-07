package guard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/lib/pq"
)

// The guard's five tables are read and written through plain database/sql. The
// package must not import internal/gatex/store: that one builds an Ent client,
// and the engine imports this package on the request path.
//
// Transactions: Store.WithTx carries its own *sql.Tx in the context. That
// transaction is invisible to the upstream Ent transaction (dbent.TxFromContext)
// and the Ent transaction is invisible to it, so the two never share atomicity:
// a caller that needs one atomic unit across both must not mix them, and a guard
// write inside an upstream transaction commits or rolls back on its own.

// executor is the subset of database/sql shared by *sql.DB and *sql.Tx. It is
// unexported on purpose: no exported signature takes one, so it stays an
// internal seam (WithTx is how a caller joins a transaction).
type executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store is the guard DAO (migration gatex_0017_guard_security.sql).

type Store struct{ db *sql.DB }

// New builds a Store over db.

func New(db *sql.DB) *Store { return &Store{db: db} }

// DB returns the underlying pool (for callers composing their own queries).

func (s *Store) DB() *sql.DB { return s.db }

// txKey is the context key of the guard transaction. It is a private type so no
// other package can plant a *sql.Tx that this one would then trust.

type txKey struct{}

func txFromContext(ctx context.Context) *sql.Tx {
	tx, _ := ctx.Value(txKey{}).(*sql.Tx)
	return tx
}

// WithTx runs fn atomically. If ctx already carries a guard transaction, fn
// joins it (the outer owner commits, and Rollback/Commit are not called here).
// Otherwise a transaction is opened, put into the ctx passed to fn, and
// committed when fn returns nil.
//
// The transaction is a plain *sql.Tx: it is NOT the upstream Ent transaction and
// the upstream Ent transaction is NOT visible here. A caller cannot get one
// atomic unit spanning both, so a guard write and an upstream write in the same
// request are two transactions that can commit independently.

func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if txFromContext(ctx) != nil {
		return fn(ctx)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("guard: begin tx: %w", err)
	}
	done := false
	defer func() {
		if done {
			return
		}
		_ = tx.Rollback()
		if r := recover(); r != nil {
			panic(r)
		}
	}()
	if err = fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	done = true
	if err = tx.Commit(); err != nil {
		return mapErr(err)
	}
	return nil
}

// ex resolves the executor for ctx: the guard transaction if one is carried,
// otherwise the pool.

func (s *Store) ex(ctx context.Context) executor {
	if tx := txFromContext(ctx); tx != nil {
		return tx
	}
	return s.db
}

// mapErr translates PostgreSQL errors into guard errors, keeping the original in
// the chain where the caller may want it. It is deliberately separate from
// store.MapErr: the guard's constraint names mean something else.

func mapErr(err error) error {
	var pe *pq.Error
	if err == nil || !errors.As(err, &pe) {
		return err
	}
	switch string(pe.Code) {
	case "23505":
		switch pe.Constraint {
		case "uq_gatex_guard_rules_type_pattern":
			return fmt.Errorf("%w: %w", ErrDuplicateRule, err)
		case "uq_gatex_guard_rules_builtin_code":
			return fmt.Errorf("%w: %w", ErrDuplicateDetectorCode, err)
		}
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	case "23514":
		// The chk_guard_builtin_* family is what a write to a builtin row trips:
		// its pattern, its source and its detector code are fixed.
		if strings.HasPrefix(pe.Constraint, "chk_guard_builtin_") {
			return fmt.Errorf("%w: %w", ErrBuiltinRuleProtected, err)
		}
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	case "23502", "21000":
		// 23502: a NOT NULL column was left out. 21000: the same key twice in one
		// statement, which a batch must dedupe before it is sent.
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	case "40001", "40P01":
		return fmt.Errorf("%w: %w", domain.ErrRetryable, err)
	}
	return err
}

type scanner interface{ Scan(dest ...any) error }

func queryAll[T any](ctx context.Context, ex executor, scan func(scanner) (T, error), q string, args ...any) ([]T, error) {
	rows, err := ex.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// queryOne returns ErrNotFound when no row matches.

func queryOne[T any](ctx context.Context, ex executor, scan func(scanner) (T, error), q string, args ...any) (T, error) {
	var zero T
	rows, err := queryAll(ctx, ex, scan, q, args...)
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 {
		return zero, ErrNotFound
	}
	return rows[0], nil
}

func queryCount(ctx context.Context, ex executor, q string, args ...any) (int, error) {
	var n int
	if err := ex.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

// where renders a WHERE clause from already-parameterised conditions.

func where(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

// escapeLike escapes LIKE metacharacters for use with ESCAPE '\'.

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// nullableInt64 renders an optional foreign key as a SQL parameter.

func nullableInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// truncateRunes cuts s to at most n runes. Counting runes, not bytes, is what
// keeps a Chinese excerpt from being cut in the middle of a character.

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---------------------------------------------------------------------------
// Policy
// ---------------------------------------------------------------------------

// writeRow appends "($n, $n+1, ...)" for cols columns starting at parameter
// first, casting each column index in jsonbCols to jsonb. A negative index
// matches nothing, which is how a caller with no jsonb column says so.

func writeRow(sb *strings.Builder, first, cols int, jsonbCols ...int) {
	_, _ = sb.WriteString("(")
	for c := 0; c < cols; c++ {
		if c > 0 {
			_, _ = sb.WriteString(", ")
		}
		_, _ = fmt.Fprintf(sb, "$%d", first+c)
		for _, j := range jsonbCols {
			if c == j {
				_, _ = sb.WriteString("::jsonb")
				break
			}
		}
	}
	_, _ = sb.WriteString(")")
}

// upsertRuleChunk writes one statement and counts the rows it inserted (xmax = 0
// marks a freshly inserted tuple) against the rows it updated.
