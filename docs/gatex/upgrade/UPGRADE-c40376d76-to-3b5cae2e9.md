# GateX 升级文档：c40376d76 → 3b5cae2e9

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-3b5cae2e9` 里的 `gatex-k8s-3b5cae2e9-amd64.tar.gz`（arm64 集群用 `gatex-k8s-3b5cae2e9-arm64.tar.gz`）。

`3b5cae2e9` = `3d1530e50`（调度策略、分层并发队列，没有单独发布）+ 优雅停机。`3d1530e50` 那部分的说明与 [`UPGRADE-c40376d76-to-3d1530e50.md`](UPGRADE-c40376d76-to-3d1530e50.md) 相同，这里合在一起写。

这一版的改动：

- **优雅停机**：Pod 停止时（升级、`rollout restart`、节点排空）先摘流量，再等进行中的请求（包括流式）结束才退出，最长 11 分钟；超过的流式请求收到协议内的错误事件正常结束，已有用量照常入账。Deployment 的 `terminationGracePeriodSeconds` 改为 660，就绪探针改为新的 `/ready`（第 2、5 节）。

- **调度策略**：新增「调度策略」页，内置默认亲和（`default-affinity`）、首字速度优先（`fast-ttft`）、吞吐速度优先（`throughput-tpot`）和平滑权重（`smooth-weight`）4 套策略模板，支持慢响应（TTFT P99）自动溢出与故障兜底。
- **分层并发队列（QoS）与并发拓扑**：新增「资源队列」与「并发拓扑」视图，支持多级优先级排队（P1–P4）、全平台 100% 保底配额分配与空闲借用、硬预留、单 Key 并发上限、超时溢出策略、12 秒 SSE 心跳与单模型覆盖配比。
- **同模型弹性兜底与跨模型降级兜底**：模型目录来源拆分为「模型渠道（主力）」与「兜底策略（可选）」，支持配置平时不走流量的同模型备源与跨模型/跨平台降级链。
- **VIP 优先通道**：支持按自然人（跨全部团队生效）或单把 API 密钥设置 VIP，在同一队列内优先排队插队且带防饿死老化机制。
- **模型名严格匹配**：公共目录接口的 HTTP 请求与 OpenAI Responses WebSocket 改为严格区分模型名称大小写。

数据库包含 2 个新增迁移（新建 7 张 GateX 业务表、给 4 张现有 GateX 表加列并写入默认策略/模板/默认队列，不改动任何上游表）。`upgrade.env` 模板与 `c40376d76` 一致，没有新增必填配置项；全平台并发排队默认关闭（`global_mode = off`）。

现场要做的事：

1. **升级前确认调用方未混用模型名大小写**：本版开启模型名称严格大小写匹配（第 5 节）。
2. 上传镜像（第 1 节）。
3. **用新发布包里的模板重新生成 `upgrade.env`**，再执行 `./upgrade.sh`（第 2 节）；独立 Docker / 二进制部署留意数据库连接池默认值变化（第 3 节）。
4. **这一次升级仍会打断进行中的流式请求**：被替换的是 `c40376d76` 的 Pod，按旧方式停止。不能接受的现场，升级前让前置代理把 `/v1/` 切到备用网关或暂停调用方，升级完再切回（第 2 节）。从下一次升级起不再需要。
5. **前置反向代理**：建议对每个节点的 `/ready` 做健康检查，或把连接超时设短并在连接失败时换下一个节点（第 3 节）。
6. 不用 `upgrade.sh`、自己维护 Deployment 的现场：把 `terminationGracePeriodSeconds: 660` 和 readinessProbe `/ready` 与新镜像在同一次改动里写进去（第 2 节）。
7. 按需配置节点属性、兜底渠道、资源队列与 VIP 密钥，**建议先挑单个模型试点排队确认无误，再打开全平台「并发排队」开关**（第 4 节）。

还停在更早版本的现场，先看中间每一份升级文档里的「现场要做的事」，然后可以直接升到 `3b5cae2e9`，`upgrade.sh` 会把中间的迁移按顺序补上。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-3b5cae2e9-linux-amd64.tar.gz
docker tag gatex:3b5cae2e9 harbor.cloud.com/token-next/gatex:3b5cae2e9
docker push harbor.cloud.com/token-next/gatex:3b5cae2e9
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：上次的文件里写着旧镜像，脚本会认为镜像没变，提示 `Nothing to do.` 就退出。上次自己加的行（比如 `ES_URL`、自定义环境开关等）抄到新的 `upgrade.env` 里就行。

`DRY_RUN` 列出的变化是镜像和优雅停机的 pod spec：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:c40376d76 -> harbor.cloud.com/token-next/gatex:3b5cae2e9
  settings                                     (no change)
  request log after this run                   off
  pod spec (graceful shutdown)                 terminationGracePeriodSeconds 30 -> 660, readiness /health -> /ready
  rolling update                               这次替换的旧 Pod 还是旧版本，按旧方式停止（进行中的流式请求会断）；之后的升级，旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。

镜像和 pod spec 在同一次 patch 里写入，只产生一个 revision，`rollout undo` 会一起退回。

**升级耗时**：照上面 `rolling update` 一行。这一次旧 Pod 按旧方式在 30 秒内退出，耗时和以前差不多；之后每次升级或改配置重启，每个 Pod 平时多等十几秒到一分钟，最坏多等 11 分钟，`upgrade.sh` 会等旧 Pod 全部退出再做检查，每 30 秒打印一次进度。节点放不下第二个 GateX Pod（requests 见 `CAPACITY.md`）时，新 Pod 会 Pending 到旧 Pod 退出，`upgrade.sh` 会提示。

**不用 `upgrade.sh` 的现场**：用一次 patch 同时写镜像和 pod spec：

```sh
kubectl -n gatex patch deploy gatex --type strategic -p '{"spec":{"template":{"spec":{"terminationGracePeriodSeconds":660,"containers":[{"name":"gatex","image":"harbor.cloud.com/token-next/gatex:3b5cae2e9","readinessProbe":{"httpGet":{"path":"/ready","port":"http"},"periodSeconds":2,"timeoutSeconds":2,"failureThreshold":1}}]}}}}'
```

**这一次要求不断流的现场**：升级前在前置代理上把 `/v1/` 切到备用网关（或暂停调用方），等经过 GateX 的请求全部结束后再执行升级；升级、检查完再切回。

### 检查阶段

检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0029_routing_and_catalog_sources.sql gatex_0030_qos_queues.sql
migrations added in this release present: 2 of 2
```

