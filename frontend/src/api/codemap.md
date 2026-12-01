# frontend/src/api/

## Responsibility

前端唯一的 HTTP 访问层（API Client Layer）。把后端 `/api/v1` 的 REST 契约封装为按领域划分的 TypeScript 模块，向上为 views / stores / composables 提供强类型函数；同时集中承担横切关注点：鉴权头注入、token 刷新、统一响应解包、错误归一化、i18n 与 timezone 透传、UI 来源标记。

## Design

- **单例 Axios 实例**：`client.ts` 导出 `apiClient`（`withCredentials: true`、30s timeout、`baseURL = getAPIBaseURL()`）。所有模块共用，禁止各自 `axios.create`。
- **模块三件套命名约定**：每个领域文件导出 `async function xxx()` 具名函数 + 聚合对象 `xxxAPI = { ... }` + `export default xxxAPI`；DTO `interface` 与函数同文件声明，跨模块复用的类型下沉到 `@/types`。
- **响应信封解包**：后端统一 `{ code, message, data }`。`code === 0` 时拦截器把 `response.data` 替换为 `data`，业务层拿到裸数据；`code !== 0` 直接 reject 结构化错误。
- **错误归一化契约**：reject 对象固定形状 `{ status, code, message, reason, metadata, retry_after_seconds }`，`status: 0` 表示网络错误。调用方用 `@/utils/apiError` 的 `extractApiErrorMessage` / `extractApiErrorCode` 消费。
- **URL 构造集中化**：`url.ts` 提供 `getAPIBaseURL()`（读 `VITE_API_BASE_URL`，默认 `/api/v1`）、`buildApiUrl()`（同源 API 路径）、`buildGatewayUrl()`（网关 origin + 路径，供直连网关场景）。
- **UI 来源标记**：`adminUIRequest.ts` 定义 `X-Admin-UI-Request` / `X-User-UI-Request` 头与 `isUserTimingAPIPath()` 白名单（与后端 `isUserTimingPath` 对齐），供后端区分面板来源与 Server-Timing 采样。

### 文件清单（24 个源文件）

| 分组 | 文件 | 职责 |
|---|---|---|
| 基础设施 | `client.ts` / `url.ts` / `adminUIRequest.ts` / `tokenRefresh.ts` / `index.ts` | Axios 实例与拦截器、base URL、来源头、刷新单飞、barrel |
| 认证 | `auth.ts` / `totp.ts` / `passkey.ts` | 登录注册、OAuth 交换、2FA、WebAuthn |
| 用户自助 | `user.ts` / `keys.ts` / `usage.ts` / `redeem.ts` / `subscriptions.ts` / `groups.ts` / `channels.ts` / `announcements.ts` | 资料、API Key、用量、兑换、订阅、可用分组与渠道、公告 |
| 支付 | `payment.ts` | 配置、套餐、下单、订单查询、公开订单校验 |
| 监控与广场 | `channelMonitor.ts` / `channelMonitorV2.ts` / `modelPlaza.ts` | 渠道状态 V1/V2、模型广场 |
| 特殊通道 | `setup.ts` / `batchImage.ts` / `codex.ts` / `mcp.ts` | 安装向导、批量生图网关、Codex manifest、MCP 授权 |
| 子目录 | `admin/` | 全部管理端 API（见 `admin/codemap.md`） |

## Flow

1. 调用方 `import { keysAPI } from '@/api'` → `keysAPI.list()`。
2. **请求拦截器**：从 `localStorage.auth_token` 注入 `Authorization: Bearer`；注入 `Accept-Language`（`getLocale()`）；GET 请求自动追加 `params.timezone`；按请求 URL 与当前页面路径打 UI 来源头。
3. **响应拦截器成功分支**：解包 `{ code, data }`。
4. **响应拦截器失败分支**按状态码分流：
   - `401` → 若存在 `refresh_token` 且非 auth 端点，置 `_retry` 后调用 `refreshAuthTokens()`（`tokenRefresh.ts`，Web Locks 单飞 + 跨标签页轮询），成功则重放原请求；失败则清空 4 个 localStorage key、写 `sessionStorage.auth_expired=1`、跳 `/login`。刷新期间会话被替换时返回 `AUTH_SESSION_CHANGED` 而不销毁新会话。
   - `423 + ADMIN_COMPLIANCE_ACK_REQUIRED` → `window.dispatchEvent('admin-compliance-required')`。
   - `404 + "Ops monitoring is disabled"` → 写 `ops_monitoring_enabled_cached=false`、派发 `ops-monitoring-disabled`、`/admin/ops` 下自动跳 `/admin/settings`。
   - `ERR_CANCELED` 原样透传，避免被误判为网络错误。
5. 数据返回调用方（view 的 `ref` / store 的 state），错误由调用方 `try/catch` 转 i18n toast。

## Integration

- **被消费**：`views/**`、`stores/**`、`composables/**`。`api/index.ts` 是用户端唯一 barrel：`authAPI`、`keysAPI`、`usageAPI`、`userAPI`、`paymentAPI`、`redeemAPI`、`userGroupsAPI`、`userChannelsAPI`、`batchImageAPI`、`totpAPI`、`passkeyAPI`、`announcementsAPI`、`channelMonitorUserAPI`、`adminAPI`。
- **依赖**：`@/types`（DTO）、`@/i18n`（locale）、`@/constants/channel`（`BillingMode`）。
- **特殊模块**：`setup.ts` 用裸 `axios` + `buildGatewayUrl`（安装向导在无 token 时运行）；`batchImage.ts` 走网关 URL 并以 `apiKey` 参数鉴权；`codex.ts` 直接 fetch 外部 manifest，不经 `apiClient`；`passkey.ts` 组合 WebAuthn `navigator.credentials` 与 `/auth/passkey/*`、`/user/passkeys/*` 端点；`channelMonitorV2.ts` 提供 `repeatedArrayParamsSerializer` 与 `admin` 布尔开关复用同一套监控端点。
- **关键事件**：`admin-compliance-required`、`ops-monitoring-disabled`（`window` CustomEvent）。
