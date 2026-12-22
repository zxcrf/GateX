-- GateX: user-level default QoS queue bindings.
--
-- Precedence when resolving a request's QoS queue:
--   1. Explicit API key binding (gatex_api_key_qos_bindings.queue_id, enabled)
--   2. User default binding (gatex_user_qos_bindings.queue_id, enabled)
--   3. Built-in default queue (gatex_qos_queues.is_default = TRUE)
--
-- Note: gatex_users is a VIEW over AIStack's public.users since gatex_0033, so
-- this table stores gatex_user_id without a foreign key to users.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_user_qos_bindings (
  gatex_user_id        BIGINT      PRIMARY KEY,
  queue_id             BIGINT      REFERENCES gatex_qos_queues(id) ON DELETE SET NULL,
  updated_by_member_id BIGINT,
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS gatex_user_qos_bindings_queue_idx
  ON gatex_user_qos_bindings (queue_id)
  WHERE queue_id IS NOT NULL;