升级完成后可按需执行下面命令，确认初始默认数据已落库且全平台排队处于默认关闭状态：

```sh
kubectl -n gatex exec gatex-postgres-0 -c postgres -- sh -c '
  psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "
    SELECT global_mode FROM gatex_qos_settings WHERE id = 1;
    SELECT code, is_default, is_builtin FROM gatex_routing_policies ORDER BY id;
    SELECT code, is_builtin FROM gatex_qos_templates ORDER BY id;
    SELECT code, min_pct, max_pct, enabled, is_default FROM gatex_qos_queues ORDER BY id;
  "
'
```

预期结果：`gatex_qos_settings.global_mode` 为 `off`；`gatex_routing_policies` 有 4 条内置策略且 `default-affinity` 为默认；`gatex_qos_templates` 有 4 条内置预设模板；`gatex_qos_queues` 有 1 条兜底默认队列 `default`（`min_pct=100, max_pct=100, enabled=t, is_default=t`）。

检查阶段还会打印 `ready:  {"status":"ready"}`。也可以手动确认 pod spec：

```sh
kubectl -n gatex get deploy gatex -o jsonpath='{.spec.template.spec.terminationGracePeriodSeconds} {.spec.template.spec.containers[0].readinessProbe.httpGet.path}{"\n"}'
# 660 /ready
```

## 3. 配置改动与运行依赖

### `upgrade.env` 与环境变量

