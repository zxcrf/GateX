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
const rowEdit = (code: string) => rowOf(code).querySelector('[data-test=qos-action-edit]') as HTMLButtonElement | null
const rowBind = (code: string) => rowOf(code).querySelector('[data-test=qos-action-bind]') as HTMLButtonElement | null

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
  it('displays two-state toggle, disabled banner, 4 KPI cards, 100% balance bar, live column, merged tier/billing, bound Key+User chips and locked default controls', async () => {
    await mount()
    expect($('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked')).toBe('false')
    expect($('[data-test=qos-mode-tag]')!.textContent!.trim()).toBe('未开启')
    expect($('[data-test=qos-disabled-banner]')).not.toBeNull()
    expect($('[data-test=qos-hotspot-banner]')).toBeNull()

    const cards = $$('[data-test=qos-summary-cards] .gx-card')
    expect(cards).toHaveLength(4)
    const titles = cards.map((c) => c.querySelector('[data-test=stat-title]')!.textContent!.trim())
    expect(titles).toEqual(['上游物理并发（执行中 / 上限）', '当前排队中', '今日排队 / 切备源', '今日拒载（全集群）'])
    const blockedSub = cards[3].querySelector('[data-test=stat-sub]')!.textContent!
    expect(blockedSub).toContain('超时')
    expect(blockedSub).toContain('满队')
    expect(blockedSub).toContain('快拒/超限')
    expect(blockedSub).toContain('无容量')

    expect($('[data-test=qos-updated-at]')!.textContent).toMatch(/\d{2}:\d{2}:\d{2}/)
    click($('[data-test=qos-auto-refresh]'))
    await waitFor(() => !!$('[data-test=qos-auto-refresh]')?.textContent?.includes('已暂停'))
    click($('[data-test=qos-auto-refresh]'))
    await waitFor(() => !!$('[data-test=qos-auto-refresh]')?.textContent?.includes('10s 自动'))

    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('45%')
    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('55%')
    expect(codes()).toEqual(['realtime', 'default', 'batch'])
    expect($('[data-test=qos-tabs]')!.textContent).toContain('资源队列(3)')
    expect($('[data-test=qos-tabs]')!.textContent).toContain('预设模板(4)')
    const liveCellText = rowOf('realtime').querySelector('[data-test=qos-row-live]')!.textContent!
    expect(liveCellText).toContain('执行中')
    expect(liveCellText).toContain('排队 0')
    expect(rowOf('realtime').querySelector('[data-test=qos-row-keys]')!.textContent).toContain('Key')
    expect(rowOf('realtime').querySelector('[data-test=qos-row-users]')!.textContent).toContain('用户')

    expect((rowOf('default').querySelector('[data-test=qos-enabled]') as HTMLButtonElement).disabled).toBe(true)
    const defaultDelete = await menuItem(rowOf('default').querySelector('[data-test=row-more]')!, '删除')
    expect((defaultDelete as HTMLButtonElement).disabled).toBe(true)
  })

  it('opens the 2-tab Guide & Principles modal with zero infra jargon', async () => {
    await mount()
    click($('[data-test=qos-open-guide]'))
    await waitFor(() => !!$('[data-test=qos-guide-modal]'))
    expect($('[data-test=qos-guide-setup]')!.textContent).toContain('分工定位')

    click($('[data-test=qos-guide-tabs] [data-value=principles]'))
    await waitFor(() => !!$('[data-test=qos-rules-cards]'))
    const text = $('[data-test=qos-guide-modal]')!.textContent!
    expect(text).toContain('保底分盘')
    expect(text).toContain('API Key 显式绑定 > 用户默认绑定 > 兜底默认队列')
    for (const jargon of ['Redis', 'Nginx', 'Lua', 'ZSET', 'gatex_user_id', 'max_slots', 'Prefill', 'ISL', 'OSL', '直接 429']) {
      expect(text).not.toContain(jargon)
    }
    expect(text).not.toContain('1 路')
    expect($('.modal-content')!.getAttribute('style')).toContain('896px')
    click(btn('关闭', $('.modal-content')!))
    await waitFor(() => !$('[data-test=qos-guide-modal]'))
  })

  it('toggles global QoS between off and enforce after confirmation', async () => {
    await mount()
    click($('[data-test=qos-mode-toggle]'))
    await waitFor(() => !!$('.modal-content'))
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/settings').length === 1)
    expect(cap.where('PUT', '/gatex/admin/qos/settings')[0].body).toEqual({ global_mode: 'enforce' })
    await waitFor(() => $('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked') === 'true')
    expect($('[data-test=qos-mode-tag]')!.textContent!.trim()).toBe('已开启')
    expect($('[data-test=qos-disabled-banner]')).toBeNull()

    click($('[data-test=qos-mode-toggle]'))
    await waitFor(() => !!$('.modal-content'))
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/settings').length === 2)
    expect(cap.where('PUT', '/gatex/admin/qos/settings')[1].body).toEqual({ global_mode: 'off' })
    await waitFor(() => $('[data-test=qos-mode-toggle]')!.getAttribute('aria-checked') === 'false')
  })

  it('creates a queue from preset card, shows clamp warning when applicable, supports simulation jump & save-and-bind', async () => {
    await mount()
    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('#qos-name'))
    expect($('[data-test=qos-preset-grid]')).not.toBeNull()
    expect($$('[data-test=qos-preset-grid] button')).toHaveLength(4)

    // Pick agent preset -> applies defaults and enables simulation strip
    const presetText = $('[data-test=qos-preset-grid]')!.textContent!
    for (const emoji of ['⚡', '🧠', '💬', '📦']) expect(presetText).not.toContain(emoji)
    click($('[data-test=qos-priority] [data-value="1"]'))
    await waitFor(() => $('[data-test=qos-priority] [data-value="1"]')!.getAttribute('aria-pressed') === 'true')
    click($('[data-test=qos-preset-agent]'))
    await waitFor(() => $('[data-test=qos-preset-current]')!.textContent!.includes('Agent'))

    // Resetting preserves typed identity fields
    setInput($<HTMLInputElement>('#qos-name')!, '智能体规划')
    setInput($<HTMLInputElement>('#qos-code')!, 'agent-plan')
    click($('[data-test=qos-preset-reset]'))
    await waitFor(() => $('[data-test=qos-preset-current]')!.textContent!.includes('自定义'))
    expect($<HTMLInputElement>('#qos-name')!.value).toBe('智能体规划')
    expect($<HTMLInputElement>('#qos-code')!.value).toBe('agent-plan')

    click($('[data-test=qos-preset-agent]'))
    await waitFor(() => $('[data-test=qos-sim-text]')!.textContent!.includes('保底'))

    // Inverted max < min turns simulation strip into error state
    setInput($<HTMLInputElement>('#qos-min-pct')!, '40')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '20')
    await waitFor(() => !!$('[data-test=qos-sim-error]'))

    // Fix max >= min, test simulation jump to wait depth
    setInput($<HTMLInputElement>('#qos-min-pct')!, '10')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '50')
    await waitFor(() => !$('[data-test=qos-sim-error]'))
    click($('[data-test=qos-sim-jump-wait-depth]'))
    await waitFor(() => !!$('[data-test=qos-wait-depth-value]') && !!$('[data-test=qos-policy-summary]'))

    // Save & go bind opens binding drawer immediately
    click($('[data-test=qos-save-and-bind]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues')[0].body).toMatchObject({
      code: 'agent-plan',
      name: '智能体规划',
      template_id: 2,
      min_pct: 10,
      max_pct: 50,
      billing_multiplier: 1
    })
    await waitFor(() => !!$('[data-test=qos-bindings-tabs]'))
    expect($('[data-test=qos-keys-precedence-banner]')).not.toBeNull()
  })

  it('shows each queue billing multiplier, supports custom multiplier validation/save/re-open, and updates table badge', async () => {
    await mount()
    const billingOf = (code: string) => rowOf(code).querySelector('[data-test=qos-row-billing]')!.textContent!.trim()
    expect(billingOf('realtime')).toBe('1.5x 高优')
    expect(billingOf('default')).toBe('1.0x 标准')
    expect(billingOf('batch')).toBe('0.5x 经济')

    click(rowEdit('default'))
    await waitFor(() => !!$('[data-test=qos-default-edit-banner]'))
    const tier = (v: string) => $<HTMLButtonElement>(`[data-test=qos-billing-multiplier] [data-value="${v}"]`)!
    expect(tier('1').getAttribute('aria-pressed')).toBe('true')
    click(tier('1.5'))
    await waitFor(() => tier('1.5').getAttribute('aria-pressed') === 'true')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/1').length === 1)
    expect(cap.where('PUT', '/gatex/admin/qos/queues/1')[0].body).toMatchObject({ billing_multiplier: 1.5 })
    await waitFor(() => billingOf('default') === '1.5x 高优')

    // Switch to custom multiplier: validate bounds & decimals, then save 1.25
    click(rowEdit('default'))
    await waitFor(() => !!$('[data-test=qos-billing-multiplier]'))
    click(tier('custom'))
    await waitFor(() => !!$('[data-test=qos-billing-custom]'))
    setInput($<HTMLInputElement>('[data-test=qos-billing-custom]')!, '0.05')
    click($('[data-test=qos-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('0.10 ~ 10.00'))
    expect(cap.where('PUT', '/gatex/admin/qos/queues/1')).toHaveLength(1)

    setInput($<HTMLInputElement>('[data-test=qos-billing-custom]')!, '1.234')
    click($('[data-test=qos-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('最多支持两位小数'))
    expect(cap.where('PUT', '/gatex/admin/qos/queues/1')).toHaveLength(1)

    setInput($<HTMLInputElement>('[data-test=qos-billing-custom]')!, '1.25')
    await waitFor(() => $('[data-test=qos-sim-text]')!.textContent!.includes('1.25x 自定义价'))
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/1').length === 2)
    expect(cap.where('PUT', '/gatex/admin/qos/queues/1')[1].body).toMatchObject({ billing_multiplier: 1.25 })
    await waitFor(() => billingOf('default') === '1.25x 自定义')

    // Re-opening edit drawer auto-activates custom input with stored value
    click(rowEdit('default'))
    await waitFor(() => !!$('[data-test=qos-billing-custom]'))
    expect(tier('custom').getAttribute('aria-pressed')).toBe('true')
    expect($<HTMLInputElement>('[data-test=qos-billing-custom]')!.value).toBe('1.25')
  })

  it('saves a queue code keeping case ("Tier 1") and rejects case-only duplicates', async () => {
    await mount()
    click(rowEdit('batch'))
    await waitFor(() => !!$('#qos-code'))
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

  it('confirms before disabling a queue, dims disabled row, and deletes a custom queue', async () => {
    await mount()
    click(rowOf('batch').querySelector('[data-test=qos-enabled]'))
    await waitFor(() => !!$('.modal-content') && $('.modal-content')!.textContent!.includes('停用'))
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/qos/queues/3/status').length === 1)
    expect(cap.where('PATCH', '/gatex/admin/qos/queues/3/status')[0].body).toEqual({ enabled: false })
    await waitFor(() => !!rowOf('batch').querySelector('[data-test=qos-row-disabled-tag]'))
    expect(rowOf('batch').className).toContain('opacity-60')

    click(await menuItem(rowOf('batch').querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('.modal-content') && $('.modal-content')!.textContent!.includes('删除'))
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('DELETE', '/gatex/admin/qos/queues/3').length === 1)
    await waitFor(() => !codes().includes('batch'))
  })

  it('navigates to concurrency topology page when clicking 并发拓扑', async () => {
    const { router } = await mount()
    router.addRoute({ path: '/platform/qos-queues/panorama', component: { template: '<div data-test="panorama-route-ok" />' } })
    click($('[data-test=qos-open-panorama]'))
    await waitFor(() => router.currentRoute.value.path === '/platform/qos-queues/panorama')
    expect($('[data-test=panorama-route-ok]')).not.toBeNull()
  })

  it('manages API Key bindings and User default bindings in the dual-tab binding drawer (including inheritance & unbind)', async () => {
    await mount()
    click(rowBind('realtime'))
    await waitFor(() => $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 1)
    expect($('[data-test=qos-keys-precedence-banner]')).not.toBeNull()
    expect($('[data-test=qos-keys-vip-note]')).toBeNull()
    expect($('[data-test=qos-bindings-tabs]')!.className).toContain('gx-tabs')
    expect($('[data-test=qos-bound-keys-table] tbody tr[data-row-id]')!.getAttribute('data-row-id')).toBe('1001')

    // Switch to Users tab and add a user
    click($('[data-test=qos-bindings-tabs] [data-value=users]'))
    await waitFor(() => !!$('[data-test=qos-bound-users-table]'))
    click($('[data-test=qos-users-open-add]'))
    await waitFor(() => !!$('[data-test=qos-add-users-modal]') && $$('[data-test=qos-add-users-modal] tbody tr[data-row-id]').length > 0)
    expect(cap.where('GET', '/gatex/admin/qos/users').some((r) => Number(r.params.assignable_for_queue_id) === 2)).toBe(true)

    setInput($<HTMLInputElement>('#qos-add-users-search')!, 'Alice')
    await waitFor(() => {
      const visible = $$('[data-test=qos-add-users-modal] tbody tr[data-row-id]')
      return visible.length > 0 && visible.every((el) => el.textContent!.includes('Alice'))
    })
    const userRow = $$('[data-test=qos-add-users-modal] tbody tr[data-row-id]')[0]
    const addedUserId = Number(userRow.getAttribute('data-row-id'))
    click(userRow.querySelector('[data-test=select-row]'))
    await waitFor(() => $('[data-test=qos-add-users-confirm]')!.textContent!.includes('1'))
    click($('[data-test=qos-add-users-confirm]'))

    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues/2/users').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues/2/users')[0].body).toEqual({ user_ids: [addedUserId], mode: 'add' })
    await waitFor(() => $$('[data-test=qos-bound-users-table] tbody tr[data-row-id]').length === 1)

    // Switch back to Keys tab -> inherited keys show 来自用户绑定 tag and 按用户继承 action hint
    click($('[data-test=qos-bindings-tabs] [data-value=keys]'))
    await waitFor(() => $$('[data-test=qos-bound-keys-table] [data-test=qos-key-inherited-badge]').length > 0)
    expect($$('[data-test=qos-bound-keys-table] [data-test=qos-key-inherited-action]')[0].textContent!.trim()).toBe('按用户继承')

    // Unbind user cleanly
    click($('[data-test=qos-bindings-tabs] [data-value=users]'))
    await waitFor(() => !!$(`[data-test=qos-user-unbind-${addedUserId}]`))
    click($(`[data-test=qos-user-unbind-${addedUserId}]`))
    await waitFor(() => !!$('.modal-content') && $('.modal-content')!.textContent!.includes('移出'))
    click(btn('确定', $('.modal-content')!))
    await waitFor(() => cap.where('DELETE', `/gatex/admin/qos/queues/2/users/${addedUserId}`).length === 1)
    await waitFor(() => $$('[data-test=qos-bound-users-table] tbody tr[data-row-id]').length === 0)
  })

  it('opens Add Key modal using assignable_for_queue_id and toggles VIP', async () => {
    await mount()
    click(rowOf('default').querySelector('[data-test=qos-row-keys]'))
    await waitFor(() => !!$('[data-test=qos-keys-default-banner]') && $$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]').length === 10)
    expect($('[data-test=qos-keys-open-add]')).toBeNull()
    expect($('[data-test=qos-bound-keys-table] [data-test=pagination-total]')!.textContent).toContain('41')

    const defaultKeyId = Number($$('[data-test=qos-bound-keys-table] tbody tr[data-row-id]')[0].getAttribute('data-row-id'))
    click($(`[data-test=qos-key-vip-toggle-${defaultKeyId}]`))
    await waitFor(() => cap.where('PUT', `/gatex/admin/api-keys/${defaultKeyId}/qos`).length === 1)
    expect(cap.where('PUT', `/gatex/admin/api-keys/${defaultKeyId}/qos`)[0].body).toEqual({ is_vip: true })
    await waitFor(() => !!$('[data-test=qos-bound-keys-table] [data-test=qos-key-vip-badge]'))
  })

  it('renders templates without removed profile column/rules cards and creates a template with collapsible advanced defaults', async () => {
    await mount()
    click($('[data-test=qos-tabs] [data-value=templates]'))
    await waitFor(() => $$('[data-test=qos-templates-table] tbody tr').filter((r) => r.querySelector('td')).length === 4)
    expect($('[data-test=qos-rules-cards]')).toBeNull()
    expect($('[data-test=qos-templates-table]')!.textContent).not.toContain('典型负载画像')

    click($('[data-test=tpl-create]'))
    await waitFor(() => !!$('#tpl-name'))
    click($('[data-test=tpl-advanced-toggle]'))
    await waitFor(() => !!$('#tpl-per-user'))
    setInput($<HTMLInputElement>('#tpl-name')!, '自定义推理')
    setInput($<HTMLInputElement>('#tpl-code')!, 'custom-infer')
    click($('[data-test=tpl-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/templates').length === 1)
    await waitFor(() => $('[data-test=qos-templates-table]')!.textContent!.includes('custom-infer'))
  })

  it('supports overflow radio cards hiding wait fields, fixed request wait depth, per_user_max, and policy summary', async () => {
    await mount()
    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('#qos-name'))

    setInput($<HTMLInputElement>('#qos-name')!, '长文本批处理')
    setInput($<HTMLInputElement>('#qos-code')!, 'long-ctx')
    setInput($<HTMLInputElement>('#qos-min-pct')!, '10')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '60')

    click($('[data-test=qos-overflow-fail_fast]'))
    await waitFor(() => !!$('[data-test=qos-failfast-note]'))
    expect($('#qos-wait')).toBeNull()

    click($('[data-test=qos-overflow-retry_pool]'))
    await waitFor(() => !!$('#qos-wait'))
    setInput($<HTMLInputElement>('#qos-wait')!, '60')
    await waitFor(() => !!$('[data-test=qos-wait-over45-warning]'))

    click($('[data-test=qos-advanced-toggle]'))
    await waitFor(() => !!$('[data-test=qos-wait-depth-mode]') && !!$('#qos-per-user'))
    await pickSegment('qos-wait-depth-mode', '固定请求数')
    setInput($<HTMLInputElement>('[data-test=qos-wait-depth-value]')!, '12')
    setInput($<HTMLInputElement>('#qos-per-user')!, '4')
    setInput($<HTMLInputElement>('#qos-group-tag')!, '研发部')
    await pickOption('qos-policy', '极速低延迟策略（TTFT 优先）')
    await waitFor(() => $('[data-test=qos-policy-summary]')!.textContent!.includes('首字最快优先'))
    expect($('[data-test=qos-policy-summary]')!.textContent).toContain('查看调度策略')
    expect($('[data-test=qos-sim-text]')!.textContent).toContain('个并发')
    expect($('[data-test=qos-sim-text]')!.textContent).not.toContain('路')

    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues')[0].body).toMatchObject({
      code: 'long-ctx',
      group_tag: '研发部',
      overflow_mode: 'retry_pool',
      max_wait_seconds: 60,
      wait_depth_mode: 'fixed',
      wait_depth_value: 12,
      per_user_max: 4
    })
    await waitFor(() => codes().includes('long-ctx'))
    await pickOption('qos-group-tag-filter', '研发部')
    await waitFor(() => codes().length === 1 && codes()[0] === 'long-ctx')
  })

  it('warns when per_key_max_override exceeds per_user_max or is 0 (unlimited), and clears cleanly', async () => {
    await mount()
    click(rowEdit('realtime'))
    await waitFor(() => !!$('[data-test=qos-advanced-toggle]'))
    if (!$('#qos-per-user')) {
      click($('[data-test=qos-advanced-toggle]'))
      await waitFor(() => !!$('#qos-per-user'))
    }
    setInput($<HTMLInputElement>('#qos-per-user')!, '3')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/2').length === 1)
    await waitFor(() => !$('#qos-per-user'))
    await waitFor(() => rowOf('realtime').textContent!.includes('单用户 ≤ 3'))

    click(rowBind('realtime'))
    await waitFor(() => !!$('[data-test=qos-key-cap-edit-1001]'))

    // Override > per_user_max -> warning
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-input-1001]'))
    setInput($<HTMLInputElement>('[data-test=qos-key-cap-input-1001]')!, '8')
    click($('[data-test=qos-key-cap-save-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 1)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[0].body).toEqual({ per_key_max_override: 8 })
    await waitFor(() => !!$('[data-test=qos-key-cap-warn-1001]'))
    expect($('[data-test=qos-key-cap-warn-1001]')!.textContent).toContain('3')

    // Override === 0 (unlimited) -> still warns because per_user_max=3
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-input-1001]'))
    setInput($<HTMLInputElement>('[data-test=qos-key-cap-input-1001]')!, '0')
    click($('[data-test=qos-key-cap-save-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 2)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[1].body).toEqual({ per_key_max_override: 0 })
    await waitFor(() => $('[data-test=qos-key-cap-tag-1001]')?.textContent?.includes('覆写（不限）') === true)
    expect($('[data-test=qos-key-cap-warn-1001]')?.textContent).toContain('3')

    // Clearing removes warning
    click($('[data-test=qos-key-cap-edit-1001]'))
    await waitFor(() => !!$('[data-test=qos-key-cap-clear-1001]'))
    click($('[data-test=qos-key-cap-clear-1001]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/api-keys/1001/qos').length === 3)
    expect(cap.where('PUT', '/gatex/admin/api-keys/1001/qos')[2].body).toEqual({ clear_per_key_max: true })
    await waitFor(() => !$('[data-test=qos-key-cap-warn-1001]'))
  })

  it('shows explicit preset clamp warning when preset default_min_pct exceeds remaining quota', async () => {
    await mount()
    // Seeded non-default sum is 45% (realtime 30% + batch 15%), so remaining is 55%.
    // Raise batch min_pct to 50% -> sum becomes 80%, remaining becomes 20% (< realtime template default 30%).
    click(rowEdit('batch'))
    await waitFor(() => !!$('#qos-min-pct'))
    setInput($<HTMLInputElement>('#qos-min-pct')!, '50')
    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/queues/3').length === 1)
    await waitFor(() => !$('#qos-min-pct'))
    await waitFor(() => $('[data-test=qos-balance-bar]')!.textContent!.includes('80%'))

    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('[data-test=qos-preset-realtime]'))
    click($('[data-test=qos-preset-realtime]'))
    await waitFor(() => !!$('[data-test=qos-preset-clamp-warn]'))
    expect($('[data-test=qos-preset-clamp-warn]')!.textContent).toContain('20%')
    expect($<HTMLInputElement>('#qos-min-pct')!.value).toBe('20')
  })
})
