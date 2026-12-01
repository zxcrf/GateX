# gatex-web/src/api/

## Responsibility

API Client —— GateX 前端的唯一后端访问层。每个后端资源域一个模块，导出类型化的 async 函数；`http.ts` 是唯一 axios 实例与拦截器链，`types.ts` 是共享 DTO 契约，`mock/` 是 dev-only 的内存后端。

## Design

- 分层：`url.ts`（`getAPIBaseURL()`，默认 `/api/v1`，读 `VITE_API_BASE_URL`）→ `http.ts`（axios 实例 + 请求/响应拦截器）→ 各资源模块（`accounts`/`team`/`catalog`/`ops`/…）→ 页面。资源模块只做「拼路径 + 传参 + 解包 `data`」，不含业务判断。
- 命名约定：读接口 `list*`/`get*`（首参 `params`，末参 `signal?: AbortSignal`），写接口 `create*`/`update*`/`delete*`/`set*`/`patch*`，动作接口用动词（`publishCatalogModel`/`delistCatalogModel`/`reconcileCatalog`/`drainPending`/`containMember`）。乐观并发用显式 `rowVersion` 参数（`catalog.ts` 的 `deleteCatalogModel(id, rowVersion)`），幂等写用显式 `idempotencyKey` 参数（`team.ts`/`subscriptions.ts`）。
- 统一响应信封：后端返回 `{ code, message, data, reason?, metadata? }`（`ApiResponse<T>`）。响应拦截器在 `code === 0` 时把 `response.data` 换成 `body.data`（调用方直接拿业务对象）；`code !== 0` 时 reject 成 `{ status, code, message, reason, metadata }`。`reason` 非空且 `code === 0` 表示 202 `GATEX_PROJECTION_PENDING`，写入 `response.warning: ApiWarning`（成功但后续收敛）。
- 错误归一：所有失败都 reject 成 `ApiError` 形状（`status`/`code`/`reason`/`message`/`metadata`/`data`/`retry_after_seconds`/`retryable`）。`errors.ts` 的 `errorKey`（`reason` → 字符串 `code` → 裸 429 视为 `RATE_LIMITED`）与 `errorMessage`（查 `apiError.<key>` i18n，`RATE_LIMITED` 带 `retry_after_seconds`，409 的 `data.codes` 拼进文案）负责把英文后端消息翻成用户文案。
- 认证与重试（`http.ts`）：请求拦截器按 URL 选 token（`/gatex/auth/*` 用 GateX session token，其余用 upstream access token），注入 `Accept-Language: zh-CN`，GET 自动补 `params.timezone`（浏览器时区，调用方可覆盖）。响应 401 分两路：`/gatex/auth/*` 触发 `onGatexSessionInvalid()`（TOTP 提示与登录失败除外）；其余走 `recoverAccessToken(epoch, failedToken)` → 刷新 → 重放一次。
- 身份 epoch 防串号：`HttpHooks.getEpoch()` 在登录/登出/切团队/跨 tab 身份变更时自增；请求创建时记 `_epoch`，401 恢复时若 epoch 已变则 reject `AUTH_SESSION_CHANGED`，保证为团队 A 发的请求绝不会用团队 B 的 token 重放。
- 幂等重放：503 `GATEX_RETRY`（序列化冲突）只在 `isSafeToReplay`（GET/HEAD，或带 `Idempotency-Key`）时按 `Retry-After` 重放一次（上限 `MAX_RETRY_WAIT_MS = 3000`）；其余变更请求以 `retryable: true` 上报，由调用方决定是否重试。
- 423 `ADMIN_COMPLIANCE_ACK_REQUIRED`：触发 `onComplianceRequired()` 跳确认页，请求本身仍失败（不代用户确认）；`skipComplianceRedirect` 让后台轮询静默失败。
- 请求级开关（axios 模块增强）：`skipAuthHandling`、`skipComplianceRedirect`、`_retry`、`_epoch`、`_gatexRetried`。
- 非 axios 通道：`accounts.ts` 的 `streamAccountTest` 用 fetch 读 SSE（测试结论在事件里，200 也可能是失败），因此 `http.ts` 额外导出 `recoverAccessToken`、`currentEpoch`、`noteComplianceRequired` 供其复用同一套 401/423 语义。
- `tokenRefresh.ts`：upstream token 刷新，用 `navigator.locks`（`TOKEN_REFRESH_LOCK_NAME`）做跨 tab 单飞，`PEER_REFRESH_WAIT_MS`/`PEER_REFRESH_POLL_MS` 等对端刷新，`TOKEN_REFRESH_TIMEOUT_MS = 30_000`；`failedAccessToken` 用于识别「已被别的 tab 刷过」。
- `rawJson.ts`：从原始响应文本里切出某个 JSON 成员的**原文**（`JSON.parse` 会把 `12345678901234567890` 变成 `...567000` 并丢掉重复 key），用于审计 `extra` 这类必须原样展示的字段。
- `mock/`：`installMock()` 在 dev server 且 `VITE_GATEX_MOCK=1` 时替换 axios adapter，数据按域拆在 `*Data.ts`（`accountsData`/`catalogData`/`dashboardData`/`providersData`/`routingData`/`teamData`/`usageRecordsData`/…），`seed.ts` 造初始状态，`zone.ts` 处理时区。`vite.config.ts` 把 `__GATEX_MOCK__` 在生产构建里编译成 `false`，mock 不进产物。mock 还导出故障注入钩子（`setMockFault`/`clearMockFaults`/`setMockLatency`/`setMockUnavailable`/`pendingBody`）与验证码控制（`setMockCaptchaEnforced`/`expireMockCaptchas`），供测试构造边界场景。
- 模块清单按后端归属分三类：
  - GateX 自有（`/gatex/*`）：`gatexAuth`（唯一知道 GateX 认证契约的模块：`login`/`getLoginOptions`/`createLoginCaptcha`/`listMemberships`/`selectTeam`/`logout`/`changePassword`/`getMe`/`patchMe`/`getTeamContext`/`fetchUpstreamMe`/`revokeUpstreamRefreshToken`）、`team`、`teamKeys`、`limits`、`modelGrants`、`billing`、`catalog`、`providers`、`ratePolicies`、`dashboardAdmin`、`admin`。
  - upstream 原样镜像：`keys`、`groups`、`usage`、`usageRecords`、`usageDashboard`、`modelPlaza`、`settings`、`announcements`、`audit`、`adminDashboard`、`ops`、`subscriptions`、`accounts`、`routing`。
  - 基础设施：`http`、`url`、`errors`、`types`、`tokenRefresh`、`rawJson`、`mock/`。

