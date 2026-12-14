// GateX 设计令牌：逐字取自 AIStack frontend/src/theme/tokens.ts（单一来源）。
// 不要在这里改值：与 AIStack 同步时整文件覆盖。GateX 不用 antd，antd token 经 ./cssVariables.ts 变成 CSS 变量，
// 由 tailwind.config.ts 注入 :root，组件样式只读这些变量。

// 单一色板来源（Single Source of Truth）
// Tailwind（tailwind.config.ts）与 Ant Design（各 layout 的 ConfigProvider）都从这里取值，
// 不再各写一份 hex，杜绝漂移；同时把 Antd 的完整语义 token 补全，让 Antd 组件与 tw UI 一致。
// 官方全量色板（灰阶/核心色/扩展色/语义别名）见 ./blueprint-colors.ts，本文件为其页面映射。

export const palette = {
  // 主色蓝（UI 规范 brand 色阶：Figma DuowenWork 色板按 Ant Design 1~10 规则生成，
  // 500 锚点 #2d72d2 与 Blueprint blue3 一致；色阶权威来源 = UI 设计系统规范）
  primary: {
    DEFAULT: "#2d72d2",
    50: "#f0f9ff",
    100: "#d9eeff",
    200: "#abd2f7",
    300: "#7cb2eb",
    400: "#5291de",
    500: "#2d72d2",
    600: "#1b52ab",
    700: "#0f3885",
    800: "#062059",
    900: "#020f2e",
  },
  // info 与主色同源（500 锚定主色 #2d72d2，保持与 primary 一致）
  info: {
    DEFAULT: "#2d72d2",
    50: "#f0f9ff",
    100: "#d9eeff",
    200: "#abd2f7",
    300: "#7cb2eb",
    400: "#5291de",
    500: "#2d72d2",
    600: "#1b52ab",
    700: "#0f3885",
    800: "#062059",
    900: "#020f2e",
  },
  // 成功（UI 规范 success 色阶，500 锚点 #238551）
  success: {
    DEFAULT: "#238551",
    50: "#e7f6ee",
    100: "#c0ead5",
    200: "#96dcba",
    300: "#6bcf9f",
    400: "#49bf87",
    500: "#238551",
    600: "#1d7045",
    700: "#165838",
    800: "#103b25",
    900: "#092417",
  },
  // 警告（UI 规范 warning 色阶，500 锚点 #c87619）
  warning: {
    DEFAULT: "#c87619",
    50: "#fcf8f2",
    100: "#f9f0e1",
    200: "#f0d9b4",
    300: "#e4c086",
    400: "#daa452",
    500: "#c87619",
    600: "#b76b16",
    700: "#915612",
    800: "#7a490e",
    900: "#4a2b09",
  },
  // 危险（UI 规范 danger 色阶，500 锚点 #cd4246）
  danger: {
    DEFAULT: "#cd4246",
    50: "#fdf3f3",
    100: "#fae8e9",
    200: "#f4c6c8",
    300: "#ec9b9f",
    400: "#e1696e",
    500: "#cd4246",
    600: "#bb3c40",
    700: "#9a3236",
    800: "#81292d",
    900: "#4d191b",
  },
  // 中性冷灰（UI 规范 ink 色阶，HUD 风格；950 与 Blueprint 官方一致）
  neutral: {
    0: "#ffffff",
    50: "#f6f7f9",
    100: "#f1f2f4",
    200: "#dce0e5",
    300: "#c0c5cc",
    400: "#8d959f",
    500: "#6e7780",
    600: "#50555e",
    700: "#40444c",
    800: "#2c313a",
    900: "#1d2127",
    950: "#0c0e12",
  },
};

// Model usage trend series: all colors derive from the semantic palette.
export const modelTrendPalette = {
  models: [palette.primary[500], palette.success[500], palette.warning[500], palette.danger[500], palette.primary[300], palette.success[300], palette.warning[300], palette.danger[300]],
  other: palette.neutral[400],
} as const;


