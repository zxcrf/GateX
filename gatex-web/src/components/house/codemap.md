# gatex-web/src/components/house/

## Responsibility

Domain Component Layer —— GateX 的业务级组件与领域工具（page shell、query filter、row actions、outcome 反馈、格式化）。它把 `components/base` 的通用控件组合成「一个管理后台页面长什么样」的固定骨架，并承载 GateX 特有的领域语义（团队树、余额/密钥脱敏、批量操作结果）。

## Design

- 命名约定：组件 PascalCase 单文件；纯函数模块小写 camelCase（`format.ts`、`entities.ts`、`secret.ts`、`teamTree.ts`、`memberStatus.ts`、`clipboard.ts`、`outcome.ts`）。`index.ts` 是唯一 barrel，同时 re-export 组件、类型与工具函数。
- 上下文（context）模块统一 `*Context.ts` 命名并导出 `xxxKey: InjectionKey<T>`：`queryFilterContext.ts`（`queryFilterKey` + `queryFilterMoreKey`）、`rowActionsContext.ts`（`rowActionsKey` + `ConfirmRequest`）。provider 组件与 consumer 组件分离（`RowActionsProvider` provide、`RowActions` inject），使同一表格的多行共享一个确认对话框实例。
- 页面骨架组合：`Page`（`flex flex-col gap-4 px-5 py-4` 的 gutter 容器）→ `PageHeader`（`scope`/`backTo`/`backLabel` + `tabs` + `#scope`/`#actions` 插槽）→ `CardHeader` / `QueryFilter` / `GxDataTable` / `GxPagination`。
- `PageHeader` 的 tab 是「URL 即状态」：`tabQuery` 存在时把 active tab 镜像进 query（首个 tab 省略），否则用受控 `activeTab` + `update:activeTab`；通过 `inject(routeLocationKey/routerKey)` 拿路由，不依赖 `useRoute()`。
- `QueryFilter` 用 provide/inject 做隐式注册：`queryFilterKey` 暴露 `register(active: Ref<boolean|undefined>)`，`QueryField` 在 `#more` 面板内（`queryFilterMoreKey === true`）注册自己的 `active`；`activeCount` 驱动「更多」徽标与自动展开。
- `QueryField` 反向 provide `fieldLabelKey`（来自 `base/internal/fieldLabel`），让内部 `GxInput`/`GxSelect` 在无 caption 的筛选行里用 label 当 placeholder / 空值占位。
- `RowActions` 是策略化的操作列：`inline` 主操作 + `items` 其余操作；`VISIBLE_ACTION_COUNT = 1`，当总共只剩 1 个进 ⋮ 时也内联（单项菜单无意义）；`danger` 项默认二次确认（`confirm: false` 关闭，`ConfirmText` 定制文案）。确认对话框由 `RowActionsProvider` 通过 `rowActionsKey` 在表格级共享，无 provider 时组件内渲染私有实例。
- `outcome.ts` 是批量操作结果的领域模型：`OutcomeState { title, reason, failed: RowFailure[], held: HeldBalance[], memberLabel?, heldLabels, settle?, summary? }`，`provideOutcome`/`useOutcome` 走 injection，`failedRows` 做归一；`OutcomeDialog` 渲染失败行与「仍持有余额」行，`settle` 提供逐行清零入口。
- 安全默认：`MarkdownLite` 与 `LegalText` 从不 `v-html`，只把文本解析成固定的虚拟节点集合（段落/标题/列表/围栏代码/`**bold**`/`` `code` ``/http(s) 链接），`SAFE_URL = /^https?:\/\//` 之外一律当纯文本，`MARKDOWN_LINE_LIMIT = 10000` 限定单行解析量；`maskSecret` 把 `sk-abcdef…wxyz` 收敛成 `sk-…wxyz`，长度 ≤ 8 直接 `••••`；`OneTimeSecretDialog` 只能由显式「已保存」关闭（Esc/遮罩/关闭图标均无效），值不落存储不打日志。
- `copyText` 先试 `navigator.clipboard.writeText`，失败回退到隐藏 `textarea` + `document.execCommand('copy')`，返回 `boolean` 且从不打印被复制的文本。
- 领域工具：`teamTree.ts` 的 `buildTeamTree`（按 `parent_id` 建树，父不在可见集合的成为根，保持 API 的 `(depth, id)` 顺序）/`flattenTree`/`descendantIds`；`memberStatus.ts` 的 `displayStatus`（优先服务端 `display_status`，`removed` 特殊处理）与 `showEmailUnder`；`entities.ts` 的 `decodeEntities`/`encodeEntities` 精确对应 Go 的 `html.EscapeString`（单趟替换，`&amp;lt;` → `&lt;`）。
- `format.ts` 统一展示格式：`formatDateTime`（`YYYY-MM-DD HH:mm:ss` 本地时区）、`formatDay`、`formatDate`、`formatNumber`（`en-US` 千分位）、`formatMoney`（默认 2 位小数）、`formatDuration`、`formatCompact`、`formatHitRate`。
- 组件清单按职责分四组：
  - 页面骨架：`Page`、`PageHeader`（`PageTab`）、`CardHeader`、`ScopeTabs`（`mine`/`team`/`all` 三段路由 tab）、`Segmented`（泛型 `T` 的受控分段控件，支持 `count`/`disabled`/`reason`）。
  - 列表与筛选：`QueryFilter`、`QueryField`、`QueryFilterMore`、`TableEmpty`、`TreeTable`（`generic="T extends TreeRow"`，`expanded` 可 v-model，缺省时内部管理且新行默认展开）、`TeamPicker`。
  - 行操作：`RowActions`、`RowActionsProvider`、`RowDetailButton`。
  - 展示与反馈：`MetricCard`、`KeyValue`（`labelWidth`/`columns`）、`CopyButton`、`MaskedSecret`（`revealable`）、`OutcomeDialog`、`OneTimeSecretDialog`、`LegalText`、`MarkdownLite`。

