# GateX 升级文档：d55dd9c70 → 74b3f0bad

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-74b3f0bad` 里的 `gatex-k8s-74b3f0bad-amd64.tar.gz`（arm64 集群用 `gatex-k8s-74b3f0bad-arm64.tar.gz`）。

还在跑更早版本的现场，先看中间每一份升级文档（如 [`UPGRADE-09bcddae4-to-d55dd9c70.md`](UPGRADE-09bcddae4-to-d55dd9c70.md)）里的「现场要做的事」和「回退」，然后可以直接升到 `74b3f0bad`，`upgrade.sh` 会把中间的迁移按顺序补上。

**这一版的升级要停机。** 迁移 `gatex_0032` 把网关账号表改了名（为和 AIStack 共用一个库做准备），旧版本在改过的库上无法鉴权和扣费，所以不能滚动升级：`upgrade.sh` 会先停掉全部旧 Pod，再启动新版本。CI 的 kind 集群上停机约 20 秒；现场取决于拉镜像和 Pod 启动的速度，一般 1～3 分钟。**回退要用升级前的备份恢复**，不能 `rollout undo`（第 5 节）。

这一版还带来：用量透视、模型广场与模型体验、任务抽样分类与 Key 应用名、请求体日志的主分片数配置，以及 Portal（GateX 与 AIStack 合一的界面）的基础。Portal 和合库只在和 AIStack 一起部署时用到，单独部署 GateX 的现场不需要做任何事。

现场要做的事：

1. 选一个可以停 1～3 分钟的时间，提前告知调用方。
2. 上传镜像（第 1 节）。
3. 用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_HIGRESS_IMPORT_ENABLED=true`）抄到新文件里。
4. 决定要不要任务抽样分类（第 3 节第 4 条）。**它默认打开，会调用模型、产生费用**；不要的现场在 `upgrade.env` 里加一行：

   ```
   GATEX_TASK_TAG_SAMPLE_RATE=0
   ```

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-74b3f0bad-linux-amd64.tar.gz
docker tag gatex:74b3f0bad harbor.cloud.com/token-next/gatex:74b3f0bad
docker push harbor.cloud.com/token-next/gatex:74b3f0bad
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
  image                                        harbor.cloud.com/token-next/gatex:d55dd9c70 -> harbor.cloud.com/token-next/gatex:74b3f0bad
  settings                                     (no change)
  request log after this run                   off
  STOP FIRST (downtime)                        迁移 gatex_0032_gateway_tables.sql 之后旧版本无法工作：先停掉全部 3 个旧 Pod（进行中的请求有 30 秒收尾，之后断开），再启动新版本
                                               从停旧 Pod 到第一个新 Pod 就绪，GateX 不可用（通常 1～3 分钟）
                                               回退要用升级前的备份恢复，不能 rollout undo
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`；加了 `GATEX_TASK_TAG_SAMPLE_RATE=0` 的，`settings` 下列出这一项。副本数不是 3 的现场，「3 个旧 Pod」换成实际的数。

**停机从哪一刻开始**：脚本先在线备份数据库（不停机），然后停旧 Pod。旧 Pod 给 30 秒处理进行中的请求，超过的（主要是长的流式请求）会被断开；想多给一些时间，在 `upgrade.env` 里加 `STOP_GRACE=<秒数>`，停机时间会相应变长。新 Pod 启动时跑迁移，13 个迁移在一般大小的库上几秒内完成（改表名只改目录）。脚本最后会打印实际停了多久：

```
  old pods stopped after 13 s; GateX is down until a new pod is ready
  GateX was down for about 22 s (all new pods ready now)
