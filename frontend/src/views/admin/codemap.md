# frontend/src/views/admin/

## Responsibility

管理后台的 View Layer（页面级容器组件）。承载 `/admin/**` 路由的全部页面：仪表盘、用户、分组、渠道、账号、代理、订阅、兑换码、优惠码、公告、审计日志、备份、渠道监控、插件、风控、用量、系统设置。每个 View 负责编排数据获取、表格状态、弹窗生命周期与表单提交，本身不实现通用 UI 原子。

## Design

- **页面骨架统一**：`AppLayout`（侧边栏 + 顶栏）→ `TablePageLayout`（标题 / 工具栏 / 内容槽）→ `DataTable` + `Pagination` + `EmptyState` + `ConfirmDialog`。列表页几乎全部遵循这一组合。
- **胖 View + 纯函数助手**：`GroupsView.vue`（6984 行）、`SettingsView.vue`（13416 行）体量极大，把可测逻辑抽成同目录 `.ts` 纯函数模块，View 只保留模板与状态编排。
- **弹窗即子组件**：CRUD 表单全部下沉到 `@/components/admin/**`（`UserCreateModal`、`UserEditModal`、`BulkEditUserModal`、`GroupRateMultipliersModal`、`PricingEntryCard`…），View 只持有 `showXxxModal` 布尔与 `editingXxx` 引用。
- **Tab 化巨型设置页**：`SettingsView.vue` 用 `activeTab`（`general` / `security` / `users` / `gateway` / `agreement` / `features` / `payment` / `email` / `backup`）+ `v-show` 分区，避免重复挂载；`backup` tab 单独渲染并隐藏保存 dock。
- **复用 composables**：`usePersistedPageSize`（分页大小持久化）、`useTableSelection`（跨页选择）、`useKeyedDebouncedSearch`（防抖搜索）、`useStepUp`（敏感操作二次验证）、`useClipboard`、`useSwipeSelect`。

### 文件清单（17 个 View + 11 个纯函数助手）

| 类型 | 文件 | 职责 |
|---|---|---|
| View | `DashboardView.vue` | 平台统计卡片 + 用量趋势 + 模型/分组分布 |
| View | `UsersView.vue` | 用户 CRUD、余额、并发、平台配额、批量编辑、属性配置 |
| View | `GroupsView.vue` | 分组 CRUD、定价、模型白名单、推理强度、拖拽排序 |
| View | `ChannelsView.vue` | 渠道 CRUD、模型同步、定价、Bedrock 兼容、Web 搜索模拟 |
| View | `AccountsView.vue` | 账号 CRUD、ETag 列表、批量编辑、调度评分、用量窗口 |
| View | `ProxiesView.vue` | 代理 CRUD、连通性测试、质量检测、批量导入 |
| View | `SettingsView.vue` | 9 个 tab 的系统设置（含 SMTP、邮件模板、备份、支付、功能开关） |
| View | `SubscriptionsView.vue` | 订阅列表、批量延长/重置/撤销、进度查看 |
| View | `RedeemView.vue` | 兑换码生成、批量删除/更新、导出、统计 |
| View | `PromoCodesView.vue` | 优惠码 CRUD 与使用记录 |
| View | `AnnouncementsView.vue` | 公告 CRUD 与已读状态 |
| View | `AuditLogView.vue` | 审计日志查询、详情、清空（需 TOTP） |
| View | `BackupView.vue` | S3 配置、备份记录、下载、月度归档 |
| View | `ChannelMonitorView.vue` | 渠道监控配置、检查模式徽标、重复检测 |
| View | `PluginsView.vue` | 插件上传、启用/禁用、兼容性、UI session |
| View | `RiskControlView.vue` | 内容审核配置、关键词拦截、审核日志、运行时状态 |
| View | `UsageView.vue` | 全站用量查询、清理任务、用户/Key 搜索 |
| 助手 | `groupModelAllowlist.ts` | 模型白名单状态机（create / hydrate / setCandidates / 序列化），错误码 `'empty' \| 'duplicate'` 由 View 映射 i18n |
| 助手 | `modelAllowlistCandidates.ts` | `createModelAllowlistCandidatesTracker()`，按 `mode` 维护请求序号，丢弃过期响应（防竞态） |
| 助手 | `groupsProfitControl.ts` | 百分比 ↔ 小数换算（后端 `decimal(10,4)`，固定 4 位精度规避浮点尾数） |
| 助手 | `groupsImagePricing.ts` | 生图/视频定价平台白名单与默认值，对齐后端 `DefaultAllowImageGenerationForPlatform` |
| 助手 | `groupsVideoModelPricing.ts` | 视频模型定价（仅 `grok`） |
| 助手 | `groupsMessagesDispatch.ts` | Messages 分发策略表单辅助 |
| 助手 | `groupsOpenAIFast.ts` | OpenAI Fast 能力判定（`openai` / `composite`）与归一化 |
| 助手 | `groupsReasoningEffort.ts` | 推理强度映射（OpenAI / Anthropic 各自取值域与匹配类型） |
| 助手 | `groupsSupportedModelScopes.ts` | 支持模型范围归一化（仅 `antigravity` 生效） |
| 助手 | `apiKeyGroupFilterOptions.ts` | 构建「API Key 分组」筛选下拉，用负哨兵值 `-1…-4` 表示分区标题行，规避 `Select.vue` 的 `:key` 冲突 |
| 助手 | `codexFingerprintSignals.ts` | Codex 指纹信号 JSON ↔ 行模型双向解析（`header_exact` / `header_prefix` / `body_path`） |

## Flow

1. **进入**：路由 `meta.requiresAdmin = true` 由 `router/index.ts` 的 `beforeEach` 校验；组件 `onMounted` 触发首屏加载。
2. **取数**：`adminAPI.<domain>.<fn>()`（`@/api/admin`）→ 写入 `ref` / `reactive` 列表与分页游标；筛选、排序、翻页通过 `watch` 重新拉取，`AbortSignal` 取消在途请求。
3. **写操作**：弹窗 `emit('submit', payload)` → View 调 `create/update/delete/toggleStatus/batch*` → 成功后就地替换列表项或 `loadData()` 重取 → `useToast` 提示。
4. **离开**：无 emit 到父级（页面即路由终点）；跨页跳转用 `router.push`（如 `SubscriptionsView` 跳用户用量、`UsersView` 跳 API Key 列表）。

## Integration

- **依赖**：`@/api/admin`（全部业务域）、`@/api`（`adminAPI` 门面）、`@/stores/app`（站点设置 / 后端模式）、`@/stores/auth`（`isAdmin`、`isSimpleMode`）、`@/stores/onboarding`（引导态）、`@/composables/*`、`@/utils/*`（`format`、`apiError`、`platformColors`、`featureFlags`、`stableObjectKey`）。
- **子目录**：`ops/`（运维监控页与组件）、`settings/`（`EmailTemplateEditor`、`OpenAIFastPolicyUserSelector`）、`affiliates/`（邀请 / 返利 / 转账）、`orders/`（订单与支付计划）。
- **被消费**：`router/index.ts` 懒加载；`components/layout` 的侧边栏菜单按路由 `meta` 生成。
- **关键约定**：所有金额 / 倍率展示走 `@/utils/format`；错误统一 `extractApiErrorMessage`；平台图标与配色走 `PlatformIcon` + `platformColors`。
