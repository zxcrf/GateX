import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import QoSQueuesView from '../QoSQueuesView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, pickOption, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=qos-queues-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (code: string) => rows().find((r) => r.querySelector('[data-test=qos-row-code]')?.textContent?.trim() === code)!
const codes = () => rows().map((r) => r.querySelector('[data-test=qos-row-code]')!.textContent!.trim())
const rowAction = (code: string, action: string) => rowOf(code).querySelector(`[data-action=${action}]`) as HTMLButtonElement | null

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(QoSQueuesView, '/platform/qos-queues', 'admin@gatex.dev', 0, '/platform/qos-queues', setup)
  await waitFor(() => rows().length > 0 && $$('[data-test=qos-summary-cards] .gx-card').length === 4)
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

describe('QoSQueuesView', () => {
  it('displays two-state toggle, disabled banner, 4 KPI cards with subtitles, 100% balance bar, live column and locked default controls', async () => {
    await mount()
    expect($('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked')).toBe('false')
    expect($('[data-test=qos-mode-tag]')!.textContent!.trim()).toBe('未开启')
    expect($('[data-test=qos-disabled-banner]')).not.toBeNull()
    expect($('[data-test=qos-disabled-banner]')!.textContent).toContain('左上角')
    expect($('[data-test=qos-hotspot-banner]')).toBeNull()

    const cards = $$('[data-test=qos-summary-cards] .gx-card')
    expect(cards).toHaveLength(4)
    const titles = cards.map((c) => c.querySelector('[data-test=stat-title]')!.textContent!.trim())
    expect(titles).toEqual(['上游物理并发（在途 / 上限）', '当前排队中', '今日排队 / 溢出', '今日拒载（全集群）'])
    expect(cards.every((c) => !!c.querySelector('[data-test=stat-sub]')?.textContent?.trim())).toBe(true)
    const blockedSub = cards[3].querySelector('[data-test=stat-sub]')!.textContent!
    expect(blockedSub).toContain('超时')
    expect(blockedSub).toContain('满队')
    expect(blockedSub).toContain('忙拒')
    expect(blockedSub).toContain('无容量')

    expect($('[data-test=qos-updated-at]')!.textContent).toMatch(/\d{2}:\d{2}:\d{2}/)
    expect($('[data-test=qos-auto-refresh]')!.textContent).toContain('10s 自动')
    click($('[data-test=qos-auto-refresh]'))
    await waitFor(() => !!$('[data-test=qos-auto-refresh]')?.textContent?.includes('已暂停'))
    click($('[data-test=qos-auto-refresh]'))
    await waitFor(() => !!$('[data-test=qos-auto-refresh]')?.textContent?.includes('10s 自动'))

    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('45%')
    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('55%')
    expect(codes()).toEqual(['realtime', 'default', 'batch'])
    expect($('[data-test=qos-tabs]')!.textContent).toContain('资源队列(3)')
    expect($('[data-test=qos-tabs]')!.textContent).not.toContain('VIP 优先名单')
    expect($('[data-test=qos-tabs]')!.textContent).toContain('预设模板(4)')
    const liveCellText = rowOf('realtime').querySelector('[data-test=qos-row-live]')!.textContent!
    expect(liveCellText).toContain('在途')
    expect(liveCellText).toContain('排队 0')
    expect(liveCellText).not.toContain('/')
    expect($('[data-test=qos-queues-table]')!.textContent).not.toContain('回重试池')
    expect($('[data-test=qos-queues-table]')!.textContent).toContain('返回 429')
    expect((rowOf('default').querySelector('[data-test=qos-enabled]') as HTMLButtonElement).disabled).toBe(true)
    const defaultDelete = await menuItem(rowOf('default').querySelector('[data-test=row-more]')!, '删除')
    expect((defaultDelete as HTMLButtonElement).disabled).toBe(true)
  })

  it('toggles global QoS between off and enforce after confirmation (PUT /gatex/admin/qos/settings)', async () => {
    await mount()
    click($('[data-test=qos-mode-toggle]'))
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain('开启全平台并发排队')
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/settings').length === 1)
    expect(cap.where('PUT', '/gatex/admin/qos/settings')[0].body).toEqual({ global_mode: 'enforce' })
    await waitFor(() => $('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked') === 'true')
    expect($('[data-test=qos-mode-tag]')!.textContent!.trim()).toBe('已开启')
    expect($('[data-test=qos-disabled-banner]')).toBeNull()

    click($('[data-test=qos-mode-toggle]'))
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain('关闭全平台并发排队')
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/settings').length === 2)
    expect(cap.where('PUT', '/gatex/admin/qos/settings')[1].body).toEqual({ global_mode: 'off' })
    await waitFor(() => $('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked') === 'false')
    expect($('[data-test=qos-disabled-banner]')).not.toBeNull()
    expect($('[data-test=qos-disabled-banner]')!.textContent).toContain('左上角')
  })

  it('creates a queue from preset template with high cache hit alert visible while advanced settings stay folded', async () => {
    await mount()
    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('#qos-name'))
    expect($('#qos-per-key')).toBeNull()
    expect($('[data-test=qos-preset-trigger]')).not.toBeNull()
    expect($('[data-test=qos-preset-custom]')).toBeNull()

    click($('[data-test=qos-preset-trigger]'))
    await waitFor(() => !!$('[data-test=qos-preset-agent]'))
    click($('[data-test=qos-preset-agent]'))
    await waitFor(() => !!$('[data-test=qos-cache-warning]'))
    expect($('#qos-per-key')).toBeNull()

    setInput($<HTMLInputElement>('#qos-name')!, '智能体规划')
    setInput($<HTMLInputElement>('#qos-code')!, 'agent-plan')

    // Resetting to defaults via the dropdown restores parameter defaults while preserving typed identity fields.
    click($('[data-test=qos-preset-trigger]'))
    await waitFor(() => !!$('[data-test=qos-preset-reset]'))
    click($('[data-test=qos-preset-reset]'))
    await waitFor(() => !$('[data-test=qos-cache-warning]'))
    expect($<HTMLInputElement>('#qos-name')!.value).toBe('智能体规划')
    expect($<HTMLInputElement>('#qos-code')!.value).toBe('agent-plan')

    click($('[data-test=qos-preset-trigger]'))
    await waitFor(() => !!$('[data-test=qos-preset-agent]'))
    click($('[data-test=qos-preset-agent]'))
    await waitFor(() => !!$('[data-test=qos-cache-warning]'))

    click($('[data-test=qos-advanced-toggle]'))
    await waitFor(() => !!$('#qos-per-key') && !!$('#qos-isl'))

    expect($('label[for=qos-wait]')!.textContent).not.toContain('1–45')
    setInput($<HTMLInputElement>('#qos-wait')!, '180')
    setInput($<HTMLInputElement>('#qos-min-pct')!, '10')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '50')

    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues')[0].body).toMatchObject({
      code: 'agent-plan',
      name: '智能体规划',
      template_id: 2,
      max_wait_seconds: 180,
      min_pct: 10,
      max_pct: 50,
      billing_multiplier: 1
    })
    await waitFor(() => codes().includes('agent-plan'))
    expect(rowOf('agent-plan').querySelector('[data-test=qos-row-billing]')!.textContent!.trim()).toBe('1.0x 标准')
    await waitFor(() => rowOf('default').querySelector('[data-test=qos-row-quota]')!.textContent!.includes('45%'))
  })

  it('shows each queue billing multiplier and saves a new tier from the edit drawer (PUT billing_multiplier)', async () => {
    await mount()
    const billingOf = (code: string) => rowOf(code).querySelector('[data-test=qos-row-billing]')!.textContent!.trim()
    expect(billingOf('realtime')).toBe('1.5x 高优')
    expect(billingOf('default')).toBe('1.0x 标准')
    expect(billingOf('batch')).toBe('0.5x 经济')

    click(rowAction('default', 'edit'))
    await waitFor(() => !!$('[data-test=qos-billing-multiplier]'))
    const tier = (v: string) => $<HTMLButtonElement>(`[data-test=qos-billing-multiplier] [data-value="${v}"]`)!
    expect($$('[data-test=qos-billing-multiplier] button').map((b) => b.textContent!.trim())).toEqual(['0.5x 经济', '1.0x 标准', '1.5x 高优'])
    expect(tier('1').getAttribute('aria-pressed')).toBe('true')
    expect($('[data-test=qos-billing-desc]')!.textContent).toContain('标准档')

    click(tier('1.5'))
    await waitFor(() => tier('1.5').getAttribute('aria-pressed') === 'true')
    expect($('[data-test=qos-billing-desc]')!.textContent).toContain('1.5 倍')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/1').length === 1)
    expect(cap.where('PUT', '/gatex/admin/qos/queues/1')[0].body).toMatchObject({ billing_multiplier: 1.5 })
    await waitFor(() => !$('[data-test=qos-billing-multiplier]') && billingOf('default') === '1.5x 高优')

    // Reopening shows the saved tier.
    click(rowAction('default', 'edit'))
    await waitFor(() => !!$('[data-test=qos-billing-multiplier]'))
    expect(tier('1.5').getAttribute('aria-pressed')).toBe('true')
  })

  it('saves a queue code written the standard way ("Tier 1"), keeps its case and rejects case-only duplicates', async () => {
    await mount()
    click(rowAction('batch', 'edit'))
    await waitFor(() => !!$('#qos-code'))
    expect($<HTMLInputElement>('#qos-code')!.placeholder).toBe('例如 Tier 1')

    setInput($<HTMLInputElement>('#qos-code')!, 'Tier 1!')
    click($('[data-test=qos-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('只能含字母、数字、空格'))
    expect(cap.where('PUT', '/gatex/admin/qos/queues/3')).toHaveLength(0)

    setInput($<HTMLInputElement>('#qos-code')!, 'REALTIME')
    click($('[data-test=qos-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('编码已被占用'))

    setInput($<HTMLInputElement>('#qos-code')!, '  Tier   1 ')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/3').length === 2)
    expect(cap.where('PUT', '/gatex/admin/qos/queues/3')[1].body).toMatchObject({ code: 'Tier 1' })
    await waitFor(() => codes().includes('Tier 1'))
  })

  it('opens edit drawer from queue inline edit button, toggles status and deletes a custom queue', async () => {
    await mount()
    click(rowAction('batch', 'edit'))
    await waitFor(() => !!$('#qos-name'))
    expect($<HTMLInputElement>('#qos-code')!.value).toBe('batch')
    expect($('[data-test=qos-preset-trigger]')).toBeNull()
    // Batch has per_key_max=6, so advanced settings auto-expand on edit.
    expect($('#qos-per-key')).not.toBeNull()
    // Key binding has moved to the dedicated 绑定 API Key drawer, not inside queue edit drawer.
    expect($('[data-test=qos-key-list]')).toBeNull()
    click(btn('取消', $('.drawer-panel')!))
    await waitFor(() => !$('#qos-name'))

    click(rowOf('batch').querySelector('[data-test=qos-enabled]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/qos/queues/3/status').length === 1)
    expect(cap.where('PATCH', '/gatex/admin/qos/queues/3/status')[0].body).toEqual({ enabled: false })

    click(await menuItem(rowOf('batch').querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('DELETE', '/gatex/admin/qos/queues/3').length === 1)
    await waitFor(() => !codes().includes('batch'))
  })

  it('navigates to the independent concurrency topology page when clicking 并发拓扑', async () => {
    const { router } = await mount()
    router.addRoute({ path: '/platform/qos-queues/panorama', component: { template: '<div data-test="panorama-route-ok" />' } })

    expect($('[data-test=qos-open-panorama]')!.textContent).toContain('并发拓扑')
    click($('[data-test=qos-open-panorama]'))
    await waitFor(() => router.currentRoute.value.path === '/platform/qos-queues/panorama')
    expect($('[data-test=panorama-route-ok]')).not.toBeNull()
  })

  it('shows only queue-bound keys with toggleable VIP, adds unbound keys via modal search, and unbinds cleanly', async () => {
    await mount()
    click(await menuItem(rowOf('realtime').querySelector('[data-test=row-more]')!, '绑定 API Key'))
    await waitFor(() => $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 1)

    // Only key 1001 (bound to realtime) is shown; batch/default keys are excluded.
    expect($('[data-test=qos-keys-vip-note]')!.textContent).toContain('VIP 优先')
    expect($('[data-test=qos-keys-vip-note]')!.textContent).toContain('VIP 高速节点')
    expect($('[data-test=qos-bound-keys-table] thead [data-test=qos-keys-vip-help]')).not.toBeNull()
    expect($('[data-test=qos-bound-keys-table] tbody tr[data-row-id]')!.getAttribute('data-row-id')).toBe('1001')
    expect($('[data-test=qos-key-vip-1001]')!.getAttribute('aria-checked')).toBe('true')
    expect($('[data-test=qos-bound-keys-table] [data-test=qos-key-vip-badge]')).not.toBeNull()

    // Toggling VIP off updates immediately via PUT and removes the crown badge.
    click($('[data-test=qos-key-vip-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 1)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[0].body).toEqual({ is_vip: false })
    await waitFor(() => !$('[data-test=qos-bound-keys-table] [data-test=qos-key-vip-badge]'))

    // Open Add modal -> queries ONLY unbound=1 keys (never realtime's 1001 or batch's 1003).
    click($('[data-test=qos-keys-open-add]'))
    await waitFor(() => !!$('[data-test=qos-add-keys-table]') && $$('[data-test=qos-add-keys-table] tbody tr[data-row-id]').length > 0)
    const addKeyGets = cap.where('GET', '/gatex/admin/qos/keys').filter((c) => c.params?.unbound === '1')
    expect(addKeyGets.length).toBeGreaterThanOrEqual(1)

    // Search Alice -> only her 5 unbound keys appear (key 1003 in batch is excluded).
    setInput($<HTMLInputElement>('#qos-add-keys-search')!, 'Alice')
    await waitFor(() => {
      const visible = $$('[data-test=qos-add-keys-table] tbody tr[data-row-id]')
      return visible.length === 5 && visible.every((el) => el.textContent!.includes('Alice'))
    })
    const firstAliceRow = $$('[data-test=qos-add-keys-table] tbody tr[data-row-id]')[0]
    const addedKeyId = Number(firstAliceRow.getAttribute('data-row-id'))
    expect(addedKeyId).not.toBe(1003)

    click(firstAliceRow.querySelector('[data-test=select-row]'))
    await waitFor(() => $('[data-test=qos-add-selected-count]')!.textContent!.includes('已选 1 个'))
    click($('[data-test=qos-add-keys-confirm]'))

    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues/2/keys').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues/2/keys')[0].body).toEqual({
      mode: 'add',
      api_key_ids: [addedKeyId]
    })
    await waitFor(() => !$('[data-test=qos-add-keys-table]'))
    await waitFor(() => $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 2)

    // Unbind the newly added key via chainOff button + GxConfirmDialog confirmation.
    click($(`[data-test=qos-key-unbind-${addedKeyId}]`))
    await waitFor(() => !!$('.modal-content') && $('.modal-content')!.textContent!.includes('确定将'))
    click(btn('移出队列', $('.modal-content')!))
    await waitFor(() => cap.where('DELETE', `/gatex/admin/qos/queues/2/keys/${addedKeyId}`).length === 1)
    await waitFor(() => $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 1)
  })

  it('opens default queue paginated table read-only for membership while allowing per-key VIP toggle', async () => {
    await mount()
    click(rowOf('default').querySelector('[data-test=qos-row-keys]'))
    await waitFor(() => !!$('[data-test=qos-keys-default-banner]') && $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 10)
    expect($('[data-test=qos-keys-open-add]')).toBeNull()
    expect($$('[data-test=qos-bound-keys-table] [data-test^=qos-key-unbind-]')).toHaveLength(0)
    expect($('[data-test=qos-bound-keys-table] [data-test=pagination-total]')!.textContent).toContain('41')

    const defaultKeyId = Number($$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]')[0].getAttribute('data-row-id'))
    click($(`[data-test=qos-key-vip-${defaultKeyId}]`))
    await waitFor(() => cap.where('PUT', `/gatex/admin/api-keys/${defaultKeyId}/qos`).length === 1)
    expect(cap.where('PUT', `/gatex/admin/api-keys/${defaultKeyId}/qos`)[0].body).toEqual({ is_vip: true })
    await waitFor(() => !!$('[data-test=qos-bound-keys-table] [data-test=qos-key-vip-badge]'))
  })

  it('renders templates, rule cards, and creates a custom template on the Templates tab', async () => {
    await mount()
    click($('[data-test=qos-tabs] [data-value=templates]'))
    await waitFor(() => $$('[data-test=qos-templates-table] tbody tr').filter((r) => r.querySelector('td')).length === 4)
    expect($$('[data-test=qos-rules-cards] article')).toHaveLength(4)
    expect($('[data-test=qos-rules-cards]')!.textContent).toContain('跨模型回退')
    expect($('[data-test=qos-rules-cards]')!.textContent).toContain('非阻塞')

    click($('[data-test=tpl-create]'))
    await waitFor(() => !!$('#tpl-name'))
    setInput($<HTMLInputElement>('#tpl-name')!, '自定义推理')
    setInput($<HTMLInputElement>('#tpl-code')!, 'custom-infer')
    click($('[data-test=tpl-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/templates').length === 1)
    await waitFor(() => $('[data-test=qos-templates-table]')!.textContent!.includes('custom-infer'))

    // Inline edit button opens template edit drawer for the clicked row.
    const tplRow = $$('[data-test=qos-templates-table] tbody tr').find((r) => r.textContent?.includes('custom-infer'))!
    click(tplRow.querySelector('[data-action=edit]'))
    await waitFor(() => !!$('#tpl-name'))
    expect($<HTMLInputElement>('#tpl-code')!.value).toBe('custom-infer')
  })

  it('allows renaming the default queue code and name while keeping min_pct/status/delete locked and updating UI copy dynamically', async () => {
    await mount()
    click(rowAction('default', 'edit'))
    await waitFor(() => !!$('#qos-name'))
    expect($<HTMLInputElement>('#qos-code')!.disabled).toBe(false)
    expect($<HTMLInputElement>('#qos-min-pct')!.disabled).toBe(true)

    setInput($<HTMLInputElement>('#qos-name')!, 'Tier 1 基础档')
    setInput($<HTMLInputElement>('#qos-code')!, 'tier1')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/1').length === 1)
    const putBody = cap.where('PUT', '/gatex/admin/qos/queues/1')[0].body as Record<string, unknown>
    expect(putBody).toMatchObject({ code: 'tier1', name: 'Tier 1 基础档' })
    expect('min_pct' in putBody).toBe(false)

    await waitFor(() => codes().includes('tier1'))
    expect((rowOf('tier1').querySelector('[data-test=qos-enabled]') as HTMLButtonElement).disabled).toBe(true)
    const defDelete = await menuItem(rowOf('tier1').querySelector('[data-test=row-more]')!, '删除')
    expect((defDelete as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('Tier 1 基础档 自动承接 55%')

    click(rowOf('tier1').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length === 0)
    click(await menuItem(rowOf('batch').querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain('Tier 1 基础档')
    click(btn('取消', $('.modal-content')!))
    await waitFor(() => !$('.modal-content'))

    click(rowOf('tier1').querySelector('[data-test=qos-row-keys]'))
    await waitFor(() => !!$('[data-test=qos-keys-default-banner]') && $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 10)
    expect($('[data-test=qos-keys-default-banner]')!.textContent).toContain('Tier 1 基础档')
    expect($('[data-test=qos-bound-keys-table] [data-test=pagination-total]')!.textContent).toContain('41')
    click($('.overlay-close'))
    await waitFor(() => !$('[data-test=qos-keys-default-banner]'))

    click($('[data-test=qos-tabs] [data-value=templates]'))
    await waitFor(() => !!$('[data-test=qos-rules-cards]'))
    expect($('[data-test=qos-rules-cards]')!.textContent).toContain('Tier 1 基础档')
  })

  it('allows editing built-in template code and deleting built-in templates', async () => {
    await mount()
    click($('[data-test=qos-tabs] [data-value=templates]'))
    await waitFor(() => $$('[data-test=qos-templates-table] tbody tr').filter((r) => r.querySelector('td')).length === 4)

    const tplRows = () => $$('[data-test=qos-templates-table] tbody tr').filter((r) => r.querySelector('td'))
    const realtimeRow = tplRows().find((r) => r.textContent?.includes('realtime'))!
    click(realtimeRow.querySelector('[data-action=edit]'))
    await waitFor(() => !!$('#tpl-name'))
    expect($<HTMLInputElement>('#tpl-code')!.disabled).toBe(false)

    setInput($<HTMLInputElement>('#tpl-code')!, 'tier1-preset')
    click($('[data-test=tpl-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/templates/1').length === 1)
    expect(cap.where('PUT', '/gatex/admin/qos/templates/1')[0].body).toMatchObject({ code: 'tier1-preset' })
    await waitFor(() => $('[data-test=qos-templates-table]')!.textContent!.includes('tier1-preset'))

    const batchRow = tplRows().find((r) => r.textContent?.includes('batch'))!
    const delBtn = batchRow.querySelector('[data-action=delete]') as HTMLButtonElement
    expect(delBtn.disabled).toBe(false)
    click(delBtn)
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('DELETE', '/gatex/admin/qos/templates/4').length === 1)
    await waitFor(() => tplRows().length === 3)
  })

  it('supports fail_fast hiding wait fields, >45s warning, >300s error, wait depth, per_user_max, group_tag filter, and long-input warning', async () => {
    await mount()
    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('#qos-name'))

    setInput($<HTMLInputElement>('#qos-name')!, '长文本批处理')
    setInput($<HTMLInputElement>('#qos-code')!, 'long-ctx')
    setInput($<HTMLInputElement>('#qos-group-tag')!, '研发部')
    setInput($<HTMLInputElement>('#qos-min-pct')!, '10')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '60')

    // Wait > 45s shows warning; > 300s fails validation
    setInput($<HTMLInputElement>('#qos-wait')!, '60')
    await waitFor(() => !!$('[data-test=qos-wait-over45-warning]'))
    setInput($<HTMLInputElement>('#qos-wait')!, '350')
    click($('[data-test=qos-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('1–300'))
    expect(cap.where('POST', '/gatex/admin/qos/queues')).toHaveLength(0)

    // Switching overflow_mode to fail_fast hides wait controls and shows fail_fast note
    await pickOption('qos-overflow', '返回 429（快速拒载）')
    await waitFor(() => !!$('[data-test=qos-failfast-note]'))
    expect($('#qos-wait')).toBeNull()
    expect($('[data-test=qos-wait-depth-mode]')).toBeNull()

    // Switch back to retry_pool -> wait controls reappear, configure fixed wait depth
    await pickOption('qos-overflow', '返回 429（调用方重试）')
    await waitFor(() => !!$('#qos-wait') && !!$('[data-test=qos-wait-depth-mode]'))
    setInput($<HTMLInputElement>('#qos-wait')!, '60')

    await pickSegment('qos-wait-depth-mode', '固定人数')
    await waitFor(() => !!$('[data-test=qos-wait-depth-value]'))
    setInput($<HTMLInputElement>('#qos-wait-depth-value')!, '12')

    // Expand advanced settings: per_user_max and long-input high-borrow warning
    click($('[data-test=qos-advanced-toggle]'))
    await waitFor(() => !!$('#qos-per-user') && !!$('#qos-isl'))
    setInput($<HTMLInputElement>('#qos-per-user')!, '4')
    setInput($<HTMLInputElement>('#qos-isl')!, '20000')
    await waitFor(() => !!$('[data-test=qos-long-input-warning]'))

    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues')[0].body).toMatchObject({
      code: 'long-ctx',
      group_tag: '研发部',
      overflow_mode: 'retry_pool',
      max_wait_seconds: 60,
      wait_depth_mode: 'fixed',
      wait_depth_value: 12,
      per_user_max: 4,
      profile_isl: 20000
    })

    await waitFor(() => codes().includes('long-ctx'))
    expect(rowOf('long-ctx').querySelector('[data-test=qos-row-group-tag]')!.textContent!.trim()).toBe('研发部')
    expect(rowOf('long-ctx').querySelector('[data-test=qos-row-per-user]')!.textContent!).toContain('4')

    // Filter queues by group_tag, then reset back to all groups before editing realtime
    await waitFor(() => !!$('[data-test=qos-group-tag-filter]'))
    await pickOption('qos-group-tag-filter', '研发部')
    await waitFor(() => codes().length === 1 && codes()[0] === 'long-ctx')
    await pickOption('qos-group-tag-filter', '全部分组')
    await waitFor(() => codes().includes('realtime'))

    // Open Bound Keys drawer on long-ctx after binding key 1004 or test override conflict on existing realtime queue with per_user_max
    click(rowAction('long-ctx', 'edit'))
    await waitFor(() => !!$('#qos-per-user'))
    click(btn('取消', $('.drawer-panel')!))
    await waitFor(() => !$('#qos-per-user'))

    // Edit realtime to set per_user_max=3, then set key 1001 override to 8 (> per_user_max) -> intersection warning
    click(rowAction('realtime', 'edit'))
    await waitFor(() => !!$('[data-test=qos-advanced-toggle]'))
    if (!$('#qos-per-user')) {
      click($('[data-test=qos-advanced-toggle]'))
      await waitFor(() => !!$('#qos-per-user'))
    }
    setInput($<HTMLInputElement>('#qos-per-user')!, '3')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/2').length === 1)
    await waitFor(() => !$('#qos-per-user'))

    click(await menuItem(rowOf('realtime').querySelector('[data-test=row-more]')!, '绑定 API Key'))
    await waitFor(() => !!$('[data-test=qos-key-cap-edit-1001]'))
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-input-1001]'))
    setInput($<HTMLInputElement>('[data-test=qos-key-cap-input-1001]')!, '8')
    click($('[data-test=qos-key-cap-save-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 1)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[0].body).toEqual({ per_key_max_override: 8 })
    await waitFor(() => !!$('[data-test=qos-key-override-user-warn-1001]'))
    expect($('[data-test=qos-key-override-user-warn-1001]')!.textContent).toContain('3')

    // Set override to 0 (unlimited) -> still shows intersection warning because per_user_max=3
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-input-1001]'))
    setInput($<HTMLInputElement>('[data-test=qos-key-cap-input-1001]')!, '0')
    click($('[data-test=qos-key-cap-save-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 2)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[1].body).toEqual({ per_key_max_override: 0 })
    await waitFor(() => $('[data-test=qos-key-cap-badge-1001]')?.textContent?.includes('覆写（不限）') === true)
    expect($('[data-test=qos-key-override-user-warn-1001]')?.textContent).toContain('3')

    // Clear override
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-clear-1001]'))
    click($('[data-test=qos-key-cap-clear-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 3)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[2].body).toEqual({ clear_per_key_max: true })
    await waitFor(() => !$('[data-test=qos-key-override-user-warn-1001]'))
  })
})
