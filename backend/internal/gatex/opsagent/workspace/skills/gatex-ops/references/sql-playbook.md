# 安全 SQL 排障手册（sql-playbook）

## 工具调用与安全护栏

- 工具：`gatex_sql_query`，参数 `{"query":"..."}`，复用宿主 PostgreSQL 连接池，无需也不接受自定义连接串。
- 引擎级只读：在 `READ ONLY` 事务中执行，语句超时 5 秒，执行结束无条件回滚；即使查询带 `LIMIT` 也只读取最多 200 行，超出时返回 `truncated=true`。
- 仅放行单条 `SELECT`、`WITH ... SELECT` 或 `EXPLAIN`（禁止 `EXPLAIN ANALYZE`）；多语句、写操作、DDL、事务控制与高危系统函数（`pg_read_*` / `pg_ls_*` / `lo_*` / `dblink*` / `pg_sleep*` / `set_config` / `query_to_xml*` 等）一律拒绝。
- 禁止 `SELECT *`，必须显式字段投影；禁止直接引用敏感表列；`settings` 中密钥类 `key`（password/secret/token/api_key/jwt/encrypt 等）对应的 `value` 返回 `[REDACTED]` 占位。
- 单字段超过 2 KiB、总输出超过 48 KiB 会截断并以 `truncated=true` 标注；工具输出还会再经过一次凭据模式脱敏。
- 未配置数据库时返回结构化不可用状态（`available=false`、`reason=DATABASE_NOT_CONFIGURED`），不要据此臆测数据库内容。
- 本文件是唯一 SQL 模板清单；只使用下列受支持写法，未列出的冷门列先用「元数据自省」确认。需要其他专题手册时，通过 `load_skill` 按需加载。

## 核心表速查（约 15 张）

| 表 | 职责 | 主关联键 | 索引时间列 | 禁读敏感列 |
|---|---|---|---|---|
| `users` | 共享身份用户主表（UUID 主键 + `gatex_id`） | `id`(uuid)、`gatex_id` | `created_at`、`updated_at` | `password_hash`（及 `totp` 类列，如存在于部署分支） |
| `gatex_users` | GateX 用户视图（映射 `users.gatex_id`） | `id` = `users.gatex_id` | `created_at`、`updated_at` | `password_hash` |
| `gatex_teams` | GateX 团队树视图 | `id`、`parent_id`、`path` | `created_at`、`updated_at` | 无 |
| `gatex_members` | GateX 成员视图（`native_user_id` 指向网关账户） | `id`、`gatex_user_id`、`team_id`、`native_user_id` | `created_at`、`updated_at` | 无 |
| `gatex_balance_transfers` | 余额划转/回收/铸币流水 | `from_native_user_id`、`to_native_user_id`、`actor_native_user_id` | `created_at` | 无 |
| `api_keys` | API 密钥与限额 | `user_id`、`group_id` | `created_at`、`last_used_at` | `key`（密钥原文，按表上下文拦截） |
| `accounts` | 上游账号与可调度状态 | `id`（被 `usage_logs.account_id` 引用） | `created_at`、`last_used_at`、`updated_at` | `credentials`（上游凭据） |
| `usage_logs` | 请求用量明细（大表，按 `created_at` 分区） | `user_id`、`api_key_id`、`account_id`、`request_id` | `created_at` | 无（避免宽表全扫，优先用小时/日汇总） |
| `gatex_usage_hourly` / `gatex_usage_daily` | 小时/日用量汇总（分区） | `bucket_hour` / `bucket_day`、`user_id`、`api_key_id`、`model` | `bucket_hour` / `bucket_day` | 无 |
| `gatex_models` | 模型目录与发布状态 | `id`、`code` | `created_at`、`updated_at` | 无 |
| `gatex_model_grants` | 成员-模型授权 | `model_id`、`member_id` | `created_at` | 无 |
| `gatex_projection_pending` | 上游投影待处理队列 | `native_user_id` | `enqueued_at`、`next_attempt_at` | 无 |
| `gatex_job_schedules` | 后台定时任务调度状态 | `id`、`queue` | `next_run_at`、`last_started_at`、`updated_at` | 无 |
| `settings` | 系统设置键值表 | `key` | `updated_at` | 密钥类 `key` 对应的 `value`（自动脱敏为 `[REDACTED]`） |
| `ops_error_logs` | 请求错误与上游错误记录 | `request_id`、`client_request_id`、`api_key_id` | `created_at` | `error_body`、`upstream_error_detail` 视为不可信正文，避免大段投影 |
| `gatex_response_ids` | 响应标识与任务标签 | `request_id`、`api_key_id` | `created_at` | 无 |

