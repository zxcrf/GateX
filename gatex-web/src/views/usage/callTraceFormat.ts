import type {
  CallTraceAttempt,
  CallTraceRecord,
  CallTraceRowMeta,
  CallTraceStage1,
  CallTraceStage2,
  CallTraceStage3,
  CallTraceStage4,
  CallTraceStage5
} from '@/api/callTrace'

export type TraceStepTone = 'ok' | 'warn' | 'err' | 'off' | 'unreached'
export type TraceTagTone = 'green' | 'amber' | 'red' | 'blue' | 'neutral'

export interface TracePathChip {
  role: string
  text: string
  name?: string
  statusNote?: string
  tone: '' | 'ok' | 'fail'
  isPlainText?: boolean
}

export interface TraceStepperItem {
  stage: 1 | 2 | 3 | 4 | 5
  titleKey: string
  sub: string
  tone: TraceStepTone
}

export interface TraceLatencySeg {
  label: string
  ms: number
  color: string
}

export interface Stage1View {
  tone: TraceStepTone
  summary: string
  ms: number
  isAdvanced: boolean
  endpoint: string
  reqModel: string
  billingNote: string
  mappingText: string
  billingText: string
  compositeText: string
  allowlistTag: string
  allowlistTone: TraceTagTone
  allowlistDesc: string
}

export interface Stage2CheckItem {
  name: string
  tag: string
  tone: TraceTagTone
  desc: string
}

export interface Stage2View {
  tone: TraceStepTone
  summary: string
  ms: number
  enabled: boolean
  disabledFullNote: string
  checks: Stage2CheckItem[]
  disabledNote: string
}

export interface Stage3MeterView {
  used: number
  min: number
  max: number
  poolUsed: number
  poolCap: number
  minPct: number
  guarPct: number
  borrowPct: number
  note: string
}

export interface Stage3View {
  tone: TraceStepTone
  summary: string
  stepSub: string
  ms: number
  qosEnabled: boolean
  isShadow: boolean
  queueName: string
  qosDesc: string
  pathText: string
  pathTone: TraceTagTone
  waitText: string
  overflowText: string
  billingMultiplierText: string
  meter: Stage3MeterView | null
  billingChecked: boolean
  billingOk: boolean
  billingDetail: string
  billingSkippedNote: string
}

export interface Stage4FilterChip {
  text: string
  tone: TraceTagTone
}

export interface Stage4CandidateView {
  status: string
  statusTone: TraceTagTone
  name: string
  prio: string
  m1: string
  m2: string
  reason: string
  rowCls: '' | 'row-selected' | 'row-excluded'
}

export interface Stage4RoundView {
  label: string
  outcomeText: string
  outcomeTone: '' | 'ok' | 'fail'
  mode: string
  strategyName: string
  strategyHelp: string
  activeFilters: Stage4FilterChip[]
  mutedFilters: string
  col1: string
  col2: string
  candidateCount: number
  candidates: Stage4CandidateView[]
  redactedText: string
}

export interface Stage4View {
  tone: TraceStepTone
  summary: string
  ms: number
  defaultRoundIdx: number
  rounds: Stage4RoundView[]
}

export interface Stage5AttemptView {
  index: number
  title: string
  pool: string
  poolTone: TraceTagTone
  accountName: string
  statusText: string
  statusTone: TraceTagTone
  cardCls: '' | 'att-fail' | 'att-veto' | 'att-cancel'
  durationText: string
  model: string
  modelDiffNote: string
  endpoint: string
  hideEndpoint: boolean
  latencyDetail: string
  cyberPolicy: string
  transferBanner: string
  decisionTone: '' | 'dec-retry' | 'dec-stop' | 'dec-cancel'
  decisionText: string
}

export interface Stage5View {
  tone: TraceStepTone
  titleKey: string
  summary: string
  ms: number
  attempts: Stage5AttemptView[]
}

export interface TraceViewModel {
  requestId: string
  statusText: string
  statusTone: TraceTagTone
  extraPills: Array<{ text: string; tone: TraceTagTone }>
  createdAt: string
  caller: string
  apiKey: string
  streamLabel: string
  totalMs: number
  pathChips: TracePathChip[]
  pathNote: string
  steps: TraceStepperItem[]
  abortBanner: string
  latencySegs: TraceLatencySeg[]
  defaultExpanded: number[]
  endNote: string
  stage1: Stage1View | null
  stage2: Stage2View | null
  stage3: Stage3View | null
  stage4: Stage4View | null
  stage5: Stage5View | null
}

const PLATFORM_MAP: Record<string, string> = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
  antigravity: 'Antigravity',
  composite: '复合分组'
}

const STRATEGY_MAP: Record<string, { name: string; help: string }> = {
  ModeDefault: {
    name: '默认亲和均衡',
    help: '排序规则：优先选择高优先级（数值更小）的健康节点 → 保持会话亲和 → 当前负载率低优先 → 错误率低优先 → 随机打散。'
  },
  ModeTTFT: {
    name: '首字速度优先',
    help: '排序规则：按优先级升序 → 冷启或久未请求节点优先探测 → 按首字耗时 (TTFT) 相近分档 → 保持会话亲和 → 同档内低负载优先。'
  },
  ModeTPOT: {
    name: '吞吐速度优先',
    help: '排序规则：按优先级升序 → 冷启或久未请求节点优先探测 → 按吞吐耗时 (TPOT) 相近分档 → 保持会话亲和 → 同档内低负载优先。'
  },
  ModeWeight: {
    name: '平滑权重分配',
    help: '排序规则：按优先级升序 → 按有效权重与平滑轮询信用分调度（粘性差值在容差内优先保留）→ 低错误率优先 → 低并发优先。'
  },
  FallbackOrder: {
    name: '兜底备源顺序',
    help: '排序规则：主源无可用容量或触发备源溢出时，按模型目录配置的备源优先顺序依次选择。'
  },
  StickyHit: {
    name: '会话粘性直达',
    help: '排序规则：强粘性会话直接命中当前绑定的健康账号，跳过候选池重排。'
  }
}

export function formatMs(ms: number | null | undefined): string {
  if (ms == null || Number.isNaN(ms)) return '-'
  return ms <= 0 ? '<1ms' : `${ms}ms`
}

export function formatPlatform(raw?: string): string {
  const s = (raw ?? '').trim()
  if (!s) return '-'
  return PLATFORM_MAP[s.toLowerCase()] ?? s
}

