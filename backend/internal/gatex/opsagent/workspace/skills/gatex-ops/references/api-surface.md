# 只读 API 观测清单（api-surface）

## 调用方式与限制

- 工具：`gatex_api_read`，参数 `{"path":"...","method":"GET"}`。
- 仅允许 `GET`；白名单前缀：`/health`、`/ready`、`/api/v1/gatex/admin/*`、`/api/v1/admin/ops/*`。
- 单次超时 10 秒；响应超过 48 KiB 会被截断；返回内容自动脱敏。
- fail-closed 拒绝：路径穿越（`..`）、任何百分号编码路径、scheme/绝对 URL、敏感片段（export / credential / secret / password）。
- 本文件是唯一路径清单，只使用下列路径；未列出的路径不要臆造。
- 需要其他专题手册时，请通过 `load_skill` 工具按需读取（`name="gatex-ops"`、`reference="<文件名>"`），不要用物理磁盘读取工具访问内嵌参考手册。

## 探活

| 路径 | 场景 / 关键字段说明 |
|---|---|
| `/health` | 网关进程存活与基础依赖状态；作为所有分诊的起点 |
| `/ready` | 就绪状态；区分“进程活着”与“可对外服务” |

## 上游运维（/api/v1/admin/ops/*）

| 路径 | 场景 / 关键字段说明 |
|---|---|
| `/api/v1/admin/ops/concurrency` | 账号并发槽位使用；看当前占用与上限 |
| `/api/v1/admin/ops/user-concurrency` | 用户维度并发占用 |
| `/api/v1/admin/ops/account-availability` | 上游账号可用/可调度状态与不可调度原因 |
| `/api/v1/admin/ops/realtime-traffic` | 实时流量（QPS / 在途请求） |
| `/api/v1/admin/ops/request-errors` | 请求错误列表，按 `request_id`、`status_code`、`error_message` 定位 |
| `/api/v1/admin/ops/request-errors/{id}` | 单条请求错误详情 |
| `/api/v1/admin/ops/request-errors/{id}/upstream-errors` | 该请求关联的上游错误明细 |
| `/api/v1/admin/ops/upstream-errors` | 上游错误聚合/列表；区分供应商 vs 网关问题 |
| `/api/v1/admin/ops/errors` | 旧版错误日志列表；按状态码、账号、时间窗定位 |
| `/api/v1/admin/ops/requests` | 请求级明细；含 `request_id`、`account_id`、`model`、耗时 |
| `/api/v1/admin/ops/system-logs` | 结构化系统日志检索（跨副本 ES 索引） |
| `/api/v1/admin/ops/system-logs/health` | 系统日志摄入健康与索引状态 |
| `/api/v1/admin/ops/auth-cache-invalidation/health` | 鉴权缓存失效机制健康状态 |
| `/api/v1/admin/ops/ingress-rejections` | 入口拒绝记录（限流/并发拒绝等） |
| `/api/v1/admin/ops/ingress-rejections/health` | 入口拒绝记录摄入健康 |
| `/api/v1/admin/ops/runtime/logging` | 当前运行时日志配置（级别、落盘/输出开关） |
| `/api/v1/admin/ops/alert-rules` | 告警规则清单 |
| `/api/v1/admin/ops/alert-events` | 告警事件；用于对齐故障时间线 |
| `/api/v1/admin/ops/dashboard/snapshot-v2` | 运维总览快照（错误率、并发、健康） |
| `/api/v1/admin/ops/dashboard/overview` | 运维总览概览指标 |

## GateX 管理（/api/v1/gatex/admin/*）

