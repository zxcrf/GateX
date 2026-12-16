#!/usr/bin/env bash
# Assemble the Kubernetes release bundle from the templates in deploy/k8s.
#
#   render.sh <out dir> <image tar.gz> <arch>
#
# Env:
#   SHA        full commit of this release (required)
#   REGISTRY   registry prefix the cluster pulls from (required), e.g. harbor.cloud.com/token-next
#   PREV_SHA   commit of the previous release (optional): release notes and the migration list are made against it
#   PREV_TAG   tag of the previous release (optional, for the notes)
#
# Writes <out dir>/gatex-k8s-<tag>/ and <out dir>/gatex-k8s-<tag>-<arch>.tar.gz, where <tag> = first 9 chars of SHA.
set -euo pipefail

OUT=$1; IMAGE_TAR=$2; ARCH=$3
: "${SHA:?}" "${REGISTRY:?}"
REGISTRY=${REGISTRY%/}
TAG=${SHA:0:9}
IMAGE=$REGISTRY/gatex:$TAG
SRC=$(cd "$(dirname "$0")/.." && pwd)          # deploy/k8s
REPO=$(cd "$SRC/../.." && pwd)
NAME=gatex-k8s-$TAG
DIR=$OUT/$NAME

mkdir -p "$DIR/images"
cp "$IMAGE_TAR" "$DIR/images/gatex-$TAG-linux-$ARCH.tar.gz"

MIGRATIONS=""
if [ -n "${PREV_SHA:-}" ]; then
  MIGRATIONS=$(git -C "$REPO" diff --name-only --diff-filter=A "$PREV_SHA" "$SHA" -- 'backend/migrations/*.sql' \
    | sed 's#.*/##' | sort | tr '\n' ' ' | sed 's/ *$//')
fi

render() { # src dst
  sed -e "s|__GATEX_IMAGE__|$IMAGE|g" \
      -e "s|__GATEX_TAG__|$TAG|g" \
      -e "s|__REGISTRY__|$REGISTRY|g" \
      -e "s|__ARCH__|$ARCH|g" \
      -e "s|__NEW_MIGRATIONS__|$MIGRATIONS|g" \
      "$1" > "$2"
  if grep -n '__[A-Z_]*__' "$2"; then echo "unfilled placeholder in $2" >&2; exit 1; fi
}
for f in upgrade.sh deploy.sh; do render "$SRC/$f" "$DIR/$f"; chmod +x "$DIR/$f"; done
for f in upgrade.env.example gatex-k8s.yaml gatex-logsink.yaml README.md CAPACITY.md; do render "$SRC/$f" "$DIR/$f"; done

# Release notes
{
  echo "# GateX $TAG"
  echo
  echo "- 提交：\`$SHA\`"
  echo "- 镜像：\`$IMAGE\`（linux/${ARCH}）"
  echo "- 构建时间：$(date -u '+%Y-%m-%d %H:%M UTC')"
  echo
  if [ -n "${PREV_SHA:-}" ]; then
    echo "## 相对上一版本 ${PREV_TAG:-${PREV_SHA:0:9}}（\`${PREV_SHA:0:9}\`）"
    echo
    echo "### 合入的改动"
    echo
    git -C "$REPO" log --first-parent --format='- %s (`%h`)' "$PREV_SHA..$SHA" | head -200
    echo
    echo "### 新增的数据库迁移"
    echo
    if [ -n "$MIGRATIONS" ]; then
      for m in $MIGRATIONS; do echo "- \`$m\`"; done
      echo
      echo "新版本第一个 Pod 启动时自动执行，upgrade.sh 结束时检查它们都已执行。"
    else
      echo "无。"
    fi
  else
    echo "第一个自动构建的版本，没有可对比的上一版本。"
  fi
} > "$DIR/RELEASE-NOTES.md"

(cd "$DIR" && sha256sum "images/gatex-$TAG-linux-$ARCH.tar.gz" > SHA256SUMS)
tar -C "$OUT" -czf "$OUT/$NAME-$ARCH.tar.gz" "$NAME"
echo "bundle: $OUT/$NAME-$ARCH.tar.gz"
echo "migrations since previous release: ${MIGRATIONS:-none}"
