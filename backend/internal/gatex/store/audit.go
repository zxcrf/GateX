package store

import (
	"context"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/auditlog"
)

// AuditEntry is one row of the audit log.
//
// Upstream writes it through service.AuditLogService, whose middleware records
// mutating requests and a fixed list of sensitive reads only. GateX reads that
// must be audited (a stored request body) are not on that list and the service
// is not among the module's dependencies, so they are written here,
// synchronously: the caller knows whether the entry exists before it answers.
type AuditEntry = auditlog.Entry

// InsertAuditLog writes e to the audit log.
func (s *Store) InsertAuditLog(ctx context.Context, e *AuditEntry) error {
	if e == nil {
		return fmt.Errorf("gatex store: nil audit entry")
	}
	if err := auditlog.Insert(ctx, s.ex(ctx), e); err != nil {
		return fmt.Errorf("gatex store: insert audit log: %w", err)
	}
	return nil
}
