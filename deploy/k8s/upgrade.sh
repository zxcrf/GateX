#!/usr/bin/env bash
# GateX on Kubernetes: upgrade the image and/or switch the request log (Elasticsearch), in one step.
#
#   cp upgrade.env.example upgrade.env    # edit it
#   ./upgrade.sh                          # shows what will change, asks, then does it
#
#   DRY_RUN=1 ./upgrade.sh                # only show what would change
#   YES=1 ./upgrade.sh                    # no question
#   ENV_FILE=other.env ./upgrade.sh
#
# Settings (upgrade.env or environment; the environment wins):
#   IMAGE         target image (default: the image of this release, __GATEX_IMAGE__)
#   ES_URL        request log: one Elasticsearch address; "off" switches the request log off
#   ES_USERNAME, ES_PASSWORD or ES_API_KEY   only when Elasticsearch asks for credentials
#   ES_REPLICAS   replicas of the log indices; default: 0 for a one-node Elasticsearch, else 1
#   ES_SHARDS     primary shards of each monthly log index, 1..64; default: Elasticsearch's (1)
#   ES_TLS_SKIP_VERIFY=true                  https with a self-signed certificate
#   KUBE_CONTEXT, NAMESPACE (gatex), BACKUP_DIR (./backups), UNSET (keys to remove), DRY_RUN=1, YES=1
#   PUSH=1        docker load images/gatex-*.tar.gz and push it as IMAGE first (normally someone else uploads)
#   STOP_GRACE    seconds the old pods get to finish when the upgrade has to stop them first (default 30)
# Any other KEY=VALUE in upgrade.env is written as a GateX setting: a key already in the ConfigMap or the
# Secret stays there; a new key goes to the Secret when its name has PASSWORD / SECRET / API_KEY / USERNAME /
# TOKEN, else to the ConfigMap. From the environment only GATEX_* names are taken this way.
#
# Steps: compare with the cluster -> ask Elasticsearch (from inside a GateX pod) whether it answers and how many
# data nodes it has -> back up PostgreSQL (new image only) -> patch only the keys set -> roll the pods one at
# a time, each old pod finishing its in-flight requests (streams included) before it exits -> check pods,
# /health, /ready, migrations and that every pod has the request log as intended.
#
# The pod spec of the graceful shutdown (terminationGracePeriodSeconds, readiness on /ready, as in
# gatex-k8s.yaml) is written together with the image, in one revision, so `rollout undo` takes both back.
# It needs an image of this release or later (/ready).
#
# Stop-first upgrades: a migration in STOP_FIRST_MIGRATIONS changes the database so that the running version
# no longer works on it (gatex_0032 renames the gateway accounts' table). When the database has not run one
# yet, every old pod is stopped (STOP_GRACE seconds to finish, then cut) before the new image starts: GateX is
# down from then until the first new pod is ready. Going back is restoring the backup, not `rollout undo`.
set -euo pipefail

D=$(cd "$(dirname "$0")" && pwd)
ENV_FILE=${ENV_FILE:-$D/upgrade.env}
CONTROL=" IMAGE KUBE_CONTEXT NAMESPACE BACKUP_DIR UNSET PUSH DRY_RUN YES ENV_FILE ES_URL ES_USERNAME ES_PASSWORD ES_API_KEY ES_REPLICAS ES_SHARDS ES_TLS_SKIP_VERIFY STOP_GRACE "
PROTECTED_RE='^(DATABASE_.*|REDIS_.*|JWT_SECRET|TOTP_ENCRYPTION_KEY|ADMIN_EMAIL|ADMIN_PASSWORD|AUTO_SETUP)$'
SECRET_RE='(PASSWORD|SECRET|API_KEY|USERNAME|TOKEN)'
RL=GATEX_REQUEST_LOG
# Filled in by the release workflow (.github/workflows/k8s-release.yml); a placeholder left as is means "unknown".
RELEASE_IMAGE="__GATEX_IMAGE__"
MIGRATIONS="__NEW_MIGRATIONS__"   # migrations added since the previous release, checked after an image change
case "$RELEASE_IMAGE" in __*__) RELEASE_IMAGE= ;; esac
case "$MIGRATIONS" in __*__) MIGRATIONS= ;; esac
# Migrations the running version cannot outlive: see "Stop-first upgrades" above.
STOP_FIRST_MIGRATIONS="gatex_0032_gateway_tables.sql"
# Graceful shutdown, kept in step with gatex-k8s.yaml: a stopping pod answers 503 on /ready and keeps serving
# for 10 s, then waits up to 600 s for its in-flight requests, then flushes usage: 652 s at most.
GRACE=660
READY_PROBE='{"httpGet":{"path":"/ready","port":"http"},"periodSeconds":2,"timeoutSeconds":2,"failureThreshold":1}'
WANT_SPEC="$GRACE /ready 2 2 1"
STOP_MIN=$(( (GRACE + 59) / 60 ))

