package opsagent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SummerTea/agentkit"
)

const (
	sqlQueryTimeout        = 5 * time.Second
	sqlQueryMaxRows        = 200
	sqlQueryMaxFieldBytes  = 2 * 1024
	sqlQueryMaxOutputBytes = 48 * 1024
	sqlQueryMaxLen         = 8 * 1024
)

// sqlQueryTool exposes a guarded, read-only PostgreSQL diagnostic query tool.
// It reuses the host connection pool and never accepts caller-supplied DSNs.
type sqlQueryTool struct {
	svc *Service
}

func (s *Service) newSQLQueryTool() agentkit.Tool {
	return &sqlQueryTool{svc: s}
}

func (t *sqlQueryTool) Name() string { return "gatex_sql_query" }

func (t *sqlQueryTool) Description() string {
	return "在只读事务中执行单条 PostgreSQL 只读诊断 SQL（SELECT/WITH/EXPLAIN），超时 5s、最多返回 200 行并标注截断。拒绝多语句、写操作、DDL、高危系统函数与敏感表列（凭据/密钥原文/密码哈希/TOTP/私钥）；系统设置中的密钥类配置值自动脱敏。未配置数据库时返回结构化不可用状态。"
}

func (t *sqlQueryTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "单条只读 SQL（SELECT、WITH 或 EXPLAIN），必须显式字段投影并带 LIMIT"}
		},
		"required": ["query"]
	}`)
}

func (t *sqlQueryTool) ReadOnly() bool       { return true }
func (t *sqlQueryTool) RequireConfirm() bool { return false }

func (t *sqlQueryTool) Execute(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return "", fmt.Errorf("gatex_sql_query 参数无效：拒绝调用")
	}
	info, err := validateSQLQuery(in.Query)
	if err != nil {
		return "", err
	}
	if t.svc == nil || t.svc.deps.DB == nil {
		return encodeSQLJSON(map[string]any{
			"ok":        false,
			"available": false,
			"tool":      "gatex_sql_query",
			"reason":    "DATABASE_NOT_CONFIGURED",
			"message":   "未配置数据库连接，无法执行只读 SQL 诊断",
		})
	}

	columns, rawRows, rowTruncated, err := queryReadOnlySQL(ctx, t.svc.deps.DB, in.Query)
	if err != nil {
		return "", fmt.Errorf("gatex_sql_query 执行失败：%s", agentkit.DefaultRedactor().Redact(strings.TrimSpace(err.Error())))
	}

	payload := buildSQLPayload(columns, rawRows, rowTruncated, info)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("gatex_sql_query 响应编码失败")
	}
	out := agentkit.DefaultRedactor().Redact(string(encoded))
	rows, _ := payload["rows"].([][]any)
	for len(rows) > 0 && len(out) > sqlQueryMaxOutputBytes {
		rows = rows[:len(rows)-1]
		payload["rows"] = rows
		payload["row_count"] = len(rows)
		payload["truncated"] = true
		encoded, err = json.Marshal(payload)
		if err != nil {
			return "", fmt.Errorf("gatex_sql_query 响应编码失败")
		}
		out = agentkit.DefaultRedactor().Redact(string(encoded))
	}
	return out, nil
}

func encodeSQLJSON(payload map[string]any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", errors.New("gatex_sql_query 响应编码失败")
	}
	return string(raw), nil
}

// queryReadOnlySQL runs query inside a PostgreSQL engine-level READ ONLY
// transaction with a 5s statement timeout and always rolls it back.
func queryReadOnlySQL(ctx context.Context, db *sql.DB, query string) ([]string, [][]any, bool, error) {
	qctx, cancel := context.WithTimeout(ctx, sqlQueryTimeout)
	defer cancel()

	tx, err := db.BeginTx(qctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(qctx, "SET LOCAL statement_timeout = 5000"); err != nil {
		return nil, nil, false, err
	}
	rows, err := tx.QueryContext(qctx, query)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}
	out := make([][]any, 0, min(len(cols)*4, sqlQueryMaxRows))
	truncated := false
	for rows.Next() {
		if len(out) == sqlQueryMaxRows {
			truncated = true
			cancel()
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, false, err
		}
		out = append(out, vals)
	}
	if !truncated {
		if err := rows.Err(); err != nil {
			return nil, nil, false, err
		}
	}
	return cols, out, truncated, nil
}

func buildSQLPayload(columns []string, rawRows [][]any, rowTruncated bool, info sqlGuardInfo) map[string]any {
	truncated := rowTruncated
	colLower := make([]string, len(columns))
	for i, c := range columns {
		colLower[i] = strings.ToLower(strings.TrimSpace(c))
	}
	keyIdx := -1
	valueCols := map[int]bool{}
	if info.settingsReferenced {
		for i, c := range colLower {
			if c == "key" {
				keyIdx = i
			}
			if c == "value" || info.valueAliases[c] {
				valueCols[i] = true
			}
		}
	}
	secretOnly := false
	if info.settingsReferenced && len(valueCols) > 0 && keyIdx < 0 {
		if len(info.literals) == 0 {
			secretOnly = true
		} else {
			for _, lit := range info.literals {
				if isSecretSettingName(lit) {
					secretOnly = true
					break
				}
			}
		}
	}

	budget := sqlQueryMaxOutputBytes - 1024
	used := 0
	rows := make([][]any, 0, len(rawRows))
	for _, raw := range rawRows {
		rowSecret := secretOnly
		if keyIdx >= 0 && keyIdx < len(raw) {
			rowSecret = isSecretSettingName(cellString(raw[keyIdx]))
		}
		row := make([]any, len(columns))
		for i, v := range raw {
			if (i < len(columns) && sensitiveResultColumn(columns[i], info)) || (rowSecret && valueCols[i]) {
				row[i] = "[REDACTED]"
				continue
			}
			cell := sqlCellJSONValue(v)
			if s, ok := cell.(string); ok {
				if cut, didCut := truncateUTF8(s, sqlQueryMaxFieldBytes); didCut {
					cell = cut
					truncated = true
				}
			}
			row[i] = cell
		}
		rowJSON, err := json.Marshal(row)
		if err != nil || used+len(rowJSON)+1 > budget {
			truncated = true
			break
		}
		used += len(rowJSON) + 1
		rows = append(rows, row)
	}
	return map[string]any{
		"ok":        true,
		"columns":   columns,
		"row_count": len(rows),
		"rows":      rows,
		"truncated": truncated,
		"row_limit": sqlQueryMaxRows,
	}
}

func sqlCellJSONValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(x)
	case string:
		return x
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case int64, int32, int16, int8, int, float64, float32, bool:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func cellString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(x)
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func truncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(truncated)", true
}

/* ---------------- SQL lexical guard ---------------- */

type sqlTokenKind int

const (
	sqlTokIdent sqlTokenKind = iota
	sqlTokQuotedIdent
	sqlTokString
	sqlTokNumber
	sqlTokPunct
)

type sqlToken struct {
	kind sqlTokenKind
	text string
}

type sqlGuardInfo struct {
	literals           []string
	settingsReferenced bool
	apiKeysReferenced  bool
	valueAliases       map[string]bool
}

var sqlBlockedKeywords = map[string]bool{
	"insert": true, "update": true, "delete": true, "merge": true,
	"truncate": true, "create": true, "alter": true, "drop": true,
	"grant": true, "revoke": true, "copy": true, "call": true, "do": true,
	"vacuum": true, "analyze": true, "reindex": true, "cluster": true,
	"refresh": true, "lock": true, "set": true, "reset": true,
	"listen": true, "notify": true, "unlisten": true, "prepare": true,
	"execute": true, "deallocate": true, "discard": true, "checkpoint": true,
	"comment": true, "begin": true, "commit": true, "rollback": true,
	"savepoint": true, "release": true, "start": true, "security": true,
	"into": true, "share": true, "attach": true, "detach": true, "import": true,
}

var sqlSensitiveTables = map[string]bool{
	"security_secrets":          true,
	"passkey_credentials":       true,
	"passkey_user_handles":      true,
	"mcp_oauth_credentials":     true,
	"mcp_oauth_codes":           true,
	"mcp_oauth_grants":          true,
	"pending_auth_sessions":     true,
	"scoped_admin_api_keys":     true,
	"deleted_api_key_audits":    true,
	"gatex_higress_import_keys": true,
}

var sqlSensitiveColumns = map[string]bool{
	"password": true, "password_hash": true, "credentials": true,
	"credential_data": true, "totp_secret": true, "totp_secret_encrypted": true,
	"private_key": true, "client_secret": true, "access_token": true,
	"refresh_token": true, "secret_key": true, "signing_key": true,
	"encryption_key": true, "api_key": true, "api_key_encrypted": true,
	"key_hash": true, "code_hash": true, "prompt_hash": true,
	"session_token": true, "completion_code_hash": true,
	"registration_password_hash": true, "mutation_token": true,
	"idempotency_key_hash": true, "credential_masked": true,
}

var sqlDangerousFunctions = map[string]bool{
	"pg_read_file": true, "pg_read_binary_file": true, "pg_stat_file": true,
	"pg_terminate_backend": true, "pg_cancel_backend": true, "pg_reload_conf": true,
	"pg_rotate_logfile": true, "pg_switch_wal": true, "pg_create_restore_point": true,
	"pg_promote": true, "pg_sleep": true, "pg_sleep_for": true, "pg_sleep_until": true,
	"lo_import": true, "lo_export": true, "lo_unlink": true, "lo_get": true, "lo_put": true,
	"dblink": true, "dblink_exec": true, "set_config": true,
	"pg_advisory_lock": true, "pg_try_advisory_lock": true,
	"pg_advisory_xact_lock": true, "pg_notify": true,
	"query_to_xml": true, "query_to_xmlschema": true, "query_to_xml_and_xmlschema": true,
	"table_to_xml": true, "table_to_xmlschema": true, "schema_to_xml": true,
	"database_to_xml": true, "cursor_to_xml": true,
}

var secretSettingNamePattern = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|jwt|signing|encrypt|authorization|cookie)`)

