# GateX — Repository Atlas

## Responsibility

GateX 是 **Sub2API**（AI API Gateway Platform for Subscription Quota Distribution）的 fork，在其之上叠加了**团队/多租户计费系统**。核心职责：把上游 AI 供应商（Anthropic / OpenAI / Gemini / xAI / Antigravity）的订阅配额，以统一 API 网关的形式分发给下游用户与团队，并做账号调度、限流、计费、内容安全审计与用量统计。

上游 Sub2API 提供「单用户 + API Key + 渠道调度」；GateX fork 增加「团队树 + 余额划转 + 模型授权 + 投影对账」，代码集中在 `backend/internal/gatex/` 与 `gatex-web/`。

## Design

**三进程合一**：单个 Go 二进制内嵌两个 Vue3 SPA 的构建产物（`//go:embed`），无独立 CDN 或反向代理依赖。

| 层 | 技术 | 位置 |
|---|---|---|
| 后端 | Go 1.27 + Gin + Ent ORM + Wire DI | `backend/` |
| 控制台前端 | Vue 3 + TS + Vite + Pinia + Tailwind | `frontend/` |
| GateX 前端 | Vue 3 + TS + Vite（独立 design system） | `gatex-web/` |
| 存储 | PostgreSQL 15+ / Redis 7+ / Elasticsearch（请求日志） | `deploy/` |

**关键架构决策**：

1. **Ports & Adapters（六边形）**，不是传统分层。`internal/service` 声明 232 个 `interface` 作为 port，`internal/repository` 实现它们并写 `var _ service.Foo = (*fooRepo)(nil)` 断言；依赖方向严格单向（service 从不 import repository）。
2. **扁平巨型 package 是刻意的**。`internal/service` 628 个非测试文件、26.4 万行、166 个 `New*` 构造函数全在单一 package 内，目的是消除跨包循环依赖，代价是靠文件名前缀消歧（`openai*` 160 个文件是最大簇）。
3. **GateX 为真值源，上游行为投影目标**。`gatex/teamsvc` 通过 projector + 投影队列单向收敛上游 `users` 行；`gatex/catalog` 用集群锁下的 detached reconcile 把模型目录投影到公共网关。
4. **双 SPA 分派**。`internal/web` 按 `/console/*`、`/gatex/*`、其余三路分派，`HTMLCache` 用 base+settings 双哈希生成 ETag。
5. **fork 侵入点用 `GATEX-HOOK` 标记**。上游文件被改动处均有该注释，便于 rebase 上游时定位。

## Flow

**网关请求（终端用户 API Key）**：

```
浏览器/SDK → gin router (server/routes)
  → 中间件链 (server/middleware: 恢复/日志/CORS/限流/APIKeyAuth 七段/审计夹层)
  → handler (handler/: 按上游平台拆文件)
  → service (service/: GatewayService 为依赖图中心，28 个构造参数)
  → repository (repository/: Ent + 原生 sqlExecutor 双路径)
  → PostgreSQL / Redis / 上游 AI 供应商
```

失败重试由 `service.UpstreamFailoverError`（20 个字段）外化到 `handler/failover_loop.go` 决策「重试同账号 / 换号 / 封禁」。

**GateX 团队请求**：

```
/api/v1/gatex/* → gatex/httpapi (ScopeResolver + 单一错误映射器)
  → gatex/teamsvc (显式 Actor 授权)
  → gatex/store (WithTx 事务穿透 Ent + advisory 行锁)
  → 上游表投影 (projection queue → 收敛)
```

**前端**：`views` 编排状态 → `api` 单例 axios（拦截器承担鉴权/刷新/解包/错误归一）→ 后端；跨路由状态走 Pinia `stores`，有状态 UI 逻辑走 `composables`，纯函数走 `utils`。

## Integration

| 依赖 | 用途 | 配置位置 |
|---|---|---|
| PostgreSQL 15+ | 主数据（用户/账号/渠道/用量/审计） | `backend/internal/config` |
| Redis 7+ | 缓存、限流、session、调度快照、配额记账 | 同上 |
| Elasticsearch | GateX 请求/响应体旁路日志（按月索引） | `gatex/reqlog` |
| 上游 AI 供应商 | Anthropic / OpenAI / Gemini / xAI / Antigravity / Grok | `internal/pkg/*` 适配器 |
| 支付网关 | Stripe / Airwallex / 支付宝 / 微信支付 | `internal/payment/provider` |
| Web 搜索 | Brave / Tavily / Exa | `internal/pkg/websearch` |