// 给 Tailwind 用的色板（类名保持一致：brand / accent / info / ink / success / warning / danger）
export const tailwindColors = {
  brand: palette.primary,
  accent: palette.primary,
  info: palette.info,
  ink: palette.neutral,
  success: palette.success,
  warning: palette.warning,
  danger: palette.danger,
};

// 字阶（单一来源）：数值供 antd token，Tailwind fontSize 由 tailwind.config.ts 从此映射。
// UI 决策：正文基准 13px，全项目最小字号 12px（不得低于 12）；向上 14 / 16 / 18 三档。
// caption=12 为辅助/徽章微文案下限档；emphasis=14 为正文上一档（强调正文）；16/18 沿用 Tailwind 默认 base/lg。
export const fontScale = {
  caption: { size: 12, lineHeight: 16 },
  body: { size: 13, lineHeight: 20 },
  emphasis: { size: 14, lineHeight: 20 },
} as const;

// 结构边框统一为发丝线（UI 决策）：全站结构边框与 TopBar 底边框 var(--border-secondary) 同源。
// 浅色 rgba(197,203,211,0.5)（官方 gray5 50%），暗色 rgba(255,255,255,0.1)（官方 $pt-dark-divider-white-muted）。
// 注意：输入框/按钮等交互控件边框不在此列（保留 rgba(17,20,24,0.15) 的可交互性强调）。
export const borderTokens = {
  light: "#e1e4e8",
  dark: "rgba(255, 255, 255, 0.1)",
} as const;

// 图标默认色（UI 规范 --icon）：浅色 #4A5562（规范 gray-600）、暗色 #abb3bf
// （Blueprint gray4 = 官方 $pt-dark-icon-color，见 blueprint-colors.ts colorAliases.darkIcon）。
// 以 CSS 变量形态定义在 globals.css（:root / html.dark 的 --icon），由 svg:where(.modo-icon)
// 全局默认规则消费；图标色非文字/边框角色，不进 Tailwind 色阶与 antd token。

// Ant Design 主题 token（浅色），全部由同一份色板推导
export const antdThemeTokens = {
  // 官方尺寸（_variables.scss）：控件高度 30px（7.5×4px）、正文 14px、圆角 4px
  controlHeightSM: 24,
  controlHeight: 30,
  controlHeightLG: 40,
  borderRadius: 4,
  // 品牌色（主色基准 blue3 #2d72d2，与 Tailwind brand-500 锚点一致）
  colorPrimary: palette.primary[500],
  colorSuccess: palette.success[500],
  colorWarning: palette.warning[500],
  colorError: palette.danger[500],
  colorInfo: palette.info[500],
  // 链接色（UI 规范：链接/选中 = brand-600）
  colorLink: palette.primary[600],
  // 文本（UI 规范：主 --text=ink-900 #1d2127、次=ink-600 #50555e、弱=ink-500 #6e7780、更弱=ink-300）
  colorText: palette.neutral[900],
  colorTextSecondary: palette.neutral[600],
  colorTextTertiary: palette.neutral[500],
  colorTextQuaternary: palette.neutral[300],
  colorTextDescription: palette.neutral[600],
  // 边框 / 分割线 / 填充（统一为发丝线，与 TopBar 底边框同源；
  // 同时修正 colorBorderSecondary 原 neutral-300 比主边框更深的语义反转问题）
  colorBorder: borderTokens.light,
  colorBorderSecondary: borderTokens.light,
  colorSplit: borderTokens.light,
  colorFill: "#ffffff", // Figma Neutral.Fill.colorFill = white
  colorFillSecondary: palette.neutral[50],
  // 背景（布局底色 = UI 规范 --bg-secondary = ink-50）
  colorBgContainer: "#ffffff",
  colorBgElevated: "#ffffff",
  colorBgLayout: palette.neutral[50],
  // 品牌色衍生：hover=brand-600、active=brand-700（UI 规范色阶）
  colorPrimaryHover: palette.primary[600],
  colorPrimaryActive: palette.primary[700],
  colorPrimaryBg: palette.primary[50],
  colorPrimaryBgHover: palette.primary[100],
  colorPrimaryBorder: palette.primary[200],
  // 语义色背景 / 边框 / 文字（Alert / Result / Notification / Tag 等）
  colorSuccessBg: palette.success[50],
  colorSuccessBorder: palette.success[200],
  colorSuccessText: palette.success[700],
  colorWarningBg: palette.warning[50],
  colorWarningBorder: palette.warning[200],
  colorWarningText: palette.warning[700],
  colorErrorBg: palette.danger[50],
  colorErrorBorder: palette.danger[200],
  colorErrorText: palette.danger[700],
  colorInfoBg: palette.info[50],
  colorInfoBorder: palette.info[200],
  colorInfoText: palette.info[700],
  // 占位符文字（与正文清晰分层 = ink-400）
  colorTextPlaceholder: palette.neutral[400],
  // 下拉/菜单选中项底色（主色 10% 淡蓝）与悬浮底色（中性 100）
  controlItemBgActive: palette.primary[50],
  controlItemBgHover: palette.neutral[100],
  // 提示气泡底色（UI 规范暗色 --bg-tooltip = ink-900）
  colorBgSpotlight: palette.neutral[900],
  fontFamily: 'Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif',
  // 正文基准 13px（UI 决策，与 fontScale.body、design-system.md §2.2 一致；驱动所有 antd 组件字号）
  fontSize: fontScale.body.size,
  // 最小字号下限 12px（UI 决策）：显式钉住 SM 档，防止 antd 按 13 推导出 11px
  fontSizeSM: fontScale.caption.size,
};

