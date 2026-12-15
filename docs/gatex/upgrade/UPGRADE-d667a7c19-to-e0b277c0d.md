# GateX 升级文档：d667a7c19 → e0b277c0d（跨版本）

适用于**还在跑 d667a7c19** 的现场：镜像来自 `harbor.cloud.com/token-next`，命名空间 `gatex`。
发布包：GitHub Release `gatex-e0b277c0d` 里的 `gatex-k8s-e0b277c0d-amd64.tar.gz`（arm64 集群用 `gatex-k8s-e0b277c0d-arm64.tar.gz`）。

一次直接升到 `e0b277c0d`，不用先装中间版本，`upgrade.sh` 会把中间的 7 个迁移按顺序补上。

跨过的版本（逐版说明见同目录的文档）：

| 版本 | 主要内容 | 逐版文档 |
|---|---|---|
| c40376d76 | 订阅计费、峰谷定价、金额显示改为 ¥、备份更严格 | `UPGRADE-d667a7c19-to-c40376d76.md` |
| 3b5cae2e9 | 优雅停机、调度策略、资源队列、模型名严格区分大小写 | `UPGRADE-c40376d76-to-3b5cae2e9.md` |
| 360667b45 | 订阅套餐、资源队列改进 | `UPGRADE-3b5cae2e9-to-360667b45.md` |
| e0b277c0d | Key 允许带点、Higress 迁移默认关闭、自动暂停不超过 5 分钟 | `UPGRADE-360667b45-to-e0b277c0d.md` |

现场要做的事：

1. **升级前先确认调用方用的模型名大小写和 GateX 一致**，不一致的调用升级后返回 404（第 1 节）。
2. **挑没人用或流量低的时候升级**：这一次会打断进行中的流式请求（第 3 节）。
3. 上传镜像（第 2 节）。
4. **还要做 Higress 迁移的现场**：在 `upgrade.env` 里加一行 `GATEX_HIGRESS_IMPORT_ENABLED=true`，不加的话升级后这个菜单会消失（第 3 节）。
5. 用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 3 节）。
6. 升级后重新「抽取」，迁移带点的 Key（第 4 节）。

升级前，「Higress 迁移」页面上正在跑的「同步」要等它结束。

## 1. 升级前确认：模型名大小写

从 `3b5cae2e9` 起，调用时的模型名要和模型目录里的编码**大小写完全一致**，以前不区分。例如目录里是 `qwen36-27b`，调用方写 `Qwen36-27B`，升级后会得到 404。

从 Higress 迁来的调用方可能各写各的，升级前和客户确认一遍。有写法不同的，让调用方改成和目录一致。

## 2. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-e0b277c0d-linux-amd64.tar.gz
docker tag gatex:e0b277c0d harbor.cloud.com/token-next/gatex:e0b277c0d
docker push harbor.cloud.com/token-next/gatex:e0b277c0d
```

## 3. 升级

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
  image                                        harbor.cloud.com/token-next/gatex:d667a7c19 -> harbor.cloud.com/token-next/gatex:e0b277c0d
  GATEX_HIGRESS_IMPORT_ENABLED                 (not set) -> true
  request log after this run                   off
  pod spec (graceful shutdown)                 terminationGracePeriodSeconds 30 -> 660, readiness /health -> /ready
  rolling update                               这次替换的旧 Pod 还是旧版本，按旧方式停止（进行中的流式请求会断）；之后的升级，旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

没打开 Higress 迁移的现场，第二行是 `settings  (no change)`。已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。

- 直接用 `kubectl set env` 加在 Deployment 上的环境变量会保留。
- 备份比以前慢：整份备份会读回来核对，不完整就停下、不换镜像，查清后重新执行 `./upgrade.sh`。

检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0027_rate_policy_schedules.sql gatex_0028_subscription_group.sql gatex_0029_routing_and_catalog_sources.sql gatex_0030_qos_queues.sql gatex_0031_qos_relax_max_wait.sql gatex_0031_subscription_plans.sql gatex_0032_cap_auto_pause_5m.sql
migrations added in this release present: 1 of 1
```

第二行只核对本版新增的迁移（`gatex_0032`），所以是 `1 of 1`；第一行要有 7 个。

