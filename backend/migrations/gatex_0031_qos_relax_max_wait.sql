-- GateX: relax QoS queue / template max_wait_seconds upper bound from 45s to any positive integer (>= 1).
--
-- Slow upstream models and batch workloads may reasonably wait longer than 45s
-- in a concurrency queue (streaming requests emit SSE heartbeats every 12s).
-- Immutable once released. Touches only GateX tables (gatex_qos_templates, gatex_qos_queues).

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_qos_templates
  DROP CONSTRAINT IF EXISTS gatex_qos_templates_default_max_wait_seconds_check;
ALTER TABLE gatex_qos_templates
  ADD CONSTRAINT gatex_qos_templates_default_max_wait_seconds_check
  CHECK (default_max_wait_seconds >= 1);

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_max_wait_seconds_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_max_wait_seconds_check
  CHECK (max_wait_seconds >= 1);