```

检查阶段应该显示：

```
migrations added in this release present: 13 of 13
```

**镜像没传到每个节点**：脚本会发现拉不到镜像。还没有新 Pod 跑过迁移时，它自己退回旧版本；已经有新 Pod 迁移过库时，它停下并打印用备份恢复的命令（第 5 节）——这时先把镜像传好，通常再执行一次 `./upgrade.sh` 即可。

升级后确认：用平时的 Key 调一次 `/v1`；管理员登录后能打开「用量与计费 → 用量透视」。

## 3. 行为变化

1. **升级方式**：见上。以后的版本只要不再改表名，仍是滚动升级。
2. **新路径 `/portal`**：GateX 在 `/portal` 下提供 Portal 页面（GateX 与 AIStack 合一的界面）。没有接 AIStack 时它只显示 GateX 的菜单，登录方式不变。前置代理把所有路径都转给 GateX 的现场，这个路径会对外可见；不想暴露的，在前置代理上挡掉 `/portal`。原来的 `/gatex` 页面和 `/v1` 接口不变。
3. **菜单**：
   - 「模型目录」改名「模型广场」，平台管理员也能看到（看发布出来的模型和调用示例）；平台管理员原来的「模型目录」管理页改名「模型管理」。
   - 新增「模型体验」：在页面上直接试用模型（对话、图片、向量、重排），要选一个自己的 API Key，费用照常记在这个 Key 上。
   - 新增「用量与计费 → 用量透视」（团队管理员、平台管理员）：按模型、团队、用户、API Key 逐层下钻用量和费用，带上一周期对比，可导出 CSV。团队按调用人**当前**所在的团队归类。
   - 页面标题旁多了一个说明图标。
4. **任务抽样分类（默认开）**：在上一版「任务类型打标」的基础上，按请求号抽取 0.25% 的调用（每分钟最多 60 次），在应答发出之后，把它的开头若干字交给一个模型分类，结果用来估算每类任务和每个应用的分布（仪表盘「任务类型」卡片的「按应用」表）。
   - **费用**：分类直接调用模型地址，不经过网关，不计入被抽样调用方的账单；用 `gatex.task_tag.llm.*` 配的模型，没有配就用「用量审计」的模型和密钥，费用记在那个密钥的服务商账户上。两者都没有配时不调用、不记录。
   - 发给模型的文本只在内存里，不落库；队列满、超过速率、超时时直接放弃，不影响请求本身。
   - 关闭：`GATEX_TASK_TAG_SAMPLE_RATE=0`（第 2 节的 `upgrade.env`）；也可以在「系统设置 → 任务打标」里调抽样比例和模型。
5. **Key 应用名**：「API 密钥」页可以给每个 Key 填一个应用名；客户端发来的 `X-AIStack-Title` / `X-Title`、`HTTP-Referer` / `Referer` 头也会记成应用（Referer 只记协议和主机）。
6. **请求体日志**：
   - 新配置 `GATEX_REQUEST_LOG_ES_NUMBER_OF_SHARDS`（`upgrade.env` 里写 `ES_SHARDS=`，1～64）：每月索引的主分片数。不设时和以前一样（ES 默认 1）。只对设置之后新建的索引（下个月的）生效。日志量大（每月几百 GB 以上）的现场按「每月总量 ÷ 30～50 GB」估，取数据节点数的整数倍。
   - 新配置 `GATEX_REQUEST_LOG_REQUEST_HEADERS`、`GATEX_REQUEST_LOG_REQUEST_HEADER_PREFIXES`（默认 `x-stainless-`）：记哪些请求头；含 key、token、secret、auth、cookie、password、credential、session 的头无论怎么配都不记。
   - 新配置 `GATEX_REQUEST_LOG_BODY_SCOPE`：默认 `all`，和以前一样；设为 `sampled` 时只存被抽中请求的正文。
7. **调用追踪**：网关默认把**异常**请求（出错、被拦截等）在各处理阶段的摘要写进新表 `gatex_call_traces`，供按请求排查，默认保留 7 天，每 15 分钟清理一次；不保存请求和应答正文。
8. 「调用明细 → 全平台」和「错误请求 → 全平台」的「套餐」「分组」筛选显示套餐名，不再显示上游分组名。

`/v1` 接口、返回码、计费方式都没有变化，前置代理（`/v1`、`/gatex`）和调用方不用改。

## 4. 数据库迁移

| 迁移 | 内容 |
|---|---|
| `gatex_0032_gateway_tables.sql` | `users` → `gatex_gateway_users`、`audit_logs` → `gatex_audit_logs`（只改名，索引、外键随之改名）。**旧版本不能跑在之后的库上** |
| `gatex_0033_shared_identity.sql` | 人、团队、成员关系改存到与 AIStack 同形的表 `users`、`teams`、`team_memberships`（这里的 `users` 是登录身份，网关账号在 `gatex_gateway_users`），原来的 `gatex_users`、`gatex_teams`、`gatex_members` 变成它们上面的可写视图；现有数据搬过去 |
| `gatex_0034_shared_audit.sql` | 与 AIStack 同形的审计表 `audit_logs`，`gatex_audit_logs` 的记录复制进去后删掉该表 |
| `gatex_0034_portal_menu_items.sql` | Portal 菜单表 `portal_menu_items` 及初始菜单 |
| `gatex_0035_split_model_plaza_menu.sql`、`gatex_0036_add_playground_menu.sql`、`gatex_0039_portal_menu_billing_additions.sql`、`gatex_0040_portal_menu_usage_pivot.sql`、`gatex_0041_portal_menu_aistack_feat.sql` | Portal 菜单的增改 |
| `gatex_0036_api_key_apps.sql` | 新表 `gatex_api_key_apps`（Key 应用名） |
| `gatex_0037_call_traces.sql` | 新表 `gatex_call_traces`（调用追踪，第 3 节第 7 条） |
| `gatex_0037_response_app_declared.sql` | `gatex_response_ids` 加可空列 `app_title`、`app_referer`（只改表定义，不重写表） |
| `gatex_0038_task_samples.sql` | 新表 `gatex_task_samples`（抽样分类结果） |

都设了 `lock_timeout`，只动 GateX 自己的库。`gatex_0033`、`gatex_0034_shared_audit` 会复制现有的人、团队、成员关系和审计记录，审计记录多的库会多花一些时间（在停机时间里）；其余只建表、加列或改目录。

`d55dd9c70` **不能**跑在迁移后的库上：它还按旧表名 `users` 读写网关账号。

## 5. 回退

升级前 `upgrade.sh` 做的备份就是回退的依据，路径在输出的最后一段（`Backup: …/backups/gatex-<集群>-<时间>.dump`）。回退会**丢掉升级之后的所有写入**（用量、扣费、新建的 Key），所以发现问题要尽早决定。

`upgrade.sh` 结束时（成功或失败）会打印下面五条命令，备份路径和副本数已经填好，按顺序执行：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
while kubectl -n gatex get pods -l app=gatex -o name | grep -q .; do sleep 3; done
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- sh -c 'dropdb -U "$POSTGRES_USER" "$POSTGRES_DB" && createdb -U "$POSTGRES_USER" "$POSTGRES_DB" && pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --exit-on-error' < <备份文件>
kubectl -n gatex rollout undo deployment/gatex
kubectl -n gatex scale deployment/gatex --replicas=<原副本数>
```

