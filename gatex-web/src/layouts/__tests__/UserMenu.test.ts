import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useToast } from '@/components/base'
import { createAppRouter } from '@/router'
import { pageNav } from '@/session/enter'
import * as storage from '@/session/storage'
import { useSessionStore } from '@/stores/session'
import UserMenu from '../UserMenu.vue'
import { currentMember } from '@/api/__tests__/fixtures'

const t = (id: number, path: string, name: string) => ({ id, code: name.toLowerCase(), name, path })
const PARENT = t(2, '/1/2/', 'Parent')
const CHILD = t(3, '/1/2/3/', 'Child')
const memberships = [
  { member_id: 3, role: 'team_admin' as const, status: 'active', native_user_id: 1003, team: CHILD },
  { member_id: 2, role: 'team_admin' as const, status: 'active', native_user_id: 1002, team: PARENT },
  { member_id: 4, role: 'team_member' as const, status: 'active', native_user_id: 1004, team: t(4, '/1/4/', 'Plain') }
]

let wrapper: VueWrapper | null = null

async function setup(list = memberships, current = 2) {
  setActivePinia(createPinia())
  storage.writeGatexSession({
    session_token: 'gxs_1',
    expires_at: new Date(Date.now() + 3600_000).toISOString(),
    user: { id: 1, email: 'a@b', display_name: 'A', must_change_password: false },
    memberships: list
  })
  storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 12, role: 'user' })
  const cur = list.find((m) => m.member_id === current)!
  storage.writeMember(currentMember({ member_id: current, role: cur.role, team: cur.team, native_user_id: 12 }))
  const router = createAppRouter(createMemoryHistory())
  await router.push('/dashboard')
  wrapper = mount(UserMenu, { global: { plugins: [router] }, attachTo: document.body })
  await wrapper.find('button').trigger('click')
  return { wrapper, router, session: useSessionStore() }
}

const items = () => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')]
const rowText = (e: Element) => e.querySelector('[data-test=team-name]')?.textContent ?? e.textContent!.trim()
const key = async (k: string) => {
  const target = document.activeElement ?? document.body
  target.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true }))
  await new Promise((r) => setTimeout(r, 0))
}