step() { printf '\n== %s\n' "$*"; }
die() { printf '\nERROR: %s\n' "$*" >&2; exit 1; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
lower() { printf '%s' "$1" | tr 'A-Z' 'a-z'; }

# ---------------------------------------------------------------- 1. read settings
KEYS=(); VALS=()
set_kv() { # key value ; later wins
  local i
  for i in "${!KEYS[@]}"; do
    if [ "${KEYS[$i]}" = "$1" ]; then VALS[$i]=$2; return; fi
  done
  KEYS+=("$1"); VALS+=("$2")
}
has_kv() { local i; for i in "${!KEYS[@]}"; do [ "${KEYS[$i]}" != "$1" ] || return 0; done; return 1; }

if [ -f "$ENV_FILE" ]; then
  lineno=0
  while IFS= read -r line || [ -n "$line" ]; do
    lineno=$((lineno+1))
    line=${line%$'\r'}
    t=${line#"${line%%[![:space:]]*}"}
    case "$t" in ''|'#'*) continue ;; esac
    case "$t" in export\ *) t=${t#export } ;; esac
    key=${t%%=*}
    [ "$key" != "$t" ] || die "$ENV_FILE line $lineno: expected KEY=VALUE"
    key=${key%"${key##*[![:space:]]}"}
    val=${t#*=}
    val=${val#"${val%%[![:space:]]*}"}
    val=${val%"${val##*[![:space:]]}"}
    case "$val" in \"*\") val=${val#\"}; val=${val%\"} ;; \'*\') val=${val#\'}; val=${val%\'} ;; esac
    [[ $key =~ ^[A-Z][A-Z0-9_]*$ ]] || die "$ENV_FILE line $lineno: bad name '$key' (A-Z, 0-9, _)"
    if [[ $CONTROL == *" $key "* ]]; then
      if [ -z "${!key+x}" ]; then printf -v "$key" '%s' "$val"; fi   # the environment wins
    elif [ -n "${!key+x}" ] && [[ $key == GATEX_* ]]; then
      :                                                               # taken from the environment below
    else
      set_kv "$key" "$val"
    fi
  done < "$ENV_FILE"
  echo "settings file: $ENV_FILE"
else
  echo "settings file: none ($ENV_FILE not found), using the environment only"
fi
while IFS= read -r key; do
  [[ $key == GATEX_* ]] || continue
  set_kv "$key" "${!key}"
done < <(compgen -e)

IMAGE=${IMAGE:-$RELEASE_IMAGE}
[ -n "$IMAGE" ] || die "set IMAGE (the GateX image to run)"
NS=${NAMESPACE:-gatex}
BACKUP_DIR=${BACKUP_DIR:-$D/backups}
UNSET=${UNSET:-}
STOP_GRACE=${STOP_GRACE:-30}
[[ $STOP_GRACE =~ ^[0-9]{1,3}$ ]] || die "STOP_GRACE must be 0..999 seconds"

# Short ES_* names -> the request log settings. Empty means "not given".
ES_TOUCHED=0
if [ -n "${ES_URL:-}" ]; then
  ES_TOUCHED=1
  case "$(lower "$ES_URL")" in
    off|false|no|none|0) set_kv ${RL}_ENABLED false ;;
    *)
      [[ $ES_URL != *,* && $ES_URL != *" "* ]] || die "ES_URL takes one address. For an Elasticsearch of several nodes give its load balancer / Service address, or any one node."
      case "$ES_URL" in http://*|https://*) ;; *) die "ES_URL must start with http:// or https://" ;; esac
      [[ $ES_URL != *@* ]] || die "ES_URL must not contain credentials: use ES_USERNAME / ES_PASSWORD"
      set_kv ${RL}_ENABLED true
      set_kv ${RL}_ES_URL "${ES_URL%/}" ;;
  esac
fi
if [ -n "${ES_USERNAME:-}" ]; then set_kv ${RL}_ES_USERNAME "$ES_USERNAME"; ES_TOUCHED=1; fi
if [ -n "${ES_PASSWORD:-}" ]; then set_kv ${RL}_ES_PASSWORD "$ES_PASSWORD"; ES_TOUCHED=1; fi
if [ -n "${ES_API_KEY:-}" ];  then set_kv ${RL}_ES_API_KEY "$ES_API_KEY"; ES_TOUCHED=1; fi
if [ -n "${ES_TLS_SKIP_VERIFY:-}" ]; then set_kv ${RL}_ES_TLS_SKIP_VERIFY "$ES_TLS_SKIP_VERIFY"; ES_TOUCHED=1; fi
if [ -n "${ES_REPLICAS:-}" ]; then
  [[ $ES_REPLICAS =~ ^[0-9]$ ]] || die "ES_REPLICAS must be 0..9"
  set_kv ${RL}_ES_NUMBER_OF_REPLICAS "$ES_REPLICAS"; ES_TOUCHED=1
fi
if [ -n "${ES_SHARDS:-}" ]; then
  [[ $ES_SHARDS =~ ^([1-9]|[1-5][0-9]|6[0-4])$ ]] || die "ES_SHARDS must be 1..64"
  set_kv ${RL}_ES_NUMBER_OF_SHARDS "$ES_SHARDS"; ES_TOUCHED=1
fi
for i in "${!KEYS[@]}"; do [[ ${KEYS[$i]} != ${RL}_* ]] || ES_TOUCHED=1; done
for k in $UNSET; do [[ $k != ${RL}_* ]] || ES_TOUCHED=1; done

for i in "${!KEYS[@]}"; do
  k=${KEYS[$i]}
  [[ ! $k =~ $PROTECTED_RE ]] || die "$k is not changed by this script (it would break the running installation)"
  case "${VALS[$i]}" in *$'\n'*) die "$k: value must be one line" ;; esac