## Flow

- 调用：页面/composable → `listX(params, signal?)` → `http.get('/x', { params, signal })` → 请求拦截器补 token/timezone → 响应拦截器解包 `data` → 返回类型化对象。
- 失败：拦截器 reject `ApiError` → 页面 `catch` → `errorMessage(e)` 取文案 → `useToast().error(...)`；`retryable` 为真时页面提供重试按钮。
- 取消：几乎所有读接口都接受 `AbortSignal`，页面在 `onBeforeUnmount` / 参数变化时 abort，`ERR_CANCELED` 在拦截器里原样透传不当作错误。
- 写操作：`team.ts` 的 `transferBalance`/`mintBalance`/`deductBalance`、`subscriptions.ts` 的 `extendSubscription` 等显式接收 `idempotencyKey` 参数，由调用方生成并透传 `Idempotency-Key` 头。

## Integration

- 依赖：`axios`、`@/i18n`（拦截器与 `errors.ts` 的文案）、`@/session/storage`（`getAuthToken`/`getGatexSessionToken`/`getRefreshToken`/`getUpstreamUser`）、`./url`、`./types`。
- 无 store 依赖：本目录不 import 任何 Pinia store，会话状态只经 `@/session/storage` 与注入的 `HttpHooks` 读取，保证 api 层可被 store、router、组件任意调用而不成环。
- 被消费：`src/views/**`、`src/stores/**`、`src/session/**`（`setHttpHooks` 注入 `HttpHooks`）、`src/layouts/AnnouncementBell.vue`。
- 关键导出：`http`（默认 + 具名）、`setHttpHooks`/`HttpHooks`、`recoverAccessToken`/`currentEpoch`/`noteComplianceRequired`、`COMPLIANCE_REQUIRED`、`errorKey`/`errorMessage`、`refreshAuthTokens`、`getAPIBaseURL`、`rawJsonMember`、`types.ts` 全部 DTO（`ApiResponse`/`ApiError`/`ApiWarning`/`PaginatedResponse`/`Role`/`Membership`/`TeamContext`/`ApiKey`/`MemberView`/`RowFailure`/`HeldBalance`/`PurgeReport`/…）。
- 测试：`__tests__/` 下 `http.test.ts`（拦截器/重试/epoch）、`rawJson.test.ts`、`mock*.test.ts`（各域 mock 契约）、`catalogContract.test.ts`、`modelGrantsContract.test.ts`、`usageRecordImage.test.ts`，`fixtures.ts` 提供共享样本。
