import {
  listCatalogModels,
  type CatalogFallbackModel,
  type CatalogListItem,
  type CatalogSource,
  type SourceHealth
} from '@/api/catalog'
import { listProviders, type ProviderItem, type ProviderRegion, type ProviderTier } from '@/api/providers'
import type {
  QoSIsolationWarning,
  QoSModelMetrics,
  QoSQueue,
  QoSQueueMetrics,
  QoSSharedProviderWarning
} from '@/api/qos'

export const AUTO_MATRIX_THRESHOLD = 20

const MAX_FETCH_PAGES = 10

export interface PanoramaModelSourceRef {
  account_id: number
  account_name: string
  upstream_model: string
  enabled: boolean
  role: 'primary' | 'fallback'
  fallback_priority: number
  concurrency: number
  health: SourceHealth
}

export interface PanoramaProviderModelLink {
  model_id: number
  model_code: string
  upstream_model: string
  role: 'primary' | 'fallback'
  fallback_priority: number
}

export interface PanoramaProvider {
  account_id: number
  name: string
  platform: string
  cap: number
  cur: number
  health: SourceHealth
  region: ProviderRegion
  tier: ProviderTier
  ttft_threshold_ms: number
  needs_recovery: boolean
  is_provider_record: boolean
  primaryModels: PanoramaProviderModelLink[]
  fallbackModels: PanoramaProviderModelLink[]
  sharedModelCount: number
  sharedProviderWarning?: QoSSharedProviderWarning
}

export interface PanoramaModel {
  model_id: number
  model_code: string
  platform: string
  effective_cm: number
  raw_cm: number
  capped_cm: number
  passthrough: boolean
  debounce_pending: boolean
  effective_mode: QoSModelMetrics['effective_mode']
  qos_override_enabled: boolean
  inflight_total: number
  waiting_total: number
  loadRatio: number
  isHot: boolean
  hasUnhealthyPrimary: boolean
  enqueuedTotal: number
  overflowTotal: number
  timeoutTotal: number
  queueFullTotal: number
  rejectedTotal: number
  timeoutRejectedTotal: number
  busyRejectedTotal: number
  noCapacityRejectedTotal: number
  queues: QoSQueueMetrics[]
  primarySources: PanoramaModelSourceRef[]
  fallbackSources: PanoramaModelSourceRef[]
  crossModelFallbacks: CatalogFallbackModel[]
  sharedProviderWarnings: QoSSharedProviderWarning[]
  isolationWarnings: QoSIsolationWarning[]
}

export interface PanoramaQueueModelUsage {
  model_id: number
  model_code: string
  inflight: number
  waiting: number
}

export interface PanoramaQueueSummary {
  queue: QoSQueue
  inflight: number
  waiting: number
  enqueuedTotal: number
  overflowTotal: number
  rejectedTotal: number
  activeModels: PanoramaQueueModelUsage[]
}

export interface PanoramaSummary {
  physicalInflight: number
  physicalCapacity: number
  unlimitedProviderCount: number
  healthyProviderCount: number
  totalProviderCount: number
  unhealthyProviderCount: number
  logicalModelCount: number
  totalInflightLogical: number
  totalWaiting: number
  hotModelCount: number
  enabledQueueCount: number
  enqueuedTotal: number
  overflowTotal: number
  timeoutTotal: number
  queueFullTotal: number
  rejectedTotal: number
  timeoutRejectedTotal: number
  busyRejectedTotal: number
  noCapacityRejectedTotal: number
}

export interface PanoramaData {
  queues: PanoramaQueueSummary[]
  models: PanoramaModel[]
  providers: PanoramaProvider[]
  summary: PanoramaSummary
  statsScope?: 'cluster_daily' | 'node_local' | string
  statsDate?: string
  sharedProviderWarnings: QoSSharedProviderWarning[]
}

export type PanoramaFocusTarget =
  | { type: 'queue'; id: number }
  | { type: 'model'; id: number }
  | { type: 'provider'; id: number }

export interface PanoramaFocusSet {
  queueIds: Set<number>
  modelIds: Set<number>
  providerIds: Set<number>
  leftEdges: Set<string>
  rightEdges: Set<string>
}

