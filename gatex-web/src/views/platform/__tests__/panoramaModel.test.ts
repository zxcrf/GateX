import { describe, expect, it } from 'vitest'
import type { CatalogListItem, CatalogSource } from '@/api/catalog'
import type { ProviderItem } from '@/api/providers'
import type { QoSModelMetrics, QoSQueue, QoSQueueMetrics } from '@/api/qos'
import { buildPanoramaData, computePanoramaFocus, resolveQueueRejectionBreakdown } from '../qos/panoramaModel'

const qItem = (id: number, code: string, name: string, priority: number, isDefault = false): QoSQueue => ({
  id,
  code,
  name,
  description: '',
  template_id: null,
  priority,
  max_wait_seconds: 10,
  overflow_mode: 'fallback',
  min_pct: isDefault ? 60 : 40,
  max_pct: isDefault ? 100 : 80,
  hard_reserve: !isDefault,
  per_key_max: 0,
  routing_policy_id: null,
  profile_isl: 1000,
  profile_osl: 500,
  profile_cache_hit_pct: 10,
  enabled: true,
  is_default: isDefault,
  bound_key_count: 2,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z'
})

const qMetric = (queue_id: number, queue_code: string, queue_name: string, patch: Partial<QoSQueueMetrics> = {}): QoSQueueMetrics => ({
  queue_id,
  queue_code,
  queue_name,
  priority: 1,
  is_default: false,
  min_pct: 40,
  max_pct: 80,
  min_slots: 2,
  max_slots: 4,
  hard_reserve: false,
  inflight: 0,
  waiting: 0,
  admitted_total: 0,
  enqueued_total: 0,
  timeout_total: 0,
  overflow_total: 0,
  queue_full_total: 0,
  rejected_total: 0,
  shadow_total: 0,
  shadow_would_block_total: 0,
  shadow_would_block_rate: 0,
  wait_p50_ms: 0,
  wait_p95_ms: 0,
  ...patch
})

const catSource = (account_id: number, account_name: string, concurrency: number, patch: Partial<CatalogSource> = {}): CatalogSource => ({
  account_id,
  account_name,
  account_platform: 'openai',
  account_status: 'active',
  upstream_model: 'model-up',
  enabled: true,
  source_role: 'primary',
  fallback_priority: 0,
  concurrency,
  health: 'healthy',
  ...patch
})

const catModel = (id: number, code: string, sources: CatalogSource[], fallbackIds: number[] = []): CatalogListItem => ({
  kind: 'standard',
  id,
  code,
  aliases: [],
  platform: 'openai',
  status: 'published',
  access: 'all',
  row_version: 1,
  last_publish_error: '',
  code_locked: true,
  pending_draft: false,
  grant_count: 0,
  pending_action: '',
  published_at: '2026-12-01T00:00:00Z',
  capped_cm: 0,
  qos_mode: 'inherit',
  qos_override_enabled: false,
  fallback_models: fallbackIds.map((fid, idx) => ({
    model_id: fid,
    code: `model-${fid}`,
    display_name: `Model ${fid}`,
    platform: 'openai',
    status: 'published',
    priority: idx
  })),
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  version: {
    id: id * 10,
    version_no: 1,
    display_name: code,
    vendor: 'OpenAI',
    model_type: 'chat',
    context_window: 128000,
    description: '',
    billing_mode: 'token',
    prices: {},
    frozen: true,
    updated_at: '2026-12-01T00:00:00Z',
    sources
  }
})

const provider = (id: number, name: string, concurrency: number, current_concurrency: number): ProviderItem => ({
  id,
  name,
  notes: null,
  platform: 'openai',
  type: 'apikey',
  concurrency,
  current_concurrency,
  priority: 1,
  status: 'active',
  error_message: null,
  last_used_at: null,
  schedulable: true,
  rate_limit_reset_at: null,
  overload_until: null,
  temp_unschedulable_until: null,
  temp_unschedulable_reason: null,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  provider: {
    kind: 'vendor',
    vendor: 'openai',
    vendor_name: 'OpenAI',
    metrics_url: '',
    region: 'internal',
    performance_tier: 'fast',
    ttft_p99_threshold_ms: 3000,
    max_data_level: 0,
    models: [],
    needs_recovery: false,
    version: 'v1',
    openai_protocol: 'chat_completions',
    published_codes: {}
  }
})

