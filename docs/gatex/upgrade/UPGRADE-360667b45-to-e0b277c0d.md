# GateX 升级文档：360667b45 → e0b277c0d

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-e0b277c0d` 里的 `gatex-k8s-e0b277c0d-amd64.tar.gz`（arm64 集群用 `gatex-k8s-e0b277c0d-arm64.tar.gz`）。

还在跑 `d667a7c19` 的现场，看 [`UPGRADE-d667a7c19-to-e0b277c0d.md`](UPGRADE-d667a7c19-to-e0b277c0d.md)。

这一版的改动：

- **API Key 允许带点（`.`）**：手动填写的 Key 和从 Higress 迁入的 Key 都可以带点。
- **「Higress 迁移」默认关闭**：要用的现场在 `upgrade.env` 里打开。
- **自动暂停调度不超过 5 分钟**：上游出错时系统自动暂停账号或模型，最长 5 分钟，以前可能是 30 分钟甚至几小时。

现场要做的事：

1. 上传镜像（第 1 节）。
2. **还要做 Higress 迁移的现场**：在 `upgrade.env` 里加一行 `GATEX_HIGRESS_IMPORT_ENABLED=true`，不加的话升级后这个菜单会消失（第 2 节）。
3. 用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。
4. 有因为带点而迁不了的 Higress Key 的现场：升级后重新点一次「抽取」（第 3 节）。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-e0b277c0d-linux-amd64.tar.gz
docker tag gatex:e0b277c0d harbor.cloud.com/token-next/gatex:e0b277c0d
docker push harbor.cloud.com/token-next/gatex:e0b277c0d
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
# 还要做 Higress 迁移的现场：编辑 upgrade.env，加一行 GATEX_HIGRESS_IMPORT_ENABLED=true
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：里面写着旧镜像，脚本会提示 `Nothing to do.` 就退出。上次自己加的行（比如 `ES_URL`）抄到新文件里就行。

`DRY_RUN` 应该列出：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:360667b45 -> harbor.cloud.com/token-next/gatex:e0b277c0d
  GATEX_HIGRESS_IMPORT_ENABLED                 (not set) -> true
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

没打开 Higress 迁移的现场，第二行是 `settings  (no change)`。已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟。

检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0032_cap_auto_pause_5m.sql
migrations added in this release present: 1 of 1
```

打开了 Higress 迁移的现场，确认每个 Pod 都有一行 `gatex.higress_import: enabled`：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep higress_import
```

## 3. 迁移带点的 Higress Key（要用的现场）

1. 平台管理员刷新页面，进入「系统 → Higress 迁移」，点「抽取」。
2. 之前标记为「Key 格式不符」、只是因为带点的 Key，这个标记会消失。没有其他问题的自动变成「待同步」；还有其他问题的仍在「待处理」。
3. 处理完点「同步」。

已经迁移、设为不迁移、失败、或人工改过的 Key，重新抽取不会改动。

## 4. 行为变化

- **Key 的格式**：16 至 128 位，字母、数字、`_`、`-`、`.`。以前带点会被拒绝。已有的 Key 不受影响。
- **「Higress 迁移」**：默认没有菜单，接口返回 404。已经迁进来的成员、Key 和授权不受影响，暂存数据保留。
- **自动暂停调度**：上游返回 404 模型不存在、限流、过载、鉴权失败等时，账号或模型最多暂停 5 分钟就会再试。上游长时间故障时，重试会比以前频繁。管理员自己设的调度阈值、余额不足的暂停不受这个上限影响。

`/v1` 接口、反向代理和调用方都不用改。

## 5. 数据库迁移

- `gatex_0032_cap_auto_pause_5m.sql`：把升级前还剩 5 分钟以上的自动暂停缩短到 5 分钟。会更新上游 `accounts` 表里的暂停时间，并写 `scheduler_outbox` 通知调度刷新；不改表结构，可以重复执行。

`360667b45` 可以直接跑在迁移后的库上。

## 6. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后：

- 已经建好的带点的 Key 照常能用（旧版本只在新建时检查格式），但不能再新建带点的 Key。
- 「Higress 迁移」菜单恢复显示。回退后**不要再点「抽取」和「同步」**：还没迁的带点的 Key 会重新标成格式不符，或同步失败。
- 自动暂停恢复为旧的时长。

只有数据本身出了问题时才用备份恢复。这样会丢掉备份之后的数据（包括备份之后迁入的成员和 Key）：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:360667b45
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 7. 本次新增功能

- API Key 可以带点，从其他网关迁来的带点的 Key 不用换。
- 「Higress 迁移」可以用配置打开或收起。
- 上游短暂出错后，账号和模型最多 5 分钟恢复调度。

## 8. 没验证过的地方

- 带点的 Key 的建立和按值查找在集成测试里跑过，没有在真实网关上用带点的 Key 调用过。现场迁完先拿一个试一次。
- 前置代理或 WAF 如果对 Key 的格式有限制，要自己确认放行带点的 Key。
- 自动暂停缩短到 5 分钟，没有在真实上游长时间故障时观察过。
