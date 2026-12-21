import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { resetAutoRouterData, setMockAutoRouterShadowSamples } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, getAutoRouterShadowStats, putAutoRouterConfig } from '@/api/autoRouter'
import AutoRouterView from '../AutoRouterView.vue'
import { $, $$, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

/** The mock API always answers `instance_memory`; the drawer's scope label is driven by this override. */
const shadowScope = vi.hoisted(() => ({ value: 'instance_memory' as string }))

vi.mock('@/api/autoRouter', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/autoRouter')>()
  return {
    ...actual,
    getAutoRouterShadowStats: async (...args: Parameters<typeof actual.getAutoRouterShadowStats>) => ({
      ...(await actual.getAutoRouterShadowStats(...args)),
      scope: shadowScope.value
    })
  }
})

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const text = (sel: string) => $(sel)?.textContent?.trim() ?? ''
const toasts = () => useToast().toasts.value

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(AutoRouterView, '/platform/auto-router', 'admin@gatex.dev', 0, '/platform/auto-router', setup)
  await waitFor(() => !!$('[data-test=ar-status]'))
  await flushPromises()
  return r
}

async function openShadowDrawer() {
  click($('[data-test=ar-shadow-observe-open]'))
  await waitFor(() => !!$('[data-test=ar-shadow-observe-drawer]'))
  await waitFor(() => !!$('[data-test=ar-shadow-data]') || !!$('[data-test=ar-shadow-empty]') || !!$('[data-test=ar-shadow-error]'))
  await flushPromises()
}