describe('panoramaModel', () => {
  it('deduplicates shared upstream physical capacity and avoids double-counting timeout/queue_full rejections', () => {
    const queues = [qItem(2, 'rt', '实时队列', 1), qItem(1, 'default', '默认队列', 3, true)]
    const metrics: QoSModelMetrics[] = [
      {
        model_id: 10,
        model_code: 'model-10',
        effective_cm: 6,
        raw_cm: 6,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'enforce',
        qos_override_enabled: false,
        inflight_total: 5,
        waiting_total: 2,
        cm_changes_total: 1,
        queues: [
          // timeout_total=3 and queue_full_total=2 are ALREADY included inside rejected_total=5 by backend admitter.go
          qMetric(2, 'rt', '实时队列', { inflight: 4, waiting: 2, enqueued_total: 10, timeout_total: 3, queue_full_total: 2, rejected_total: 5, overflow_total: 4 }),
          qMetric(1, 'default', '默认队列', { inflight: 1, waiting: 0, enqueued_total: 2, timeout_total: 1, rejected_total: 1 })
        ]
      },
      {
        model_id: 20,
        model_code: 'model-20',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'enforce',
        qos_override_enabled: false,
        inflight_total: 2,
        waiting_total: 0,
        cm_changes_total: 1,
        queues: [
          qMetric(2, 'rt', '实时队列', { inflight: 2 }),
          qMetric(1, 'default', '默认队列')
        ]
      }
    ]
    const catalogModels = [
      catModel(10, 'model-10', [catSource(1, 'Node A', 6), catSource(2, 'Node B', 4, { source_role: 'fallback', fallback_priority: 1 })], [20]),
      // Both models share Node A (6) and Node B (4); Node C (0 = unlimited) is not in ProviderItem list to verify fallback synthesis.
      catModel(20, 'model-20', [catSource(1, 'Node A', 6), catSource(2, 'Node B', 4), catSource(99, 'Legacy Node C', 0)])
    ]
    const providers = [provider(1, 'Node A', 6, 5), provider(2, 'Node B', 4, 2)]

    const res = buildPanoramaData({ metrics, queues, catalogModels, providers })

    // Deduplicated physical concurrency: Node A (5/6) + Node B (2/4) + Legacy Node C (0/unlimited) -> 7 / 10 (1 unlimited)
    expect(res.summary.totalProviderCount).toBe(3)
    expect(res.summary.physicalInflight).toBe(7)
    expect(res.summary.physicalCapacity).toBe(10)
    expect(res.summary.unlimitedProviderCount).toBe(1)

    // Non-double-counted rejections: 5 + 1 = 6 (NOT 6 + 4 + 2 = 12!)
    expect(res.summary.enqueuedTotal).toBe(12)
    expect(res.summary.overflowTotal).toBe(4)
    expect(res.summary.timeoutTotal).toBe(4)
    expect(res.summary.queueFullTotal).toBe(2)
    expect(res.summary.rejectedTotal).toBe(6)

    // Shared model counts on deduplicated providers
    const nodeA = res.providers.find((p) => p.account_id === 1)!
    expect(nodeA.sharedModelCount).toBe(2)
    expect(nodeA.primaryModels).toHaveLength(2)

    // Focus graph tests: model focus includes cross-model fallback target 20; provider focus reverse-highlights models 10 & 20.
    const modelFocus = computePanoramaFocus({ type: 'model', id: 10 }, res.queues, res.models)!
    expect(modelFocus.modelIds.has(20)).toBe(true)
    expect(modelFocus.providerIds.has(1)).toBe(true)
    expect(modelFocus.providerIds.has(2)).toBe(true)

    const provFocus = computePanoramaFocus({ type: 'provider', id: 1 }, res.queues, res.models)!
    expect(provFocus.modelIds.has(10)).toBe(true)
    expect(provFocus.modelIds.has(20)).toBe(true)
    expect(provFocus.queueIds.has(2)).toBe(true)
  })

  it('sorts enabled queues strictly by priority ASC (P1 -> P2 -> P3 default -> P4)', () => {
    const queues = [
      qItem(1, 'default', '默认队列', 3, true),
      qItem(4, 'batch', '离线批处理队列', 4, false),
      qItem(2, 'rt', '实时客服队列', 1, false),
      qItem(3, 'agent', '研发智能体队列', 2, false)
    ]
    const res = buildPanoramaData({ metrics: [], queues, catalogModels: [], providers: [] })
    expect(res.queues.map((q) => [q.queue.priority, q.queue.code])).toEqual([
      [1, 'rt'],
      [2, 'agent'],
      [3, 'default'],
      [4, 'batch']
    ])
  })

  it('computes off-mode loadRatio and isHot from primary providers and sorts busier off models first', () => {
    const queues = [qItem(1, 'default', '默认队列', 3, true)]
    const metrics: QoSModelMetrics[] = [
      {
        model_id: 1,
        model_code: 'idle-off',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'off',
        qos_override_enabled: false,
        inflight_total: 0,
        waiting_total: 0,
        cm_changes_total: 0,
        queues: []
      },
      {
        model_id: 2,
        model_code: 'warm-off',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'off',
        qos_override_enabled: false,
        inflight_total: 0,
        waiting_total: 0,
        cm_changes_total: 0,
        queues: []
      },
      {
        model_id: 3,
        model_code: 'hot-off',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'off',
        qos_override_enabled: false,
        inflight_total: 0,
        waiting_total: 0,
        cm_changes_total: 0,
        queues: []
      }
    ]
    const catalogModels = [
      catModel(1, 'idle-off', [catSource(1, 'Prov Idle', 10)]),
      catModel(2, 'warm-off', [catSource(2, 'Prov Warm', 10)]),
      catModel(3, 'hot-off', [catSource(3, 'Prov Hot', 10)])
    ]
    const providers = [
      provider(1, 'Prov Idle', 10, 0),
      provider(2, 'Prov Warm', 10, 5),
      provider(3, 'Prov Hot', 10, 8)
    ]

    const res = buildPanoramaData({ metrics, queues, catalogModels, providers })
    expect(res.models.map((m) => m.model_code)).toEqual(['hot-off', 'warm-off', 'idle-off'])

    const hot = res.models.find((m) => m.model_code === 'hot-off')!
    const warm = res.models.find((m) => m.model_code === 'warm-off')!
    const idle = res.models.find((m) => m.model_code === 'idle-off')!

    expect(hot.loadRatio).toBeCloseTo(0.8)
    expect(hot.isHot).toBe(true)
    expect(warm.loadRatio).toBeCloseTo(0.5)
    expect(warm.isHot).toBe(false)
    expect(idle.loadRatio).toBe(0)
    expect(idle.isHot).toBe(false)
    expect(res.summary.hotModelCount).toBe(1)
  })

  it('resolves explicit and legacy rejection breakdowns and sorts queue activeModels by inflight DESC', () => {
    // Explicit breakdown fields (timeout_total=5 includes 2 overflows + 3 timeout rejections).
    const explicit = resolveQueueRejectionBreakdown(
      qMetric(1, 'rt', '实时队列', {
        timeout_total: 5,
        overflow_total: 2,
        queue_full_total: 2,
        rejected_total: 10,
        timeout_rejected_total: 3,
        busy_rejected_total: 4,
        no_capacity_rejected_total: 1
      })
    )
    expect(explicit).toEqual({
      timeoutRejected: 3,
      queueFull: 2,
      busyRejected: 4,
      noCapacityRejected: 1
    })

    // Legacy fallback when new breakdown fields are absent.
    const legacy = resolveQueueRejectionBreakdown(
      qMetric(2, 'default', '默认队列', {
        timeout_total: 2,
        queue_full_total: 1,
        rejected_total: 7
      })
    )
    expect(legacy).toEqual({
      timeoutRejected: 2,
      queueFull: 1,
      busyRejected: 4,
      noCapacityRejected: 0
    })

    const queues = [qItem(2, 'rt', '实时队列', 1), qItem(1, 'default', '默认队列', 3, true)]
    const metrics: QoSModelMetrics[] = [
      {
        model_id: 10,
        model_code: 'model-alpha',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'enforce',
        qos_override_enabled: false,
        inflight_total: 3,
        waiting_total: 0,
        cm_changes_total: 0,
        queues: [
          qMetric(2, 'rt', '实时队列', {
            inflight: 3,
            timeout_total: 5,
            queue_full_total: 2,
            rejected_total: 10,
            timeout_rejected_total: 3,
            busy_rejected_total: 4,
            no_capacity_rejected_total: 1
          }),
          qMetric(1, 'default', '默认队列')
        ]
      },
      {
        model_id: 20,
        model_code: 'model-beta',
        effective_cm: 10,
        raw_cm: 10,
        passthrough: false,
        debounce_pending: false,
        effective_mode: 'enforce',
        qos_override_enabled: false,
        inflight_total: 8,
        waiting_total: 1,
        cm_changes_total: 0,
        queues: [
          qMetric(2, 'rt', '实时队列', {
            inflight: 8,
            waiting: 1,
            busy_rejected_total: 2,
            rejected_total: 2
          }),
          qMetric(1, 'default', '默认队列')
        ]
      }
    ]
    const res = buildPanoramaData({ metrics, queues, catalogModels: [], providers: [] })
    expect(res.summary.timeoutRejectedTotal).toBe(3)
    expect(res.summary.queueFullTotal).toBe(2)
    expect(res.summary.busyRejectedTotal).toBe(6)
    expect(res.summary.noCapacityRejectedTotal).toBe(1)

    const rtQueue = res.queues.find((q) => q.queue.id === 2)!
    expect(rtQueue.activeModels.map((x) => [x.model_code, x.inflight])).toEqual([
      ['model-beta', 8],
      ['model-alpha', 3]
    ])
  })
})