打开了 Higress 迁移的现场，确认每个 Pod 都有一行 `gatex.higress_import: enabled`：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep higress_import
```

升级后，拿一个已经迁好的 Key 调一次，确认能通。

## 4. 迁移带点的 Higress Key（要用的现场）

1. 平台管理员刷新页面，进入「系统 → Higress 迁移」，点「抽取」。
2. 之前标记为「Key 格式不符」、只是因为带点的 Key，这个标记会消失。没有其他问题的自动变成「待同步」；还有其他问题的仍在「待处理」。
3. 处理完点「同步」，再拿一个带点的 Key 调一次。

已经迁移、设为不迁移、失败、或人工改过的 Key，重新抽取不会改动。

## 5. 行为变化

- **模型名区分大小写**：见第 1 节。
- **金额显示**：控制台里 $ 改为 ¥，数值不换算。
- **Key 的格式**：16 至 128 位，字母、数字、`_`、`-`、`.`。已有的 Key 不受影响。
- **自动暂停调度**：上游出错时，账号或模型最多暂停 5 分钟就会再试。管理员自己设的调度阈值、余额不足的暂停不受这个上限影响。
- **Pod 停止方式**：从下一次升级起，旧 Pod 会等进行中的请求结束再退出，每个最长 11 分钟。
- **页面**：「路由策略」拆成「资源队列」和「调度策略」；「模型目录」的来源分成主力和兜底；API 密钥的「分组」改叫「计费方式」；调用明细的输出速率不再算首字等待。
- **并发排队**默认关闭，不打开就和以前一样。

反向代理不用改；建议把健康检查改成 `/ready`，见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节。

## 6. 数据库迁移

| 迁移 | 内容 |
|---|---|
| `gatex_0027_rate_policy_schedules.sql` | 限流策略表加两列 |
| `gatex_0028_subscription_group.sql` | 公共网关表加一列，重建触发器 |
| `gatex_0029_routing_and_catalog_sources.sql` | 新建调度策略、跨模型降级表；供应商、来源、模型表加列 |
| `gatex_0030_qos_queues.sql` | 新建资源队列相关的表；用户表加 VIP 列 |
| `gatex_0031_qos_relax_max_wait.sql` | 放宽排队等待秒数的限制 |
| `gatex_0031_subscription_plans.sql` | 新建套餐和换套餐记录表 |
| `gatex_0032_cap_auto_pause_5m.sql` | 把还剩 5 分钟以上的自动暂停缩短到 5 分钟（更新上游 `accounts` 表的暂停时间，写 `scheduler_outbox`） |

除 `gatex_0032` 外都只动 GateX 自己的表。`d667a7c19` 可以直接跑在迁移后的库上。

## 7. 回退

刚升级完、还没用过新功能时，直接：

```sh
kubectl -n gatex rollout undo deployment/gatex
```

用过下面的功能的，回退前先处理，步骤见括号里文档的「回退」一节：

- 订阅计费或峰谷定价（`UPGRADE-d667a7c19-to-c40376d76.md`）
- 同模型兜底或并发排队（`UPGRADE-c40376d76-to-3b5cae2e9.md`）
- 「标准」以外的套餐（`UPGRADE-3b5cae2e9-to-360667b45.md`）

回退之后：

- 已经建好的带点的 Key 照常能用（旧版本只在新建时检查格式），但不能再新建带点的 Key。
- **不要再点「抽取」和「同步」**：还没迁的带点的 Key 会重新标成格式不符，或同步失败。

回退要退镜像和 pod spec 两样，所以用 `rollout undo`，不要用 `IMAGE=<旧镜像> ./upgrade.sh`。被替换的是新版本的 Pod，每个最长等 11 分钟。

只有数据本身出了问题时才用备份恢复。这样会丢掉备份之后的数据（包括备份之后迁入的成员和 Key）：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex rollout undo deployment/gatex
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 8. 没验证过的地方

- **d667a7c19 直接升到 e0b277c0d 没有实测过**。流水线在 kind 上只测相邻两版。第 3 节的预期输出是按脚本逻辑推出来的，以现场实际为准。
- 带点的 Key 的建立和按值查找在集成测试里跑过，没有在真实网关上用带点的 Key 调用过。
- 前置代理或 WAF 如果对 Key 的格式有限制，要自己确认放行带点的 Key。
