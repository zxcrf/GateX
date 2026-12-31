# 流式停滞 / 卡死 / 并发排队分诊（triage-live-stuck）

> 需要其他专题手册时，请通过 `load_skill` 工具按需读取（`name="gatex-ops"`、`reference="<文件名>"`），不要用物理磁盘读取工具访问内嵌参考手册。

## 四层日志入口总表

| 层 | 内容 | 入口 |
|---|---|---|
| L1 网关请求体 / 调用链 | 跨副本请求明细与调用链（ES 请求日志 + API） | `/api/v1/admin/ops/requests`、`/api/v1/admin/ops/request-errors`、`/api/v1/admin/ops/upstream-errors`、`/api/v1/gatex/admin/call-traces/{request_id}` |
| L2 结构化系统日志 | 结构化运行日志（集中式索引） | `/api/v1/admin/ops/system-logs`、`/api/v1/admin/ops/system-logs/health` |
| L3 运维 / 业务聚合与审计 | 用量、聚合指标、告警、镜像与任务 | `/api/v1/gatex/admin/usage-records`、`/api/v1/gatex/admin/usage-records/summary`、`/api/v1/admin/ops/dashboard/snapshot-v2`、`/api/v1/admin/ops/alert-events`、`/api/v1/gatex/admin/request-log/stats`、`/api/v1/gatex/admin/log-mirror`、`/api/v1/gatex/admin/jobs/queues` |
| L4 容器 / 进程本地日志 | 仅当前副本的本地文件与进程 | `run_cmd`：`ls` / `cat` / `tail` 读取本地日志路径（如 `/var/log/gatex/`） |

本地检查边界：`ps`、`df`、`date`、`uname`、`ls`、`tail` 等仅代表当前副本。若容器内不存在本地日志文件，优先走跨副本 API/索引，**不得**因“本地无日志”得出“没有错误”的结论。

常见结构化键：`request_id`、`client_request_id`（注意 `client:` 前缀与裸 id 的区别）、`account_id`、`model`、`status_code`、`error_message`、`reason`、`group_id`、`api_key_id`、`user_id`、`request_path`、`created_at`。

## Redis 职责与白盒观测替代映射

生产镜像无 `redis-cli`，以下均通过只读 API 间接观测：

| Redis 职责 | 替代观测 API |
|---|---|
| 账号并发槽位 | `/api/v1/admin/ops/concurrency`、`/api/v1/admin/ops/account-availability`、`/api/v1/gatex/admin/dashboard/live` |
| 限流 / 拒绝 | `/api/v1/admin/ops/ingress-rejections`、`/api/v1/admin/ops/ingress-rejections/health`、`/api/v1/admin/ops/runtime/alert`、`/api/v1/gatex/admin/rate-limits/effective` |
| 在途请求汇聚 | `/api/v1/gatex/admin/dashboard/live`、`/api/v1/admin/ops/realtime-traffic` |
| 探活状态 | `/api/v1/admin/ops/account-availability`、`/api/v1/gatex/admin/providers`、`/api/v1/gatex/admin/dashboard/model-providers` |
| 人类会话（`gxs_` 前缀） | 禁止打印会话 ID/令牌；只能通过 `/api/v1/admin/ops/auth-cache-invalidation/health` 与 `/api/v1/admin/ops/system-logs` 间接观察 |

禁回显规则：不得从 Redis 衍生数据中复述令牌、会话 ID、密码、API Key；只描述其存在与类型。

## 分诊剧本：流式停滞 / 卡死 / 并发排队

1. **确认范围与基线**：GET `/health`、`/ready`、`/api/v1/admin/ops/runtime/logging`（了解运行时日志级别与输出开关）。
2. **看实时在途与并发**：GET `/api/v1/gatex/admin/dashboard/live`、`/api/v1/admin/ops/concurrency`、`/api/v1/admin/ops/realtime-traffic`。
   - 若并发占用逼近上限且伴随 `/api/v1/admin/ops/ingress-rejections` 出现拒绝记录 → 分支“网关并发饱和”。
   - 若在途请求中大量 `silent`（超过停滞阈值无输出）→ 继续第 3 步。
3. **定位单请求证据**：从 live/requests 中取 `request_id`，GET `/api/v1/admin/ops/requests`（按 `request_id` 过滤）、`/api/v1/gatex/admin/call-traces/{request_id}`、`/api/v1/admin/ops/request-errors/{id}/upstream-errors`。
   - 若 `account_id` 明确且上游错误 `error_message` 指向超时/慢响应 → 分支“上游响应慢”。
   - 若同一账号在 `/api/v1/admin/ops/account-availability` 显示不可调度 → 分支“账号不可调度”。
4. **核对账号与模型侧**：GET `/api/v1/admin/ops/account-availability`、`/api/v1/gatex/admin/dashboard/model-providers`、`/api/v1/gatex/admin/dashboard/latency-summary`。
5. **核对日志与错误分布**：GET `/api/v1/admin/ops/errors`、`/api/v1/admin/ops/system-logs`（按 `request_id` / 时间窗）、`/api/v1/admin/ops/system-logs/health`；必要时 GET `/api/v1/admin/ops/alert-events` 对齐告警时间线。
6. **本地副本补充（仅当前副本）**：`run_cmd` 执行 `date`、`uname`、`ps`、`df`、`ls` / `tail` 查看本地日志（如 `/var/log/gatex/`），仅用于佐证本副本资源/进程状态。
7. **分支判断与上报**：
   - 上游慢：给出 `account_id`、`model`、`status_code`、上游 `error_message` 摘要与时间窗，建议核查供应商侧。
   - 网关并发饱和：给出并发占用比例/上限、拒绝记录时间分布，建议评估限流或扩容。
   - 账号不可调度：给出账号与不可调度原因（`reason` / `error_message`），建议核查账号健康。
   - 客户端取消：`request-errors` / 请求明细显示客户端断开或取消特征，说明非网关故障。
8. **停止 / 升级人工**：缺少 `request_id` 且聚合指标无异常、或需要修改超时/限流/并发配置、或需要重启/重试时停止并请求管理员授权。
9. **回复**：按“结论 → 证据（路径 + 关键字段）→ 建议（只读）→ 待确认项”组织，控制在短段内。
