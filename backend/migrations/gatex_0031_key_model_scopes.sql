-- GateX: per-key model scope (Key 级模型限定, #58).
--
-- A row narrows what one API key may call through the public groups: the
-- models its member may call, intersected with these catalog codes and their
-- aliases (映射). No row: the key may call everything its member may. The
-- codes are gatex_models.code, never aliases: an alias follows the code it
-- points at. A later revoke of the member's grant takes the model from the key
-- too (the intersection); the row itself is left as it is.
--
-- The scope applies to keys on the public groups only: keys on any other group
-- are never projected (server/middleware/gatex_model_grants.go).
--
-- No foreign key into api_keys, as gatex_key_locks (gatex_0004): GateX must
-- never block an upstream delete. The row of a deleted key is inert (the
-- grants snapshot reads live keys only); the platform administrator's delete
-- removes it.
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_key_model_scopes (
  key_id BIGINT PRIMARY KEY,
  models TEXT[] NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  -- the upstream user row of the administrator who set it (NULL: not known,
  -- e.g. written by the Higress import)
  updated_by BIGINT
);

-- The grants snapshot reloads when a scope changes (the change log of
-- gatex_0013, which every instance polls).
DROP TRIGGER IF EXISTS gatex_key_model_scopes_log ON gatex_key_model_scopes;
CREATE TRIGGER gatex_key_model_scopes_log AFTER INSERT OR UPDATE OR DELETE ON gatex_key_model_scopes
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_grant_changed();
