/**
 * The style gate (AIStack: "机制代替纪律", scripts/check-frontend-architecture.mjs). Every page and component takes its
 * look from the design tokens (src/theme/tokens.ts → cssVariables.ts) and the shared classes of
 * styles/components.css; this test fails on the hand-written patterns that let pages drift apart.
 */
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { describe, expect, it } from 'vitest'
import { cssVariables } from '../cssVariables'

const SRC = join(__dirname, '..', '..')

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) {
      if (name === '__tests__' || name === 'showcase' || name === 'mock') continue
      walk(p, out)
    } else if (/\.(vue|css)$/.test(name)) out.push(p)
  }
  return out
}

const files = walk(SRC).map((p) => ({ path: relative(SRC, p), text: readFileSync(p, 'utf8') }))
/** The template of a .vue file (what the page draws), and its <style> blocks. */
const template = (text: string) => text.split(/<script\b/)[0]
const styles = (text: string) => [...text.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/g)].map((m) => m[1]).join('\n')

// Verbatim copies of AIStack decoration (components/auth/AuthShell.tsx): its own gradients and shadows.
const AUTH_DECORATION = new Set(['layouts/AuthLayout.vue', 'layouts/AuthBrandPanel.vue'])

function offenders(pattern: RegExp, pick: (f: { path: string; text: string }) => string, skip: Set<string> = new Set()): string[] {
  return files
    .filter((f) => !skip.has(f.path))
    .flatMap((f) => [...pick(f).matchAll(new RegExp(pattern.source, pattern.flags.includes('g') ? pattern.flags : pattern.flags + 'g'))].map((m) => `${f.path}: ${m[0]}`))
}

const markup = (f: { path: string; text: string }) => (f.path.endsWith('.vue') ? template(f.text) : '')
const css = (f: { path: string; text: string }) => (f.path.endsWith('.vue') ? styles(f.text) : f.text)

describe('style gate: one set of tokens', () => {
  it('no colour literal in a template, a <style> block or a stylesheet (read a token)', () => {
    const literal = /#[0-9a-fA-F]{3,8}\b(?![-\w])|rgba?\([^)]*\)/
    const inMarkup = offenders(literal, (f) => markup(f).replace(/<svg[\s\S]*?<\/svg>/g, ''), AUTH_DECORATION)
    // var(--…) fallbacks aside, a stylesheet holds no colour of its own
    const inCss = offenders(literal, (f) => css(f).replace(/\/\*[\s\S]*?\*\//g, ''))
    expect([...inMarkup, ...inCss]).toEqual([])
  })

  it('no arbitrary font size or colour value (the scale is text-caption / text-body / text-emphasis / text-xs…3xl)', () => {
    expect(offenders(/\btext-\[\d+(?:\.\d+)?px\]/, markup)).toEqual([])
    expect(offenders(/\b(?:text|bg|border|fill|stroke|ring|from|via|to)-\[(?:#|rgb)/, markup, AUTH_DECORATION)).toEqual([])
  })

  it('no Tailwind default palette (only brand / ink / success / warning / danger / info)', () => {
    expect(offenders(/\b(?:text|bg|border|ring|fill|stroke|from|via|to|divide)-(?:gray|slate|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose)-\d{2,3}\b/, markup)).toEqual([])
  })

  it('every design token reaches :root (AIStack globals + antd global and component tokens)', () => {
    for (const name of ['--bg', '--surface', '--border', '--text', '--color-primary', '--color-error-hover', '--control-height', '--font-size', '--box-shadow-secondary', '--btn-default-shadow', '--table-header-bg', '--pagination-item-active-bg', '--segmented-track-bg']) {
      expect(cssVariables[name], name).toBeTruthy()
    }
    expect(Object.values(cssVariables).every((v) => typeof v === 'string' && v.length > 0)).toBe(true)
  })

  it('every var(--…) a style reads is a defined token (a misspelt one would silently draw nothing)', () => {
    // set inline by the components themselves (and, for --reka-*, by reka-ui on its floating content)
    const local = new Set(['--modal-width', '--h', '--select-col-width', '--gx-tooltip-arrow-x', '--qf-grid-columns', '--reka-tooltip-content-transform-origin', '--reka-popover-content-transform-origin'])
    const read = files.flatMap((f) => [...f.text.matchAll(/var\((--[a-z0-9-]+)/g)].map((m) => ({ name: m[1], path: f.path })))
    const tailwind = readFileSync(join(SRC, '..', 'tailwind.config.ts'), 'utf8')
    const all = [...read, ...[...tailwind.matchAll(/var\((--[a-z0-9-]+)/g)].map((m) => ({ name: m[1], path: 'tailwind.config.ts' }))]
    const unknown = all.filter((r) => !r.name.startsWith('--tw-') && !local.has(r.name) && !(r.name in cssVariables)).map((r) => `${r.path}: ${r.name}`)
    expect(unknown).toEqual([])
  })
})

describe('style gate: one way to draw each thing', () => {
  it('tables are the antd table (.gx-table) or GxDataTable', () => {
    const own = new Set(['components/base/GxDataTable.vue', 'views/dashboard/parts/ModelDistribution.vue', 'views/dashboard/parts/DistributionCard.vue'])
    expect(offenders(/<table\b(?![^>]*\bgx-table\b)[^>]*>/, markup, own)).toEqual([])
  })

  it('checkboxes and radios take .gx-checkbox / .gx-radio', () => {
    expect(offenders(/<input\b(?=[^>]*type="(?:checkbox|radio)")(?![^>]*\bgx-(?:checkbox|radio)\b)[^>]*>/, markup)).toEqual([])
  })

  it('links are antd links (.gx-link / link buttons), never underlined', () => {
    // (a dotted underline marks a tooltip trigger, not a link)
    expect(offenders(/class="(?![^"]*decoration-dotted)[^"]*\b(?:hover:)?underline\b[^"]*"/, markup)).toEqual([])
  })

  it('loading placeholders are the AIStack shimmer (.gx-skeleton / GxSkeleton)', () => {
    expect(offenders(/\banimate-pulse\b/, markup)).toEqual([])
  })

  it('warnings and errors in a page are antd alerts (.gx-alert-*), not hand-tinted boxes', () => {
    expect(offenders(/border-(?:warning|danger|success|brand)-500 bg-(?:warning|danger|success|brand)-50\b/, markup)).toEqual([])
    // nor a frame drawn in a status colour (the antd card frame is --border; the status goes in an icon or a tag)
    expect(offenders(/\bborder border-(?:warning|danger|success)-\d{3}\b/, markup)).toEqual([])
  })

  it('the page scroll box is positioned: what is absolute in a page (sr-only texts, overlays) scrolls with it and never makes the document taller than the window', () => {
    const layout = files.find((f) => f.path === 'layouts/AppLayout.vue')!
    const main = /<main\b[^>]*class="([^"]*)"/.exec(markup(layout))?.[1] ?? ''
    expect(main).toMatch(/\boverflow-auto\b/)
    expect(main).toMatch(/\brelative\b/)
    // the shell around it too (the sidebar and the top bar are outside the scroll box)
    const shell = /<div\b[^>]*class="([^"]*\bh-dvh\b[^"]*)"/.exec(markup(layout))?.[1] ?? ''
    expect(shell).toMatch(/\boverflow-hidden\b/)
    expect(shell).toMatch(/\brelative\b/)
  })

  it('form labels are .gx-form-label (no caption-size labels over a field)', () => {
    expect(offenders(/<label\b[^>]*class="[^"]*\btext-caption\b[^"]*"/, markup)).toEqual([])
  })
})
