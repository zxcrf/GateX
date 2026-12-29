# GateX 升级文档：e0b277c0d → cf11267dc

适用于**单独部署 GateX**（没有和 AIStack 合库）、现在跑 `harbor.cloud.com/token-next/gatex:e0b277c0d` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-cf11267dc` 里的 `gatex-k8s-cf11267dc-amd64.tar.gz`（arm64 集群用 `gatex-k8s-cf11267dc-arm64.tar.gz`）。

这份文档把中间五个版本（`862258e86`、`09bcddae4`、`d55dd9c70`、`74b3f0bad`、`ebf2cd293`）合在一起，一次升到 `cf11267dc`。中间版本不用装，`upgrade.sh` 会把 18 个迁移按顺序补上。各版本的细节见同目录下每一份 `UPGRADE-*.md`。

**这次升级要停机，回退要用备份恢复。** 中间的迁移 `gatex_0032` 改了网关账号表的名字，`e0b277c0d` 在改过的库上无法鉴权和扣费，所以不能滚动升级：`upgrade.sh` 会先在线备份数据库，再停掉全部旧 Pod，然后启动新版本。一般停 1～3 分钟。回退不能 `rollout undo`，要用升级前的备份恢复（第 5 节）。

现场要做的事：

1. 选一个可以停 1～3 分钟的时间，提前告知调用方。
2. **决定要不要任务抽样分类**（第 3 节第 4 条）。它默认打开，会调用模型、产生费用。不要的现场在 `upgrade.env` 里加：

   ```
   GATEX_TASK_TAG_SAMPLE_RATE=0
   ```

3. 上传镜像（第 1 节）。
4. 用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_HIGRESS_IMPORT_ENABLED=true`）抄到新文件里。
5. 前置代理把所有路径都转给 GateX 的，决定要不要挡掉新路径 `/portal`（第 3 节第 2 条）。
6. 要导出访问日志文件（`AGENT_INFER_*.jsonl`）的现场，升级后按发布包 `README.md` 第 3.1 节部署 `gatex-logsink.yaml`（第 3 节第 9 条）。不需要的不用管。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-cf11267dc-linux-amd64.tar.gz
docker tag gatex:cf11267dc harbor.cloud.com/token-next/gatex:cf11267dc
docker push harbor.cloud.com/token-next/gatex:cf11267dc
```

**镜像要能被每个节点拉到。** 停机升级时，如果某个节点拉不到镜像：还没有新 Pod 跑过迁移时，脚本自己退回 `e0b277c0d`；已经有新 Pod 迁移过库时，脚本停下并打印用备份恢复的命令。这时先把镜像传好，通常再执行一次 `./upgrade.sh` 就行。

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
# 上次 upgrade.env 里自己加的行抄过来；不要任务抽样分类的，加 GATEX_TASK_TAG_SAMPLE_RATE=0
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：里面写着旧镜像，脚本会提示 `Nothing to do.` 就退出。

`DRY_RUN` 应该列出：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:e0b277c0d -> harbor.cloud.com/token-next/gatex:cf11267dc
  settings                                     (no change)
  request log after this run                   off
  STOP FIRST (downtime)                        迁移 gatex_0032_gateway_tables.sql 之后旧版本无法工作：先停掉全部 3 个旧 Pod（进行中的请求有 30 秒收尾，之后断开），再启动新版本
                                               从停旧 Pod 到第一个新 Pod 就绪，GateX 不可用（通常 1～3 分钟）
                                               回退要用升级前的备份恢复，不能 rollout undo
```

- 开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。
- 加了 `GATEX_TASK_TAG_SAMPLE_RATE=0` 的，`settings` 下列出这一项。
- 副本数不是 3 的，「3 个旧 Pod」换成实际的数。
- **没有 `STOP FIRST` 这几行就不要继续**：说明集群不在 `e0b277c0d`，或者库已经跑过 `gatex_0032`，先查清楚再升。