## 跨库关联暗坑

- 请求标识前缀：`usage_logs.request_id` 与 `gatex_response_ids.request_id` 是 `client:<客户端请求ID>` 形式；`ops_error_logs.client_request_id` 是不带前缀的裸 ID；`ops_error_logs.request_id` 是上游响应 ID（常见 `req_` 前缀）。关联用量与错误日志须写成 `u.request_id = 'client:' || e.client_request_id`，或从 `usage_logs.request_id` 去掉 `client:` 前缀。`web_search:` / `grok-video:` / `grok_audio:` 等强制前缀的用量行没有对应请求日志，不可强关联。
- 身份编号三套并存：`users.id` 是 UUID，`users.gatex_id` 是 GateX 整数编号；网关业务表（`usage_logs.user_id`、`api_keys.user_id`、`gatex_balance_transfers.*_native_user_id`、`gatex_members.native_user_id`）引用的是网关账户表 `gatex_gateway_users.id`，不能直接与 `users.id` 比较，也不要与 `gatex_id` 混用。
- 分区裁剪：`usage_logs`、`gatex_usage_hourly`、`gatex_usage_daily` 必须以索引时间列（`created_at` / `bucket_hour` / `bucket_day`）带时间窗过滤，否则触发全分区扫描并很快触发 5 秒超时。
- 软删除：`users` / `gatex_users` / `gatex_teams` / `gatex_members` / `api_keys` / `accounts` 等表需按 `deleted_at IS NULL`（成员状态另判 `status <> 'removed'`）过滤。
- 共享身份视图：`gatex_users` / `gatex_teams` / `gatex_members` 是视图，按 `gatex_id` 等整数编号投影；底层 `public.users` / `public.teams` / `public.team_memberships` 才是真实表。

## 动态自省冷门列

不确定某张表的实际列名或类型时，先查系统元数据（只读、带 `LIMIT`）：

```sql
SELECT column_name, data_type, is_nullable
FROM information_schema.columns
WHERE table_schema = 'public'
  AND table_name = 'accounts'
ORDER BY ordinal_position
LIMIT 100;
```

## 高频排障 SQL 模板

以下模板均带时间窗、显式字段投影与 `LIMIT`，可直接传给 `gatex_sql_query`。

### 1. 近 1 小时错误按状态与类型聚合

```sql
SELECT status_code,
       COALESCE(error_type, 'unknown') AS error_type,
       COUNT(*) AS requests,
       MAX(created_at) AS last_seen
FROM ops_error_logs
WHERE created_at >= now() - interval '1 hour'
GROUP BY status_code, COALESCE(error_type, 'unknown')
ORDER BY requests DESC, status_code
LIMIT 50;
```

### 2. 近 1 小时 5xx 错误样例（字段投影）

```sql
SELECT id, client_request_id, request_id, user_id, api_key_id, account_id,
       model, status_code, error_type, upstream_status_code, created_at
FROM ops_error_logs
WHERE created_at >= now() - interval '1 hour'
  AND status_code >= 500
ORDER BY created_at DESC
LIMIT 50;
```

### 3. 错误日志与用量关联（演示 `client:` 前缀）

```sql
SELECT e.id, e.client_request_id, e.status_code,
       u.model, u.total_cost, u.duration_ms, u.created_at AS usage_created_at
FROM ops_error_logs e
LEFT JOIN usage_logs u
       ON u.request_id = 'client:' || e.client_request_id
      AND u.created_at >= now() - interval '2 hours'
WHERE e.created_at >= now() - interval '1 hour'
  AND e.client_request_id IS NOT NULL
ORDER BY e.created_at DESC
LIMIT 50;
```

### 4. 近 1 小时慢请求按模型汇总（明细表）

```sql
SELECT model,
       COUNT(*) AS requests,
       AVG(duration_ms)::int AS avg_ms,
       MAX(duration_ms) AS max_ms
FROM usage_logs
WHERE created_at >= now() - interval '1 hour'
  AND duration_ms IS NOT NULL
GROUP BY model
ORDER BY requests DESC
LIMIT 50;
```