export function formatPriorityPlatform(raw?: string): string {
  const s = (raw ?? '').trim()
  if (!s) return '-'
  const parts = s.split('·').map((x) => x.trim())
  if (parts.length === 2) {
    return `${parts[0]} · ${formatPlatform(parts[1])}`
  }
  return s
}

export function formatBillingSource(src?: string): string {
  switch ((src ?? '').trim()) {
    case 'channel_mapped':
      return '按映射模型计费'
    case 'upstream':
      return '按上游模型计费'
    default:
      return '按请求模型计费'
  }
}

export function formatStrategy(mode?: string, formula?: string): { name: string; help: string } {
  const key = (mode ?? '').trim()
  const known = STRATEGY_MAP[key]
  const rawFormula = (formula ?? '').trim()
  const hasLegacyCode = /Priority ASC|LoadRate|ErrorRate|SWRR Credit|EWMA Band|InUse|fallback_priority/i.test(rawFormula)
  if (known) {
    return {
      name: known.name,
      help: rawFormula && !hasLegacyCode ? `排序规则：${rawFormula}` : known.help
    }
  }
  return {
    name: key || '默认亲和均衡',
    help: rawFormula && !hasLegacyCode ? `排序规则：${rawFormula}` : STRATEGY_MAP.ModeDefault.help
  }
}

function normalizeTone(t?: string): TraceStepTone {
  if (t === 'err') return 'err'
  if (t === 'warn') return 'warn'
  if (t === 'off') return 'off'
  return 'ok'
}

function cleanText(s?: string): string {
  return (s ?? '').trim()
}

export function formatStage1View(s1: CallTraceStage1, trace: CallTraceRecord, redacted: boolean): Stage1View {
  const reqModel = cleanText(s1.requested_model) || cleanText(trace.requested_model) || '-'
  const endpoint = cleanText(s1.endpoint) || cleanText(trace.stage5?.attempts?.[0]?.endpoint)
  const isAdvanced = Boolean(s1.channel_mapped || s1.composite_matched)

  const rawAllow = cleanText(s1.allowlist_status)
  const allowBlocked = rawAllow.includes('拦截') || rawAllow.includes('不在')
  const allowlistTag = allowBlocked ? '拦截' : '通过'
  const allowlistTone: TraceTagTone = allowBlocked ? 'red' : 'green'
  let allowlistDesc = '未开启分组模型白名单'
  if (rawAllow === '已通过白名单' || rawAllow === '已通过分组模型白名单') {
    allowlistDesc = '已通过分组模型白名单'
  } else if (rawAllow && rawAllow !== '未开启限制' && rawAllow !== '未开启分组模型白名单') {
    allowlistDesc = rawAllow
  }

  let summary = ''
  if (s1.tone === 'err' && cleanText(s1.summary)) {
    summary = cleanText(s1.summary)
  } else if (s1.channel_mapped && s1.composite_matched) {
    const plat = redacted ? '复合分组已命中' : `复合分组（${formatPlatform(s1.target_platform)}）`
    summary = `模型映射：${reqModel} → ${s1.mapped_model || reqModel}（${formatBillingSource(s1.billing_source)}）· ${plat}`
  } else if (s1.channel_mapped) {
    summary = `模型映射：${reqModel} → ${s1.mapped_model || reqModel}（${formatBillingSource(s1.billing_source)}）`
  } else if (s1.composite_matched) {
    summary = redacted ? `复合分组已命中 · 模型 ${reqModel}` : `复合分组（${formatPlatform(s1.target_platform)}）· 模型 ${reqModel}`
  } else {
    summary = `${endpoint && endpoint !== '-' ? `接口 ${endpoint} · ` : ''}模型 ${reqModel}（无渠道改写）`
  }

  const mappingText = s1.channel_mapped
    ? `${reqModel} → ${s1.mapped_model || '-'}${!redacted && s1.channel_id ? `（渠道 #${s1.channel_id}）` : ''}`
    : '无渠道改写（按原模型调度）'

  let compositeText = ''
  if (s1.composite_matched) {
    if (redacted) {
      compositeText = '已命中（上游平台拓扑仅平台管理员可见）'
    } else if (s1.target_platform) {
      compositeText = `目标协议平台：${formatPlatform(s1.target_platform)} · 上游模型：${cleanText(s1.upstream_model) || reqModel}`
    } else if (cleanText(s1.composite_detail) && !s1.composite_detail?.includes('非复合路由')) {
      compositeText = cleanText(s1.composite_detail)
    } else {
      compositeText = '已命中'
    }
  }

  return {
    tone: normalizeTone(s1.tone),
    summary,
    ms: s1.duration_ms ?? 0,
    isAdvanced,
    endpoint: endpoint || (redacted ? '已隐藏' : '-'),
    reqModel,
    billingNote: `无渠道改写 · ${formatBillingSource(s1.billing_source)}`,
    mappingText,
    billingText: formatBillingSource(s1.billing_source),
    compositeText,
    allowlistTag,
    allowlistTone,
    allowlistDesc
  }
}

function translateRiskWord(w: string): string {
  switch (w.trim().toLowerCase()) {
    case 'low':
      return '低风险'
    case 'medium':
      return '中风险'
    case 'high':
      return '高风险'
    case 'critical':
      return '极高风险'
    default:
      return w.trim()
  }
}

function translateActionWord(w: string): string {
  switch (w.trim().toLowerCase()) {
    case 'allow':
    case 'pass':
      return '放行'
    case 'flag':
    case 'warn':
      return '风险标记'
    case 'block':
    case 'reject':
    case 'deny':
      return '拦截'
    default:
      return w.trim()
  }
}

function normalizePromptGuardDetail(raw?: string, decision?: string): string {
  const s = cleanText(raw)
  if (!s || s === '放行' || s === '未启用提示词审计' || s === '未开启提示词审计') {
    return decision === 'block' ? '触发安全策略，执行拦截' : decision === 'flag' ? '触发风险提示，标记放行' : '未触发风险规则，执行放行'
  }
  const legacyMatch = s.match(/决策=([^\s·]+)\s*·\s*风险=([^\s·]+)\s*·\s*动作=([^\s·]+)(?:\s*·\s*命中:\s*(.+))?/)
  if (legacyMatch) {
    const [, dec, risk, act, scanners] = legacyMatch
    const zhAction = translateActionWord(act || dec)
    const zhRisk = translateRiskWord(risk)
    const tail = scanners ? ` · 命中规则：${scanners.split(',').map((x) => x.trim()).filter(Boolean).join('、')}` : ''
    return `风险等级：${zhRisk} · 执行${zhAction}${tail}`
  }
  if (s.startsWith('错误码:')) {
    return `审计异常（${s.slice('错误码:'.length).trim()}）`
  }
  return s
}

