import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import QoSQueuesView from '../QoSQueuesView.vue'
import { $, $$, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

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
    expect($('[data-test=qos-hotspot-banner]')).toBeNull()

    const cards = $$('[data-test=qos-summary-cards] .gx-card')
    expect(cards).toHaveLength(4)
    const titles = cards.map((c) => c.querySelector('[data-test=stat-title]')!.textContent!.trim())
    expect(titles).toEqual(['上游物理并发', '当前排队中', '累计排队 / 溢出', '异常拒载（本节点）'])
    expect(cards.every((c) => !!c.querySelector('[data-test=stat-sub]')?.textContent?.trim())).toBe(true)

    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('45%')
    expect($('[data-test=qos-balance-bar]')!.textContent).toContain('55%')
    expect(codes()).toEqual(['realtime', 'default', 'batch'])
    expect($('[data-test=qos-tabs]')!.textContent).toContain('场景队列(3)')
    expect($('[data-test=qos-tabs]')!.textContent).toContain('VIP 优先名单(2)')
    expect($('[data-test=qos-tabs]')!.textContent).toContain('预设模板(4)')
    expect(rowOf('realtime').querySelector('[data-test=qos-row-live]')!.textContent).toContain('/')
    expect((rowOf('default').querySelector('[data-test=qos-enabled]') as HTMLButtonElement).disabled).toBe(true)
    expect(rowAction('default', 'delete')?.disabled).toBe(true)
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
  })

  it('creates a queue from preset template with high cache hit alert visible while advanced settings stay folded', async () => {
    await mount()
    click($('[data-test=qos-create-queue]'))
    await waitFor(() => !!$('#qos-name'))
    expect($('#qos-per-key')).toBeNull()

    click($('[data-test=qos-preset-agent]'))
    await waitFor(() => !!$('[data-test=qos-cache-warning]'))
    expect($('#qos-per-key')).toBeNull()

    click($('[data-test=qos-advanced-toggle]'))
    await waitFor(() => !!$('#qos-per-key') && !!$('#qos-isl'))

    setInput($<HTMLInputElement>('#qos-name')!, '智能体规划')
    setInput($<HTMLInputElement>('#qos-code')!, 'agent-plan')
    setInput($<HTMLInputElement>('#qos-min-pct')!, '10')
    setInput($<HTMLInputElement>('#qos-max-pct')!, '50')

    click($('[data-test=qos-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/qos/queues').length === 1)
    expect(cap.where('POST', '/gatex/admin/qos/queues')[0].body).toMatchObject({
      code: 'agent-plan',
      name: '智能体规划',
      template_id: 2,
      min_pct: 10,
      max_pct: 50
    })
    await waitFor(() => codes().includes('agent-plan'))
    await waitFor(() => rowOf('default').querySelector('[data-test=qos-row-quota]')!.textContent!.includes('45%'))
  })

  it('opens edit drawer from queue inline edit button, toggles status and deletes a custom queue', async () => {
    await mount()
    click(rowAction('batch', 'edit'))
    await waitFor(() => !!$('#qos-name'))
    expect($<HTMLInputElement>('#qos-code')!.value).toBe('batch')
    // Batch has per_key_max=6, so advanced settings auto-expand on edit.
    expect($('#qos-per-key')).not.toBeNull()
    click(btn('取消', $('.drawer-panel')!))
    await waitFor(() => !$('#qos-name'))

    click(rowOf('batch').querySelector('[data-test=qos-enabled]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/qos/queues/3/status').length === 1)
    expect(cap.where('PATCH', '/gatex/admin/qos/queues/3/status')[0].body).toEqual({ enabled: false })

    click(rowAction('batch', 'delete'))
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

  it('manages VIP users and keys on the VIP tab', async () => {
    await mount()
    click($('[data-test=qos-tabs] [data-value=vips]'))
    await waitFor(() => !!$('[data-test=vip-users-table]') && $('[data-test=vip-users-table]')!.textContent!.includes('alice@gatex.dev'))
    expect($('[data-test=vip-keys-table]')!.textContent).toContain('生产环境 1')

    click($('[data-test=vip-revoke-user]'))
    await waitFor(() => cap.where('PATCH', '/vip').length === 1)
    expect(cap.where('PATCH', '/vip')[0].body).toEqual({ is_vip: false })

    click($('[data-test=vip-revoke-key]'))
    await waitFor(() => cap.where('PUT', '/api-keys/').length === 1)
    expect(cap.where('PUT', '/api-keys/')[0].body).toEqual({ is_vip: false })
  })

  it('renders templates, rule cards, and creates a custom template on the Templates tab', async () => {
    await mount()
    click($('[data-test=qos-tabs] [data-value=templates]'))
    await waitFor(() => $$('[data-test=qos-templates-table] tbody tr').filter((r) => r.querySelector('td')).length === 4)
    expect($$('[data-test=qos-rules-cards] article')).toHaveLength(3)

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
})
