#!/usr/bin/env bash
# Fetch the upgrade guide a release must ship (docs/gatex/upgrade/README.md): from the previous release to
# this one, read from the main branch. The guide names this release's commit, so it is written after that
# commit exists and is never part of it.
#
#   upgrade-doc.sh <previous release sha> <this release sha> <out file>
#
# Writes the guide to <out file> and exits 0. Without the guide, prints what to write on stderr and exits 1.
# Env: GH_TOKEN; GITHUB_REPOSITORY (owner/repo, default zxcrf/GateX); UPGRADE_DOC_REF (branch read, default main).
set -euo pipefail
PREV=${1:?previous release sha}; CUR=${2:?this release sha}; OUT=${3:?out file}
REPO=${GITHUB_REPOSITORY:-zxcrf/GateX}
REF=${UPGRADE_DOC_REF:-main}
DOC=docs/gatex/upgrade/UPGRADE-${PREV:0:9}-to-${CUR:0:9}.md

if err=$(gh api -H 'Accept: application/vnd.github.raw+json' "repos/$REPO/contents/$DOC?ref=$REF" 2>&1 >"$OUT") \
  && [ -s "$OUT" ]; then
  echo "upgrade guide: $DOC ($REF, $(wc -l <"$OUT" | tr -d ' ') lines)"
  exit 0
fi
rm -f "$OUT"
cat >&2 <<EOF
No upgrade guide for this release: $DOC is not on $REF.
Every release ships a guide from the previous release (${PREV:0:9}) to this one (${CUR:0:9}): how to write it is in
docs/gatex/upgrade/README.md. Write it, merge it into $REF, then re-run the failed jobs of this run.
EOF
[ -z "$err" ] || printf '(GitHub answered: %s)\n' "$(printf '%s' "$err" | head -3)" >&2
exit 1