**停机从哪一刻开始**：脚本先在线备份数据库（不停机），然后停旧 Pod。旧 Pod 有 30 秒处理进行中的请求，超过的（主要是长的流式请求）会被断开；想多给时间，在 `upgrade.env` 里加 `STOP_GRACE=<秒数>`，停机时间相应变长。新 Pod 启动时跑 18 个迁移，大多只建表、加列或改名，几秒内完成。两个会让停机变长的：

- `gatex_0033_shared_identity`、`gatex_0034_shared_audit` 复制现有的人、团队、成员关系和审计记录，审计记录多时要多花一些时间。
- `gatex_0034_response_ids_aborted_index_notx` 要扫一遍 `gatex_response_ids` 建索引。`e0b277c0d` 只在开了请求体日志时写这张表，开得久、表很大的现场会多停一会。升级前可以先看表的大小：

  ```sh
  kubectl -n gatex exec gatex-postgres-0 -c postgres -- sh -c \
    'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT pg_size_pretty(pg_total_relation_size('"'"'gatex_response_ids'"'"'))"'
  ```

脚本最后会打印实际停了多久：

```
  old pods stopped after 13 s; GateX is down until a new pod is ready
  GateX was down for about 22 s (all new pods ready now)
```

检查阶段应该显示（一行，这里按文件名换行）：

```
migrations applied by this upgrade: gatex_0032_gateway_tables.sql gatex_0033_qos_billing_multiplier.sql
  gatex_0033_response_client_aborted.sql gatex_0033_shared_identity.sql gatex_0034_portal_menu_items.sql
  gatex_0034_qos_queue_code_case.sql gatex_0034_response_ids_aborted_index_notx.sql gatex_0034_shared_audit.sql
  gatex_0035_request_task_tags.sql gatex_0035_split_model_plaza_menu.sql gatex_0036_add_playground_menu.sql
  gatex_0036_api_key_apps.sql gatex_0037_call_traces.sql gatex_0037_response_app_declared.sql
  gatex_0038_task_samples.sql gatex_0039_portal_menu_billing_additions.sql gatex_0040_portal_menu_usage_pivot.sql
  gatex_0041_portal_menu_aistack_feat.sql
```

共 18 个。本版自己没有新迁移，所以不会出现 `migrations added in this release present` 一行。

**记下备份路径**：输出最后一段有 `Backup: …/backups/gatex-<集群>-<时间>.dump`，还有填好路径的回退命令，回退要用（第 5 节）。

升级后确认：

1. 用平时的 Key 调一次 `/v1`（流式和非流式各一次）。
2. 管理员登录 `/gatex`，能打开「用量与计费 → 用量透视」和「模型广场」。
3. 几分钟后确认调用记录和任务标签在写入：

   ```sh
   kubectl -n gatex exec gatex-postgres-0 -c postgres -- sh -c '
     psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "
       SELECT count(*) AS rows, count(*) FILTER (WHERE client_aborted) AS aborted,
              count(task_tag) AS tagged, max(created_at) AS last
         FROM gatex_response_ids WHERE created_at > now() - interval '"'"'1 hour'"'"';
     "
   '
   ```

   预期 `rows` 随调用增长、`tagged` 接近 `rows`、`last` 在一两分钟以内。Pod 日志里有一行 `gatex: task tagging`，带 `enabled=true` 和这次生效的 `sample_rate`（加了 `GATEX_TASK_TAG_SAMPLE_RATE=0` 的应为 0）。

## 3. 行为变化

