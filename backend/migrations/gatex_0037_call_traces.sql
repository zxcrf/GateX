-- GateX: sidecar call trace snapshots for per-request O&M troubleshooting.
-- Decoupled from Elasticsearch; bounded async batch writer with 7-day default retention.
-- Immutable once released. Touches only GateX tables (gatex_call_traces).

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_call_traces (
  request_id      TEXT        PRIMARY KEY,
  native_user_id  BIGINT      NOT NULL DEFAULT 0,
  api_key_id      BIGINT      NOT NULL DEFAULT 0,
  group_id        BIGINT,
  requested_model TEXT        NOT NULL DEFAULT '',
  routing_mode    TEXT        NOT NULL DEFAULT '',
  status_code     INT         NOT NULL DEFAULT 0,
  total_ms        BIGINT      NOT NULL DEFAULT 0,
  trace_json      JSONB       NOT NULL,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_gatex_call_traces_created_at
  ON gatex_call_traces (created_at);

CREATE INDEX IF NOT EXISTS idx_gatex_call_traces_user_created
  ON gatex_call_traces (native_user_id, created_at DESC);