- `upgrade.env.example` 与 `c40376d76` 完全一致，**无新增必填开关**。
- 优雅停机新增两个可选项，一般不用改：`SERVER_DRAIN_DELAY_SECONDS`（默认 10）、`SERVER_SHUTDOWN_TIMEOUT_SECONDS`（默认 600）。改大时要同步改 Deployment 的 `terminationGracePeriodSeconds`（要大于两者之和再加约 50 秒）；`upgrade.sh` 固定写 660，不读这两项。

### 反向代理（优雅停机）

- Service 是 NodePort + `externalTrafficPolicy: Local`：一个节点上的 Pod 在停、替换它的新 Pod 还没就绪时，这个节点的 30080 会丢弃新连接（和以前一样，只是持续时间可能变长）。
- 建议前置代理对每个节点的 `http://<节点>:30080/ready` 做健康检查，或把连接超时设短（例如 2 秒）并在连接失败时换下一个节点。
- Pod 开始停止后，响应带 `Connection: close`，空闲 keep-alive 连接会被关掉；代理恰好在这条连接上发出的请求会失败一次，nginx 默认不重试 POST，客户端或代理重试即可。

### 数据库连接池默认值变化

- 代码默认连接池（`backend/internal/config/config.go`）从 `database.max_open_conns=256`、`database.max_idle_conns=128` 下调为 **`database.max_open_conns=64`**、**`database.max_idle_conns=32`**。
- **Kubernetes 标准集群部署不受影响**：`deploy/k8s/gatex-k8s.yaml` 的 ConfigMap（`gatex-config`）已显式固定 `DATABASE_MAX_OPEN_CONNS="80"` 与 `DATABASE_MAX_IDLE_CONNS="20"`。
- **仅非 K8s 独立部署**（Docker Compose / 二进制直接运行且未在 `config.yaml` 或环境变量显式覆盖连接池上限的场景）会使用新默认值 `64 / 32`。若原有环境依赖更大连接池，升级时请显式设置 `DATABASE_MAX_OPEN_CONNS` 与 `DATABASE_MAX_IDLE_CONNS`。

### Redis 使用与可选调优

- **连接配置无新增**：QoS 准入、调度引擎与节点健康遥测直接复用现有 `REDIS_*` 配置（在模块内复用一个开启 `ContextTimeoutEnabled`、`MinIdleConns <= 16` 的共享客户端，避免多倍空闲连接膨胀），不需要新增独立 Redis 实例。
- **集群与单机兼容**：所有同模型 QoS 状态键均使用 `{model}` Hash Tag 保证落入同一 Redis Cluster 槽位。新增键与 Pub/Sub 频道如下：
  - 模型排队键：`qos:{model}:meta`、`qos:{model}:active_queues`、`qos:{model}:inflight`、`qos:{model}:wait_exp`、`qos:{model}:q:{qid}:inflight`、`qos:{model}:q:{qid}:wait`
  - 单 Key 限流键：`concurrency:api_key:{id}`
  - 调度与版本键：`gatex:qos:version`、`gatex:routing:version`、`gatex:routing:health:{account_id}`
  - Pub/Sub 唤醒频道：`qos:wakeup:*`、`qos:keywake:*`、`qos:config:reload`
- **故障容错与超时建议**：
  - Redis 不可用或超时时，QoS 排队准入与选号层会在约 `200ms` 内自动 Fail-Open 放行（告警日志每 30 秒限频一次）。
  - 建议生产环境使用高可用 Redis（主从 / 哨兵）；如现场需要缩短 Redis 网络黑洞（静默丢包不拒连）时上游计费缓存的等待时长，可按需在 `config.yaml` 或环境变量中调小 `redis.read_timeout_seconds`（环境变量 `REDIS_READ_TIMEOUT_SECONDS`，默认 `3`，可设为 `1`）。

### 反向代理 / 网关配合（启用排队时）

