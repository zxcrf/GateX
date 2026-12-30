import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockJobsDisabled } from '@/api/mock/jobsData'
import JobsView from '../JobsView.vue'
import { $, $$, answered, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

/** The two seeded schedules (also the ids the i18n labels are registered for). */
const BLOCKED = 'subplans.downgrade'
const HEALTHY = 'reqlog.retention'

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const bulkheads = () => $$('[data-test=jobs-bulkhead]')
const bulkhead = (name: string) =>
  bulkheads().find((card) => card.querySelector('[data-test=jobs-bulkhead-name]')!.textContent!.trim() === name)!
const scheduleRows = () => $$('[data-test=jobs-schedules] tbody tr[data-row-id]')
const scheduleRow = (id: string) => scheduleRows().find((row) => row.getAttribute('data-row-id') === id)!
const jobRows = () => $$('[data-test=jobs-table] tbody tr[data-row-id]')
const jobRow = (id: number) => jobRows().find((row) => row.getAttribute('data-row-id') === String(id))!
const itemsCalls = () => cap.where('GET', '/gatex/admin/jobs/items')
const queueCalls = () => cap.where('GET', '/gatex/admin/jobs/queues')
const scheduleCalls = () => cap.where('GET', '/gatex/admin/jobs/schedules')
const diffOf = () => JSON.parse($('[data-test=jobs-edit-diff]')!.textContent!.trim()) as Record<string, unknown>

/** Pick an option of a GxSelect that has no id (the filter row's). */
async function pickSelect(testId: string, label: string): Promise<void> {
  click($(`[data-test=${testId}]`)!.querySelector('button')!)
  await waitFor(() => $$('[role=option]').length > 0)
  const option = $$('[role=option]').find((o) => o.textContent!.trim() === label)
  if (!option) throw new Error(`option ${label} not found: ${$$('[role=option]').map((o) => o.textContent).join(',')}`)
  click(option)
  await waitFor(() => $$('[role=option]').length === 0)
}

async function mount(url = '/platform/jobs', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(JobsView, '/platform/jobs', 'admin@gatex.dev', 0, url, setup)
  await waitFor(() => !!$('[data-test=jobs-bulkhead]') || !!$('[data-test=jobs-disabled]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('JobsView 默认状态', () => {
  it('renders the three bulkheads, the schedules blocked-first, the aggregate dead chip, the retention note and the refresh time', async () => {
    await mount()

    expect(bulkheads()).toHaveLength(3)
    expect(bulkheads().map((card) => card.querySelector('[data-test=jobs-bulkhead-name]')!.textContent!.trim())).toEqual([
      'default',
      'maintenance',
      'catchup'
    ])
    expect(bulkheads().map((card) => card.querySelector('[data-test=jobs-bulkhead-title]')!.textContent!.trim())).toEqual([
      '常规任务队列',
      '后台维护队列',
      '历史补跑队列'
    ])
    expect(bulkhead('default').querySelector('[data-test=jobs-bulkhead-bindings]')!.textContent).toContain('成员套餐到期降级')
    expect(bulkhead('catchup').querySelector('[data-test=jobs-bulkhead-bindings]')!.textContent).toContain('请求日志保留期清理')
    expect(scheduleRows().map((row) => row.getAttribute('data-row-id'))).toEqual([BLOCKED, HEALTHY])
    expect(scheduleRow(BLOCKED).querySelector('[data-test=jobs-schedule-title]')!.textContent!.trim()).toBe('成员套餐到期降级')
    expect(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-title]')!.textContent!.trim()).toBe('请求日志保留期清理')
    expect($('[data-test=jobs-dead-chip]')!.textContent!.trim()).toBe('3 死信')
    expect(document.body.textContent).toContain('保留策略：已完成 7 天 · 死信 30 天 · 已取消 24 小时（由后端配置）')
    expect($('[data-test=jobs-queues-header]')!.textContent).toContain('执行队列（工作池）')
    expect($('[data-test=jobs-updated-at]')!.textContent).toMatch(/\d{2}:\d{2}/)
    // 顶栏是带文字的入口：日志清理设置直达 + 分工说明，不再是裸 [ i ] 图标。
    const settings = $('[data-test=jobs-settings-link]') as HTMLAnchorElement
    expect(settings.getAttribute('href')).toBe('/platform/settings')
    expect(settings.textContent!.trim()).toBe('前往日志清理设置')
    expect($('[data-test=jobs-info]')!.textContent!.trim()).toBe('分工说明')
  })

  it('opens straight on the journal tab when the URL says ?tab=jobs', async () => {
    await mount('/platform/jobs?tab=jobs')
    expect($('[data-test=jobs-tab-jobs]')!.getAttribute('aria-selected')).toBe('true')
    expect($('[data-test=jobs-table]')).not.toBeNull()
    expect($('[data-test=jobs-schedules]')).toBeNull()
    await waitFor(() => jobRows().length === 20)
  })
})

describe('JobsView 卡停告警', () => {
  it('jumps from the blocked banner to that schedule\u2019s discarded windows', async () => {
    const { router } = await mount()
    expect($('[data-test=jobs-blocked-banner]')!.textContent).toContain(BLOCKED)

    click($('[data-test=jobs-blocked-dead-letters]'))
    await waitFor(() => router.currentRoute.value.query.tab === 'jobs')
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'jobs', schedule: BLOCKED, state: 'discarded' })
    await waitFor(() => !!$('[data-test=jobs-schedule-filter]'))
    expect($('[data-test=jobs-schedule-filter]')!.textContent).toContain(BLOCKED)
    await waitFor(() => jobRows().length === 1)
    expect(jobRows()[0].getAttribute('data-row-id')).toBe('28')
    expect(itemsCalls().at(-1)!.params).toMatchObject({ schedule: BLOCKED, state: 'discarded' })
  })

  it('releases the chain after confirmation and drops the banner', async () => {
    await mount()
    click($('[data-test=jobs-blocked-release]'))
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain(BLOCKED)

    click([...$('.modal-content')!.querySelectorAll('button')].find((b) => b.textContent!.trim() === '确定')!)
    await waitFor(() => cap.where('POST', `/gatex/admin/jobs/schedules/${BLOCKED}/retry-blocked`).length === 1)
    await waitFor(() => !$('[data-test=jobs-blocked-banner]'))
  })
})