describe('UserMenu: the one menu at the top right', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    document.body.innerHTML = ''
    useToast().clear()
  })

  it('the trigger is the person (the avatar with the initial, named for assistive technology); the team name is not on it', async () => {
    const { wrapper: w } = await setup()
    const trigger = w.find('button')
    expect(trigger.text()).toBe('A')
    expect(trigger.text()).not.toContain('Parent')
    expect(trigger.attributes('aria-label')).toBe('A')
    expect(trigger.attributes('aria-haspopup')).toBe('menu')
    expect(trigger.attributes('aria-expanded')).toBe('true')
  })

  it('the content, top to bottom: the teams (parents first), a line, 个人资料, 退出登录', async () => {
    await setup()
    expect(items().map(rowText)).toEqual(['Parent', 'Child', 'Plain', '个人资料', '退出登录'])
    const menu = document.querySelector('[role=menu]')!
    // a line under the person, and one between the last team and 个人资料
    const order = [...menu.querySelectorAll('[data-test=team-row], [role=separator], [data-test=menu-profile], [data-test=menu-logout]')].map((e) => (e.getAttribute('role') === 'separator' ? 'line' : e.getAttribute('data-test')))
    expect(order).toEqual(['line', 'team-row', 'team-row', 'team-row', 'line', 'menu-profile', 'menu-logout'])
    // 退出登录 is red
    // antd Dropdown danger item
    expect(document.querySelector('[data-test=menu-logout]')!.className).toContain('gx-menu-item-danger')
    // no heading over the team list; the group is named for assistive technology
    expect(menu.querySelector('[role=group]')!.getAttribute('aria-label')).toBe('切换团队')
    expect(menu.querySelectorAll('h1, h2, h3, h4, h5').length).toBe(0)
  })

  it('each team has its role chip; children are indented; every row keeps the check column', async () => {
    await setup()
    const rows = [...document.querySelectorAll<HTMLElement>('[data-test=team-row]')]
    expect(rows.map((r) => r.textContent!.replace(/\s+/g, ''))).toEqual(['Parent团队管理员', 'Child团队管理员', 'Plain团队成员'])
    const pad = rows.map((r) => parseInt(r.style.paddingLeft, 10))
    expect(pad[1]).toBeGreaterThan(pad[0])
    rows.forEach((r) => expect(r.querySelector('.w-\\[14px\\]')).not.toBeNull())
  })

  it('the current team is checked and marked aria-current; no other row is', async () => {
    await setup()
    const rows = [...document.querySelectorAll<HTMLElement>('[data-test=team-row]')]
    expect(rows.map((r) => r.querySelector('svg') !== null)).toEqual([true, false, false])
    expect(rows.map((r) => r.getAttribute('aria-current'))).toEqual(['true', null, null])
  })

  it('switching calls the same store action and does the same full page load into /dashboard', async () => {
    const { session } = await setup()
    const select = vi.spyOn(session, 'selectTeam').mockResolvedValue()
    const assign = vi.spyOn(pageNav, 'assign').mockImplementation(() => {})
    items()[1].click()
    await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('/dashboard'))
    expect(select).toHaveBeenCalledWith(3, undefined)
  })

  it('selecting the current team does nothing', async () => {
    const { session } = await setup()
    const select = vi.spyOn(session, 'selectTeam').mockResolvedValue()
    items()[0].click()
    await new Promise((r) => setTimeout(r, 0))
    expect(select).not.toHaveBeenCalled()
  })

  it('a failed switch says why (the server\'s message) and stays where it is', async () => {
    const { session } = await setup()
    vi.spyOn(session, 'selectTeam').mockRejectedValue({ message: '团队已停用' })
    const assign = vi.spyOn(pageNav, 'assign').mockImplementation(() => {})
    items()[1].click()
    await vi.waitFor(() => expect(useToast().toasts.value.some((x) => x.message === '团队已停用')).toBe(true))
    expect(assign).not.toHaveBeenCalled()
  })

  it('a failure without a message says the standard one', async () => {
    const { session } = await setup()
    vi.spyOn(session, 'selectTeam').mockRejectedValue({})
    items()[1].click()
    await vi.waitFor(() => expect(useToast().toasts.value.some((x) => x.message === '进入团队失败')).toBe(true))
  })

  it('a team that needs a second factor or a new password goes to the team selection, as before', async () => {
    for (const reason of ['TOTP_REQUIRED', 'PASSWORD_CHANGE_REQUIRED']) {
      const { session, router } = await setup()
      vi.spyOn(session, 'selectTeam').mockRejectedValue({ reason })
      items()[1].click()
      await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('select-team'))
      expect(useToast().toasts.value).toHaveLength(0)
      wrapper!.unmount()
      document.body.innerHTML = ''
    }
  })

  it('a single team: one row, checked, current, and nothing to click', async () => {
    const { session } = await setup([memberships[1]], 2)
    const select = vi.spyOn(session, 'selectTeam').mockResolvedValue()
    const row = document.querySelector<HTMLElement>('[data-test=team-row]')!
    expect(document.querySelectorAll('[data-test=team-row]')).toHaveLength(1)
    expect(row.tagName).not.toBe('BUTTON')
    expect(row.getAttribute('aria-current')).toBe('true')
    expect(row.getAttribute('aria-disabled')).toBe('true')
    expect(row.querySelector('svg')).not.toBeNull()
    expect(row.textContent).toContain('Parent')
    expect(row.textContent).toContain('团队管理员')
    row.click()
    await new Promise((r) => setTimeout(r, 0))
    // the menu stays open (a click on it is no choice) and nothing was switched
    expect(document.querySelector('[role=menu]')).not.toBeNull()
    expect(select).not.toHaveBeenCalled()
    expect(items().map(rowText)).toEqual(['Parent', '个人资料', '退出登录'])
  })

  it('many teams: the list scrolls inside the menu, the rest of the menu stays in view; no search box', async () => {
    const many = Array.from({ length: 12 }, (_x, i) => ({ member_id: 100 + i, role: 'team_member' as const, status: 'active', native_user_id: 2000 + i, team: t(100 + i, `/1/${100 + i}/`, `Team ${i}`) }))
    await setup(many, 100)
    const list = document.querySelector<HTMLElement>('[data-test=team-list]')!
    expect(list.className).toContain('overflow-y-auto')
    expect(list.className).toMatch(/max-h-\[\d+px\]/)
    expect(list.querySelectorAll('[data-test=team-row]')).toHaveLength(12)
    // profile and logout are outside the scrolling list
    expect(list.contains(document.querySelector('[data-test=menu-profile]'))).toBe(false)
    expect(document.querySelector('input')).toBeNull()
  })

  it('narrow: the menu has one width, never wider than the screen', async () => {
    await setup()
    const box = document.querySelector<HTMLElement>('[role=menu] > div')!
    expect(box.className).toContain('w-[264px]')
    expect(box.className).toContain('max-w-[calc(100vw-1.5rem)]')
    // long names are cut inside the row
    expect(document.querySelector('[data-test=team-name]')!.className).toContain('truncate')
  })

  it('个人资料 goes to the profile, 退出登录 signs out to the login page', async () => {
    const { session, router } = await setup()
    ;(document.querySelector('[data-test=menu-profile]') as HTMLElement).click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('profile'))
    await wrapper!.find('button').trigger('click')
    const logout = vi.spyOn(session, 'logout').mockResolvedValue()
    ;(document.querySelector('[data-test=menu-logout]') as HTMLElement).click()
    await vi.waitFor(() => expect(logout).toHaveBeenCalled())
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('login'))
  })
})

