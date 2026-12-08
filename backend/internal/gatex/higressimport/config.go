package higressimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// SettingKey is the row of upstream's settings table that holds the Config.
const SettingKey = "gatex_higress_import"

// DefaultQuery is the query of the Higress console's own export: one row per
// key and model route. Its result columns are matched by their aliases.
const DefaultQuery = `SELECT
    r.model_name      AS '模型名称',
    k.name            AS '消费者名称',
    c.app_name        AS '应用名称',
    k.credential      AS 'APIKey',
    k.route_id,
    rel.user_name     AS '用户名',
    rel.phone_number  AS '号码',
    c.user_name       AS '创建人'
FROM higress.higress_plugin_key_auth k
JOIN higress.higress_route_tbl r
    ON r.id = k.route_id
    AND r.deleted = 0
LEFT JOIN higress.higress_plugin_auth_consumer c
    ON c.h_id = k.h_id
    AND c.name = k.name
    AND c.deleted = 0
    AND c.is_admin = 0
LEFT JOIN maas.external_apikey_user_relation rel
    ON rel.apikey_name = k.name
    AND rel.deleted = 0
WHERE k.deleted = 0`

// Config is where the Higress data is read from and where it goes in GateX.
type Config struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Database string `json:"database"`
	// Query is the SELECT run on the Higress database.
	Query string `json:"query"`
	// TeamID is the GateX team the people join; GroupID the group of the keys.
	TeamID  int64 `json:"team_id"`
	GroupID int64 `json:"group_id"`
	// EmailDomain makes <phone>@<domain>.
	EmailDomain string `json:"email_domain"`
	// ModelMap renames models: Higress model name (lower case) -> GateX model
	// code; an empty code leaves the model out.
	ModelMap map[string]string `json:"model_map"`
}

// ConfigView is the Config as the page gets it: never the password.
type ConfigView struct {
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	Username    string            `json:"username"`
	HasPassword bool              `json:"has_password"`
	Database    string            `json:"database"`
	Query       string            `json:"query"`
	TeamID      int64             `json:"team_id"`
	GroupID     int64             `json:"group_id"`
	EmailDomain string            `json:"email_domain"`
	ModelMap    map[string]string `json:"model_map"`
	// Configured is false until a connection was saved.
	Configured bool `json:"configured"`
}

// ConfigInput is a save or a connection test. Password nil keeps the stored one.
type ConfigInput struct {
	Host        string
	Port        int
	Username    string
	Password    *string
	Database    string
	Query       string
	TeamID      int64
	GroupID     int64
	EmailDomain string
	ModelMap    map[string]string
}

// InvalidError is a refused input; Field names what to correct.
type InvalidError struct {
	Field   string
	Message string
}

func (e *InvalidError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, format string, a ...any) error {
	return &InvalidError{Field: field, Message: fmt.Sprintf(format, a...)}
}

var (
	hostRE   = regexp.MustCompile(`^[A-Za-z0-9._:\-\[\]]{1,253}$`)
	domainRE = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
)

func defaultConfig() Config {
	return Config{Port: 3306, Query: DefaultQuery, EmailDomain: DefaultEmailDomain, ModelMap: map[string]string{}}
}

func (c Config) view(configured bool) ConfigView {
	mm := c.ModelMap
	if mm == nil {
		mm = map[string]string{}
	}
	return ConfigView{Host: c.Host, Port: c.Port, Username: c.Username, HasPassword: c.Password != "", Database: c.Database,
		Query: c.Query, TeamID: c.TeamID, GroupID: c.GroupID, EmailDomain: c.EmailDomain, ModelMap: mm, Configured: configured}
}

