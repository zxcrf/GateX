-- GateX: 调用明细「会话」— a conversation's turns are the usage_logs rows of one
-- session_id (the identifier the client sent, migration 187), oldest first.
-- The lists filter on it exactly and the session view reads every turn of one
-- session, so they need an index on it. Only the rows that carry one are
-- indexed. CONCURRENTLY: the usage table is hot.
--
-- The DROP first: this file is recorded only once both statements succeeded,
-- so it runs again after a build that failed half-way, and that build leaves an
-- INVALID index behind which IF NOT EXISTS would keep.
-- (The runner splits this file at every semicolon, comments included.)
DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_usage_logs_session_at;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_usage_logs_session_at
    ON usage_logs (session_id, created_at, id)
    WHERE session_id IS NOT NULL;
