#!/usr/bin/env bash
# First install of GateX __GATEX_TAG__ (3 replicas) + PostgreSQL + Redis on Kubernetes, NodePort 30080.
# The images must already be in the registry named in gatex-k8s.yaml (__REGISTRY__):
#   gatex:__GATEX_TAG__, postgres:18-alpine, redis:8-alpine
#
#   ./deploy.sh
#
# Optional env:
#   KUBE_CONTEXT   kubectl context to use (default: current context)
#   ADMIN_EMAIL    first admin login (default admin@gatex.local)
#   YES=1          skip the confirmation prompt
#
# An installed cluster is upgraded and configured with ./upgrade.sh: this script refuses to run there,
# because applying gatex-k8s.yaml again would reset the settings upgrade.sh wrote.
set -euo pipefail

D=$(cd "$(dirname "$0")" && pwd)
NS=gatex
MANIFEST=$D/gatex-k8s.yaml
[ -f "$MANIFEST" ] || { echo "manifest not found: $MANIFEST" >&2; exit 1; }

K=(kubectl)
if [ -n "${KUBE_CONTEXT:-}" ]; then K+=(--context "$KUBE_CONTEXT"); CTX=$KUBE_CONTEXT
else CTX=$(kubectl config current-context); fi
SAFE_CTX=${CTX//[^A-Za-z0-9._-]/_}

step() { printf '\n== %s\n' "$*"; }

# ---------------------------------------------------------------- 0. confirm
step "Target cluster: $CTX (namespace $NS)"
"${K[@]}" get nodes -o wide
if "${K[@]}" -n "$NS" get deployment gatex >/dev/null 2>&1; then
  echo "GateX is already installed in namespace $NS: use ./upgrade.sh to upgrade or change settings." >&2
  exit 1
fi
if [ "${YES:-}" != 1 ]; then
  read -r -p "Install GateX on this cluster? [y/N] " ans
  [ "$ans" = y ] || [ "$ans" = Y ] || { echo "aborted"; exit 1; }
fi

# ---------------------------------------------------------------- 1. namespace
step "Namespace"
"${K[@]}" create namespace "$NS" --dry-run=client -o yaml | "${K[@]}" apply -f -

# ---------------------------------------------------------------- 2. secret
SECRET_FILE="$D/gatex-secrets-$SAFE_CTX.env"
step "Secret gatex-secrets"
if "${K[@]}" -n "$NS" get secret gatex-secrets >/dev/null 2>&1; then
  echo "exists in the cluster, kept unchanged"
else
  if [ -f "$SECRET_FILE" ]; then
    echo "creating from existing $SECRET_FILE"
  else
    command -v openssl >/dev/null || { echo "openssl is required to generate secrets" >&2; exit 1; }
    (
      umask 077
      {
        echo "DATABASE_PASSWORD=$(openssl rand -hex 16)"
        echo "REDIS_PASSWORD=$(openssl rand -hex 16)"
        echo "JWT_SECRET=$(openssl rand -hex 32)"
        echo "TOTP_ENCRYPTION_KEY=$(openssl rand -hex 32)"
        echo "ADMIN_EMAIL=${ADMIN_EMAIL:-admin@gatex.local}"
        echo "ADMIN_PASSWORD=Gx$(openssl rand -hex 9)"
      } > "$SECRET_FILE"
    )
    echo "generated $SECRET_FILE (0600) - keep it safe, it holds the admin password and all keys"
  fi
  "${K[@]}" -n "$NS" create secret generic gatex-secrets --from-env-file="$SECRET_FILE"
fi

# ---------------------------------------------------------------- 3. manifests
step "Apply gatex-k8s.yaml"
"${K[@]}" apply -f "$MANIFEST"

# ---------------------------------------------------------------- 4. wait
step "Wait for PostgreSQL, Redis, GateX"
"${K[@]}" -n "$NS" rollout status statefulset/gatex-postgres --timeout=600s
"${K[@]}" -n "$NS" rollout status statefulset/gatex-redis --timeout=300s
"${K[@]}" -n "$NS" rollout status deployment/gatex --timeout=900s
"${K[@]}" -n "$NS" get pods -o wide

step "Health check inside the cluster"
"${K[@]}" -n "$NS" exec deploy/gatex -c gatex -- wget -q -T 5 -O - http://127.0.0.1:8080/health
echo

# ---------------------------------------------------------------- 5. done
step "Done. Open any node on port 30080:"
"${K[@]}" get nodes -o jsonpath='{range .items[*]}  http://{.status.addresses[?(@.type=="InternalIP")].address}:30080/gatex/{"\n"}{end}'
if [ -f "$SECRET_FILE" ]; then
  echo "Admin login: $(grep '^ADMIN_EMAIL=' "$SECRET_FILE" | cut -d= -f2-) / password in $SECRET_FILE"
fi
echo "Request log (Elasticsearch): put ES_URL=... in upgrade.env and run ./upgrade.sh"
