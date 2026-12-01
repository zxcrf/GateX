# gatex-web/src/components/base/internal/

## Responsibility

Internal Support Modules —— `components/base` 的私有实现层：composable、模块级单例服务、常量与持久化工具。不对外暴露，仅由 base 内部消费，少量经 `base/index.ts` 再导出。

## Design

- 三类文件：Vue composable（`useModalPortal`、`useOverlayLayer`、`usePersistedPageSize`）、无状态纯函数模块（`focusTrap`、`tableLayout`、`tablePreferences`、`fieldLabel`）、模块级单例服务（`iconTooltip`）。
- `overlayStack.ts` —— 全局浮层栈。`Entry { id, close, contains?, closeOnEscape, closeOnOutside, lockScroll }`；`useOverlayLayer(open, opts)` 返回 `{ zIndex, isTop }`。z-index 从 `OVERLAY_BASE_Z = 1000` 按打开顺序递增；Esc 与 outside-click 只派发给 `top()`；滚动锁用 `lockCount` + `overlay-open` class；`listening` 标志保证全局监听只在栈非空时挂载。
- `modalPortal.ts` —— `MODAL_ROOT = '[role="dialog"][aria-modal="true"]'`；`modalRootOf(el)` 用 `closest` 找宿主 modal；`useModalPortal(anchor, open)` 在 `open` 变 true 的 **pre-flush** watcher 里决定 Teleport 目标（modal 或 `'body'`），因此必须在组件自身的 open watcher 之前调用。
- `focusTrap.ts` —— `FOCUSABLE` 选择器常量 + `trapTab(event, container)`（Tab/Shift+Tab 循环；容器内无可聚焦元素时把焦点给容器）+ `restoreFocus(el)`（`isConnected` 检查后静默归还，元素已移除不报错）。
- `iconTooltip.ts` —— 单例委托服务。`TRIGGER = '.gx-btn-icon-only, [data-gx-tooltip]'`，`SHOW_DELAY`/`HIDE_DELAY` = 100ms，`GAP = 12` / `EDGE = 4` 对齐 antd Tooltip 的箭头偏移；文本优先级 `data-gx-tooltip` → `title` → `aria-label`，`data-gx-tooltip=""` 显式退出；气泡显示期间把 `title` 暂存到 `data-gx-title` 防止浏览器原生气泡叠加；`aria-expanded="true"` 时不弹（自身弹层已开）；`MutationObserver` 跟踪 DOM 变化。
- `tableLayout.ts` —— `SELECT_COL_WIDTH = 40`，同时作为 `--select-col-width` CSS 变量的来源，供第二个 sticky 列的 `left` 偏移。
- `tablePreferences.ts` —— 分页偏好单一来源。`DEFAULT_TABLE_PAGE_SIZE = 20`、`DEFAULT_TABLE_PAGE_SIZE_OPTIONS = [10, 20, 50]`、`MIN_TABLE_PAGE_SIZE = 5`；`normalizeTablePageSize` 向上取到最近的合法选项，`getConfiguredTablePageSizeOptions` 返回副本（防外部改写）。
- `usePersistedPageSize.ts` —— `STORAGE_KEY = 'gatex-table-page-size'`，读写 localStorage 并统一经 `normalizeTablePageSize` 归一；storage 异常只 `console.warn`，不抛。
- `fieldLabel.ts` —— `fieldLabelKey: InjectionKey<ComputedRef<string | undefined>>`，让 `house/QueryField` 把筛选名注入给内部控件（无 caption 的筛选行里，input 用它当 placeholder，select 用它当空值占位）。
- `AntdIcon.vue` —— 内联 `@ant-design/icons-svg` 4.5 的 path（`close`、`checkCircleFilled`、`closeCircleFilled`、`exclamationCircleFilled`、`infoCircleFilled`），避免引入整个 antd 图标包；`viewBox="64 64 896 896"`、`fill="currentColor"`、`aria-hidden="true"`。
- 依赖方向严格单向：本目录只 import `vue`，不 import `components/base` 的任何组件，也不 import `components/house`（`fieldLabel.ts` 只声明 `InjectionKey`，由 house 侧 provide）。因此不存在循环依赖。
- `useOverlayLayer(open, opts)` 的 `opts` 契约：`close()`（必填，Esc/外部点击时调用）、`closeOnEscape?: () => boolean`（默认 true，可按 props 动态关掉）、`closeOnOutside?: boolean`、`contains?: (target: Node) => boolean`（判定「点在浮层内部」，用于 Teleport 到 body 后仍能识别自身面板）、`lockScroll?: boolean`。返回 `{ zIndex: Ref<number>, isTop: () => boolean }`。
- 命名约定：composable 一律 `use*` 前缀且返回对象（不返回裸 ref）；常量全大写 `SNAKE_CASE`；`InjectionKey` 变量以 `Key` 结尾（`fieldLabelKey`）。
- 边界与容错：所有 `localStorage` 访问都包 try/catch（隐私模式/配额满时静默降级为「本次访问有效」）；`restoreFocus` 检查 `isConnected` 后才 `focus()`；`iconTooltip` 在 `document` 上只装一次（`installed` 标志），组件卸载不需要清理。
- 不在此目录的东西：任何业务语义（团队、余额、密钥）、任何 `@/api` 调用、任何 i18n 文案。这里只有机制，没有内容。
- 新增浮层的正确姿势：`useOverlayLayer(open, { close, closeOnOutside, contains, lockScroll })` 拿 `zIndex` 绑到面板 style，`useModalPortal(anchor, open)` 拿 Teleport 目标，`trapTab` 绑 keydown，`restoreFocus` 在关闭时归还焦点——四件套缺一就会出现「Esc 关错层」「弹层被 modal 遮住」「焦点丢失」。
- 调试入口：浮层栈是模块级单例，`stack` 数组即当前打开顺序；排查 z-index 冲突时看 `seq` 与各 Entry 的 `id` 即可，无需在组件里打点。

