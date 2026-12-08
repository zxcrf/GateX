-- GateX: the requests of the reviewed sources of a usage audit
-- (docs/gatex/audit-tokenmaxxing.md), what the platform call list's audit
-- verdict filter reads.
--
-- Only candidate sources (the ones the model is asked about) keep their
-- requests, at most a run's max_docs of them. request_id is in the form of
-- usage_logs.request_id: "client:" + the request log's client_request_id (see
-- reqlog.DocumentID), so the filter joins usage_logs on it as it is. Ids
-- only, never a body. Immutable once released. Creates only tables of our own.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_audit_requests (
  request_id TEXT   NOT NULL,
  source_id  BIGINT NOT NULL REFERENCES gatex_audit_sources (id) ON DELETE CASCADE,
  PRIMARY KEY (request_id, source_id)
);

-- The requests of one source (and the cascade from it).
CREATE INDEX IF NOT EXISTS idx_gatex_audit_requests_source ON gatex_audit_requests (source_id);
