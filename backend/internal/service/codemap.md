# backend/internal/service/

## Responsibility

**Service Layer**（业务逻辑核心），同时承担 **Port 定义层** 的角色。整个目录是单一 Go package `service`：628 个非测试 `.go` 文件、约 26.4 万行、232 个 `interface`、166 个 `New*` 构造函数。扁平巨型目录是刻意的——所有业务服务共享同一 package，避免跨包循环依赖，代价是命名必须靠前缀消歧。

职责边界：

- **AI 网关代理**：请求解析、账号调度、上游转发、协议转换（Anthropic Messages / OpenAI Chat Completions / Responses / Gemini / Grok / Bedrock）、SSE 流式桥接、failover。
- **账号与凭据生命周期**：OAuth/API Key 账号、token 刷新、配额与限流状态、影子账号、模型映射。
- **计费与用量**：定价解析、成本计算、扣费、用量日志、订阅与配额。
- **运营面**：Ops 监控/告警/清理、渠道监控、支付、后台管理、备份、插件运行时。
- **Port 定义**：`AccountRepository`、`UsageLogRepository`、`GatewayCache`、`SchedulerCache`、`HTTPUpstream`、`OpsRepository` 等接口全部声明在此，由 `internal/repository`、`internal/pkg`、`cmd/server` 实现。

## Design

### 架构模式

**Ports & Adapters（六边形）**。依赖方向是 `handler → service ← repository`：`internal/repository` 有 290 个文件 `import service`，但只为实现 `service.XxxRepository` 接口并写 `var _ service.Foo = (*fooRepo)(nil)` 编译期断言；service 从不 import repository。缓存、上游 HTTP、对象存储、加解密同理。

**Constructor Injection + wire**。166 个 `New*` 显式接收依赖，`wire.go` 提供 `Provide*` 包装（处理可选依赖、初始化失败降级），`cmd/server/wire_gen.go` 是生成产物。`GatewayService` 构造函数有 28 个参数，是依赖图的中心节点。

**极少数进程级全局钩子**：`gatex_hook.go` 用 `atomic.Pointer[GatexTokenGuard]` 安装登录守卫（fail-closed 语义），`gatex_settings.go` 提供按 key 局部写 settings 的旁路。这是 GateX fork 对上游的侵入点，其余全部走注入。

### 按前缀划分的功能簇

| 前缀 | 非测试文件 | 职责 |
|---|---|---|
| `openai*` | 160 | 最大簇。OpenAI/Codex 网关（`openai_gateway_*`）、WS 池与 v2 透传（`openai_ws_*`）、Codex 身份伪装与指纹、Responses/Chat/Messages 三向桥接、图片、配额重置、调度器 |
| `ops*` | 38 | 可观测性：错误日志、系统日志、实时流量、趋势、告警评估、健康分、清理执行器、定时报表 |
| `gemini*` / `grok*` / `antigravity*` / `claude*` / `anthropic*` | 25/24/21/5/4 | 各 provider 的 OAuth、token provider/refresher、quota fetcher、上游 URL、错误映射、协议兼容层 |
| `gateway*` | 25 | provider 无关的 Anthropic 主链路：`Forward`、`ForwardAsChatCompletions`、`ForwardAsResponses`、调度、计费阻断、websearch 模拟 |
| `payment*` | 19 | 订单生命周期、履约、退款、webhook、配置计划、货币与金额 |
| `channel*` | 18 | 渠道 CRUD、可用性、监控（v1/v2）、SSRF 校验、模板 |
| `account*` | 16 | `Account` 聚合根、`AccountService`、凭据持久化/脱敏、调度阈值、用量统计、测试服务 |
| `batch*` | 14 | 批量图片任务：队列、worker、provider（Gemini/Vertex）、结算、下载限流 |
| `user*` / `auth*` / `api_key*` | 13/7/6 | 用户与属性、OAuth 登录流、API Key 鉴权缓存（ristretto L1 + Redis L2 + singleflight） |
| `setting*` | 10 | 系统设置读写、公开视图、功能开关、面板限流 |
| `usage*` / `billing*` / `subscription*` | 9/7/4 | 用量日志与 worker pool、定价与成本、订阅维护 |
| `ratelimit*` | 6 | 429/超时/403 计数、临时不可调度、provider 特化（Bedrock/Cline/CN/Ollama） |
| `scheduler*` | 4 | `SchedulerSnapshotService` + `SchedulerCache` + outbox 事件 |
| `plugin*` | 6 | 插件 manifest/包安装/运行时/宿主服务 |
| `content*` | 7 | 内容审核引擎、关键词匹配、脱敏 |
| `image*` / `upstream*` / `model*` / `group*` | 8/7/5/6 | 图片计费与存储、上游路径守卫与协议路由、模型定价解析、分组容量与白名单 |
| `custom*` | 11 | 上游定制扩展（admin key 事务/统计/Codex 导入、渠道时段定价、分组用量汇总） |
| `gatex*` | 3 | GateX fork 专属钩子 |

### 关键抽象

