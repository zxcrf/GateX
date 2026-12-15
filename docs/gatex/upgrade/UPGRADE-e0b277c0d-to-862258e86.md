# GateX 升级文档：e0b277c0d → 862258e86

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-862258e86` 里的 `gatex-k8s-862258e86-amd64.tar.gz`（arm64 集群用 `gatex-k8s-862258e86-arm64.tar.gz`）。

还在跑 `360667b45` 的现场，先看 [`UPGRADE-360667b45-to-e0b277c0d.md`](UPGRADE-360667b45-to-e0b277c0d.md) 里的「现场要做的事」和「回退」，然后可以直接升到 `862258e86`，`upgrade.sh` 会把中间的迁移按顺序补上。

这一版的改动：

- **调用明细能看到「客户端中断」**：流式请求输出到一半调用方断开时，这条调用仍按完整用量计费，状态码也是 200。现在调用明细会标出「中断」，详情和导出里有「客户端中断」，团队和全平台列表都能按它筛选。不再依赖请求体日志（Elasticsearch）。
- **资源队列的计费倍率（演示）**：队列可以选 0.5x 经济、1.0x 标准、1.5x 高优，**只保存和展示，扣费不读它**。队列编码可以写成 `Tier 1` 这样的标准写法。
- **FinOps 演示页**：平台管理员多一个菜单「用量与计费 → FinOps」，数据是写在前端的固定演示数据。

现场要做的事：

1. 上传镜像（第 1 节）。
2. 只升级，`upgrade.env` 除镜像外不用改。用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_HIGRESS_IMPORT_ENABLED=true`）抄到新文件里。
3. 留意数据库多出来的写入：没开请求体日志的现场，升级后每次网关调用都会往 `gatex_response_ids` 写一行（第 3 节）。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-862258e86-linux-amd64.tar.gz
docker tag gatex:862258e86 harbor.cloud.com/token-next/gatex:862258e86
docker push harbor.cloud.com/token-next/gatex:862258e86
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
# 上次 upgrade.env 里自己加的行抄过来
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：里面写着旧镜像，脚本会提示 `Nothing to do.` 就退出。

`DRY_RUN` 应该列出：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:e0b277c0d -> harbor.cloud.com/token-next/gatex:862258e86
  settings                                     (no change)
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`；抄了 `GATEX_HIGRESS_IMPORT_ENABLED=true` 的现场，`settings` 一行不变（这个键上次已经写进去了）。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟。

检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0033_qos_billing_multiplier.sql gatex_0033_response_client_aborted.sql gatex_0034_qos_queue_code_case.sql gatex_0034_response_ids_aborted_index_notx.sql
migrations added in this release present: 4 of 4
```

两个 0033、两个 0034 编号相同但文件名不同，是两次改动各自加的。迁移按完整文件名记录和执行，四个都会执行，互不影响。

升级后可以确认中断记录在写入（几分钟后执行）：

```sh
kubectl -n gatex exec gatex-postgres-0 -c postgres -- sh -c '
  psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "
    SELECT count(*) AS rows, count(*) FILTER (WHERE client_aborted) AS aborted, max(created_at) AS last,
           pg_size_pretty(pg_total_relation_size('"'"'gatex_response_ids'"'"')) AS size
      FROM gatex_response_ids;
  "
'
```

预期 `rows` 随调用增长，`last` 在一两分钟以内。

## 3. 行为变化

- **`gatex_response_ids` 每次调用写一行**：
  - 以前只有开了请求体日志才写；没开的现场这张表是空的。升级后不论开没开，每次网关调用都写一行（每 500 条批量写），记录响应 ID、状态码和是否中断。
  - 每行有主键；数据库装了 `pg_trgm` 时，`response_id` 上还有一个三元组索引。按每行连索引几百字节估算，每天的调用次数乘以这个数，就是每天新增的大小。上线一天后用第 2 节的命令实测。
  - 清理跟随 `usage_logs`：比最早一条 `usage_logs` 还早一天的行会被删掉。`usage_logs` 不清理，这张表也一直增长。
  - 上线前的调用不回填。没开请求体日志的现场，这些调用的「中断」一栏为空。