done
for k in $UNSET; do
  [[ $k =~ ^[A-Z][A-Z0-9_]*$ ]] || die "UNSET: bad name '$k'"
  [[ ! $k =~ $PROTECTED_RE ]] || die "UNSET: $k is not changed by this script"
done

K=(kubectl)
if [ -n "${KUBE_CONTEXT:-}" ]; then K+=(--context "$KUBE_CONTEXT"); CTX=$KUBE_CONTEXT
else CTX=$(kubectl config current-context); fi
KN=("${K[@]}" -n "$NS")
SAFE_CTX=${CTX//[^A-Za-z0-9._-]/_}
STAMP=$(date +%Y%m%d-%H%M%S)

# ---------------------------------------------------------------- 2. the cluster as it is
step "Cluster $CTX, namespace $NS"
"${K[@]}" get nodes -o wide
CUR_IMAGE=$("${KN[@]}" get deployment gatex -o jsonpath='{.spec.template.spec.containers[?(@.name=="gatex")].image}') \
  || die "deployment gatex not found in namespace $NS"
G='{.spec.template.spec.containers[?(@.name=="gatex")].readinessProbe'
CUR_SPEC=$("${KN[@]}" get deployment gatex -o jsonpath="{.spec.template.spec.terminationGracePeriodSeconds} $G.httpGet.path} $G.periodSeconds} $G.timeoutSeconds} $G.failureThreshold}")
CUR_GRACE=${CUR_SPEC%% *}
REPLICAS=$("${KN[@]}" get deployment gatex -o jsonpath='{.spec.replicas}')
psql_q() { "${KN[@]}" exec gatex-postgres-0 -c postgres -- sh -c "psql -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -tAc \"$1\""; }
# Stop-first migrations the database has not run yet (decided below, if the image changes).
list=$(printf "'%s'," $STOP_FIRST_MIGRATIONS); list=${list%,}
done_sf=$(psql_q "SELECT string_agg(filename, ' ') FROM schema_migrations WHERE filename IN ($list)") \
  || die "cannot read schema_migrations in gatex-postgres-0"
PENDING_SF=""
for m in $STOP_FIRST_MIGRATIONS; do [[ " $done_sf " == *" $m "* ]] || PENDING_SF="$PENDING_SF $m"; done
PENDING_SF=${PENDING_SF# }
"${KN[@]}" get configmap gatex-config >/dev/null || die "configmap gatex-config not found"
"${KN[@]}" get secret gatex-secrets >/dev/null || die "secret gatex-secrets not found"
LIST_TPL='{{range $k, $v := .data}}{{$k}}{{"\n"}}{{end}}'
CM_KEYS=" $("${KN[@]}" get configmap gatex-config -o go-template="$LIST_TPL" | tr '\n' ' ') "
SEC_KEYS=" $("${KN[@]}" get secret gatex-secrets -o go-template="$LIST_TPL" | tr '\n' ' ') "
cm_get() { "${KN[@]}" get configmap gatex-config -o go-template="{{index .data \"$1\"}}"; }
sec_get() { "${KN[@]}" get secret gatex-secrets -o go-template="{{index .data \"$1\"}}" | base64 --decode; }
is_secret() {
  if [[ $CM_KEYS == *" $1 "* ]]; then return 1; fi
  if [[ $SEC_KEYS == *" $1 "* ]]; then return 0; fi
  [[ $1 =~ $SECRET_RE ]]
}
# Value after this run: what we write, else what the cluster has.
eff() {
  local i x k=$1
  for x in $UNSET; do [ "$x" != "$k" ] || return 0; done
  for i in "${!KEYS[@]}"; do [ "${KEYS[$i]}" != "$k" ] || { printf '%s' "${VALS[$i]}"; return 0; }; done
  if [[ $CM_KEYS == *" $k "* ]]; then cm_get "$k"; elif [[ $SEC_KEYS == *" $k "* ]]; then sec_get "$k"; fi
}
truthy() { case "$(lower "$1")" in true|1|yes|on) return 0 ;; *) return 1 ;; esac; }