- 接口路径无需修改。
- **流式排队心跳**：启用并发排队后，流式请求排队超过 **12 秒**会自动先发送 SSE 响应头（`Content-Type: text/event-stream`、`X-Accel-Buffering: no`）并周期性发送心跳帧以防断连。入口反向代理请关闭强制缓冲（如 Nginx `proxy_buffering`），且代理的读取超时应大于队列配置的「最大排队等待秒数」（最大可配 `45` 秒）。

### 动态配置热同步

- 调度策略、资源队列、预设模板、VIP 与 API Key 绑定以及单模型覆写全部持久化在 PostgreSQL 中，由服务端版本号轮询与快照刷新机制自动在多副本间同步，修改后通常在 **2–10 秒** 内全局生效，无需重启 Pod。

## 4. 启用调度策略与资源队列（要用的现场）

升级后全平台「并发排队」默认为关闭（`off`），不会影响现有调用。需要启用分级保障与调度策略时，建议按下面顺序配置：

1. **配置上游节点属性（「模型供应商」）**
   - 为各上游账号确认或补充：**节点区域**（内网 / 外网）、**性能档位**（普通 / 高速）、**慢响应首字阈值 (ms)**（默认 `0` 表示采用自动动态基线；对延迟敏感的核心在线模型建议填固定毫秒阈值）与**最高数据安全级别**（预留字段，默认 `0`）。
   - 所有供应商保持显式并发上限（`1~10000` 正整数）。
2. **拆分主力与兜底渠道（「模型目录」）**
   - 编辑已发布模型，确认至少有 1 个启用的**模型渠道（主力）**；
   - 按需展开**兜底策略（可选）**，添加**1. 同模型弹性兜底**（按需设定「兜底顺序」）或**2. 跨模型降级兜底**，保存并发布。
   - 若准备使用「排队超时切备源」溢出模式，所有已发布的同模型兜底渠道必须设置 `concurrency > 0`。
3. **确认调度策略（「调度策略」）**
   - 系统已内置 `default-affinity`（全局默认）、`fast-ttft`、`throughput-tpot`、`smooth-weight` 4 套模板，可按需新建自定义策略或切换全局默认策略（支持配置是否开启慢响应溢出、故障兜底、VIP 高速优先/严格过滤与内网隔离）。
4. **配置资源队列与 VIP（「资源队列」「用户管理」）**
   - 系统内置 1 条兜底默认队列（默认编码 `default`，支持编辑编码与名称，不可停用或删除，自动承接未分配给其他队列的 API Key 与剩余保底配额，保证已启用队列保底之和恒为 `100%`）和 4 个内置场景预设模板（`realtime`、`agent`、`general`、`batch`，均支持修改编码或删除）。
   - 点击「新建资源队列」，可通过「从预设模板填入」快速填充优先级（P1–P4）、保底比例、借用上限、硬预留、单 Key 并发上限、最大等待秒数（`1–45s`）、超时溢出策略和关联调度策略；保存后通过行操作「绑定 API Key」分配密钥。
   - **设置 VIP**：在「用户管理」中点击「设为 VIP」可授予自然人跨全部团队的 VIP 身份；也可在队列的「绑定 API Key」抽屉里按单把密钥单独开启 VIP 优先。
5. **先单模型试点，再全平台开启**
   - 推荐先在「模型目录」找到 1 个试点模型，打开「并发配比」，将「排队开关」设为「强制开启排队」（可按需配置模型并发上限封顶与「单独设置此模型的队列配比」），保存后等待几秒生效；
   - 到「资源队列 → 并发拓扑」查看实时总并发、各队列水位与排队/拒绝计数确认无误后，再到「资源队列」页顶部打开全平台「并发排队」开关（或切到目标模式后观察压测指标）。

## 5. 行为变化

- **Pod 停止方式（优雅停机）**：
  - 收到停止信号后 `/ready` 立即返回 503（`/health` 仍是 200），10 秒内照常处理请求，之后不再接新连接，等进行中的请求结束。
  - 超过 10 分钟仍未结束的流式请求，客户端收到协议内的错误事件后正常结束：Anthropic `stream_read_error`（说明网关重启、请重试），OpenAI Chat `gateway_shutting_down`。被截断的请求只记上游已报告的用量（Anthropic 有 input、output 为 0；OpenAI Chat 为 0/0）。
  - Responses WebSocket（v2 透传）在当前一轮结束后以 1012 关闭；其他 WebSocket 到时以 1012 关闭。客户端重连即可。
  - 每次升级或改配置重启都会变慢，见第 2 节「升级耗时」。
