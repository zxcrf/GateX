import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockRoutingPolicyRefs } from '@/api/mock/routingPoliciesData'
import RoutingPoliciesView from '../RoutingPoliciesView.vue'
import { $, $$, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=routing-policies-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (code: string) => rows().find((r) => r.querySelector('[data-test=rp-row-code]')?.textContent?.trim() === code)!
const codes = () => rows().map((r) => r.querySelector('[data-test=rp-row-code]')!.textContent!.trim())
const toasts = () => useToast().toasts.value
const rowMenu = (code: string, label: string) => menuItem(rowOf(code).querySelector('[data-test=row-more]')!, label)

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(RoutingPoliciesView, '/platform/routing-policies', 'admin@gatex.dev', 0, '/platform/routing-policies', setup)
  await waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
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

describe('RoutingPoliciesView', () => {
  it('lists the 4 built-in templates with default, builtin markers, and plain-language badges', async () => {
    await mount()
    expect(codes()).toEqual(['default-affinity', 'fast-ttft', 'throughput-tpot', 'smooth-weight'])
    expect(rowOf('default-affinity').querySelector('[data-test=rp-default-tag]')?.textContent?.trim()).toBe('默认')
    expect(rowOf('default-affinity').querySelector('[data-test=rp-builtin-tag]')?.textContent?.trim()).toBe('内置')
    expect(rowOf('fast-ttft').querySelector('[data-test=rp-row-protections]')?.textContent).toContain('慢响应溢出')
    expect(rowOf('fast-ttft').querySelector('[data-test=rp-row-protections]')?.textContent).toContain('故障兜底')
    // Default policy status toggle is disabled.
    expect((rowOf('default-affinity').querySelector('[data-test=rp-enabled]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('filters policies by name/code keyword after pressing search and resets to the full list', async () => {
    await mount()
    expect(codes()).toHaveLength(4)
    const input = $('[data-test=query-filter] input') as HTMLInputElement
    setInput(input, 'fast')
    await flushPromises()
    // Typing alone keeps the draft; the search button applies it.
    expect(codes()).toHaveLength(4)
    click($('[data-test=qf-search]'))
    await flushPromises()
    expect(codes()).toEqual(['fast-ttft'])
    setInput(input, 'ttft')
    click($('[data-test=qf-search]'))
    await flushPromises()
    expect(codes()).toEqual(['fast-ttft'])
    click($('[data-test=qf-reset]'))
    await flushPromises()
    expect(codes()).toHaveLength(4)
    expect(input.value).toBe('')
  })

  it('validates and creates a custom policy with top isolation, VIP filter actions, folded params & fallback', async () => {
    await mount()
    click($('[data-test=rp-create]'))
    await waitFor(() => !!$('#rp-name'))

    // Invalid empty submit does not send POST.
    click($('[data-test=rp-save]'))
    await flushPromises()
    expect(cap.where('POST', '/gatex/admin/routing-policies')).toHaveLength(0)

    // Initial create defaults: top isolation collapsed, VIP fast-tier collapsed, fallback collapsed.
    expect($('[data-test=rp-sensitive-desc]')).toBeNull()
    expect($('[data-test=rp-vip-section]')).not.toBeNull()
    expect($('[data-test=rp-vip-desc]')).toBeNull()
    expect($('[data-test=rp-vip-action]')).toBeNull()
    expect($('[data-test=rp-fallback-panel]')).toBeNull()
    expect($('[data-test=rp-isolation-note]')).toBeNull()

    setInput($<HTMLInputElement>('#rp-name')!, '低延迟对话策略')
    setInput($<HTMLInputElement>('#rp-code')!, 'chat-low-latency')

    // Enable top internal isolation -> expands isolation description and immediately reveals isolation note even while fallback is collapsed.
    click($('[data-test=rp-sensitive-hard]'))
    await waitFor(() => !!$('[data-test=rp-sensitive-desc]') && !!$('[data-test=rp-isolation-note]'))

    // Enable VIP fast-tier filter -> expands linked description and action selector, switch prefer_only -> hard_filter.
    click($('[data-test=rp-vip-fast]'))
    await waitFor(() => !!$('[data-test=rp-vip-desc]') && !!$('[data-test=rp-vip-action]'))
    expect($('[data-test=rp-vip-desc]')?.textContent).toContain('资源队列')
    expect($('[data-test=rp-vip-effect]')?.textContent).toContain('优先使用高速供应商')
    click($('[data-test=rp-vip-action] [data-value=hard_filter]'))
    await waitFor(() => $('[data-test=rp-vip-effect]')?.textContent?.includes('直接排除') === true)

    // Select TTFT mode, expand params section, customize values.
    click($('[data-test=rp-mode-ttft]'))
    await waitFor(() => !!$('[data-test=rp-params-toggle]'))
    expect($('[data-test=rp-params-panel]')).toBeNull()
    click($('[data-test=rp-params-toggle]'))
    await waitFor(() => !!$('#rp-tie-epsilon'))
    setInput($<HTMLInputElement>('#rp-tie-epsilon')!, '0.2')
    setInput($<HTMLInputElement>('#rp-stale-probe')!, '180')

    // Expand fallback section and toggle slow-response overflow.
    click($('[data-test=rp-fallback-toggle]'))
    await waitFor(() => !!$('[data-test=rp-fallback-panel]'))
    click($('[data-test=rp-ttft-p99]'))
    await waitFor(() => $('[data-test=rp-fallback-count]')?.textContent?.includes('2') === true)

    click($('[data-test=rp-save]'))

    await waitFor(() => cap.where('POST', '/gatex/admin/routing-policies').length === 1)
    expect(cap.where('POST', '/gatex/admin/routing-policies')[0].body).toMatchObject({
      code: 'chat-low-latency',
      name: '低延迟对话策略',
      selection_mode: 'ttft',
      vip_fast_tier_enabled: true,
      ttft_p99_fallback_enabled: true,
      model_fallback_enabled: true,
      sensitive_hard_filter_enabled: true,
      strategy_params: {
        tie_epsilon_ratio: 0.2,
        stale_probe_sec: 180,
        vip_fast_tier_action: 'hard_filter',
        vip_cross_priority: false
      }
    })
    await waitFor(() => codes().includes('chat-low-latency'))
    const badges = rowOf('chat-low-latency').querySelector('[data-test=rp-row-protections]')?.textContent ?? ''
    expect(badges).toContain('内网隔离')
    expect(badges).toContain('VIP 高速严格')
    expect(badges).toContain('慢响应溢出')
    expect(badges).toContain('故障兜底')

    // Re-opening for edit auto-expands custom algorithm params, while resetting fallback panel back to collapsed.
    click(rowOf('chat-low-latency').querySelector('[data-test=rp-open]'))
    await waitFor(() => !!$('[data-test=rp-params-panel]'))
    expect($('[data-test=rp-fallback-panel]')).toBeNull()
    expect($('[data-test=rp-isolation-note]')).not.toBeNull()
    click($('[data-test=rp-cancel]'))
    await waitFor(() => !$('#rp-code'))

    // Edit built-in template: code field is disabled.
    click(rowOf('smooth-weight').querySelector('[data-test=rp-open]'))
    await waitFor(() => !!$('#rp-code'))
    expect(($('#rp-code') as HTMLInputElement).disabled).toBe(true)
    setInput($<HTMLInputElement>('#rp-name')!, '平滑权重分配（更新）')
    click($('[data-test=rp-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/routing-policies/4').length === 1)
    await waitFor(() => rowOf('smooth-weight').querySelector('[data-test=rp-open]')?.textContent?.trim() === '平滑权重分配（更新）')
  })

  it('creates policy with VIP fast-tier off by default, sets default policy, and deletes an unreferenced custom policy', async () => {
    await mount()
    click($('[data-test=rp-create]'))
    await waitFor(() => !!$('#rp-name'))
    setInput($<HTMLInputElement>('#rp-name')!, '临时策略')
    setInput($<HTMLInputElement>('#rp-code')!, 'temp-policy')
    click($('[data-test=rp-mode-weight]'))
    await waitFor(() => !!$('[data-test=rp-params-toggle]'))
    click($('[data-test=rp-params-toggle]'))
    await waitFor(() => !!$('#rp-weight-tol'))
    setInput($<HTMLInputElement>('#rp-weight-tol')!, '25')
    click($('[data-test=rp-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/routing-policies').length === 1)
    expect(cap.where('POST', '/gatex/admin/routing-policies')[0].body).toMatchObject({
      code: 'temp-policy',
      vip_fast_tier_enabled: false
    })
    await waitFor(() => codes().includes('temp-policy'))

    click(await rowMenu('temp-policy', '设为默认'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/routing-policies/101/default').length === 1)
    await waitFor(() => !!rowOf('temp-policy').querySelector('[data-test=rp-default-tag]'))

    // Move default back to default-affinity so temp-policy can be deleted.
    click(await rowMenu('default-affinity', '设为默认'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !!rowOf('default-affinity').querySelector('[data-test=rp-default-tag]'))

    click(await rowMenu('temp-policy', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('DELETE', '/gatex/admin/routing-policies/101').length === 1)
    await waitFor(() => !codes().includes('temp-policy'))
  })

  it('shows refs and refuses disabling a referenced policy with 409 GATEX_ROUTING_POLICY_IN_USE', async () => {
    await mount(async () => {
      setMockRoutingPolicyRefs(2, [{ kind: 'queue', id: 10, code: 'realtime', name: '实时交互队列' }])
    })
    expect(rowOf('fast-ttft').querySelector('[data-test=rp-row-refs]')?.textContent).toContain('队列: 实时交互队列')

    const del = await rowMenu('fast-ttft', '删除')
    expect((del as HTMLButtonElement).disabled).toBe(true)

    // Toggle disabled triggers 409 GATEX_ROUTING_POLICY_IN_USE toast naming referencing queue.
    click(rowOf('fast-ttft').querySelector('[data-test=rp-enabled]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/routing-policies/2/status').length === 1)
    await waitFor(() => toasts().some((t) => t.type === 'error' && t.message.includes('实时交互队列')))
    expect(rowOf('fast-ttft').querySelector('[data-test=rp-enabled]')!.getAttribute('aria-checked')).toBe('true')
  })
})
