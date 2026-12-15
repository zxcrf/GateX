import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import tailwind from '../../../tailwind.config'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import AppSidebar from '../AppSidebar.vue'
import TopBar from '../TopBar.vue'
import { SIDEBAR_COLLAPSED_KEY } from '../sidebarState'
import { $, $$, click, loginAs, waitFor } from '../../views/team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

beforeEach(() => localStorage.clear())
afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

async function shell(email: string, index = 0, path = '/dashboard') {
  const { pinia } = await loginAs(email, index)
  localStorage.removeItem(SIDEBAR_COLLAPSED_KEY)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' }, meta: { titleKey: 'nav.dashboard' } }] })
  await router.push(path)
  const plugins = { global: { plugins: [router, pinia] } }
  mountReal(TopBar, plugins)
  mountReal(AppSidebar, { props: { open: true }, ...plugins })
  await flushPromises()
  return { router }
}
const sidebar = () => $('aside')!
const toggle = () => $('[data-test=sidebar-toggle]') as HTMLButtonElement
const links = () => $$('aside nav a')

describe('the top bar and the logo row (AIStack: a 48px bar over the content, a 54px logo row on the grey rail)', () => {
  it('the bar takes the top bar token, the logo row its own; both are Tailwind tokens, not numbers in the markup', async () => {
    await shell('alice@gatex.dev', 0)
    expect($('header')!.classList.contains('h-topbar')).toBe(true)
    expect($('[data-test=sidebar-logo]')!.classList.contains('h-sidebar-logo')).toBe(true)
    const spacing = (tailwind.theme?.extend as { spacing: Record<string, string> }).spacing
    expect(spacing.topbar).toBe('48px')
    expect(spacing['sidebar-logo']).toBe('54px')
  })

  it('the bar has its hairline bottom border; the sidebar has none (its grey sets it apart)', async () => {
    await shell('alice@gatex.dev', 0)
    expect($('header')!.classList.contains('border-b')).toBe(true)
    expect($('[data-test=sidebar-logo]')!.classList.contains('border-b')).toBe(false)
    expect($('aside')!.classList.contains('border-r')).toBe(false)
    expect($('aside')!.classList.contains('bg-canvas')).toBe(true)
  })
})

describe('the page title', () => {
  it('uses a resolved Portal title and keeps standalone title-key translation', async () => {
    const { pinia } = await loginAs('alice@gatex.dev', 0)
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/portal', component: { template: '<i/>' }, meta: { titleKey: 'nav.notFound', title: '服务器标题' } },
        { path: '/standalone', component: { template: '<i/>' }, meta: { titleKey: 'nav.keys' } }
      ]
    })
    await router.push('/portal')
    mountReal(TopBar, { global: { plugins: [router, pinia] } })
    await flushPromises()
    expect($('header h1')!.textContent).toBe('服务器标题')
    await router.push('/standalone')
    expect($('header h1')!.textContent).toBe('API 密钥')
  })
})