- **模型名称严格区分大小写（调用方可能感知）**：
  - 公共目录模型在 HTTP `/v1/*` 与 OpenAI Responses WebSocket 请求中不再做不区分大小写的模糊匹配（仍按规范保留 `-thinking`、`models/` 等特定协议变体的精确大小写组合）；大小写不匹配直接返回协议原生 `404`（OpenAI `model_not_found` / Anthropic `not_found_error`）或关闭 WS 连接，不再触发跨模型回退。
- **管理后台导航与页面变化**：
  - 原左侧栏「路由策略」（`/platform/routing`）已拆分为**资源队列**（`/platform/qos-queues`，页面右上角可进入**并发拓扑** `/platform/qos-queues/panorama`）和**调度策略**（`/platform/routing-policies`）；原路由保留为废弃入口。
  - 「模型目录」新增「并发容量 / 队列模式」列与「并发配比」抽屉；编辑模型的来源区域分为**模型渠道（主力）**与**兜底策略（可选）**，发布模型时至少需要 1 个启用的主力渠道。
  - 「模型供应商」列表新增「区域 / 档位」列；并发维持 `1~10000` 显式正整数上限，不开放 `0`（不限并发）。
  - 「用户管理」新增自然人级 VIP 标签与启停操作。
- **开启并发排队后的流控与返回码变化**（全平台处于默认 `off` 且未单模型开启时，完全沿用旧版成员固定并发）：
  - 启用排队后，队列内配置的「单 Key 并发上限」替代原有成员固定并发配额；
  - 排队等待超时或队列等待槽位已满返回 HTTP `429`（带 `Retry-After` 响应头，错误码分别为 `qos_queue_timeout` / `qos_queue_full`）；
  - 模型可用并发为 `0` 且无可用回退目标时返回 HTTP `503`（`qos_no_capacity`，`Retry-After: 1`）；
  - 流式请求排队超过 12 秒已下发 SSE 响应头与心跳帧后若最终超时，将以 SSE 错误事件收尾（不再补发 HTTP `429`）。

## 6. 数据库迁移

- `gatex_0029_routing_and_catalog_sources.sql`：
  - 新建表 `gatex_routing_policies`：存储调度策略模板（含 `code`、`lower(name)`、`is_default WHERE is_default` 唯一索引），幂等写入 4 条内置策略。
  - 新建表 `gatex_model_fallback_models`：存储跨模型降级目标链（联合主键 `(model_id, fallback_model_id)`、防自环检查与排序索引 `gatex_model_fallback_models_order_idx`）。
  - `gatex_providers` 加 4 列：`region`（默认 `'internal'`）、`performance_tier`（默认 `'normal'`）、`ttft_p99_threshold_ms`（默认 `0`）、`max_data_level`（默认 `0`）。
  - `gatex_model_sources` 加 2 列：`source_role`（默认 `'primary'`）、`fallback_priority`（默认 `0`），并新建索引 `gatex_model_sources_ver_role_idx`。
  - `gatex_models` 加 3 列：`capped_cm`（默认 `0`）、`qos_mode`（默认 `'inherit'`）、`qos_override_enabled`（默认 `FALSE`）。