export function formatStage2View(s2: CallTraceStage2): Stage2View {
  const modMode = cleanText(s2.moderation_mode).toLowerCase()
  const modAct = cleanText(s2.moderation_action).toLowerCase()
  const modEnabled = s2.enabled && modMode !== 'off' && modAct !== 'off' && (modMode !== '' || modAct !== '')

  const pgMode = cleanText(s2.prompt_guard_mode).toLowerCase()
  const pgDec = cleanText(s2.prompt_guard_decision).toLowerCase()
  const pgEnabled = s2.enabled && pgMode !== 'off' && pgDec !== 'off' && (pgMode !== '' || pgDec !== '')

  const cyberBlocked = s2.cyber_session_blocked === true
  const isAllOff = !s2.enabled || (!modEnabled && !pgEnabled && !cyberBlocked && s2.tone !== 'err' && s2.tone !== 'warn')

  if (isAllOff) {
    return {
      tone: 'off',
      summary: '未开启输入安全审核',
      ms: s2.duration_ms ?? 0,
      enabled: false,
      disabledFullNote: '当前分组与全局均未开启输入安全审核，跳过检测。',
      checks: [],
      disabledNote: ''
    }
  }

  const checks: Stage2CheckItem[] = []
  const disabledNames: string[] = []

  if (modEnabled) {
    const modTone: TraceTagTone = modAct === 'block' ? 'red' : modAct === 'flag' ? 'amber' : 'green'
    const modTag = modAct === 'block' ? '拦截' : modAct === 'flag' ? '标记放行' : '通过'
    const modDesc =
      cleanText(s2.moderation_detail) === '未触发内容审核拦截' || !cleanText(s2.moderation_detail)
        ? modAct === 'block'
          ? '触发敏感内容审核拦截'
          : '未触发敏感内容拦截'
        : cleanText(s2.moderation_detail)
    checks.push({ name: '内容审核', tag: modTag, tone: modTone, desc: modDesc })
  } else {
    disabledNames.push('内容审核')
  }

  if (pgEnabled) {
    const pgTone: TraceTagTone = pgDec === 'block' ? 'red' : pgDec === 'flag' ? 'amber' : 'green'
    const pgTag = pgDec === 'block' ? '拦截' : pgDec === 'flag' ? '标记放行' : '通过'
    checks.push({
      name: '提示词审计',
      tag: pgTag,
      tone: pgTone,
      desc: normalizePromptGuardDetail(s2.prompt_guard_detail, pgDec)
    })
  } else {
    disabledNames.push('提示词审计')
  }

  checks.push({
    name: '会话安全封禁',
    tag: cyberBlocked ? '已拦截' : '正常',
    tone: cyberBlocked ? 'red' : 'green',
    desc: cyberBlocked ? '命中会话级安全封禁策略，请求被拦截' : '当前会话无封禁记录'
  })

  const tone = normalizeTone(s2.tone)
  let summary = cleanText(s2.summary)
  if (tone === 'err') {
    summary = summary.replace(/\s*\([^)]*HTTP\s*(\d+)[^)]*\)/i, '（HTTP $1）') || '安全审核拦截'
  } else if (tone === 'warn') {
    summary = '安全审核标记放行'
  } else if (modEnabled && pgEnabled) {
    summary = '内容审核、提示词审计与会话封禁均通过'
  } else if (modEnabled) {
    summary = '内容审核与会话封禁通过'
  } else if (pgEnabled) {
    summary = '提示词审计与会话封禁通过'
  } else {
    summary = '会话安全封禁校验通过'
  }

  return {
    tone,
    summary,
    ms: s2.duration_ms ?? 0,
    enabled: true,
    disabledFullNote: '',
    checks,
    disabledNote: disabledNames.length > 0 ? `未启用项：${disabledNames.join('、')}` : ''
  }
}

function mapQoSPath(path?: string): { text: string; tone: TraceTagTone } {
  switch (cleanText(path)) {
    case 'direct_admit':
    case 'fast_admitted':
    case 'passthrough':
    case 'unmanaged_passthrough':
      return { text: '直接放行', tone: 'green' }
    case 'queued_admit':
    case 'queued_admitted':
    case 'queued_l1_passthrough':
      return { text: '排队后放行', tone: 'amber' }
    case 'overflow_fallback':
      return { text: '主池满载切备源', tone: 'amber' }
    case 'fail_open_degraded':
      return { text: 'Redis 异常降级直通', tone: 'amber' }
    case 'shadow_pass':
    case 'shadow_unmanaged':
      return { text: '观察模式放行（仅统计不拦截）', tone: 'green' }
    case 'shadow_would_wait':
    case 'shadow_queue_full':
    case 'shadow_fail_fast':
    case 'shadow_zero_capacity':
    case 'shadow_key_would_block':
    case 'shadow_user_would_block':
    case 'shadow_error':
      return { text: '观察模式命中阈值（未拦截）', tone: 'amber' }
    case 'rejected_queue_full':
      return { text: '队列已满拒载（429）', tone: 'red' }
    case 'rejected_fail_fast':
      return { text: '满额快速拒载（429）', tone: 'red' }
    case 'rejected_timeout':
      return { text: '排队超时拒载（429）', tone: 'red' }
    case 'rejected_zero_capacity':
      return { text: '无健康容量拒载（503）', tone: 'red' }
    case 'rejected_l1_busy':
    case 'rejected_l1_key_limit':
      return { text: '单 Key 并发达上限（429）', tone: 'red' }
    case 'rejected_l1_user_limit':
      return { text: '单用户并发达上限（429）', tone: 'red' }
    case 'rejected_busy':
      return { text: '并发繁忙拒载（429）', tone: 'red' }
    case 'rejected_cancelled':
      return { text: '客户端取消等待', tone: 'red' }
    case 'rejected_qos':
      return { text: '并发准入拒载', tone: 'red' }
    default:
      return { text: cleanText(path) || '准入放行', tone: 'neutral' }
  }
}

