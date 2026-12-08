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
# 4. upgrade.sh again: nothing to do.
# 5. upgrade.sh with an image nobody can pull: rolls back by itself, the cluster keeps running.
# 6. upgrade.sh with ES_URL=off: request log off on every pod.
set -euo pipefail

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

admins=$("${K[@]}" exec gatex-postgres-0 -c postgres -- sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT count(*) FROM users WHERE role = '"'"'admin'"'"'"')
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

step "3. upgrade.sh: ES_URL only$([ "$START_TAG" != "$NEW_TAG" ] && echo ", gatex:$START_TAG -> gatex:$NEW_TAG")"
printf 'ES_URL=%s\n' "$ES_URL" > upgrade.env
"${U[@]}" | tee "$WORK/run3.log"
grep -q 'index replicas: 0 (automatic' "$WORK/run3.log" || fail "replicas were not chosen automatically"
[ "$("${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.containers[0].image}')" = "gatex:$NEW_TAG" ] || fail "image not upgraded"
docker exec gx-e2e-es curl -s 'http://127.0.0.1:9200/_index_template/gatex-body-log' | grep -q '"number_of_replicas":"0"' \
  || fail "GateX did not install its index template with 0 replicas"

step "4. upgrade.sh again: nothing to do"
"${U[@]}" | tee "$WORK/run4.log"
grep -q 'Nothing to do.' "$WORK/run4.log" || fail "second run was not a no-op"

step "5. upgrade.sh with an image nobody can pull"
if env KUBE_CONTEXT="$CTX" IMAGE=gatex:no-such-tag YES=1 ./upgrade.sh; then fail "upgrade to a missing image succeeded"; fi
"${K[@]}" rollout status deployment/gatex --timeout=300s
[ "$("${K[@]}" get deploy gatex -o jsonpath='{.spec.template.spec.containers[0].image}')" = "gatex:$NEW_TAG" ] || fail "not rolled back"

step "6. upgrade.sh: ES_URL=off"
printf 'ES_URL=off\n' > upgrade.env
"${U[@]}" | tee "$WORK/run6.log"
grep -q 'request log per pod (want: off)' "$WORK/run6.log" || fail "request log was not switched off"

docker rm -f gx-e2e-es >/dev/null
step "E2E PASSED"