describe('JobsView 定时调度表', () => {
  it('offers 解除阻塞 only on the blocked row, confirms a trigger, and opens that schedule\u2019s journal', async () => {
    const { router } = await mount()
    expect(scheduleRow(BLOCKED).querySelector('[data-test=jobs-schedule-release]')).not.toBeNull()
    expect(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-release]')).toBeNull()

    click(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-trigger]'))
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain(`立即触发调度 请求日志保留期清理 (${HEALTHY})`)
    click([...$('.modal-content')!.querySelectorAll('button')].find((b) => b.textContent!.trim() === '确定')!)
    await waitFor(() => cap.where('POST', `/gatex/admin/jobs/schedules/${HEALTHY}/trigger`).length === 1)

    click(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-jobs]'))
    await waitFor(() => router.currentRoute.value.query.tab === 'jobs' && router.currentRoute.value.query.schedule === HEALTHY)
    expect(router.currentRoute.value.query.state).toBeUndefined()
    await waitFor(() => !!$('[data-test=jobs-schedule-filter]'))
  })
})

describe('JobsView 作业明细', () => {
  it('shows the aggregate chip counts until a filter narrows the journal, and writes the filter into the URL', async () => {
    const { router } = await mount('/platform/jobs?tab=jobs')
    await waitFor(() => jobRows().length === 20)
    // 筛选区是上下两行：状态芯片一行，其余筛选控件另起一行并左对齐。
    const chips = $('[data-test=jobs-state-chips]')!
    const controls = $('[data-test=jobs-filter-controls]')!
    expect(chips.parentElement).toBe(controls.parentElement)
    expect(controls.previousElementSibling).toBe(chips)
    expect(controls.className).not.toContain('justify-end')
    expect($$('[data-test=jobs-chip-count]')).toHaveLength(7)
    expect($('[data-test=jobs-chip-all]')!.textContent).toContain('1604')

    await pickSelect('jobs-filter-queue', '常规任务队列 (default)')
    await waitFor(() => router.currentRoute.value.query.queue === 'default')
    await waitFor(() => $$('[data-test=jobs-chip-count]').length === 0)
    expect(itemsCalls().at(-1)!.params).toMatchObject({ queue: 'default' })

    click($('[data-test=jobs-filter-clear]'))
    await waitFor(() => $$('[data-test=jobs-chip-count]').length === 7)
    expect(router.currentRoute.value.query.queue).toBeUndefined()
    expect(itemsCalls().at(-1)!.params.queue).toBeUndefined()
  })

  it('pages the journal by keyset cursor and pauses the journal refresh away from HEAD', async () => {
    await mount('/platform/jobs?tab=jobs')
    await waitFor(() => jobRows().length === 20)
    const lastOfPage = jobRows()[19].getAttribute('data-row-id')!
    expect($<HTMLButtonElement>('[data-test=jobs-pager-next]')!.disabled).toBe(false)

    click($('[data-test=jobs-pager-next]'))
    await waitFor(() => itemsCalls().some((call) => call.params.cursor === lastOfPage))
    await waitFor(() => jobRows().length === 8)
    expect($('[data-test=jobs-pager-paused]')).not.toBeNull()
    expect($('[data-test=jobs-pager-cursor]')!.textContent).toContain(lastOfPage)
    expect($<HTMLButtonElement>('[data-test=jobs-pager-next]')!.disabled).toBe(true)

    click($('[data-test=jobs-pager-prev]'))
    await waitFor(() => $('[data-test=jobs-pager-cursor]')!.textContent!.includes('HEAD'))
    expect($('[data-test=jobs-pager-paused]')).toBeNull()
    expect($<HTMLButtonElement>('[data-test=jobs-pager-prev]')!.disabled).toBe(true)
    expect(itemsCalls().at(-1)!.params.cursor).toBeUndefined()
  })

  it('does not refetch the journal on a poll while a later page is shown, but keeps the bulkheads fresh', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      await mount('/platform/jobs?tab=jobs')
      await waitFor(() => jobRows().length === 20)
      click($('[data-test=jobs-pager-next]'))
      await waitFor(() => jobRows().length === 8)
      await answered()
      const itemsBefore = itemsCalls().length
      const queuesBefore = queueCalls().length

      vi.advanceTimersByTime(15_000)
      await answered()
      expect(queueCalls().length).toBeGreaterThan(queuesBefore)
      expect(itemsCalls().length).toBe(itemsBefore)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not refetch the journal while a job drawer is open, but keeps the bulkheads fresh', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      await mount('/platform/jobs?tab=jobs')
      await waitFor(() => jobRows().length === 20)
      click(jobRow(28).querySelector('[data-test=jobs-row-open]'))
      await waitFor(() => !!$('[data-test=jobs-detail-drawer]'))
      await answered()
      const itemsBefore = itemsCalls().length
      const queuesBefore = queueCalls().length

      vi.advanceTimersByTime(15_000)
      await answered()
      expect(queueCalls().length).toBeGreaterThan(queuesBefore)
      expect(itemsCalls().length).toBe(itemsBefore)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('JobsView 编辑抽屉', () => {
  it('saves only the dirty fields and reveals the parameter of the chosen policy', async () => {
    await mount()
    click(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-edit]'))
    await waitFor(() => !!$('[data-test=jobs-edit-drawer]'))
    expect($<HTMLButtonElement>('[data-test=jobs-edit-save]')!.disabled).toBe(true)
    expect(diffOf()).toEqual({})

    setInput($<HTMLInputElement>('[data-test=jobs-edit-timeout]')!, '77')
    await waitFor(() => diffOf().timeout_seconds === 77)
    expect(diffOf()).toEqual({ timeout_seconds: 77 })

    await pickOption('jobs-edit-policy', '由新到老批量补（限窗口上限）')
    await waitFor(() => !!$('[data-test=jobs-edit-max-windows]'))
    await pickOption('jobs-edit-policy', '过期跳过（配宽限期）')
    await waitFor(() => !$('[data-test=jobs-edit-max-windows]'))
    await waitFor(() => JSON.stringify(diffOf()) === JSON.stringify({ timeout_seconds: 77 }))

    const before = scheduleCalls().length
    click($('[data-test=jobs-edit-save]'))
    await waitFor(() => cap.where('PUT', `/gatex/admin/jobs/schedules/${HEALTHY}`).length === 1)
    expect(cap.where('PUT', `/gatex/admin/jobs/schedules/${HEALTHY}`)[0].body).toEqual({ timeout_seconds: 77 })
    await waitFor(() => useToast().toasts.value.some((toast) => toast.message.includes('已保存')))
    await waitFor(() => !$('[data-test=jobs-edit-drawer]'))
    await waitFor(() => scheduleCalls().length > before)
    await answered()

    // The reloaded row carries the new value.
    click(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-edit]'))
    await waitFor(() => $<HTMLInputElement>('[data-test=jobs-edit-timeout]')?.value === '77')
  })
})

describe('JobsView 回填抽屉', () => {
  it('fills the range from a preset, refuses an empty range and a range over the cap, and submits RFC 3339 bounds', async () => {
    await mount()
    click(scheduleRow(HEALTHY).querySelector('[data-test=jobs-schedule-backfill]'))
    await waitFor(() => !!$('[data-test=jobs-backfill-drawer]'))
    const start = () => $<HTMLInputElement>('[data-test=jobs-backfill-start]')!
    const end = () => $<HTMLInputElement>('[data-test=jobs-backfill-end]')!
    const submit = () => $<HTMLButtonElement>('[data-test=jobs-backfill-submit]')!

    // Opens on the 24h preset: one cron window a day.
    expect(start().value).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/)
    expect(end().value > start().value).toBe(true)
    expect($('[data-test=jobs-backfill-estimate]')!.textContent).toContain('1 个')
    expect(submit().disabled).toBe(false)

    click($('[data-test=jobs-backfill-preset-6]'))
    await waitFor(() => $('[data-test=jobs-backfill-estimate]')!.textContent!.includes('1 个'))
    expect(end().value > start().value).toBe(true)

    // Over the backend's 100,000-window cap: no submit.
    setInput(start(), '1000-01-01T00:00')
    await waitFor(() => !!$('[data-test=jobs-backfill-over-cap]'))
    expect(submit().disabled).toBe(true)

    // end <= start.
    setInput(start(), '2026-01-02T00:00')
    setInput(end(), '2026-01-02T00:00')
    await waitFor(() => !!$('[data-test=jobs-backfill-empty]'))
    expect(submit().disabled).toBe(true)

    click($('[data-test=jobs-backfill-preset-24]'))
    await waitFor(() => !$('[data-test=jobs-backfill-empty]'))
    click(submit())
    await waitFor(() => cap.where('POST', `/gatex/admin/jobs/schedules/${HEALTHY}/backfill`).length === 1)
    const body = cap.where('POST', `/gatex/admin/jobs/schedules/${HEALTHY}/backfill`)[0].body!
    expect(body.order).toBe('newest_first')
    expect(body.start).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}$/)
    expect(body.end).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}$/)
    expect(Date.parse(String(body.end))).toBeGreaterThan(Date.parse(String(body.start)))
    await waitFor(() => useToast().toasts.value.some((toast) => toast.message.includes('已按 newest_first 入队')))
  })
})