function mapOverflowPolicy(policy?: string): string {
  switch (cleanText(policy)) {
    case 'fallback':
      return '排队超时切备源'
    case 'retry_pool':
      return '返回 429（调用方重试）'
    case 'fail_fast':
      return '返回 429（快速拒载）'
    case '':
    case 'none':
      return '无（不切备源）'
    default:
      return cleanText(policy)
  }
}

export function formatStage3View(s3: CallTraceStage3): Stage3View {
  const path = cleanText(s3.path)
  const mode = cleanText(s3.mode).toLowerCase()
  const qosEnabled =
    mode !== 'off' &&
    path !== 'legacy_off' &&
    path !== 'empty_model_legacy' &&
    Boolean(mode || path || cleanText(s3.queue_code) || (s3.wait_ms ?? 0) > 0)

  const billingChecked = s3.billing_checked === true
  const billingOk = s3.billing_ok === true
  const billingDetail = cleanText(s3.billing_detail).replace(/\s+通过$/, '通过') || (billingOk ? '资格与在途余额预检通过' : '资格或余额预检未通过')

  if (!qosEnabled) {
    const tone: TraceStepTone = billingChecked ? (billingOk ? 'ok' : 'err') : 'off'
    const summary = billingChecked
      ? billingOk
        ? '并发排队未开启 · 额度预检通过'
        : '并发排队未开启 · 额度预检拦截'
      : '并发排队未开启'
    const stepSub = billingChecked ? (billingOk ? '直通 · 预检通过' : '预检拦截') : '未开启'
    return {
      tone,
      summary,
      stepSub,
      ms: s3.duration_ms ?? 0,
      qosEnabled: false,
      isShadow: false,
      queueName: '',
      qosDesc: '按成员 / Key 原有固定并发限制放行',
      pathText: '未开启',
      pathTone: 'neutral',
      waitText: '',
      overflowText: '',
      billingMultiplierText: '',
      meter: null,
      billingChecked,
      billingOk,
      billingDetail,
      billingSkippedNote: ''
    }
  }

  const isShadow = mode === 'shadow' || path.startsWith('shadow_')
  const rawCode = cleanText(s3.queue_code)
  const queueName =
    rawCode === 'default'
      ? '默认共享队列'
      : rawCode
        ? `${rawCode}（${s3.is_vip ? 'VIP 队列' : '标准队列'}）`
        : s3.queue_id
          ? `#${s3.queue_id}`
          : '-'

  const mappedPath = mapQoSPath(path)
  const overflowText = mapOverflowPolicy(s3.overflow_policy)
  const waitMs = s3.wait_ms ?? 0
  const maxWaitMs = s3.max_wait_ms ?? 0
  const rank = s3.rank ?? 0
  const waitText = `${waitMs}ms${maxWaitMs > 0 ? ` / 上限 ${maxWaitMs}ms` : ''}${rank > 0 ? `（排队第 ${rank} 位）` : ''}`
  const multRaw = s3.billing_multiplier
  const billingMultiplierText = (() => {
    if (typeof multRaw !== 'number' || !Number.isFinite(multRaw) || multRaw <= 0) return ''
    const r = Math.round(multRaw * 100) / 100
    const num = Math.abs(r * 10 - Math.round(r * 10)) < 1e-6 ? `${r.toFixed(1)}x` : `${r.toFixed(2)}x`
    const label = r === 0.5 ? '经济' : r === 1 ? '标准' : r === 1.5 ? '高优' : '自定义'
    return `${num} ${label}`
  })()

  let meter: Stage3MeterView | null = null
  if ((s3.queue_max_slots ?? 0) > 0 || (s3.pool_capacity ?? 0) > 0) {
    const max = Math.max(1, s3.queue_max_slots ?? 0)
    const minSlots = s3.queue_min_slots ?? 0
    const used = s3.queue_used ?? 0
    const minPct = Math.min(100, (minSlots / max) * 100)
    const guarPct = Math.min(minPct, (Math.min(used, minSlots) / max) * 100)
    const borrowPct = used > minSlots ? Math.min(100 - minPct, ((used - minSlots) / max) * 100) : 0
    let note = cleanText(s3.hard_reserve_note)
    if (isShadow) {
      note = '观察模式（仅统计不拦截）'
    } else if (note.includes('硬预留') || note.includes('独占')) {
      note = '保底额度已锁定（不借给其他队列）'
    }
    meter = {
      used,
      min: minSlots,
      max: s3.queue_max_slots ?? 0,
      poolUsed: s3.pool_used ?? 0,
      poolCap: s3.pool_capacity ?? 0,
      minPct,
      guarPct,
      borrowPct,
      note
    }
  }

  const tone = normalizeTone(s3.tone)
  let summary = ''
  let stepSub = ''
  if (tone === 'err') {
    summary = `${mappedPath.text}${rawCode && rawCode !== 'default' ? ` · 队列 ${rawCode}` : ''}`
    stepSub = mappedPath.text.replace(/（\d+）/, (m) => ` ${m.slice(1, -1)}`)
  } else if (waitMs > 0) {
    summary = `排队 ${waitMs}ms 后放行${rank > 0 ? `（第 ${rank} 位）` : ''}${rawCode && rawCode !== 'default' ? ` · 队列 ${rawCode}` : ''}`
    stepSub = `排队 ${waitMs}ms`
  } else if (isShadow) {
    summary = `${mappedPath.text}${rawCode && rawCode !== 'default' ? ` · 队列 ${rawCode}` : ''}`
    stepSub = '观察模式'
  } else {
    summary = `${mappedPath.text}${rawCode && rawCode !== 'default' ? ` · 队列 ${rawCode}` : ''}`
    stepSub = `${mappedPath.text}`
  }

  const billingSkippedNote = !billingChecked && tone === 'err' ? `并发准入未通过，请求直接终止（${mappedPath.text}），未进入额度预检与上游路由` : ''

  return {
    tone,
    summary,
    stepSub,
    ms: s3.duration_ms ?? 0,
    qosEnabled: true,
    isShadow,
    queueName,
    qosDesc: '',
    pathText: mappedPath.text,
    pathTone: mappedPath.tone,
    waitText,
    overflowText,
    billingMultiplierText,
    meter,
    billingChecked,
    billingOk,
    billingDetail,
    billingSkippedNote
  }
}