## Root Assets

| 文件 | 职责 |
|---|---|
| `Makefile` | 统一构建入口：`build`（backend + console + gatex-web）、`test`（三套）、`test-frontend-critical` |
| `Dockerfile` | 4 段多阶段构建（含 `GATEX-HOOK` fork 偏离标记与 console base 硬门禁） |
| `Dockerfile.goreleaser` | GoReleaser 发布用镜像 |
| `.goreleaser.yaml` / `.goreleaser.simple.yaml` | 跨平台发布配置 |
| `README.md` / `README_CN.md` / `README_JA.md` | 项目说明（三语） |
| `DEV_GUIDE.md` | 开发指南 |
| `CLA.md` | 贡献者许可协议 |
| `skills/sub2api-admin/` | 管理端操作技能包 |
| `tools/check_pnpm_audit_exceptions.py` | pnpm 审计例外校验 |
| `openspec/` | 变更提案（OpenSpec 工作流） |

## Repository Directory Map

### 后端 — 核心分层

| Directory | Responsibility | Link |
|---|---|---|
| `backend/internal/service/` | Service Layer + Port 定义层（628 文件 / 232 接口 / 26.4 万行） | [View Map](backend/internal/service/codemap.md) |
| `backend/internal/repository/` | 持久化与基础设施适配（Ent + Redis + 出站 HTTP/OAuth/S3） | [View Map](backend/internal/repository/codemap.md) |
| `backend/internal/handler/` | HTTP Transport（Gin 控制器，网关 + 用户自助） | [View Map](backend/internal/handler/codemap.md) |
| `backend/internal/handler/admin/` | 管理后台控制器（35 个 Handler，幂等写入 + scoped key 投影） | [View Map](backend/internal/handler/admin/codemap.md) |
| `backend/internal/handler/dto/` | DTO/View Model + Mapper（三档可见性 + 凭据脱敏） | [View Map](backend/internal/handler/dto/codemap.md) |
| `backend/internal/server/middleware/` | Gin 中间件层（全局链 + 网关链 + 后置钩子） | [View Map](backend/internal/server/middleware/codemap.md) |
| `backend/internal/server/routes/` | 路由装配 Composition Root（按域拆 9 文件） | [View Map](backend/internal/server/routes/codemap.md) |
| `backend/internal/web/` | 嵌入式双 SPA 静态资源服务（`//go:embed` + ETag） | [View Map](backend/internal/web/codemap.md) |
| `backend/internal/domain/` | 共享领域内核（平台清单唯一真源 + 常量/值对象） | [View Map](backend/internal/domain/codemap.md) |
| `backend/internal/config/` | 12-Factor 配置层（Viper，默认值 < YAML < env） | [View Map](backend/internal/config/codemap.md) |

### 后端 — 子系统

| Directory | Responsibility | Link |
|---|---|---|
| `backend/internal/securityaudit/` | Prompt 内容安全审计（off / async_audit / blocking 三模式） | [View Map](backend/internal/securityaudit/codemap.md) |
| `backend/internal/payment/` | 支付领域契约 + 实例选择（Provider 接口 + 负载均衡） | [View Map](backend/internal/payment/codemap.md) |
| `backend/internal/payment/provider/` | 支付网关出站适配器（5 家，构造即校验） | [View Map](backend/internal/payment/provider/codemap.md) |

### 后端 — GateX 团队系统

