import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { getMemberLimits, patchMemberLimits, QUOTA_PLATFORMS, resetMemberQuota } from '@/api/limits'
import { setMockFault } from '@/api/mock'
import { mockLimitsVersion, mockOtherAdminSetsLimits } from '@/api/mock/teamData'
import MembersView from '../MembersView.vue'
import { $, $$, btn, captureRequests, click, loginAs, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=members-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=member-email]')?.textContent === email)!
const more = (email: string) => rowOf(email).querySelector('[data-test=row-more]')!
const limitsItem = async (email: string) => menuItem(more(email), '限额')
const reads = () => cap.calls.filter((c) => c.method === 'GET' && /^\/gatex\/team\/members\/\d+\/limits$/.test(c.url))
const patches = () => cap.calls.filter((c) => c.method === 'PATCH' && /\/limits$/.test(c.url))
const resets = () => cap.calls.filter((c) => c.method === 'POST' && /\/limits\/reset-quota$/.test(c.url))
const toasts = () => useToast().toasts.value.map((x) => x.message)
const input = (id: string) => document.getElementById(id) as HTMLInputElement
const dialogEl = () => $$('[role=dialog]').at(-1)!
const saveButton = () => $('[data-test=limits-save]') as HTMLButtonElement

/** bob's quotas as the mock seeds them: the set every save must carry unless a platform is removed on purpose. */
const BOB_QUOTAS = [
  { platform: 'anthropic', daily_limit_usd: 10, weekly_limit_usd: null, monthly_limit_usd: 100 },
  { platform: 'openai', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 50 }
]
const quota = (platform: string, monthly: number, usage = 0) => ({ platform, daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: monthly, daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: usage })

/** alice administers 研发中心 (team 2); bob is in its child team, so 含下级 lists him. */
async function mount(url = '/team/members?subtree=1', email = 'alice@gatex.dev', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(MembersView, '/team/members', email, 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=members-table] [data-test^=list-]'))
  await flushPromises()
  return r
}
/** The limits_version the dialog read when it was opened last (16 hex characters, opaque). */
let read = ''
/** Opens bob's dialog (行操作 → 限额) and waits for its own read of bob's limits. */
async function editBob() {
  click(await limitsItem('bob@gatex.dev'))
  await waitFor(() => !!input('limits-concurrency'))
  await flushPromises()
  read = mockLimitsVersion(4)
}
async function save() {
  click(saveButton())
  await flushPromises()
}
/** The save was answered and the dialog closed. */
const settled = () => waitFor(() => !input('limits-concurrency'))

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('成员 → 限额: the row action', () => {
  const state = async (email: string) => {
    click(more(email))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const item = $$('[role=menuitem]').find((e) => e.querySelector('.truncate')?.textContent?.trim() === '限额')!
    const out = { disabled: item.hasAttribute('disabled'), title: item.getAttribute('title') }
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    return out
  }

  it('a team administrator\'s own row cannot be edited, and says why; the platform administrator edits any row, their own too', async () => {
    await mount()
    expect(await state('alice@gatex.dev')).toEqual({ disabled: true, title: '自己的限额由上级管理员设置' })
    expect((await state('bob@gatex.dev')).disabled).toBe(false)
    cleanup()
    cap.stop()
    await mount('/team/members', 'admin@gatex.dev')
    expect((await state('admin@gatex.dev')).disabled).toBe(false)
  })

  it('a removed member\'s row is closed', async () => {
    await mount('/team/members?subtree=1&status=all')
    expect(await state('frank@gatex.dev')).toMatchObject({ disabled: true })
  })

  it('the dialog names the policy the member is under (read only): the binding by name, the default marked', async () => {
    await mount()
    await editBob()
    const line = () => $('[data-test=limits-rate-policy]')!.textContent!.replace(/\s+/g, '')
    expect(line()).toBe('限流策略高频')
    expect($('[data-test=limits-rate-policy]')!.querySelector('input')).toBeNull()
    click(btn('取消', dialogEl()))
    await waitFor(() => !input('limits-concurrency'))
    click(await limitsItem('newbie@gatex.dev'))
    await waitFor(() => !!input('limits-concurrency'))
    expect(line()).toBe('限流策略标准默认')
  })

  it('the old limits page is gone: no request for a team\'s limits list is made', async () => {
    await mount()
    expect(cap.calls.filter((c) => /^\/gatex\/team\/teams\/\d+\/limits$/.test(c.url))).toHaveLength(0)
  })
})