- `gatex_0030_qos_queues.sql`：
  - 新建表 `gatex_qos_settings`：全平台 QoS 模式单行表（初始 `global_mode = 'off'`）。
  - `gatex_users` 加 2 列：`is_vip`（默认 `FALSE`）、`vip_granted_at`（可空），并新建部分索引 `gatex_users_vip_idx`。
  - 新建表 `gatex_qos_templates`：场景预设模板表，表空时幂等写入 `realtime` / `agent` / `general` / `batch` 4 条初始预设。
  - 新建表 `gatex_qos_queues`：资源队列主表（含默认队列不能停用约束及 `is_default` 唯一索引），无默认队列时幂等写入 `default` 兜底默认队列（`min_pct=100, max_pct=100`）。
  - 新建表 `gatex_api_key_qos_bindings`：API Key 队列与 VIP 绑定侧挂表（不改上游 `api_keys` 表），含 3 个部分索引。
  - 新建表 `gatex_qos_model_overrides`：单模型队列配额覆写表（联合主键 `(model_id, queue_id)`）。

优雅停机没有数据库迁移。两个迁移均只新建 GateX 表或追加常量默认值/可空列，**不改动任何上游表、不重写大表**，执行毫秒级完成且支持幂等重入。`c40376d76` 可以直接运行在迁移后的库上（回退前需先处理第 7 节的同模型兜底备源）。

## 7. 回退

**回退之前先做**：

1. **配置过「同模型弹性兜底」的**：先在「模型目录」中逐个移除或停用各模型的同模型兜底渠道，并重新发布。
   - 已启用的同模型兜底渠道会投影到上游公共分组中；旧版本 `c40376d76` 不识别 `source_role = 'fallback'` 列，若不先清理，回退后旧版本会把这些备源当作日常主力渠道直接分流。
2. **开启过「并发排队」的（建议）**：在「资源队列」关闭全平台并发排队，并将单模型设为强制开启的模型改回「跟随全局」，确认在途请求排空后再执行回退。

然后：

```sh
kubectl -n gatex rollout undo deployment/gatex
```

`rollout undo` 会同时退回镜像和 pod spec（grace 30 秒、readiness `/health`），它们在同一个 revision 里。不要用 `IMAGE=<旧镜像> ./upgrade.sh` 降级：那样 pod spec 仍是 `/ready`。

回退时被替换的是本版的 Pod，会按优雅停机等进行中的请求结束，每个 Pod 最长 11 分钟。急需回退时可以先 `kubectl -n gatex delete pod <Pod> --grace-period=30` 逐个加速，进行中的流式请求会断。

回退之后：

- Pod 恢复旧的停止方式（进行中的流式请求在升级时会断）。
- 「资源队列」「并发拓扑」「调度策略」「并发配比」等新界面与路由消失，原「路由策略」入口恢复。
- 已创建的队列、模板、调度策略、模型覆写与 VIP 数据保留在 PostgreSQL 中，旧版本不会读取或覆盖这些表列；后续再次升级到 `3b5cae2e9` 后可继续沿用。
- Redis 中留存的 `qos:*` 与 `gatex:routing:*` 键不影响旧版本运行。

