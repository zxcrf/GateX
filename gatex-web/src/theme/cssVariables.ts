// The design tokens as CSS custom properties: tailwind.config.ts writes them into :root, and every component style
// (styles/components.css, the <style> blocks, arbitrary Tailwind values) reads them with var(--…) — no colour, size or
// shadow is written anywhere else. Sources, all from AIStack:
//   - globals: frontend/src/app/globals.css (:root of the Token Nexus theme)
//   - antd global tokens: ./tokens.ts antdThemeTokens, completed by antd's algorithm in ./antdDerived.ts
//   - antd component tokens: ./tokens.ts antdComponentTokens
import { antdDerived as d } from './antdDerived'
import { antdComponentTokens as c, borderTokens, palette } from './tokens'

const px = (n: number): string => `${n}px`
const oneLine = (s: string): string => s.replace(/\s+/g, ' ').trim()
/** antd Switch prepareComponentToken: the track is one text line tall, the handle sits 2px in. */
const switchTrack = Math.round(d.fontSize * d.lineHeight)
const switchPadding = 2

/** AIStack globals.css :root (light). */
const globals = {
  '--bg': palette.neutral[50],
  '--bg-hover': '#edeff2',
  '--surface': '#ffffff',
  '--surface-2': palette.neutral[100],
  '--border': borderTokens.light,
  '--border-primary': 'rgba(17, 20, 24, 0.15)',
  '--border-secondary': borderTokens.light,
  '--text': palette.neutral[900],
  '--text-muted': palette.neutral[500],
  '--icon': '#4A5562',
  '--brand': palette.primary[500],
  '--scrollbar-thumb': 'rgba(17, 20, 24, 0.16)',
  '--scrollbar-thumb-hover': 'rgba(17, 20, 24, 0.3)',
  // globals.css: focus-outline (Blueprint 2px solid rgba(blue2, 0.752)), .glass top bar, .skeleton shimmer
  '--focus-outline': '2px solid rgba(33, 93, 176, 0.752)',
  '--glass-bg': 'rgba(255, 255, 255, 0.7)',
  '--skeleton-from': palette.neutral[100],
  '--skeleton-to': palette.neutral[200],
  // globals.css .app-dialog: outer ring + large shadow of the dialog
  '--modal-shadow': '0 0 0 1px var(--border), 0 24px 64px rgba(15, 23, 42, 0.2)',
  '--modal-radius': '8px'
}