### 5. 近 6 小时小时用量排行

```sql
SELECT model,
       SUM(requests) AS requests,
       SUM(input_tokens + output_tokens) AS tokens,
       SUM(actual_cost) AS actual_cost
FROM gatex_usage_hourly
WHERE bucket_hour >= date_trunc('hour', now()) - interval '6 hours'
GROUP BY model
ORDER BY requests DESC
LIMIT 50;
```

### 6. 上游账号不可调度/异常状态

```sql
SELECT id, name, platform, type, status, schedulable,
       temp_unschedulable_until, temp_unschedulable_reason,
       rate_limited_at, rate_limit_reset_at, last_used_at
FROM accounts
WHERE deleted_at IS NULL
  AND updated_at >= now() - interval '7 days'
  AND (schedulable = false OR status <> 'active')
ORDER BY updated_at DESC
LIMIT 50;
```

### 7. 投影待处理积压分布

```sql
SELECT reason,
       COUNT(*) AS pending,
       MAX(enqueued_at) AS latest_enqueued,
       MAX(attempts) AS max_attempts
FROM gatex_projection_pending
WHERE enqueued_at >= now() - interval '6 hours'
GROUP BY reason
ORDER BY pending DESC
LIMIT 50;
```

### 8. 定时任务落后或失败状态

```sql
SELECT id, queue, kind, last_status, consecutive_failures,
       last_started_at, last_finished_at, next_run_at, next_window_start
FROM gatex_job_schedules
WHERE enabled = true
  AND updated_at >= now() - interval '7 days'
  AND (next_run_at < now() - interval '5 minutes' OR last_status <> 'ok')
ORDER BY next_run_at NULLS FIRST
LIMIT 50;
```

### 9. 团队与成员状态核对

```sql
SELECT t.id AS team_id, t.code, t.name, t.status AS team_status,
       m.id AS member_id, m.gatex_user_id, m.native_user_id, m.role, m.status AS member_status
FROM gatex_teams t
JOIN gatex_members m ON m.team_id = t.id
WHERE t.deleted_at IS NULL
  AND m.deleted_at IS NULL
  AND t.updated_at >= now() - interval '30 days'
ORDER BY t.id, m.id
LIMIT 50;
```

### 10. 模型授权分布

```sql
SELECT mo.code, mo.platform, mo.status, mo.access, COUNT(g.member_id) AS granted_members
FROM gatex_models mo
LEFT JOIN gatex_model_grants g ON g.model_id = mo.id
WHERE mo.updated_at >= now() - interval '30 days'
GROUP BY mo.id, mo.code, mo.platform, mo.status, mo.access
ORDER BY mo.code
LIMIT 50;
```

### 11. 近 7 天余额划转流水

```sql
SELECT id, kind, amount, actor_native_user_id, from_native_user_id, to_native_user_id, created_at
FROM gatex_balance_transfers
WHERE created_at >= now() - interval '7 days'
ORDER BY created_at DESC
LIMIT 50;
```

### 12. 近 1 小时响应状态与任务标签

```sql
SELECT request_id, api_key_id, status_code, client_aborted, task_macro, app_title, created_at
FROM gatex_response_ids
WHERE created_at >= now() - interval '1 hour'
ORDER BY created_at DESC
LIMIT 50;
```

### 13. 设置项读取（密钥类值自动脱敏）

```sql
SELECT key, value, updated_at
FROM settings
WHERE key IN ('site_name', 'smtp_host', 'smtp_password', 'jwt_secret')
  AND updated_at >= now() - interval '3650 days'
ORDER BY key
LIMIT 20;
```

### 14. 近 7 天活跃 API 密钥（不投影密钥原文）

```sql
SELECT k.id, k.user_id, k.name, k.group_id, k.status, k.last_used_at, k.expires_at
FROM api_keys k
WHERE k.deleted_at IS NULL
  AND k.updated_at >= now() - interval '7 days'
  AND (k.last_used_at >= now() - interval '7 days' OR k.created_at >= now() - interval '7 days')
ORDER BY k.last_used_at DESC NULLS LAST
LIMIT 50;
```

### 15. 只读执行计划（不带 ANALYZE）

```sql
EXPLAIN (FORMAT TEXT)
SELECT id, status_code, created_at
FROM ops_error_logs
WHERE created_at >= now() - interval '1 hour'
ORDER BY created_at DESC
LIMIT 20;
```
