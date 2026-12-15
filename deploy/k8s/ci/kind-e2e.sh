#!/usr/bin/env bash
# End-to-end test of a rendered Kubernetes bundle on a kind cluster, the way a site operator uses it.
#
#   kind-e2e.sh <bundle dir> <new image tar.gz> [<previous release bundle dir>]
#
# Env: KIND_CLUSTER (default gatex), WORK (scratch dir, default mktemp)
#
# 1. deploy.sh installs the previous release (or this one when there is none) on an empty cluster:
#    3 pods start at once, exactly one admin is created, pages answer.
# 2. deploy.sh refuses to run on the installed cluster.
# 3. upgrade.sh with only ES_URL in upgrade.env: upgrades the image (when there was a previous release),
#    checks the new migrations, turns the request log on against a one-node Elasticsearch (replicas 0).
#    From a release before gatex_0032 the upgrade must be stop-first; then (3b) the go-back commands it printed,
#    run as printed, bring back the old version on the restored database, and (3c) upgrading again works.
# 4. upgrade.sh again: nothing to do.
# 5. upgrade.sh with an image nobody can pull: rolls back by itself, the cluster keeps running.
# 6. upgrade.sh with ES_URL=off: request log off on every pod.
# 7. Graceful shutdown: a 3-minute stream (slow mock upstream, one chunk a second) through the NodePort while
#    `kubectl rollout restart` replaces every pod. The stream ends normally (every chunk, [DONE], no read
#    error) and its usage is recorded; short requests sent all along all succeed.
set -euo pipefail

CI=$(cd "$(dirname "$0")" && pwd)
BUNDLE=$(cd "$1" && pwd); NEW_TAR=$2; PREV_BUNDLE=${3:-}
CLUSTER=${KIND_CLUSTER:-gatex}
WORK=${WORK:-$(mktemp -d)}
CTX=kind-$CLUSTER
K=(kubectl --context "$CTX" -n gatex)
step() { printf '\n######## %s\n' "$*"; }
fail() { printf '\nE2E FAILED: %s\n' "$*" >&2; "${K[@]}" get pods -o wide >&2 || true; exit 1; }

registry_of() { sed -n 's|^ *image: \(.*\)/gatex:.*|\1|p' "$1/gatex-k8s.yaml" | head -1; }
tag_of() { sed -n 's|^ *image: .*/gatex:\(.*\)|\1|p' "$1/gatex-k8s.yaml" | head -1; }
NEW_TAG=$(tag_of "$BUNDLE")

step "Images into kind"
docker load -i "$NEW_TAR"
kind load docker-image "gatex:$NEW_TAG" --name "$CLUSTER"
if [ -n "$PREV_BUNDLE" ]; then
  START=$(cd "$PREV_BUNDLE" && pwd)
  START_TAG=$(tag_of "$START")
  docker load -i "$START/images/gatex-$START_TAG-linux-amd64.tar.gz"
  kind load docker-image "gatex:$START_TAG" --name "$CLUSTER"
else
  START=$BUNDLE; START_TAG=$NEW_TAG
fi
# postgres / redis: the kind node pulls them from Docker Hub itself. (kind load of a multi-arch image pulled
# by a Docker that uses the containerd image store fails: "content digest ... not found".)
echo "start: gatex:$START_TAG  ->  upgrade to: gatex:$NEW_TAG"

step "1. deploy.sh installs gatex:$START_TAG"
mkdir -p "$WORK/start"
cp -R "$START/." "$WORK/start/"
REG=$(registry_of "$START")
# Local images instead of the registry; tiny resources so it fits a CI runner.
sed "s|image: $REG/|image: |" "$START/gatex-k8s.yaml" \
  | yq '(select(.kind == "Deployment" or .kind == "StatefulSet") | .spec.template.spec.containers[].resources)
          = {"requests": {"cpu": "50m", "memory": "64Mi"}, "limits": {"memory": "1Gi"}}
        | (select(.kind == "StatefulSet" and .metadata.name == "gatex-postgres") | .spec.template.spec.containers[0].args)
          = ["-c", "max_connections=400"]
        | (select(.kind == "Deployment") | .spec.template.spec.containers[0].env[] | select(.name == "GOMEMLIMIT") | .value) = "800MiB"' \
  > "$WORK/start/gatex-k8s.yaml"
