-- GateX: the keys read from a Higress AI gateway, waiting to be carried over
-- (Higress 迁移, platform administrator only).
--
-- One row per distinct key value. An extraction fills it from the Higress
-- database, the administrator decides about the flagged rows, a sync creates
-- the members, keys and model grants through GateX's own services and writes
-- the outcome back. The key values are kept as they are (api_keys keeps them
-- the same way); the page never shows a whole value.
-- Immutable once released. Creates only a table of our own.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_higress_import_keys (
  id            BIGSERIAL   PRIMARY KEY,
  api_key       TEXT        NOT NULL UNIQUE,
  status        TEXT        NOT NULL CHECK (status IN ('ready','hold','skip','done','failed')),
  issues        TEXT[]      NOT NULL DEFAULT '{}',
  -- what the sync uses; prefilled by the extraction, corrected by the administrator
  key_name      TEXT        NOT NULL DEFAULT '',
  email         TEXT        NOT NULL DEFAULT '',
  display_name  TEXT        NOT NULL DEFAULT '',
  models        TEXT[]      NOT NULL DEFAULT '{}',
  decision      TEXT        NOT NULL DEFAULT '',
  edited        BOOLEAN     NOT NULL DEFAULT FALSE,
  -- as read from Higress
  user_name     TEXT        NOT NULL DEFAULT '',
  phone_number  TEXT        NOT NULL DEFAULT '',
  consumer_name TEXT        NOT NULL DEFAULT '',
  app_name      TEXT        NOT NULL DEFAULT '',
  creator       TEXT        NOT NULL DEFAULT '',
  -- outcome of the last sync
  member_id     BIGINT,
  key_id        BIGINT,
  error         TEXT        NOT NULL DEFAULT '',
  warning       TEXT        NOT NULL DEFAULT '',
  extracted_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  synced_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS gatex_higress_import_keys_status_idx ON gatex_higress_import_keys (status, email, id);
