#!/usr/bin/env bash
# Moves a GateX database into AIStack's, so both use one (docs/gatex/shared-database-plan.md).
#
#   GATEX_DB=gatex AISTACK_DB=aistack GATEX_ROLE=gatex_app GATEX_ROLE_PASSWORD=... ./merge.sh
#
# Both databases on one PostgreSQL 15+; connect as its administrator through the usual PG* variables. Before:
#   - both applications are stopped, and both databases backed up;
#   - GateX's database has run its own migrations up to gatex_0034, AIStack's the two that add GateX's fields.
# After: GateX connects to AISTACK_DB as GATEX_ROLE, which owns GateX's tables and may only read and write (not
# alter) AIStack's. GATEX_DB is left as it was: going back is pointing GateX at it again.
#
# Stops at the first error. The identity merge is one transaction; if a later step fails, restore AISTACK_DB from
# its backup before trying again.
set -euo pipefail

: "${GATEX_DB:?}" "${AISTACK_DB:?}" "${GATEX_ROLE:?}" "${GATEX_ROLE_PASSWORD:?}"
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
echo "working in $work"

g() { psql -X -q -v ON_ERROR_STOP=1 -At -d "$GATEX_DB" "$@"; }
a() { psql -X -q -v ON_ERROR_STOP=1 -At -d "$AISTACK_DB" "$@"; }

[ "$(g -c "SELECT count(*) FROM schema_migrations WHERE filename = 'gatex_0034_shared_audit.sql'")" = 1 ] ||
  { echo "$GATEX_DB has not run gatex_0034_shared_audit.sql" >&2; exit 1; }
[ "$(a -c "SELECT count(*) FROM information_schema.columns WHERE table_name IN ('team_memberships', 'audit_logs') AND column_name = 'gateway_user_id'")" = 2 ] ||
  { echo "$AISTACK_DB has not run AIStack's add_gatex_identity_fields and add_gatex_audit_fields migrations" >&2; exit 1; }
[ "$(a -c "SELECT count(*) FROM pg_class WHERE relname = 'gatex_gateway_users'")" = 0 ] ||
  { echo "$AISTACK_DB already has GateX's tables" >&2; exit 1; }
same=$( (g -c "SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r','p','v','m','S')" | sort
  a -c "SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r','p','v','m','S')" | sort) |
  sort | uniq -d | grep -vxE '(users|teams|team_memberships|audit_logs)(_gatex_id_seq)?' || true)
[ -z "$same" ] || { echo "both databases have: $same" >&2; exit 1; }

# People only AIStack has would have no GateX team, so could not use GateX. Bring them over first with
# gatex-import-aistack (docs/gatex/aistack-import.md): it gives them a temporary GateX password, so below they keep
# their AIStack one. ALLOW_AISTACK_ONLY=1 merges anyway; they then sign in to AIStack only.
only=$(comm -23 <(a -c "SELECT DISTINCT lower(email) FROM users WHERE deleted_at IS NULL AND email IS NOT NULL" | sort) \
  <(g -c "SELECT DISTINCT lower(email) FROM users WHERE deleted_at IS NULL AND email IS NOT NULL" | sort))
if [ -n "$only" ]; then
  echo "$(printf '%s\n' "$only" | wc -l | tr -d ' ') people are only in $AISTACK_DB:" >&2
  printf '  %s\n' $only >&2
  [ "${ALLOW_AISTACK_ONLY:-}" = 1 ] ||
    { echo "import them into GateX with gatex-import-aistack first, or set ALLOW_AISTACK_ONLY=1" >&2; exit 1; }
fi
noemail=$(a -c "SELECT count(*) FROM users WHERE deleted_at IS NULL AND email IS NULL")
[ "$noemail" = 0 ] || echo "note: $noemail people in $AISTACK_DB have no e-mail; they stay AIStack-only" >&2

echo "1/5 reading people, teams, memberships and the audit log"
users="gatex_id,username,email,display_name,password_hash,system_role,status,disabled_reason,must_change_password,last_login_at,is_vip,vip_granted_at,created_at,updated_at,deleted_at"
teams="gatex_id,code,name,gatex_parent_id,gatex_kind,status,path,depth,created_at,updated_at,deleted_at"
members="gatex_id,gatex_user_id,gatex_team_id,gatex_role,gatex_status,gateway_user_id,created_by_gatex_id,created_at,updated_at,deleted_at,purged_at"
# What GateX wrote; the table's trigger works out the rest again, with AIStack's people and teams.
audit="source,occurred_at,gateway_user_id,actor_email,actor_role,auth_method,credential_masked,action,method,path,request_id,client_ip,user_agent,request_body,http_status,latency_ms,metadata"
g -c "\\copy (SELECT $audit FROM audit_logs WHERE source = 'gatex' ORDER BY gatex_id) TO '$work/audit'"
g -c "\\copy (SELECT $users FROM users) TO '$work/users'"
g -c "\\copy (SELECT $teams FROM teams) TO '$work/teams'"
g -c "\\copy (SELECT $members FROM team_memberships WHERE gateway_user_id IS NOT NULL) TO '$work/members'"
next() { g -c "SELECT CASE WHEN is_called THEN last_value + 1 ELSE last_value END FROM $1_gatex_id_seq"; }