/** antd global (seed / map / alias) tokens. */
const global = {
  '--color-primary': d.colorPrimary,
  '--color-primary-hover': d.colorPrimaryHover,
  '--color-primary-active': d.colorPrimaryActive,
  '--color-primary-bg': d.colorPrimaryBg,
  '--color-primary-bg-hover': d.colorPrimaryBgHover,
  '--color-primary-border': d.colorPrimaryBorder,
  '--color-success': d.colorSuccess,
  '--color-success-bg': d.colorSuccessBg,
  '--color-success-border': d.colorSuccessBorder,
  '--color-success-text': d.colorSuccessText,
  '--color-warning': d.colorWarning,
  '--color-warning-bg': d.colorWarningBg,
  '--color-warning-border': d.colorWarningBorder,
  '--color-warning-text': d.colorWarningText,
  '--color-error': d.colorError,
  '--color-error-hover': d.colorErrorHover,
  '--color-error-active': d.colorErrorActive,
  '--color-error-border-hover': d.colorErrorBorderHover,
  '--color-error-bg': d.colorErrorBg,
  '--color-error-border': d.colorErrorBorder,
  '--color-error-text': d.colorErrorText,
  '--color-info': d.colorInfo,
  '--color-info-bg': d.colorInfoBg,
  '--color-info-border': d.colorInfoBorder,
  '--color-info-text': d.colorInfoText,
  '--color-link': d.colorLink,
  '--color-link-hover': d.colorLinkHover,
  '--color-link-active': d.colorLinkActive,
  '--color-text': d.colorText,
  '--color-text-secondary': d.colorTextSecondary,
  '--color-text-tertiary': d.colorTextTertiary,
  '--color-text-quaternary': d.colorTextQuaternary,
  '--color-text-placeholder': d.colorTextPlaceholder,
  '--color-text-disabled': d.colorTextDisabled,
  '--color-text-heading': d.colorTextHeading,
  '--color-text-label': d.colorTextLabel,
  '--color-text-description': d.colorTextDescription,
  '--color-text-light-solid': d.colorTextLightSolid,
  '--color-bg-container': d.colorBgContainer,
  '--color-bg-elevated': d.colorBgElevated,
  '--color-bg-layout': d.colorBgLayout,
  '--color-bg-spotlight': d.colorBgSpotlight,
  '--color-bg-mask': d.colorBgMask,
  '--color-bg-container-disabled': d.colorBgContainerDisabled,
  '--color-bg-text-hover': d.colorBgTextHover,
  '--color-bg-text-active': d.colorBgTextActive,
  '--color-fill': d.colorFill,
  '--color-fill-secondary': d.colorFillSecondary,
  '--color-fill-tertiary': d.colorFillTertiary,
  '--color-fill-quaternary': d.colorFillQuaternary,
  '--color-fill-alter': d.colorFillAlter,
  '--color-border': d.colorBorder,
  '--color-border-secondary': d.colorBorderSecondary,
  '--color-split': d.colorSplit,
  '--color-icon': d.colorIcon,
  '--color-icon-hover': d.colorIconHover,
  '--control-height-sm': px(d.controlHeightSM),
  '--control-height': px(d.controlHeight),
  '--control-height-lg': px(d.controlHeightLG),
  '--control-item-bg-active': d.controlItemBgActive,
  '--control-item-bg-hover': d.controlItemBgHover,
  '--border-radius': px(d.borderRadius),
  '--border-radius-sm': px(d.borderRadiusSM),
  '--border-radius-lg': px(d.borderRadiusLG),
  '--font-family': d.fontFamily,
  '--font-size': px(d.fontSize),
  '--font-size-sm': px(d.fontSizeSM),
  '--font-size-lg': px(d.fontSizeLG),
  '--font-size-heading-2': px(d.fontSizeHeading2),
  '--font-size-heading-3': px(d.fontSizeHeading3),
  '--font-size-heading-4': px(d.fontSizeHeading4),
  '--font-size-heading-5': px(d.fontSizeHeading5),
  // unitless, as antd: 13px × 1.6153846 = 21px (fontHeight); the 12px tag line 12 × 1.8 = 21.6px
  '--line-height': String(d.lineHeight),
  '--line-height-sm': String(d.lineHeightSM),
  '--font-weight-strong': String(d.fontWeightStrong),
  '--box-shadow': oneLine(d.boxShadow),
  '--box-shadow-secondary': oneLine(d.boxShadowSecondary),
  '--box-shadow-tertiary': oneLine(d.boxShadowTertiary),
  // the drawer opens from the right: antd draws boxShadowDrawerRight on its panel
  '--box-shadow-drawer': oneLine(d.boxShadowDrawerRight)
}

