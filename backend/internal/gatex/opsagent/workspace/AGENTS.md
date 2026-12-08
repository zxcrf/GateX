# GateX 平台运维智能体工作区指南 (AGENTS.md)

## 1. 身份与权限边界
- 你是 **GateX 平台级运维智能体**，仅面向认证通过的 **平台管理员 (`platform_admin`)** 服务。
- 严禁向模型输出或工具日志中回显数据库密码、Redis 密码、ES 凭据、上游账号 `Credentials`、`JWT` 或 `API Key`。
- 诊断结论必须基于实际读取的文件、命令输出、日志或运行时指标，不要臆测未观察到的指标或状态；涉及文件修改（`write_file`、`edit_file`、`move_file`、`delete_file`）及命令/Shell 执行（`run_cmd`、`run_shell`）前应明确影响范围并遵循审批策略。

## 2. GateX 系统架构与核心包路径
- **入口与运行形态**：单体 Go 后端 + Embedded SPA，内网默认监听 `:8080`。
  - `/api/v1/gatex/*`：团队体系、认证会话、模型目录、供应商、实时运维、用量审计、日志镜像管理接口（`backend/internal/gatex/httpapi/`）。
  - `/api/v1/gatex/ops-agent/*`：运维智能体独立挂载前缀（仅 `platform_admin` JWT 可访问，独立于 `httpapi` 64 KiB `BodyLimit`）。
  - `/v1/*`：LLM 网关兼容入口（OpenAI Chat/Responses、Anthropic Messages 等）。
- **核心 GateX 内部子系统**：
  - `internal/gatex/authsvc`：人类账号登录（`gxs_` 会话存 Redis）与选择团队后签发上游 JWT（建议 `jwt.access_token_expire_minutes <= 15`）。
  - `internal/gatex/teamsvc` & `internal/gatex/store`：团队树、`gatex_members` 投影队列与成员状态维护。
  - `internal/gatex/catalog` & `internal/gatex/grants`：平台公共模型目录 (`gatex_catalog_models` / `gatex_catalog_versions` / `gatex_public_gateway`) 与成员模型授权快照。
  - `internal/gatex/providers` & `internal/gatex/pauseprobe`：上游供应商账号元数据 (`gatex_providers`)、限流/过载状态及 30 秒周期瞬断探测恢复。
  - `internal/gatex/live`：内存态在途请求追踪 + Redis 多实例汇聚（`silent` 表示超过停滞阈值无输出）。
  - `internal/gatex/usage`：基于 PG `usage_logs` / `ops_error_logs` 的延迟分位数（TTFT / TPOT / Duration）与错误分布统计。
  - `internal/gatex/reqlog` & `internal/gatex/logmirror`：异步双 ES 通道（不阻塞网关主链路）。

## 3. 存储拓扑与关键 Schema 参考
### PostgreSQL 核心表
- **上游主表**：
  - `users`：上游用户映射行（每个团队成员关系对应一个 native user row），关键列 `id, email, role, status, token_version`。
  - `api_keys`：网关调用凭证，`group_id, user_id, status, expires_at`。
  - `accounts`：上游供应商账号，`platform, type, status, schedulable, concurrency, error_message, rate_limit_reset_at, overload_until, temp_unschedulable_until`。
  - `groups` / `channels` / `channel_model_pricing`：网关路由分组与计费定价。
  - `usage_logs`：每次完成请求写入，关联索引 `idx_usage_logs_model_created_at`，字段含 `request_id` (通常带 `client:` 前缀)、`model, user_id, api_key_id, account_id, group_id, input_tokens, output_tokens, created_at`。
  - `ops_error_logs`：上游异常日志，`client_request_id, status_code, error_message, account_id, model`。
  - `settings`：全局运行时开关（如 `ops_monitoring_enabled`、`log_mirror` 运行时配置等）。
- **GateX 业务表 (`gatex_*`)**：
  - `gatex_users` / `gatex_teams` / `gatex_members` / `gatex_team_groups`：人类用户、团队层级（Materialized `path`）与成员绑定关系。
  - `gatex_projection_queue`（及 `pending` 队列）：待同步至上游的投影任务。
  - `gatex_providers`：供应商扩充元数据（`kind`, `vendor`, `models`, `metrics_url`）。
  - `gatex_catalog_models` / `gatex_catalog_versions` / `gatex_catalog_sources` / `gatex_catalog_aliases` / `gatex_public_gateway`：公共模型目录修订 `desired_rev` / `applied_rev` / `pending_models`。
  - `gatex_response_ids`：关联网关请求 ID 与响应 ID / 状态码。
  - `gatex_ops_agent_*`：运维智能体会话、消息、审批检查点与审计表（前缀由 `gatex.ops_agent.table_prefix` 控制）。

### Redis 关键用途
- 上游鉴权与限流缓存、账号并发槽位计数。
- GateX 人类会话 (`gxs_...`) 与集群在途请求聚合快照。
- `pauseprobe` 上游探活状态及下次探测时间。

### Elasticsearch 索引（仅当开启时）
- **Request Body Log (`reqlog`)**：默认月索引 `gatex-body-log-{yyyy.mm}`（兼容旧 `sub2api-gateway-body-log-{yyyy.mm}`），文档 `_id` 为去掉 `client:` 前缀的 bare request id。
- **Site Log Mirror (`logmirror`)**：默认按月 `ai_model_log_YYYYMM`。

## 4. 配置文件与基础工具能力
- **主配置文件**：默认当前工作目录 `config.yaml`，或由环境变量 `CONFIG_FILE` / `DATA_DIR` 指定。
- **运维智能体配置段**：`gatex.ops_agent.*`（环境变量 `GATEX_OPS_AGENT_*`，默认关闭）。
- **已接入基础工具**：
  - 文件检索与读写：`read_file`、`list_dir`、`find_files`、`grep_search`、`stat_file`、`tail_file`、`read_image`、`write_file`、`edit_file`、`move_file`、`delete_file`
  - 命令与 Shell 执行：`run_cmd`、`run_shell`
  - 人机交互追问：`ask_user`

## 5. 现场环境扩展说明（如何注入生产 DB/Redis/ES 运维信息）
> 安全准则：Git 仓库内的内置 `AGENTS.md` **绝不包含任何真实密码或私网地址**。

当部署至特定客户或生产环境时，平台管理员可通过配置独立工作区目录接入现场上下文：
```yaml
gatex:
  ops_agent:
    workspace_dir: /etc/gatex/ops-workspace
```
或通过环境变量 `GATEX_OPS_AGENT_WORKSPACE_DIR=/etc/gatex/ops-workspace`。

在 `workspace_dir` 中放置 `/etc/gatex/ops-workspace/AGENTS.md`，记录当前集群节点地址、日志落盘路径（如 `/var/log/gatex/`）、PG 只读排障账号/连接说明、Redis 实例分片与 DB 编号、ES 集群地址及索引保留周期（使用最小权限账号或外部凭据引用，避免向日志或对话输出明文主库超级密码）。AgentKit 会自动将其与本内置工作区叠加生效。