// merge applies an input on the stored config and validates the outcome.
// connectionOnly skips the GateX side (a connection test before the first save).
func (c Config) merge(in ConfigInput, connectionOnly bool) (Config, error) {
	out := Config{Host: strings.TrimSpace(in.Host), Port: in.Port, Username: strings.TrimSpace(in.Username), Password: c.Password,
		Database: strings.TrimSpace(in.Database), Query: strings.TrimSpace(in.Query), TeamID: in.TeamID, GroupID: in.GroupID,
		EmailDomain: strings.ToLower(strings.TrimSpace(in.EmailDomain)), ModelMap: map[string]string{}}
	if in.Password != nil {
		out.Password = *in.Password
	}
	if out.Query == "" {
		out.Query = DefaultQuery
	}
	if out.EmailDomain == "" {
		out.EmailDomain = DefaultEmailDomain
	}
	switch {
	case !hostRE.MatchString(out.Host):
		return out, invalid("host", "a host name or an IP address is required")
	case out.Port < 1 || out.Port > 65535:
		return out, invalid("port", "must be between 1 and 65535")
	case out.Username == "" || len(out.Username) > 128:
		return out, invalid("username", "is required")
	case len(out.Password) > 512:
		return out, invalid("password", "is too long")
	case out.Database == "" || len(out.Database) > 128 || strings.ContainsAny(out.Database, "/?& \t\r\n"):
		return out, invalid("database", "is required")
	case !domainRE.MatchString(out.EmailDomain) || len(out.EmailDomain) > 100:
		return out, invalid("email_domain", "must be a domain such as 139.com")
	}
	if err := checkQuery(out.Query); err != nil {
		return out, err
	}
	for from, to := range in.ModelMap {
		from, to = strings.ToLower(strings.TrimSpace(from)), strings.TrimSpace(to)
		if from == "" || len(from) > 200 || len(to) > 200 || !utf8.ValidString(from+to) {
			return out, invalid("model_map", "a model name is empty or too long")
		}
		out.ModelMap[from] = to
	}
	if len(out.ModelMap) > 500 {
		return out, invalid("model_map", "at most 500 models")
	}
	if !connectionOnly && (out.TeamID <= 0 || out.GroupID <= 0) {
		return out, invalid("team_id", "the team and the key group are required")
	}
	return out, nil
}

var (
	selectRE = regexp.MustCompile(`(?is)^\s*select\s`)
	// A second statement or a write is refused before anything is sent; the
	// query also runs in a read-only transaction.
	writeRE = regexp.MustCompile(`(?i)\b(insert|update|delete|drop|alter|truncate|create|grant|revoke|into\s+outfile|into\s+dumpfile)\b`)
)

// checkQuery accepts one SELECT statement. Comments are dropped first so a
// keyword inside one neither passes nor fails the check.
func checkQuery(q string) error {
	if len(q) > 20000 || !utf8.ValidString(q) {
		return invalid("query", "is too long")
	}
	plain := stripSQLNoise(q)
	body := strings.TrimRight(strings.TrimSpace(plain), ";")
	switch {
	case !selectRE.MatchString(body):
		return invalid("query", "must be one SELECT statement")
	case strings.Contains(body, ";"):
		return invalid("query", "must be one statement (no ';' inside)")
	case writeRE.MatchString(body):
		return invalid("query", "must only read (a writing keyword was found)")
	}
	return nil
}

// stripSQLNoise blanks out comments and quoted text (string literals and
// quoted identifiers), which may hold any word or a ';'.
func stripSQLNoise(q string) string {
	var b strings.Builder
	for i := 0; i < len(q); i++ {
		switch c := q[i]; {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < len(q) && q[j] != c {
				if q[j] == '\\' && c != '`' {
					j++
				}
				j++
			}
			_ = b.WriteByte(' ')
			i = j
		case c == '-' && i+1 < len(q) && q[i+1] == '-', c == '#':
			for i < len(q) && q[i] != '\n' {
				i++
			}
			_ = b.WriteByte('\n')
		case c == '/' && i+1 < len(q) && q[i+1] == '*':
			end := strings.Index(q[i+2:], "*/")
			if end < 0 {
				return b.String()
			}
			i += end + 3
			_ = b.WriteByte(' ')
		default:
			_ = b.WriteByte(c)
		}
	}
	return b.String()
}

// ErrStoreUnavailable: the module was built without a database.
var ErrStoreUnavailable = errors.New("higressimport: no database")

// configStore keeps the Config in upstream's settings table.
type configStore struct{ db *sql.DB }

func (s configStore) load(ctx context.Context) (Config, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultConfig(), false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	c := defaultConfig()
	if err := json.Unmarshal([]byte(value), &c); err != nil {
		return defaultConfig(), false, nil
	}
	return c, true, nil
}

func (s configStore) save(ctx context.Context, c Config) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, SettingKey, string(b))
	return err
}
