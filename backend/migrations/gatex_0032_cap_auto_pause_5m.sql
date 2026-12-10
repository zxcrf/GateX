-- GateX: cap the automatic scheduling pauses left by older versions at 5 minutes.
--
-- From this version on, every pause the system sets by itself and lifts at its
-- deadline lasts at most 5 minutes (backend/internal/service/gatex_auto_pause.go).
-- Older versions wrote 10-minute, 30-minute and hours-long pauses; this caps the
-- ones still running so they also end within 5 minutes of the upgrade:
--   accounts.overload_until, accounts.rate_limit_reset_at,
--   accounts.temp_unschedulable_until (and the "until_unix" its rule reason carries),
--   accounts.extra->'model_rate_limits'->*->'rate_limit_reset_at'.
--
-- Left as they are (not automatic pauses, or left open for a decision):
--   * administrator scheduling thresholds: reason carries "source":"account_scheduling_threshold";
--   * the CN provider balance-check pause: reason 'cn_balance_low: 余额 … 低于阈值 …';
--   * the Cline credits-below-threshold wallet pause: model entry reason 'cline_credits_low: …';
--   * the Antigravity "AICredits" marker in model_rate_limits;
--   * status / schedulable / error state and quota fields are never touched.
--
-- Idempotent: a second run finds nothing beyond NOW() + 5 minutes.
-- Immutable once released.

SET LOCAL lock_timeout = '5s';

WITH bound AS (
  SELECT NOW() + INTERVAL '5 minutes' AS cap
),
target AS (
  SELECT
    a.id,
    (a.overload_until IS NOT NULL AND a.overload_until > b.cap) AS cap_overload,
    (a.rate_limit_reset_at IS NOT NULL AND a.rate_limit_reset_at > b.cap) AS cap_rate_limit,
    (a.temp_unschedulable_until IS NOT NULL AND a.temp_unschedulable_until > b.cap
      AND COALESCE(a.temp_unschedulable_reason, '') NOT LIKE '%"source":"account_scheduling_threshold"%'
      AND COALESCE(a.temp_unschedulable_reason, '') NOT LIKE 'cn_balance_low: 余额 % 低于阈值 %') AS cap_temp,
    EXISTS (
      SELECT 1
      FROM jsonb_each(CASE WHEN jsonb_typeof(a.extra->'model_rate_limits') = 'object'
                           THEN a.extra->'model_rate_limits' ELSE '{}'::jsonb END) AS m(k, v)
      WHERE m.k <> 'AICredits'
        AND CASE WHEN jsonb_typeof(m.v) = 'object'
                       AND (m.v->>'rate_limit_reset_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}'
                 THEN (m.v->>'rate_limit_reset_at')::timestamptz > b.cap
                 ELSE false END
        AND COALESCE(m.v->>'reason', '') NOT LIKE '%"source":"account_scheduling_threshold"%'
        AND COALESCE(m.v->>'reason', '') NOT LIKE 'cline_credits_low:%'
    ) AS cap_models
  FROM accounts AS a
  CROSS JOIN bound AS b
  WHERE a.deleted_at IS NULL
),
capped AS (
  UPDATE accounts AS a
  SET
    overload_until = CASE WHEN t.cap_overload THEN b.cap ELSE a.overload_until END,
    rate_limit_reset_at = CASE WHEN t.cap_rate_limit THEN b.cap ELSE a.rate_limit_reset_at END,
    temp_unschedulable_until = CASE WHEN t.cap_temp THEN b.cap ELSE a.temp_unschedulable_until END,
    temp_unschedulable_reason = CASE
      WHEN t.cap_temp THEN regexp_replace(
        a.temp_unschedulable_reason,
        '"until_unix":\s*[0-9]+',
        '"until_unix":' || FLOOR(EXTRACT(EPOCH FROM b.cap))::bigint::text,
        'g')
      ELSE a.temp_unschedulable_reason
    END,
    extra = CASE
      WHEN t.cap_models THEN jsonb_set(
        a.extra,
        '{model_rate_limits}'::text[],
        (
          SELECT jsonb_object_agg(
            m.k,
            CASE
              WHEN m.k <> 'AICredits'
                AND CASE WHEN jsonb_typeof(m.v) = 'object'
                               AND (m.v->>'rate_limit_reset_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}'
                         THEN (m.v->>'rate_limit_reset_at')::timestamptz > b.cap
                         ELSE false END
                AND COALESCE(m.v->>'reason', '') NOT LIKE '%"source":"account_scheduling_threshold"%'
                AND COALESCE(m.v->>'reason', '') NOT LIKE 'cline_credits_low:%'
              THEN m.v
                || jsonb_build_object('rate_limit_reset_at', to_char(b.cap AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))
                || CASE
                     WHEN jsonb_typeof(m.v->'reason') = 'string' AND (m.v->>'reason') ~ '"until_unix":\s*[0-9]+'
                     THEN jsonb_build_object('reason', regexp_replace(
                       m.v->>'reason',
                       '"until_unix":\s*[0-9]+',
                       '"until_unix":' || FLOOR(EXTRACT(EPOCH FROM b.cap))::bigint::text,
                       'g'))
                     ELSE '{}'::jsonb
                   END
              ELSE m.v
            END
          )
          FROM jsonb_each(a.extra->'model_rate_limits') AS m(k, v)
        ),
        true)
      ELSE a.extra
    END,
    updated_at = NOW()
  FROM target AS t
  CROSS JOIN bound AS b
  WHERE a.id = t.id
    AND (t.cap_overload OR t.cap_rate_limit OR t.cap_temp OR t.cap_models)
  RETURNING a.id
)
INSERT INTO scheduler_outbox (event_type, account_id)
SELECT 'account_changed', id FROM capped;
