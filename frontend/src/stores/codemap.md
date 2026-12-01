# frontend/src/stores/

## Responsibility

State Store（Pinia 全局状态层）：8 个 store + `index.ts` barrel + `README.md`。承载跨路由、跨组件共享的会话态（认证、公开配置、公告、订阅、支付、合规、引导、管理端开关），并统一封装缓存、去重、轮询与 localStorage 持久化。组件不直接调 `@/api` 拿这些数据，而是读 store 的 `ref`/`computed` 并触发 action。

## Design

全部采用 **setup-style** `defineStore('<name>', () => { ... })`，返回扁平对象（state / computed / actions 混排，靠注释分区），命名 `use<X>Store`。

| Store | id | 职责 |
|---|---|---|
| `auth.ts`(516L) | `auth` | 登录/注册/2FA/Passkey、token 刷新、`runMode`、pending OAuth 会话 |
| `app.ts`(497L) | `app` | 侧边栏、全局 loading 计数、toast 队列、公开配置缓存、版本检查 |
| `adminSettings.ts` | `adminSettings` | 运维监控/支付开关、自定义菜单，localStorage 布尔/字符串缓存 |
| `subscriptions.ts` | `subscriptions` | 活跃订阅，60s TTL + 在途请求去重 + 轮询 |
| `announcements.ts` | `announcements` | 公告列表、未读数、弹窗队列，20min 节流 |
| `payment.ts` | `payment` | 支付配置、当前订单、套餐，`configPromise` 去重 |
| `adminCompliance.ts` | `adminCompliance` | 合规承诺状态与多语言确认短语 |
| `onboarding.ts` | `onboarding` | driver.js 实例与引导回调的跨组件持有 |

关键模式：

- **缓存 TTL + 在途去重**：`subscriptions` 用 `CACHE_TTL_MS = 60_000` + `activePromise`；`payment` 用 `configLoaded` + `configPromise`；`app` 用 `publicSettingsRequest` 单飞。
- **generation / version 计数器丢弃过期响应**：`announcements.fetchGeneration`、`adminCompliance.stateVersion`、`subscriptions.requestGeneration`（模块级），响应回来先比对版本再落库，避免慢请求覆盖新状态。
- **节流即乐观占位**：`announcements` 在发请求前先写 `lastFetchTime` 阻止并发重复请求，失败时回滚为 `0` 允许重试。
- **持久化**：`auth` 使用 5 个 localStorage key（`auth_token`、`auth_user`、`refresh_token`、`token_expires_at`、`pending_auth_session`），存**过期时间戳**而非有效期；`adminSettings` 用 `readCachedBool/writeCachedBool` 等包装并吞掉 localStorage 异常。
- **只读暴露**：`auth` 对 `runMode`、`pendingAuthSession` 用 `readonly()` 包装，外部只能通过 action 修改。
- **非响应式实例隔离**：`onboarding` 用 `shallowRef` + `markRaw(driver)` 持有 driver.js 实例，避免 Vue 深度代理第三方对象。
- **loading 计数而非布尔**：`app.setLoading` 维护 `loadingCount`，并发请求不会互相提前关闭遮罩。

## Flow

1. `main.ts`：`createApp` → `createPinia` → `app.use(pinia)` → `useAppStore().initFromInjectedConfig()` 同步读 `window.__APP_CONFIG__`（在 router/i18n 之前，消除首屏闪烁）→ 设置 `document.title` 与 favicon。
2. `App.vue` mount 时 `appStore.fetchPublicSettings()` 作为注入缺失/过期的异步兜底；`authStore.checkAuth()` 从 localStorage 恢复会话并启动 60s 用户信息刷新与到期前 120s 的 token 刷新定时器。
3. 组件 `const store = useXStore()` → 读 `computed`（`isAuthenticated`、`isAdmin`、`unreadCount`、`hasActiveSubscriptions`）→ 触发 action → action 调 `@/api` → 写 `ref` → 依赖该 `ref` 的组件重渲染。
4. 登出/401：`clearAuth()` 停掉两个定时器、清 5 个 key，`preservePendingAuthSession` 选项保留 OAuth 待绑定会话。

## Integration

- 依赖：`@/api`（`authAPI`、`adminAPI`、`paymentAPI`、`subscriptionsAPI`、`announcementsAPI`、`adminComplianceAPI`、`checkUpdates`）、`@/types`、`@/i18n`（`i18n`、`getLocale`）、`driver.js` 类型。
- 被消费热度：`@/stores/app` 101 处、`@/stores`（barrel）45 处、`@/stores/auth` 22 处、`payment` 6 处。
- `index.ts` 统一 re-export 8 个 store 及 `User`/`Toast`/`AppState` 等类型，是组件侧推荐入口。
- 测试：`__tests__/` 下 9 个 spec（`app`、`auth`、`announcements.fetch`、`announcements.markAll`、`subscriptions`、`subscriptions.clear`、`payment.config`、`adminSettings.retry`、`adminCompliance.reset`），均通过 `setActivePinia(createPinia())` 隔离。
- `README.md` 是 `auth`/`app` 两个 store 的手写使用文档（state/computed/actions 清单 + 示例），新增 store 时应同步。
