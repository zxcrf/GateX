-- GateX durable periodic job schedule metadata (complements River OSS in-memory periodic jobs).
-- One row per registered schedule: cadence, queue, catch-up policy, runtime overrides and the
-- watermark/lag columns the ScheduleDispatcher reads and advances. Kept in its own thin table so
-- River's own five tables stay unmodified (River OSS does not persist next_run_at).
CREATE TABLE IF NOT EXISTS gatex_job_schedules (
    id                      TEXT PRIMARY KEY,
    kind                    TEXT NOT NULL,
    queue                   TEXT NOT NULL DEFAULT 'default',
    schedule_type           TEXT NOT NULL CHECK (schedule_type IN ('interval', 'cron')),
    interval_seconds        INTEGER,
    cron_expr               TEXT,
    timezone                TEXT NOT NULL DEFAULT 'Asia/Shanghai',
    catchup_policy          TEXT NOT NULL DEFAULT 'skip'
                            CHECK (catchup_policy IN ('skip', 'latest_only', 'newest_first', 'oldest_first')),
    misfire_grace_seconds   INTEGER NOT NULL DEFAULT 60 CHECK (misfire_grace_seconds >= 0),
    max_catchup_windows     INTEGER NOT NULL DEFAULT 30 CHECK (max_catchup_windows >= 1),
    max_catchup_age_seconds INTEGER NOT NULL DEFAULT 0  CHECK (max_catchup_age_seconds >= 0),
    timeout_seconds         INTEGER NOT NULL DEFAULT 300 CHECK (timeout_seconds > 0),
    enabled                 BOOLEAN NOT NULL DEFAULT TRUE,
    config_overridden       BOOLEAN NOT NULL DEFAULT FALSE,
    next_run_at             TIMESTAMPTZ NOT NULL,
    last_dispatched_window  TIMESTAMPTZ,
    last_completed_window   TIMESTAMPTZ,
    last_started_at         TIMESTAMPTZ,
    last_finished_at        TIMESTAMPTZ,
    last_status             TEXT NOT NULL DEFAULT 'idle'
                            CHECK (last_status IN ('idle', 'running', 'succeeded', 'failed', 'blocked')),
    last_error              TEXT NOT NULL DEFAULT '',
    last_warning            TEXT NOT NULL DEFAULT '',
    last_duration_ms        BIGINT NOT NULL DEFAULT 0,
    consecutive_failures    INTEGER NOT NULL DEFAULT 0,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT gatex_job_schedules_spec_chk CHECK (
        (schedule_type = 'interval' AND interval_seconds IS NOT NULL AND interval_seconds > 0 AND cron_expr IS NULL)
        OR
        (schedule_type = 'cron' AND cron_expr IS NOT NULL AND char_length(cron_expr) > 0 AND interval_seconds IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_gatex_job_schedules_due
    ON gatex_job_schedules (next_run_at)
    WHERE enabled = TRUE;
