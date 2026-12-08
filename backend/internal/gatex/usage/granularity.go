package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The bucket sizes of the dashboard trends, and their limits, in one place.
//
// A bucket key is the TO_CHAR of created_at in the database session time zone
// (bucketFormat), the zone of upstream's own trend keys: "YYYY-MM-DD",
// "YYYY-MM-DD HH:00" or "YYYY-MM-DD HH:mm". The grid of a window (bucketKeys)
// is built in Go in the same zone, so a key the database groups by is always on
// it. Hourly buckets serve at most MaxHourlyRange, minute buckets at most
// MaxMinuteRange; a day has no limit of its own (MaxRange, checkRange).

// CheckGranularity says whether [start, end) may be read in buckets of
// granularity: ErrInvalidGranularity for anything but day, hour or minute,
// ErrHourlyRangeTooLarge or ErrMinuteRangeTooLarge for a range longer than its
// buckets serve. The range itself is checkRange's.
func CheckGranularity(granularity string, start, end time.Time) error {
	switch granularity {
	case GranularityDay:
		return nil
	case GranularityHour:
		if end.Sub(start) > MaxHourlyRange {
			return ErrHourlyRangeTooLarge
		}
		return nil
	case GranularityMinute:
		if end.Sub(start) > MaxMinuteRange {
			return ErrMinuteRangeTooLarge
		}
		return nil
	}
	return fmt.Errorf("%w: %q", ErrInvalidGranularity, granularity)
}

// granularityFormat checks granularity for [start, end) (CheckGranularity) and
// returns the TO_CHAR format of its bucket key.
func granularityFormat(granularity string, start, end time.Time) (string, error) {
	if err := CheckGranularity(granularity, start, end); err != nil {
		return "", err
	}
	return bucketFormat[granularity], nil
}

// sessionLocation is the time zone of the database session: the zone TO_CHAR
// keys the buckets in.
func sessionLocation(ctx context.Context, tx *sql.Tx) (*time.Location, error) {
	var zone string
	if err := tx.QueryRowContext(ctx, `SHOW TimeZone`).Scan(&zone); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("gatex usage: database time zone %q: %w", zone, err)
	}
	return loc, nil
}

// BucketKeysIn lists the bucket keys of [start, end) in loc, in order, each
// once: the days, hours or minutes the wall clock of loc shows over the range,
// as TO_CHAR writes them (bucketFormat). The first bucket is the one start falls
// in. Across a clock change a key is what the clock shows: an hour or minutes
// that do not happen (clocks set forward) have no key, those that happen twice
// (clocks set back) one key, at their first place. An unknown granularity has
// no keys.
func BucketKeysIn(loc *time.Location, start, end time.Time, granularity string) []string {
	var layout string
	var cur time.Time
	var step func(time.Time) time.Time
	s := start.In(loc)
	switch granularity {
	case GranularityDay:
		layout, cur = "2006-01-02", time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
		step = func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	case GranularityHour:
		layout, cur = "2006-01-02 15:00", time.Date(s.Year(), s.Month(), s.Day(), s.Hour(), 0, 0, 0, loc)
		step = func(t time.Time) time.Time { return t.Add(time.Hour) }
	case GranularityMinute:
		// Zone offsets are whole minutes, so the wall-clock minute begins on a
		// whole minute of absolute time (and an ambiguous wall time is not rebuilt).
		layout, cur = "2006-01-02 15:04", s.Truncate(time.Minute)
		step = func(t time.Time) time.Time { return t.Add(time.Minute) }
	default:
		return []string{}
	}
	keys := []string{}
	seen := map[string]bool{}
	for ; cur.Before(end); cur = step(cur) {
		if k := cur.In(loc).Format(layout); !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}
