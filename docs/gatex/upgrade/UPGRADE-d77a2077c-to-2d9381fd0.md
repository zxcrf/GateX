# GateX 升级文档：d77a2077c → 2d9381fd0

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-2d9381fd0` 里的 `gatex-k8s-2d9381fd0-amd64.tar.gz`。

这一版主要是看板和管理功能：用量排行（可导出 CSV）、单个用户的延迟与输入输出分布、已下架模型可以删除、建 Key 时可以手动填 Key 值。有一个数据库迁移（只改触发器，不改表结构）。发布包里的脚本和配置模板和 d77a2077c 一样，也没有新开关。现场要做的事：

1. 上传镜像（第 1 节）
2. **用新发布包里的模板重新生成 `upgrade.env`**，再执行 `./upgrade.sh`（第 2 节）
3. 升级后确认小模型固定入口还开着（第 2 节最后）
4. 有脚本调过 `/gatex/admin/dashboard/users-ranking` 的，改用新的排行接口（第 3 节）

还停在 9ccd079f1 的现场，先看 `UPGRADE-9ccd079f1-to-d77a2077c.md` 里的现场操作（新开关「只有 system 时补空 user 消息」），然后可以直接升到 2d9381fd0，不用先装 d77a2077c。`upgrade.sh` 会把中间的迁移补上（d77a2077c 没有迁移）。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-2d9381fd0-linux-amd64.tar.gz
docker tag gatex:2d9381fd0 harbor.cloud.com/token-next/gatex:2d9381fd0
docker push harbor.cloud.com/token-next/gatex:2d9381fd0
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：上次的文件里写着旧镜像，脚本会认为镜像没变，提示 `Nothing to do.` 就退出。上次自己加的行（比如 ES 地址）抄到新的 `upgrade.env` 里就行。`GATEX_FIXED_PASSTHROUGH_ENABLED=true` 已经存在 ConfigMap `gatex-config` 里，不用再写。

`DRY_RUN` 列出的变化应该只有镜像这一项：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:d77a2077c -> harbor.cloud.com/token-next/gatex:2d9381fd0
  settings                                     (no change)
  request log after this run                   off
```

已经开了请求体日志的现场，最后一行显示 `on -> <ES 地址>`。

脚本流程和上一版一样（对比 → 问 `[y/N]` → 备份数据库 → 逐个替换 Pod → 检查）。这一版有一个新迁移，检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0025_delete_delisted_models.sql
migrations added in this release present: 1 of 1
```

从 9ccd079f1 直接升上来的现场也是这两行（d77a2077c 没有迁移）。

Pod 是逐个替换的，升级期间服务不中断；但所有 `/v1` 请求只走 GateX、前面没有回落的现场，建议挑流量低的时候做。

**升级后确认小模型固定入口还开着**（打开过的现场）。脚本不检查这一项：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep fixed_passthrough
```

每个 Pod 应该有一行 `gatex.fixed_passthrough: enabled`，`routes` 是 16。

## 3. 行为变化

- **旧排行接口删除**：`GET /gatex/admin/dashboard/users-ranking` 返回 404，管理后台早已改用 `GET /gatex/admin/dashboard/ranking`。只有自己写脚本调过旧接口的才受影响。sub2api 原有的 `/api/v1/admin/dashboard/users-ranking` 不变。
- **TPM 计入缓存**：仪表盘的 TPM 现在和其他 Token 数一样，输入含缓存命中与缓存写入，数值会比上一版大。限流用的 TPM 口径没变。
- **图表配色**：仪表盘、运维监控上的每个指标固定一种颜色（比如 TTFT 在所有图上同一种橙色），P90 等变体用虚线。只是显示变化。
- **Key 长度上限**：手动填写的 Key 超过 128 个字符时返回 400 `API_KEY_TOO_LONG`，上一版这里是 500。

反向代理和调用方都不用改。

## 4. 数据库迁移

- `gatex_0025_delete_delisted_models.sql`：
  - 改写触发器函数 `gatex_model_version_frozen`：已冻结的模型版本只能随它的模型一起删除。
  - 新增触发器 `gatex_models_delete_guard`：已发布、或者发布/下架还没执行完的模型不能删除。

只改触发器，不改表结构，不动数据，执行很快。d77a2077c 可以直接跑在迁移后的库上（旧版本只按自己知道的迁移文件核对，多出来的这一条不影响启动）。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后：

- 用量排行的 CSV 导出、延迟分位切换（P50–P99）、用户的「用户体验」区块、模型目录里的删除按钮、建 Key 时的「手动填写」都会消失。
- 新迁移留在库里，旧版本照常运行；旧版本仍然只能删除从未发布过的草稿模型。
- 升级期间删掉的模型不会恢复。

只有数据本身出了问题时才用备份恢复，这样会丢掉备份之后的数据：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:d77a2077c
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 6. 本次新增功能

- **用量排行**（平台「仪表盘」和团队「仪表盘」）：按用户或按 API Key 列出时间窗内的请求数、Token、费用、缓存命中率、首 Token、TPOT 和最近使用时间。零用量的也列出，可以按任意列排序、搜索、按有无用量筛选。
  - 「延迟分位」可以在 P50、P75、P90、P95、P99 之间切换，默认 P90。
  - 列设置里可以加 ISL、Prefill ISL、OSL（平均每个请求的输入、需要 Prefill 的输入、输出 Token）。
  - 「导出 CSV」一次最多导出 5,000 行，按当前排序，包含所有分位和样本数。
- **用户体验**（平台仪表盘点进某个用户）：这个用户自己请求的 TTFT、TPOT、输出速率、请求耗时（平均和 P50–P99），以及输入输出长度分布。还有按「模型 / 上游账号」拆开的表现和成功率。跟随页面上的 API Key 筛选，最多看 31 天。
- **删除已下架的模型**（模型目录）：已经下架完成的模型可以彻底删除，它的版本、来源、映射和成员授权一起删掉，模型编码和映射名可以重新使用。还在发布中或下架没完成的模型不能删。
- **手动填写 Key 值**（API 密钥 → 新建）：「密钥」可以选「自动生成」或「手动填写」。手动填写 16–128 位的英文字母、数字、`_`、`-`，用于把调用方已经在用的 Key 迁进 GateX。
- **修复**：两个管理员同时关闭、打开同一个 Key 时，Key 可能处在关闭状态却没有锁，成员能自己再打开。现在两边按顺序执行，不会再出现。
- **依赖安全升级**：`gorilla/websocket`、`dompurify`、`vue-i18n` 升到修复版本。

其余改动是测试、CI 和文档，不影响现场。

## 7. 验证情况

- **升级路径**：发布流水线在 kind 上先装 d77a2077c 的发布包，再用这一版的 `upgrade.sh` 升级，迁移 `gatex_0025` 执行成功。没有在 kind 上测 9ccd079f1 直接升到这一版。
- **新功能**：在本地和 CI 的集成测试里验证过，包括 Postgres 16 上的触发器和并发锁测试。**没有在现场数据量下测过**用量排行导出 5,000 行和「用户体验」区块的响应时间；数据多的现场，第一次打开时留意一下速度。