function normalizeCandidateMetric(raw: string): string {
  let s = cleanText(raw)
  if (!s) return '-'
  s = s.replace(/\bBand\s*(\d+)/gi, (_m, n) => `第 ${Number(n) + 1} 档`)
  s = s.replace(/\bLoad\s+(\d+%)\s*·\s*Err\s+(\d+(?:\.\d+)?%)/gi, '负载 $1 · 错误 $2')
  s = s.replace(/^Load\s+(\d+%)$/i, '$1')
  s = s.replace(/\bLoad\s+(\d+%)/gi, '负载 $1')
  s = s.replace(/^Err\s+(\d+(?:\.\d+)?%)$/i, '$1')
  s = s.replace(/\bErr\s+(\d+(?:\.\d+)?%)/gi, '错误 $1')
  s = s.replace(/\bw=(\d+)\s*·\s*credit\s+([-\d.]+→[-\d.]+)/gi, '权重 $1（调度分 $2）')
  s = s.replace(/\bw=(\d+)\s*\(无信用追踪\)/gi, '权重 $1（未启用信用追踪）')
  s = s.replace(/^w=(\d+)$/i, '权重 $1')
  s = s.replace(/在途\s*(\d+)\s*\/\s*负载\s*(\d+%)/gi, '并发 $1 · 负载 $2')
  return s
}

function normalizeCandidateReason(raw: string): string {
  let s = cleanText(raw)
  if (!s) return '-'
  if (s === '同优先级唯一候选') return '同优先级唯一可用节点'
  if (s === '粘性命中且同优先级唯一候选') return '粘性命中且同优先级唯一可用节点'
  s = s.replace(/\(LoadRate=(\d+%)\)/gi, '（负载 $1）')
  s = s.replace(/^(TTFT|TPOT)\s+Band\s+(\d+)\s*\(min=(\d+ms),\s*ε=(\d+%)\)$/i, (_m, metric, b, minMs, eps) => `${metric} 第 ${Number(b) + 1} 档（同档最优 ${minMs}，容差 ${eps}）`)
  s = s.replace(/\bBand\s*(\d+)/gi, (_m, n) => `第 ${Number(n) + 1} 档`)
  s = s.replace(/跨境区域硬过滤剔除\s*\(region=[^)]+\)/gi, '非内网节点，按内网隔离排除')
  s = s.replace(/数据密级不足剔除\s*\(level=(\d+)\s*<\s*(\d+)\)/gi, '节点密级不足（支持 L$1，需 L$2）')
  s = s.replace(/非 VIP 快通道节点剔除\s*\(hard_filter\)/gi, '仅限 VIP 专用节点，已过滤')
  s = s.replace(/仅备源节点隔离\s*\(非主源池\)/gi, '仅备源节点，主源调度时隔离')
  s = s.replace(/非备源池节点\s*\(主备隔离\)/gi, '非备源池节点（主备隔离）')
  s = s.replace(/按\s*fallback_priority\s*第\s*#?(\d+)\s*位/gi, '按备源顺序排第 $1 位')
  s = s.replace(/TTFT P99 连续超限剔除/gi, '首字响应过慢，暂时隔离')
  s = s.replace(/TTFT P99 兜底救援主源/gi, '首字超限兜底救援主源')
  s = s.replace(/SWRR 第\s*#?(\d+)\s*位\s*\(信用分\s*([-\d.]+)\)/gi, '按权重轮询排第 $1 位（调度分 $2）')
  return s
}

function normalizePipelineFilterChip(name: string, val: string, hit?: boolean, final?: boolean): Stage4FilterChip | null {
  const v = cleanText(val)
  if (!v || v === '未触发' || v === '未启用' || v === '备源模式跳过' || v.startsWith('直通') || v.startsWith('健康正常')) {
    return null
  }
  if (name.includes('主备隔离')) {
    return { text: v, tone: v.includes('跨模型') || v.includes('备源') ? 'amber' : 'neutral' }
  }
  if (name.includes('安全与密级')) {
    return { text: `密级与区域 ${v}`, tone: hit ? 'blue' : 'neutral' }
  }
  if (name.includes('VIP')) {
    const cleanVal = v.replace(/^hard_filter\s*/i, 'VIP 专用过滤 ').replace(/^prefer_only\s*/i, 'VIP 优先 ')
    return { text: cleanVal, tone: 'blue' }
  }
  if (name.includes('TTFT P99')) {
    return { text: v.replace('溢出备源', '切换备源'), tone: 'amber' }
  }
  if (name.includes('粘性') && (hit || (final && !v.startsWith('无粘性') && !v.startsWith('粘性跳过')))) {
    if (v.includes('软漂移')) return { text: '原亲和节点负载过高，已切换', tone: 'amber' }
    return { text: v.split('·')[0].trim(), tone: 'blue' }
  }
  return null
}

function roundModeHeaders(mode: string): [string, string] {
  if (mode === 'ModeTTFT') return ['首字耗时 (TTFT)', '负载 / 错误率']
  if (mode === 'ModeTPOT') return ['吞吐耗时 (TPOT)', '负载 / 错误率']
  if (mode === 'ModeWeight') return ['权重 / 调度分', '并发 / 负载']
  return ['当前负载', '错误率']
}

export function formatStage4View(s4: CallTraceStage4, s5: CallTraceStage5 | undefined, redacted: boolean): Stage4View {
  const rawRounds = s4.rounds ?? []
  const hasFinalOk = Boolean(s5?.attempts?.some((a) => a.kind === 'ok'))
  const hasAnyFail = Boolean(s5?.attempts?.some((a) => a.kind !== 'ok'))

  const rounds: Stage4RoundView[] = rawRounds.map((r, idx) => {
    const strat = formatStrategy(r.mode, r.formula)
    const [col1, col2] = roundModeHeaders(r.mode)

    const activeFilters: Stage4FilterChip[] = []
    for (const step of r.pipeline ?? []) {
      const chip = normalizePipelineFilterChip(step.name, step.val, step.hit, step.final)
      if (chip) activeFilters.push(chip)
    }

    const candidates: Stage4CandidateView[] = (r.candidates ?? []).map((c) => {
      const st = c.status
      const statusTone: TraceTagTone = st === 'selected' ? 'green' : st === 'excluded' ? 'red' : 'neutral'
      const statusLabel = st === 'selected' ? '选中' : st === 'excluded' ? '剔除' : '备选'
      const rowCls = st === 'selected' ? 'row-selected' : st === 'excluded' ? 'row-excluded' : ''
      return {
        status: statusLabel,
        statusTone,
        name: c.account_name,
        prio: formatPriorityPlatform(c.priority),
        m1: normalizeCandidateMetric(c.metric1),
        m2: normalizeCandidateMetric(c.metric2),
        reason: normalizeCandidateReason(c.reason),
        rowCls
      }
    })

    let outcomeText = ''
    let outcomeTone: '' | 'ok' | 'fail' = ''
    if (rawRounds.length > 1) {
      if (idx < rawRounds.length - 1) {
        outcomeText = '后续失败'
        outcomeTone = 'fail'
      } else if (hasFinalOk) {
        outcomeText = '最终成功'
        outcomeTone = 'ok'
      } else if (hasAnyFail) {
        outcomeText = '最终失败'
        outcomeTone = 'fail'
      }
    }

    const rawLabel = cleanText(r.label) || `第 ${idx + 1} 轮 · ${r.pool_tag || '主源池'}`
    const cleanLabel = rawLabel.replace(/\s*\([^)]*\)\s*$/, '')

    const count = r.candidate_count || candidates.length
    const redactedText =
      idx > 0
        ? `团队管理员视角已由系统自动脱敏：本轮已排除首次失败节点，共评估 ${count} 个候选节点并选定替代健康节点。`
        : `团队管理员视角已由系统自动脱敏：隐藏上游供应商名称与候选对比明细。本轮共评估 ${count} 个候选节点，已按「${strat.name}」选定最优健康节点。`

    return {
      label: cleanLabel,
      outcomeText,
      outcomeTone,
      mode: r.mode,
      strategyName: strat.name,
      strategyHelp: strat.help,
      activeFilters,
      mutedFilters: activeFilters.length > 0 ? '其余保护策略未触发' : '保护策略未触发',
      col1,
      col2,
      candidateCount: count,
      candidates,
      redactedText
    }
  })

  const defaultRoundIdx = Math.max(0, rounds.length - 1)
  const lastRound = rounds[defaultRoundIdx]
  let summary = cleanText(s4.summary)
  if (lastRound) {
    const selected = lastRound.candidates.find((c) => c.status === '选中')
    if (rounds.length > 1) {
      summary = `${lastRound.strategyName} · 共 ${rounds.length} 轮选源`
    } else if (selected && !redacted) {
      summary = `${lastRound.strategyName} · 选中 ${selected.name}`
    } else {
      summary = lastRound.strategyName
    }
  }

  return {
    tone: normalizeTone(s4.tone),
    summary,
    ms: s4.duration_ms ?? 0,
    defaultRoundIdx,
    rounds
  }
}

