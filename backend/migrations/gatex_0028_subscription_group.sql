-- GateX 订阅 (subscription billing): a second public group, of upstream's
-- subscription type, serving the same catalog as gatex_public_gateway.group_id.
-- A key bound to the public group is billed against the member's balance; a
-- key bound to this one against the member's subscription (the group's daily /
-- weekly / monthly quota, assigned per member under 计费 → 订阅). The catalog
-- reconciliation creates it through upstream's services (never by SQL) and
-- keeps it equal to the public group: allowlist, routes, the public channel's
-- group binding and the source accounts. NULL until the first reconciliation
-- after this migration.
--
-- The grants snapshot reads the public group ids, so a change of either one
-- is logged for it (gatex_0013).
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_public_gateway ADD COLUMN IF NOT EXISTS sub_group_id BIGINT;

DROP TRIGGER IF EXISTS gatex_public_gateway_log_upd ON gatex_public_gateway;
CREATE TRIGGER gatex_public_gateway_log_upd AFTER UPDATE OF group_id, sub_group_id ON gatex_public_gateway
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_grant_changed();
