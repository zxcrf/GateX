-- GateX: audit and troubleshooting log for upstream gateway external sync
-- (POST /api/v1/external-sync).
--
-- Records one row per sync HTTP request. Never stores plaintext or encrypted
-- API keys: errors holds masked ids only (e.g. "sk-u…ba98" or "enc:v1:****").
-- Immutable once released. Creates only a table of our own.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_external_sync_logs (
  id         BIGSERIAL   PRIMARY KEY,
  request_id TEXT        NOT NULL DEFAULT '',
  source     TEXT        NOT NULL,
  mode       TEXT        NOT NULL CHECK (mode IN ('delta', 'full')),
  total      INT         NOT NULL DEFAULT 0,
  succeeded  INT         NOT NULL DEFAULT 0,
  failed     INT         NOT NULL DEFAULT 0,
  errors     JSONB       NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(errors) = 'array'),
  elapsed_ms INT         NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS gatex_external_sync_logs_source_created_idx
  ON gatex_external_sync_logs (source, created_at DESC);