export async function fetchAllPublishedCatalogModels(signal?: AbortSignal): Promise<CatalogListItem[]> {
  const items: CatalogListItem[] = []
  let page = 1
  while (page <= MAX_FETCH_PAGES) {
    const res = await listCatalogModels({ page, page_size: 100, status: 'published', kind: 'standard' }, signal)
    const batch = (res.items ?? []).filter((x): x is CatalogListItem => x.kind !== 'alias')
    items.push(...batch)
    if (items.length >= res.total || (res.items?.length ?? 0) < 100) break
    page += 1
  }
  return items
}

export async function fetchAllProviders(signal?: AbortSignal): Promise<ProviderItem[]> {
  const items: ProviderItem[] = []
  let page = 1
  while (page <= MAX_FETCH_PAGES) {
    const res = await listProviders({ page, page_size: 100 }, signal)
    items.push(...(res.items ?? []))
    if (items.length >= res.total || (res.items?.length ?? 0) < 100) break
    page += 1
  }
  return items
}

export function resolveQueueRejectionBreakdown(qm: QoSQueueMetrics): {
  timeoutRejected: number
  queueFull: number
  busyRejected: number
  noCapacityRejected: number
} {
  if (
    typeof qm.timeout_rejected_total === 'number' ||
    typeof qm.busy_rejected_total === 'number' ||
    typeof qm.no_capacity_rejected_total === 'number'
  ) {
    return {
      timeoutRejected: qm.timeout_rejected_total ?? 0,
      queueFull: qm.queue_full_total,
      busyRejected: qm.busy_rejected_total ?? 0,
      noCapacityRejected: qm.no_capacity_rejected_total ?? 0
    }
  }
  const timeoutRejected = Math.min(qm.timeout_total, Math.max(0, qm.rejected_total - qm.queue_full_total))
  const busyRejected = Math.max(0, qm.rejected_total - qm.queue_full_total - timeoutRejected)
  return {
    timeoutRejected,
    queueFull: qm.queue_full_total,
    busyRejected,
    noCapacityRejected: 0
  }
}

function deriveProviderHealth(prov: ProviderItem | undefined, catalogHealths: SourceHealth[]): SourceHealth {
  if (prov) {
    if (prov.status === 'error' || catalogHealths.includes('error')) return 'error'
    if (prov.status === 'inactive' || catalogHealths.includes('disabled')) return 'disabled'
    if (!prov.schedulable || prov.provider?.needs_recovery || catalogHealths.includes('unschedulable')) return 'unschedulable'
    return 'healthy'
  }
  if (catalogHealths.includes('error')) return 'error'
  if (catalogHealths.includes('missing')) return 'missing'
  if (catalogHealths.includes('disabled')) return 'disabled'
  if (catalogHealths.includes('unschedulable')) return 'unschedulable'
  return 'healthy'
}