function formatAttemptStatus(a: CallTraceAttempt): { text: string; tone: TraceTagTone } {
  const raw = cleanText(a.http_status)
  if (a.kind === 'ok' || raw === '200 OK' || raw === '200') {
    return { text: '200 成功', tone: 'green' }
  }
  if (a.kind === 'veto' || raw === 'VETO') {
    return { text: '利润否决', tone: 'amber' }
  }
  if (a.kind === 'cancel' || raw === '499') {
    return { text: '499 断开', tone: 'neutral' }
  }
  return { text: raw || '请求失败', tone: 'red' }
}

function formatAttemptPoolTone(pool: string): TraceTagTone {
  if (pool.includes('跨模型') || pool.includes('备源')) return 'amber'
  return 'neutral'
}

function cleanTransferBanner(raw?: string): string {
  return cleanText(raw)
    .replace(/已排除失败账号\s*/g, '切源切换：已排除失败节点 ')
    .replace(/已切换/g, '切源切换')
}

export function formatStage5View(
  s5: CallTraceStage5,
  requestedModel: string,
  mappedModel: string | undefined,
  redacted: boolean,
  streamHint?: boolean | null
): Stage5View {
  const rawAttempts = s5.attempts ?? []
  const expectedModel = cleanText(mappedModel) || cleanText(requestedModel)

  const attempts: Stage5AttemptView[] = rawAttempts.map((a, idx) => {
    const st = formatAttemptStatus(a)
    const isOk = a.kind === 'ok'
    const cardCls: Stage5AttemptView['cardCls'] =
      isOk ? '' : a.kind === 'veto' ? 'att-veto' : a.kind === 'cancel' ? 'att-cancel' : 'att-fail'

    const model = cleanText(a.upstream_model) || '-'
    const modelDiffNote =
      model !== '-' && model !== '已隐藏' && expectedModel && model !== expectedModel
        ? cleanText(a.pool).includes('跨模型')
          ? '跨模型兜底'
          : '账号级映射'
        : ''

    const rawEndpoint = cleanText(a.endpoint)
    const hideEndpoint = redacted || !rawEndpoint || rawEndpoint === '-' || rawEndpoint === '已隐藏'

    let latencyDetail = ''
    if (a.ttft_ms != null) {
      const streamMs = a.stream_ms ?? Math.max(0, (a.total_ms ?? 0) - a.ttft_ms)
      latencyDetail = `首字 ${a.ttft_ms}ms · 生成 ${streamMs}ms · 总计 ${a.total_ms}ms`
    } else if (!isOk && a.kind !== 'veto') {
      latencyDetail = `总计 ${a.total_ms}ms（未收到首字响应）`
    } else if (streamHint === false) {
      latencyDetail = `总计 ${a.total_ms}ms（非流式）`
    } else {
      latencyDetail = `总计 ${a.total_ms}ms`
    }

    let decisionTone: Stage5AttemptView['decisionTone'] = ''
    let decisionText = ''
    if (!isOk) {
      if (a.kind === 'cancel' || a.decision_tone === 'cancel') {
        decisionTone = 'dec-cancel'
        decisionText = '客户端提前断开连接，网关已中止转发（非上游节点故障）'
      } else {
        decisionTone = a.decision_tone === 'retry' ? 'dec-retry' : 'dec-stop'
        const title = cleanText(a.decision_title).replace(/拉黑切下一账号/g, '切源重试')
        const detail = cleanText(a.decision_detail)
        decisionText = [title, detail].filter(Boolean).join(' · ')
      }
    }

    const cyber = cleanText(a.cyber_policy)
    const cyberPolicy = cyber && cyber !== '无' && cyber !== '-' ? cyber : ''

    return {
      index: a.index || idx + 1,
      title: rawAttempts.length > 1 ? `第 ${a.index || idx + 1} 次尝试` : '',
      pool: cleanText(a.pool) || '主源池',
      poolTone: formatAttemptPoolTone(cleanText(a.pool)),
      accountName: cleanText(a.account_name) || '-',
      statusText: st.text,
      statusTone: st.tone,
      cardCls,
      durationText: rawAttempts.length > 1 ? `${a.total_ms}ms` : '',
      model,
      modelDiffNote,
      endpoint: rawEndpoint,
      hideEndpoint,
      latencyDetail,
      cyberPolicy,
      transferBanner: cleanTransferBanner(a.banner),
      decisionTone,
      decisionText
    }
  })

  const last = attempts[attempts.length - 1]
  const tone = normalizeTone(s5.tone)
  let summary = cleanText(s5.summary)
  if (tone === 'err') {
    summary = attempts.length > 1 ? `上游调用失败 · 共 ${attempts.length} 次尝试` : `失败 · ${last?.accountName || '-'}`
  } else if (attempts.length > 1) {
    summary = `切源重试后成功 · 共 ${attempts.length} 次尝试`
  } else if (last) {
    summary = `成功（200）· ${last.accountName}`
  }

  return {
    tone,
    titleKey: attempts.length > 1 ? 'callTrace.drawer.stages.s5TitleRetry' : 'callTrace.drawer.stages.s5Title',
    summary,
    ms: s5.duration_ms ?? 0,
    attempts
  }
}