func isSecretSettingName(name string) bool {
	return secretSettingNamePattern.MatchString(strings.TrimSpace(name))
}

func validateSQLQuery(raw string) (sqlGuardInfo, error) {
	info := sqlGuardInfo{valueAliases: map[string]bool{}}
	if strings.TrimSpace(raw) == "" {
		return info, errors.New("gatex_sql_query 拒绝调用：query 不能为空")
	}
	if len(raw) > sqlQueryMaxLen {
		return info, errors.New("gatex_sql_query 拒绝调用：SQL 过长")
	}
	if strings.ContainsRune(raw, '\x00') {
		return info, errors.New("gatex_sql_query 拒绝调用：SQL 含非法控制字符")
	}
	tokens, literals, err := lexSQL(raw)
	if err != nil {
		return info, fmt.Errorf("gatex_sql_query 拒绝调用：%v", err)
	}
	info.literals = literals
	if len(tokens) == 0 {
		return info, errors.New("gatex_sql_query 拒绝调用：SQL 为空")
	}

	semiIdx := -1
	for i, tok := range tokens {
		if tok.kind == sqlTokPunct && tok.text == ";" {
			if semiIdx >= 0 || i != len(tokens)-1 {
				return info, errors.New("gatex_sql_query 拒绝调用：仅允许单条 SQL 语句")
			}
			semiIdx = i
		}
	}
	if semiIdx == len(tokens)-1 {
		tokens = tokens[:semiIdx]
	}
	if len(tokens) == 0 {
		return info, errors.New("gatex_sql_query 拒绝调用：SQL 为空")
	}

	firstIdx := 0
	for firstIdx < len(tokens) && tokens[firstIdx].kind == sqlTokPunct && tokens[firstIdx].text == "(" {
		firstIdx++
	}
	if firstIdx >= len(tokens) || tokens[firstIdx].kind != sqlTokIdent {
		return info, errors.New("gatex_sql_query 拒绝调用：仅允许 SELECT、WITH 或 EXPLAIN 只读查询")
	}
	switch tokens[firstIdx].text {
	case "select", "with", "explain":
	default:
		return info, errors.New("gatex_sql_query 拒绝调用：仅允许 SELECT、WITH 或 EXPLAIN 只读查询")
	}

	depth := 0
	for _, tok := range tokens {
		if tok.kind == sqlTokPunct {
			switch tok.text {
			case "(":
				depth++
			case ")":
				if depth > 0 {
					depth--
				}
			case "*":
				if depth == 0 {
					return info, errors.New("gatex_sql_query 拒绝调用：禁止 SELECT * 投影，请显式列出字段")
				}
			}
			continue
		}
		if tok.kind != sqlTokIdent && tok.kind != sqlTokQuotedIdent {
			continue
		}
		word := tok.text
		if sqlBlockedKeywords[word] {
			return info, fmt.Errorf("gatex_sql_query 拒绝调用：禁止的语句关键字 %q", word)
		}
		if sqlSensitiveTables[word] {
			return info, fmt.Errorf("gatex_sql_query 拒绝调用：禁止访问敏感表 %s", word)
		}
		if sqlSensitiveColumns[word] {
			return info, fmt.Errorf("gatex_sql_query 拒绝调用：禁止访问敏感列 %s", word)
		}
		if sqlDangerousFunctions[word] || strings.HasPrefix(word, "pg_ls_") || strings.HasPrefix(word, "pg_read_") || strings.HasPrefix(word, "lo_") || strings.HasPrefix(word, "dblink") {
			return info, fmt.Errorf("gatex_sql_query 拒绝调用：禁止调用高危函数 %s", word)
		}
		if word == "settings" {
			info.settingsReferenced = true
		}
		if word == "api_keys" {
			info.apiKeysReferenced = true
		}
	}
	if info.apiKeysReferenced {
		for _, tok := range tokens {
			if (tok.kind == sqlTokIdent || tok.kind == sqlTokQuotedIdent) && tok.text == "key" {
				return info, errors.New("gatex_sql_query 拒绝调用：禁止访问 api_keys 密钥原文列 key")
			}
		}
	}
	for i, tok := range tokens {
		if tok.kind != sqlTokIdent || tok.text != "value" {
			continue
		}
		if i+2 < len(tokens) && tokens[i+1].kind == sqlTokIdent && tokens[i+1].text == "as" &&
			(tokens[i+2].kind == sqlTokIdent || tokens[i+2].kind == sqlTokQuotedIdent) {
			info.valueAliases[tokens[i+2].text] = true
		}
	}
	return info, nil
}