只有数据本身出了问题时才用备份恢复。这样会丢掉备份之后的数据（包括备份之后的调用、充值和配置变更）：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:c40376d76
kubectl -n gatex scale deployment/gatex --replicas=3
```

文件名以 `.dump.incomplete` 结尾的备份不完整，不能用来恢复。

## 8. 本次新增功能

- **优雅停机**
  - 滚动升级、改配置重启、节点排空时，旧 Pod 先摘流量，等进行中的请求（包括流式）跑完再退出；用量在退出前写完。
  - 新增就绪接口 `/ready`；`upgrade.sh` 一次写入镜像和 pod spec，等旧 Pod 退出并打印进度，检查阶段多一项 `/ready`。
- **分层并发队列（QoS）与并发拓扑**
  - 按场景创建多优先级（P1–P4）资源队列，全局保底配额恒等于 100% 且支持闲时按上限借用或开启硬预留，支持兜底默认队列自定义编码。
  - 支持多预设模板（可编辑编码与删除）、队列热停用排空（已在途请求平滑完成、新请求转默认队列）、排队 12 秒流式心跳与超时溢出策略。
  - 支持在「并发拓扑」视图按队列、对外模型、上游节点三层观察实时并发占用、排队数、溢出与拒载计数，支持按单模型单独覆盖排队模式、总并发上限与队列配额。
- **调度策略与多维选机**
  - 按账号权重（`smooth-weight`）、首字速度带（`fast-ttft`）、吞吐速度带（`throughput-tpot`）与默认会话亲和均衡（`default-affinity`）跨协议统一选机。
  - 支持动态/固定 TTFT P99 慢响应检测与冷样本平滑保护，连续超标自动溢出备源并支持冷却窗口后半开探针恢复。
- **弹性与降级兜底链路**
  - 模型渠道拆分为主力池与同模型弹性备源池，并发池满或故障超时自动按优先级切备源。
  - 支持配置跨模型、跨平台降级链（主力与备源全部不可用或零容量时自动降级到指定已发布模型）。
- **VIP 优先通道**
  - 支持平台管理员给自然人（跨全部团队生效）或特定 API Key 开启 VIP 权限；同一队列内 VIP 可优先插队，同时通过虚拟截止老化防止普通请求长时间饿死。
- **高并发与稳定性加固**
  - Redis 故障时 QoS 准入与选号自动在约 200ms 内 Fail-Open 放行；容量骤降至 0 立即生效、恢复防抖 30 秒且零容量恢复免锁死；公共模型接口统一严格区分模型名称大小写。

其余改动是测试、CI 和文档，不影响现场。

## 9. 验证情况

- **CI 与自动化测试**：合入主分支时全部 19 项 CI 检查通过，包含 Go 单元测试、`gatex-web` 类型检查与前端单测、安全扫描，以及真实 PostgreSQL 容器下 `gatex_0029` / `gatex_0030` 迁移重入幂等性、20 并发队列写入保底 100% 守恒、单模型覆写回退及兜底备源成本门禁集成测试。
- **Kind 发布包升级演练**：本版 `K8s Release` 运行在 kind 上完成了 `c40376d76 → 3b5cae2e9` 的安装与就地升级，以及优雅停机演练：`rollout restart` 期间一个 180 秒的流式请求完整收到 180 个 chunk，同时 332 个短请求 0 失败，用量 output 记为 180（PR #47 的 e2e 第 7 步）。
- **优雅停机 Go 测试**：真实 `http.Server` + 慢上游，覆盖 Anthropic `/v1/messages` 与 OpenAI `/v1/chat/completions`：停机期间流式请求跑完且用量入库；超时时客户端收到协议内错误事件、不重试到别的账号。
- **功能与高并发实测**：已在带真实 LLM 上游与压测桩的内网预览环境完成分层排队保底/借用/硬预留、VIP 防饿死插队、12 秒 SSE 心跳、单 Key 限流、TTFT P99 动态阈值溢出与半开恢复、`smooth-weight` 精准分流、跨模型降级、`C_m` 防抖恢复、Redis 停机 Fail-Open 等核心回归验证。
- **尚未覆盖 / 需现场确认的事项**：
  - **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，「节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接」没有覆盖，靠前置代理的健康检查或重试处理（第 3 节）。
  - **首次升级的断流**：本次替换的是 `c40376d76` 的 Pod，进行中的流式请求仍会断（第 2 节）；优雅停机从下一次升级起生效。
  - **多模态与实时 WS 真实上游**：生图端点与 OpenAI Responses WebSocket 已补齐 Handler 与大小写中间件单测，预览环境暂缺对应真实上游渠道，现场若使用该两类协议需接入后先做冒烟验证。
  - **Redis TCP 黑洞场景**：Redis 进程断连时 GateX 自身 200ms Fail-Open 已实测通过；若现场发生网络静默丢包（TCP 黑洞），上游底座计费缓存按 `redis.read_timeout_seconds`（默认 3 秒）重试等待，因此生产务必保障 Redis 高可用并按需调小读超时。
  - **热变更同步窗口**：队列绑定、单 Key 上限与策略变更约有 2–10 秒的各副本快照同步窗口，属预期异步刷新设计。
  - **模型名大小写**：需和客户确认调用端没有依赖不区分大小写的模型名称传入公共网关。