export function buildPanoramaData(input: {
  metrics: QoSModelMetrics[]
  queues: QoSQueue[]
  catalogModels: CatalogListItem[]
  providers: ProviderItem[]
  statsScope?: 'cluster_daily' | 'node_local' | string
  statsDate?: string
  sharedProviderWarnings?: QoSSharedProviderWarning[]
}): PanoramaData {
  const { metrics, queues, catalogModels, providers } = input

  const catalogById = new Map<number, CatalogListItem>()
  const catalogByCode = new Map<string, CatalogListItem>()
  for (const cm of catalogModels) {
    catalogById.set(cm.id, cm)
    catalogByCode.set(cm.code.trim().toLowerCase(), cm)
  }

  const providerById = new Map<number, ProviderItem>()
  for (const p of providers) {
    providerById.set(p.id, p)
  }

  // First pass: map models and collect referenced enabled accounts for deduplicated provider nodes.
  const sourceSeedByAccount = new Map<
    number,
    {
      sample: CatalogSource
      healths: SourceHealth[]
      primaryModels: PanoramaProviderModelLink[]
      fallbackModels: PanoramaProviderModelLink[]
      uniqueModelIds: Set<number>
    }
  >()

  const rawModels: PanoramaModel[] = metrics.map((m) => {
    const cat = catalogById.get(m.model_id) ?? catalogByCode.get(m.model_code.trim().toLowerCase())
    const sources = cat?.version?.sources ?? []

    const primarySources: PanoramaModelSourceRef[] = []
    const fallbackSources: PanoramaModelSourceRef[] = []
    let maxPrimaryProvRatio = -1

    for (const s of sources) {
      if (!s.enabled) continue
      const role: 'primary' | 'fallback' = s.source_role === 'fallback' ? 'fallback' : 'primary'
      const prov = providerById.get(s.account_id)
      const conc = prov ? prov.concurrency : (s.concurrency ?? 0)
      const health = deriveProviderHealth(prov, [s.health])
      if (role === 'primary' && prov && conc > 0) {
        const ratio = (prov.current_concurrency ?? 0) / conc
        if (ratio > maxPrimaryProvRatio) maxPrimaryProvRatio = ratio
      }

      const ref: PanoramaModelSourceRef = {
        account_id: s.account_id,
        account_name: prov?.name || s.account_name || `#${s.account_id}`,
        upstream_model: s.upstream_model,
        enabled: s.enabled,
        role,
        fallback_priority: s.fallback_priority ?? 0,
        concurrency: conc,
        health
      }
      if (role === 'fallback') fallbackSources.push(ref)
      else primarySources.push(ref)

      let entry = sourceSeedByAccount.get(s.account_id)
      if (!entry) {
        entry = {
          sample: s,
          healths: [],
          primaryModels: [],
          fallbackModels: [],
          uniqueModelIds: new Set<number>()
        }
        sourceSeedByAccount.set(s.account_id, entry)
      }
      entry.healths.push(s.health)
      entry.uniqueModelIds.add(m.model_id)
      const link: PanoramaProviderModelLink = {
        model_id: m.model_id,
        model_code: m.model_code,
        upstream_model: s.upstream_model,
        role,
        fallback_priority: s.fallback_priority ?? 0
      }
      if (role === 'fallback') entry.fallbackModels.push(link)
      else entry.primaryModels.push(link)
    }

    fallbackSources.sort((a, b) => a.fallback_priority - b.fallback_priority || a.account_id - b.account_id)
    const crossModelFallbacks = (cat?.fallback_models ?? []).slice().sort((a, b) => a.priority - b.priority)

    let enqueuedTotal = 0
    let overflowTotal = 0
    let timeoutTotal = 0
    let queueFullTotal = 0
    let rejectedTotal = 0
    let timeoutRejectedTotal = 0
    let busyRejectedTotal = 0
    let noCapacityRejectedTotal = 0
    for (const qm of m.queues ?? []) {
      enqueuedTotal += qm.enqueued_total
      overflowTotal += qm.overflow_total
      timeoutTotal += qm.timeout_total
      queueFullTotal += qm.queue_full_total
      rejectedTotal += qm.rejected_total
      const bd = resolveQueueRejectionBreakdown(qm)
      timeoutRejectedTotal += bd.timeoutRejected
      busyRejectedTotal += bd.busyRejected
      noCapacityRejectedTotal += bd.noCapacityRejected
    }

    const isOff = m.effective_mode === 'off'
    const loadRatio = isOff
      ? maxPrimaryProvRatio
      : !m.passthrough && m.effective_cm > 0
        ? m.inflight_total / m.effective_cm
        : -1
    const isHot = isOff
      ? maxPrimaryProvRatio >= 0.8
      : m.waiting_total > 0 || (!m.passthrough && m.effective_cm > 0 && m.inflight_total / m.effective_cm >= 0.8)
    const hasUnhealthyPrimary = primarySources.some((s) => s.health !== 'healthy')

    return {
      model_id: m.model_id,
      model_code: m.model_code,
      platform: cat?.platform ?? '',
      effective_cm: m.effective_cm,
      raw_cm: m.raw_cm,
      capped_cm: cat?.capped_cm ?? 0,
      passthrough: m.passthrough,
      debounce_pending: m.debounce_pending,
      effective_mode: m.effective_mode,
      qos_override_enabled: m.qos_override_enabled,
      inflight_total: m.inflight_total,
      waiting_total: m.waiting_total,
      loadRatio,
      isHot,
      hasUnhealthyPrimary,
      enqueuedTotal,
      overflowTotal,
      timeoutTotal,
      queueFullTotal,
      rejectedTotal,
      timeoutRejectedTotal,
      busyRejectedTotal,
      noCapacityRejectedTotal,
      queues: m.queues ?? [],
      primarySources,
      fallbackSources,
      crossModelFallbacks,
      sharedProviderWarnings: m.shared_provider_warnings ?? [],
      isolationWarnings: m.isolation_warnings ?? []
    }
  })

  const sortedModels = rawModels.slice().sort((a, b) => {
    if (b.waiting_total !== a.waiting_total) return b.waiting_total - a.waiting_total
    if (b.loadRatio !== a.loadRatio) return b.loadRatio - a.loadRatio
    if (Number(b.hasUnhealthyPrimary) !== Number(a.hasUnhealthyPrimary)) {
      return Number(b.hasUnhealthyPrimary) - Number(a.hasUnhealthyPrimary)
    }
    if (b.inflight_total !== a.inflight_total) return b.inflight_total - a.inflight_total
    return a.model_code.localeCompare(b.model_code)
  })

  // Build deduplicated physical upstream provider list (referenced by published models).
  const panoProviders: PanoramaProvider[] = []
  for (const [accountId, seed] of sourceSeedByAccount.entries()) {
    const prov = providerById.get(accountId)
    const health = deriveProviderHealth(prov, seed.healths)
    const cap = prov ? prov.concurrency : (seed.sample.concurrency ?? 0)
    const cur = prov?.current_concurrency ?? 0
    panoProviders.push({
      account_id: accountId,
      name: prov?.name || seed.sample.account_name || `#${accountId}`,
      platform: prov?.platform || seed.sample.account_platform || '',
      cap,
      cur,
      health,
      region: prov?.provider?.region === 'internal' ? 'internal' : 'external',
      tier: prov?.provider?.performance_tier === 'fast' ? 'fast' : 'normal',
      ttft_threshold_ms: prov?.provider?.ttft_p99_threshold_ms ?? 0,
      needs_recovery: prov?.provider?.needs_recovery ?? false,
      is_provider_record: !!prov,
      primaryModels: seed.primaryModels,
      fallbackModels: seed.fallbackModels,
      sharedModelCount: seed.uniqueModelIds.size
    })
  }

  panoProviders.sort((a, b) => {
    const ua = a.health !== 'healthy' ? 1 : 0
    const ub = b.health !== 'healthy' ? 1 : 0
    if (ub !== ua) return ub - ua
    const ra = a.cap > 0 ? a.cur / a.cap : -1
    const rb = b.cap > 0 ? b.cur / b.cap : -1
    if (rb !== ra) return rb - ra
    if (b.cur !== a.cur) return b.cur - a.cur
    if (b.sharedModelCount !== a.sharedModelCount) return b.sharedModelCount - a.sharedModelCount
    return a.name.localeCompare(b.name)
  })

  // Aggregate per-queue real-time occupancy across models.
  const queueStats = new Map<
    number,
    { inflight: number; waiting: number; enqueued: number; overflow: number; rejected: number; activeModels: PanoramaQueueModelUsage[] }
  >()
  for (const m of sortedModels) {
    for (const qm of m.queues) {
      const prev = queueStats.get(qm.queue_id) ?? {
        inflight: 0,
        waiting: 0,
        enqueued: 0,
        overflow: 0,
        rejected: 0,
        activeModels: []
      }
      prev.inflight += qm.inflight
      prev.waiting += qm.waiting
      prev.enqueued += qm.enqueued_total
      prev.overflow += qm.overflow_total
      prev.rejected += qm.rejected_total
      if (qm.inflight > 0 || qm.waiting > 0) {
        prev.activeModels.push({
          model_id: m.model_id,
          model_code: m.model_code,
          inflight: qm.inflight,
          waiting: qm.waiting
        })
      }
      queueStats.set(qm.queue_id, prev)
    }
  }

  const enabledQueues = queues
    .filter((q) => q.enabled)
    .slice()
    .sort((a, b) => a.priority - b.priority || Number(a.is_default) - Number(b.is_default) || a.id - b.id)

  const panoQueues: PanoramaQueueSummary[] = enabledQueues.map((q) => {
    const st = queueStats.get(q.id) ?? { inflight: 0, waiting: 0, enqueued: 0, overflow: 0, rejected: 0, activeModels: [] }
    const activeModels = st.activeModels
      .slice()
      .sort((a, b) => b.inflight - a.inflight || b.waiting - a.waiting || a.model_code.localeCompare(b.model_code))
    return {
      queue: q,
      inflight: st.inflight,
      waiting: st.waiting,
      enqueuedTotal: st.enqueued,
      overflowTotal: st.overflow,
      rejectedTotal: st.rejected,
      activeModels
    }
  })

  const physicalInflight = panoProviders.reduce((s, p) => s + p.cur, 0)
  const physicalCapacity = panoProviders.reduce((s, p) => s + (p.cap > 0 ? p.cap : 0), 0)
  const unlimitedProviderCount = panoProviders.filter((p) => p.health === 'healthy' && p.cap <= 0).length
  const healthyProviderCount = panoProviders.filter((p) => p.health === 'healthy').length

  const summary: PanoramaSummary = {
    physicalInflight,
    physicalCapacity,
    unlimitedProviderCount,
    healthyProviderCount,
    totalProviderCount: panoProviders.length,
    unhealthyProviderCount: panoProviders.length - healthyProviderCount,
    logicalModelCount: sortedModels.length,
    totalInflightLogical: sortedModels.reduce((s, m) => s + m.inflight_total, 0),
    totalWaiting: sortedModels.reduce((s, m) => s + m.waiting_total, 0),
    hotModelCount: sortedModels.filter((m) => m.isHot).length,
    enabledQueueCount: panoQueues.length,
    enqueuedTotal: sortedModels.reduce((s, m) => s + m.enqueuedTotal, 0),
    overflowTotal: sortedModels.reduce((s, m) => s + m.overflowTotal, 0),
    timeoutTotal: sortedModels.reduce((s, m) => s + m.timeoutTotal, 0),
    queueFullTotal: sortedModels.reduce((s, m) => s + m.queueFullTotal, 0),
    rejectedTotal: sortedModels.reduce((s, m) => s + m.rejectedTotal, 0),
    timeoutRejectedTotal: sortedModels.reduce((s, m) => s + m.timeoutRejectedTotal, 0),
    busyRejectedTotal: sortedModels.reduce((s, m) => s + m.busyRejectedTotal, 0),
    noCapacityRejectedTotal: sortedModels.reduce((s, m) => s + m.noCapacityRejectedTotal, 0)
  }

  // Resolve cluster-wide shared-provider oversubscription warnings.
  // Prefer explicit server warnings (top-level or per-model); fall back to client derivation only when omitted.
  const hasExplicitServerWarnings =
    input.sharedProviderWarnings !== undefined || metrics.some((m) => m.shared_provider_warnings !== undefined)
  const sharedWarningByAccount = new Map<number, QoSSharedProviderWarning>()
  if (hasExplicitServerWarnings) {
    for (const w of input.sharedProviderWarnings ?? []) {
      sharedWarningByAccount.set(w.account_id, w)
    }
    for (const m of sortedModels) {
      for (const w of m.sharedProviderWarnings) {
        if (!sharedWarningByAccount.has(w.account_id)) {
          sharedWarningByAccount.set(w.account_id, w)
        }
      }
    }
  } else {
    const modelById = new Map(sortedModels.map((m) => [m.model_id, m]))
    for (const p of panoProviders) {
      if (p.cap <= 0 || p.primaryModels.length < 2) continue
      const uniquePrimaryIds = Array.from(new Set(p.primaryModels.map((l) => l.model_id)))
      if (uniquePrimaryIds.length < 2) continue
      let sumEffectiveCM = 0
      let hasUnlimitedModel = false
      const refs = uniquePrimaryIds
        .map((mid) => modelById.get(mid))
        .filter((m): m is PanoramaModel => !!m)
        .map((m) => {
          if (m.passthrough) hasUnlimitedModel = true
          else sumEffectiveCM += m.effective_cm
          return {
            model_id: m.model_id,
            model_code: m.model_code,
            effective_cm: m.effective_cm,
            capped_cm: m.capped_cm,
            passthrough: m.passthrough
          }
        })
      if (hasUnlimitedModel || sumEffectiveCM > p.cap) {
        sharedWarningByAccount.set(p.account_id, {
          account_id: p.account_id,
          account_name: p.name,
          provider_concurrency: p.cap,
          sum_effective_cm: sumEffectiveCM,
          has_unlimited_model: hasUnlimitedModel,
          models: refs
        })
      }
    }
  }

  for (const p of panoProviders) {
    const w = sharedWarningByAccount.get(p.account_id)
    if (w) p.sharedProviderWarning = w
  }
  for (const m of sortedModels) {
    if (!hasExplicitServerWarnings || m.sharedProviderWarnings.length === 0) {
      const derived = m.primarySources
        .map((s) => sharedWarningByAccount.get(s.account_id))
        .filter((w): w is QoSSharedProviderWarning => !!w)
      if (derived.length > 0 && !hasExplicitServerWarnings) {
        m.sharedProviderWarnings = derived
      }
    }
  }

  const sharedProviderWarnings = Array.from(sharedWarningByAccount.values()).sort((a, b) => a.account_id - b.account_id)

  return {
    queues: panoQueues,
    models: sortedModels,
    providers: panoProviders,
    summary,
    statsScope: input.statsScope,
    statsDate: input.statsDate,
    sharedProviderWarnings
  }
}

