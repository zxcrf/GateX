import type { CallTraceRecord, CallTraceSamplingMode, CallTraceSettings, CallTraceView } from '../callTrace'

export interface CallTraceMockCtx {
  actor: (c: { headers: unknown }) => { memberId: number; nativeId: number; platform: boolean; role: string; teamId: number }
  fail: (status: number, reason: string, message: string) => never
}

let samplingMode: CallTraceSamplingMode = 'abnormal'
const customRecords = new Map<string, CallTraceRecord>()

export function resetCallTraceData(): void {
  samplingMode = 'abnormal'
  customRecords.clear()
}

export function setMockCallTraceSamplingMode(mode: CallTraceSamplingMode): void {
  samplingMode = mode
}

export function setMockCallTraceRecord(rec: CallTraceRecord): void {
  customRecords.set(rec.request_id.replace(/^client:/, '').trim(), rec)
}

function buildDefaultTrace(requestId: string): CallTraceRecord {
  return {
    request_id: requestId,
    native_user_id: 1004,
    api_key_id: 11,
    group_id: 2,
    requested_model: 'gpt-5.4',
    routing_mode: 'ModeTTFT',
    status_code: 200,
    total_ms: 1420,
    created_at: new Date(Date.now() - 120_000).toISOString(),
    outcome_pills: [
      { text: '归属队列: realtime', tone: 'blue' },
      { text: '策略: ModeTTFT', tone: 'slate' },
      { text: '尝试 2 次', tone: 'amber' },
      { text: 'HTTP 200', tone: 'green' }
    ],
    timeline: [
      { label: '入口解析', ms: 6, color: '#64748b' },
      { label: '安全审核', ms: 18, color: '#7c3aed' },
      { label: 'QoS 准入', ms: 240, color: '#f59e0b' },
      { label: '路由决策', ms: 12, color: '#2563eb' },
      { label: '主源池 #1', ms: 310, color: '#ef4444' },
      { label: '主源池 #2', ms: 834, color: '#10b981' }
    ],
    stage1: {
      duration_ms: 6,
      tone: 'ok',
      summary: '渠道映射 → gpt-5.4 · 复合平台(openai)',
      requested_model: 'gpt-5.4',
      channel_mapped: true,
      channel_id: 3,
      mapped_model: 'gpt-5.4',
      billing_source: 'channel_mapped',
      composite_matched: true,
      composite_source: 'explicit',
      target_platform: 'openai',
      upstream_model: 'gpt-5.4',
      endpoint: '/v1/chat/completions',
      composite_detail: '目标平台: openai · 上游模型: gpt-5.4 (来源: explicit)',
      allowlist_status: '已通过白名单'
    },
    stage2: {
      duration_ms: 18,
      tone: 'ok',
      summary: '安全审核放行',
      enabled: true,
      cyber_session_blocked: false,
      moderation_mode: 'legacy',
      moderation_action: 'pass',
      moderation_detail: '未触发内容审核拦截',
      prompt_guard_mode: 'prompt_guard',
      prompt_guard_decision: 'allow',
      prompt_guard_detail: '决策=pass · 风险=low · 动作=Allow'
    },
    stage3: {
      duration_ms: 240,
      tone: 'warn',
      summary: '排队后准入放行 (等待 240ms, 排位 #2)',
      queue_id: 1,
      queue_code: 'realtime',
      is_vip: false,
      mode: 'enforce',
      level: 'l2_model',
      path: 'queued_admit',
      path_tone: 'amber',
      wait_ms: 240,
      max_wait_ms: 10000,
      rank: 2,
      queue_used: 9,
      queue_min_slots: 6,
      queue_max_slots: 12,
      pool_used: 18,
      pool_capacity: 24,
      hard_reserve_note: '已启用硬预留（保底额度独占锁定）',
      overflow_policy: 'retry_pool',
      billing_checked: true,
      billing_ok: true,
      billing_detail: '资格与在途余额预检 通过'
    },
    stage4: {
      duration_ms: 12,
      tone: 'warn',
      summary: 'ModeTTFT · 2 轮选号（切源后重排）',
      rounds: [
        {
          label: '第 1 轮 · 主源池 (gpt-5.4)',
          pool_tag: '主源池',
          model_code: 'gpt-5.4',
          mode: 'ModeTTFT',
          formula: 'Priority ASC → Probe → TTFT EWMA Band (ε=15%) → Sticky → LoadRate ASC',
          candidate_count: 3,
          pipeline: [
            { name: '1. 安全与密级', val: '直通 (3)' },
            { name: '2. VIP 快通道', val: '未触发' },
            { name: '3. 主备隔离', val: '主源池 2', hit: true },
            { name: '4. TTFT P99', val: '健康正常 (2)' },
            { name: '5. 粘性与最终', val: '无粘性 · 候选 2', final: true }
          ],
          candidates: [
            { account_id: 101, account_name: 'openai-primary-a', status: 'selected', priority: 'P1 · openai', metric1: '185ms · Band 0', metric2: 'Load 40% · Err 0.0%', reason: 'TTFT Band 0 (min=185ms, ε=15%)' },
            { account_id: 102, account_name: 'openai-primary-b', status: 'backup', priority: 'P1 · openai', metric1: '205ms · Band 0', metric2: 'Load 55% · Err 0.5%', reason: 'TTFT Band 0 · 负载 55%' },
            { account_id: 103, account_name: 'openai-backup-c', status: 'excluded', priority: 'P2 · openai', metric1: 'Load 10%', metric2: '-', reason: '仅备源节点隔离 (非主源池)' }
          ]
        },
        {
          label: '第 2 轮 · 主源池 (gpt-5.4)',
          pool_tag: '主源池',
          model_code: 'gpt-5.4',
          mode: 'ModeTTFT',
          formula: 'Priority ASC → Probe → TTFT EWMA Band (ε=15%) → Sticky → LoadRate ASC',
          candidate_count: 2,
          pipeline: [
            { name: '1. 安全与密级', val: '直通 (2)' },
            { name: '2. VIP 快通道', val: '未触发' },
            { name: '3. 主备隔离', val: '主源池 1', hit: true },
            { name: '4. TTFT P99', val: '健康正常 (1)' },
            { name: '5. 粘性与最终', val: '无粘性 · 候选 1', final: true }
          ],
          candidates: [
            { account_id: 102, account_name: 'openai-primary-b', status: 'selected', priority: 'P1 · openai', metric1: '205ms · Band 0', metric2: 'Load 55% · Err 0.5%', reason: '同优先级唯一候选' }
          ]
        }
      ]
    },
    stage5: {
      duration_ms: 1144,
      tone: 'warn',
      summary: '共执行 2 次',
      attempts: [
        {
          index: 1,
          pool: '主源池',
          account_id: 101,
          account_name: 'openai-primary-a',
          kind: 'fail',
          http_status: 'HTTP 502',
          upstream_model: 'gpt-5.4',
          endpoint: '/v1/chat/completions',
          total_ms: 310,
          cyber_policy: '无',
          decision_tone: 'retry',
          decision_title: '拉黑切下一账号 (1/3)',
          decision_detail: '上游 HTTP 502 (upstream_error)，加入本请求排除表并重新选号'
        },
        {
          index: 2,
          pool: '主源池',
          account_id: 102,
          account_name: 'openai-primary-b',
          kind: 'ok',
          http_status: '200 OK',
          banner: '已排除失败账号 openai-primary-a，切源成功',
          upstream_model: 'gpt-5.4',
          endpoint: '/v1/chat/completions',
          ttft_ms: 215,
          stream_ms: 619,
          total_ms: 834,
          cyber_policy: '无',
          decision_tone: 'ok',
          decision_title: '转发成功',
          decision_detail: '上游正常响应并完成用量入账'
        }
      ]
    }
  }
}

