-- GateX: per-queue QoS billing multiplier (demo).
--
-- Each scenario queue carries a billing multiplier tier: 0.5x (economy),
-- 1.0x (standard, the default for existing queues) or 1.5x (premium).
-- Stored and shown in the admin console only; the gateway's charging path does
-- not read it yet.
-- Immutable once released. Touches only GateX tables (gatex_qos_queues).

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_qos_queues
  ADD COLUMN IF NOT EXISTS billing_multiplier NUMERIC(4,2) NOT NULL DEFAULT 1.00;

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_billing_multiplier_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_billing_multiplier_check
  CHECK (billing_multiplier IN (0.50, 1.00, 1.50));
