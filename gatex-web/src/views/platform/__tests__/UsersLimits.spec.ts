import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { mockSeedNoTeamPerson } from '@/api/mock/teamData'
import UsersView from '../UsersView.vue'
import { $, $$, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=users-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=user-email]')!.textContent === email)!
const modal = () => $('.modal-content')
const reads = () => cap.where('GET', '/gatex/team/members/').filter((r) => r.url.endsWith('/limits'))
const patches = () => cap.where('PATCH', '/gatex/team/members/').filter((r) => r.url.endsWith('/limits'))

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(UsersView, '/platform/users', 'admin@gatex.dev', 0, '/platform/users', setup)
  await waitFor(() => rows().length > 0)
  await flushPromises()
  return r
}

async function openLimits(email: string) {
  click(await menuItem(rowOf(email).querySelector('[data-test=row-more]')!, '限额'))
  await waitFor(() => !!modal())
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

describe('用户管理 · 限额', () => {
  it('a person with one membership opens straight on that account; a changed concurrency is saved', async () => {
    await mount()
    await openLimits('bob@gatex.dev')
    expect($('[data-test=limits-account-field]')).toBeNull()
    await waitFor(() => !!$('#limits-concurrency'))
    expect(reads().map((r) => r.url)).toEqual([expect.stringContaining('/gatex/team/members/4/limits')])
    setInput($<HTMLInputElement>('#limits-concurrency'), '500')
    click($('[data-test=limits-save]'))
    await waitFor(() => !modal())
    expect(patches()).toHaveLength(1)
    expect(patches()[0].url).toContain('/gatex/team/members/4/limits')
    expect(patches()[0].body).toMatchObject({ concurrency: 500 })
  })

  it('a person with several memberships picks the account first; nothing is read before', async () => {
    await mount()
    await openLimits('alice@gatex.dev')
    expect($('[data-test=limits-account-field]')).not.toBeNull()
    expect($('#limits-concurrency')).toBeNull()
    expect(reads()).toHaveLength(0)
    expect(($('[data-test=limits-save]') as HTMLButtonElement).disabled).toBe(true)
    click(document.getElementById('limits-account'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['研发中心（rd）', '平台组（platform）'])
    click($$('[role=option]').find((o) => o.textContent!.includes('平台组')))
    await waitFor(() => !!$('#limits-concurrency'))
    expect(reads().map((r) => r.url)).toEqual([expect.stringContaining('/gatex/team/members/3/limits')])
  })

  it('a person in no team cannot open it, and the menu says why', async () => {
    await mount(async () => mockSeedNoTeamPerson('zoe@gatex.dev'))
    const item = await menuItem(rowOf('zoe@gatex.dev').querySelector('[data-test=row-more]')!, '限额')
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('该用户未加入团队，没有可操作的账号')
  })
})