- **「客户端中断」的口径**：请求的连接被取消，或者向调用方写数据失败，就记为中断，和请求体日志里原有的 `client_aborted` 同一口径。调用方收完最后一个字节、网关还没处理完就断开，也会记成中断。中断的调用照常按用量计费。
- **调用明细**：状态码列下标「中断」（悬停有说明）；详情里的「客户端中断」改为读记录本身，不再需要请求正文；导出 CSV 多一列「客户端中断」（是 / 否 / 空）。团队和全平台列表的「更多筛选」多一项「客户端中断」；没有记录的调用（上线前的、WebSocket 的）在「是」「否」两边都不出现。
- **资源队列**：
  - 列表多一列「计费倍率」，现有队列都是 1.0x。倍率**不参与扣费**，网关的扣费链路和 QoS 运行时都不读它。
  - 队列编码保留大小写、允许单个空格（如 `Tier 1`），判重不区分大小写。编码只是标签，Redis 键和 Key 绑定都用队列 id，不受影响。预设模板的编码规则不变。
- **FinOps**：「用量与计费」下多一个菜单「FinOps」，只有平台管理员能看到。页面上的服务器数量、账单、GPU 利用率都是演示数据，页面上标有「演示数据」，不读集群的任何真实数据。

`/v1` 接口、返回码、计费方式都没有变化，前置代理和调用方不用改。

## 4. 数据库迁移

- `gatex_0033_qos_billing_multiplier.sql`：`gatex_qos_queues` 加 `billing_multiplier`（默认 1.00，CHECK 只允许 0.50 / 1.00 / 1.50），存量队列为 1.0x。
- `gatex_0033_response_client_aborted.sql`：`gatex_response_ids` 加可空列 `client_aborted`。只改表定义，不重写表。
- `gatex_0034_qos_queue_code_case.sql`：放宽 `gatex_qos_queues.code` 的 CHECK（字母开头，2–64 位字母、数字、空格、`_`、`-`，没有首尾和连续空格），唯一索引 `gatex_qos_queues_code_uidx` 改成 `lower(code)`。存量编码都是小写，不会冲突。
- `gatex_0034_response_ids_aborted_index_notx.sql`：部分索引 `idx_gatex_response_ids_aborted (created_at) WHERE client_aborted`，用 `CREATE INDEX CONCURRENTLY` 在事务外建，不阻塞写入。没建完的话下次启动会先删掉无效索引再重建。

前三个设了 `lock_timeout = 5s`。四个都只动 GateX 自己的表，可以重复执行。开了请求体日志、`gatex_response_ids` 已经很大的现场，最后一个索引要扫一遍全表，期间不阻塞写入。

`e0b277c0d` 可以直接跑在迁移后的库上。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后：

- 没开请求体日志的现场，`gatex_response_ids` 停止写入，已写的行保留；调用明细里看不到「中断」，也没有「客户端中断」筛选。
- 「FinOps」菜单和「计费倍率」列消失，倍率值留在库里。
- 升级期间建过带大写或空格的队列编码（如 `Tier 1`）的现场：旧版本照常运行，但在页面上编辑这条队列时要求改成小写。

只有数据本身出了问题时才用备份恢复。这样会丢掉备份之后的数据：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:e0b277c0d
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 6. 本次新增功能

- 调用明细标出客户端中途断开的调用，能按它筛选和导出；不开 Elasticsearch 也能用。
- 资源队列可以设计费倍率（演示，只展示），队列编码可以用 `Tier 1` 这样的写法。
- 平台管理员的 FinOps 演示页：账单构成、GPU 利用率、优化建议和测算假设。

## 7. 没验证过的地方

- **写入量**：`gatex_response_ids` 每次调用写一行，只在测试库上跑过，没有在真实流量下看过写入压力和增长速度。上线后按第 2 节实测。
- **中断判定**：集成测试覆盖了「流到一半调用方离开 → 200 + 中断」，没有在接真实大模型上游、真实客户端断开时核对过。
- **计费倍率**只是演示，扣费链路没有接入，不要拿它对账。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，滚动期间节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