describe('JobsView 作业详情', () => {
  it('shows the error stack newest attempt first with copy actions, and each state\u2019s own actions', async () => {
    await mount('/platform/jobs?tab=jobs')
    await waitFor(() => jobRows().length === 20)

    click(jobRow(28).querySelector('[data-test=jobs-row-open]'))
    await waitFor(() => !!$('[data-test=jobs-detail-drawer]'))
    const entries = $$('[data-test=jobs-detail-error]')
    expect(entries).toHaveLength(2)
    expect(entries[0].textContent).toContain('第 5 次尝试')
    expect(entries[0].textContent).toContain('最新')
    expect(entries[1].textContent).toContain('第 4 次尝试')
    expect($$('[data-test=jobs-detail-error-copy]')).toHaveLength(2)
    expect($('[data-test=jobs-detail-copy-all]')).not.toBeNull()
    expect($('[data-test=jobs-detail-window]')!.textContent).toContain(BLOCKED)
    expect($('[data-test=jobs-detail-retry]')).not.toBeNull()
    expect($('[data-test=jobs-detail-cancel]')).toBeNull()

    click($('[data-test=jobs-detail-close]'))
    await waitFor(() => !$('[data-test=jobs-detail-drawer]'))
    click(jobRow(26).querySelector('[data-test=jobs-row-open]'))
    await waitFor(() => !!$('[data-test=jobs-detail-drawer]'))
    expect($('[data-test=jobs-detail-cancel]')).not.toBeNull()
    expect($('[data-test=jobs-detail-retry]')).toBeNull()
    expect($('[data-test=jobs-detail-errors-empty]')).not.toBeNull()
    expect($('[data-test=jobs-detail-copy-all]')).toBeNull()
    expect($('[data-test=jobs-detail-window]')!.textContent).toContain(HEALTHY)

    click($('[data-test=jobs-detail-close]'))
    await waitFor(() => !$('[data-test=jobs-detail-drawer]'))
    click(jobRow(27).querySelector('[data-test=jobs-row-open]'))
    await waitFor(() => !!$('[data-test=jobs-detail-no-window]'))
    expect($('[data-test=jobs-detail-window]')).toBeNull()
  })

  it('turns a 409 on retry into the conflict notice and reloads the page', async () => {
    await mount('/platform/jobs?tab=jobs')
    await waitFor(() => jobRows().length === 20)
    click(jobRow(28).querySelector('[data-test=jobs-row-open]'))
    await waitFor(() => !!$('[data-test=jobs-detail-retry]'))
    const before = itemsCalls().length

    setMockFault({
      method: 'POST',
      path: '/gatex/admin/jobs/items/:id/retry',
      status: 409,
      body: { code: 409, message: 'job changed', reason: 'GATEX_JOB_NOT_RETRYABLE' },
      times: 1
    })
    click($('[data-test=jobs-detail-retry]'))
    await waitFor(() => !!$('[data-test=jobs-detail-conflict]'))
    expect($('[data-test=jobs-detail-conflict]')!.textContent).toContain('作业状态已变更，已为你刷新列表')
    await waitFor(() => itemsCalls().length === before + 1)
  })
})

