#!/usr/bin/env bash
# Builds GateX and AIStack from their working copies into ./out. Run where the code and the toolchain are
# (go, node 22, pnpm, npm); deploy.sh then needs only this directory and Docker.
#
#   AISTACK_REPO=/path/to/aistack ./build.sh         # ARCH=arm64 for an ARM server
set -euo pipefail

: "${AISTACK_REPO:?path of the AIStack working copy, on branch feat/portal-micro-entry}"
here=$(cd "$(dirname "$0")" && pwd)
gatex=$(cd "$here/../.." && pwd)
aistack=$(cd "$AISTACK_REPO" && pwd)
out=$here/out
export GOOS=linux GOARCH="${ARCH:-amd64}" CGO_ENABLED=0

grep -q login_url "$aistack/backend/configs/config.example.yaml" ||
  { echo "$aistack is not on feat/portal-micro-entry" >&2; exit 1; }
mkdir -p "$out/gatex" "$out/aistack" "$out/micro" "$out/shared-db"

echo "1/4 GateX's pages"
(cd "$gatex/frontend" && pnpm install --frozen-lockfile && pnpm run build --base=/console/)
(cd "$gatex" && ./scripts/gatex/check-console-base.sh)
(cd "$gatex/gatex-web" && pnpm install --frozen-lockfile && pnpm run build)

echo "2/4 GateX"
(cd "$gatex/backend" && go build -tags embed -trimpath -o "$out/gatex/sub2api" ./cmd/server)
cp "$gatex/backend/resources/model-pricing/model_prices_and_context_window.json" \
  "$out/gatex/model_prices.json"
cp "$gatex/deploy/shared-db/merge.sh" "$gatex/deploy/shared-db/identity.sql" "$out/shared-db/"

echo "3/4 AIStack's pages"
(cd "$aistack/frontend" && npm ci && npm run build:micro)
cp -R "$aistack/frontend/micro-dist/." "$out/micro/"

echo "4/4 AIStack"
(cd "$aistack/backend" && go build -trimpath -o "$out/aistack/server" ./cmd/server)
cp "$aistack/backend/configs/config.example.yaml" "$out/aistack/config.yaml"

version() { git -C "$1" describe --always --dirty --abbrev=9 --exclude '*'; }
echo "GATEX_VERSION=$(version "$gatex") AISTACK_VERSION=$(version "$aistack")" | tee "$out/VERSION"