1. **升级方式**：这次停机升级，见上。以后的版本只要不再改表名，仍是滚动升级。
2. **新路径 `/portal`**：GateX 在 `/portal` 下提供 Portal 页面（GateX 与 AIStack 合一的界面）。单独部署 GateX 时它只显示 GateX 的菜单，登录方式不变，不用配置。前置代理把所有路径都转给 GateX 的，这个路径会对外可见；不想暴露的，在前置代理上挡掉 `/portal`。原来的 `/gatex` 页面和 `/v1` 接口不变。
3. **每次调用都写 `gatex_response_ids`**：以前只有开了请求体日志才写；升级后不论开没开，每次网关调用都写一行（每 500 条批量写），记录响应 ID、状态码、是否中断和任务标签。按每行连索引几百字节估算，每天的调用次数乘以这个数，就是每天新增的大小。清理跟随 `usage_logs`（比最早一条 `usage_logs` 早一天的行被删掉）。
4. **任务类型打标与抽样分类**：
   - **规则打标（默认开）**：每次调用结束后，按接口类型、客户端、工具名和最新一条用户消息里的关键词打上任务类型（如「编程 · 调试排错」），不调用模型、不保存正文。关掉：`upgrade.env` 加 `GATEX_TASK_TAG_ENABLED=false`。
   - **抽样分类（默认开，会产生费用）**：按请求号抽 0.25% 的调用（每分钟最多 60 次），在应答发出后把开头若干字交给一个模型分类，用来估算每类任务和每个应用的分布。分类直接调用模型地址，不经过网关，不计入调用方账单；用 `gatex.task_tag.llm.*` 配的模型，没配就用「用量审计」的模型和密钥，费用记在那个密钥的服务商账户上；两者都没配时不调用。发给模型的文本只在内存里，不落库。关掉：`GATEX_TASK_TAG_SAMPLE_RATE=0`，或者在「系统设置 → 任务打标」里调比例和模型。
5. **菜单**：
   - 「模型目录」改名「模型广场」，所有人都能看到发布出来的模型和调用示例；平台管理员原来的「模型目录」管理页改名「模型管理」。
   - 新增「模型体验」：在页面上直接试用模型（对话、图片、向量、重排），要选一个自己的 API Key，费用照常记在这个 Key 上。
   - 新增「用量与计费 → 用量透视」（团队管理员、平台管理员）：按模型、团队、用户、API Key 逐层下钻，带上一周期对比，可导出 CSV。
   - 新增「用量与计费 → 套餐订购」（平台管理员）：订购关系和套餐管理的独立页面；原来「账单 & 充值 → 全平台 → 订阅」不变。
   - 新增「用量与计费 → FinOps」（平台管理员）：**演示数据**，页面上标有「演示数据」，不读集群的真实数据。
   - 仪表盘 · 全平台多一张「任务类型」卡片（平台管理员）：各类任务的费用，可下钻到模型、用户、团队和应用。团队按调用人**当前**所在团队归类。
6. **调用明细**：
   - 标出「客户端中断」（流式输出到一半调用方断开）：状态码列下标「中断」，详情和导出 CSV 多一列，团队和全平台列表可以按它筛选。中断的调用照常按用量计费。升级前的调用这一栏为空。
   - 全平台的「更多筛选」多一项「缓存命中率」（0–100%）。
   - 全平台调用明细和错误请求的「套餐」「分组」筛选显示套餐名，不再显示上游分组名。
7. **资源队列**：多一列「计费倍率」（0.5x / 1.0x / 1.5x），现有队列都是 1.0x。**只保存和展示，扣费不读它**。队列编码可以写成 `Tier 1` 这样（保留大小写、允许单个空格，判重不区分大小写）。
8. **API Key 应用名**：「API 密钥」页可以给每个 Key 填一个应用名；调用方发来的 `X-AIStack-Title` / `X-Title`、`HTTP-Referer` / `Referer` 头也会记成应用（Referer 只记协议和主机）。
9. **请求体日志**（只对开了的现场）：
   - 新配置 `ES_SHARDS=`（1～64，`upgrade.env`）：每月索引的主分片数，只对设置之后新建的索引生效；日志量大的现场按「每月总量 ÷ 30～50 GB」估，取数据节点数的整数倍。
   - 可配置记录哪些请求头（`GATEX_REQUEST_LOG_REQUEST_HEADERS`、`GATEX_REQUEST_LOG_REQUEST_HEADER_PREFIXES`，默认 `x-stainless-`）；含 key、token、secret、auth、cookie、password、credential、session 的头无论怎么配都不记。
   - `GATEX_REQUEST_LOG_BODY_SCOPE=sampled` 时只存被抽中请求的正文；默认 `all`，和以前一样。
   - 每条多记 `host`、`scheme`、`client_ip`、`client_first_write_ms`（首字延迟）。下个月新建的索引才能按它们搜索。
   - **可选组件 `gatex-logsink`**（默认不部署）：从请求体日志按小时导出 `AGENT_INFER_yyyyMMddHH.jsonl` 到指定节点的指定目录，格式和现场原有文件一致（带 `_index`/`_id`/`_score`/`_source`，Key 明文）。北京时间，`HH` 是这一小时的结束点；写入中带 `.tmp`，小时结束 2 分钟后改成正式名；401、404 不导出；节点停机期间数据留在 ES，恢复后从断点续导。部署前要定节点名、输出目录和目录属主的 uid/gid，详见发布包 `README.md` 第 3.1 节和 `gatex-logsink.yaml` 里的注释。