## Flow

- 打开浮层：组件 `open` ref → `useOverlayLayer` 注册 Entry → 拿到递增 `zIndex` → `useModalPortal` 在 pre-flush 决定 Teleport 目标 → 面板挂载 → 关闭时注销 Entry、解锁滚动、`restoreFocus`。
- 键盘：Esc 由 overlayStack 的全局 keydown 派发给栈顶 Entry 的 `close()`；Tab 由组件 keydown 调 `trapTab`。
- 分页尺寸：`getPersistedPageSize()` 读 localStorage → `normalizeTablePageSize` → 作为 `GxPagination` 的 `pageSize` 初值；用户切换后 `setPersistedPageSize` 写回。
- tooltip：指针进入触发元素 → 100ms 后 `showTimer` 建气泡并测量定位 → 离开 100ms 后 `hideTimer` 移除并还原 `title`。

## Integration

- 被 `components/base` 内部消费：`GxModal`/`GxDrawer`/`GxDropdown`/`GxSelect`/`GxDateRangePicker`/`GxDataTable` 用 `overlayStack` + `modalPortal`；`GxDataTable` 用 `tableLayout` + `tablePreferences`；`GxPagination` 用 `tablePreferences`；`GxInput`/`GxSelect` inject `fieldLabelKey`。
- 对外仅经 `base/index.ts` 再导出：`getPersistedPageSize`、`setPersistedPageSize`、`DEFAULT_TABLE_PAGE_SIZE`、`DEFAULT_TABLE_PAGE_SIZE_OPTIONS`、`getConfiguredTablePageSizeOptions`、`normalizeTablePageSize`。
- `fieldLabelKey` 是 base ↔ house 的唯一反向依赖点：`house/QueryField.vue` provide，`base/GxInput.vue` / `base/GxSelect.vue` inject。
- 测试：`base/__tests__/iconTooltip.spec.ts`、`overlays.spec.ts`、`feedbackOverlays.spec.ts` 覆盖本目录行为。