# ---------------------------------------------------------------- 3. Elasticsearch
RL_ON=0
truthy "$(eff ${RL}_ENABLED)" && RL_ON=1
if [ "$RL_ON" = 1 ]; then
  step "Elasticsearch of the request log, asked from inside a GateX pod"
  # A run that does not touch the request log only warns: an ES outage must not block an upgrade.
  es_fail() { if [ "$ES_TOUCHED" = 1 ]; then die "$1"; else warn "$1"; fi; }
  url=$(eff ${RL}_ES_URL)
  if [ -z "$url" ]; then es_fail "the request log is on but has no address: set ES_URL"
  else
    key=$(eff ${RL}_ES_API_KEY); user=$(eff ${RL}_ES_USERNAME); pass=$(eff ${RL}_ES_PASSWORD)
    hdr=""
    if [ -n "$key" ]; then hdr="Authorization: ApiKey $key"
    elif [ -n "$user$pass" ]; then hdr="Authorization: Basic $(printf '%s:%s' "$user" "$pass" | base64 | tr -d '\n')"; fi
    # The header goes in on stdin, so credentials are never on a command line of this machine.
    out=$(printf '%s\n' "$hdr" | "${KN[@]}" exec -i deploy/gatex -c gatex -- sh -c \
      'read -r h; if [ -n "$h" ]; then wget -S -q -T 8 -O - --header "$h" "$1/_cluster/health"; else wget -S -q -T 8 -O - "$1/_cluster/health"; fi' \
      sh "$url" 2>&1 || true)
    # wget's "HTTP/1.1 200 OK" may follow the JSON body on the same line (no trailing newline)
    code=$(printf '%s\n' "$out" | grep -oE 'HTTP/[0-9.]+ [0-9]{3}' | head -1 | sed 's/.* //' || true)
    nodes=$(printf '%s' "$out" | tr -d ' \n' | sed -n 's/.*"number_of_data_nodes":\([0-9]*\).*/\1/p')
    health=$(printf '%s' "$out" | tr -d ' \n' | sed -n 's/.*"status":"\([a-z]*\)".*/\1/p')
    case "$code" in
      200)
        echo "  $url -> reachable, status ${health:-?}, ${nodes:-?} data node(s)"
        if ! has_kv ${RL}_ES_NUMBER_OF_REPLICAS && [ -n "$nodes" ]; then
          if [ "$nodes" -ge 2 ]; then r=1; else r=0; fi
          echo "  index replicas: $r (automatic; ES_REPLICAS overrides)"
          set_kv ${RL}_ES_NUMBER_OF_REPLICAS "$r"
        fi ;;
      401) es_fail "$url asks for credentials, or the ones given are wrong: set ES_USERNAME and ES_PASSWORD (or ES_API_KEY)" ;;
      403)
        warn "$url answers but these credentials may not read the cluster health; the number of data nodes is unknown"
        has_kv ${RL}_ES_NUMBER_OF_REPLICAS || es_fail "set ES_REPLICAS yourself: 0 for a one-node Elasticsearch, 1 otherwise" ;;
      "") es_fail "$url does not answer from inside the cluster (address, port, network policy, or https with a self-signed certificate: ES_TLS_SKIP_VERIFY=true)" ;;
      *) es_fail "$url answered HTTP $code to /_cluster/health; is it Elasticsearch?" ;;
    esac
  fi
fi