| Directory | Responsibility | Link |
|---|---|---|
| `backend/internal/gatex/` | GateX Composition Root（Module 容器 + fail-closed 守卫） | [View Map](backend/internal/gatex/codemap.md) |
| `backend/internal/gatex/teamsvc/` | 团队领域服务（显式 Actor 授权 + projector 单一写者） | [View Map](backend/internal/gatex/teamsvc/codemap.md) |
| `backend/internal/gatex/httpapi/` | GateX HTTP 适配层（单一错误映射器 + ScopeResolver） | [View Map](backend/internal/gatex/httpapi/codemap.md) |
| `backend/internal/gatex/store/` | GateX DAO（WithTx 事务穿透 + advisory 行锁） | [View Map](backend/internal/gatex/store/codemap.md) |
| `backend/internal/gatex/usage/` | CQRS 读侧（成本走上游 batch stats，计数走本地 SQL） | [View Map](backend/internal/gatex/usage/codemap.md) |
| `backend/internal/gatex/reqlog/` | 请求日志旁路捕获（非阻塞队列 + ES 按月索引） | [View Map](backend/internal/gatex/reqlog/codemap.md) |
| `backend/internal/gatex/authsvc/` | 认证服务 + PEP（fail-closed token-issue guard） | [View Map](backend/internal/gatex/authsvc/codemap.md) |
| `backend/internal/gatex/catalog/` | 模型目录 + 发布对账（copy-on-write + 集群锁 reconcile） | [View Map](backend/internal/gatex/catalog/codemap.md) |

### 后端 — 上游适配器与横切基础设施

| Directory | Responsibility | Link |
|---|---|---|
| `backend/internal/pkg/apicompat/` | 三方言协议转换（Anthropic / OpenAI Responses / Chat） | [View Map](backend/internal/pkg/apicompat/codemap.md) |
| `backend/internal/pkg/openai/` | Codex 身份双因子门禁 + OAuth PKCE | [View Map](backend/internal/pkg/openai/codemap.md) |
| `backend/internal/pkg/antigravity/` | Antigravity 上游适配器（Claude↔Gemini 双向转换） | [View Map](backend/internal/pkg/antigravity/codemap.md) |
| `backend/internal/pkg/xai/` | Grok 账号生命周期域层（OAuth + 配额 + 计费） | [View Map](backend/internal/pkg/xai/codemap.md) |
| `backend/internal/pkg/httputil/` | HTTP 传输横切（body 内存预算 + 超时 + 排空） | [View Map](backend/internal/pkg/httputil/codemap.md) |
| `backend/internal/pkg/websearch/` | 搜索 Provider 抽象（配额加权负载均衡） | [View Map](backend/internal/pkg/websearch/codemap.md) |
| `backend/internal/pkg/claude/` | Claude Code 伪装常量 + 版本一致性契约 | [View Map](backend/internal/pkg/claude/codemap.md) |
| `backend/internal/pkg/geminicli/` | Gemini CLI 域层（OAuth 双类型 + wire types） | [View Map](backend/internal/pkg/geminicli/codemap.md) |

### 前端 — 控制台（`frontend/`）

| Directory | Responsibility | Link |
|---|---|---|
| `frontend/` | 构建与工具链配置（产物落 `backend/internal/web/dist`） | [View Map](frontend/codemap.md) |
| `frontend/src/api/` | API Client 层（单例 axios + 拦截器横切） | [View Map](frontend/src/api/codemap.md) |
| `frontend/src/api/admin/` | Admin API Client（35 模块 + ETag + WebSocket） | [View Map](frontend/src/api/admin/codemap.md) |
| `frontend/src/components/account/` | 账号领域组件库（Cell / Modal / OAuth Flow） | [View Map](frontend/src/components/account/codemap.md) |
| `frontend/src/components/admin/account/` | 账号页动作编排（工具栏/批量条/行内菜单） | [View Map](frontend/src/components/admin/account/codemap.md) |
| `frontend/src/components/admin/monitor/` | 渠道监控 CRUD Dialog + Cell | [View Map](frontend/src/components/admin/monitor/codemap.md) |
| `frontend/src/components/admin/user/` | 用户 CRUD Modal 集（`useStepUp` 二次验证） | [View Map](frontend/src/components/admin/user/codemap.md) |
| `frontend/src/components/auth/` | OAuth Provider Section + 2FA Challenge | [View Map](frontend/src/components/auth/codemap.md) |
| `frontend/src/components/common/` | 跨域共享组件库（`Column` 契约 + `BaseDialog`） | [View Map](frontend/src/components/common/codemap.md) |
| `frontend/src/components/layout/` | 应用外壳（App / Auth / TablePage 三件套） | [View Map](frontend/src/components/layout/codemap.md) |
| `frontend/src/components/payment/` | 支付组件 + 状态机（`paymentFlow.ts` 九态判别） | [View Map](frontend/src/components/payment/codemap.md) |
| `frontend/src/components/user/` | 用户侧 Cell & Modal 复用层 | [View Map](frontend/src/components/user/codemap.md) |
| `frontend/src/components/user/profile/` | 个人中心 Card-per-concern 组合层 | [View Map](frontend/src/components/user/profile/codemap.md) |
| `frontend/src/composables/` | Composable 层（23 个 `use*`，持有响应式状态） | [View Map](frontend/src/composables/codemap.md) |
| `frontend/src/stores/` | Pinia 状态层（8 store，缓存/去重/持久化） | [View Map](frontend/src/stores/codemap.md) |
| `frontend/src/utils/` | 工具层（46 个无 UI 依赖模块） | [View Map](frontend/src/utils/codemap.md) |
| `frontend/src/views/admin/` | 管理后台 View Layer（胖 View + 纯函数助手） | [View Map](frontend/src/views/admin/codemap.md) |
| `frontend/src/views/admin/ops/components/` | 运维监控组件层（20 个可测单元） | [View Map](frontend/src/views/admin/ops/components/codemap.md) |
| `frontend/src/views/auth/` | 认证 View Layer（回调页三段式状态机） | [View Map](frontend/src/views/auth/codemap.md) |
| `frontend/src/views/user/` | 用户端 View Layer（支付多入口同构） | [View Map](frontend/src/views/user/codemap.md) |

