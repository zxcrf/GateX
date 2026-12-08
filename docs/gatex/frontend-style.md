# gatex-web 前端样式规范（对齐 AIStack）

gatex-web 的界面按 AIStack 前端（Next.js + antd 5 + Tailwind）还原。GateX 不引入 antd 与 React，
外观由同一套 design tokens 驱动。本文说明令牌从哪来、页面怎么用、怎么防止跑偏。

## 1. 令牌：单一来源

| 文件 | 内容 | 能否手改 |
|---|---|---|
| `gatex-web/src/theme/tokens.ts` | AIStack `frontend/src/theme/tokens.ts` 逐字副本：palette、fontScale、borderTokens、antdThemeTokens、antdComponentTokens | 否，与 AIStack 同步时整文件覆盖 |
| `gatex-web/src/theme/blueprint-colors.ts` | AIStack 同名文件副本（Blueprint 官方色板，参考用） | 否 |
| `gatex-web/src/theme/antdDerived.ts` | antd 用默认算法从 antdThemeTokens 算出的全局 token（hover / active / disabled / fill / 投影等 AIStack 实际渲染值） | 否，用脚本生成 |
| `gatex-web/src/theme/cssVariables.ts` | 把上面三者（加 AIStack `globals.css` 的 `:root`）映射成 CSS 变量 | 是，新增变量在这里加 |

`tailwind.config.ts` 用 `tailwindColors` 生成色阶类（brand / info / ink / success / warning / danger），
并把 `cssVariables` 注入 `:root`。组件样式只读 `var(--…)`：

- 全局：`--bg` `--surface` `--border` `--text` `--text-muted` `--icon` …（AIStack globals.css）
- antd 全局：`--color-primary(-hover/-active/-bg)` `--color-error-hover` `--color-text-secondary/-tertiary/-disabled`
  `--color-bg-mask` `--control-height(-sm/-lg)` `--border-radius(-sm/-lg)` `--font-size(-sm/-lg)` `--box-shadow-secondary` …
- antd 组件：`--btn-*` `--input-*` `--select-*` `--picker-*` `--switch-*` `--tabs-*` `--table-*` `--pagination-*`
  `--segmented-*` `--modal-*` `--drawer-*` `--menu-*` `--tag-*`

同步 AIStack 的令牌：

```bash
cp ../AIStack/frontend/src/theme/tokens.ts gatex-web/src/theme/tokens.ts   # 再补回文件头三行注释
node gatex-web/scripts/derive-antd-tokens.mjs ../AIStack/frontend
```

图标同理（modo-icon Duotone，MIT）：`node gatex-web/scripts/extract-modo-icons.mjs ../AIStack/frontend gatex-web/src/components/icons/modoDuotone.ts <名称…>`。

## 2. 页面怎么画（共享件与角色类）

先用 `components/base`、`components/house` 现有组件；需要直接写标记时用 `styles/components.css` 的角色类：