# ---------------------------------------------------------------- 4. what changes
json_str() { local s=$1; s=${s//\\/\\\\}; s=${s//\"/\\\"}; s=${s//$'\t'/\\t}; printf '"%s"' "$s"; }
CM_PATCH=""; SEC_PATCH=""; SEC_RM=""; CHANGES=0
add_patch() { # var key json-value
  if [ -z "${!1}" ]; then printf -v "$1" '%s:%s' "$(json_str "$2")" "$3"
  else printf -v "$1" '%s,%s:%s' "${!1}" "$(json_str "$2")" "$3"; fi
}
show() { printf '  %-44s %s\n' "$1" "$2"; }
mask() { if [ -z "$1" ]; then echo "(empty)"; else echo "****"; fi; }

step "Changes"
if [ "$CUR_IMAGE" != "$IMAGE" ]; then show image "$CUR_IMAGE -> $IMAGE"; IMAGE_CHANGE=1
else show image "$CUR_IMAGE (unchanged)"; IMAGE_CHANGE=0; fi
for i in "${!KEYS[@]}"; do
  k=${KEYS[$i]}; v=${VALS[$i]}
  if is_secret "$k"; then
    if [[ $SEC_KEYS == *" $k "* ]]; then old=$(sec_get "$k"); [ "$old" != "$v" ] || continue; was=$(mask "$old")
    else was="(not set)"; fi
    show "$k [secret]" "$was -> $(mask "$v")"; add_patch SEC_PATCH "$k" "$(json_str "$v")"
  else
    if [[ $CM_KEYS == *" $k "* ]]; then old=$(cm_get "$k"); [ "$old" != "$v" ] || continue; was=$old
    else was="(not set)"; fi
    show "$k" "$was -> $v"; add_patch CM_PATCH "$k" "$(json_str "$v")"
  fi
  CHANGES=$((CHANGES+1))
done
for k in $UNSET; do
  if [[ $CM_KEYS == *" $k "* ]]; then show "$k" "remove"; add_patch CM_PATCH "$k" null; CHANGES=$((CHANGES+1)); fi
  if [[ $SEC_KEYS == *" $k "* ]]; then show "$k [secret]" "remove"; add_patch SEC_RM "$k" null; CHANGES=$((CHANGES+1)); fi
done
[ "$CHANGES" -gt 0 ] || show settings "(no change)"
show "request log after this run" "$([ "$RL_ON" = 1 ] && echo "on -> $(eff ${RL}_ES_URL)" || echo off)"
SPEC_CHANGE=0
if [ "$CUR_SPEC" != "$WANT_SPEC" ]; then
  SPEC_CHANGE=1
  read -r cg cp _ <<< "$CUR_SPEC"
  show "pod spec (graceful shutdown)" "terminationGracePeriodSeconds ${cg:-?} -> $GRACE, readiness ${cp:-?} -> /ready"
fi
STOP_FIRST=0
if [ "$IMAGE_CHANGE" = 1 ] && [ -n "$PENDING_SF" ]; then
  STOP_FIRST=1
  show "STOP FIRST (downtime)" "迁移 $PENDING_SF 之后旧版本无法工作：先停掉全部 $REPLICAS 个旧 Pod（进行中的请求有 $STOP_GRACE 秒收尾，之后断开），再启动新版本"
  show "" "从停旧 Pod 到第一个新 Pod 就绪，GateX 不可用（通常 1～3 分钟）"
  show "" "回退要用升级前的备份恢复，不能 rollout undo"
elif [ "${CUR_GRACE:-0}" -ge "$GRACE" ]; then
  show "rolling update" "旧 Pod 会等进行中的流式请求结束，最长 $STOP_MIN 分钟"
else
  # The pods replaced now run the previous version: they stop the old way (in-flight streams are cut).
  show "rolling update" "这次替换的旧 Pod 还是旧版本，按旧方式停止（进行中的流式请求会断）；之后的升级，旧 Pod 会等进行中的流式请求结束，最长 $STOP_MIN 分钟"
fi

if [ "$IMAGE_CHANGE" = 0 ] && [ "$CHANGES" = 0 ] && [ "$SPEC_CHANGE" = 0 ]; then echo; echo "Nothing to do."; exit 0; fi
if [ "${DRY_RUN:-}" = 1 ]; then echo; echo "DRY_RUN=1: nothing changed."; exit 0; fi
if [ "${YES:-}" != 1 ]; then
  echo
  read -r -p "Apply these changes to $CTX? [y/N] " ans
  [ "$ans" = y ] || [ "$ans" = Y ] || { echo "aborted"; exit 1; }
fi

# ---------------------------------------------------------------- 5. image push (optional), backup
if [ "$IMAGE_CHANGE" = 1 ] && [ "${PUSH:-}" = 1 ]; then
  step "Push $IMAGE"
  if command -v sha256sum >/dev/null; then (cd "$D" && sha256sum -c SHA256SUMS)
  else (cd "$D" && shasum -a 256 -c SHA256SUMS); fi
  loaded=$(docker load -i "$D"/images/gatex-*-linux-amd64.tar.gz | sed -n 's/^Loaded image: //p' | head -1)
  [ -n "$loaded" ] || die "docker load did not report an image"
  docker tag "$loaded" "$IMAGE"
  docker push "$IMAGE"
fi
DUMP=""
# A kubectl exec stream can break part way (API server timeouts) and still exit 0, so nothing that crossed it
# is trusted unchecked. The dump is written and read back in full inside the pod, then copied out and compared
# by size and sha256. pg_restore -l alone is no check: the table list sits at the start of the archive and
# reads fine from a truncated file.
pg_sh() { "${KN[@]}" exec gatex-postgres-0 -c postgres -- sh -c "$@"; }
sha256_of() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}
if [ "$IMAGE_CHANGE" = 1 ]; then
  step "Back up PostgreSQL (the new version migrates the database; migrations only go forward)"
  mkdir -p "$BACKUP_DIR"
  DUMP="$BACKUP_DIR/gatex-$SAFE_CTX-$STAMP.dump"
  PF=/var/lib/postgresql/data/gatex-upgrade-$STAMP.dump   # on the data volume, outside PGDATA
  # Only when the volume keeps 2 GiB free even if the dump were as large as the database, so PostgreSQL
  # itself never runs out of room; otherwise the dump is streamed out as before and checked afterwards.
  r=$(pg_sh '
    set -e; f=$1
    size=$(psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT pg_database_size(current_database())")
    avail_kb=$(df -Pk "${f%/*}" | awk "NR==2{print \$4}")
    if [ "$avail_kb" -lt $((size / 1024 + 2097152)) ]; then echo "NOSPACE $size $avail_kb"; exit 0; fi
    umask 077
    pg_dump -U "$POSTGRES_USER" -Fc -f "$f" "$POSTGRES_DB"
    pg_restore -f /dev/null "$f"
    n=$(pg_restore -l "$f" | grep -c " TABLE DATA " || true)
    echo "DUMP_OK $n $(wc -c < "$f") $(sha256sum "$f" | cut -d" " -f1)"' sh "$PF" | tail -n 1) \
    || { pg_sh 'rm -f "$1"' sh "$PF" || true; die "backup inside gatex-postgres-0 failed (see above)"; }
  case "$r" in
    DUMP_OK\ *)
      read -r _ n psize psum <<< "$r"
      ok=""
      for try in 1 2 3; do
        ( umask 077; "${KN[@]}" exec gatex-postgres-0 -c postgres -- cat "$PF" > "$DUMP" ) || true
        if [ "$(wc -c < "$DUMP" | tr -d ' ')" = "$psize" ] && [ "$(sha256_of "$DUMP")" = "$psum" ]; then ok=1; break; fi
        warn "copy $try of the backup arrived incomplete ($(wc -c < "$DUMP" | tr -d ' ') of $psize bytes), retrying"
      done
      pg_sh 'rm -f "$1"' sh "$PF" || warn "could not remove $PF in gatex-postgres-0: remove it by hand"
      [ -n "$ok" ] || { mv -f "$DUMP" "$DUMP.incomplete"; die "backup did not copy out whole after 3 tries: $DUMP.incomplete (not usable)"; }
      ;;
    NOSPACE\ *)
      read -r _ dbsize avail_kb <<< "$r"
      warn "the PostgreSQL volume has $((avail_kb >> 10)) MiB free for a database of $((dbsize >> 20)) MiB: streaming the dump out instead"
      ( umask 077; pg_sh 'pg_dump -U "$POSTGRES_USER" -Fc "$POSTGRES_DB"' > "$DUMP" ) \
        || { mv -f "$DUMP" "$DUMP.incomplete"; die "pg_dump failed: $DUMP.incomplete (not usable)"; }
      [ -s "$DUMP" ] || die "backup is empty: $DUMP"
      # read the whole file back; a truncated archive fails here (no RESTORE_OK)
      v=$("${KN[@]}" exec -i gatex-postgres-0 -c postgres -- sh -c 'pg_restore -f /dev/null && echo RESTORE_OK' < "$DUMP" | tail -n 1 || true)
      [ "$v" = RESTORE_OK ] || { mv -f "$DUMP" "$DUMP.incomplete"; die "backup does not read back in full (truncated?): $DUMP.incomplete (not usable)"; }
      # table count from the table list at the start of the archive; send only that part
      n=$(head -c 8388608 "$DUMP" | "${KN[@]}" exec -i gatex-postgres-0 -c postgres -- pg_restore -l 2>/dev/null | grep -c ' TABLE DATA ' || true)
      ;;
    *)
      pg_sh 'rm -f "$1"' sh "$PF" || true
      die "backup inside gatex-postgres-0 did not finish: ${r:-no answer}" ;;
  esac
  [ "${n:-0}" -gt 0 ] || die "backup has no table data: $DUMP"
  echo "  $DUMP ($(du -h "$DUMP" | cut -f1), $n tables, read back in full)"