// Ant Design 组件级 token（按 Blueprint 规范打磨基础控件：可见发丝边框、hover 反馈、
// 焦点环、沉稳主色；不影响全局语义 token）
export const antdComponentTokens = {
  Segmented: {
    // 轨道底色对齐 AntD 默认 colorBgLayout（#f5f5f5）。
    // 注意：上方 antdThemeTokens.colorBgLayout 被覆盖为 #fafafa（neutral-50），
    // 导致分段控制器轨道偏白、与 AntD 默认观感不一致，这里显式修正。
    trackBg: "#f5f5f5",
  },
  // 统一控件高度：small=24px/medium=30px/large=40px；圆角 4px；
  // 避免各页面散落 h-10/!h-9/size="large" 等不一致覆盖
  Button: {
    controlHeightSM: 24,
    controlHeight: 30,
    controlHeightLG: 40,
    paddingInlineSM: 8,
    paddingInline: 12,
    paddingInlineLG: 16,
    paddingBlockSM: 0,
    paddingBlock: 4,
    paddingBlockLG: 4,
    borderRadius: 4,
    // 默认按钮（官方 _common.scss pt-button）：白底 + 1px 发丝内描边（走 CSS 变量 --border-primary，
    // 浅色 = rgba(black,0.15)，暗色自动翻转为 rgba(white,0.2)）+ 极淡投影；
    // hover 背景掺灰加深、active 再深一档，边框不变；文字用 UI 规范 --text = ink-900
    defaultBg: "#ffffff",
    defaultColor: palette.neutral[900],
    defaultBorderColor: "var(--border-primary)",
    defaultHoverBg: "#f5f6f7",
    defaultHoverColor: palette.neutral[900],
    defaultHoverBorderColor: "var(--border-primary)",
    defaultActiveBg: "#edeff1",
    defaultActiveColor: palette.neutral[900],
    defaultActiveBorderColor: "var(--border-primary)",
    // 官方投影：0 1px 2px rgba(black,0.1)（默认/主/危险按钮一致）
    defaultShadow: "0 1px 2px rgba(17, 20, 24, 0.1)",
    // 主按钮：brand-500 底白字（hover=brand-600、active=brand-700 由 colorPrimaryHover/Active 驱动）
    primaryColor: "#ffffff",
    primaryShadow: "0 1px 2px rgba(17, 20, 24, 0.1)",
    dangerShadow: "0 1px 2px rgba(17, 20, 24, 0.1)",
    // 禁用态（官方）：文字 rgba(gray1,0.6)、底 rgba(light_gray1,0.5)、无边框
    colorTextDisabled: "rgba(95, 107, 124, 0.6)",
    borderColorDisabled: "transparent",
    colorBgContainerDisabled: "rgba(211, 216, 222, 0.5)",
    // Minimal（文字）按钮（官方 minimal 态）：hover 底 rgba(gray3,0.15)、active 底 rgba(gray3,0.3)
    textHoverBg: "rgba(143, 153, 168, 0.15)",
    textActiveBg: "rgba(143, 153, 168, 0.3)",
  },
  Select: {
    controlHeight: 30,
    borderRadius: 4,
    // 选择器同输入框：默认边框走 CSS 变量 --border-primary（浅色 = rgba(black,0.15)，暗色自动翻转，
    // 变量定义见 globals.css :root/.dark）、hover 边框加深（官方 v4 行为 rgba(black,0.3)）；
    // 聚焦无阴影（用户要求去掉 select 阴影），仅边框变蓝
    colorBorder: "var(--border-primary)",
    hoverBorderColor: "rgba(17, 20, 24, 0.3)",
    activeBorderColor: palette.primary[600],
    activeOutlineColor: "transparent",
    colorTextPlaceholder: palette.neutral[400],
    selectorBg: "#ffffff",
    // 下拉面板：选中项淡蓝底（官方 rgba(blue3,0.1)）+ blue2 文字，hover 中性灰底
    optionSelectedBg: palette.primary[50],
    optionSelectedColor: palette.primary[600],
    optionActiveBg: palette.neutral[100],
  },
  DatePicker: {
    controlHeight: 30,
    borderRadius: 4,
    // 默认边框走 CSS 变量 --border-primary（浅色 = rgba(black,0.15)，暗色自动翻转），hover 加深 0.3，focus 蓝色双描边
    colorBorder: "var(--border-primary)",
    hoverBorderColor: "rgba(17, 20, 24, 0.3)",
    activeBorderColor: palette.primary[600],
    // 聚焦无阴影（用户要求去掉 input 阴影），仅边框变蓝（activeBorderColor）
    activeShadow: "none",
    hoverShadow: "none",
  },
  Input: {
    controlHeight: 30,
    borderRadius: 4,
    // Blueprint 输入框（官方 forms/_common.scss pt-input）：默认边框走 CSS 变量 --border-primary
    // （浅色 = rgba(black,0.15)，暗色自动翻转）、hover 加深，
    // 聚焦无阴影（用户要求去掉 input 阴影），仅边框变蓝
    colorBorder: "var(--border-primary)",
    hoverBorderColor: "rgba(17, 20, 24, 0.3)",
    activeBorderColor: palette.primary[600],
    activeShadow: "none",
    hoverShadow: "none",
  },
  InputNumber: {
    controlHeight: 30,
    borderRadius: 4,
    colorBorder: palette.neutral[200],
    hoverBorderColor: palette.neutral[300],
    activeBorderColor: palette.primary[600],
    // 聚焦无阴影（用户要求去掉 input 阴影），仅边框变蓝
    activeShadow: "none",
    hoverShadow: "none",
  },
  // Blueprint 开关（官方 _controls.scss）：开态 blue3 底（hover blue2），
  // 关态轨道 rgba(gray3,0.3)，滑块白底带 1px 黑描边（antd 滑块无描边 token，背景色已够）
  Switch: {
    colorPrimary: palette.primary[500],
    colorPrimaryHover: palette.primary[600],
    colorTextQuaternary: "rgba(143, 153, 168, 0.3)",
  },
  // 复选框/单选（官方 _controls.scss）：未选边框 gray2 #738091 内描边、勾选 blue3 底白勾
  Checkbox: {
    colorPrimary: palette.primary[500],
    colorBorder: "#738091",
  },
  Radio: {
    colorPrimary: palette.primary[500],
  },
  // 标签页（UI 规范：选中与指示条 = 链接蓝 brand-600）
  Tabs: {
    inkBarColor: palette.primary[600],
    itemSelectedColor: palette.primary[600],
    itemHoverColor: palette.primary[600],
  },
  // 标签（官方 _tag.scss _common）：圆角 4px（$pt-border-radius）
  Tag: {
    borderRadiusSM: 4,
  },
  // 下拉菜单面板：4px 圆角
  Dropdown: {
    borderRadiusLG: 4,
  },
  // 弹窗（globals.css .app-dialog 的外观部分迁入）：清晰头部 + 稳定操作区。
  // 背景/边框色走 CSS 变量（var(--surface)/--surface-2/--border），暗色随 html.dark 自动翻转。
  // 注意：以下 padding/border 键来自 antd prepareComponentToken 内部键（ConfigProvider 可覆盖，
  // 与官方组件 token 同管线合并）；header/body/footer 均不渲染于 Modal.confirm 系弹窗，
  // 故 confirm 观感不受本组影响（其 contentPadding/圆角未动，保持 antd 默认）。
  // 仍留在 globals.css 的部分（无 token 通道）：content 边框与投影、body 最大高度滚动、
  // 关闭按钮定位、小屏响应式 padding。
  Modal: {
    // 头部：加大上下留白，让确认弹窗标题与正文分区更清晰。
    headerBg: "var(--surface)",
    headerPadding: "22px 24px",
    headerBorderBottom: "1px solid var(--border)",
    headerMarginBottom: 0,
    // 主体：正文保持参考弹窗的紧凑单段阅读节奏。
    bodyPadding: "20px 24px",
    // 底部：按钮区与正文保持明确分隔，并留出更稳定的点击区域。
    footerBg: "var(--surface-2)",
    footerPadding: "16px 24px",
    footerBorderTop: "1px solid var(--border)",
    footerMarginTop: 0,
  },
  // 抽屉（globals.css .app-drawer 的 footer 内距迁入：9/24，按钮 30px 合计 48px，与 TopBar 对齐；
  // header/body/content 的背景翻转、min-height、body 内距无组件 token 通道
  // ——Drawer 仅暴露 footerPadding*/zIndexPopup——留在 CSS）
  Drawer: {
    footerPaddingBlock: 9,
    footerPaddingInline: 24,
  },
  // 菜单（管理后台等使用 antd Menu 处）：选中 rgba(blue3,0.1) 淡蓝底 + blue2 文字、
  // hover 灰底、常规项主文字色
  Menu: {
    itemBorderRadius: 4,
    itemSelectedBg: palette.primary[50],
    itemSelectedColor: palette.primary[600],
    itemHoverBg: palette.neutral[100],
    itemColor: palette.neutral[900],
  },
  // 表格统一规范（UI 规范 §7.4）：表头 ink-50 底 + 12px/ink-500 文字（36px 高由 globals.css 锁定）、
  // 数据行 48px（13px 正文行高 20 + 上下 padding 14）、单元格左右 16px、行 hover ink-100、边框全部发丝线
  Table: {
    headerBg: palette.neutral[50],
    headerColor: palette.neutral[600],
    borderColor: borderTokens.light,
    headerSplitColor: borderTokens.light,
    rowHoverBg: palette.neutral[50],
    cellPaddingBlock: 14,
    cellPaddingInline: 16,
    // MD/SM 档钉成同值兜底（antd 无 LG 档 token，默认档即基准）：
    // 防止漏网 size="middle"/"small" 造成密度漂移（antd MD 档默认 inline 仅 8px）
    cellPaddingBlockMD: 14,
    cellPaddingInlineMD: 16,
    cellPaddingBlockSM: 14,
    cellPaddingInlineSM: 16,
  },
  // 分页：显式对齐 AntD 基础分页规范（不受全局 colorFill=white / fontSize=13 污染，
  // 否则 hover 无反馈、字号偏小导致图标/文字/按钮观感偏离标准）
  Pagination: {
    itemSize: 32,
    itemBg: "transparent",
    itemActiveBg: palette.primary[50],
    itemActiveColor: palette.primary[500],
    itemHoverBg: palette.neutral[100],
    itemHoverColor: palette.neutral[800],
    itemColor: palette.neutral[700],
    itemColorDisabled: palette.neutral[400],
    itemBgDisabled: "transparent",
    fontSize: 14,
    borderRadius: 4,
  },
};