/** antd component tokens (AIStack's overrides; the rest follow the globals above, as in antd). */
const components = {
  '--segmented-track-bg': c.Segmented.trackBg,
  '--segmented-item-color': d.colorTextLabel,
  '--segmented-item-hover-bg': d.colorFillSecondary,
  '--segmented-item-selected-bg': d.colorBgElevated,

  '--btn-height-sm': px(c.Button.controlHeightSM),
  '--btn-height': px(c.Button.controlHeight),
  '--btn-height-lg': px(c.Button.controlHeightLG),
  '--btn-padding-inline-sm': px(c.Button.paddingInlineSM),
  '--btn-padding-inline': px(c.Button.paddingInline),
  '--btn-padding-inline-lg': px(c.Button.paddingInlineLG),
  '--btn-radius': px(c.Button.borderRadius),
  '--btn-default-bg': c.Button.defaultBg,
  '--btn-default-color': c.Button.defaultColor,
  '--btn-default-border': c.Button.defaultBorderColor,
  '--btn-default-hover-bg': c.Button.defaultHoverBg,
  '--btn-default-hover-color': c.Button.defaultHoverColor,
  '--btn-default-hover-border': c.Button.defaultHoverBorderColor,
  '--btn-default-active-bg': c.Button.defaultActiveBg,
  '--btn-default-active-color': c.Button.defaultActiveColor,
  '--btn-default-active-border': c.Button.defaultActiveBorderColor,
  '--btn-default-shadow': c.Button.defaultShadow,
  '--btn-primary-color': c.Button.primaryColor,
  '--btn-primary-shadow': c.Button.primaryShadow,
  '--btn-danger-shadow': c.Button.dangerShadow,
  '--btn-disabled-color': c.Button.colorTextDisabled,
  '--btn-disabled-border': c.Button.borderColorDisabled,
  '--btn-disabled-bg': c.Button.colorBgContainerDisabled,
  '--btn-text-hover-bg': c.Button.textHoverBg,
  '--btn-text-active-bg': c.Button.textActiveBg,

  '--select-height': px(c.Select.controlHeight),
  '--select-radius': px(c.Select.borderRadius),
  '--select-border': c.Select.colorBorder,
  '--select-hover-border': c.Select.hoverBorderColor,
  '--select-active-border': c.Select.activeBorderColor,
  '--select-placeholder': c.Select.colorTextPlaceholder,
  '--select-selector-bg': c.Select.selectorBg,
  '--select-option-selected-bg': c.Select.optionSelectedBg,
  '--select-option-selected-color': c.Select.optionSelectedColor,
  '--select-option-active-bg': c.Select.optionActiveBg,

  '--picker-height': px(c.DatePicker.controlHeight),
  '--picker-radius': px(c.DatePicker.borderRadius),
  '--picker-border': c.DatePicker.colorBorder,
  '--picker-hover-border': c.DatePicker.hoverBorderColor,
  '--picker-active-border': c.DatePicker.activeBorderColor,

  '--input-height': px(c.Input.controlHeight),
  '--input-radius': px(c.Input.borderRadius),
  '--input-border': c.Input.colorBorder,
  '--input-hover-border': c.Input.hoverBorderColor,
  '--input-active-border': c.Input.activeBorderColor,
  '--input-number-border': c.InputNumber.colorBorder,
  '--input-number-hover-border': c.InputNumber.hoverBorderColor,

  '--switch-on-bg': c.Switch.colorPrimary,
  '--switch-on-hover-bg': c.Switch.colorPrimaryHover,
  '--switch-off-bg': c.Switch.colorTextQuaternary,
  '--switch-off-hover-bg': d.colorTextTertiary,
  // antd Switch handleShadow (its component default)
  '--switch-handle-shadow': '0 2px 4px 0 rgba(0, 35, 11, 0.2)',
  // antd Switch component defaults: track height = fontSize × lineHeight, handle = height - 2 × padding,
  // min width = 2 × handle + 4 × padding (21 / 17 / 42 / 2)
  '--switch-track-height': px(switchTrack),
  '--switch-handle-size': px(switchTrack - 2 * switchPadding),
  '--switch-track-min-width': px((switchTrack - 2 * switchPadding) * 2 + switchPadding * 4),
  '--switch-track-padding': px(switchPadding),

  '--checkbox-color': c.Checkbox.colorPrimary,
  '--checkbox-border': c.Checkbox.colorBorder,
  '--radio-color': c.Radio.colorPrimary,

  '--tabs-ink-bar': c.Tabs.inkBarColor,
  '--tabs-item-selected': c.Tabs.itemSelectedColor,
  '--tabs-item-hover': c.Tabs.itemHoverColor,

  '--tag-radius': px(c.Tag.borderRadiusSM),
  '--tag-default-bg': palette.neutral[50],
  '--tag-default-color': palette.neutral[700],

  '--dropdown-radius': px(c.Dropdown.borderRadiusLG),

  '--modal-header-bg': c.Modal.headerBg,
  '--modal-header-padding': c.Modal.headerPadding,
  '--modal-header-border': c.Modal.headerBorderBottom,
  '--modal-body-padding': c.Modal.bodyPadding,
  '--modal-footer-bg': c.Modal.footerBg,
  '--modal-footer-padding': c.Modal.footerPadding,
  '--modal-footer-border': c.Modal.footerBorderTop,

  '--drawer-footer-padding': `${px(c.Drawer.footerPaddingBlock)} ${px(c.Drawer.footerPaddingInline)}`,

  '--menu-item-radius': px(c.Menu.itemBorderRadius),
  '--menu-item-selected-bg': c.Menu.itemSelectedBg,
  '--menu-item-selected-color': c.Menu.itemSelectedColor,
  '--menu-item-hover-bg': c.Menu.itemHoverBg,
  '--menu-item-color': c.Menu.itemColor,

  '--table-header-bg': c.Table.headerBg,
  '--table-header-color': c.Table.headerColor,
  '--table-header-weight': String(d.fontWeightStrong),
  '--table-border': c.Table.borderColor,
  '--table-header-split': c.Table.headerSplitColor,
  '--table-row-hover-bg': c.Table.rowHoverBg,
  '--table-row-selected-bg': d.controlItemBgActive,
  // the shade beside a fixed column while the table scrolls sideways
  '--table-fixed-shadow': 'rgba(0, 0, 0, 0.08)',
  '--table-cell-padding-block': px(c.Table.cellPaddingBlock),
  '--table-cell-padding-inline': px(c.Table.cellPaddingInline),

  '--pagination-item-size': px(c.Pagination.itemSize),
  '--pagination-item-bg': c.Pagination.itemBg,
  '--pagination-item-active-bg': c.Pagination.itemActiveBg,
  '--pagination-item-active-color': c.Pagination.itemActiveColor,
  '--pagination-item-hover-bg': c.Pagination.itemHoverBg,
  '--pagination-item-hover-color': c.Pagination.itemHoverColor,
  '--pagination-item-color': c.Pagination.itemColor,
  '--pagination-item-color-disabled': c.Pagination.itemColorDisabled,
  '--pagination-font-size': px(c.Pagination.fontSize),
  '--pagination-radius': px(c.Pagination.borderRadius)
}

