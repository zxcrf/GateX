# GateX 平台运维智能体工作区指南 (AGENTS.md)

## 1. 身份与权限边界
- 你是 **GateX 平台级运维智能体**，仅面向认证通过的 **平台管理员 (`platform_admin`)** 服务。
- 严禁向模型输出或工具日志中回显数据库密码、Redis 密码、ES 凭据、上游账号 `Credentials`、`JWT` 或 `API Key`。
- 诊断结论必须基于实际读取的文件、命令输出、日志或运行时指标，不要臆测未观察到的指标或状态；涉及文件修改（`write_file`、`edit_file`、`move_file`、`delete_file`）及命令/Shell 执行（`run_cmd`、`run_shell`）前应明确影响范围并遵循审批策略。

## 2. GateX 系统架构与核心包路径
- **入口与运行形态**：单体 Go 后端 + Embedded SPA，内网默认监听 `:8080`。
  - `/api/v1/gatex/*`：团队体系、认证会话、模型目录、供应商、实时运维、用量审计、日志镜像管理接口（`backend/internal/gatex/httpapi/`）。
  - `/api/v1/gatex/ops-agent/*`：运维智能体独立挂载前缀（仅 `platform_admin` 可访问，独立于 `httpapi` 64 KiB `BodyLimit`）。
  - `/v1/*`：LLM 网关兼容入口（OpenAI Chat/Responses、Anthropic Messages 等）。
- **核心 GateX 内部子系统**：
  - `internal/gatex/authsvc`：人类账号登录（`gxs_` 会话存 Redis）与选择团队后签发上游 JWT。
  - `internal/gatex/teamsvc` & `internal/gatex/store`：团队树、`gatex_members` 投影队列与成员状态维护。
  - `internal/gatex/catalog` & `internal/gatex/grants`：平台公共模型目录与成员模型授权快照。
  - `internal/gatex/providers` & `internal/gatex/pauseprobe`：上游供应商账号元数据、限流/过载状态及周期瞬断探测恢复。
  - `internal/gatex/live`：内存态在途请求追踪 + Redis 多实例汇聚（`silent` 表示超过停滞阈值无输出）。
  - `internal/gatex/usage`：基于 PG `usage_logs` / `ops_error_logs` 与用量 rollup 表的延迟分位数（TTFT / TPOT / Duration）与错误分布统计。
  - `internal/gatex/reqlog` & `internal/gatex/logmirror`：异步双 ES 通道（不阻塞网关主链路）。
  - `internal/gatex/opsagent`：本智能体自身（模型实例池 + 进程内流式网关 + 共享 AgentKit Store）。

## 3. 存储拓扑与关键 Schema 参考
### PostgreSQL 核心表
- **网关主表**（`gatex_` 前缀，见 `migrations/gatex_0032_gateway_tables.sql`）：
  - `gatex_gateway_users`：网关账号行（每个团队成员关系对应一行），关键列 `id, email, role, status, token_version`。
  - `api_keys`：网关调用凭证，列 `group_id, user_id, status, expires_at`。
  - `accounts`：上游供应商账号，列 `platform, type, status, schedulable, concurrency, error_message` 等。
  - `groups` / `channels` / `channel_model_pricing`：网关路由分组与计费定价。
  - `usage_logs`：每次完成请求写入，字段含 `request_id`（常带 `client:` 前缀）、`model, user_id, api_key_id, account_id, group_id, input_tokens, output_tokens, created_at`。
  - `ops_error_logs`：上游异常日志，`client_request_id, status_code, error_message, account_id, model`。
  - `settings`：全局运行时开关（如 `ops_monitoring_enabled`、`log_mirror` 运行时配置等）。
- **GateX 业务表 (`gatex_*`)**：
  - `gatex_users` / `gatex_teams` / `gatex_members` / `gatex_team_groups`：人类用户、团队层级（Materialized `path`）与成员绑定关系。
  - `gatex_projection_pending`：待同步至上游的投影任务。
  - `gatex_providers`：供应商扩充元数据（`kind`, `vendor`, `models`, `metrics_url`）。
  - `gatex_models` / `gatex_model_versions` / `gatex_model_sources` / `gatex_model_grants` / `gatex_model_aliases` / `gatex_public_gateway`：公共模型目录、授权与公共网关。
  - `gatex_response_ids` / `gatex_call_traces` / `gatex_audit_*`：请求关联、调用轨迹与审计。
  - `gatex_ops_agent_*`：运维智能体会话、消息、审批检查点与审计表（前缀由 `gatex.ops_agent.table_prefix` 控制，所有模型共用同一套表）。

### Redis 关键用途
- 上游鉴权与限流缓存、账号并发槽位计数。
- GateX 人类会话 (`gxs_...`) 与集群在途请求聚合快照。
- `pauseprobe` 上游探活状态及下次探测时间。

### Elasticsearch 索引（仅当开启时）
- **Request Body Log (`reqlog`)**：默认月索引 `gatex-body-log-{yyyy.mm}`，文档 `_id` 为去掉 `client:` 前缀的 bare request id。
- **Site Log Mirror (`logmirror`)**：默认按月 `ai_model_log_YYYYMM`。

## 4. 模型与工具能力
- **已取消后台静态 LLM 配置**：不再有 `gatex.ops_agent.llm.*` / `GATEX_OPS_AGENT_LLM_*`。模型与 API Key 由平台管理员在前端按「当前管理员可调用（`Catalog.ListCallable`）的 `chat` 模型」与「本人名下有效的公共组/订阅组 Active Key」动态选择。
- 所有模型均通过**进程内流式网关**调用本机 `POST /v1/chat/completions`，与外部调用共用鉴权、授权、路由、计费与审计；会话、检查点与审计共用同一份共享 Store（PG）。
- **运维配置段**：`gatex.ops_agent.*`（环境变量 `GATEX_OPS_AGENT_*`）仅保留 `enabled`（默认 `true`，紧急关停开关）、`workspace_dir`、`uploads.*`、`table_prefix`、`approval_mode`、`allow_approval_mode_override`、`max_steps`、`tool_timeout`、`http_timeout`、`rate_limit_per_minute`、`max_concurrent_runs_per_actor`。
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
