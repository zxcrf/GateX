#!/usr/bin/env bash
# Installs, or upgrades, GateX and AIStack here from ./out (see build.sh). Needs Docker, compose v2.
#
#   PUBLIC_URL=https://gatex.example.com ADMIN_EMAIL=admin@example.com ./deploy.sh   # the first time
#   ./deploy.sh                                                                      # afterwards
#
# PUBLIC_URL is the address people open; it must reach this machine's HTTP_PORT (38080). Settings and
# passwords are in ./.env, written the first time. An upgrade stops both applications and backs up first.
set -euo pipefail
cd "$(dirname "$0")"

die() { echo "$*" >&2; exit 1; }
[ -f out/VERSION ] || die "no ./out: run build.sh first"
export $(cat out/VERSION)

random() { head -c 96 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-"$1"; }
saved() { sed -n "s/^$1=//p" .env; }
sql() { docker compose exec -T postgres psql -X -At -v ON_ERROR_STOP=1 -U postgres "$@"; }

if [ ! -f .env ]; then
  : "${PUBLIC_URL:?the address people open, e.g. https://gatex.example.com}" "${ADMIN_EMAIL:?}"
  case $PUBLIC_URL in
    https://*) secure=true environment=production ;;
    # For a test only: cookies go unprotected, and AIStack refuses to run as production without https.
    http://*) secure=false environment=development; echo "warning: http is for tests only" >&2 ;;
    *) die "PUBLIC_URL must start with https:// or http://" ;;
  esac
  (umask 077 && cat >.env <<EOF
PUBLIC_URL=${PUBLIC_URL%/}
COOKIE_SECURE=$secure
AISTACK_ENVIRONMENT=$environment
HTTP_PORT=${HTTP_PORT:-38080}
ADMIN_EMAIL=$ADMIN_EMAIL
ADMIN_PASSWORD=Gx1$(random 18)
PG_PASSWORD=$(random 32)
REDIS_PASSWORD=$(random 32)
GATEX_DB_PASSWORD=$(random 32)
JWT_SECRET=$(random 48)
TOTP_KEY=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
SIGNING_KEY=$(random 48)
AISTACK_SETTINGS_KEY=$(head -c 32 /dev/urandom | base64 | tr -d '=\n')
AISTACK_HMAC_KEY=$(random 48)
EOF
  )
  echo "wrote .env: keep it, the passwords are nowhere else"
fi

docker compose build --quiet
docker compose up -d --wait postgres redis
merged=$(sql -c "SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = 'aistack'")

if [ "$merged" != "merged with gatex" ]; then
  echo "first installation"
  [ "$(sql -d aistack -c "SELECT to_regclass('gatex_gateway_users') IS NULL")" = t ] ||
    die "an earlier one stopped halfway. If it holds nothing to keep: docker compose down -v, then again"
  [ "$(sql -c "SELECT count(*) FROM pg_database WHERE datname = 'gatex'")" = 1 ] ||
    sql -q -c "CREATE DATABASE gatex"
  # Each makes its tables in a database of its own; then GateX's move into AIStack's.
  GATEX_SHARED_SESSION=false GATEX_DB_NAME=gatex GATEX_DB_USER=postgres \
    GATEX_DB_PASSWORD=$(saved PG_PASSWORD) docker compose up -d --wait gatex aistack
  docker compose stop gatex aistack
  docker compose exec -T -e PGUSER=postgres -e GATEX_DB=gatex -e AISTACK_DB=aistack \
    -e GATEX_ROLE=gatex_app -e GATEX_ROLE_PASSWORD="$(saved GATEX_DB_PASSWORD)" \
    postgres bash /shared-db/merge.sh
  docker compose exec -T postgres sh -c 'rm -rf /tmp/tmp.*' # merge.sh's files hold password hashes
  sql -q -c "COMMENT ON DATABASE aistack IS 'merged with gatex'"
else
  mkdir -p backups
  backup=backups/aistack-$(date +%Y%m%d-%H%M%S).dump
  echo "upgrade: backing up to $backup"
  docker compose stop gatex aistack
  (umask 077 && docker compose exec -T postgres pg_dump -Fc -U postgres aistack >"$backup")
fi

docker compose up -d --wait
./check.sh "http://127.0.0.1:$(saved HTTP_PORT)"
echo "open $(saved PUBLIC_URL)/portal/gatex/login; the administrator's e-mail and password are in .env"