export function computePanoramaFocus(
  focus: PanoramaFocusTarget | null,
  queues: PanoramaQueueSummary[],
  models: PanoramaModel[]
): PanoramaFocusSet | null {
  if (!focus) return null
  const queueIds = new Set<number>()
  const modelIds = new Set<number>()
  const providerIds = new Set<number>()
  const leftEdges = new Set<string>()
  const rightEdges = new Set<string>()

  if (focus.type === 'queue') {
    queueIds.add(focus.id)
    for (const m of models) {
      if (m.effective_mode === 'off') continue
      modelIds.add(m.model_id)
      leftEdges.add(`${focus.id}->${m.model_id}`)
      for (const s of m.primarySources) {
        providerIds.add(s.account_id)
        rightEdges.add(`${m.model_id}->${s.account_id}:primary`)
      }
      for (const s of m.fallbackSources) {
        providerIds.add(s.account_id)
        rightEdges.add(`${m.model_id}->${s.account_id}:fallback`)
      }
    }
  } else if (focus.type === 'model') {
    const m = models.find((x) => x.model_id === focus.id)
    if (m) {
      modelIds.add(m.model_id)
      if (m.effective_mode !== 'off') {
        for (const q of queues) {
          queueIds.add(q.queue.id)
          leftEdges.add(`${q.queue.id}->${m.model_id}`)
        }
      }
      for (const s of m.primarySources) {
        providerIds.add(s.account_id)
        rightEdges.add(`${m.model_id}->${s.account_id}:primary`)
      }
      for (const s of m.fallbackSources) {
        providerIds.add(s.account_id)
        rightEdges.add(`${m.model_id}->${s.account_id}:fallback`)
      }
      for (const fb of m.crossModelFallbacks) {
        if (models.some((x) => x.model_id === fb.model_id)) {
          modelIds.add(fb.model_id)
        }
      }
    }
  } else if (focus.type === 'provider') {
    providerIds.add(focus.id)
    for (const m of models) {
      const hasPrimary = m.primarySources.some((s) => s.account_id === focus.id)
      const hasFallback = m.fallbackSources.some((s) => s.account_id === focus.id)
      if (!hasPrimary && !hasFallback) continue
      modelIds.add(m.model_id)
      if (hasPrimary) rightEdges.add(`${m.model_id}->${focus.id}:primary`)
      if (hasFallback) rightEdges.add(`${m.model_id}->${focus.id}:fallback`)
      for (const qm of m.queues) {
        if (qm.inflight > 0 || qm.waiting > 0 || qm.overflow_total > 0) {
          queueIds.add(qm.queue_id)
          leftEdges.add(`${qm.queue_id}->${m.model_id}`)
        }
      }
    }
    if (queueIds.size === 0) {
      for (const q of queues) {
        queueIds.add(q.queue.id)
        for (const mid of modelIds) {
          const modelObj = models.find((x) => x.model_id === mid)
          if (modelObj && modelObj.effective_mode !== 'off') {
            leftEdges.add(`${q.queue.id}->${mid}`)
          }
        }
      }
    }
  }

  return { queueIds, modelIds, providerIds, leftEdges, rightEdges }
}