10. **调用追踪**：异常请求（出错、被拦截等）在各处理阶段的摘要写进新表 `gatex_call_traces`，供按请求排查，默认保留 7 天，每 15 分钟清理一次；不保存请求和应答正文。
11. **对话重排（默认关）**：平台管理员可以在「系统设置 → 对话重排」里打开，把 `/v1/chat/completions` 请求里工具参数的 JSON 键序统一，提高上游 Prompt Cache 命中率。三档：关闭 / 指定 API Key / 全部开启。只改转发给上游的请求体，调用明细和日志里记的仍是原文。建议先对几个调用量大的 Key 试用。

`/v1` 接口、返回码、计费方式都没有变化，前置代理（`/v1`、`/gatex`）和调用方不用改。

## 4. 数据库迁移

| 迁移 | 内容 |
|---|---|
| `gatex_0032_gateway_tables.sql` | `users` → `gatex_gateway_users`、`audit_logs` → `gatex_audit_logs`（只改名）。**`e0b277c0d` 不能跑在之后的库上** |
| `gatex_0033_shared_identity.sql` | 人、团队、成员关系改存到 `users`、`teams`、`team_memberships`（这里的 `users` 是登录身份），原来的 `gatex_users`、`gatex_teams`、`gatex_members` 变成它们上面的可写视图；现有数据搬过去 |
| `gatex_0034_shared_audit.sql` | 新审计表 `audit_logs`，`gatex_audit_logs` 的记录复制进去后删掉该表 |
| `gatex_0033_qos_billing_multiplier.sql` | `gatex_qos_queues` 加 `billing_multiplier`（默认 1.00） |
| `gatex_0034_qos_queue_code_case.sql` | 放宽队列编码的约束，唯一索引改成不区分大小写 |
| `gatex_0033_response_client_aborted.sql` | `gatex_response_ids` 加可空列 `client_aborted` |
| `gatex_0034_response_ids_aborted_index_notx.sql` | 部分索引 `idx_gatex_response_ids_aborted`，`CREATE INDEX CONCURRENTLY` 在事务外建 |
| `gatex_0035_request_task_tags.sql` | `gatex_response_ids` 加任务标签的可空列 |
| `gatex_0037_response_app_declared.sql` | `gatex_response_ids` 加可空列 `app_title`、`app_referer` |
| `gatex_0036_api_key_apps.sql` | 新表 `gatex_api_key_apps`（Key 应用名） |
| `gatex_0037_call_traces.sql` | 新表 `gatex_call_traces`（调用追踪） |
| `gatex_0038_task_samples.sql` | 新表 `gatex_task_samples`（抽样分类结果） |
| `gatex_0034_portal_menu_items.sql`、`gatex_0035_split_model_plaza_menu.sql`、`gatex_0036_add_playground_menu.sql`、`gatex_0039_portal_menu_billing_additions.sql`、`gatex_0040_portal_menu_usage_pivot.sql`、`gatex_0041_portal_menu_aistack_feat.sql` | Portal 菜单表 `portal_menu_items` 及其初始内容和增改。单独部署 GateX 时 AIStack 的菜单项不显示 |

都设了 `lock_timeout`，只动 GateX 自己的库，可以重复执行。表里按文件名排序执行。

## 5. 回退