describe('UserMenu: keyboard', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    document.body.innerHTML = ''
  })

  it('the menu is a menu of menu items', async () => {
    await setup()
    const menu = document.querySelector('[role=menu]')!
    expect(menu).not.toBeNull()
    expect(items().length).toBe(5)
    expect(items().every((i) => menu.contains(i))).toBe(true)
  })

  it('the arrow keys walk the teams and then 个人资料 and 退出登录, and round again; Home and End jump', async () => {
    await setup()
    await vi.waitFor(() => expect(document.activeElement).toBe(document.querySelector('[role=menu]')))
    const at = () => rowText(document.activeElement!)
    await key('ArrowDown')
    expect(at()).toBe('Parent')
    await key('ArrowDown')
    expect(at()).toBe('Child')
    await key('ArrowDown')
    expect(at()).toBe('Plain')
    await key('ArrowDown')
    expect(at()).toBe('个人资料')
    await key('ArrowDown')
    expect(at()).toBe('退出登录')
    await key('ArrowDown')
    expect(at()).toBe('Parent')
    await key('ArrowUp')
    expect(at()).toBe('退出登录')
    await key('Home')
    expect(at()).toBe('Parent')
    await key('End')
    expect(at()).toBe('退出登录')
  })

  it('Enter on a team row switches', async () => {
    const { session } = await setup()
    const select = vi.spyOn(session, 'selectTeam').mockResolvedValue()
    vi.spyOn(pageNav, 'assign').mockImplementation(() => {})
    await vi.waitFor(() => expect(document.activeElement).toBe(document.querySelector('[role=menu]')))
    await key('ArrowDown')
    await key('ArrowDown')
    // a button answers Enter with a click (jsdom does not do it for a synthetic key event)
    ;(document.activeElement as HTMLElement).click()
    await vi.waitFor(() => expect(select).toHaveBeenCalledWith(3, undefined))
  })

  it('Escape closes the menu and gives the focus back to the trigger; the arrow key opens it again', async () => {
    const { wrapper: w } = await setup()
    await vi.waitFor(() => expect(document.activeElement).toBe(document.querySelector('[role=menu]')))
    await key('Escape')
    await vi.waitFor(() => expect(document.querySelector('[role=menu]')).toBeNull())
    expect(document.activeElement).toBe(w.find('button').element)
    expect(w.find('button').attributes('aria-expanded')).toBe('false')
    await w.find('button').element.parentElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    await vi.waitFor(() => expect(document.querySelector('[role=menu]')).not.toBeNull())
  })
})