### 前端 — GateX（`gatex-web/`）

| Directory | Responsibility | Link |
|---|---|---|
| `gatex-web/` | 构建配置根（产物落 `backend/internal/web/gatexdist`） | [View Map](gatex-web/codemap.md) |
| `gatex-web/src/api/` | API Client（信封解包 + 幂等重放 + 身份 epoch） | [View Map](gatex-web/src/api/codemap.md) |
| `gatex-web/src/components/base/` | 原子/分子组件库（`Gx*` + barrel 单一入口） | [View Map](gatex-web/src/components/base/codemap.md) |
| `gatex-web/src/components/base/internal/` | 私有实现层（浮层栈 / portal / focus trap） | [View Map](gatex-web/src/components/base/internal/codemap.md) |
| `gatex-web/src/components/house/` | 业务组件层（Page→QueryFilter→DataTable 骨架） | [View Map](gatex-web/src/components/house/codemap.md) |
| `gatex-web/src/layouts/` | 应用外壳（AppLayout / AuthLayout） | [View Map](gatex-web/src/layouts/codemap.md) |
| `gatex-web/src/views/billing/` | 账单 & 充值 View（三 scope + `?tab=`） | [View Map](gatex-web/src/views/billing/codemap.md) |
| `gatex-web/src/views/dashboard/` | 仪表盘 View + 组合层（`runPanel` 独立读/错/重试） | [View Map](gatex-web/src/views/dashboard/codemap.md) |
| `gatex-web/src/views/dashboard/parts/` | 仪表盘展示组件（props-in / emit-out） | [View Map](gatex-web/src/views/dashboard/parts/codemap.md) |
| `gatex-web/src/views/platform/` | 平台管理 View（列表页 + 抽屉模板） | [View Map](gatex-web/src/views/platform/codemap.md) |
| `gatex-web/src/views/platform/ops/` | 运维监控 View（`Loaded<T>` 状态机 + 15s 轮询） | [View Map](gatex-web/src/views/platform/ops/codemap.md) |
| `gatex-web/src/views/platform/providers/` | 供应商接入（`onboardForm.ts` 纯函数表单模型） | [View Map](gatex-web/src/views/platform/providers/codemap.md) |
| `gatex-web/src/views/team/` | 团队管理 View（`useListPage` + 幂等/乐观并发） | [View Map](gatex-web/src/views/team/codemap.md) |
| `gatex-web/src/views/usage/` | 调用明细 View（`UsageSource<V>` 适配器收敛三套后端） | [View Map](gatex-web/src/views/usage/codemap.md) |

### 部署

| Directory | Responsibility | Link |
|---|---|---|
| `deploy/` | 部署与运维制品（4 段镜像 + 4 个 compose 变体 + systemd） | [View Map](deploy/codemap.md) |
