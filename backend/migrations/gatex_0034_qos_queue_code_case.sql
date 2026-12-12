-- GateX: QoS queue codes may be written the standard way, e.g. "Tier 1".
--
-- A queue code keeps the case it was typed in and may contain single spaces:
-- it starts with a letter and has 2-64 chars of letters, digits, spaces, _ and -,
-- with no leading or trailing space. Uniqueness becomes case-insensitive
-- ("Tier 1" and "tier 1" are the same code). Existing codes are all lowercase
-- (the old rule), so none of them conflicts.
-- The queue code is a label only: Redis keys and bindings use the queue id.
-- Template codes keep their lowercase rule.
-- Immutable once released. Touches only GateX tables (gatex_qos_queues).

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_code_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_code_check
  CHECK (code ~ '^[A-Za-z][A-Za-z0-9 _-]{0,62}[A-Za-z0-9_-]$' AND position('  ' in code) = 0);

DROP INDEX IF EXISTS gatex_qos_queues_code_uidx;
CREATE UNIQUE INDEX gatex_qos_queues_code_uidx
  ON gatex_qos_queues (lower(code));