describe('JobsView 降级与暂停', () => {
  it('degrades the whole page on 503 and recovers on 重新探测', async () => {
    await mount('/platform/jobs', async () => setMockJobsDisabled(true))
    await waitFor(() => !!$('[data-test=jobs-disabled]'))
    expect($('[data-test=jobs-disabled]')!.textContent).toContain('后台作业队列未启用或尚未启动（HTTP 503）')
    expect($('[data-test=jobs-bulkhead]')).toBeNull()
    expect($('[data-test=jobs-schedules]')).toBeNull()
    expect($('[data-test=jobs-table]')).toBeNull()
    expect($('[data-test=jobs-tabs]')).toBeNull()
    expect($('[data-test=jobs-blocked-banner]')).toBeNull()

    setMockJobsDisabled(false)
    click($('[data-test=jobs-probe]'))
    await waitFor(() => bulkheads().length === 3)
    expect($('[data-test=jobs-disabled]')).toBeNull()
    expect(scheduleRows()).toHaveLength(2)
  })

  it('warns before pausing default, lists the schedules a catchup pause affects, and pauses after confirmation', async () => {
    await mount()
    click(bulkhead('default').querySelector('[data-test=jobs-bulkhead-toggle]')!)
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain('暂停队列 常规任务队列 (default)')
    expect($('[data-test=jobs-pause-danger]')).not.toBeNull()
    expect($('[data-test=jobs-pause-affected]')!.textContent).toContain(BLOCKED)

    click([...$('.modal-content')!.querySelectorAll('button')].find((b) => b.textContent!.trim() === '确定')!)
    await waitFor(() => cap.where('POST', '/gatex/admin/jobs/queues/default/pause').length === 1)
    await waitFor(() => bulkhead('default').querySelector('[data-test=jobs-bulkhead-state]')!.textContent!.trim() === '已暂停')

    click(bulkhead('catchup').querySelector('[data-test=jobs-bulkhead-toggle]')!)
    await waitFor(() => !!$('[data-test=jobs-pause-affected]'))
    expect($('[data-test=jobs-pause-affected]')!.textContent).toContain(HEALTHY)
    // 计数只出现一次（在正文里），列表不再重复同一句。
    expect(($('.modal-content')!.textContent!.match(/受影响调度/g) ?? []).length).toBe(1)
    expect($('[data-test=jobs-pause-danger]')).toBeNull()
    click([...$('.modal-content')!.querySelectorAll('button')].find((b) => b.textContent!.trim() === '取消')!)
    await waitFor(() => !$('.modal-content'))
  })

  it('filters schedules by clicking a queue card and toggles off on second click without toggle interference', async () => {
    const { router } = await mount()
    expect(scheduleRows()).toHaveLength(2)

    // 点击队列卡片过滤下方定时调度
    click(bulkhead('default'))
    await waitFor(() => router.currentRoute.value.query.queue === 'default')
    await waitFor(() => scheduleRows().length === 1)
    expect(scheduleRows()[0].getAttribute('data-row-id')).toBe(BLOCKED)
    expect($('[data-test=jobs-schedules-queue-banner]')!.textContent).toContain('常规任务队列 (default)')

    // 再次点击同一卡片取消筛选
    click(bulkhead('default'))
    await waitFor(() => router.currentRoute.value.query.queue === undefined)
    await waitFor(() => scheduleRows().length === 2)
    expect($('[data-test=jobs-schedules-queue-banner]')).toBeNull()

    // 点击没有绑定调度的 maintenance 队列：显示友好空态并可一键跳转作业明细
    click(bulkhead('maintenance'))
    await waitFor(() => !!$('[data-test=jobs-schedules-queue-empty]'))
    expect($('[data-test=jobs-schedules-queue-empty]')!.textContent).toContain('后台维护队列 (maintenance)')
    click($('[data-test=jobs-schedules-empty-view-jobs]'))
    await waitFor(() => router.currentRoute.value.query.tab === 'jobs' && router.currentRoute.value.query.queue === 'maintenance')
  })
})
