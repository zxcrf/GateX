import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createCatalogModel, publishCatalogModel, setCatalogFallbackModels } from '@/api/catalog'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import QoSPanoramaView from '../QoSPanoramaView.vue'
import { $, $$, answered, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

async function mount(url = '/platform/qos-queues/panorama', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(QoSPanoramaView, '/platform/qos-queues/panorama', 'admin@gatex.dev', 0, url, setup)
  await waitFor(() => $$('[data-test=panorama-kpis] .gx-card').length === 4 && !!$('[data-test=panorama-topology],[data-test=panorama-matrix]'))
  await answered()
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

describe('QoSPanoramaView', () => {
  it('renders without bottom floating bar or truncation, supports 1A focus + detail drawer, zoom, and fullscreen', async () => {
    await mount('/platform/qos-queues/panorama', async () => {
      await setCatalogFallbackModels(1, 3, [2])
    })

    const pageText = document.body.textContent ?? ''
    expect(pageText).not.toContain('北向')
    expect(pageText).not.toContain('南向')
    expect(pageText).not.toContain('业务队列')
    // No bottom sticky idle bar ("试看队列") or expand/collapse model truncation
    expect(pageText).not.toContain('试看队列')
    expect($('[data-test=panorama-off-banner]')).not.toBeNull()
    expect($('[data-test=panorama-detail]')).toBeNull()
    expect($('[data-test=panorama-expand-models]')).toBeNull()
    expect($('[data-test=panorama-expand-providers]')).toBeNull()

    const kpiTitles = $$('[data-test=panorama-kpis] [data-test=stat-title]').map((el) => el.textContent!.trim())
    expect(kpiTitles).toEqual(['上游物理并发（执行中 / 上限）', '当前排队请求', '高负载 / 排队模型', '今日切备源 / 拒载'])
    expect($$('[data-test=panorama-kpis] [data-test=stat-sub]')[3]!.textContent).toContain('今日全集群累计')
    expect($$('[data-test=panorama-kpis] [data-test=stat-sub]')[3]!.textContent).toContain('快拒/超限')

    expect($('[data-test=panorama-col-queues]')!.textContent).toContain('资源队列')
    expect($('[data-test=panorama-col-queues]')!.textContent).toContain('未接管')
    expect($('[data-test=panorama-col-queues]')!.textContent).toContain('实时在线服务')
    expect($('[data-test=panorama-col-models]')!.textContent).toContain('gpt-5')
    expect($('[data-test=panorama-model-card-1] [data-test=panorama-model-load]')!.textContent!.trim().startsWith('—')).toBe(true)
    expect($('[data-test=panorama-col-providers]')!.textContent).toContain('共享')
    expect($('[data-test=panorama-updated-at]')!.textContent).toMatch(/\d{2}:\d{2}:\d{2}/)

    // Unified header auto-refresh toggle switches cleanly between 10s 自动 and 已暂停
    expect($('[data-test=panorama-auto-refresh]')!.textContent).toContain('10s 自动')
    click($('[data-test=panorama-auto-refresh]'))
    await waitFor(() => !!$('[data-test=panorama-auto-refresh]')?.textContent?.includes('已暂停'))
    click($('[data-test=panorama-auto-refresh]'))
    await waitFor(() => !!$('[data-test=panorama-auto-refresh]')?.textContent?.includes('10s 自动'))

    // 1A: Single click pins focus without immediately opening the drawer
    click($('[data-test=panorama-queue-card-2]'))
    await waitFor(() => !!$('[data-test=panorama-focus-pill]'))
    expect($('[data-test=panorama-focus-pill]')!.textContent).toContain('实时在线服务')
    expect($('[data-test=panorama-detail]')).toBeNull()

    // Open detail drawer from focus bar -> realtime (id=2) is fail_fast so wait-depth row is hidden and copy says 不排队
    click($('[data-test=panorama-open-detail]'))
    await waitFor(() => $('[data-test=panorama-detail-title]')?.textContent?.trim() === '实时在线服务')
    expect($('[data-test=panorama-detail]')!.textContent).toContain('队列运行规则')
    expect($('[data-test=panorama-queue-wait-depth]')).toBeNull()
    expect($('[data-test=panorama-detail]')!.textContent).toContain('不排队')
    expect($('[data-test=panorama-queue-caps]')!.textContent).toContain('单用户')

    // Close drawer, check batch queue (id=3, retry_pool) shows wait-depth rule
    click($('[data-test=panorama-detail-close]'))
    await waitFor(() => !$('[data-test=panorama-detail]'))
    $('[data-test=panorama-queue-card-3]')!.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    await waitFor(() => $('[data-test=panorama-detail-title]')?.textContent?.trim() === '后台批处理')
    expect($('[data-test=panorama-queue-wait-depth]')!.textContent).toContain('排队深度')

    // Close drawer, then open model detail via double-click
    click($('[data-test=panorama-detail-close]'))
    await waitFor(() => !$('[data-test=panorama-detail]'))

    $('[data-test=panorama-model-card-1]')!.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    await waitFor(() => $('[data-test=panorama-detail-title]')?.textContent?.trim() === 'gpt-5')
    expect($('[data-test=panorama-detail]')!.textContent).toContain('上游供给与三级兜底链')
    expect($('[data-test=panorama-detail]')!.textContent).toContain('gpt-4o')
    expect($('[data-test=panorama-cross-fallback-note]')!.textContent).toContain('非阻塞')

    // Click provider inside detail or card detail button -> shows provider shared models
    click($('[data-test=panorama-detail-close]'))
    await waitFor(() => !$('[data-test=panorama-detail]'))
    const provCard = $('[data-test=panorama-provider-card-1]')!
    click(provCard.querySelector('[data-test=panorama-card-detail-btn]'))
    await waitFor(() => $('[data-test=panorama-detail-title]')?.textContent?.trim() === 'openai-main')
    expect($('[data-test=panorama-detail]')!.textContent).toContain('承载的对外模型')
    expect($('[data-test=panorama-detail]')!.textContent).toContain('gpt-5')
    click($('[data-test=panorama-detail-close]'))
    await waitFor(() => !$('[data-test=panorama-detail]'))

    // Zoom controls (+, -, reset)
    expect($('[data-test=panorama-zoom-reset]')!.textContent!.trim()).toBe('100%')
    click($('[data-test=panorama-zoom-in]'))
    await waitFor(() => $('[data-test=panorama-zoom-reset]')!.textContent!.trim() === '110%')
    click($('[data-test=panorama-zoom-out]'))
    await waitFor(() => $('[data-test=panorama-zoom-reset]')!.textContent!.trim() === '100%')
    click($('[data-test=panorama-zoom-out]'))
    await waitFor(() => $('[data-test=panorama-zoom-reset]')!.textContent!.trim() === '90%')
    click($('[data-test=panorama-zoom-reset]'))
    await waitFor(() => $('[data-test=panorama-zoom-reset]')!.textContent!.trim() === '100%')

    // Fullscreen toggle sits inside bottom-right zoom controls and supports Escape exit
    click($('[data-test=panorama-zoom-controls] [data-test=panorama-fullscreen]'))
    await waitFor(() => $('[data-test=panorama-workspace]')?.getAttribute('data-fullscreen') === 'true')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await waitFor(() => !$('[data-test=panorama-workspace]')?.hasAttribute('data-fullscreen'))
  })

  it('switches to Queue x Model matrix view, inspects in drawer, and locates back into topology', async () => {
    await mount()
    click($('[data-test=panorama-view-switch] [data-value=matrix]'))
    await waitFor(() => !!$('[data-test=panorama-matrix-table]'))

    expect($('[data-test=matrix-row-1]')!.textContent).toContain('gpt-5')
    expect($('[data-test=matrix-row-3]')!.textContent).toContain('claude-sonnet-5-5')

    setInput($<HTMLInputElement>('[data-test=panorama-search]')!, 'sonnet')
    await waitFor(() => !$('[data-test=matrix-row-1]') && !!$('[data-test=matrix-row-3]'))

    // Clicking matrix cell opens detail drawer while keeping matrix active, with Locate button
    click($('[data-test=matrix-cell-3-2]'))
    await waitFor(() => $('[data-test=panorama-detail-title]')?.textContent?.trim() === 'claude-sonnet-5-5')
    expect($('[data-test=panorama-matrix-table]')).not.toBeNull()

    click($('[data-test=panorama-detail-locate]'))
    await waitFor(() => !!$('[data-test=panorama-topology]') && !!$('[data-test=panorama-focus-pill]')?.textContent?.includes('claude-sonnet-5-5'))
  })

  it('auto-defaults to matrix view when published model count exceeds 20 and shows all models when switching to topology', async () => {
    await mount('/platform/qos-queues/panorama', async () => {
      // Seeded mock metrics already have 8 models; adding 13 more published models reaches 21 (> 20).
      for (let i = 1; i <= 13; i++) {
        const created = await createCatalogModel({
          code: `extra-scale-model-${i}`,
          platform: 'openai',
          display_name: `Extra ${i}`,
          vendor: 'OpenAI',
          model_type: 'chat',
          context_window: 128000,
          description: '',
          billing_mode: 'token',
          prices: { input_price: 0.000001, output_price: 0.000002 },
          sources: [{ account_id: 1, upstream_model: 'gpt-5', enabled: true, source_role: 'primary' }]
        })
        await publishCatalogModel(created.id, created.row_version)
      }
    })

    await waitFor(() => !!$('[data-test=panorama-matrix-table]'))
    expect($('[data-test=panorama-topology]')).toBeNull()

    // Switching manually to topology renders ALL 21 models without truncation
    click($('[data-test=panorama-view-switch] [data-value=topology]'))
    await waitFor(() => !!$('[data-test=panorama-topology]'))
    expect($('[data-test=panorama-expand-models]')).toBeNull()
    expect($$('[data-test=panorama-col-models] [data-test^=panorama-model-card-]')).toHaveLength(21)
  })

  it('derives shared-provider oversubscription warnings and badges in panoramaModel', async () => {
    const { buildPanoramaData } = await import('../qos/panoramaModel')
    const built = buildPanoramaData({
      metrics: [
        {
          model_id: 1,
          model_code: 'm-a',
          effective_cm: 8,
          raw_cm: 10,
          passthrough: false,
          debounce_pending: false,
          effective_mode: 'enforce',
          qos_override_enabled: false,
          inflight_total: 2,
          waiting_total: 0,
          cm_changes_total: 0,
          queues: [
            {
              queue_id: 2,
              queue_code: 'rt',
              queue_name: '实时',
              priority: 1,
              is_default: false,
              min_pct: 30,
              max_pct: 70,
              min_slots: 2,
              max_slots: 5,
              hard_reserve: false,
              hard_reserve_configured: true,
              inflight: 1,
              waiting: 0,
              admitted_total: 1,
              enqueued_total: 0,
              timeout_total: 0,
              overflow_total: 0,
              queue_full_total: 0,
              rejected_total: 0,
              shadow_total: 0,
              shadow_would_block_total: 0,
              shadow_would_block_rate: 0,
              wait_p50_ms: 0,
              wait_p95_ms: 0
            }
          ]
        },
        {
          model_id: 2,
          model_code: 'm-b',
          effective_cm: 6,
          raw_cm: 10,
          passthrough: false,
          debounce_pending: false,
          effective_mode: 'enforce',
          qos_override_enabled: false,
          inflight_total: 1,
          waiting_total: 0,
          cm_changes_total: 0,
          queues: []
        }
      ],
      queues: [],
      catalogModels: [
        {
          id: 1,
          code: 'm-a',
          platform: 'openai',
          kind: 'standard',
          status: 'published',
          display_name: 'm-a',
          vendor: 'OpenAI',
          model_type: 'chat',
          context_window: 128000,
          description: '',
          capped_cm: 8,
          qos_mode: 'enforce',
          qos_override_enabled: false,
          row_version: 1,
          created_at: '',
          updated_at: '',
          version: {
            id: 1,
            version: 1,
            billing_mode: 'token',
            prices: {},
            sources: [{ account_id: 9, account_name: 'shared-p', upstream_model: 'm-a', enabled: true, source_role: 'primary', fallback_priority: 0, concurrency: 10, health: 'healthy' }]
          }
        } as never,
        {
          id: 2,
          code: 'm-b',
          platform: 'openai',
          kind: 'standard',
          status: 'published',
          display_name: 'm-b',
          vendor: 'OpenAI',
          model_type: 'chat',
          context_window: 128000,
          description: '',
          capped_cm: 6,
          qos_mode: 'enforce',
          qos_override_enabled: false,
          row_version: 1,
          created_at: '',
          updated_at: '',
          version: {
            id: 2,
            version: 1,
            billing_mode: 'token',
            prices: {},
            sources: [{ account_id: 9, account_name: 'shared-p', upstream_model: 'm-b', enabled: true, source_role: 'primary', fallback_priority: 0, concurrency: 10, health: 'healthy' }]
          }
        } as never
      ],
      providers: [
        {
          id: 9,
          name: 'shared-p',
          platform: 'openai',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          current_concurrency: 3
        } as never
      ],
      statsScope: 'node_local'
    })

    expect(built.statsScope).toBe('node_local')
    expect(built.sharedProviderWarnings).toHaveLength(1)
    expect(built.sharedProviderWarnings[0]).toMatchObject({
      account_id: 9,
      provider_concurrency: 10,
      sum_effective_cm: 14
    })
    expect(built.providers[0].sharedProviderWarning?.sum_effective_cm).toBe(14)
    expect(built.models[0].sharedProviderWarnings).toHaveLength(1)
  })
})
