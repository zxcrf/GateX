package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/auditlog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// auditLogRepository 审计日志仓储（raw SQL，append-only）。
// 刻意不实现单条删除：审计日志只允许追加、按保留期批量清理、以及带 2FA 的全量清空。
//
// 审计表 audit_logs 与 AIStack 共用：查询看到两边的记录，清理和清空只动 GateX 写的。
type auditLogRepository struct {
	db *sql.DB
}

// NewAuditLogRepository 创建审计日志仓储。
func NewAuditLogRepository(db *sql.DB) service.AuditLogRepository {
	return &auditLogRepository{db: db}
}

func auditLogEntry(log *service.AuditLog) *auditlog.Entry {
	e := &auditlog.Entry{
		CreatedAt: log.CreatedAt, ActorEmail: log.ActorEmail, ActorRole: log.ActorRole, AuthMethod: log.AuthMethod,
		CredentialMasked: log.CredentialMasked, Action: log.Action, Method: log.Method, Path: log.Path,
		RequestID: log.RequestID, ClientIP: log.ClientIP, UserAgent: log.UserAgent, RequestBody: log.RequestBody,
		StatusCode: log.StatusCode, LatencyMs: log.LatencyMs, Extra: log.Extra,
	}
	if log.ActorUserID != nil {
		e.ActorUserID = *log.ActorUserID
	}
	return e
}

func (r *auditLogRepository) BatchInsert(ctx context.Context, logs []*service.AuditLog) (int64, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("nil audit log repository")
	}
	if len(logs) == 0 {
		return 0, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	var inserted int64
	for _, log := range logs {
		if log == nil {
			continue
		}
		if err := auditlog.Insert(ctx, tx, auditLogEntry(log)); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		inserted++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

func (r *auditLogRepository) Insert(ctx context.Context, log *service.AuditLog) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("nil audit log repository")
	}
	if log == nil {
		return fmt.Errorf("nil audit log")
	}
	return auditlog.Insert(ctx, r.db, auditLogEntry(log))
}

// AIStack 的记录没有邮箱，取操作者的。
const (
	auditLogFrom  = "audit_logs l LEFT JOIN users u ON u.id = l.actor_user_id"
	auditLogEmail = "COALESCE(NULLIF(l.actor_email, ''), u.email, l.actor_username)"
)

func buildAuditLogsWhere(filter *service.AuditLogFilter) (string, []any) {
	clauses := make([]string, 0, 10)
	args := make([]any, 0, 10)
	clauses = append(clauses, "1=1")

	if filter.StartTime != nil {
		args = append(args, filter.StartTime.UTC())
		clauses = append(clauses, "l.occurred_at >= $"+itoa(len(args)))
	}
	if filter.EndTime != nil {
		args = append(args, filter.EndTime.UTC())
		clauses = append(clauses, "l.occurred_at <= $"+itoa(len(args)))
	}
	if filter.ActorUserID != nil {
		args = append(args, *filter.ActorUserID)
		clauses = append(clauses, "l.gateway_user_id = $"+itoa(len(args)))
	}
	if v := strings.TrimSpace(filter.ActorEmail); v != "" {
		args = append(args, "%"+escapeLikePattern(v)+"%")
		clauses = append(clauses, auditLogEmail+" ILIKE $"+itoa(len(args)))
	}
	if v := strings.TrimSpace(filter.AuthMethod); v != "" {
		args = append(args, v)
		clauses = append(clauses, "l.auth_method = $"+itoa(len(args)))
	}
	if v := strings.TrimSpace(filter.Action); v != "" {
		args = append(args, "%"+escapeLikePattern(v)+"%")
		clauses = append(clauses, "l.action ILIKE $"+itoa(len(args)))
	}
	if v := strings.TrimSpace(filter.Method); v != "" {
		args = append(args, strings.ToUpper(v))
		clauses = append(clauses, "l.method = $"+itoa(len(args)))
	}
	if v := strings.TrimSpace(filter.ClientIP); v != "" {
		args = append(args, v)
		clauses = append(clauses, "host(l.client_ip) = $"+itoa(len(args)))
	}
	if filter.Success != nil {
		if *filter.Success {
			clauses = append(clauses, "l.http_status < 400")
		} else {
			clauses = append(clauses, "l.http_status >= 400")
		}
	}
	if v := strings.TrimSpace(filter.Query); v != "" {
		args = append(args, "%"+escapeLikePattern(v)+"%")
		idx := itoa(len(args))
		clauses = append(clauses, "(l.path ILIKE $"+idx+" OR l.action ILIKE $"+idx+" OR "+auditLogEmail+" ILIKE $"+idx+")")
	}

	return "WHERE " + strings.Join(clauses, " AND "), args
}

