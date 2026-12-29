import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import UsersView from '../UsersView.vue'
import { $, $$, captureRequests, click, menuItem, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

// 用户管理 → 成员关系: put an existing person into another team, or change the role of one membership,
// without leaving the person's page (what used to be done with a console script).

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=users-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=user-email]')!.textContent === email)!
const drawerRows = () => $$('.drawer-panel tbody tr').filter((r) => r.querySelector('[data-test=membership-balance]'))
const drawerRow = (teamName: string) => drawerRows().find((r) => r.querySelector('td')?.textContent?.includes(teamName))
const roleOf = (teamName: string) => drawerRow(teamName)!.querySelectorAll('td')[1].textContent!.trim()
const toasts = () => useToast().toasts.value.map((x) => x.message)

async function mount() {
  cap = captureRequests()
  await mountView(UsersView, '/platform/users', 'admin@gatex.dev', 0, '/platform/users')
  await waitFor(() => rows().length > 0)
  await flushPromises()
}

async function openDrawer(email: string) {
  click(rowOf(email).querySelector('[data-test=row-inline]'))
  await waitFor(() => drawerRows().length > 0)
}

async function pick(selectId: string, text: string) {
  click(document.getElementById(selectId))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.includes(text)))
  await flushPromises()
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('成员关系 drawer · 调整角色', () => {
  it('makes a membership team administrator; the other memberships are not touched', async () => {
    await mount()
    await openDrawer('bob@gatex.dev')
    expect(roleOf('平台组')).toBe('团队成员')
    click(await menuItem(drawerRow('平台组')!.querySelector('[data-test=row-more]')!, '调整角色'))
    await waitFor(() => !!$('[data-test=role-options]'))
    expect($('.modal-content .modal-title')!.textContent).toContain('bob@gatex.dev（平台组）')
    click($$('[data-test=role-options] input').find((i) => (i as HTMLInputElement).value === 'team_admin'))
    await flushPromises()
    click($('[data-test=role-save]'))
    await waitFor(() => roleOf('平台组') === '团队管理员')
    const patches = cap.where('PATCH', '/gatex/team/members/4')
    expect(patches).toHaveLength(1)
    expect(patches[0].body).toEqual({ role: 'team_admin' })
  })

  it('the administrator cannot change the role of their own membership', async () => {
    await mount()
    await openDrawer('admin@gatex.dev')
    const item = await menuItem(drawerRow('总部')!.querySelector('[data-test=row-more]')!, '调整角色')
    expect(item.hasAttribute('disabled')).toBe(true)
  })
})

describe('成员关系 drawer · 加入团队', () => {
  it('adds the person to another team as team administrator, keeping the existing membership', async () => {
    await mount()
    await openDrawer('bob@gatex.dev')
    click($('[data-test=join-team]'))
    await waitFor(() => !!$('#member-team'))
    expect($$('.drawer-title').map((h) => h.textContent)).toContain('bob@gatex.dev 加入团队')
    const email = $<HTMLInputElement>('#member-email')!
    expect(email.value).toBe('bob@gatex.dev')
    expect(email.readOnly).toBe(true)
    expect($('#member-name')).toBeNull()
    // the team the person is already in cannot be picked
    click(document.getElementById('member-team'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').filter((o) => o.getAttribute('aria-disabled') === 'true').map((o) => o.textContent!.trim())).toEqual(['平台组（platform）'])
    click($$('[role=option]').find((o) => o.textContent!.includes('市场部')))
    await flushPromises()
    await pick('member-role', '团队管理员')
    click($('[data-test=member-add-save]'))
    await waitFor(() => !!drawerRow('市场部'))
    const posts = cap.where('POST', '/gatex/team/teams/4/members')
    expect(posts).toHaveLength(1)
    expect(posts[0].body).toEqual({ email: 'bob@gatex.dev', role: 'team_admin' })
    expect(roleOf('市场部')).toBe('团队管理员')
    expect(roleOf('平台组')).toBe('团队成员')
    expect(toasts()).toContain('已加入团队')
    expect($('[data-test=secret-value]')).toBeNull()
  })
})