describe('LimitsDialog: it starts from a fresh read of the member', () => {
  it('opening reads GET /team/members/:id/limits; the form shows that answer', async () => {
    await mount()
    // another administrator changes bob after the list was loaded
    mockOtherAdminSetsLimits(4, { concurrency: 9, quotas: [quota('gemini', 20, 1.5)] })
    await editBob()
    expect(reads()).toHaveLength(1)
    expect(reads()[0].url).toBe('/gatex/team/members/4/limits')
    expect(input('limits-concurrency').value).toBe('9')
    expect($('[data-test=quota-gemini]')).not.toBeNull()
    expect($('[data-test=quota-anthropic]')).toBeNull()
    expect($('[data-test=quota-usage-gemini-monthly]')!.textContent).toContain('已用 ¥1.5000')
  })

  it('shows a skeleton while reading and an error with a retry when the read fails; no form, no save', async () => {
    await mount('/team/members?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'GET', path: '/gatex/team/members/:id/limits', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    click(await limitsItem('bob@gatex.dev'))
    await waitFor(() => !!$('[data-test=limits-load-error]'))
    expect(input('limits-concurrency')).toBeNull()
    expect(saveButton().disabled).toBe(true)
    click(btn('重试', $('[data-test=limits-load-error]')!))
    await waitFor(() => !!input('limits-concurrency'))
    expect(reads()).toHaveLength(2)
    expect(saveButton().disabled).toBe(false)
  })

  it('opens with the current limits and the usage next to each limit', async () => {
    await mount()
    await editBob()
    expect([input('limits-concurrency').value, input('limits-rpm').value]).toEqual(['3', '60'])
    expect([input('quota-anthropic-daily').value, input('quota-anthropic-weekly').value, input('quota-anthropic-monthly').value]).toEqual(['10', '', '100'])
    expect($('[data-test=quota-usage-anthropic-daily]')!.textContent).toContain('已用 ¥2.5000')
    expect($('[data-test=quota-usage-anthropic-monthly]')!.textContent).toContain('已用 ¥40.0000')
    expect($('[data-test=quota-usage-openai-monthly]')!.textContent).toContain('已用 ¥5.2500')
  })
})

describe('LimitsDialog: what a save sends', () => {
  it('the version it read, only the request limits that were changed, and every platform that was loaded', async () => {
    await mount()
    await editBob()
    setInput(input('limits-concurrency'), '8')
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].url).toBe('/gatex/team/members/4/limits')
    // rpm_limit was not touched, so it is not sent
    expect(patches()[0].body).toEqual({ limits_version: read, concurrency: 8, platform_quotas: BOB_QUOTAS })
    await settled()
    expect(toasts()).toContain('限额已保存')
    // read again: the new value, and nothing was lost on the server (both platforms and their usage are still there)
    await editBob()
    expect(input('limits-concurrency').value).toBe('8')
    expect($('[data-test=quota-anthropic]')).not.toBeNull()
    expect($('[data-test=quota-usage-openai-monthly]')!.textContent).toContain('已用 ¥5.2500')
  })

  it('with nothing changed, only the version and the full quota set go out', async () => {
    await mount()
    await editBob()
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({ limits_version: read, platform_quotas: BOB_QUOTAS })
    await settled()
  })

  it('changing one limit of one platform sends the other platform unchanged; an emptied window is null', async () => {
    await mount()
    await editBob()
    setInput(input('quota-anthropic-daily'), '20.5')
    setInput(input('quota-anthropic-monthly'), '')
    setInput(input('quota-anthropic-weekly'), '0')
    setInput(input('limits-rpm'), '0')
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({ limits_version: read, rpm_limit: 0, platform_quotas: [{ platform: 'anthropic', daily_limit_usd: 20.5, weekly_limit_usd: 0, monthly_limit_usd: null }, BOB_QUOTAS[1]] })
    await settled()
  })

  it('removing a platform warns that its usage counters are discarded, before anything is sent; the save then leaves it out', async () => {
    await mount()
    await editBob()
    click($('[data-test=quota-openai] [data-test=quota-remove]'))
    await flushPromises()
    const warning = $('[data-test=quota-openai] [data-test=quota-remove-warning]')!.textContent!
    expect(warning).toContain('OpenAI')
    expect(warning).toContain('丢弃其已累计的用量')
    expect(warning).toContain('月 ¥5.2500')
    expect(patches()).toHaveLength(0)
    expect(input('quota-openai-monthly')).toBeNull()
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({ limits_version: read, platform_quotas: [BOB_QUOTAS[0]] })
    await settled()
    await editBob()
    expect($('[data-test=quota-openai]')).toBeNull()
    expect($('[data-test=quota-anthropic]')).not.toBeNull()
  })

  it('撤销移除 puts the platform back into the set that is sent', async () => {
    await mount()
    await editBob()
    click($('[data-test=quota-openai] [data-test=quota-remove]'))
    await flushPromises()
    click($('[data-test=quota-openai] [data-test=quota-restore]'))
    await flushPromises()
    expect(input('quota-openai-monthly').value).toBe('50')
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body!.platform_quotas).toEqual(BOB_QUOTAS)
    await settled()
  })

  it('a platform can be added; one without any limit is refused on the page (it would not be stored)', async () => {
    await mount()
    await editBob()
    await pickOption('limits-add-platform', 'Gemini')
    click($('[data-test=quota-add]'))
    await waitFor(() => !!$('[data-test=quota-gemini]'))
    await save()
    expect($('[data-test=quota-gemini] [data-test=quota-row-error]')!.textContent).toBe('至少填写一个窗口的限额；不需要限额请移除该平台')
    expect(patches()).toHaveLength(0)
    setInput(input('quota-gemini-monthly'), '5')
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body!.platform_quotas).toEqual([...BOB_QUOTAS, { platform: 'gemini', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 5 }])
    await settled()
  })

  it('an existing platform whose limits are all emptied is refused too, not silently dropped', async () => {
    await mount()
    await editBob()
    setInput(input('quota-openai-monthly'), '')
    await save()
    expect($('[data-test=quota-openai] [data-test=quota-row-error]')).not.toBeNull()
    expect(patches()).toHaveLength(0)
  })

  it.each([
    ['limits-concurrency', '0'],
    ['limits-concurrency', '1.5'],
    ['limits-concurrency', ''],
    ['limits-rpm', '-1'],
    ['limits-rpm', 'abc'],
    ['quota-anthropic-daily', '-3'],
    ['quota-anthropic-daily', '1e3']
  ])('invalid input in %s (%s) is said next to the field and nothing is sent', async (id, value) => {
    await mount()
    await editBob()
    setInput(input(id), value)
    await save()
    expect(patches()).toHaveLength(0)
    expect(input(id).getAttribute('aria-invalid')).toBe('true')
  })

  it.each([
    [403, 'GATEX_SELF_TARGET', '不能对自己执行该操作'],
    [409, 'GATEX_INVALID_STATE', '当前状态下不能执行该操作'],
    [400, 'GATEX_INVALID_INPUT', '输入不合法']
  ])('a refused save (%i %s) keeps the dialog open with the reason', async (status, reason, message) => {
    await mount('/team/members?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'PATCH', path: '/gatex/team/members/:id/limits', status, body: { code: status, reason, message: 'x' }, times: 1 }))
    await editBob()
    await save()
    await waitFor(() => !!$('[data-test=limits-form-error]'))
    expect($('[data-test=limits-form-error]')!.textContent).toBe(message)
    expect(input('limits-concurrency')).not.toBeNull()
    expect($('[data-test=limits-conflict]')).toBeNull()
  })
})