fi

# ---------------------------------------------------------------- 6. settings
if [ -n "$CM_PATCH$SEC_PATCH$SEC_RM" ]; then step "Write settings"; fi
if [ -n "$CM_PATCH" ]; then "${KN[@]}" patch configmap gatex-config --type merge -p "{\"data\":{$CM_PATCH}}"; fi
if [ -n "$SEC_PATCH" ]; then "${KN[@]}" patch secret gatex-secrets --type merge -p "{\"stringData\":{$SEC_PATCH}}"; fi
if [ -n "$SEC_RM" ]; then "${KN[@]}" patch secret gatex-secrets --type merge -p "{\"data\":{$SEC_RM}}"; fi

# ---------------------------------------------------------------- 7. roll
START=$(date -u +%Y-%m-%dT%H:%M:%SZ)
DB_START=$(psql_q "SELECT now()")   # the database's own clock, for "migrations applied by this upgrade"
# Image and graceful-shutdown pod spec in one patch: one revision, so `rollout undo` takes both back together.
ROLL_PATCH="{\"spec\":{\"template\":{\"spec\":{\"terminationGracePeriodSeconds\":$GRACE,\"containers\":[{\"name\":\"gatex\",\"image\":$(json_str "$IMAGE"),\"readinessProbe\":$READY_PROBE}]}}}}"
# After a stop-first upgrade the old version cannot run on the database: going back is the backup.
restore_help() {
  cat <<EOF
  Go back (old version + the database as it was before this upgrade; what the new version wrote is lost):
    kubectl -n $NS scale deployment/gatex --replicas=0
    while kubectl -n $NS get pods -l app=gatex -o name | grep -q .; do sleep 3; done
    kubectl -n $NS exec -i gatex-postgres-0 -c postgres -- sh -c 'dropdb -U "\$POSTGRES_USER" "\$POSTGRES_DB" && createdb -U "\$POSTGRES_USER" "\$POSTGRES_DB" && pg_restore -U "\$POSTGRES_USER" -d "\$POSTGRES_DB" --exit-on-error' < ${DUMP:-<backup>}
    kubectl -n $NS rollout undo deployment/gatex
    kubectl -n $NS scale deployment/gatex --replicas=$REPLICAS
EOF
}
if [ "$IMAGE_CHANGE" = 1 ] && [ "$STOP_FIRST" = 1 ]; then
  step "Stop every old pod ($STOP_GRACE s to finish), then start $IMAGE"
  DOWN_AT=$(date +%s)
  "${KN[@]}" scale deployment/gatex --replicas=0
  # Scaling down gives each pod its full grace period (minutes, waiting for streams); here it gets STOP_GRACE.
  "${KN[@]}" delete pods -l app=gatex --grace-period="$STOP_GRACE" --wait=false >/dev/null 2>&1 || true
  # (Not `kubectl wait --for=delete -l`: it fails when the pods are already gone.)
  gone_by=$(( $(date +%s) + STOP_GRACE + 120 ))
  while "${KN[@]}" get pods -l app=gatex -o name | grep -q .; do
    [ "$(date +%s)" -lt "$gone_by" ] || { "${KN[@]}" get pods -l app=gatex -o wide
      die "old pods did not stop; nothing else changed. Start them again: kubectl -n $NS scale deployment/gatex --replicas=$REPLICAS"; }
    sleep 2
  done
  echo "  old pods stopped after $(( $(date +%s) - DOWN_AT )) s; GateX is down until a new pod is ready"
  "${KN[@]}" annotate deployment/gatex kubernetes.io/change-cause="upgrade.sh $STAMP: $CUR_IMAGE -> $IMAGE (stop first)" --overwrite >/dev/null
  "${KN[@]}" patch deployment gatex --type strategic -p "$ROLL_PATCH"
  "${KN[@]}" scale deployment/gatex --replicas="$REPLICAS"