function redactForTeam(rec: CallTraceRecord): CallTraceRecord {
  const copy = JSON.parse(JSON.stringify(rec)) as CallTraceRecord
  if (copy.stage1?.composite_matched) {
    copy.stage1.composite_detail = ''
    copy.stage1.target_platform = ''
    copy.stage1.upstream_model = ''
  }
  if (copy.stage4?.rounds) {
    copy.stage4.rounds = copy.stage4.rounds.map((r) => ({ ...r, candidates: [] }))
  }
  if (copy.stage5?.attempts) {
    copy.stage5.attempts = copy.stage5.attempts.map((a) => ({
      ...a,
      account_id: 0,
      account_name: a.account_name ? `${a.account_name.slice(0, 3)}***` : '***'
    }))
  }
  return copy
}

function settingsView(): CallTraceSettings {
  return {
    sampling_mode: samplingMode,
    slow_threshold_ms: 5000,
    retention_days: 7,
    stats: { enqueued: 128, written: 128, dropped: 0, errors: 0 }
  }
}

function extractRequestId(url?: string): string {
  const clean = String(url ?? '').split('?')[0]
  const idx = clean.lastIndexOf('/call-traces/')
  if (idx < 0) return ''
  return decodeURIComponent(clean.slice(idx + '/call-traces/'.length)).replace(/^client:/, '').trim()
}

export function callTraceRoutes(ctx: CallTraceMockCtx) {
  const requirePlatform = (c: { headers: unknown }) => {
    const a = ctx.actor(c)
    if (!a.platform) ctx.fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
    return a
  }

  return {
    'GET /gatex/admin/call-trace/settings': (c: { headers: unknown }): CallTraceSettings => {
      requirePlatform(c)
      return settingsView()
    },
    'PUT /gatex/admin/call-trace/settings': (c: { headers: unknown }, body: unknown): CallTraceSettings => {
      requirePlatform(c)
      const mode = String((body as { sampling_mode?: unknown } | null)?.sampling_mode ?? '').trim()
      if (mode !== 'all' && mode !== 'abnormal' && mode !== 'off') {
        ctx.fail(400, 'GATEX_CALL_TRACE_INVALID_SAMPLING_MODE', 'sampling_mode must be all, abnormal, or off')
      }
      samplingMode = mode
      return settingsView()
    },
    'GET /gatex/admin/call-traces/:request_id': (c: { url?: string; headers: unknown }): CallTraceView => {
      requirePlatform(c)
      const reqId = extractRequestId(c.url)
      if (reqId === 'req-expired') {
        return { found: false, expired: true, redacted: false, retention_days: 7 }
      }
      const trace = customRecords.get(reqId) ?? buildDefaultTrace(reqId)
      return { found: true, expired: false, redacted: false, retention_days: 7, trace }
    },
    'GET /gatex/team/call-traces/:request_id': (c: { url?: string; headers: unknown }): CallTraceView => {
      const a = ctx.actor(c)
      if (!a.platform && a.role !== 'team_admin') {
        ctx.fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
      }
      const reqId = extractRequestId(c.url)
      if (reqId === 'req-cross-team') {
        ctx.fail(403, 'GATEX_CALL_TRACE_FORBIDDEN', 'call trace belongs to another team')
      }
      if (reqId === 'req-expired') {
        return { found: false, expired: true, redacted: true, retention_days: 7 }
      }
      const trace = customRecords.get(reqId) ?? buildDefaultTrace(reqId)
      return { found: true, expired: false, redacted: true, retention_days: 7, trace: redactForTeam(trace) }
    }
  }
}
