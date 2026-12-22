-- GateX: Phase 2 QoS v2 schema consolidation.
--
-- Includes:
--   1. Configurable wait depth (pct 0..500 default 50, or fixed >= 0) on
--      gatex_qos_queues and gatex_qos_templates, plus nullable per-model
--      inheritance override columns on gatex_qos_model_overrides.
--   2. Optional queue-level per_user_max (0 = unlimited) on queues & templates.
--   3. Lightweight group_tag label on gatex_qos_queues (Extension B short-term).
--   4. Safe upper bound on max_wait_seconds (1..300) after pre-truncating any
--      rows > 300 in dev/test databases so adding the CHECK constraint cannot fail.
--   5. Align built-in 'batch' preset template from 'fail_fast' to 'retry_pool'.
--   6. Sidecar table gatex_qos_usage_meta (never ALTERs upstream usage_logs).
--
-- Idempotent. Immutable once released. Touches only GateX tables.

SET LOCAL lock_timeout = '5s';

-- 1. gatex_qos_queues
ALTER TABLE gatex_qos_queues
  ADD COLUMN IF NOT EXISTS wait_depth_mode VARCHAR(16) NOT NULL DEFAULT 'pct',
  ADD COLUMN IF NOT EXISTS wait_depth_value INT NOT NULL DEFAULT 50,
  ADD COLUMN IF NOT EXISTS per_user_max INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS group_tag VARCHAR(64) NOT NULL DEFAULT '';

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_wait_depth_mode_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_wait_depth_mode_check
  CHECK (wait_depth_mode IN ('pct', 'fixed'));

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_wait_depth_value_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_wait_depth_value_check
  CHECK (
    (wait_depth_mode = 'pct' AND wait_depth_value BETWEEN 0 AND 500)
    OR (wait_depth_mode = 'fixed' AND wait_depth_value >= 0)
  );

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_per_user_max_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_per_user_max_check
  CHECK (per_user_max >= 0);

UPDATE gatex_qos_queues
SET max_wait_seconds = 300, updated_at = NOW()
WHERE max_wait_seconds > 300;

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_max_wait_seconds_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_max_wait_seconds_check
  CHECK (max_wait_seconds BETWEEN 1 AND 300);

-- 2. gatex_qos_templates
ALTER TABLE gatex_qos_templates
  ADD COLUMN IF NOT EXISTS default_wait_depth_mode VARCHAR(16) NOT NULL DEFAULT 'pct',
  ADD COLUMN IF NOT EXISTS default_wait_depth_value INT NOT NULL DEFAULT 50,
  ADD COLUMN IF NOT EXISTS default_per_user_max INT NOT NULL DEFAULT 0;

ALTER TABLE gatex_qos_templates
  DROP CONSTRAINT IF EXISTS gatex_qos_templates_default_wait_depth_mode_check;
ALTER TABLE gatex_qos_templates
  ADD CONSTRAINT gatex_qos_templates_default_wait_depth_mode_check
  CHECK (default_wait_depth_mode IN ('pct', 'fixed'));

ALTER TABLE gatex_qos_templates
  DROP CONSTRAINT IF EXISTS gatex_qos_templates_default_wait_depth_value_check;
ALTER TABLE gatex_qos_templates
  ADD CONSTRAINT gatex_qos_templates_default_wait_depth_value_check
  CHECK (
    (default_wait_depth_mode = 'pct' AND default_wait_depth_value BETWEEN 0 AND 500)
    OR (default_wait_depth_mode = 'fixed' AND default_wait_depth_value >= 0)
  );

ALTER TABLE gatex_qos_templates
  DROP CONSTRAINT IF EXISTS gatex_qos_templates_default_per_user_max_check;
ALTER TABLE gatex_qos_templates
  ADD CONSTRAINT gatex_qos_templates_default_per_user_max_check
  CHECK (default_per_user_max >= 0);

UPDATE gatex_qos_templates
SET default_max_wait_seconds = 300, updated_at = NOW()
WHERE default_max_wait_seconds > 300;

ALTER TABLE gatex_qos_templates
  DROP CONSTRAINT IF EXISTS gatex_qos_templates_default_max_wait_seconds_check;
ALTER TABLE gatex_qos_templates
  ADD CONSTRAINT gatex_qos_templates_default_max_wait_seconds_check
  CHECK (default_max_wait_seconds BETWEEN 1 AND 300);

UPDATE gatex_qos_templates
SET default_overflow_mode = 'retry_pool', updated_at = NOW()
WHERE code = 'batch' AND is_builtin = TRUE AND default_overflow_mode = 'fail_fast';

-- 3. gatex_qos_model_overrides (nullable pair = inherit global queue setting)
ALTER TABLE gatex_qos_model_overrides
  ADD COLUMN IF NOT EXISTS wait_depth_mode VARCHAR(16),
  ADD COLUMN IF NOT EXISTS wait_depth_value INT;

ALTER TABLE gatex_qos_model_overrides
  DROP CONSTRAINT IF EXISTS gatex_qos_model_overrides_wait_depth_check;
ALTER TABLE gatex_qos_model_overrides
  ADD CONSTRAINT gatex_qos_model_overrides_wait_depth_check
  CHECK (
    (wait_depth_mode IS NULL AND wait_depth_value IS NULL)
    OR (
      wait_depth_mode IS NOT NULL
      AND wait_depth_value IS NOT NULL
      AND (
        (wait_depth_mode = 'pct' AND wait_depth_value BETWEEN 0 AND 500)
        OR (wait_depth_mode = 'fixed' AND wait_depth_value >= 0)
      )
    )
  );

-- 4. gatex_qos_usage_meta (sidecar table joined by request_id; never alters usage_logs)
CREATE TABLE IF NOT EXISTS gatex_qos_usage_meta (
  request_id TEXT PRIMARY KEY,
  qos_queue_id BIGINT NOT NULL,
  qos_queue_code VARCHAR(64) NOT NULL DEFAULT '',
  qos_billing_multiplier NUMERIC(4,2) NOT NULL DEFAULT 1.00
    CHECK (qos_billing_multiplier IN (0.50, 1.00, 1.50)),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_gatex_qos_usage_meta_queue_created
  ON gatex_qos_usage_meta (qos_queue_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_gatex_qos_usage_meta_created_at
  ON gatex_qos_usage_meta (created_at);