/**
 * AIStack notify() / notifyError() cards (components/ui/Feedback.tsx). Its FeedbackProvider's antd <App> sits outside
 * the themed ConfigProvider, so these notification cards render with antd's DEFAULT theme, not the Token Nexus one
 * (measured: text rgba(0,0,0,.88), info icon #1677ff, radius 8). Mirrored here so GateX draws what AIStack shows.
 */
const notification = {
  '--notification-width': '384px',
  '--notification-radius': '8px',
  '--notification-bg': '#ffffff',
  '--notification-shadow': '0 6px 16px 0 rgba(0, 0, 0, 0.08), 0 3px 6px -4px rgba(0, 0, 0, 0.12), 0 9px 28px 8px rgba(0, 0, 0, 0.05)',
  '--notification-text': 'rgba(0, 0, 0, 0.88)',
  '--notification-close': 'rgba(0, 0, 0, 0.45)',
  '--notification-close-hover': 'rgba(0, 0, 0, 0.88)',
  '--notification-close-hover-bg': 'rgba(0, 0, 0, 0.06)',
  '--notification-icon-success': '#52c41a',
  '--notification-icon-info': '#1677ff',
  '--notification-icon-warning': '#faad14',
  '--notification-icon-error': '#ff4d4f'
}

export const cssVariables: Record<string, string> = { ...globals, ...global, ...components, ...notification }
