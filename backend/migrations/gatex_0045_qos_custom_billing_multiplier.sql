-- GateX: allow custom QoS queue billing multipliers (0.10 ~ 10.00, up to 2 decimal places).
-- Touches only GateX tables (gatex_qos_queues, gatex_qos_usage_meta).

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_qos_queues
  DROP CONSTRAINT IF EXISTS gatex_qos_queues_billing_multiplier_check;
ALTER TABLE gatex_qos_queues
  ADD CONSTRAINT gatex_qos_queues_billing_multiplier_check
  CHECK (billing_multiplier >= 0.10 AND billing_multiplier <= 10.00);

DO $$
DECLARE
  con RECORD;
BEGIN
  FOR con IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'gatex_qos_usage_meta'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%qos_billing_multiplier%'
  LOOP
    EXECUTE format('ALTER TABLE gatex_qos_usage_meta DROP CONSTRAINT IF EXISTS %I', con.conname);
  END LOOP;
END $$;

ALTER TABLE gatex_qos_usage_meta
  ADD CONSTRAINT gatex_qos_usage_meta_qos_billing_multiplier_check
  CHECK (qos_billing_multiplier >= 0.10 AND qos_billing_multiplier <= 10.00);