func sensitiveResultColumn(col string, info sqlGuardInfo) bool {
	lc := strings.ToLower(strings.TrimSpace(col))
	if sqlSensitiveColumns[lc] {
		return true
	}
	if info.apiKeysReferenced && lc == "key" {
		return true
	}
	return false
}

func lexSQL(input string) ([]sqlToken, []string, error) {
	tokens := make([]sqlToken, 0, 32)
	var literals []string
	i, n := 0, len(input)
	for i < n {
		c := input[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
			i++
			continue
		}
		if c == '-' && i+1 < n && input[i+1] == '-' {
			i += 2
			for i < n && input[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && input[i+1] == '*' {
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if input[i] == '/' && i+1 < n && input[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if input[i] == '*' && i+1 < n && input[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			if depth != 0 {
				return nil, nil, errors.New("SQL 注释未闭合")
			}
			continue
		}
		if c == '\'' {
			s, next, err := readSQLSingleQuoted(input, i, false)
			if err != nil {
				return nil, nil, err
			}
			literals = append(literals, s)
			tokens = append(tokens, sqlToken{kind: sqlTokString})
			i = next
			continue
		}
		if (c == 'e' || c == 'E') && i+1 < n && input[i+1] == '\'' && (i == 0 || !isSQLIdentChar(input[i-1])) {
			s, next, err := readSQLSingleQuoted(input, i+1, true)
			if err != nil {
				return nil, nil, err
			}
			literals = append(literals, s)
			tokens = append(tokens, sqlToken{kind: sqlTokString})
			i = next
			continue
		}
		if c == '"' {
			var b strings.Builder
			j := i + 1
			closed := false
			for j < n {
				if input[j] == '"' {
					if j+1 < n && input[j+1] == '"' {
						_ = b.WriteByte('"')
						j += 2
						continue
					}
					j++
					closed = true
					break
				}
				_ = b.WriteByte(input[j])
				j++
			}
			if !closed {
				return nil, nil, errors.New("SQL 引号标识符未闭合")
			}
			tokens = append(tokens, sqlToken{kind: sqlTokQuotedIdent, text: strings.ToLower(b.String())})
			i = j
			continue
		}
		if c == '$' {
			if tag, ok := sqlDollarQuoteTag(input, i); ok {
				rest := input[i+len(tag):]
				end := strings.Index(rest, tag)
				if end < 0 {
					return nil, nil, errors.New("SQL 美元引号字符串未闭合")
				}
				literals = append(literals, rest[:end])
				tokens = append(tokens, sqlToken{kind: sqlTokString})
				i += len(tag) + end + len(tag)
				continue
			}
		}
		if isSQLIdentStart(c) {
			j := i + 1
			for j < n && isSQLIdentChar(input[j]) {
				j++
			}
			tokens = append(tokens, sqlToken{kind: sqlTokIdent, text: strings.ToLower(input[i:j])})
			i = j
			continue
		}
		if c >= '0' && c <= '9' {
			j := i + 1
			for j < n && (isSQLDigit(input[j]) || input[j] == '.' || input[j] == '_') {
				j++
			}
			tokens = append(tokens, sqlToken{kind: sqlTokNumber})
			i = j
			continue
		}
		tokens = append(tokens, sqlToken{kind: sqlTokPunct, text: string(c)})
		i++
	}
	return tokens, literals, nil
}

func readSQLSingleQuoted(input string, quoteIdx int, escape bool) (string, int, error) {
	var b strings.Builder
	i := quoteIdx + 1
	for i < len(input) {
		c := input[i]
		if c == '\'' {
			if i+1 < len(input) && input[i+1] == '\'' {
				_ = b.WriteByte('\'')
				i += 2
				continue
			}
			return b.String(), i + 1, nil
		}
		if escape && c == '\\' && i+1 < len(input) {
			_ = b.WriteByte(input[i+1])
			i += 2
			continue
		}
		_ = b.WriteByte(c)
		i++
	}
	return "", 0, errors.New("SQL 字符串未闭合")
}

func sqlDollarQuoteTag(input string, pos int) (string, bool) {
	j := pos + 1
	if j < len(input) && input[j] == '$' {
		return "$$", true
	}
	if j >= len(input) || !isSQLIdentStart(input[j]) {
		return "", false
	}
	k := j + 1
	for k < len(input) && isSQLIdentChar(input[k]) {
		k++
	}
	if k < len(input) && input[k] == '$' {
		return input[pos : k+1], true
	}
	return "", false
}

func isSQLIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isSQLIdentChar(c byte) bool {
	return isSQLIdentStart(c) || isSQLDigit(c) || c == '$'
}

func isSQLDigit(c byte) bool { return c >= '0' && c <= '9' }