| 路径 | 场景 / 关键字段说明 |
|---|---|
| `/api/v1/gatex/admin/preflight` | 平台就绪预检；起步综合探测 |
| `/api/v1/gatex/admin/pending` | 投影/待处理积压列表 |
| `/api/v1/gatex/admin/transfers` | 余额划转记录与状态 |
| `/api/v1/gatex/admin/leftovers` | 残余/未完成项巡检 |
| `/api/v1/gatex/admin/request-log/stats` | 请求日志统计（总量、状态分布） |
| `/api/v1/gatex/admin/log-mirror` | 日志镜像状态与配置 |
| `/api/v1/gatex/admin/jobs/queues` | 后台任务队列状态（可用/运行/调度/重试/丢弃等） |
| `/api/v1/gatex/admin/jobs/items` | 后台任务明细；按队列/状态/时间过滤 |
| `/api/v1/gatex/admin/jobs/schedules` | 定时调度定义与下次触发时间 |
| `/api/v1/gatex/admin/dashboard/live` | 实时在途请求与会话视图 |
| `/api/v1/gatex/admin/dashboard/latency-summary` | 延迟分位摘要（TTFT / TPOT / Duration） |
| `/api/v1/gatex/admin/dashboard/usage-trend` | 用量趋势 |
| `/api/v1/gatex/admin/dashboard/error-summary` | 错误汇总分布 |
| `/api/v1/gatex/admin/dashboard/models` | 模型维度指标 |
| `/api/v1/gatex/admin/dashboard/ranking` | 排行（用户/团队/模型） |
| `/api/v1/gatex/admin/dashboard/model-providers` | 模型-供应商维度健康与在途 |
| `/api/v1/gatex/admin/dashboard/active-members` | 活跃成员指标 |
| `/api/v1/gatex/admin/catalog/models` | 模型目录（可调用模型清单） |
| `/api/v1/gatex/admin/catalog/gateway` | 网关路由目录视图 |
| `/api/v1/gatex/admin/catalog/serving` | 服务中模型/版本视图 |
| `/api/v1/gatex/admin/providers` | 供应商配置与状态 |
| `/api/v1/gatex/admin/qos/metrics` | QoS 指标 |
| `/api/v1/gatex/admin/qos/queues` | QoS 队列状态 |
| `/api/v1/gatex/admin/qos/settings` | QoS 当前设置 |
| `/api/v1/gatex/admin/call-traces/{request_id}` | 单请求调用链追踪 |
| `/api/v1/gatex/admin/call-trace/settings` | 调用链采样/追踪设置 |
| `/api/v1/gatex/admin/routing-policies` | 路由策略列表与生效状态 |
| `/api/v1/gatex/admin/usage-records` | 用量记录明细 |
| `/api/v1/gatex/admin/usage-records/summary` | 用量记录汇总 |
| `/api/v1/gatex/admin/rate-limits/effective` | 当前生效的有效限流配置 |

## 受控止血与核销动作（gatex_api_action）

写动作一律使用 `gatex_api_action`，非只读、强制人工审批、不豁免自动风险裁判；仅精确放行以下 6 条可逆动作，其余写路径、错误方法、非法或非正整数资源标识均 fail-closed 拒绝（不接受查询串、编码路径、反斜杠与路径穿越）。

统一操作规范：**先只读查证 → 列明目标与影响范围 → 人工审批执行 → 二次只读复核恢复**。

| 动作示例（方法与路径） | 请求体 / 说明 |
|---|---|
| `POST /api/v1/gatex/admin/pending/drain` | `{"limit": 200}`（0–1000）；团队投影队列排空 |
| `POST /api/v1/gatex/admin/reconcile` | `{"scope_path": "/1/", "contain_tampered": false}`；残留对账修正 |
| `POST /api/v1/gatex/admin/log-mirror/test` | `{"urls": []}`；日志镜像连通性测试 |
| `PUT /api/v1/admin/ops/alert-events/101/status` | `{"status": "manual_resolved"}`（仅 `resolved` / `manual_resolved`）；告警事件状态更新 |
| `PUT /api/v1/admin/ops/request-errors/202/resolve` | `{"resolved": true}`；请求错误标记解决 |
| `PUT /api/v1/admin/ops/upstream-errors/303/resolve` | `{"resolved": true}`；上游错误标记解决 |

- `{id}` 必须为正整数（示例中的 `101` / `202` / `303` 仅示意）。
- 余额调整、成员结算、模型授权增删、告警规则修改等均不在白名单内，不得尝试调用；需要时转人工操作。
- 复盘字典与具体分诊流程见 `triage-team-projection.md`（经 `load_skill` 按需读取）。
