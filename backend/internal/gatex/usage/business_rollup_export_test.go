//go:build integration

package usage

import (
	"context"
	"database/sql"
	"time"
)

// BusinessSrcForTest builds the three-layer src clause of a window for the
// measurement test: the WITH prefix and its arguments, and ok=false when no
// summary covers the window (the caller then keeps the raw query).
func (s *Service) BusinessSrcForTest(ctx context.Context, tx *sql.Tx, start, end time.Time, loc *time.Location, allowDaily, needTask bool) (string, []any, bool, error) {
	segs, err := s.businessPlanSegments(ctx, tx, start, end, loc, allowDaily)
	if err != nil {
		return "", nil, false, err
	}
	if !businessSegmentsHaveRollup(segs) {
		return "", nil, false, nil
	}
	a := &sqlArgs{}
	return businessSrcCTE(a, segs, loc, needTask), a.args, true, nil
}
