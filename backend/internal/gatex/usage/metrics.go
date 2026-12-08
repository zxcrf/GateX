package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// Metrics are request and token counts over a set of usage_logs rows.
// TotalTokens is input + output + cache creation + cache read, as upstream's
// own user stats define it.
type Metrics struct {
	Requests            int64 `json:"requests"`
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
}

func (m *Metrics) add(o Metrics) {
	m.Requests += o.Requests
	m.InputTokens += o.InputTokens
	m.OutputTokens += o.OutputTokens
	m.CacheCreationTokens += o.CacheCreationTokens
	m.CacheReadTokens += o.CacheReadTokens
	m.TotalTokens += o.TotalTokens
}

// MetricsSource aggregates request and token counts per upstream user id for
// logs in [start, end).
type MetricsSource interface {
	UserMetrics(ctx context.Context, userIDs []int64, start, end time.Time) (map[int64]Metrics, error)
	// UserLatency is each user's TTFT and TPOT (UserLatency) over the same
	// rows; a user without rows is absent.
	UserLatency(ctx context.Context, userIDs []int64, start, end time.Time) (map[int64]UserLatency, error)
}

// sqlMetrics reads usage_logs directly (read only, parameterised). The query
// is served by idx_usage_logs_user_created (user_id, created_at).
type sqlMetrics struct{ db *sql.DB }

// metricsQuery is a constant: ids and range are parameters, nothing is spliced.
const metricsQuery = `
SELECT user_id,
       COUNT(*),
       COALESCE(SUM(input_tokens), 0),
       COALESCE(SUM(output_tokens), 0),
       COALESCE(SUM(cache_creation_tokens), 0),
       COALESCE(SUM(cache_read_tokens), 0)
FROM usage_logs
WHERE user_id = ANY($1) AND created_at >= $2 AND created_at < $3
GROUP BY user_id`

func (s sqlMetrics) UserMetrics(ctx context.Context, ids []int64, start, end time.Time) (map[int64]Metrics, error) {
	rows, err := s.db.QueryContext(ctx, metricsQuery, pq.Array(ids), start, end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]Metrics, len(ids))
	for rows.Next() {
		var id int64
		var m Metrics
		if err := rows.Scan(&id, &m.Requests, &m.InputTokens, &m.OutputTokens, &m.CacheCreationTokens, &m.CacheReadTokens); err != nil {
			return nil, err
		}
		m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
		out[id] = m
	}
	return out, rows.Err()
}

// userLatencyQuery is a constant like metricsQuery (the same index).
var userLatencyQuery = `
SELECT ul.user_id, ` + userLatencyCols + `
FROM usage_logs ul
WHERE ul.user_id = ANY($1) AND ul.created_at >= $2 AND ul.created_at < $3
GROUP BY ul.user_id`

func (s sqlMetrics) UserLatency(ctx context.Context, ids []int64, start, end time.Time) (map[int64]UserLatency, error) {
	rows, err := s.db.QueryContext(ctx, userLatencyQuery, pq.Array(ids), start, end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]UserLatency, len(ids))
	for rows.Next() {
		var id int64
		var l UserLatency
		if err := rows.Scan(append([]any{&id}, l.dest()...)...); err != nil {
			return nil, err
		}
		out[id] = l
	}
	return out, rows.Err()
}

// fetchLatency queries in chunks of ChunkSize and merges.
func (s *Service) fetchLatency(ctx context.Context, ids []int64, start, end time.Time) (map[int64]UserLatency, error) {
	merged := make(map[int64]UserLatency, len(ids))
	for i := 0; i < len(ids); i += ChunkSize {
		got, err := s.metrics.UserLatency(ctx, ids[i:min(i+ChunkSize, len(ids))], start, end)
		if err != nil {
			return nil, fmt.Errorf("gatex usage: latency: %w", err)
		}
		for id, l := range got {
			merged[id] = l
		}
	}
	return merged, nil
}

// fetchMetrics queries in chunks of ChunkSize and merges.
func (s *Service) fetchMetrics(ctx context.Context, ids []int64, start, end time.Time) (map[int64]Metrics, error) {
	merged := make(map[int64]Metrics, len(ids))
	for i := 0; i < len(ids); i += ChunkSize {
		got, err := s.metrics.UserMetrics(ctx, ids[i:min(i+ChunkSize, len(ids))], start, end)
		if err != nil {
			return nil, fmt.Errorf("gatex usage: metrics: %w", err)
		}
		for id, m := range got {
			merged[id] = m
		}
	}
	return merged, nil
}