(cd "$WORK/start" && KUBE_CONTEXT=$CTX YES=1 ./deploy.sh)

# The gateway accounts are gatex_gateway_users since gatex_0032; a previous release still calls them users.
admins=$("${K[@]}" exec -i gatex-postgres-0 -c postgres -- sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tA' <<'SQL'
SELECT (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %s WHERE role = %L',
  coalesce(to_regclass('gatex_gateway_users')::text, 'users'), 'admin'), false, true, '')))[1]::text;
SQL
)
[ "$admins" = 1 ] || fail "expected exactly 1 admin after 3 pods started at once, found $admins"
# Final status after redirects: since the context path (default /gatex), "/" answers 302 to /gatex/.
for path in / /api/v1/gatex/auth/login-options; do
  code=$("${K[@]}" exec deploy/gatex -c gatex -- wget -S -q -T 5 -O /dev/null "http://127.0.0.1:8080$path" 2>&1 | grep -oE 'HTTP/[0-9.]+ [0-9]{3}' | tail -1 | sed 's/.* //')
  echo "$path -> $code"; [ "$code" = 200 ] || fail "$path answered $code"
done
logs=$("${K[@]}" logs -l app=gatex -c gatex --tail=-1 --prefix)
! grep -q 'TOTP encryption key auto-generated' <<<"$logs" || fail "TOTP key was auto-generated: the Secret did not reach the pods"
! grep -q 'panic: ' <<<"$logs" || fail "panic in GateX logs"

step "2. deploy.sh refuses an installed cluster"
if (cd "$WORK/start" && KUBE_CONTEXT=$CTX YES=1 ./deploy.sh); then fail "deploy.sh ran on an installed cluster"; fi

step "Elasticsearch (one node)"
docker rm -f gx-e2e-es >/dev/null 2>&1 || true
docker run -d --name gx-e2e-es --network kind -e discovery.type=single-node -e xpack.security.enabled=false \
  -e "ES_JAVA_OPTS=-Xms512m -Xmx512m" docker.elastic.co/elasticsearch/elasticsearch:8.15.5 >/dev/null
ES_IP=$(docker inspect -f '{{(index .NetworkSettings.Networks "kind").IPAddress}}' gx-e2e-es)
for _ in $(seq 1 60); do docker exec gx-e2e-es curl -s -o /dev/null http://127.0.0.1:9200 && break; sleep 3; done
ES_URL=http://$ES_IP:9200
echo "$ES_URL"

mkdir -p "$WORK/new"
cp -R "$BUNDLE/." "$WORK/new/"
cd "$WORK/new"
U=(env KUBE_CONTEXT="$CTX" IMAGE="gatex:$NEW_TAG" YES=1 ./upgrade.sh)