| 场景 | 用法 |
|---|---|
| 按钮 | `GxButton`（default / primary / danger / text / link / filled）；红边危险默认钮 `<GxButton danger>`；图标按钮 `gx-btn gx-btn-text gx-btn-icon-only`。两个汉字的标签像 antd 一样中间留一个空格宽（不改文本）；非彩色按钮里的图标是 `--icon` 色（AIStack globals.css 同名规则） |
| 提示气泡 | 图标按钮（含 CopyButton）悬停 / 键盘聚焦时自动出 antd 深色 Tooltip，文字取 `data-gx-tooltip` → `title` → `aria-label`；`data-gx-tooltip=""` 关闭 |
| 表格行操作 | AIStack DataTableActions：每个操作带图标（编辑 pencil、删除 trash、停用/启用 stop/play …）；1–2 个操作全部行内，3 个及以上时第一个行内、其余进 ⋮（`RowActions`）。行内操作是 24px 图标文字钮（标签作提示），⋮ 菜单项图标在前、危险项红色；详情用 `RowDetailButton`；不能执行的操作是禁用按钮，`title` 说原因 |
| 表格 | `GxDataTable`：表头最后一格自动带「列设置」齿轮（`:column-settings="false"` 关闭，`Column.hideable: false` 不进列表）；操作列标题「操作」、默认 120px、固定在右、左对齐 |
| 输入 | `GxInput` / `GxSelect` / `GxDateRangePicker`；裸 input 用 `gx-input`，组合框用 `gx-field` + `gx-field-input`。`GxInput type="number"` 带 antd InputNumber 的上下把手，`type="date"` 空值显示占位色 |
| 表单 | 每个字段块用 `gx-form-item`（antd Form.Item：下距 24px，最后一项 0）；标签 `gx-form-label`（必填 `*` 在前），帮助 `gx-form-help`，错误 `gx-form-error` |
| 复选 / 单选 | `gx-checkbox` / `gx-radio`，文字标签 `gx-check-label` |
| 卡片 | `gx-card` + `CardHeader`（`gx-card-title` 13px 半粗 + `gx-card-subtitle`，操作放右侧）；设置类页面按 AIStack 设置页模板：每节一张卡，字段网格排布，本节按钮在分隔线下右侧 |
| 抽屉 / 弹窗 | `GxDrawer` size sm 384 / md 448 / lg 672 / xl 1152 或 `width`（表格多的抽屉用 920）；`GxModal` sm 384 / md 512 / lg 672 / xl 896；内容直接放进去，不再套 `p-4`（抽屉自带 20px 24px 28px） |
| 反馈 | `useToast()`：成功 / 信息是顶部居中的 message 小条；错误 / 警告是右上角通知卡片（标题 + 说明，可传 `title`） |
| 小表 | `<table class="gx-table">`，外框 `gx-table-frame` |
| 提示框 | `GxAlert`（type info / success / warning / error，带 antd 实心类型图标；可选 `title`、`banner`，重试等按钮放 `#action`） |
| 链接 | `gx-link` 或 `GxButton variant="link"`（不加下划线） |
| 页签 | `PageHeader` 的 tabs（`gx-tabs` / `gx-tab`）；我的 / 团队 / 全平台 用 `ScopeTabs` |
| 空态 | 表格走 `GxDataTable` 默认；卡片和图表用 `GxEmpty` |
| 加载 | `GxSkeleton` / `gx-skeleton`（AIStack shimmer） |
| 筛选行 | `QueryFilter` + `QueryField`（无字段标题，名称进占位；关键词框用 `GxSearchInput`，带放大镜）；抽屉里的筛选也用它，放不下的字段进「更多」 |
| 页面级操作（新建…） | 有筛选行的页面放进 `QueryFilter` 的 `#extra` 槽：与字段、重置 / 搜索同一行，靠最右；`PageHeader` 的 `#actions` 只用于没有筛选行的页面。窄屏重置 / 搜索换到字段下方，`#extra` 仍在右上 |
| 状态 / 角色标签 | 表格里的状态列和角色列用药丸式 `GxStatusBadge`（AIStack Badge：`tone/15` 底、1px `tone/20` 环；警告、危险文字深一档以达到 AA 对比度；管理员角色红、普通角色灰），与状态并列的小标签（如待改密）同样用它；代码（如 HTTP 状态码）和普通标签（分组、模型名、访问方式）仍用 `GxTag`（antd 边框标签） |
| 指标卡 | `MetricCard`（AIStack 用户页：左侧 40px 图标块、右侧标签 + 数字的紧凑横卡）用于列表页顶部的几项汇总；仪表盘里带趋势、提示的大卡用 `GxStatCard` |
| KPI 块 | 卡片里的一组数字用三行：`gx-kpi-label`（12px 次要色）→ `gx-kpi-value`（`--font-size-heading-4` 18px 半粗、等宽数字；一张卡里最重要的那个加 `gx-kpi-value-lg`，`--font-size-heading-2` 28px）→ `gx-kpi-hint`（12px 次要色）。数字默认正文色，只有表达状态才换色。要读的字不用三级文字色（白底上对比度约 3:1，不到 AA） |
| 卡片内小节 | 一张卡分成几块时，每块的标题用 `gx-card-section`（12px 中粗、次要色）；块与块之间用发丝线（`border-border`），不再套一层带底色的盒子 |
| 趋势图颜色 | 仪表盘（全平台、团队、我的、模型 / 用户详情、南向抽屉）与运维监控的折线、面积、柱图，颜色跟着指标走，不跟着序列在图里的位置走：一律用 `components/charts/metricColours.ts` 的 `METRIC_COLOURS`（`colour: C.ttft` 等；单序列图用 `tone`），不再写 `colour: 2` 这样的序号。蓝色系 = 用量（深蓝请求 / QPS，蓝 Token：输入、总 Token、TPS、Prefill 输入，浅蓝缓存：命中实线、写入虚线）；绿 = 输出与输出速率；橙 = 时延（深橙 TTFT，浅橙请求耗时 / 平均响应 / 延迟分布）；红只给错误（深红 SLA 错误，红 上游错误，与错误分布卡的上游同色）；灰 = 不是独立计数的（缓存命中率、上游切换率、业务限制）；深绿 = 金额（团队趋势的费用）。同一指标的变体同色、换线型：P90 虚线配 P50 / 平均实线。分类图（模型、套餐、API Key 的环图）仍按 `SERIES_CLASSES` 顺序 |
| Token 口径 | 页面上的「输入」一律含缓存命中与缓存写入（未缓存输入 + 缓存命中 + 缓存写入），合计 = 输入 + 输出，TPM / TPS 同口径。唯一例外是「首 Token 延迟与 Prefill 输入」图的 Prefill 输入（未缓存输入 + 缓存写入，不含缓存命中）：卡片右上有「不含缓存命中」标签，图例名与帮助文案都写明 |
| 构成条 | 一个总量按几种状态的构成用 `gx-meter`：子元素每段 `flex-grow = 数量`，颜色由使用处给：有问题的段用状态色（琥珀、红），正常的段用主色的深浅或灰，不给正常的段上绿；下方配同色小方块的图例与数字 |
| 紧凑小表 | 卡片里的对照表、明细表：`gx-table gx-table-compact`（表头 30px、行 32px）；直接放在卡片里不要外框时再加 `gx-table-plain`（只留表头下一条发丝线，行间不画线）；数字列的表头和单元格都写 `text-right`；限高滚动时外层 `gx-table-frame max-h-… overflow-auto`、表加 `gx-table-sticky` |
| 403 / 404 | `views/errors/ErrorPage.vue`（AIStack `/forbidden`：不带外壳、灰底居中，路由 `layout: 'blank'`） |

## 3. 闸门

`src/theme/__tests__/styleGate.spec.ts` 随 `pnpm test` 运行，以下任一出现即失败：

- 模板、`<style>`、样式表里的色值字面量（`#…`、`rgb()`）；AIStack AuthShell 原样装饰除外
- 任意字号 `text-[Npx]`、任意颜色值 `bg-[#…]`
- Tailwind 默认色板（gray / blue / rose …）
- 没有 `gx-table` 的裸 `<table>`、没有 `gx-checkbox` 的复选框、`animate-pulse`
- 手写的语义色提示框、用状态色画的边框（状态放进图标或标签）、caption 字号的表单标签
- 带下划线的链接（虚线下划线的提示触发器除外）
- 读了未定义的 `var(--…)`