elif [ "$IMAGE_CHANGE" = 1 ]; then
  step "Roll out $IMAGE (one pod at a time)"
  "${KN[@]}" annotate deployment/gatex kubernetes.io/change-cause="upgrade.sh $STAMP: $CUR_IMAGE -> $IMAGE" --overwrite >/dev/null
  "${KN[@]}" patch deployment gatex --type strategic -p "$ROLL_PATCH"
elif [ "$SPEC_CHANGE" = 1 ]; then
  step "Restart the pods for the new settings and pod spec (one at a time)"
  "${KN[@]}" annotate deployment/gatex kubernetes.io/change-cause="upgrade.sh $STAMP: settings, pod spec" --overwrite >/dev/null
  "${KN[@]}" patch deployment gatex --type strategic -p "$ROLL_PATCH"
else
  step "Restart the pods for the new settings (one at a time)"
  "${KN[@]}" annotate deployment/gatex kubernetes.io/change-cause="upgrade.sh $STAMP: settings" --overwrite >/dev/null
  "${KN[@]}" rollout restart deployment/gatex
fi
echo "$STAMP $CTX image=$CUR_IMAGE->$IMAGE settings=$CHANGES spec=$SPEC_CHANGE backup=${DUMP:-none}" >> "$D/upgrade-history.log"
if [ "$STOP_FIRST" = 0 ] && [ "${CUR_GRACE:-0}" -ge "$GRACE" ]; then
  echo "  旧 Pod 会等进行中的流式请求结束，最长 $STOP_MIN 分钟；它先摘掉流量，新 Pod 就绪后才替换下一个。"
fi

terminating() { # names of gatex pods that are stopping
  "${KN[@]}" get pods -l app=gatex -o go-template='{{range .items}}{{if .metadata.deletionTimestamp}}{{.metadata.name}} {{end}}{{end}}'
}
progress() {
  local s; s=$("${KN[@]}" get deployment gatex -o jsonpath='{.status.updatedReplicas} {.status.availableReplicas}')
  read -r upd avail <<< "$s"
  printf '  %s  new pods %s/%s, available %s, stopping: %s\n' "$(date +%H:%M:%S)" "${upd:-0}" "$REPLICAS" "${avail:-0}" "$(terminating | wc -w | tr -d ' ')"
}
# Each pod waits for its old one to stop (at most GRACE) when its node has no room for two, then starts.
ROLL_TIMEOUT=$(( REPLICAS * (GRACE + 300) ))
deadline=$(( $(date +%s) + ROLL_TIMEOUT )); last=0; noted=0; rolled=0
while :; do
  if "${KN[@]}" rollout status deployment/gatex --timeout=1s >/dev/null 2>&1; then rolled=1; break; fi
  if [ "$IMAGE_CHANGE" = 1 ]; then
    # An image nobody has uploaded yet would keep one node out of service for the whole timeout.
    reasons=$("${KN[@]}" get pods -l app=gatex -o jsonpath='{range .items[*]}{.status.containerStatuses[*].state.waiting.reason}{" "}{.status.initContainerStatuses[*].state.waiting.reason}{" "}{end}')
    case "$reasons" in
      *ErrImagePull*|*ImagePullBackOff*|*InvalidImageName*)
        if [ "$STOP_FIRST" = 1 ]; then
          # Safe only while no new pod has migrated the database.
          ran_sf=$(psql_q "SELECT count(*) FROM schema_migrations WHERE filename IN ($(printf "'%s'," $PENDING_SF | sed 's/,$//'))" || echo "?")
          if [ "$ran_sf" != 0 ]; then
            "${KN[@]}" get pods -l app=gatex -o wide
            restore_help >&2
            die "some nodes cannot pull $IMAGE, and a new pod has already migrated the database: the old version cannot run on it. Upload the image to every node, or go back with the backup as above."
          fi
        fi
        "${KN[@]}" rollout undo deployment/gatex
        die "the cluster cannot pull $IMAGE (not uploaded yet, wrong name, or a private Harbor project without imagePullSecrets). Rolled back to $CUR_IMAGE; settings written above stay." ;;
    esac
  fi
  if [ "$noted" = 0 ] && "${KN[@]}" get pods -l app=gatex -o jsonpath='{range .items[*]}{.status.conditions[?(@.type=="PodScheduled")].reason}{" "}{end}' | grep -q Unschedulable; then
    echo "  新 Pod 在等旧 Pod 退出：所在节点放不下第二个 GateX Pod，旧 Pod 处理完进行中的请求退出后它自动启动（每个 Pod 多等最长 $STOP_MIN 分钟）。"
    noted=1
  fi
  now=$(date +%s)
  if [ $((now - last)) -ge 30 ]; then progress; last=$now; fi
  [ "$now" -lt "$deadline" ] || break
  sleep 3