describe('LimitsDialog: somebody else changed the limits in between (409 GATEX_LIMITS_CHANGED)', () => {
  it('nothing is saved; their values are shown, ours stay in the form, and saving is blocked until the current limits are loaded', async () => {
    await mount()
    await editBob()
    setInput(input('limits-rpm'), '10')
    click($('[data-test=quota-openai] [data-test=quota-remove]'))
    await flushPromises()
    // meanwhile another administrator gives bob a Gemini quota and another concurrency
    mockOtherAdminSetsLimits(4, { concurrency: 7, quotas: [quota('anthropic', 999, 40), quota('gemini', 20, 3)] })
    await save()
    await waitFor(() => !!$('[data-test=limits-conflict]'))
    expect(patches()).toHaveLength(1)
    expect(patches()[0].body!.limits_version).toBe(read)
    expect(mockLimitsVersion(4)).not.toBe(read)

    const panel = $('[data-test=limits-conflict]')!.textContent!
    expect(panel).toContain('其他管理员已修改此成员的限额')
    expect(panel).toContain('你的修改没有保存')
    const current = [...$('[data-test=limits-conflict-current]')!.querySelectorAll('li')].map((li) => li.textContent!.replace(/\s+/g, ' ').trim())
    expect(current).toEqual(['并发数：7', '每分钟请求数：60', 'Anthropic：月 ¥999.00', 'Gemini：月 ¥20.00'])

    // our edits are still what the form shows: nothing was merged
    expect(input('limits-rpm').value).toBe('10')
    expect(input('limits-concurrency').value).toBe('3')
    expect($('[data-test=quota-openai] [data-test=quota-remove-warning]')).not.toBeNull()
    expect($('[data-test=quota-gemini]')).toBeNull()

    // and nothing of ours reached the server: the other administrator's set is intact, usage included
    const server = await getMemberLimits(4)
    expect(server.platform_quotas.map((q) => [q.platform, q.monthly_limit_usd, q.monthly_usage_usd])).toEqual([['anthropic', 999, 40], ['gemini', 20, 3]])
    expect([server.concurrency, server.rpm_limit]).toEqual([7, 60])

    // saving again is not possible, and says why
    expect(saveButton().disabled).toBe(true)
    expect($('[data-test=limits-save-blocked]')!.textContent).toBe('限额已被他人修改，请先载入最新限额')
    await save()
    expect(patches()).toHaveLength(1)
  })

  it('载入最新限额 puts the current values into the form; a save from there carries the new version and succeeds', async () => {
    await mount()
    await editBob()
    setInput(input('limits-rpm'), '10')
    mockOtherAdminSetsLimits(4, { concurrency: 7, quotas: [quota('anthropic', 999, 40), quota('gemini', 20, 3)] })
    const theirs = mockLimitsVersion(4)
    await save()
    await waitFor(() => !!$('[data-test=limits-conflict]'))
    click($('[data-test=limits-reload]'))
    await waitFor(() => !$('[data-test=limits-conflict]'))
    expect([input('limits-concurrency').value, input('limits-rpm').value]).toEqual(['7', '60'])
    expect(input('quota-anthropic-monthly').value).toBe('999')
    expect($('[data-test=quota-gemini]')).not.toBeNull()
    expect($('[data-test=quota-openai]')).toBeNull()
    expect(saveButton().disabled).toBe(false)
    expect($('[data-test=limits-save-blocked]')).toBeNull()

    setInput(input('limits-rpm'), '10')
    await save()
    await waitFor(() => patches().length === 2)
    expect(patches()[1].body).toEqual({
      limits_version: theirs,
      rpm_limit: 10,
      platform_quotas: [
        { platform: 'anthropic', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 999 },
        { platform: 'gemini', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 20 }
      ]
    })
    await waitFor(() => !input('limits-concurrency') && toasts().includes('限额已保存'))
    const server = await getMemberLimits(4)
    expect([server.concurrency, server.rpm_limit, server.platform_quotas.length]).toEqual([7, 10, 2])
    expect(server.platform_quotas.map((q) => q.monthly_usage_usd)).toEqual([40, 3])
  })
})

