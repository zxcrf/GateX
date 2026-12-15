-- GateX: the application an API key belongs to (Key 应用名,
-- docs/gatex/design/task-sampling-attribution.md 6.2).
--
-- One row per key that has a name; no row means no name. The name is the first
-- source of the application of a call (usage queries join it on
-- usage_logs.api_key_id), before what the caller declares in its headers.
-- A GateX table beside upstream's api_keys (like gatex_api_key_qos_bindings):
-- upstream's table is not altered. No foreign key to api_keys, as the QoS
-- bindings: a key deleted upstream leaves an inert row.
--
-- updated_by_member_id is the GateX member who wrote it (NULL for the platform
-- administrator, who has no member row).
--
-- Immutable once released. Touches only a table of our own; repeatable.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_api_key_apps (
  api_key_id BIGINT PRIMARY KEY,
  app_name VARCHAR(64) NOT NULL CHECK (app_name <> '' AND app_name = btrim(app_name)),
  updated_by_member_id BIGINT,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
