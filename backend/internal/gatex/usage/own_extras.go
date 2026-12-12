package usage

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// MaxOwnExtrasIDs caps the request ids of one OwnUsageExtras call: one page of
// the caller's own list.
const MaxOwnExtrasIDs = MaxRecordPageSize

// UsageExtra is what GateX adds to one of the caller's own usage rows, which
// upstream's GET /usage lists without it: Record.ResponseID,
// Record.StatusCode and Record.ClientAborted (nil when the call was not
// observed). RequestID is the value the caller asked for, as given.
type UsageExtra struct {
	RequestID     string  `json:"request_id"`
	ResponseID    *string `json:"response_id"`
	StatusCode    *int    `json:"status_code"`
	ClientAborted *bool   `json:"client_aborted"`
}

// ownExtrasQuery: each asked value probes idx_usage_logs_request_id_api_key_unique
// twice (as given and in the "client:" form, like RecordFilter.RequestID), keeps
// the rows of the caller's own upstream user and reads gatex_response_ids by
// its key. Should one value find several rows (the same id on two keys), the
// form as given wins, then the newest row.
const ownExtrasQuery = `
SELECT DISTINCT ON (q.v) q.v, x.response_id, x.status_code, x.client_aborted
FROM unnest($2::text[]) AS q(v)
JOIN usage_logs ul ON ul.request_id IN (q.v, $3::text || q.v) AND ul.user_id = $1
LEFT JOIN gatex_response_ids x ON x.request_id = ul.request_id AND x.api_key_id = ul.api_key_id
ORDER BY q.v, ul.request_id = q.v DESC, ul.id DESC`

// OwnUsageExtras returns the UsageExtra of every value of requestIDs that names
// a usage row of nativeUserID (the caller's own upstream user); a value naming
// anyone else's row, or none, is simply absent. requestIDs holds at most
// MaxOwnExtrasIDs values (ErrInvalidFilter otherwise).
func (s *Service) OwnUsageExtras(ctx context.Context, nativeUserID int64, requestIDs []string) ([]UsageExtra, error) {
	if len(requestIDs) > MaxOwnExtrasIDs {
		return nil, ErrInvalidFilter
	}
	out := []UsageExtra{}
	if nativeUserID <= 0 || len(requestIDs) == 0 {
		return out, nil
	}
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, ownExtrasQuery, nativeUserID, pq.Array(requestIDs), requestIDPrefix)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				e       UsageExtra
				respID  sql.NullString
				status  sql.NullInt32
				aborted sql.NullBool
			)
			if err := rows.Scan(&e.RequestID, &respID, &status, &aborted); err != nil {
				return err
			}
			if respID.Valid {
				e.ResponseID = &respID.String
			}
			if status.Valid {
				v := int(status.Int32)
				e.StatusCode = &v
			}
			if aborted.Valid {
				e.ClientAborted = &aborted.Bool
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: own extras: %w", err)
	}
	return out, nil
}