describe('LimitsDialog: a row made outside GateX', () => {
  it('stored concurrency 0 (no limit) does not block the edit: it reads 不限, is left alone unless a value from 1 is typed', async () => {
    await mount('/team/members?subtree=1', 'alice@gatex.dev', () => mockOtherAdminSetsLimits(4, { concurrency: 0 }))
    await editBob()
    expect(input('limits-concurrency').value).toBe('')
    expect(input('limits-concurrency').getAttribute('placeholder')).toBe('不限')
    expect(document.body.textContent).toContain('当前不限并发')
    setInput(input('limits-rpm'), '30')
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({ limits_version: read, rpm_limit: 30, platform_quotas: BOB_QUOTAS })
    expect(patches()[0].body).not.toHaveProperty('concurrency')
    await settled()

    await editBob()
    setInput(input('limits-concurrency'), '0')
    await save()
    expect(input('limits-concurrency').getAttribute('aria-invalid')).toBe('true')
    expect(patches()).toHaveLength(1)
    setInput(input('limits-concurrency'), '2')
    await save()
    await waitFor(() => patches().length === 2)
    expect(patches()[1].body).toMatchObject({ concurrency: 2 })
    expect(patches()[1].body).not.toHaveProperty('rpm_limit')
    await waitFor(() => !input('limits-concurrency'))
  })

  it('a stored platform the server no longer accepts is marked, and the save is blocked (with the reason) until it is removed', async () => {
    await mount('/team/members?subtree=1', 'alice@gatex.dev', () => mockOtherAdminSetsLimits(4, { quotas: [quota('anthropic', 100, 40), quota('retired_platform', 30, 7)] }))
    await editBob()
    const row = $('[data-test=quota-retired_platform]')!
    expect(row.querySelector('[data-test=quota-unsupported]')!.textContent).toContain('已不支持的平台，保存前请移除')
    expect(row.querySelector('[data-test=quota-unsupported]')!.textContent).toContain('月 ¥30.00')
    expect(input('quota-retired_platform-monthly')).toBeNull()
    expect(saveButton().disabled).toBe(true)
    expect($('[data-test=limits-save-blocked]')!.textContent).toBe('有已不支持的平台，移除后才能保存')
    await save()
    expect(patches()).toHaveLength(0)

    click(row.querySelector('[data-test=quota-remove]'))
    await flushPromises()
    expect($('[data-test=quota-retired_platform] [data-test=quota-remove-warning]')!.textContent).toContain('月 ¥7.0000')
    // it cannot be put back: it could never be saved
    expect($('[data-test=quota-retired_platform] [data-test=quota-restore]')).toBeNull()
    expect(saveButton().disabled).toBe(false)
    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body!.platform_quotas).toEqual([{ platform: 'anthropic', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 100 }])
    await settled()
  })
})

