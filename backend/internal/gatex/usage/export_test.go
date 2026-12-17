//go:build integration

package usage

import (
	"context"
	"sort"
	"time"
)

// UserMetricsForTest exposes the chunked metrics query to the measurement test.
func (s *Service) UserMetricsForTest(ctx context.Context, ids []int64, start, end time.Time) (map[int64]Metrics, error) {
	return s.fetchMetrics(ctx, ids, start, end)
}

// StripForTest copies a record without its unexported bookkeeping, for comparing.
func StripForTest(r *Record) *Record {
	c := *r
	c.nativeUserID = 0
	return &c
}

// PageQueryForTest returns the first-page query of a record listing and its
// arguments (args[0], the id list, is left for the caller).
func PageQueryForTest(f RecordFilter, start, end time.Time, limit int, lateral bool) (string, []any) {
	cond, args := f.where(start, end)
	return pageQuery(cond, args, nil, false, limit, lateral)
}

// PlatformPageQueryForTest returns the first-page query of a platform listing
// without a team or user filter (the formAll form), with its arguments.
func PlatformPageQueryForTest(f PlatformRecordFilter, start, end time.Time, limit int) (string, []any) {
	cond, args := f.where(start, end)
	return viewPageQuery(platformView, cond, args, nil, false, limit, formAll)
}

// OwnExtrasQueryForTest is OwnUsageExtras' query (arguments: the upstream user,
// the request ids, the "client:" prefix), for plan checks.
const OwnExtrasQueryForTest = ownExtrasQuery

// SetTimeoutsForTest changes the query and count deadlines and returns a
// function that restores them.
func SetTimeoutsForTest(query, count time.Duration) func() {
	oldQ, oldC := queryTimeout, countTimeout
	queryTimeout, countTimeout = query, count
	return func() { queryTimeout, countTimeout = oldQ, oldC }
}

// SetPivotSQLForTest switches the pivot statement builder between the
// merged-window form (default) and the legacy two-window form, and returns a
// function that restores the previous builder. The equivalence test runs the
// same fixtures through both and requires identical answers.
func SetPivotSQLForTest(legacy bool) func() {
	old := pivotSQL
	if legacy {
		pivotSQL = pivotSQLLegacy
	} else {
		pivotSQL = pivotSQLMerged
	}
	return func() { pivotSQL = old }
}

// SetNowForTest replaces the clock of the calendar-day statistics and of the
// error-log retention check.
func (s *Service) SetNowForTest(now func() time.Time) { s.now = now }

// WindowQueryForTest and OpsQueryForTest return the one-pass queries of the
// provider endpoints (their arguments: start, end, model, then the account id
// when accountArg > 0), for plan checks.
func WindowQueryForTest(format string, accountArg int, detail bool) string {
	return windowQuery(format, accountArg, detail)
}

func OpsQueryForTest(format string, accountArg int, withAvailability bool) string {
	return opsQuery(format, accountArg, withAvailability)
}

// GranularitiesForTest are the keys of the shared bucketFormat, sorted.
func GranularitiesForTest() []string {
	keys := make([]string, 0, len(bucketFormat))
	for k := range bucketFormat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ErrorSummaryQueryForTest is the error summary's query of a granularity, with
// its arguments, for plan checks.
func ErrorSummaryQueryForTest(granularity string, start, end time.Time, f ErrorSummaryFilter) (string, []any) {
	return errorSummaryQuery(bucketFormat[granularity], start, end, f)
}

// StreamFailedUpstreamForTest is the provider part of the summary's
// stream_failed, for the comparison with upstream's overview.
func StreamFailedUpstreamForTest(r *ErrorSummaryResult) RecoveredCounts {
	return r.streamFailedUpstream
}

// SetLateralMaxForTest changes the id count up to which the per-id query form is
// used and returns a function that restores it.
func SetLateralMaxForTest(n int) func() {
	old := lateralMaxIDs
	lateralMaxIDs = n
	return func() { lateralMaxIDs = old }
}
