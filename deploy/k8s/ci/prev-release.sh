#!/usr/bin/env bash
# Find the newest published GateX Kubernetes release other than the commit being built.
#
#   prev-release.sh <current sha>     prints "<release tag> <full sha>", or nothing when there is none
#
# A GateX release is a GitHub release whose tag starts with "gatex-" and that carries a
# gatex-k8s-<sha9>-amd64.tar.gz asset (made by .github/workflows/k8s-release.yml).
# Needs GH_TOKEN and a clone with full history (to resolve the short sha).
set -euo pipefail
CUR=${1:?current sha}
for t in $(gh release list --limit 50 --exclude-drafts --json tagName -q '.[].tagName | select(startswith("gatex-"))'); do
  asset=$(gh release view "$t" --json assets -q '.assets[].name' | grep -E '^gatex-k8s-[0-9a-f]{9}-amd64\.tar\.gz$' | head -1 || true)
  [ -n "$asset" ] || continue
  short=${asset#gatex-k8s-}; short=${short%-amd64.tar.gz}
  [ "$short" != "${CUR:0:9}" ] || continue
  full=$(git rev-parse --verify --quiet "$short^{commit}" || true)
  [ -n "$full" ] || { echo "release $t: commit $short not in this clone, skipped" >&2; continue; }
  echo "$t $full"
  exit 0
done
