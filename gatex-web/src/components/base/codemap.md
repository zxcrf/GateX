# gatex-web/src/components/base/

## Responsibility

Component Library —— GateX 的原子/分子级 UI 组件库（design-system layer），不含业务语义。所有页面与上层组件通过 `@/components/base` 单一 barrel 消费，不直接 import 单文件。

## Design

- 命名约定：`Gx*` 前缀 + PascalCase 单文件组件；`index.ts` 是唯一公共入口，同时导出组件、类型（`Column`、`SelectOption`、`DropdownItem`、`Toast`/`ToastType`）与工具函数。
- 受控组件约定：`modelValue` + `update:modelValue`（`GxInput`/`GxTextArea`/`GxToggle`/`GxSelect`/`GxSearchInput`/`GxDateRangePicker`），事件用 `defineEmits<{...}>` 类型化签名，props 用 `withDefaults(defineProps<Props>(), {...})` 给默认值。
- 浮层统一走 `internal/overlayStack.ts` 的 `useOverlayLayer(open, opts)`：z-index 按打开顺序递增（`OVERLAY_BASE_Z = 1000`）、Esc 与 outside-click 只派发给栈顶、滚动锁由同一计数器管理、全局监听仅在栈非空时挂载。`GxModal`/`GxDrawer`/`GxDropdown`/`GxSelect`/`GxDateRangePicker` 全部复用。
- 浮层 Teleport 目标由 `internal/modalPortal.ts` 的 `useModalPortal(anchor, open)` 决定：锚点位于 `[role="dialog"][aria-modal="true"]` 内则挂进该 modal，否则 `body`（保证 aria-modal 内的屏幕阅读器可达）。
- 焦点管理：`internal/focusTrap.ts` 提供 `FOCUSABLE` / `trapTab` / `restoreFocus`；modal 与 drawer 打开时记录 `document.activeElement`，关闭后归还。
- 尺寸 token 与 AIStack/antd 对齐：`GxModal` 的 `MODAL_WIDTH = { sm:384, md:512, lg:672, xl:896 }`，`GxDrawer` 的 `DRAWER_WIDTH = { sm:384, md:448, lg:672, xl:1152 }`（`width` prop 可覆盖 `size`）。
- 表格是最大抽象：`GxDataTable`（~1300 行）由 `Column` 接口（`key`/`label`/`sortable`/`class`/`formatter`/`width`/`hideable`）驱动列渲染；`internal/tableLayout.ts` 的 `SELECT_COL_WIDTH = 40` 与 `internal/tablePreferences.ts` 的 `DEFAULT_TABLE_PAGE_SIZE = 20` / `[10,20,50]` 是表格尺寸的单一来源。
- 通知：`useToast.ts` 用模块级 `ref<Toast[]>` 队列（不依赖 Pinia），所有 `useToast()` 调用共享同一份状态；`GxToastHost` 只负责渲染。error/warning 渲染为 notification card（默认标题 操作失败 / 请注意，4s），success/info 为 message pill（3s）；悬停 `pause`/`resume` 保留剩余时长。
- 图标 tooltip：`internal/iconTooltip.ts` 用 document 上单个委托监听服务所有 `.gx-btn-icon-only` / `[data-gx-tooltip]`，100ms 延迟，避免逐组件绑定。
- 视觉 token 全部来自 CSS 变量（`--table-header-bg`、`--surface`、`--border` 等）与 `tailwind.config.ts` 的 `brand`/`ink`/`success`/`warning`/`danger` 色阶，组件内不写死颜色。
- 组件清单按职责分五组：
  - 表单控件：`GxInput`、`GxTextArea`、`GxToggle`、`GxSelect`（支持 `searchable`/`creatable`/`clearable`/`remote` 远程搜索）、`GxSearchInput`（`debounceMs` 默认 300）、`GxDateRangePicker`。
  - 数据展示：`GxDataTable`、`GxPagination`、`GxStatCard`、`GxStatusBadge`（`status` → 语义色映射）、`GxTag`（`tone`）、`GxSkeleton`（`variant`/`width`）、`GxSpinner`（`size`/`color`）。
  - 浮层与反馈：`GxModal`、`GxDrawer`、`GxConfirmDialog`、`GxDropdown` + `GxDropdownItem`、`GxTooltip`、`GxAlert`（`type`/`title`/`banner`）、`GxToastHost` + `useToast`。
  - 空态：`GxEmpty`、`GxEmptyState`（`title`/`description`/`action` 事件）、`GxEmptyImage`。
  - 动作：`GxButton`（`variant`/`size`/`loading`；无 label 时自动加 `gx-btn-icon-only` 并触发委托 tooltip；`autoInsertSpace` 处理中文双字按钮间距）。

## Flow

- 数据进入：props（`columns`/`data`/`options`/`modelValue`/`items`）或 `useToast()` 的模块级队列；`GxDataTable` 额外从 `localStorage` 读排序状态（`sortStorageKey`）与组件内 `hiddenKeys`（列设置）。
- 关键序列（`GxDataTable`）：`props.data` → `sortedData`（客户端排序用 `Intl.Collator` + 稳定排序，`serverSideSort` 时直通）→ `shouldVirtualize`（桌面端且行数 > `virtualizeThreshold`，默认 100）→ `renderRows`（虚拟窗口或全量）→ 模板共用同一套单元格结构。
- 虚拟滚动用 `@tanstack/vue-virtual`：覆写 `observeElementRect` 丢弃 `height <= 0` 读数、`initialRect` 给一屏兜底高度，根治「整表空白」；`getItemKey` 用行主键而非 index，排序/翻页时复用已测行高。
- 数据离开：`emit('sort', key, order)`、`emit('rowClick', row)`、`emit('update:selectedKeys')` + `emit('selectionChange')`、`emit('update:modelValue')`、`emit('close')`、`emit('confirm')` / `emit('cancel')`、`emit('search', query)`（`GxSelect` 远程模式）。
- 定制点全部是具名插槽：`cell-${column.key}`、`header-${column.key}`、`empty`、`footer`、`trigger`、`option`、`selected`、`icon`。

## Integration

- 依赖：`vue`、`vue-i18n`（`useI18n().t`，所有文案走 i18n key）、`@tanstack/vue-virtual`、`@/components/icons`（`GxIcon`）、`internal/AntdIcon.vue`（内联 `@ant-design/icons-svg` 4.5 的 path）。
- 被消费：`@/components/house`（`Page`/`QueryFilter`/`RowActions`/`TreeTable` 等全部基于 base）、`@/layouts`、`src/views/**` 全部页面。
- 关键导出：`Column`、`SelectOption`、`DropdownItem`、`Toast`/`ToastType`、`useToast`、`getPersistedPageSize`/`setPersistedPageSize`、`DEFAULT_TABLE_PAGE_SIZE`/`DEFAULT_TABLE_PAGE_SIZE_OPTIONS`/`getConfiguredTablePageSizeOptions`/`normalizeTablePageSize`。
- 测试：`__tests__/` 下 14 个 spec（`GxButton`/`GxInput`/`GxSelect`/`GxDrawer`/`GxDropdown`/`GxPagination`/`GxAlert`/`GxStatusBadge`/`useToast`/`overlays`/`feedbackOverlays`/`iconTooltip`/`misc`），`setup.ts` 由 `vitest.config.ts` 的 `setupFiles` 注入。
- 边界：本目录不 import `@/api`、`@/stores`、`@/router`，也不含业务文案；唯一的跨层依赖是 `internal/fieldLabel` 的 `InjectionKey`（由 `house/QueryField` provide）。