const auditLogSelectColumns = `
  l.gatex_id,
  l.occurred_at,
  l.gateway_user_id,
  ` + auditLogEmail + `,
  l.actor_role,
  l.auth_method,
  l.credential_masked,
  l.action,
  l.method,
  l.path,
  l.request_id,
  COALESCE(host(l.client_ip), ''),
  l.user_agent,
  l.request_body,
  l.http_status,
  l.latency_ms,
  l.metadata::text`

func scanAuditLogRow(scan func(dest ...any) error) (*service.AuditLog, error) {
	item := &service.AuditLog{}
	var actorUserID sql.NullInt64
	var extraRaw string
	if err := scan(
		&item.ID,
		&item.CreatedAt,
		&actorUserID,
		&item.ActorEmail,
		&item.ActorRole,
		&item.AuthMethod,
		&item.CredentialMasked,
		&item.Action,
		&item.Method,
		&item.Path,
		&item.RequestID,
		&item.ClientIP,
		&item.UserAgent,
		&item.RequestBody,
		&item.StatusCode,
		&item.LatencyMs,
		&extraRaw,
	); err != nil {
		return nil, err
	}
	if actorUserID.Valid {
		v := actorUserID.Int64
		item.ActorUserID = &v
	}
	extraRaw = strings.TrimSpace(extraRaw)
	if extraRaw != "" && extraRaw != "null" && extraRaw != "{}" {
		extra := make(map[string]any)
		if err := json.Unmarshal([]byte(extraRaw), &extra); err == nil {
			item.Extra = extra
		}
	}
	return item, nil
}

func (r *auditLogRepository) List(ctx context.Context, filter *service.AuditLogFilter) (*service.AuditLogList, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil audit log repository")
	}
	if filter == nil {
		filter = &service.AuditLogFilter{}
	}

	page := filter.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}

	where, args := buildAuditLogsWhere(filter)
	countSQL := "SELECT COUNT(*) FROM " + auditLogFrom + " " + where
	var total int
	if err := r.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, err
	}

	offset := (page - 1) * pageSize
	argsWithLimit := append(args, pageSize, offset)
	query := "SELECT" + auditLogSelectColumns + "\nFROM " + auditLogFrom + "\n" + where + `
ORDER BY l.occurred_at DESC, l.gatex_id DESC
LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)

	rows, err := r.db.QueryContext(ctx, query, argsWithLimit...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	logs := make([]*service.AuditLog, 0, pageSize)
	for rows.Next() {
		item, err := scanAuditLogRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		// 列表页不返回 body，降低载荷；详情接口返回完整记录。
		item.RequestBody = ""
		logs = append(logs, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &service.AuditLogList{
		Logs:     logs,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

func (r *auditLogRepository) GetByID(ctx context.Context, id int64) (*service.AuditLog, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil audit log repository")
	}
	query := "SELECT" + auditLogSelectColumns + "\nFROM " + auditLogFrom + " WHERE l.gatex_id = $1"
	row := r.db.QueryRowContext(ctx, query, id)
	item, err := scanAuditLogRow(row.Scan)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, service.ErrAuditLogNotFound
		}
		return nil, err
	}
	return item, nil
}

func (r *auditLogRepository) Count(ctx context.Context) (int64, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("nil audit log repository")
	}
	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_logs WHERE source = $1", auditlog.Source).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (r *auditLogRepository) TruncateAll(ctx context.Context) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("nil audit log repository")
	}
	_, err := r.db.ExecContext(ctx, "DELETE FROM audit_logs WHERE source = $1", auditlog.Source)
	return err
}

func (r *auditLogRepository) DeleteBefore(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("nil audit log repository")
	}
	if batchSize <= 0 {
		batchSize = 5000
	}
	res, err := r.db.ExecContext(ctx, `
WITH batch AS (
  SELECT id FROM audit_logs WHERE occurred_at < $1 AND source = $3 ORDER BY occurred_at LIMIT $2
)
DELETE FROM audit_logs WHERE id IN (SELECT id FROM batch)`, cutoff.UTC(), batchSize, auditlog.Source)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