export function buildTraceViewModel(trace: CallTraceRecord, rowMeta: CallTraceRowMeta | null | undefined, redacted: boolean): TraceViewModel {
  const stage1 = trace.stage1 ? formatStage1View(trace.stage1, trace, redacted) : null
  const stage2 = trace.stage2 ? formatStage2View(trace.stage2) : null
  const stage3 = trace.stage3 ? formatStage3View(trace.stage3) : null
  const stage4 = trace.stage4 && (trace.stage4.rounds?.length ?? 0) > 0 ? formatStage4View(trace.stage4, trace.stage5, redacted) : null
  const stage5 = trace.stage5 && (trace.stage5.attempts?.length ?? 0) > 0
    ? formatStage5View(trace.stage5, trace.requested_model, trace.stage1?.channel_mapped ? trace.stage1?.mapped_model : undefined, redacted, rowMeta?.stream)
    : null

  // Status badge & extra outcome pills
  const status = trace.status_code || rowMeta?.statusCode || 0
  let statusText = status > 0 ? `HTTP ${status}` : '处理中'
  let statusTone: TraceTagTone = 'neutral'
  if (status === 499) {
    statusText = '客户端断开 499'
    statusTone = 'neutral'
  } else if (status === 429) {
    statusText = '拒载 429'
    statusTone = 'red'
  } else if (status === 402) {
    statusText = '余额不足 402'
    statusTone = 'amber'
  } else if (status >= 400) {
    statusText = `失败 ${status}`
    statusTone = 'red'
  } else if (status >= 200 && status < 300) {
    statusText = `成功 ${status}`
    statusTone = 'green'
  }

  const extraPills: Array<{ text: string; tone: TraceTagTone }> = []
  if (trace.stage3 && (trace.stage3.wait_ms ?? 0) > 0 && stage3?.tone !== 'err') {
    extraPills.push({ text: `排队 ${trace.stage3.wait_ms}ms`, tone: 'amber' })
  }
  if (stage3?.isShadow) {
    extraPills.push({ text: '观察模式', tone: 'blue' })
  }
  if (stage5 && stage5.attempts.length > 1) {
    extraPills.push({ text: `切源重试 ${stage5.attempts.length - 1} 次`, tone: 'amber' })
  }
  if (status === 429 && stage3?.tone === 'err') {
    extraPills.push({ text: '并发排队拒载', tone: 'red' })
  }

  // Call path chips
  const reqModel = cleanText(trace.requested_model) || cleanText(rowMeta?.model) || '-'
  const pathChips: TracePathChip[] = [{ role: '模型', text: reqModel, tone: '' }]
  if (trace.stage1?.channel_mapped && cleanText(trace.stage1.mapped_model) && trace.stage1.mapped_model !== reqModel) {
    pathChips.push({ role: '映射', text: trace.stage1.mapped_model!, tone: '' })
  }
  let pathNote = ''
  if (stage5 && stage5.attempts.length > 0) {
    for (const att of stage5.attempts) {
      const ok = att.statusTone === 'green'
      const tag = ok ? '200 成功' : att.statusText
      pathChips.push({
        role: '节点',
        text: `${att.accountName}（${tag}）`,
        name: att.accountName,
        statusNote: `（${tag}）`,
        tone: ok ? 'ok' : 'fail'
      })
    }
    const last = stage5.attempts[stage5.attempts.length - 1]
    if (last?.modelDiffNote && !redacted) {
      pathNote = `实发模型 ${last.model}`
    }
  } else if (stage3?.tone === 'err') {
    pathChips.push({ role: '', text: `在第 3 步被并发准入拦截（${statusText}）`, tone: 'fail', isPlainText: true })
  } else if (stage2?.tone === 'err') {
    pathChips.push({ role: '', text: `在第 2 步被安全审核拦截（${statusText}）`, tone: 'fail', isPlainText: true })
  } else if (stage1?.tone === 'err') {
    pathChips.push({ role: '', text: `在第 1 步接入校验拦截（${statusText}）`, tone: 'fail', isPlainText: true })
  }

  // 5-step horizontal stepper
  const steps: TraceStepperItem[] = [
    {
      stage: 1,
      titleKey: 'callTrace.drawer.stages.s1Short',
      tone: stage1 ? stage1.tone : 'unreached',
      sub: stage1
        ? stage1.tone === 'err'
          ? '拦截'
          : `${trace.stage1?.channel_mapped ? '映射' : '直通'} · ${formatMs(stage1.ms)}`
        : '未到达'
    },
    {
      stage: 2,
      titleKey: 'callTrace.drawer.stages.s2Short',
      tone: stage2 ? stage2.tone : 'unreached',
      sub: stage2
        ? stage2.tone === 'off'
          ? '未开启'
          : stage2.tone === 'err'
            ? '拦截'
            : stage2.tone === 'warn'
              ? `标记 · ${formatMs(stage2.ms)}`
              : `已通过 · ${formatMs(stage2.ms)}`
        : '未到达'
    },
    {
      stage: 3,
      titleKey: 'callTrace.drawer.stages.s3Short',
      tone: stage3 ? stage3.tone : 'unreached',
      sub: stage3 ? stage3.stepSub : '未到达'
    },
    {
      stage: 4,
      titleKey: 'callTrace.drawer.stages.s4Short',
      tone: stage4 ? stage4.tone : 'unreached',
      sub: stage4
        ? stage4.rounds.length > 1
          ? `${stage4.rounds.length} 轮选源`
          : `选中 1/${Math.max(1, stage4.rounds[0]?.candidateCount ?? 1)}`
        : '未到达'
    },
    {
      stage: 5,
      titleKey: 'callTrace.drawer.stages.s5Short',
      tone: stage5 ? stage5.tone : 'unreached',
      sub: stage5
        ? stage5.attempts.length > 1
          ? `${stage5.attempts.length} 次 · ${stage5.ms}ms`
          : `${status > 0 ? status : 200} · ${stage5.ms}ms`
        : '未到达'
    }
  ]

  const totalMs = trace.total_ms ?? rowMeta?.durationMs ?? 0

  // Latency breakdown (semantic)
  const gatewayMs = (trace.stage1?.duration_ms ?? 0) + (trace.stage2?.duration_ms ?? 0) + (trace.stage4?.duration_ms ?? 0)
  const latencySegs: TraceLatencySeg[] = [{ label: '网关处理', ms: gatewayMs, color: 'var(--color-text-secondary)' }]
  if (stage3?.qosEnabled) {
    if ((trace.stage3?.wait_ms ?? 0) > 0) {
      latencySegs.push({ label: '并发排队', ms: trace.stage3!.wait_ms, color: 'var(--color-warning)' })
    } else if (stage3.tone === 'err' && (trace.stage3?.duration_ms ?? 0) > 0) {
      latencySegs.push({ label: '并发排队判定', ms: trace.stage3!.duration_ms, color: 'var(--color-error)' })
    }
  }
  if (stage5) {
    const rawAttempts = trace.stage5?.attempts ?? []
    rawAttempts.forEach((a, idx) => {
      if (a.kind !== 'ok') {
        latencySegs.push({
          label: rawAttempts.length > 1 ? `第 ${idx + 1} 次失败` : a.kind === 'cancel' ? '断开前耗时' : '上游失败',
          ms: a.total_ms ?? 0,
          color: a.kind === 'cancel' ? 'var(--color-text-placeholder)' : 'var(--color-error)'
        })
      } else if (a.ttft_ms != null) {
        const streamMs = a.stream_ms ?? Math.max(0, (a.total_ms ?? 0) - a.ttft_ms)
        latencySegs.push({ label: '上游首字 (TTFT)', ms: a.ttft_ms, color: 'var(--color-primary)' })
        latencySegs.push({ label: '流式生成', ms: streamMs, color: 'var(--color-primary-border)' })
      } else {
        latencySegs.push({ label: '上游处理', ms: a.total_ms ?? 0, color: 'var(--color-primary)' })
      }
    })
  }
  const accountedMs = latencySegs.reduce((sum, seg) => sum + Math.max(0, seg.ms), 0)
  const overheadMs = totalMs - accountedMs
  if (overheadMs > 0) {
    latencySegs.push({ label: '鉴权与收尾', ms: overheadMs, color: 'var(--color-text-placeholder)' })
  }

  // Scheme A default expanded
  const abnormalStages: number[] = []
  if (stage1 && (stage1.tone === 'warn' || stage1.tone === 'err')) abnormalStages.push(1)
  if (stage2 && (stage2.tone === 'warn' || stage2.tone === 'err')) abnormalStages.push(2)
  if (stage3 && (stage3.tone === 'warn' || stage3.tone === 'err' || (trace.stage3?.wait_ms ?? 0) > 0)) abnormalStages.push(3)
  if (stage4 && (stage4.tone === 'warn' || stage4.tone === 'err' || stage4.rounds.length > 1)) abnormalStages.push(4)
  if (stage5 && (stage5.tone === 'warn' || stage5.tone === 'err' || stage5.attempts.length > 1)) abnormalStages.push(5)

  let defaultExpanded: number[]
  if (abnormalStages.length > 0) {
    defaultExpanded = abnormalStages
  } else {
    defaultExpanded = [4, 5].filter((n) => (n === 4 ? !!stage4 : !!stage5))
  }

  let abortBanner = ''
  if (cleanText(trace.short_circuit)) {
    abortBanner = cleanText(trace.short_circuit)
      .replace(/^Stage\s*(\d)\s*/i, '第 $1 步')
      .replace(/QoS\s*拒载/i, '并发准入拒载')
      .replace(/第\s*3\s*步计费预检拦截/, '第 3 步额度预检拦截')
  }

  const unreachedLabels: string[] = []
  if (!stage2) unreachedLabels.push('2. 安全审核')
  if (!stage3) unreachedLabels.push('3. 准入预检')
  if (!stage4) unreachedLabels.push('4. 路由选源')
  if (!stage5) unreachedLabels.push('5. 上游调用')
  const endNote =
    abortBanner && unreachedLabels.length > 0 ? `后续步骤（${unreachedLabels.join('、')}）因请求提前终止，未执行` : ''

  const streamLabel =
    rowMeta?.stream === true ? '流式' : rowMeta?.stream === false ? '非流式' : stage5?.attempts.some((a) => a.latencyDetail.includes('首字 ')) ? '流式' : ''

  return {
    requestId: trace.request_id,
    statusText,
    statusTone,
    extraPills,
    createdAt: trace.created_at || rowMeta?.createdAt || '',
    caller: cleanText(rowMeta?.caller),
    apiKey: cleanText(rowMeta?.apiKey),
    streamLabel,
    totalMs,
    pathChips,
    pathNote,
    steps,
    abortBanner,
    latencySegs,
    defaultExpanded,
    endNote,
    stage1,
    stage2,
    stage3,
    stage4,
    stage5
  }
}
