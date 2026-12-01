# gatex-web/src/views/usage/

## Responsibility

调用明细（`/usage`、`/usage/team`、`/usage/all`）的 View Layer：三个 scope 的调用记录列表、错误请求列表、筛选条、CSV 导出与调用详情抽屉。

数据来自三套互不相同的后端（upstream 的 `/usage`、GateX 的 team usage-records keyset 分页、GateX 的 platform usage-records），本目录用一层适配把它们收敛成同一张表。

## Design

- **Strategy / Adapter：`UsageSource<V>`**（`usageSource.ts`）是核心抽象。接口固定为 `scope`、`paging: 'page' | 'cursor'`、`list()`、可选 `enrich()`/`stats()`/`detail()`、`columns`、`maxPageSize`、`range()`。
  - `ownUsageSource`：upstream `GET /usage`，缺 response id / status，靠 `enrich`（`withUsageExtras`）按页批量补。
  - `teamUsageSource(ownTeamId)`：keyset cursor，记住上次 query 以冻结相对窗口，`total` 可能缺失。
  - `platformUsageSource()`：GateX 全平台，窗口在 `fresh` 时冻结，后续翻页与导出复用同一窗口。
- **泛型面板**：`UsageRecordsPanel.vue` 声明 `generic="F extends FieldMap"`，只依赖 `source` + `fields`，把筛选条通过 `#filters` slot 交给页面注入；`resetKeep` 让「重置」保留团队选择。
- **字段即 URL key**：`usageFilters.ts` 用 `listFields` 的 codec 表（`textField`/`idField`/`enumField`/`dateRangeField`/`instantRangeField`）定义 `usageFields`/`errorFields`/`teamUsageFields`/`platformUsageFields`/`platformErrorFields`，同一份定义驱动表单、URL 与请求参数（`toUsageParams`/`toErrorParams`）。
- **列设置**：`platformColumns.ts` 定义 `USAGE_COLUMNS`（AIStack 的列序与宽度）、`SCOPE_COLUMNS`（每个 scope 有数据的列）、`COLUMNS_STORAGE_KEYS`（带版本号，v2→v3 迁移 `fromV2`）、`useColumnSettings`（localStorage，拖拽期间不落盘，`save()` 在拖拽结束时调用）。
- **自适应筛选条**：`FitFilterBar.vue` + `fitFilter.ts` 的 `countVisible()` 按容器宽度算可见字段数（单字段 200px、双字段 408px），其余进「更多筛选」浮层并统计隐藏的已生效项；`UsagePopover.vue` 是它和 `InstantRangePicker`/`ColumnSettingsMenu` 共用的锚定浮层（teleport，Esc/外部点击关闭，不吞按键）。
- **`UsageRecordsTable.vue`**：按 `api.state.order` 渲染列，`time` 与 `actions` 固定；表头边缘可拖拽改宽（`pointermove`，拖拽结束才 `save()`），`md` 以下自动切卡片；Token 单元格把 input（含 cache）与 output 合成一格，hover 展开 uncached/cache read/cache write/命中率/图片 token 明细。
- **`UsageErrorsPanel.vue` / `PlatformErrorsPanel.vue`**：前者读 upstream 的错误视图（`isErrorViewDisabled` 的 403 表示管理员关掉了该视图），后者读 ops 错误日志并复用 `ops/` 的详情抽屉与 `PersonCell`；两者的窗口在 `fresh` 时冻结，避免翻页时窗口滑动漏行。
- **纯展示函数**：
  - `payload.ts`：`renderPayload`/`renderPayloadBounded`（`BODY_DISPLAY_LIMIT = 1MB`）、`formatJson`（无损重排，不 parse 数字/重复 key）、`utf8Length`、`sortedHeaders`、`head`。
  - `callStreamReply.ts`：SSE → 非流式对象（`chat.completion`/`response`/`message`），AIStack `call-stream-reply.ts` 逐行移植，含 tool calls 参数拼接与 usage 快照。
  - `cacheUsage.ts`：input = uncached + cache read + cache write；`hitRateText` 只在精确 0%/100% 时显示端点值。
  - `usageLabels.ts`：全部单元格文案（`kindLabel`/`billingLabel`/`keyLabel`/`packageLabel`/`providerLabel`/`rowCost`/`totalCost`/`durationLabel`/`ttftLabel`/`bytesLabel`）与 `NONE = '—'`。

## Flow

1. **进入**：路由 `props.scope`（`mine`/`team`/`all`）→ `UsageView.vue` 决定 scope tabs（按 `session.roles`）与 `?tab=calls|errors`；`errorsOffered` 受 `features.userErrorView` 控制，全平台恒有。
2. **装配**：`TeamUsagePanel` / `PlatformUsagePanel` / `UsageErrorsPanel` / `PlatformErrorsPanel` 各自构造 `source` + `fields`，交给 `UsageRecordsPanel`；`UsageView` 为「我的」额外拉全部 API key 作为筛选选项（100/页，上限 1000）。
3. **列表**：`useListPage({ fields, paging, sort, fetch: source.list })` 负责 draft/applied 双份 filters、URL 同步、分页、`extra`（是否 counted）。`enrich` 在行到达后异步补齐（按 row id 缓存，失败在表上方提示）；`stats` 随 `applied` 变化重读，`null` 表示「该筛选下不可用」。
4. **导出**：`usageExport.collectUsageRows()` 按 source 自己的分页翻页（按 id 去重、`enrich` 先补齐、429 按 `Retry-After` 重试最多 5 次、`EXPORT_ROW_CAP = 20000`），`usageCsv()` 生成带 BOM 的 CSV，`downloadText()` 落盘；部分成功时给「不完整文件」并说明原因。
5. **详情**：`UsageDetailDrawer` 打开即 `useCallBody().open()` → `getUsageRecordBody` → `CallBodySections`（含 `assembleCallStreamReply` 的「拼接回复」、body 大小与截断提示、按 reason 分类的错误文案与可重试判定）；`bodyAllowed()` 由 `session.member.request_log` 的 `enabled`/`can_read_team` 决定。

## Integration

- **依赖**：`@/api/usageRecords`（主）、`@/api/usage`、`@/api/team`、`@/api/keys`、`@/api/ops`（`PlatformErrorsPanel` 读 ops 错误日志）、`@/composables/useListPage|listFields|useAsyncResource|useTeamScope`、`@/components/base|house|charts|icons`、`@/stores/session|features`。
- **被消费**：`@/router/routes.ts` 三条路由共用 `UsageView.vue`；`@/views/platform/ops/OpsErrorDetailDrawer.vue` 复用 `callBody` + `CallBodySections`；`@/views/platform/AuditLogView.vue` 复用 `payload.formatJson`；`@/views/billing/MyBillingPanel.vue` 复用 `getUsageStats` 的同一口径。
- **关键契约**：`UsageSource` 是唯一的后端差异点，新增数据源只实现接口、不改面板；`enrich` 失败必须抛出（导出据此判定不完整）；`stats` 返回 `null` 而非近似值。
- **测试**：`__tests__/` 覆盖 `cacheUsage`、`payload`、`callStreamReply`、`usageExport`、三个 scope 的列表与详情（`UsageScopes.spec.ts`、`UsageRecordsPanel.spec.ts`、`UsageBody.spec.ts`、`UsageResolve.spec.ts`）。