- **Provider 三元组**：`ProviderProfile`（静态端点/分流规则，`provider_profile.go`）、`ProviderRefreshPolicy`（刷新失败策略，`refresh_policy.go`）、`*TokenProvider` + `*TokenRefresher`（每 provider 一套，共享 `OAuthRefreshExecutor` 分布式锁）。
- **调度**：`SchedulerSnapshotService` 维护 Redis 快照，`SchedulerCache` 用 bucket + write token + tombstone 做代际隔离；变更通过 `SchedulerOutboxRepository` 事件（`account_changed` / `full_rebuild` 等）驱动重建。
- **Failover 契约**：`UpstreamFailoverError`（`gateway_service.go:772`）是 service 与 handler 之间的错误协议，携带 `RetryableOnSameAccount`、`RequestScopedTransient`、`Stage/Scope/Reason`、`NextAccountAction` 等字段，决定重试还是换号。
- **缓存分层**：`GatewayCache`（粘性会话、reasoning 缓存、Grok 视频计费快照）、`BillingCache`、`ConcurrencyCache`、`APIKeyCache`，全部接口化以便测试替身。

### 命名约定

`<前缀>_<子域>_<关注点>.go`；测试与被测文件同名加 `_test.go`（1018 个测试文件，占目录 62%）。`*_port.go` 标记纯接口文件。`*_models.go` 只放 DTO。

## Flow

以一次 Anthropic Messages 请求为例：

1. **Ingress**：`internal/handler/gateway_handler.go` 完成 API Key 鉴权（`APIKeyService`）、解析为 `ParsedRequest`（`gateway_request.go`，含 model/stream/system range/thinking）。
2. **选号**：`GatewayService.SelectAccountWithLoadAwareness`（`gateway_scheduling.go:100`）→ 读 `SchedulerSnapshotService` 快照 → 粘性会话命中（`GatewayCache.GetSessionAccountID`）→ 负载/优先级/利润门筛选 → 返回 `AccountSelectionResult`。OpenAI 侧走 `OpenAIAccountScheduler.Select`（`openai_account_scheduler.go:124`）。
3. **转发**：`GatewayService.Forward`（`gateway_forward.go:122`）按账号类型分派——Anthropic API Key 透传、Bedrock 签名、OAuth 原生、websearch 模拟；构造上游请求后经 `HTTPUpstream.Do/DoWithTLS`（TLS 指纹伪装）发出。OpenAI 侧对应 `OpenAIGatewayService.Forward`，WS 路径经 `openai_ws_v2.RunEntry` 做双向隧道中继。
4. **响应**：`gateway_upstream_response.go` 处理 SSE 增量、usage 提取、模型名回写；错误转成 `UpstreamFailoverError` 抛回 handler。
5. **Failover**：`handler/failover_loop.go` 消费该错误，决定同账号重试（指数退避，上限 8s）、换号（`excludedIDs` 累积）或耗尽；必要时调 `TempUnscheduleRetryableError` 临时封禁账号。
6. **结算**：`GatewayService.RecordUsage`（`gateway_usage_billing.go:662`）→ `BillingService.CalculateCostUnified` 算成本 → 写 `UsageLog`（worker pool 异步）→ 扣用户余额/订阅/API Key 配额 → 失效鉴权缓存。

## Integration

**上游依赖**（service → 外部）：`internal/config`（438 处）、`internal/pkg/errors`、`internal/pkg/logger`、`internal/domain`（平台常量、模型白名单）、`internal/payment`、`internal/pkg/{openai,xai,claude,antigravity,tlsfingerprint,apicompat}`。

**下游消费者**（→ service）：`internal/handler`（183 文件）、`internal/handler/admin`（154）、`internal/server/middleware`（34，主要用 `APIKey`/`User`/`Group`/`SettingService`）、`internal/server/routes`（28）、`internal/gatex/*`（teamsvc/authsvc/usage/providers）、`internal/managementmcp`、`internal/securityaudit`、`cmd/server`。

**实现方**（实现 service 的 port）：`internal/repository`（ent + sql.DB + Redis）、`internal/pkg/httpclient`（`HTTPUpstream`）、`cmd/server/wire_gen.go`（装配）。

**对外 API 面**：HTTP 路由由 `internal/server/routes` 注册，service 不感知 gin 路由；少数方法直接收 `*gin.Context`（`Forward`、`ForwardCountTokens`）以便写 SSE 与读请求头，这是该层唯一的框架泄漏。

**事件/钩子**：`SchedulerOutboxEvent*` 常量（DB outbox 表驱动跨实例调度失效）、`SettingService.onUpdate` 回调（设置变更后清缓存）、`SetGatexTokenGuard`（登录守卫）、`PluginManager` 的 reconcile 循环。

**子目录**：`openai_ws_v2/` 是独立 package（`FrameConn` 抽象 + Caddy reverseproxy 风格双向中继，被 `openai_ws_client.go` 与 `openai_ws_v2_passthrough_adapter.go` 引用）；`prompts/` 存放 Codex/OpenCode 工具重映射的参考 prompt 文本，不被 Go 代码编译或加载；`testdata/` 为测试夹具。