psql_e2e() { "${K[@]}" exec -i gatex-postgres-0 -c postgres -- sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tA'; }
# A database before gatex_0032 must be upgraded stop-first (upgrade.sh, "Stop-first upgrades").
EXPECT_SF=0
[ "$(echo "SELECT to_regclass('gatex_gateway_users') IS NULL" | psql_e2e)" = t ] && EXPECT_SF=1
check_stop_first() { # log
  if [ "$EXPECT_SF" = 1 ]; then
    grep -q 'STOP FIRST (downtime)' "$1" || fail "an upgrade across gatex_0032 was not stop-first"
    grep -q 'GateX was down for about' "$1" || fail "stop-first upgrade did not report its downtime"
    # (users is back after gatex_0033, as the shared identity view.)
    [ "$(echo "SELECT count(*) FROM schema_migrations WHERE filename = 'gatex_0032_gateway_tables.sql'" | psql_e2e)" = 1 ] \
      && [ "$(echo "SELECT relkind FROM pg_class WHERE oid = to_regclass('gatex_gateway_users')" | psql_e2e)" = r ] \
      || fail "gatex_0032 did not run"
  else
    ! grep -q 'STOP FIRST' "$1" || fail "stop-first without a pending stop-first migration"
  fi
}

step "3. upgrade.sh: ES_URL only$([ "$START_TAG" != "$NEW_TAG" ] && echo ", gatex:$START_TAG -> gatex:$NEW_TAG")$([ "$EXPECT_SF" = 1 ] && echo ", stop-first")"
printf 'ES_URL=%s\n' "$ES_URL" > upgrade.env
"${U[@]}" | tee "$WORK/run3.log"
check_stop_first "$WORK/run3.log"

if [ "$EXPECT_SF" = 1 ]; then
  step "3b. the go-back commands upgrade.sh printed, as printed: old version on the restored database"
  sed -n '/^  Go back (old version/,$p' "$WORK/run3.log" | sed -n 's/^    \(.*\)$/\1/p' \
    | sed "s/kubectl /kubectl --context $CTX /g" > "$WORK/goback.sh"
  cat "$WORK/goback.sh"
  [ "$(wc -l < "$WORK/goback.sh" | tr -d ' ')" = 5 ] || fail "upgrade.sh did not print the five go-back commands"
  bash -euo pipefail "$WORK/goback.sh" || fail "the go-back commands failed"
  "${K[@]}" rollout status deployment/gatex --timeout=300s || fail "old version did not start after going back"
  [ "$("${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.containers[0].image}')" = "gatex:$START_TAG" ] || fail "go back did not restore the old image"
  [ "$(echo "SELECT (SELECT relkind FROM pg_class WHERE oid = to_regclass('users')) = 'r' AND to_regclass('gatex_gateway_users') IS NULL" | psql_e2e)" = t ] \
    || fail "go back did not restore the old database"
  [ "$(echo "SELECT count(*) FROM users WHERE role = 'admin'" | psql_e2e)" = 1 ] || fail "the restored database lost its admin"
  code=$("${K[@]}" exec deploy/gatex -c gatex -- wget -S -q -T 5 -O /dev/null "http://127.0.0.1:8080/api/v1/gatex/auth/login-options" 2>&1 | grep -oE 'HTTP/[0-9.]+ [0-9]{3}' | tail -1 | sed 's/.* //')
  [ "$code" = 200 ] || fail "old version answers $code after going back"

  step "3c. upgrade.sh again after going back: stop-first again"
  "${U[@]}" | tee "$WORK/run3c.log"
  check_stop_first "$WORK/run3c.log"
  EXPECT_SF=0
fi
grep -q 'index replicas: 0 (automatic' "$WORK/run3.log" || fail "replicas were not chosen automatically"
[ "$("${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.containers[0].image}')" = "gatex:$NEW_TAG" ] || fail "image not upgraded"
graceful_spec() { "${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.terminationGracePeriodSeconds} {.spec.template.spec.containers[0].readinessProbe.httpGet.path}'; }
[ "$(graceful_spec)" = "660 /ready" ] || fail "graceful-shutdown pod spec not applied: $(graceful_spec)"
docker exec gx-e2e-es curl -s 'http://127.0.0.1:9200/_index_template/gatex-body-log' | grep -q '"number_of_replicas":"0"' \
  || fail "GateX did not install its index template with 0 replicas"

step "4. upgrade.sh again: nothing to do"
"${U[@]}" | tee "$WORK/run4.log"
grep -q 'Nothing to do.' "$WORK/run4.log" || fail "second run was not a no-op"

step "5. upgrade.sh with an image nobody can pull"
if env KUBE_CONTEXT="$CTX" IMAGE=gatex:no-such-tag YES=1 ./upgrade.sh; then fail "upgrade to a missing image succeeded"; fi
"${K[@]}" rollout status deployment/gatex --timeout=300s
[ "$("${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.containers[0].image}')" = "gatex:$NEW_TAG" ] || fail "not rolled back"
[ "$(graceful_spec)" = "660 /ready" ] || fail "rollback lost the graceful-shutdown pod spec: $(graceful_spec)"

step "6. upgrade.sh: ES_URL=off"
printf 'ES_URL=off\n' > upgrade.env
"${U[@]}" | tee "$WORK/run6.log"
grep -q 'request log per pod (want: off)' "$WORK/run6.log" || fail "request log was not switched off"
docker rm -f gx-e2e-es >/dev/null

step "7. kubectl rollout restart during a long stream"
LONG=180   # chunks, one a second: outlasts replacing all three pods
docker rm -f gx-e2e-slow >/dev/null 2>&1 || true
docker run -d --name gx-e2e-slow --network kind -v "$CI:/ci:ro" python:3.12-alpine python3 /ci/slow-upstream.py 8000 >/dev/null
SLOW_IP=$(docker inspect -f '{{(index .NetworkSettings.Networks "kind").IPAddress}}' gx-e2e-slow)
NODE_IP=$(docker inspect -f '{{(index .NetworkSettings.Networks "kind").IPAddress}}' "$CLUSTER-control-plane")
BASE=http://$NODE_IP:30080   # the NodePort, as the site's front proxy reaches it
KEY=sk-e2e-graceful-$(openssl rand -hex 16)
"${K[@]}" exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'psql -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v base_url="$1" -v api_key="$2"' \
  sh "http://$SLOW_IP:8000" "$KEY" < "$CI/e2e-slow-upstream.sql" >/dev/null
PY=(docker run --rm --network kind -v "$CI:/ci:ro" python:3.12-alpine python3 /ci/stream-client.py)
"${PY[@]}" stream "$BASE" "$KEY" 2 || fail "a request through the slow upstream does not work"

before=$("${K[@]}" get pods -l app=gatex -o jsonpath='{.items[*].metadata.name}')
"${PY[@]}" stream "$BASE" "$KEY" "$LONG" > "$WORK/run7-long.json" 2>&1 &
long_pid=$!
sleep 5
"${PY[@]}" short "$BASE" "$KEY" 100 4 > "$WORK/run7-short.json" 2>&1 &
short_pid=$!
"${K[@]}" rollout restart deployment/gatex
"${K[@]}" rollout status deployment/gatex --timeout=600s || fail "rollout restart did not finish"
kill -0 "$long_pid" 2>/dev/null || fail "the stream ended before the rollout finished: $(cat "$WORK/run7-long.json")"
stopping=$("${K[@]}" get pods -l app=gatex -o go-template='{{range .items}}{{if .metadata.deletionTimestamp}}{{.metadata.name}} {{end}}{{end}}')
echo "all pods replaced while the stream runs; still stopping: ${stopping:-none}"
[ -n "$stopping" ] || fail "no old pod is waiting for the in-flight stream"
for p in $stopping; do
  "${K[@]}" logs "$p" -c gatex 2>/dev/null | grep -E 'shutdown\.(signal_received|drain_started|http_shutdown_started|waiting)' | cut -c1-260 || true
done
if wait "$long_pid"; then cat "$WORK/run7-long.json"
else cat "$WORK/run7-long.json"; fail "the stream did not end normally across the rolling restart"; fi
if wait "$short_pid"; then cat "$WORK/run7-short.json"
else cat "$WORK/run7-short.json"; fail "short requests failed during the rolling restart"; fi
for _ in $(seq 1 60); do
  left=""
  for p in $before; do "${K[@]}" get pod "$p" >/dev/null 2>&1 && left="$left $p"; done
  [ -n "$left" ] || break
  sleep 2
done
[ -z "$left" ] || fail "old pods did not exit after their stream ended:$left"
used=$("${K[@]}" exec gatex-postgres-0 -c postgres -- sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT max(output_tokens) FROM usage_logs WHERE api_key_id = (SELECT id FROM api_keys WHERE key = '"'"'$1'"'"')"' sh "$KEY")
echo "largest output_tokens recorded for the e2e key: $used"
[ "$used" = "$LONG" ] || fail "usage of the long stream not recorded in full (got ${used:-none}, want $LONG)"
docker rm -f gx-e2e-slow >/dev/null

step "E2E PASSED"
