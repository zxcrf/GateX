import type { Config } from 'tailwindcss'
import plugin from 'tailwindcss/plugin'
import { cssVariables } from './src/theme/cssVariables'
import { fontScale, tailwindColors } from './src/theme/tokens'

const fs = (k: keyof typeof fontScale): [string, { lineHeight: string }] => [
  `${fontScale[k].size}px`,
  { lineHeight: `${fontScale[k].lineHeight}px` }
]

// One source: src/theme/tokens.ts (AIStack's, verbatim). The colour scales below and the CSS variables written into
// :root (src/theme/cssVariables.ts) both come from it; component styles read only those.
const { brand, info, ink, success, warning, danger } = tailwindColors

export default {
  content: ['./index.html', './src/**/*.{vue,ts}'],
  darkMode: 'class',
  theme: {
    // 覆盖而非扩展：默认调色板（gray/blue/teal…）不可用（AIStack AGENTS.md 颜色铁律），accent 为历史别名不导出
    colors: {
      transparent: 'transparent',
      current: 'currentColor',
      inherit: 'inherit',
      white: '#ffffff',
      black: '#000000',
      brand,
      info,
      ink,
      success,
      warning,
      danger,
      border: 'var(--border)',
      'border-strong': 'var(--border-primary)',
      canvas: 'var(--bg)',
      'canvas-hover': 'var(--bg-hover)',
      surface: 'var(--surface)',
      'surface-2': 'var(--surface-2)',
      fg: 'var(--text)',
      'fg-muted': 'var(--text-muted)',
      icon: 'var(--icon)',
      // antd text roles (src/theme/cssVariables.ts)
      heading: 'var(--color-text-heading)',
      secondary: 'var(--color-text-secondary)',
      tertiary: 'var(--color-text-tertiary)',
      quaternary: 'var(--color-text-quaternary)',
      description: 'var(--color-text-description)',
      placeholder: 'var(--color-text-placeholder)',
      disabled: 'var(--color-text-disabled)',
      link: 'var(--color-link)',
      'link-hover': 'var(--color-link-hover)'
    },
    extend: {
      borderRadius: {
        sm: '2px',
        DEFAULT: '4px',
        md: '4px',
        lg: '6px',
        xl: '4px',
        '2xl': '4px',
        '3xl': '4px',
        full: '9999px'
      },
      fontSize: {
        caption: fs('caption'),
        body: fs('body'),
        emphasis: fs('emphasis'),
        md: ['1rem', { lineHeight: '1.5rem' }]
      },
      boxShadow: {
        // Blueprint 极低阴影，靠发丝边框区分层次（glow 不再使用）
        card: '0 1px 2px 0 rgb(27 33 39 / 0.04)',
        glow: 'none',
        // antd 浮层投影（boxShadowSecondary）与弹窗投影（AIStack .app-dialog）
        popover: 'var(--box-shadow-secondary)',
        modal: '0 0 0 1px var(--border), 0 24px 64px rgba(15, 23, 42, 0.2)'
      },
      fontFamily: {
        sans: ['"Inter"', '-apple-system', 'BlinkMacSystemFont', '"PingFang SC"', '"Hiragino Sans GB"', '"Microsoft YaHei"', 'system-ui', 'sans-serif'],
        mono: ['"JetBrains Mono"', 'ui-monospace', 'SFMono-Regular', '"SF Mono"', 'Menlo', 'Monaco', 'Consolas', 'monospace']
      },
      spacing: {
        sidebar: '240px',
        // The icon-only sidebar of a collapsed shell.
        'sidebar-rail': '64px',
        // The logo row of the sidebar (AIStack AdminSidebar: h-[54px]).
        'sidebar-logo': '54px',
        // The height of the top bar (AIStack TopBar: h-[48px]).
        topbar: '48px',
        'ctl-sm': '24px',
        ctl: '30px',
        'ctl-lg': '40px',
        th: '36px',
        tr: '48px'
      }
    }
  },
  plugins: [
    // The design tokens as CSS variables on :root (light theme).
    plugin(({ addBase }) => {
      addBase({ ':root': cssVariables })
    })
  ]
} satisfies Config
