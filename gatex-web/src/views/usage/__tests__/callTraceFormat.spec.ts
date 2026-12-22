import { describe, expect, it } from 'vitest'
import type { CallTraceRecord } from '@/api/callTrace'
import { buildTraceViewModel } from '../callTraceFormat'

describe('callTraceFormat backward compatibility & v2 mapping', () => {
  it('normalizes legacy direct trace jargon into plain Chinese with Scheme A defaults', () => {
    const legacyDirect: CallTraceRecord = {
      request_id: 'legacy-direct-1',
      native_user_id: 7,
      api_key_id: 3,
      requested_model: 'qwen-small',
      routing_mode: 'ModeDefault',
      status_code: 200,
      total_ms: 1506,
      created_at: '2026-12-14T09:24:12Z',
      stage1: {
        duration_ms: 0,
        tone: 'ok',
        summary: '入口解析直通',
        requested_model: 'qwen-small',
        channel_mapped: false,
        billing_source: 'requested',
        composite_matched: false,
        endpoint: '/v1/chat/completions',
        allowlist_status: '未开启限制'
      },
      stage2: {
        duration_ms: 0,
        tone: 'ok',
        summary: '安全审核放行',
        enabled: true,
        cyber_session_blocked: false,
        moderation_mode: 'legacy',
        moderation_action: 'pass',
        moderation_detail: '未触发内容审核拦截',
        prompt_guard_mode: 'off',
        prompt_guard_decision: 'allow',
        prompt_guard_detail: '未启用提示词审计'
      },
      stage3: {
        duration_ms: 0,
        tone: 'ok',
        summary: 'Legacy 放行 (QoS 未启用) · 队列 default',
        queue_code: 'default',
        is_vip: false,
        mode: 'off',
        path: 'legacy_off',
        wait_ms: 0,
        billing_checked: true,
        billing_ok: true,
        billing_detail: '资格与在途余额预检 通过'
      },
      stage4: {
        duration_ms: 0,
        tone: 'ok',
        summary: 'ModeDefault · 评估完成',
        rounds: [
          {
            label: '第 1 轮 · 主源池 (qwen-small)',
            pool_tag: '主源池',
            mode: 'ModeDefault',
            formula: 'Priority ASC → Sticky → LoadRate ASC → ErrorRate ASC → Random',
            candidate_count: 1,
            pipeline: [
              { name: '1. 安全与密级', val: '直通 (1)' },
              { name: '2. VIP 快通道', val: '未触发' },
              { name: '3. 主备隔离', val: '主源池 1' },
              { name: '4. TTFT P99', val: '未启用' },
              { name: '5. 粘性与最终', val: '无粘性 · 候选 1', final: true }
            ],
            candidates: [
              {
                account_id: 1,
                account_name: 'qwen3-0-6b',
                status: 'selected',
                priority: 'P1 · openai',
                metric1: 'Load 0%',
                metric2: 'Err 0.0%',
                reason: '同优先级唯一候选'
              }
            ]
          }
        ]
      },
      stage5: {
        duration_ms: 1506,
        tone: 'ok',
        summary: '共执行 1 次',
        attempts: [
          {
            index: 1,
            pool: '主源池',
            account_id: 1,
            account_name: 'qwen3-0-6b',
            kind: 'ok',
            http_status: '200 OK',
            upstream_model: 'qwen3-0-6b',
            endpoint: '/v1/chat/completions',
            total_ms: 1506,
            cyber_policy: '无',
            decision_tone: 'ok',
            decision_title: '转发成功',
            decision_detail: '上游正常响应并完成用量入账'
          }
        ]
      }
    }

    const vm = buildTraceViewModel(legacyDirect, { caller: '张三（研发）', apiKey: 'k1', stream: false }, false)

    // Scheme A default expansion for normal direct request: [4, 5]
    expect(vm.defaultExpanded).toEqual([4, 5])
    expect(vm.streamLabel).toBe('非流式')
    expect(vm.pathChips.map((c) => `${c.role}:${c.text}`)).toEqual(['模型:qwen-small', '节点:qwen3-0-6b（200 成功）'])
    expect(vm.pathChips[1]).toMatchObject({
      role: '节点',
      text: 'qwen3-0-6b（200 成功）',
      name: 'qwen3-0-6b',
      statusNote: '（200 成功）',
      tone: 'ok'
    })
    expect(vm.pathNote).toBe('实发模型 qwen3-0-6b')

    // Stage 1: hide mapping/composite for direct
    expect(vm.stage1?.isAdvanced).toBe(false)
    expect(vm.stage1?.summary).toContain('无渠道改写')
    expect(vm.stage1?.billingNote).toContain('无渠道改写')

    // Stage 2: prompt guard off collapses cleanly, no allow (off)
    expect(vm.stage2?.enabled).toBe(true)
    expect(vm.stage2?.checks.map((c) => c.name)).toEqual(['内容审核', '会话安全封禁'])
    expect(vm.stage2?.disabledNote).toBe('未启用项：提示词审计')

    // Stage 3: hides default queue when QoS off
    expect(vm.stage3?.qosEnabled).toBe(false)
    expect(vm.stage3?.summary).toBe('并发排队未开启 · 额度预检通过')
    expect(vm.stage3?.stepSub).toBe('直通 · 预检通过')
    expect(vm.stage3?.queueName).toBe('')

    // Stage 4: Chinese strategy, normalized metrics, platform, and neutral pool badge
    expect(vm.stage4?.rounds[0].strategyName).toBe('默认亲和均衡')
    expect(vm.stage4?.rounds[0].strategyHelp).not.toContain('LoadRate')
    expect(vm.stage4?.rounds[0].activeFilters).toContainEqual({ text: '主源池 1', tone: 'neutral' })
    expect(vm.stage4?.rounds[0].candidates[0].prio).toBe('P1 · OpenAI')
    expect(vm.stage4?.rounds[0].candidates[0].m1).toBe('0%')
    expect(vm.stage4?.rounds[0].candidates[0].m2).toBe('0.0%')
    expect(vm.stage4?.rounds[0].candidates[0].reason).toBe('同优先级唯一可用节点')

    // Stage 5: omits redundant ok footer & CyberPolicy='无', shows non-stream & account-level mapping; latency closes cleanly
    const att = vm.stage5!.attempts[0]
    expect(att.poolTone).toBe('neutral')
    expect(att.decisionText).toBe('')
    expect(att.cyberPolicy).toBe('')
    expect(att.modelDiffNote).toBe('账号级映射')
    expect(att.latencyDetail).toBe('总计 1506ms（非流式）')
    expect(vm.latencySegs.find((s) => s.label === '鉴权与收尾')).toBeUndefined()
  })

  it('normalizes legacy prompt guard, shadow QoS, Band 0, SWRR, and 499 cancel traces', () => {
    const legacyComplex: CallTraceRecord = {
      request_id: 'legacy-complex-1',
      native_user_id: 8,
      api_key_id: 9,
      requested_model: 'gpt-5.4',
      routing_mode: 'ModeTTFT',
      status_code: 499,
      total_ms: 520,
      created_at: '2026-12-14T10:00:00Z',
      stage2: {
        duration_ms: 12,
        tone: 'warn',
        summary: '安全审核标记放行 (Flagged)',
        enabled: true,
        cyber_session_blocked: false,
        moderation_mode: 'off',
        moderation_action: 'pass',
        prompt_guard_mode: 'prompt_guard',
        prompt_guard_decision: 'flag',
        prompt_guard_detail: '决策=flag · 风险=high · 动作=warn · 命中: injection,pii'
      },
      stage3: {
        duration_ms: 8,
        tone: 'warn',
        summary: 'Shadow 命中限流阈值 (未拦截)',
        queue_code: 'realtime',
        is_vip: true,
        mode: 'shadow',
        path: 'shadow_would_wait',
        wait_ms: 0,
        queue_used: 5,
        queue_min_slots: 2,
        queue_max_slots: 10,
        pool_used: 12,
        pool_capacity: 20,
        hard_reserve_note: '已启用硬预留（保底额度独占锁定）',
        overflow_policy: 'fallback',
        billing_checked: true,
        billing_ok: true
      },
      stage4: {
        duration_ms: 5,
        tone: 'ok',
        summary: '',
        rounds: [
          {
            label: '第 1 轮 · 主源池',
            pool_tag: '主源池',
            mode: 'ModeTTFT',
            formula: 'Priority ASC → Probe → TTFT EWMA Band (ε=15%)',
            candidate_count: 2,
            candidates: [
              {
                account_id: 10,
                account_name: 'p1',
                status: 'selected',
                priority: 'P1 · anthropic',
                metric1: '185ms · Band 0',
                metric2: 'Load 40% · Err 0.5%',
                reason: 'TTFT Band 0 (min=185ms, ε=15%)'
              },
              {
                account_id: 11,
                account_name: 'p2',
                status: 'excluded',
                priority: 'P2 · openai',
                metric1: 'w=10 · credit 4.0→-2.0',
                metric2: '-',
                reason: '跨境区域硬过滤剔除 (region=external)'
              }
            ]
          }
        ]
      },
      stage5: {
        duration_ms: 495,
        tone: 'err',
        summary: '客户端断开',
        attempts: [
          {
            index: 1,
            pool: '主源池',
            account_id: 10,
            account_name: 'p1',
            kind: 'cancel',
            http_status: '499',
            upstream_model: 'gpt-5.4',
            endpoint: '/v1/messages',
            total_ms: 495,
            decision_tone: 'cancel',
            decision_title: '客户端主动断开',
            decision_detail: '下游连接断开，中止后续切换'
          }
        ]
      }
    }

    const vm = buildTraceViewModel(legacyComplex, null, false)
    expect(vm.statusText).toBe('客户端断开 499')
    expect(vm.stage2?.checks.find((c) => c.name === '提示词审计')?.desc).toBe('风险等级：高风险 · 执行风险标记 · 命中规则：injection、pii')
    expect(vm.stage3?.isShadow).toBe(true)
    expect(vm.stage3?.pathText).toBe('观察模式命中阈值（未拦截）')
    expect(vm.stage3?.overflowText).toBe('排队超时切备源')
    expect(vm.stage3?.meter?.note).toBe('观察模式（仅统计不拦截）')
    expect(vm.stage4?.rounds[0].candidates[0].prio).toBe('P1 · Anthropic')
    expect(vm.stage4?.rounds[0].candidates[0].m1).toBe('185ms · 第 1 档')
    expect(vm.stage4?.rounds[0].candidates[0].m2).toBe('负载 40% · 错误 0.5%')
    expect(vm.stage4?.rounds[0].candidates[0].reason).toBe('TTFT 第 1 档（同档最优 185ms，容差 15%）')
    expect(vm.stage4?.rounds[0].candidates[1].m1).toBe('权重 10（调度分 4.0→-2.0）')
    expect(vm.stage4?.rounds[0].candidates[1].reason).toBe('非内网节点，按内网隔离排除')
    expect(vm.stage5?.attempts[0].decisionText).toBe('客户端提前断开连接，网关已中止转发（非上游节点故障）')
    expect(vm.defaultExpanded).toEqual([2, 3, 5])
  })

  it('distinguishes composite unmapped channel label, cross-model fallback note, and latency overhead closure', () => {
    const sample: CallTraceRecord = {
      request_id: 'polish-1',
      native_user_id: 1,
      api_key_id: 4,
      requested_model: 'qwen-small',
      routing_mode: 'ModeDefault',
      status_code: 200,
      total_ms: 76,
      created_at: '2026-12-14T11:43:04Z',
      stage1: {
        duration_ms: 2,
        tone: 'ok',
        summary: '复合分组 → OpenAI',
        requested_model: 'qwen-small',
        channel_mapped: false,
        billing_source: 'requested',
        composite_matched: true,
        target_platform: 'openai',
        upstream_model: 'qwen-small',
        endpoint: '/v1/chat/completions',
        allowlist_status: '已通过分组模型白名单'
      },
      stage4: {
        duration_ms: 0,
        tone: 'ok',
        summary: '默认亲和均衡 · 选中 backup-node',
        rounds: [
          {
            label: '第 2 轮 · 跨模型备源池',
            pool_tag: '跨模型备源池',
            mode: 'FallbackOrder',
            formula: '',
            candidate_count: 1,
            candidates: [
              {
                account_id: 3,
                account_name: 'backup-node',
                status: 'selected',
                priority: 'P1 · openai',
                metric1: '0%',
                metric2: '0.0%',
                reason: '跨模型备源兜底选中'
              }
            ]
          }
        ]
      },
      stage5: {
        duration_ms: 57,
        tone: 'ok',
        summary: '成功（200）· backup-node',
        attempts: [
          {
            index: 1,
            pool: '跨模型备源池',
            account_id: 3,
            account_name: 'backup-node',
            kind: 'ok',
            http_status: '200 OK',
            upstream_model: 'qwen3-fallback',
            endpoint: '/v1/chat/completions',
            total_ms: 57,
            decision_tone: 'ok',
            decision_title: '转发成功',
            decision_detail: '跨模型备源响应完成'
          }
        ]
      }
    }

    const vm = buildTraceViewModel(sample, { stream: false }, false)
    expect(vm.stage1?.isAdvanced).toBe(true)
    expect(vm.stage1?.mappingText).toBe('无渠道改写（按原模型调度）')
    expect(vm.stage5?.attempts[0].poolTone).toBe('amber')
    expect(vm.stage5?.attempts[0].modelDiffNote).toBe('跨模型兜底')
    expect(vm.latencySegs).toEqual([
      { label: '网关处理', ms: 2, color: 'var(--color-text-secondary)' },
      { label: '上游处理', ms: 57, color: 'var(--color-primary)' },
      { label: '鉴权与收尾', ms: 17, color: 'var(--color-text-placeholder)' }
    ])
    expect(vm.latencySegs.some((s) => s.color === 'var(--color-success)')).toBe(false)
  })

  it('uses Blueprint blue-gray colors for streaming latency and keeps hit primary pool badge neutral', () => {
    const streamTrace: CallTraceRecord = {
      request_id: 'stream-blue-1',
      native_user_id: 1,
      api_key_id: 2,
      requested_model: 'qwen-small',
      routing_mode: 'ModeDefault',
      status_code: 200,
      total_ms: 420,
      created_at: '2026-12-15T08:00:00Z',
      stage1: { duration_ms: 2, tone: 'ok', summary: '', requested_model: 'qwen-small', channel_mapped: false, composite_matched: false },
      stage4: {
        duration_ms: 3,
        tone: 'ok',
        summary: '',
        rounds: [
          {
            label: '第 1 轮 · 主源池',
            pool_tag: '主源池',
            mode: 'ModeDefault',
            formula: '',
            candidate_count: 1,
            pipeline: [{ name: '3. 主备隔离', val: '主源池 1', hit: true }],
            candidates: []
          }
        ]
      },
      stage5: {
        duration_ms: 415,
        tone: 'ok',
        summary: '',
        attempts: [
          {
            index: 1,
            pool: '主源池',
            account_id: 1,
            account_name: 'qwen3-0-6b',
            kind: 'ok',
            http_status: '200 OK',
            upstream_model: 'qwen3-0-6b',
            endpoint: '/v1/chat/completions',
            ttft_ms: 120,
            stream_ms: 295,
            total_ms: 415,
            decision_tone: 'ok',
            decision_title: '转发成功',
            decision_detail: '流式响应完成'
          }
        ]
      }
    }

    const vm = buildTraceViewModel(streamTrace, { stream: true }, false)
    expect(vm.stage4?.rounds[0].activeFilters).toContainEqual({ text: '主源池 1', tone: 'neutral' })
    expect(vm.stage5?.attempts[0].poolTone).toBe('neutral')
    expect(vm.latencySegs).toEqual([
      { label: '网关处理', ms: 5, color: 'var(--color-text-secondary)' },
      { label: '上游首字 (TTFT)', ms: 120, color: 'var(--color-primary)' },
      { label: '流式生成', ms: 295, color: 'var(--color-primary-border)' }
    ])
    expect(vm.latencySegs.some((s) => s.color === 'var(--color-success)')).toBe(false)
  })

  it('formats Phase 2 QoS rejection paths and billing_multiplier', () => {
    const base = {
      request_id: 'p2-1',
      native_user_id: 1,
      api_key_id: 2,
      requested_model: 'gpt-5',
      routing_mode: 'ModeDefault',
      status_code: 429,
      total_ms: 5,
      created_at: '2026-12-19T12:00:00Z'
    }

    const cases: Array<[string, number | undefined, string, string]> = [
      ['rejected_fail_fast', 1.5, '满额快速拒载（429）', '1.5x 高优'],
      ['rejected_l1_key_limit', 1, '单 Key 并发达上限（429）', '1.0x 标准'],
      ['rejected_l1_user_limit', 0.5, '单用户并发达上限（429）', '0.5x 经济'],
      ['rejected_fail_fast', 1.25, '满额快速拒载（429）', '1.25x 自定义'],
      ['rejected_fail_fast', 2, '满额快速拒载（429）', '2.0x 自定义'],
      ['shadow_fail_fast', undefined, '观察模式命中阈值（未拦截）', ''],
      ['shadow_user_would_block', 1.5, '观察模式命中阈值（未拦截）', '1.5x 高优']
    ]

    for (const [path, mult, expectedText, expectedMult] of cases) {
      const vm = buildTraceViewModel(
        {
          ...base,
          stage3: {
            duration_ms: 1,
            tone: path.startsWith('shadow_') ? 'warn' : 'err',
            summary: '',
            queue_code: 'realtime',
            is_vip: false,
            mode: path.startsWith('shadow_') ? 'shadow' : 'enforce',
            path,
            wait_ms: 0,
            billing_checked: true,
            billing_ok: true,
            billing_multiplier: mult
          }
        },
        null,
        false
      )
      expect(vm.stage3?.pathText, path).toContain(expectedText)
      expect(vm.stage3?.billingMultiplierText ?? '', path).toBe(expectedMult)
    }
  })
})
