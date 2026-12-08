-- GateX model catalog aliases (映射): the names an older gateway gave a model.
--
-- An alias is another public name of one standard catalog model (a
-- gatex_models row). Calling the alias is calling the model: the publication
-- reconciler gives it an exact composite route that rewrites the request to the
-- model's code (so routing, account choice, usage_logs.model and the live
-- in-flight view all see the code), a channel price equal to the model's, and
-- the model's access (the group allowlist when the model is open to everybody,
-- the member grants snapshot otherwise). An alias has no sources, prices or
-- versions of its own, and is served only while its model is.
--
-- Aliases keep their case (old gateways exposed GLM-5.3 as well as glm-5.3);
-- codes are lower case only and stay in gatex_models. Names are compared by
-- their pricing key, gatex_name_key() below: upstream's channel pricing key
-- (trimmed, lower case, and for claude-* names '.' read as '-';
-- service.GatexPricingNameKey), under which two names are one price entry and
-- a channel listing both is refused. Two aliases may not share a key (the
-- unique index below). An alias may not share a key with another model's
-- code, nor equal its own model's code exactly (another spelling of its own
-- code is allowed and priced by the code: the allowlist compares without case,
-- the composite route exactly). That cross-table rule is the service's
-- (catalog.Service), checked under the public gateway row lock that publication
-- takes too; aliases point only at gatex_models, so an alias of an alias cannot
-- exist.
--
-- Deleting a never-published model deletes its aliases (ON DELETE CASCADE).
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

-- The body names pg_catalog's functions outright: an index expression must
-- not depend on the caller's search_path, where a schema earlier in the path
-- could shadow lower() or replace(). Qualified names keep the function
-- inlinable, which a SET search_path clause would not.
CREATE OR REPLACE FUNCTION gatex_name_key(name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT CASE WHEN pg_catalog.starts_with(k, 'claude-') THEN pg_catalog.replace(k, '.', '-') ELSE k END
  FROM (SELECT pg_catalog.lower(pg_catalog.btrim(name)) AS k) s
$$;

CREATE TABLE IF NOT EXISTS gatex_model_aliases (
  id BIGSERIAL PRIMARY KEY,
  -- The model codes' characters plus upper case: no ':' (Gemini paths and the
  -- empty-allowlist sentinel), no '*' (an allowlist wildcard), no spaces.
  alias VARCHAR(128) NOT NULL CHECK (alias ~ '^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$'),
  model_id BIGINT NOT NULL REFERENCES gatex_models(id) ON DELETE CASCADE,
  row_version BIGINT NOT NULL DEFAULT 1 CHECK (row_version > 0),
  created_by_member_id BIGINT,
  updated_by_member_id BIGINT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_model_aliases_name_key ON gatex_model_aliases (gatex_name_key(alias));
CREATE INDEX IF NOT EXISTS gatex_model_aliases_model_idx ON gatex_model_aliases(model_id);

DROP TRIGGER IF EXISTS gatex_model_aliases_no_truncate ON gatex_model_aliases;
CREATE TRIGGER gatex_model_aliases_no_truncate BEFORE TRUNCATE ON gatex_model_aliases
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_forbid_truncate();

-- The member grants snapshot serves aliases next to codes: a change moves its
-- fingerprint (gatex_0013).
DROP TRIGGER IF EXISTS gatex_model_aliases_log_row ON gatex_model_aliases;
CREATE TRIGGER gatex_model_aliases_log_row AFTER INSERT OR DELETE ON gatex_model_aliases
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_grant_changed();
DROP TRIGGER IF EXISTS gatex_model_aliases_log_upd ON gatex_model_aliases;
CREATE TRIGGER gatex_model_aliases_log_upd AFTER UPDATE OF alias, model_id ON gatex_model_aliases
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_grant_changed();

-- The snapshot hands an alias out only while the route the last
-- reconciliation applied (applied_summary.aliases) names the model it points
-- at now: an applied change of the aliases is a change of the snapshot too.
-- Row level, so the reconciliation's other writes of the summary (accounts)
-- do not move the fingerprint.
DROP TRIGGER IF EXISTS gatex_public_gateway_aliases_log ON gatex_public_gateway;
CREATE TRIGGER gatex_public_gateway_aliases_log AFTER UPDATE OF applied_summary ON gatex_public_gateway
  FOR EACH ROW WHEN (OLD.applied_summary->'aliases' IS DISTINCT FROM NEW.applied_summary->'aliases')
  EXECUTE FUNCTION gatex_grant_changed();