beforeEach(() => {
  useToast().clear()
  resetAutoRouterData()
  shadowScope.value = 'instance_memory'
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('AutoRouter shadow observation', () => {
  it('shows the header entry with the sample count once the page has data', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=ar-shadow-observe-open]'))
    expect(text('[data-test=ar-shadow-observe-open]')).toContain('影子观察')
    expect(text('[data-test=ar-shadow-observe-open]')).toContain('4')
  })

  it('hides the header entry when nothing is observed and no entry is in shadow', async () => {
    await mount(async () => {
      setMockAutoRouterShadowSamples([])
    })
    await flushPromises()
    expect($('[data-test=ar-shadow-observe-open]')).toBeNull()
  })

  it('shows it while an entry is in local shadow even without samples', async () => {
    await mount(async () => {
      setMockAutoRouterShadowSamples([])
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:eco' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await flushPromises()
    expect($('[data-test=ar-shadow-observe-open]')).not.toBeNull()
  })

  it('renders the drawer KPIs, tier distribution, models and recent samples', async () => {
    await mount()
    await openShadowDrawer()

    expect(text('[data-test=ar-shadow-subtitle]')).toContain('真实业务流量的影子判定结果')
    expect(text('[data-test=ar-shadow-subtitle]')).toContain('手动模拟不计入')
    expect(text('[data-test=ar-shadow-started-at]')).toContain('统计起始')

    expect(text('[data-test=ar-shadow-kpi-total]')).toContain('4')
    expect(text('[data-test=ar-shadow-kpi-total]')).toContain('缓冲 4 / 500')
    expect(text('[data-test=ar-shadow-kpi-latency]')).toContain('ms')
    expect(text('[data-test=ar-shadow-kpi-degraded]')).toContain('1 次')
    expect(text('[data-test=ar-shadow-kpi-degraded]')).toContain('降级率 25%')
    expect(text('[data-test=ar-shadow-kpi-last-seen]')).not.toBe('')

    const tiers = $$('[data-test=ar-shadow-tier-row]').map((e) => e.textContent)
    expect(tiers[0]).toContain('经济档')
    expect(tiers[0]).toContain('2 条（50%）')
    expect(tiers[1]).toContain('均衡档')
    expect(tiers[1]).toContain('1 条（25%）')

    expect(text('[data-test=ar-shadow-suggested]')).toContain('claude-sonnet-4')
    expect(text('[data-test=ar-shadow-fallback]')).toContain('gpt-4o')
    expect($$('[data-test=ar-shadow-sample-row]')).toHaveLength(4)

    // The reasons are Chinese, never raw internal codes.
    const rows = text('[data-test=ar-shadow-recent]')
    expect(rows).toContain('启发式规则（中等长度文本）')
    expect(rows).toContain('分类服务超时，已回退到启发式规则')
    expect(rows).not.toContain('heuristic:')
    expect(rows).not.toContain('classifier_timeout')
  })

  it('shows the empty state that explains only real traffic is recorded', async () => {
    await mount(async () => {
      setMockAutoRouterShadowSamples([])
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:eco' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await flushPromises()
    await openShadowDrawer()
    expect(text('[data-test=ar-shadow-empty]')).toContain('还没有影子观察样本')
    expect(text('[data-test=ar-shadow-empty]')).toContain('手动模拟不计入')
    expect($('[data-test=ar-shadow-data]')).toBeNull()
  })

  it('filters the recent samples by tier and by degradation', async () => {
    await mount()
    await openShadowDrawer()
    expect($$('[data-test=ar-shadow-sample-row]')).toHaveLength(4)

    click(document.getElementById('ar-shadow-tier-filter'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.trim() === '经济档'))
    await flushPromises()
    expect($$('[data-test=ar-shadow-sample-row]')).toHaveLength(2)

    click(document.getElementById('ar-shadow-tier-filter'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.trim() === '全部档位'))
    await flushPromises()
    click($('[data-test=ar-shadow-only-degraded]'))
    await flushPromises()
    expect($$('[data-test=ar-shadow-sample-row]')).toHaveLength(1)
  })

  it('switches the profile filter and asks the API for that profile', async () => {
    await mount()
    await openShadowDrawer()
    expect(cap.where('GET', '/auto-router/shadow-stats').length).toBeGreaterThan(0)

    click(document.getElementById('ar-shadow-profile'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.includes('auto:eco')))
    await flushPromises()

    const calls = cap.where('GET', '/auto-router/shadow-stats')
    expect(calls[calls.length - 1].params).toMatchObject({ profile: 'auto:eco', limit: 50 })
    await waitFor(() => $$('[data-test=ar-shadow-sample-row]').length === 1)
    expect(text('[data-test=ar-shadow-kpi-total]')).toContain('1')
  })

  it('confirms before resetting samples and then shows the empty state', async () => {
    await mount()
    await openShadowDrawer()

    click($('[data-test=ar-shadow-reset]'))
    await waitFor(() => !!document.querySelector('.gx-modal, [role=dialog]'))
    const confirm = [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === '清空')
    expect(confirm).toBeTruthy()
    click(confirm)
    await waitFor(() => toasts().some((x) => x.message.includes('影子观察样本已清空')))
    expect(cap.where('POST', '/auto-router/shadow-stats/reset')).toHaveLength(1)
    await waitFor(() => !!$('[data-test=ar-shadow-empty]'))
  })

  it('opens the focused entry rule drawer from 去调整规则', async () => {
    await mount()
    await openShadowDrawer()

    click(document.getElementById('ar-shadow-profile'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.includes('auto:eco')))
    await flushPromises()

    click($('[data-test=ar-shadow-adjust-rules]'))
    await waitFor(() => !!$('[data-test=ar-profile-form]'))
    expect($('[data-test=ar-shadow-observe-drawer]')).toBeNull()
    expect(($('[data-test=ar-form-model-name]') as HTMLInputElement).value).toBe('auto:eco')
  })

  it('focuses the first shadow entry from 去调整规则 when nothing is filtered', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:balanced' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await openShadowDrawer()
    click($('[data-test=ar-shadow-adjust-rules]'))
    await flushPromises()
    expect($('[data-test=ar-shadow-observe-drawer]')).toBeNull()
    const focused = $$('[data-test=ar-profile-row]').find((r) => r.getAttribute('data-focused') === 'true')!
    expect(focused.querySelector('[data-test=ar-profile-id]')?.textContent).toBe('auto:balanced')
  })

  it('switches the filtered shadow entry to active from the drawer', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:eco' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await flushPromises()
    await openShadowDrawer()

    click(document.getElementById('ar-shadow-profile'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.includes('auto:eco')))
    await flushPromises()

    expect($('[data-test=ar-shadow-observe-switch-active]')).not.toBeNull()
    click($('[data-test=ar-shadow-observe-switch-active]'))
    await flushPromises()
    const row = $$('[data-test=ar-profile-row]').find((r) => r.querySelector('[data-test=ar-profile-id]')?.textContent === 'auto:eco')!
    expect(row.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('正式分流')
  })

  it('hides 转正式 when the drawer shows the global scope without a global shadow', async () => {
    await mount()
    await openShadowDrawer()
    expect($('[data-test=ar-shadow-observe-switch-active]')).toBeNull()
  })

  it('shows 转正式 for the global scope under a global shadow and flips the master switch', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    // 全局兜底已改为有序列表：选择器是 picker 内部的下拉。
    click(document.getElementById('ar-global-shadow-add'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent?.includes('GPT-4o')))
    await flushPromises()

    await openShadowDrawer()
    expect($('[data-test=ar-shadow-observe-switch-active]')).not.toBeNull()
    click($('[data-test=ar-shadow-observe-switch-active]'))
    await flushPromises()
    expect($('[data-test=ar-mode-active]')?.getAttribute('aria-checked')).toBe('true')
  })

  it('shows the compact summary in the orange shadow card and opens the drawer prefilled', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        mode: 'shadow' as const,
        shadow_fallback_models: ['gpt-4o'],
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:eco' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await flushPromises()

    const row = $$('[data-test=ar-profile-row]').find(
      (r) => r.querySelector('[data-test=ar-profile-id]')?.textContent === 'auto:eco'
    )!
    click(row)
    await flushPromises()
    expect($('[data-test=ar-shadow-observe-summary]')).not.toBeNull()
    expect(text('[data-test=ar-shadow-observe-summary-text]')).toContain('已观察 1 条')
    expect(text('[data-test=ar-shadow-observe-summary-text]')).toContain('经济档 100%')

    click($('[data-test=ar-shadow-summary-open]'))
    await waitFor(() => !!$('[data-test=ar-shadow-observe-drawer]'))
    await flushPromises()
    const calls = cap.where('GET', '/auto-router/shadow-stats')
    expect(calls[calls.length - 1].params).toMatchObject({ profile: 'auto:eco' })
  })

  it('surfaces a load failure with a retry action', async () => {
    await mount()
    const { setMockFault } = await import('@/api/mock')
    setMockFault({ method: 'GET', path: '/gatex/admin/auto-router/shadow-stats', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=ar-shadow-observe-open]'))
    await waitFor(() => !!$('[data-test=ar-shadow-error]'))
    expect(text('[data-test=ar-shadow-error]')).toContain('影子观察数据加载失败')
    click($('[data-test=ar-shadow-error] button'))
    await waitFor(() => !!$('[data-test=ar-shadow-data]'))
  })

  it('keeps the stats helper safe on empty answers', async () => {
    const stats = await getAutoRouterShadowStats()
    expect(stats.capacity).toBe(500)
    expect(stats.recent.length).toBeGreaterThan(0)
  })

  it('labels the sample scope from the backend and switches the explanation with it', async () => {
    await mount()
    await openShadowDrawer()
    expect(text('[data-test=ar-shadow-scope]')).toBe('当前服务实例内存（降级模式）')
    expect(text('[data-test=ar-shadow-scope-hint]')).toContain('重启后清零')
    // 页头不再写死单实例口径，副标题保持通用。
    expect(text('[data-test=ar-shadow-subtitle]')).not.toContain('实例内存')

    shadowScope.value = 'cluster_redis'
    click($('[data-test=ar-shadow-refresh]'))
    await waitFor(() => text('[data-test=ar-shadow-scope]') === '集群共享（Redis）')
    expect(text('[data-test=ar-shadow-scope-hint]')).toContain('多副本')
  })
})