describe('the top right is one menu: the person, with the teams in it', () => {
  it('the old team switcher is gone (top bar and sidebar); the bell and the user menu are the two things there', async () => {
    await shell('alice@gatex.dev', 0)
    expect($('[data-test=team-switcher]')).toBeNull()
    expect($('header [data-test=team-switcher-name]')).toBeNull()
    expect($('aside [data-test=user-menu]')).toBeNull()
    const bell = $('header [data-test=bell]')!
    const user = $('header [data-test=user-menu]')!
    // the avatar shows the initial; the name is its accessible name
    expect(user.textContent!.trim()).toBe('A')
    expect(user.getAttribute('aria-label')).toBe('Alice')
    const before = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
    expect(before(bell, user)).toBe(true)
    // exactly one dropdown trigger in the bar (the menu button of a phone aside)
    expect($$('header [aria-haspopup=menu]')).toHaveLength(1)
  })

  it('the trigger shows the person and not the team; the menu lists the teams, 个人资料 and 退出登录, opens by click or the arrow key, closes with Escape', async () => {
    await shell('alice@gatex.dev', 0)
    const trigger = $('header [data-test=user-menu]') as HTMLButtonElement
    expect(trigger.textContent).not.toContain('研发中心')
    expect(trigger.textContent!.trim()).toBe('A')
    click(trigger)
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const labels = $$('[role=menuitem]').map((m) => m.textContent!.trim())
    expect(labels.at(-2)).toBe('个人资料')
    expect(labels.at(-1)).toBe('退出登录')
    expect($('[data-test=menu-logout] svg')!.classList.contains('text-current')).toBe(true)
    expect(labels.join(' ')).toContain('研发中心')
    expect($('[role=menu] [aria-current=true]')!.textContent).toContain('研发中心')
    const separators = $$('[role=menu] [role=separator]')
    expect(separators).toHaveLength(2)
    for (const separator of separators) expect(separator.classList.contains('mx-3')).toBe(true)
    // closes with Escape, opens again with the arrow key from the trigger
    ;(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await waitFor(() => $$('[role=menuitem]').length === 0)
    trigger.parentElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    await waitFor(() => $$('[role=menuitem]').length > 0)
  })
})

describe('the sidebar collapses to an icon rail', () => {
  it('starts expanded; the button is in the logo row, named, and says whether the sidebar is expanded', async () => {
    await shell('admin@gatex.dev', 0)
    expect(sidebar().getAttribute('data-collapsed')).toBe('false')
    expect($('[data-test=sidebar-logo]')!.contains(toggle())).toBe(true)
    expect(toggle().getAttribute('aria-label')).toBe('收起侧栏')
    expect(toggle().getAttribute('aria-expanded')).toBe('true')
    // no tooltips on the full menu
    expect(links().every((a) => !a.hasAttribute('title'))).toBe(true)
    // a mobile drawer has no such button
    expect(toggle().classList.contains('max-md:hidden')).toBe(true)
  })

  it('collapsed: the rail width on wide screens, names and group titles hidden, the logo row keeps the icon only (the expand button is hidden)', async () => {
    await shell('admin@gatex.dev', 0)
    await waitFor(() => links().length > 8)
    click(toggle())
    await flushPromises()
    expect(sidebar().getAttribute('data-collapsed')).toBe('true')
    expect(sidebar().classList.contains('md:w-sidebar-rail')).toBe(true)
    // the drawer on a phone keeps its own width: the base width class stays
    expect(sidebar().classList.contains('w-sidebar')).toBe(true)
    expect(toggle().getAttribute('aria-label')).toBe('展开侧栏')
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    expect($$('aside nav [data-test=sidebar-section-title]').every((d) => d.classList.contains('md:hidden'))).toBe(true)
    expect($$('aside nav a span.truncate').every((s) => s.classList.contains('md:hidden'))).toBe(true)
    const logo = $('[data-test=sidebar-logo]')!
    expect(logo.querySelector('img')?.getAttribute('src')).toContain('logo-aistack.png')
    expect(logo.querySelector('span.truncate')).toBeNull()
    expect(logo.contains(toggle())).toBe(true)
    // the button is hidden; the logo is the expand affordance, but its tooltip is armed only after the
    // 150ms width transition (a parked pointer must not pop it during the collapse)
    expect(toggle().classList.contains('md:hidden')).toBe(true)
    expect(logo.querySelector('a')!.getAttribute('data-gx-tooltip')).toBeNull()
  })

  it('collapsed: after the width transition the logo shows the expand tooltip and clicking it expands, instead of navigating home', async () => {
    await shell('admin@gatex.dev', 0)
    await waitFor(() => links().length > 8)
    click(toggle())
    await flushPromises()
    const logoLink = $('[data-test=sidebar-logo] a')!
    await waitFor(() => logoLink.getAttribute('data-gx-tooltip') === '展开侧栏')
    click(logoLink)
    await flushPromises()
    expect(sidebar().getAttribute('data-collapsed')).toBe('false')
    // expanded again, the logo is a plain home link (no tooltip)
    expect(logoLink.getAttribute('data-gx-tooltip')).toBeNull()
  })

  it('collapsed: every entry shows its name as a tooltip (title) and keeps it as its accessible name', async () => {
    await shell('admin@gatex.dev', 0)
    await waitFor(() => links().length > 8)
    click(toggle())
    await flushPromises()
    // (read in one step: the menu may still be gaining entries as the settings arrive)
    const names = links().map((a) => a.querySelector('span.truncate')!.textContent!.trim())
    expect(links().map((a) => a.getAttribute('title'))).toEqual(names)
    expect(links().map((a) => a.getAttribute('aria-label'))).toEqual(names)
    expect(names.every(Boolean)).toBe(true)
    // expanded again: the tooltips are gone
    click(toggle())
    await flushPromises()
    expect(links().every((a) => !a.hasAttribute('title'))).toBe(true)
    expect(sidebar().classList.contains('md:w-sidebar-rail')).toBe(false)
  })

  it('the state is kept: it is read on the next visit, and a stored "expanded" reads as expanded', async () => {
    await shell('alice@gatex.dev', 0)
    click(toggle())
    expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe('1')
    cleanup()
    const { pinia } = await loginAs('alice@gatex.dev', 0)
    localStorage.setItem(SIDEBAR_COLLAPSED_KEY, '1')
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
    await router.push('/dashboard')
    mountReal(AppSidebar, { props: { open: true }, global: { plugins: [router, pinia] } })
    await flushPromises()
    expect(sidebar().getAttribute('data-collapsed')).toBe('true')
    click(toggle())
    await flushPromises()
    expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe('0')
    expect(sidebar().getAttribute('data-collapsed')).toBe('false')
  })

  it('storage that cannot be read or written is no error: expanded, and the toggle still works for this visit', async () => {
    const { pinia } = await loginAs('alice@gatex.dev', 0)
    const get = Storage.prototype.getItem
    const set = Storage.prototype.setItem
    // only this key is blocked: the session's own storage keeps working
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(function (this: Storage, k: string) {
      if (k === SIDEBAR_COLLAPSED_KEY) throw new Error('blocked')
      return get.call(this, k)
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, k: string, v: string) {
      if (k === SIDEBAR_COLLAPSED_KEY) throw new Error('blocked')
      set.call(this, k, v)
    })
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
    await router.push('/dashboard')
    mountReal(AppSidebar, { props: { open: true }, global: { plugins: [router, pinia] } })
    await flushPromises()
    expect(sidebar().getAttribute('data-collapsed')).toBe('false')
    click(toggle())
    await flushPromises()
    expect(sidebar().getAttribute('data-collapsed')).toBe('true')
  })
})