done
if [ "$rolled" = 1 ]; then
  # Stopping pods are not counted by the Deployment: the rollout is done while they finish their requests.
  old=$(terminating)
  if [ -n "$old" ]; then
    echo "  new pods ready; waiting for the old pods to finish their in-flight requests (at most $STOP_MIN min): $old"
    wait_until=$(( $(date +%s) + GRACE + 60 )); last=$(date +%s)
    while [ -n "$(terminating)" ] && [ "$(date +%s)" -lt "$wait_until" ]; do
      if [ $(( $(date +%s) - last )) -ge 30 ]; then progress; last=$(date +%s); fi
      sleep 3
    done
    [ -z "$(terminating)" ] || warn "old pods still stopping after $((GRACE + 60)) s: $(terminating)"
  fi
fi
if [ "$rolled" = 1 ] && [ "$STOP_FIRST" = 1 ]; then
  echo "  GateX was down for about $(( $(date +%s) - DOWN_AT )) s (all new pods ready now)"
fi
if [ "$rolled" != 1 ] && [ "$STOP_FIRST" = 1 ]; then
  "${KN[@]}" get pods -l app=gatex -o wide
  echo >&2
  echo "ERROR: the new version did not start. Look: kubectl -n $NS describe pod -l app=gatex ; kubectl -n $NS logs -l app=gatex --prefix --tail=200" >&2
  restore_help >&2
  exit 1
fi
if [ "$rolled" != 1 ]; then
  "${KN[@]}" get pods -l app=gatex -o wide
  cat >&2 <<EOF

ERROR: the rollout did not finish; pods not yet replaced keep running the old version.
  Look:    kubectl -n $NS describe pod -l app=gatex ; kubectl -n $NS logs -l app=gatex --prefix --tail=200
  Go back: kubectl -n $NS rollout undo deployment/gatex
           (the old version runs on the migrated database; settings written above stay)
  Backup:  ${DUMP:-none}
EOF
  exit 1
fi

# The optional access-log export (gatex-logsink.yaml) runs the same image: it follows the gateway.
if [ "$IMAGE_CHANGE" = 1 ] && "${KN[@]}" get deployment gatex-logsink >/dev/null 2>&1; then
  step "Update the access-log export (gatex-logsink) to $IMAGE"
  "${KN[@]}" set image deployment/gatex-logsink logsink="$IMAGE"
fi

# ---------------------------------------------------------------- 8. check
step "Check"
"${KN[@]}" get pods -l app=gatex -o custom-columns='POD:.metadata.name,NODE:.spec.nodeName,IMAGE:.spec.containers[0].image,READY:.status.containerStatuses[0].ready,RESTARTS:.status.containerStatuses[0].restartCount'
printf 'health: '; "${KN[@]}" exec deploy/gatex -c gatex -- wget -q -T 5 -O - http://127.0.0.1:8080/health; echo
printf 'ready:  '; "${KN[@]}" exec deploy/gatex -c gatex -- wget -q -T 5 -O - http://127.0.0.1:8080/ready; echo
FAIL=0
if [ "$IMAGE_CHANGE" = 1 ]; then
  ran=$(psql_q "SELECT string_agg(filename, ' ' ORDER BY filename) FROM schema_migrations WHERE applied_at >= timestamptz '$DB_START'")
  echo "migrations applied by this upgrade: ${ran:-none}"
  if [ -n "$MIGRATIONS" ]; then
    total=$(echo $MIGRATIONS | wc -w | tr -d ' ')
    list=$(printf "'%s'," $MIGRATIONS); list=${list%,}
    n=$(psql_q "SELECT count(*) FROM schema_migrations WHERE filename IN ($list)")
    echo "migrations added in this release present: $n of $total"
    [ "$n" = "$total" ] || FAIL=1
  fi
fi
echo "request log per pod (want: $([ "$RL_ON" = 1 ] && echo on || echo off)):"
for p in $("${KN[@]}" get pods -l app=gatex -o go-template='{{range .items}}{{if not .metadata.deletionTimestamp}}{{.metadata.name}} {{end}}{{end}}'); do
  logs=$("${KN[@]}" logs "$p" -c gatex --since-time="$START" 2>/dev/null || true)
  if grep -q 'gatex: request log enabled' <<<"$logs"; then rl=on
  elif grep -q 'request log is enabled but misconfigured' <<<"$logs"; then rl=MISCONFIGURED
  else rl=off; fi
  printf '  %-34s %s\n' "$p" "$rl"
  if { [ "$RL_ON" = 1 ] && [ "$rl" != on ]; } || { [ "$RL_ON" = 0 ] && [ "$rl" != off ]; }; then FAIL=1; fi
done
if [ "$FAIL" = 1 ]; then
  die "the rollout finished but a check above is wrong: kubectl -n $NS logs -l app=gatex --prefix --tail=300 | grep -iE 'error|misconfigured|reqlog'"
fi
step "Done${DUMP:+. Backup: $DUMP}"
if [ "$STOP_FIRST" = 1 ]; then restore_help
else echo "Go back if needed: kubectl -n $NS rollout undo deployment/gatex"; fi