升级前 `upgrade.sh` 做的备份就是回退的依据。回退会**丢掉升级之后的所有写入**（用量、扣费、新建的 Key），所以发现问题要尽早决定。

`upgrade.sh` 结束时（成功或失败）会打印下面五条命令，备份路径和副本数已经填好，按顺序执行：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
while kubectl -n gatex get pods -l app=gatex -o name | grep -q .; do sleep 3; done
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- sh -c 'dropdb -U "$POSTGRES_USER" "$POSTGRES_DB" && createdb -U "$POSTGRES_USER" "$POSTGRES_DB" && pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --exit-on-error' < <备份文件>
kubectl -n gatex rollout undo deployment/gatex
kubectl -n gatex scale deployment/gatex --replicas=<原副本数>
```

回退期间 GateX 不可用，时长约等于恢复备份的时间。回退后是 `harbor.cloud.com/token-next/gatex:e0b277c0d` 跑在升级前的库上；以后再升级，`upgrade.sh` 仍会走停机升级。

部署过 `gatex-logsink` 的，回退前先删掉它（`kubectl -n gatex delete -f gatex-logsink.yaml`），`e0b277c0d` 的镜像里没有它。输出目录里的文件和断点文件保留。

## 6. 本次新增功能

- **用量透视**：按模型、团队、用户、API Key 任一维度看用量和费用，逐层下钻，和上一周期比较，可导出。
- **模型广场与模型体验**：所有人都能看到可调用的模型和调用示例，并在页面上直接试用。
- **任务类型**：每次调用自动标注任务类型，仪表盘上看各类任务的花费、模型、用户、团队和应用；抽样调用模型估算真实分布。
- **调用明细**：标出客户端中途断开的调用；全平台可按缓存命中率筛选。
- **套餐订购**独立页面；资源队列的计费倍率（演示）；FinOps 演示页。
- **对话重排**：提高多轮工具调用对话的上游 Prompt Cache 命中率，可只对部分 Key 打开。
- **请求体日志**：可设主分片数、可配置记录的请求头、可只存被抽中请求的正文；多记域名、协议、来源地址和首字延迟。
- **访问日志文件导出**（可选组件 `gatex-logsink`）：按现场原有格式每小时一个 `AGENT_INFER_*.jsonl`。
- **调用追踪**：异常请求的处理过程可按请求排查。
- **升级工具**：遇到旧版本无法兼容的迁移时，`upgrade.sh` 自动改为停机升级，并给出用备份回退的命令。

## 7. 没验证过的地方

- **从 `e0b277c0d` 一次跳到 `cf11267dc` 没有单独演练过。** CI 每次只测「上一版 → 本版」；停机升级和备份回退是在 `d55dd9c70 → 74b3f0bad` 上测的（kind 单节点，停机约 20 秒）。从 `e0b277c0d` 起要多跑 `0032` 之前的 5 个迁移，它们在各自那一版的 CI 里单独跑过。有条件的话，先用现场的库备份在测试环境里跑一遍。
- 停机时长以脚本最后打印的为准；多节点、要从 Harbor 拉镜像的现场会比 CI 长。大库的 `pg_restore` 耗时没测过。
- `gatex_response_ids` 每次调用写一行，没有在真实流量下看过写入压力和增长速度，上线一天后按第 2 节的查询实测。
- 任务打标规则没有在真实流量上统计过准确率；抽样分类要求模型支持 `response_format: json_schema`，不支持时每次都记为失败，不影响请求。
- 用量透视、任务类型下钻在数据量大的 `usage_logs` 上的查询耗时没有单独测过，受查询超时限制。
- 对话重排只在单元测试和构造的请求样例上验证过，没有在真实上游上统计过命中率的变化。
- `gatex-logsink` 在本地真实 ES + PostgreSQL 和 k3d 三节点集群上跑过，没有在真实流量和大文件（单小时可达 20 GB）下跑过；上线后看 `/healthz` 里的 `lag_seconds`。
- 计费倍率、FinOps 页都是演示，不要拿来对账。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，以后滚动升级时节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