## Flow

- 数据进入：页面把 `props`（`columns`/`data`/`items`）传给 `GxDataTable`；筛选值由页面持有，`QueryFilter` 只 `emit('search')` / `emit('reset')`；`RowActions` 的 `handler(key)` 被 await，确认对话框在 settle 前保持 spinner。
- 关键序列（列表页）：`Page` → `PageHeader`（tab 写 query）→ `QueryFilter`（`QueryField` 注册 active → 徽标/展开）→ `GxDataTable`（`#cell-actions` 放 `RowActions`）→ `TableEmpty`（`error` / `filtered` / 空三态）→ `GxPagination`。
- 批量操作：页面调 API → 得到 `RowFailure[]` / `HeldBalance[]` → `provideOutcome({...})` → `OutcomeDialog` 展示 → 用户点 `settle` → `GxConfirmDialog` → 逐行结果写回 `settled`/`errors`。
- 数据离开：`emit('search')`、`emit('reset')`、`emit('action', key)`、`emit('retry'/'reset'/'action')`（`TableEmpty`）、`emit('copied')`（`CopyButton`）、`emit('done')`（`OneTimeSecretDialog`）、`emit('close')`（`OutcomeDialog`）、`emit('update:activeTab')`、`emit('update:expanded')`（`TreeTable`）、`emit('update:modelValue')`（`Segmented`/`TeamPicker`）。

## Integration

- 依赖：`@/components/base`（全部控件）、`@/components/icons`、`@/api/types`（`RowFailure`/`HeldBalance`/`ApiWarning`）、`@/api/errors`（`errorMessage`）、`@/i18n`（`format.ts` 直接读 `i18n` 实例）。
- 被消费：`src/views/**` 全部业务页面、`@/layouts`（`AnnouncementBell` 用 `formatDateTime` + `MarkdownLite`）。
- 关键导出：`Page`、`PageHeader`（`PageTab`）、`QueryFilter`、`QueryField`、`RowActions`（`RowAction`/`RowMenuItem`/`ConfirmText`）、`RowActionsProvider`、`TableEmpty`、`TreeTable`（`TreeRow`）、`TeamPicker`、`Segmented`、`MetricCard`、`KeyValue`（`KeyValueItem`）、`CopyButton`、`MaskedSecret`、`OutcomeDialog`、`OneTimeSecretDialog`、`LegalText`、`MarkdownLite`、`maskSecret`、`copyText`、`decodeEntities`/`encodeEntities`、`displayStatus`/`showEmailUnder`、`buildTeamTree`/`flattenTree`/`descendantIds`、`provideOutcome`/`useOutcome`/`failedRows`、`format*`。
- 测试：`__tests__/format.test.ts`、`memberStatus.test.ts`、`MarkdownLite.spec.ts`、`house.spec.ts`、`team.spec.ts` 覆盖格式化、成员状态、Markdown 安全渲染、页面骨架与团队树。
- 边界：本目录不直接调 `@/api`（除 `outcome.ts` 只 import 类型与 `errorMessage`），数据一律由页面注入；也不 import `@/layouts` 或 `@/stores`。
