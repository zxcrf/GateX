# 鉴权缓存 / 系统日志 / 后台任务分诊（triage-auth-jobs）

> 需要其他专题手册时，请通过 `load_skill` 工具按需读取（`name="gatex-ops"`、`reference="<文件名>"`），不要用物理磁盘读取工具访问内嵌参考手册。

## 1. 鉴权缓存与失效分诊

观测入口：`/api/v1/admin/ops/auth-cache-invalidation/health`、`/api/v1/admin/ops/request-errors`、`/api/v1/admin/ops/system-logs`、`/api/v1/admin/ops/ingress-rejections/health`。

| 现象 | 优先判断 | 检查 |
|---|---|---|
| 大量/全部用户同时 401 | 令牌版本（`token_version`）失效广播异常或缓存失效链路故障 | `/api/v1/admin/ops/auth-cache-invalidation/health`、`/api/v1/admin/ops/system-logs`（按时间窗、`request_path`、`status_code`） |
| 单个用户撤销/改密后仍 401 或仍有效 | 单用户 `token_version` 失效 vs 缓存未失效 | `/api/v1/admin/ops/request-errors`（该用户 `user_id` / `api_key_id`）、`/api/v1/admin/ops/auth-cache-invalidation/health` |
| 权限/模型授权变更后行为陈旧 | 授权快照或缓存未刷新 | `/api/v1/gatex/admin/usage-records` 时间线、`/api/v1/admin/ops/system-logs`（按 `user_id`、`group_id`） |
| 请求被入口拒绝（429/403 类） | 限流/拒绝而非鉴权缓存 | `/api/v1/admin/ops/ingress-rejections`、`/api/v1/admin/ops/ingress-rejections/health` |

区分要点：
- `token_version` 失效：用户撤销/改密后旧令牌应全部失效，日志中可见新版本号生效记录。
- 缓存失效：令牌本身有效但权限/状态读取到旧值，多副本间不一致。
- 上游鉴权错误：错误来自供应商，`request-errors` / `upstream-errors` 显示上游 `status_code` 与 `error_message`。

红线：绝不回显 JWT、API Key、会话令牌或 Cookie，仅描述字段是否存在及类型。

## 2. 系统日志分诊

入口：`/api/v1/admin/ops/system-logs`、`/api/v1/admin/ops/system-logs/health`、`/api/v1/admin/ops/runtime/logging`。

步骤：
1. 先查 `/api/v1/admin/ops/system-logs/health` 确认日志摄入与索引是否正常（异常则先报告日志管道问题）。
2. 再查 `/api/v1/admin/ops/runtime/logging` 确认当前日志级别与输出开关。
3. 使用 `/api/v1/admin/ops/system-logs` 按时间窗、`request_id`、`user_id`、`request_path` 过滤定位。

四层日志入口速查：

| 层 | 入口 |
|---|---|
| L1 请求体 / 调用链 | `/api/v1/admin/ops/requests`、`/api/v1/admin/ops/request-errors`、`/api/v1/gatex/admin/call-traces/{request_id}` |
| L2 结构化系统日志 | `/api/v1/admin/ops/system-logs`、`/api/v1/admin/ops/system-logs/health` |
| L3 聚合 / 审计 | `/api/v1/gatex/admin/request-log/stats`、`/api/v1/gatex/admin/log-mirror`、`/api/v1/admin/ops/alert-events` |
| L4 本地副本日志 | `run_cmd` 的 `ls`/`tail`（仅当前副本；容器内无日志文件时优先跨副本 API/索引） |

## 3. 后台任务队列分诊

入口：`/api/v1/gatex/admin/jobs/queues`、`/api/v1/gatex/admin/jobs/items`、`/api/v1/gatex/admin/jobs/schedules`。

状态语义：`available`（待领取）、`running`（执行中）、`scheduled`（已排期）、`retryable`（失败可重试）、`discarded`（超过重试上限被丢弃）、`completed`（完成）、`cancelled`（取消）、`pending`（待处理）。

只读诊断步骤：
1. GET `/api/v1/gatex/admin/jobs/queues`：查看各队列积压与运行/调度数量，确认是否存在队列被暂停（paused）的证据。
2. 若队列 paused：结论为“队列暂停导致不消费”，需管理员确认是否恢复（写操作，需审批）。
3. GET `/api/v1/gatex/admin/jobs/items`：按队列与状态过滤，重点看 `retryable` 与 `discarded` 数量及失败信息。
   - `retryable` 多：多为瞬时依赖失败，持续观察重试是否收敛。
   - `discarded` 多：任务已达重试上限，需要人工分析根因并决定是否补跑。
4. GET `/api/v1/gatex/admin/jobs/schedules`：核对定时任务是否按期触发、下次触发时间是否异常。
5. 需要升级人工：出现持续 `discarded` 增长、队列长期 paused、scheduled 不触发、或需要重跑/清空/恢复队列时，停止诊断并请求审批。

## 4. Redis 白盒观测替代（鉴权会话与任务队列）

生产镜像无 `redis-cli`，一律通过只读 API 间接观测：

| Redis 职责 | 替代观测入口 |
|---|---|
| 人类会话（`gxs_` 前缀） | `/api/v1/admin/ops/auth-cache-invalidation/health`、`/api/v1/admin/ops/system-logs` |
| 鉴权/限流缓存 | `/api/v1/admin/ops/auth-cache-invalidation/health`、`/api/v1/gatex/admin/rate-limits/effective`、`/api/v1/admin/ops/ingress-rejections/health` |
| 任务队列锁 / 计数器 / 在途状态 | `/api/v1/gatex/admin/jobs/queues`、`/api/v1/gatex/admin/jobs/items`、`/api/v1/admin/ops/concurrency` |

禁回显规则：不得输出会话 ID、令牌、密码、API Key 或任何由 Redis 衍生出的敏感值；只描述状态与计数。