echo "2/5 merging them into AIStack's tables"
{
  for x in "users $users" "teams $teams" "members $members" "audit $audit"; do
    set -- $x
    case $1 in members) table=team_memberships ;; audit) table=audit_logs ;; *) table=$1 ;; esac
    echo "CREATE TEMP TABLE gx_$1 AS SELECT $2 FROM public.$table LIMIT 0;"
    echo "\\copy gx_$1 FROM '$work/$1'"
  done
  cat "$here/identity.sql"
  echo "INSERT INTO audit_logs ($audit) SELECT $audit FROM gx_audit;"
} >"$work/merge.sql"
if ! a -1 -v users_next="$(next users)" -v teams_next="$(next teams)" -v members_next="$(next team_memberships)" \
  -f "$work/merge.sql" >/dev/null 2>"$work/warnings"; then
  cat "$work/warnings" >&2; exit 1
fi
sed 's/^.*WARNING:  /  /' "$work/warnings"

echo "3/5 GateX's role"
a -v role="$GATEX_ROLE" -v password="$GATEX_ROLE_PASSWORD" <<'SQL'
SELECT format('CREATE ROLE %I LOGIN', :'role') WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'role') \gexec
ALTER ROLE :"role" PASSWORD :'password';
GRANT USAGE, CREATE ON SCHEMA public TO :"role";
SELECT format('GRANT CREATE, TEMPORARY ON DATABASE %I TO %I', current_database(), :'role') \gexec
GRANT SELECT, INSERT, UPDATE, REFERENCES ON users, teams, team_memberships TO :"role";
-- The sign-in both share (GATEX_SHARED_SESSION_*).
GRANT SELECT, INSERT, UPDATE ON auth_refresh_tokens TO :"role";
GRANT SELECT, INSERT, DELETE ON audit_logs TO :"role";
GRANT USAGE, SELECT ON SEQUENCE users_gatex_id_seq, teams_gatex_id_seq, team_memberships_gatex_id_seq, audit_logs_gatex_id_seq TO :"role";
SQL

echo "4/5 copying GateX's other tables"
pg_dump -Fc -O -x -T public.users -T public.teams -T public.team_memberships -T public.audit_logs -f "$work/gatex.dump" "$GATEX_DB"
pg_restore -l "$work/gatex.dump" >"$work/list.all"
# Extensions: GATEX_ROLE may create only trusted ones (pg_trgm), and a DBA may have added others to GateX's
# database (pg_stat_statements). The administrator creates each one here; the restore below leaves them out.
for ext in $(sed -n 's/^[0-9]*; [0-9]* [0-9]* EXTENSION - \([A-Za-z0-9_]*\) *$/\1/p' "$work/list.all"); do
  a -c "CREATE EXTENSION IF NOT EXISTS $ext"
done
grep -vE 'FUNCTION public (sync_gatex_(user|team|membership|audit)|move_team_descendants)\(|SCHEMA - public|COMMENT - SCHEMA public' "$work/list.all" |
  grep -vE '^[0-9]+; [0-9]+ [0-9]+ (EXTENSION|COMMENT) - (EXTENSION )?[A-Za-z0-9_]+ *$' >"$work/list"
pg_restore -d "$AISTACK_DB" -O -x --role="$GATEX_ROLE" --exit-on-error -L "$work/list" "$work/gatex.dump"

echo "5/5 GateX's rules on AIStack's tables"
{
  g -c "SELECT pg_get_triggerdef(t.oid) || ';' FROM pg_trigger t
        WHERE t.tgrelid IN ('users'::regclass, 'teams'::regclass, 'team_memberships'::regclass) AND NOT t.tgisinternal
          AND t.tgname NOT IN ('users_sync_gatex', 'teams_sync_gatex', 'teams_move_descendants', 'team_memberships_sync_gatex')
        ORDER BY t.tgname"
  g -c "SELECT format('ALTER TABLE team_memberships ADD CONSTRAINT %I %s;', conname, pg_get_constraintdef(oid)) FROM pg_constraint
        WHERE conname IN ('team_memberships_gateway_user_fkey', 'team_memberships_created_by_fkey')"
  # They also run when AIStack writes these tables, whatever it may see of GateX's.
  g -c "SELECT DISTINCT format('ALTER FUNCTION %s SECURITY DEFINER;', t.tgfoid::regprocedure) FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
        WHERE t.tgrelid IN ('users'::regclass, 'teams'::regclass, 'team_memberships'::regclass) AND NOT t.tgisinternal AND p.proname LIKE 'gatex\\_%'"
} >"$work/rules.sql"
a -1 -f "$work/rules.sql"
a -c "ANALYZE"

echo "done: $(a -c "SELECT count(*) FROM gatex_users") people, $(a -c "SELECT count(*) FROM gatex_teams") teams, $(a -c "SELECT count(*) FROM gatex_members") memberships, balances $(a -c "SELECT sum(balance) FROM gatex_gateway_users") (before: $(g -c "SELECT sum(balance) FROM gatex_gateway_users"))"
echo "the files in $work hold password hashes: delete them when finished"
