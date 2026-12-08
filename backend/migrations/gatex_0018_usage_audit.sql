-- GateX: the token-farming audit (用量审计, docs/gatex/audit-tokenmaxxing.md).
--
-- A run reads the request log (Elasticsearch) of a window, groups its requests
-- into traffic sources by a content fingerprint, scores them, and has a
-- private model judge sampled requests of the top ones. Runs are queued by the
-- platform administrator (or by the daily schedule) and claimed by one GateX
-- instance at a time (FOR UPDATE SKIP LOCKED); the claiming instance keeps
-- heartbeat fresh while it works. Sources keep figures and verdicts only,
-- never a request or answer body. The allowlist holds fingerprints the
-- administrator marked as known business (never sent for review again).
-- Immutable once released. Creates only tables of our own.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_audit_runs (
  id            BIGSERIAL   PRIMARY KEY,
  -- queued | running | done | failed | cancelled
  status        TEXT        NOT NULL DEFAULT 'queued',
  -- manual | schedule
  trigger       TEXT        NOT NULL DEFAULT 'manual',
  window_start  TIMESTAMPTZ NOT NULL,
  window_end    TIMESTAMPTZ NOT NULL CHECK (window_end > window_start),
  created_by    BIGINT,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  started_at    TIMESTAMPTZ,
  finished_at   TIMESTAMPTZ,
  heartbeat_at  TIMESTAMPTZ,
  cancel_requested BOOLEAN  NOT NULL DEFAULT FALSE,
  -- what the run was made with (model, sample size, thresholds; never the key)
  settings      JSONB       NOT NULL DEFAULT '{}'::jsonb,
  -- progress and outcome
  docs_read     BIGINT      NOT NULL DEFAULT 0,
  docs_parsed   BIGINT      NOT NULL DEFAULT 0,
  sources       INTEGER     NOT NULL DEFAULT 0,
  candidates    INTEGER     NOT NULL DEFAULT 0,
  -- reviewed: sources the model judged; review_errors: sources whose review failed
  reviewed      INTEGER     NOT NULL DEFAULT 0,
  review_errors INTEGER     NOT NULL DEFAULT 0,
  farming       INTEGER     NOT NULL DEFAULT 0,
  suspicious    INTEGER     NOT NULL DEFAULT 0,
  truncated     BOOLEAN     NOT NULL DEFAULT FALSE,
  error         TEXT        NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_gatex_audit_runs_status ON gatex_audit_runs (status, id);
-- One scheduled run per window.
CREATE UNIQUE INDEX IF NOT EXISTS uq_gatex_audit_runs_schedule ON gatex_audit_runs (window_start) WHERE trigger = 'schedule';

CREATE TABLE IF NOT EXISTS gatex_audit_sources (
  id           BIGSERIAL   PRIMARY KEY,
  run_id       BIGINT      NOT NULL REFERENCES gatex_audit_runs (id) ON DELETE CASCADE,
  fingerprint  TEXT        NOT NULL,
  requests     BIGINT      NOT NULL,
  out_share    DOUBLE PRECISION NOT NULL DEFAULT 0,
  avg_out      BIGINT      NOT NULL DEFAULT 0,
  score        INTEGER     NOT NULL DEFAULT 0,
  flags        TEXT[]      NOT NULL DEFAULT '{}',
  -- the figures behind the score (gap CV, hours, shares)
  stats        JSONB       NOT NULL DEFAULT '{}'::jsonb,
  model        TEXT        NOT NULL DEFAULT '',
  client       TEXT        NOT NULL DEFAULT '',
  first_at     TIMESTAMPTZ NOT NULL,
  last_at      TIMESTAMPTZ NOT NULL,
  -- the sampled requests: [{"id": client request id, "at": completion time}]
  samples      JSONB       NOT NULL DEFAULT '[]'::jsonb,
  candidate    BOOLEAN     NOT NULL DEFAULT FALSE,
  allowlisted  BOOLEAN     NOT NULL DEFAULT FALSE,
  -- farming | suspicious | legit | error, or NULL (not reviewed)
  verdict      TEXT,
  confidence   DOUBLE PRECISION,
  reasons      TEXT[]      NOT NULL DEFAULT '{}',
  review_model TEXT        NOT NULL DEFAULT '',
  reviewed_at  TIMESTAMPTZ,
  UNIQUE (run_id, fingerprint)
);

CREATE INDEX IF NOT EXISTS idx_gatex_audit_sources_run ON gatex_audit_sources (run_id, score DESC, id);

CREATE TABLE IF NOT EXISTS gatex_audit_allowlist (
  fingerprint TEXT        PRIMARY KEY,
  note        TEXT        NOT NULL DEFAULT '',
  created_by  BIGINT,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