回退期间 GateX 不可用，时长约等于恢复备份的时间。回退后是 `harbor.cloud.com/token-next/gatex:d55dd9c70` 跑在升级前的库上；以后再升级，`upgrade.sh` 仍会走停机升级。

## 6. 本次新增功能

- **用量透视**：按模型、团队、用户、API Key 任一维度看用量和费用，点一行就以它为条件继续往下看，和上一周期比较名次和环比，可导出。
- **模型广场与模型体验**：所有人都能看到可调用的模型和调用示例，并在页面上直接试用。
- **任务抽样分类与应用归属**：在规则打标之外，用抽样调用模型估算各类任务的真实分布；可以按应用（Key 应用名或客户端声明）查看。
- **请求体日志**：可设主分片数；可配置记录哪些请求头；可选只存被抽中请求的正文。
- **升级工具**：遇到旧版本无法兼容的迁移时，`upgrade.sh` 自动改为停机升级，并给出用备份回退的命令。
- **Portal 的基础**：共用身份表、Portal 页面和可在「菜单管理」里维护的菜单，为与 AIStack 合并部署做准备（合库另有文档 `docs/gatex/shared-database-plan.md`）。

## 7. 没验证过的地方

- 停机时长只在 CI 的 kind 单节点集群上测过（约 20 秒）；多节点、镜像要从 Harbor 拉的现场会更长，以脚本最后打印的为准。
- 回退命令在 kind 上原样执行过（恢复旧库、旧版本能登录）；大库的 `pg_restore` 耗时没测过。
- 任务抽样分类没有在真实模型上跑过：分类要求模型支持 `response_format: json_schema`，不支持时每次都记为失败、不写结果，不影响请求。
- 用量透视在大的 `usage_logs` 上的查询耗时没有单独测过；它和其他仪表盘查询一样受查询超时限制，页大小 ≤100 时有 30 秒缓存。
- 主分片数只在单元测试和 kind 的单节点 ES 上验证过模板内容。
