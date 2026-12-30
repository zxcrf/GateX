//go:build integration

package usage

import (
	"context"
	"database/sql"
	"time"
)

// BusinessSrcForTest builds the rollup-only src clause of a window for the
// measurement test: the WITH prefix and its arguments, and ok=false when no
// summary covers the window.
func (s *Service) BusinessSrcForTest(ctx context.Context, tx *sql.Tx, start, end time.Time, loc *time.Location, allowDaily, _ bool) (string, []any, bool, error) {
	segs, err := s.businessPlanSegments(ctx, tx, start, end, loc, allowDaily)
	if err != nil {
		return "", nil, false, err
	}
	a := &sqlArgs{}
	return businessSrcCTE(a, segs, loc), a.args, len(segs) > 0, nil
}
