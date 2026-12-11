package usage

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// RecordSummary is the totals of the usage records one 调用明细 query matches:
// the four cards above the list. It reads the same rows as the list (the same
// scope, filters and range), so the cards and the rows always agree.
type RecordSummary struct {
	Requests int64 `json:"requests"`
	// TotalTokens is all the input (the cache read and written included) plus
	// the output, the token figure of every page.
	TotalTokens int64 `json:"total_tokens"`
	// ActualCost is what was charged (balance or subscription).
	ActualCost float64 `json:"actual_cost"`
	// AverageDurationMs is over the rows that have a duration; nil when none has.
	AverageDurationMs *float64 `json:"average_duration_ms"`
}

// summaryCols are the aggregates one chunk adds to a RecordSummary.
const summaryCols = `COUNT(*),
       COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)::bigint,
       COALESCE(SUM(ul.actual_cost), 0)::float8,
       COALESCE(SUM(ul.duration_ms) FILTER (WHERE ul.duration_ms > 0), 0)::float8,
       COUNT(*) FILTER (WHERE ul.duration_ms > 0)`

// summaryAcc sums the chunks of one summary.
type summaryAcc struct {
	requests, tokens, timed int64
	cost, durationSum       float64
}

func (a *summaryAcc) add(ctx context.Context, tx *sql.Tx, query string, args []any) error {
	var n, tok, timed int64
	var cost, dur float64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&n, &tok, &cost, &dur, &timed); err != nil {
		return err
	}
	a.requests += n
	a.tokens += tok
	a.cost += cost
	a.durationSum += dur
	a.timed += timed
	return nil
}

func (a summaryAcc) result() *RecordSummary {
	out := &RecordSummary{Requests: a.requests, TotalTokens: a.tokens, ActualCost: a.cost}
	if a.timed > 0 {
		avg := a.durationSum / float64(a.timed)
		out.AverageDurationMs = &avg
	}
	return out
}

// RecordsSummary is the totals of what Records lists for the same team, scope
// and query (cursor, order and page size do not matter). Bounded by
// queryTimeout: a summary that does not finish is ErrQueryTimeout.
func (s *Service) RecordsSummary(ctx context.Context, actorScopePath string, platform bool, teamID int64, q RecordQuery) (*RecordSummary, error) {
	if err := checkRecordRange(q.Start, q.End, q.Filter.SessionID); err != nil {
		return nil, err
	}
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, q.Subtree)
	if err != nil {
		return nil, err
	}
	if q.Filter.MemberID > 0 {
		if ids, err = s.onlyMember(ctx, ids, q.Filter.MemberID); err != nil {
			return nil, err
		}
	}
	return s.summarize(ctx, ids, q)
}

// OwnRecordsSummary is the totals of what OwnRecords lists for the same query.
func (s *Service) OwnRecordsSummary(ctx context.Context, nativeUserID int64, q RecordQuery) (*RecordSummary, error) {
	if err := checkRecordRange(q.Start, q.End, q.Filter.SessionID); err != nil {
		return nil, err
	}
	return s.summarize(ctx, ownIDs(nativeUserID), q)
}

// summarize totals the rows of ids that match q (the range already checked).
func (s *Service) summarize(ctx context.Context, ids []int64, q RecordQuery) (*RecordSummary, error) {
	var acc summaryAcc
	if len(ids) == 0 {
		return acc.result(), nil
	}
	cond, args := q.Filter.where(q.Start, q.End)
	query := `SELECT ` + summaryCols + ` FROM usage_logs ul WHERE ul.user_id = ANY($1::bigint[])` + cond
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		acc = summaryAcc{}
		cargs := append([]any{}, args...)
		for i := 0; i < len(ids); i += ChunkSize {
			cargs[0] = pq.Array(ids[i:min(i+ChunkSize, len(ids))])
			if err := acc.add(ctx, tx, query, cargs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: records summary: %w", err)
	}
	return acc.result(), nil
}

// PlatformRecordsSummary is the totals of what PlatformRecords lists for the
// same query (cursor, order and page size do not matter).
func (s *Service) PlatformRecordsSummary(ctx context.Context, actorScopePath string, q PlatformRecordQuery) (*RecordSummary, error) {
	if err := checkRecordRange(q.Start, q.End, q.Filter.SessionID); err != nil {
		return nil, err
	}
	if err := q.Filter.validate(); err != nil {
		return nil, err
	}
	var ids []int64
	form := formAll
	if f := q.Filter; f.TeamID > 0 {
		var err error
		if ids, err = s.scopeIDs(ctx, actorScopePath, true, f.TeamID, f.Subtree); err != nil {
			return nil, err
		}
		if f.UserID > 0 {
			ids = onlyID(ids, f.UserID)
		}
	} else if f.UserID > 0 {
		ids = []int64{f.UserID}
	}
	var acc summaryAcc
	if q.Filter.TeamID > 0 || q.Filter.UserID > 0 {
		if len(ids) == 0 {
			return acc.result(), nil
		}
		form = formAny
	}
	where := `ul.user_id = ANY($1::bigint[])`
	if form == formAll {
		where = `$1::bigint[] IS NULL`
	}
	cond, args := q.Filter.where(q.Start, q.End)
	query := `SELECT ` + summaryCols + ` FROM usage_logs ul WHERE ` + where + cond
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		acc = summaryAcc{}
		cargs := append([]any{}, args...)
		return eachChunk(ids, form, func(chunk any) error {
			cargs[0] = chunk
			return acc.add(ctx, tx, query, cargs)
		})
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: platform records summary: %w", err)
	}
	return acc.result(), nil
}