describe('LimitsDialog: reset the usage of one window', () => {
  it('asks first, posts the platform and the window, and shows the usage at zero', async () => {
    await mount()
    await editBob()
    click($('[data-test=quota-reset-anthropic-daily]'))
    await waitFor(() => document.body.textContent!.includes('已用量清零'))
    expect(document.body.textContent).toContain('Anthropic 的每日已用量清零')
    expect(resets()).toHaveLength(0)
    click(btn('重置用量', $$('[role=dialog]').pop()!))
    await waitFor(() => resets().length === 1)
    expect(resets()[0].url).toBe('/gatex/team/members/4/limits/reset-quota')
    expect(resets()[0].body).toEqual({ platform: 'anthropic', window: 'daily' })
    await waitFor(() => $('[data-test=quota-usage-anthropic-daily]')!.textContent!.includes('已用 ¥0.0000'))
    expect($('[data-test=quota-usage-anthropic-monthly]')!.textContent).toContain('已用 ¥40.0000')
    await waitFor(() => toasts().includes('用量已重置'))
    expect(patches()).toHaveLength(0)
  })

  it('the rows are rebuilt from the answer: a platform somebody added meanwhile appears, and the next save carries it and the answer\'s version', async () => {
    await mount()
    await editBob()
    expect($('[data-test=quota-gemini]')).toBeNull()
    mockOtherAdminSetsLimits(4, { quotas: [quota('anthropic', 100, 40), quota('openai', 50, 5.25), quota('gemini', 20, 3)] })
    const theirs = mockLimitsVersion(4)
    expect(theirs).not.toBe(read)
    click($('[data-test=quota-reset-openai-monthly]'))
    await waitFor(() => document.body.textContent!.includes('已用量清零'))
    click(btn('重置用量', $$('[role=dialog]').pop()!))
    await waitFor(() => !!$('[data-test=quota-gemini]'))
    expect(input('quota-gemini-monthly').value).toBe('20')
    expect($('[data-test=quota-usage-gemini-monthly]')!.textContent).toContain('已用 ¥3.0000')
    expect($('[data-test=quota-usage-openai-monthly]')!.textContent).toContain('已用 ¥0.0000')
    // the anthropic daily limit the other administrator dropped is gone from the form too
    expect(input('quota-anthropic-daily').value).toBe('')

    await save()
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({
      limits_version: theirs,
      platform_quotas: ['anthropic', 'openai', 'gemini'].map((platform, i) => ({ platform, daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: [100, 50, 20][i] }))
    })
    await waitFor(() => !input('limits-concurrency'))
  })

  it('is not offered while something is typed (the rebuild would throw it away), and says so', async () => {
    await mount()
    await editBob()
    expect(($('[data-test=quota-reset-anthropic-daily]') as HTMLButtonElement).disabled).toBe(false)
    expect($('[data-test=reset-blocked]')).toBeNull()
    setInput(input('quota-anthropic-monthly'), '250')
    await flushPromises()
    expect(($('[data-test=quota-reset-anthropic-daily]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=reset-blocked]')!.textContent).toBe('有未保存的修改时不能重置用量，请先保存或取消修改。')
    setInput(input('quota-anthropic-monthly'), '100')
    await flushPromises()
    expect(($('[data-test=quota-reset-anthropic-daily]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('404 GATEX_PLATFORM_QUOTA_NOT_FOUND is said in Chinese', async () => {
    await mount('/team/members?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'POST', path: '/gatex/team/members/:id/limits/reset-quota', status: 404, body: { code: 404, reason: 'GATEX_PLATFORM_QUOTA_NOT_FOUND', message: 'x' }, times: 1 }))
    await editBob()
    click($('[data-test=quota-reset-openai-monthly]'))
    await waitFor(() => document.body.textContent!.includes('已用量清零'))
    click(btn('重置用量', $$('[role=dialog]').pop()!))
    await waitFor(() => toasts().includes('该成员在这个平台没有限额，无可重置'))
  })

  it('a platform added in the dialog has no usage and no reset', async () => {
    await mount()
    await editBob()
    await pickOption('limits-add-platform', 'Gemini')
    click($('[data-test=quota-add]'))
    await waitFor(() => !!$('[data-test=quota-gemini]'))
    expect($('[data-test=quota-reset-gemini-daily]')).toBeNull()
  })
})

describe('the mock keeps the server\'s contract for limits_version (B17)', () => {
  it('16 hex characters that follow the limits, not the usage; stale is 409 with the current item; scope, self and validation are decided first', async () => {
    await loginAs('alice@gatex.dev')
    const v0 = (await getMemberLimits(4)).limits_version
    expect(v0).toMatch(/^[0-9a-f]{16}$/)
    // a usage reset and a save that changes nothing leave it where it is
    expect((await resetMemberQuota(4, 'anthropic', 'daily')).limits_version).toBe(v0)
    expect((await patchMemberLimits(4, { limits_version: v0, platform_quotas: BOB_QUOTAS })).limits_version).toBe(v0)
    // a changed limit moves it
    const v1 = (await patchMemberLimits(4, { limits_version: v0, concurrency: 9 })).limits_version
    expect(v1).toMatch(/^[0-9a-f]{16}$/)
    expect(v1).not.toBe(v0)
    // the old version is refused, with the current item, and nothing is written
    await expect(patchMemberLimits(4, { limits_version: v0, concurrency: 2 })).rejects.toMatchObject({ status: 409, reason: 'GATEX_LIMITS_CHANGED', data: { id: 4, concurrency: 9, limits_version: v1 } })
    expect((await getMemberLimits(4)).concurrency).toBe(9)
    // an empty version is an unversioned change
    expect((await patchMemberLimits(4, { limits_version: '', concurrency: 4 })).concurrency).toBe(4)
    // validation (400) and the self target (403) are decided before the version is looked at
    await expect(patchMemberLimits(4, { limits_version: v0, concurrency: 0 })).rejects.toMatchObject({ status: 400, reason: 'GATEX_INVALID_INPUT' })
    await expect(patchMemberLimits(2, { limits_version: v0, concurrency: 3 })).rejects.toMatchObject({ status: 403, reason: 'GATEX_SELF_TARGET' })
    // a team administrator may read their own item; a removed member has none (as in the list)
    expect((await getMemberLimits(2)).id).toBe(2)
    await expect(getMemberLimits(13)).rejects.toMatchObject({ status: 404 })
  })
})

describe('the platforms a quota may name', () => {
  it('are the server\'s: the ids of domain/platforms.go platformList, in its order, with its display names', () => {
    const dir = resolve(process.cwd(), '../backend/internal/domain')
    if (!existsSync(resolve(dir, 'platforms.go'))) return // this package checked out on its own
    const constants = readFileSync(resolve(dir, 'constants.go'), 'utf8')
    const list = /var platformList = \[\]PlatformSpec\{([\s\S]*?)\n\}/.exec(readFileSync(resolve(dir, 'platforms.go'), 'utf8'))![1]
    const expected = [...list.matchAll(/\{ID: (Platform\w+), DisplayName: "([^"]+)"/g)].map((m) => ({ id: new RegExp(`\\b${m[1]}\\s*=\\s*"([^"]+)"`).exec(constants)![1], label: m[2] }))
    expect(expected.length).toBeGreaterThan(5)
    expect(QUOTA_PLATFORMS).toEqual(expected)
  })
})
