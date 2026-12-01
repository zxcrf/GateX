# frontend/src/composables/

## Responsibility

Composable Layer（组合式函数层）：23 个 `use*` 函数，把「有状态的 UI 逻辑」从组件中抽出复用。与 `utils/` 的分界是**是否持有响应式状态与生命周期**——`utils` 是纯函数，`composables` 返回 `ref`/`computed`/方法集合并注册 `onUnmounted` 清理。本层不直接渲染，也不定义路由，只负责把 API、store、DOM 事件编排成组件可直接绑定的句柄。

## Design

按场景聚为四簇：

| 簇 | 模块 |
|---|---|
| 表格/列表交互 | `useTableLoader.ts`、`useTableSelection.ts`、`useSwipeSelect.ts`(597L)、`usePersistedPageSize.ts`、`useKeyedDebouncedSearch.ts` |
| OAuth 授权流程 | `useAccountOAuth.ts`、`useOpenAIOAuth.ts`、`useGeminiOAuth.ts`、`useGrokOAuth.ts`、`useAntigravityOAuth.ts` |
| 交互/反馈 | `useClipboard.ts`、`useForm.ts`、`useNavigationLoading.ts`、`useRoutePrefetch.ts`、`useAutoRefresh.ts`、`useStepUp.ts` |
| 领域状态 | `useBatchImageAccess.ts`、`useQuotaNotifyState.ts`、`useModelWhitelist.ts`(661L)、`useChannelMonitorFormat.ts`、`useAdminAccessKeyPermissions.ts`、`useOnboardingTour.ts`(569L) |

关键抽象与约定：

- **统一签名**：`export function use<Name>(options?)` 返回扁平对象（`{ state..., actions... }`），调用方在 `setup()` 顶层解构，保证响应式与生命周期绑定。
- **模块级单例**：`useBatchImageAccess` 的 `loaded/loading/hasAllowedBatchImageKey/pendingLoad` 定义在模块作用域，跨组件共享一次探测结果（分页 100 扫 `keysAPI.list`，命中 `gemini` + `allow_batch_image_generation` 即短路）。
- **请求竞态治理**：`useTableLoader` 用 `AbortController` 取消上一请求并在 `finally` 里比对 controller 身份才落 `loading=false`；`useKeyedDebouncedSearch` 为每个 key 维护 `timers/controllers/versions` 三张 Map，用版本号丢弃过期响应。
- **Adapter 模式**：`useSwipeSelect(containerRef, adapter, virtualContext?)` 通过 `SwipeSelectAdapter { isSelected, select, deselect, batchUpdate? }` 与任意选择模型解耦，`SwipeSelectVirtualContext` 适配 `@tanstack/vue-virtual`；`findRowIndexByDomPosition` 二分查找 `tbody tr[data-index]`，导出供单测。
- **Controller 模式**：`useStepUp()` 返回 `StepUpController`，`run(fn)` 捕获后端 `STEP_UP_REQUIRED` 后弹 TOTP 对话框并透明重试；`StepUpCancelledError` 表示用户取消（调用方应静默忽略），`isStepUpBlocked` 区分 `STEP_UP_TOTP_NOT_ENABLED` / `STEP_UP_ADMIN_API_KEY_FORBIDDEN`。
- **防闪烁**：`useNavigationLoading` 用 100ms 延迟定时器，快速导航不显示指示器；`useNavigationLoadingState()` 暴露共享实例，`_resetNavigationLoadingInstance()` 供测试重置。
- **持久化偏好**：`useAutoRefresh` 以 `storageKey` 存 `{ enabled, interval_seconds }`，1s tick 递减 `countdown`，`shouldPause()` 支持弹窗/隐藏页暂停；`usePersistedPageSize` 读写 `localStorage['table-page-size']` 并优先采用注入配置。
- **降级策略**：`useClipboard` 在非安全上下文或 `navigator.clipboard` 失败时回退 `textarea + execCommand`，成功/失败均经 `appStore.showSuccess/showError` 提示。

## Flow

1. 组件 `setup()` 调用 `useXxx(options)` → 内部创建 `ref`/`reactive`，注册 `onUnmounted`/`onBeforeUnmount` 清理定时器、AbortController、DOM 监听。
2. 用户事件（翻页、输入、点击、拖拽）触发返回的方法 → 方法调用 `@/api` 或 `@/stores` 的 action → 结果写回内部 `ref`。
3. `computed` 派生展示值（`selectedIds`、`allVisibleSelected`、`canUseBatchImage`）→ 模板自动重渲染。
4. 卸载或参数变更时取消在途请求、清空 Map、停止轮询，避免泄漏与过期写入。

## Integration

- 依赖：`@/api`（`adminAPI`、`keysAPI`、`authAPI`、`paymentAPI`、`channelMonitor`）、`@/stores`（`app`、`auth`、`onboarding`）、`@/utils`（`tablePreferences`、`apiError`）、`@/constants`（`channelMonitor`、`platformCatalog`、`account`）、`vue-i18n`、`@vueuse/core`（`useDebounceFn`）、`driver.js`（`useOnboardingTour`）、`@tanstack/vue-virtual`。
- 被消费热度：`useClipboard` 20、`usePersistedPageSize` 15、`useChannelMonitorFormat` 9、`useStepUp` 7、`useTableSelection` 5。
- 测试：`__tests__/` 下 16 个 spec，重点覆盖 `useTableLoader`、`useKeyedDebouncedSearch`、`useStepUp`、`useSwipeSelect`、`useNavigationLoading`、`useRoutePrefetch` 及四个 OAuth composable 的错误分支。
- `useRoutePrefetch` 通过 `PREFETCH_ADJACENCY` 邻接表 + `requestIdleCallback`（Safari <15 用 `setTimeout` polyfill）预取相邻路由，从 `router.getRoutes()` 动态取 `components.default` 的 import 函数，不引入静态映射表。
