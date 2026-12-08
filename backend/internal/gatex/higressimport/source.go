package higressimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
)

// Source reads the rows of the Higress query.
type Source interface {
	// Fetch runs the query and returns every row.
	Fetch(ctx context.Context, c Config) ([]Row, error)
	// Check connects and runs the query for one row: the connection works and
	// the query yields the columns the import needs.
	Check(ctx context.Context, c Config) error
}

// MaxRows bounds one extraction.
const MaxRows = 500000

// SourceError is a failure on the Higress side, safe to show to the
// administrator (it never holds the password).
type SourceError struct{ Message string }

func (e *SourceError) Error() string { return e.Message }

// columns maps the result columns (the aliases of the Higress query) to
// fields; ASCII names are accepted as well.
var columns = map[string]string{
	"模型名称": "model", "model_name": "model",
	"消费者名称": "consumer", "consumer_name": "consumer",
	"应用名称": "app", "app_name": "app",
	"apikey": "key", "api_key": "key", "credential": "key",
	"用户名": "user", "user_name": "user",
	"号码": "phone", "phone_number": "phone",
	"创建人": "creator", "creator": "creator",
}

// requiredColumns must be in the result; the others may be missing.
var requiredColumns = []string{"model", "key", "user", "phone"}

// MySQLSource reads from a MySQL database.
type MySQLSource struct{}

func (MySQLSource) open(c Config) (*sql.DB, error) {
	mc := mysql.NewConfig()
	mc.User, mc.Passwd, mc.Net, mc.DBName = c.Username, c.Password, "tcp", c.Database
	mc.Addr = net.JoinHostPort(strings.Trim(c.Host, "[]"), strconv.Itoa(c.Port))
	mc.Timeout, mc.ReadTimeout, mc.WriteTimeout = 10*time.Second, 120*time.Second, 30*time.Second
	// The connection speaks utf8mb4 (the driver's default collation), so the
	// Chinese column aliases and names arrive as they are.
	mc.Collation = "utf8mb4_general_ci"
	conn, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, &SourceError{Message: "the connection settings are not usable: " + err.Error()}
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(1)
	return db, nil
}

func (s MySQLSource) Fetch(ctx context.Context, c Config) ([]Row, error) {
	return s.read(ctx, c, strings.TrimRight(strings.TrimSpace(c.Query), ";"), MaxRows)
}

func (s MySQLSource) Check(ctx context.Context, c Config) error {
	q := "SELECT * FROM (" + strings.TrimRight(strings.TrimSpace(c.Query), ";") + ") AS gatex_check LIMIT 1"
	_, err := s.read(ctx, c, q, 1)
	return err
}

func (s MySQLSource) read(ctx context.Context, c Config, query string, limit int) ([]Row, error) {
	db, err := s.open(c)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	// Read only: the query is the administrator's text.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, sourceFailure("connect", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, sourceFailure("query", err)
	}
	defer func() { _ = rows.Close() }()
	return scanRows(rows, limit)
}

// rowScanner is *sql.Rows as scanRows needs it.
type rowScanner interface {
	Columns() ([]string, error)
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func scanRows(rows rowScanner, limit int) ([]Row, error) {
	names, err := rows.Columns()
	if err != nil {
		return nil, sourceFailure("query", err)
	}
	idx := map[string]int{}
	for i, n := range names {
		if f, ok := columns[strings.ToLower(strings.TrimSpace(n))]; ok {
			idx[f] = i
		}
	}
	for _, need := range requiredColumns {
		if _, ok := idx[need]; !ok {
			return nil, &SourceError{Message: fmt.Sprintf("the query result has no %q column: it must return 模型名称, 消费者名称, 应用名称, APIKey, 用户名, 号码, 创建人 (got %s)", need, strings.Join(names, ", "))}
		}
	}
	cells := make([]sql.NullString, len(names))
	dest := make([]any, len(names))
	for i := range cells {
		dest[i] = &cells[i]
	}
	get := func(f string) string {
		i, ok := idx[f]
		if !ok || !cells[i].Valid {
			return ""
		}
		v := strings.TrimSpace(cells[i].String)
		if !utf8.ValidString(v) {
			v = strings.ToValidUTF8(v, "?")
		}
		return strings.ReplaceAll(v, "\x00", "")
	}
	var out []Row
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, sourceFailure("query", err)
		}
		r := Row{Model: get("model"), Consumer: get("consumer"), App: get("app"), Key: get("key"),
			User: get("user"), Phone: get("phone"), Creator: get("creator")}
		if r.Key == "" {
			continue
		}
		if len(out) >= limit {
			if limit == 1 {
				break
			}
			return nil, &SourceError{Message: fmt.Sprintf("the query returns more than %d rows", limit)}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, sourceFailure("query", err)
	}
	return out, nil
}

// sourceFailure words a driver error for the page. MySQL's own messages name
// tables, columns and the user, never the password.
func sourceFailure(step string, err error) error {
	var me *mysql.MySQLError
	switch {
	case errors.As(err, &me):
		return &SourceError{Message: fmt.Sprintf("%s failed: MySQL error %d: %s", step, me.Number, me.Message)}
	case errors.Is(err, context.DeadlineExceeded):
		return &SourceError{Message: step + " failed: timed out"}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return &SourceError{Message: step + " failed: cannot reach the database: " + ne.Error()}
	}
	return &SourceError{Message: step + " failed: " + err.Error()}
}
