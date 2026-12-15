# GateX 升级文档：09bcddae4 → d55dd9c70

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-d55dd9c70` 里的 `gatex-k8s-d55dd9c70-amd64.tar.gz`（arm64 集群用 `gatex-k8s-d55dd9c70-arm64.tar.gz`）。

还在跑更早版本的现场，先看中间每一份升级文档（如 [`UPGRADE-862258e86-to-09bcddae4.md`](UPGRADE-862258e86-to-09bcddae4.md)）里的「现场要做的事」和「回退」，然后可以直接升到 `d55dd9c70`，`upgrade.sh` 会把中间的迁移按顺序补上。

这一版加了**请求任务类型打标**：网关在每次调用结束后按规则给它打上任务类型（如「编程 · 调试排错」），仪表盘多一张「任务类型」卡片，用面积图显示各类任务的费用，并可以下钻到模型、用户和团队。有一个数据库迁移，没有必须改的配置。

现场要做的事：

1. 上传镜像（第 1 节）。
2. 只升级，`upgrade.env` 除镜像外不用改。用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_HIGRESS_IMPORT_ENABLED=true`）抄到新文件里。

打标默认打开。如果现场想先关掉，在 `upgrade.env` 里加一行：

```
GATEX_TASK_TAG_ENABLED=false
```

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-d55dd9c70-linux-amd64.tar.gz
docker tag gatex:d55dd9c70 harbor.cloud.com/token-next/gatex:d55dd9c70
docker push harbor.cloud.com/token-next/gatex:d55dd9c70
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
  image                                        harbor.cloud.com/token-next/gatex:09bcddae4 -> harbor.cloud.com/token-next/gatex:d55dd9c70
  settings                                     (no change)
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟。

检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0035_request_task_tags.sql
migrations added in this release present: 1 of 1
```

升级后可以确认标签在写入（有调用几分钟后执行）：

```sh
kubectl -n gatex exec gatex-postgres-0 -c postgres -- sh -c '
  psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "
    SELECT task_tag, count(*) FROM gatex_response_ids
     WHERE created_at > now() - interval '"'"'1 hour'"'"'
     GROUP BY 1 ORDER BY 2 DESC LIMIT 10;
  "
'
```

预期能看到 `software:debugging`、`assistance:unknown` 之类的标签；升级前写的行 `task_tag` 为空。Pod 日志里有一行 `task tagging enabled`。

## 3. 行为变化

- **每次调用多一步规则打标**：在响应已经发给调用方之后执行，不调用任何模型，不保存正文。看的是接口类型、客户端（User-Agent 和系统提示开头）、工具名、是否要求结构化输出，以及用户最新一条消息里的关键词。一个 430 KB 的 Claude Code 请求约 0.5 ms。结果和响应 ID 一起批量写进 `gatex_response_ids`，每行多几个短字段。
- **仪表盘 · 全平台「任务类型」卡片**（只有平台管理员能看到，在用量排行上方）：
  - 顶部三格：「细类未知」「大类未知」占已打标请求的比例（另附按费用的比例），「已打标」占全部请求的比例。升级前的调用、WebSocket 轮次、批量和异步图片结算没有标签，算在「未打标」里。
  - 面积图：面积表示费用，颜色表示大类。点一个方块，下面展开三块排行：**模型**（点击进入模型详情）、**用户**（附所属团队，点击进入用户详情）、**团队**（可切换「直属团队」和「一级团队」）。再点同一个方块或「全部任务」收起。
  - 团队按调用人**当前**所在的团队归类：换过团队的人，过去的花费也会算到新团队。
  - 跟随页面的时间范围和模型筛选。进入模型或用户详情页后不带任务筛选。
- **新接口**（平台管理员）：`GET /gatex/admin/dashboard/tasks`、`GET /gatex/admin/dashboard/tasks/breakdown`。
- **第二阶段 LLM 分类只预留了配置**（`gatex.task_tag.llm.*`，默认关）。这一版即使打开也不会调用外部 API，只在日志里打一条警告。

`/v1` 接口、返回码、计费方式都没有变化，前置代理和调用方不用改。

## 4. 数据库迁移

- `gatex_0035_request_task_tags.sql`：`gatex_response_ids` 加可空列 `task_macro`、`task_tag`、`task_source`、`task_version`、`task_conf`。只改表定义，不重写表；设了 `lock_timeout = 5s`；只动 GateX 自己的表，可以重复执行。

`09bcddae4` 可以直接跑在迁移后的库上：它写 `gatex_response_ids` 时不写这几列，新列留空。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后「任务类型」卡片消失，新调用不再打标；已经写入的标签留在库里，重新升级后照常显示。这一版的迁移只加可空列，不需要用备份恢复。

## 6. 本次新增功能

- 每次调用自动标注任务类型（编程、数据、信息、写作、助理、创意、媒体、检索等大类和细类）。
- 平台管理员可以在仪表盘上看到各类任务的花费，以及每类任务用了哪些模型、由哪些用户和团队调用。
- 可以看到规则判不出的比例（「细类未知」），用来决定以后要不要开启 LLM 分类。

## 7. 没验证过的地方

- 打标规则只用构造的请求样例和单元测试验证过，没有在真实流量上统计准确率；上线后先看「细类未知」的比例和几个大类是否合理。
- 「任务类型」卡片和下钻只在 mock 环境和测试里打开过，没有在接真实上游的部署上点过。
- 下钻查询在数据量大的 `usage_logs` 上的耗时没有单独测过；它按 `request_id` 关联 `gatex_response_ids`，和其他仪表盘查询一样受 93 天范围和查询超时限制。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，滚动期间节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
