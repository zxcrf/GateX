import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { resetAutoRouterData, setMockAutoRouterCatalog } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, putAutoRouterConfig } from '@/api/autoRouter'
import { i18n } from '@/i18n'
import AutoRouterView from '../AutoRouterView.vue'
import { translateDegradedReason, translateDryRunPath, translateDryRunReason } from '../auto-router/dryRunReason'
import { $, $$, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const text = (sel: string) => $(sel)?.textContent?.trim() ?? ''

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(AutoRouterView, '/platform/auto-router', 'admin@gatex.dev', 0, '/platform/auto-router', setup)
  await waitFor(() => !!$('[data-test=ar-status]'))
  await flushPromises()
  return r
}

async function openSandbox() {
  click($('[data-test=ar-sandbox-open]'))
  await waitFor(() => !!$('[data-test=ar-sandbox-panel]'))
  click($('[data-test=ar-sandbox-tab-dry-run]'))
  await waitFor(() => text('[data-test=ar-run-group]').includes('Claude 标准') || !!$('[data-test=ar-run-group-fallback]'))
  await flushPromises()
}

async function openMore() {
  click($('[data-test=ar-run-more-toggle]'))
  await flushPromises()
}

function fillDryRun(prompt = 'hello') {
  setInput($('[data-test=ar-run-prompt] textarea') as HTMLTextAreaElement, prompt)
}

/**
 * Answer the next dry-run with a crafted backend response, so a test can pin the
 * Slice-3 shapes (shadow path, candidate priority / source / soft skip) the mock
 * backend only produces for its own scenarios.
 */
function mockDryRun(
  steps: {
    step1?: Record<string, unknown>
    step2?: Array<Record<string, unknown>>
    step3?: Record<string, unknown>
    warnings?: string[]
  } = {}
) {
  setMockFault({
    method: 'POST',
    path: '/gatex/admin/auto-router/dry-run',
    status: 200,
    times: 1,
    body: {
      code: 0,
      message: 'success',
      data: {
        mode: 'active',
        simulated_mode: 'active',
        generation: 'mock-test',
        draft: false,
        public_group_projected: false,
        steps: {
          step1: { path: 'heuristic', reason: 'heuristic:simple', tier: 'balanced', latency_ms: 1.2, ...steps.step1 },
          step2: steps.step2 ?? [],
          step3: { profile: 'auto', selected_model: '', tier: 'balanced', reason: 'ok', ...steps.step3 }
        },
        warnings: steps.warnings ?? []
      }
    }
  })
}

/** Pick a group by its option label, or type a numeric id when it is not in the list. */
async function selectGroup(id: string) {
  click(document.getElementById('ar-run-group'))
  await waitFor(() => !!document.querySelector('.select-search-input'))
  const search = document.querySelector('.select-search-input') as HTMLInputElement
  setInput(search, id)
  await flushPromises()
  const option = $$('[role=option]').find((o) => o.textContent?.includes(`#${id}`) || o.textContent?.includes(`"${id}"`))
  click(option)
  await flushPromises()
}

beforeEach(() => {
  resetAutoRouterData()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  vi.restoreAllMocks()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('AutoRouter sandbox · Tab A (dry-run)', () => {
  it('opens on the 12-scenario diagnose tab by default and fills dry-run presets', async () => {
    await mount()
    click($('[data-test=ar-sandbox-open]'))
    await waitFor(() => !!$('[data-test=ar-sandbox-panel]'))
    expect($('[data-test=ar-sandbox-tab-diagnose]')?.getAttribute('aria-selected')).toBe('true')

    click($('[data-test=ar-sandbox-tab-dry-run]'))
    await waitFor(() => !!$('[data-test=ar-run-preset-toolCall]'))
    click($('[data-test=ar-run-preset-toolCall]'))
    await flushPromises()
    expect(($('[data-test=ar-run-prompt] textarea') as HTMLTextAreaElement).value).toContain('24 小时订单失败率')
  })

  it('runs a simulation and shows the three steps', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))

    expect(text('[data-test=ar-run-conclusion]')).toContain('最终调用模型')
    expect(text('[data-test=ar-run-final-model]')).toBe('gpt-4o')
    expect(text('[data-test=ar-run-simulated-mode]')).toBe('正式分流')
    expect($('[data-test=ar-run-shadow]')).toBeNull()
    expect($('[data-test=ar-run-step1]')).not.toBeNull()
    expect(text('[data-test=ar-run-path]')).toContain('启发式规则')
    expect(text('[data-test=ar-run-tier]')).toContain('均衡档')
    expect(text('[data-test=ar-run-reason]')).toContain('启发式规则（简单请求）')
    expect(text('[data-test=ar-run-latency]')).toContain('ms')
    expect($$('[data-test=ar-run-candidate]')).toHaveLength(2)
    expect(text('[data-test=ar-run-selected]')).toBe('gpt-4o')
    expect($('[data-test=ar-run-draft-used]')).toBeNull()
    expect($('[data-test=ar-run-projected]')).toBeNull()
  })

  it('sends draft_config only when the draft switch is on, and marks the result', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    await flushPromises()

    // Off: no draft_config in the request.
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    let calls = cap.where('POST', '/auto-router/dry-run')
    expect(calls).toHaveLength(1)
    expect(calls[0].body).not.toHaveProperty('draft_config')
    expect($('[data-test=ar-run-draft-used]')).toBeNull()

    // On: the page's draft is sent and the result says so.
    click($('[data-test=ar-run-use-draft]'))
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-draft-used]'))
    calls = cap.where('POST', '/auto-router/dry-run')
    expect(calls).toHaveLength(2)
    expect(calls[1].body).toHaveProperty('draft_config')
    expect((calls[1].body as { draft_config: { profiles: unknown[] } }).draft_config.profiles).toHaveLength(4)
  })

  it('marks public_group_projected when a user_id is given', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    setInput($('[data-test=ar-run-user]') as HTMLInputElement, '42')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect($('[data-test=ar-run-projected]')).not.toBeNull()
    expect(text('[data-test=ar-run-projected]')).toContain('授权投影')
  })

  it('shows the shadow comparison when the mode override is shadow', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = { ...state.config, shadow_fallback_models: ['gpt-4o'] }
      await putAutoRouterConfig(cfg, state.version)
    })
    await openSandbox()
    fillDryRun()
    await openMore()
    await pickOption('ar-run-mode-override', '影子观察')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))
    expect(text('[data-test=ar-run-shadow-kind]')).toContain('影子观察（跟随全局）')
    expect(text('[data-test=ar-run-shadow-fallback]')).toBe('gpt-4o')
    expect(text('[data-test=ar-run-shadow-selected]')).toBe('gpt-4o')
    expect(text('[data-test=ar-run-shadow]')).toContain('兜底可用')
    expect(text('[data-test=ar-run-shadow]')).toContain('仅记录日志，不发真实流量')
    expect(text('[data-test=ar-run-simulated-mode]')).toBe('影子观察')
    expect($('[data-test=ar-run-final-model]')).toBeNull()
  })

  it('marks a local shadow entry in the result', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) => (p.model_name === 'auto' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p))
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    await openSandbox()
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))
    expect(text('[data-test=ar-run-shadow-kind]')).toContain('局部影子观察（仅本入口）')
    expect(text('[data-test=ar-run-shadow]')).toContain('gpt-4o')
    // The mode tag shows the entry's effective mode, not the global one.
    expect(text('[data-test=ar-run-simulated-mode]')).toBe('影子观察')
  })

  it('merges the Anthropic hint in the dry-run result', async () => {
    await mount(async () => {
      // OpenAI-only pools while the catalog still holds an Anthropic model: the hint applies.
      const state = await getAutoRouterConfig()
      const cfg = { ...state.config, tier_pools: { eco: ['gpt-4o-mini'], balanced: ['gpt-4o'], quality: ['gpt-4o'] } }
      await putAutoRouterConfig(cfg, state.version)
    })
    await openSandbox()
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-warnings]'))
    const warnings = text('[data-test=ar-run-warnings]')
    expect(warnings).toContain('未配置 Claude（Anthropic 协议）模型')
    expect(warnings).not.toContain('/v1/messages')
    expect($$('[data-test=ar-run-warnings] li')).toHaveLength(1)
  })

  it('renders the Anthropic hint the backend sends, whatever the catalog holds', async () => {
    await mount(async () => {
      setMockAutoRouterCatalog([{ code: 'gpt-4o', platform: 'openai', supported_protocols: ['chat', 'responses'] }])
    })
    await openSandbox()
    fillDryRun()
    await flushPromises()
    mockDryRun({ warnings: ['pool_missing_anthropic:eco'] })
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    // Suppressing the hint for an OpenAI-only catalog is the backend's job (autorouter/warnings.go);
    // the console renders the warnings it is given.
    expect(text('[data-test=ar-run-warnings]')).toContain('未配置 Claude（Anthropic 协议）模型')
  })

  it('refuses an empty group or prompt without calling the API', async () => {
    await mount()
    await openSandbox()
    click($('[data-test=ar-run-reset]'))
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await flushPromises()
    expect($('[data-test=ar-run-group-error]')).not.toBeNull()
    expect($('[data-test=ar-run-prompt-error]')).not.toBeNull()
    expect(cap.where('POST', '/auto-router/dry-run')).toHaveLength(0)
  })

  it('refuses a non-integer user_id before calling the API', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    setInput($('[data-test=ar-run-user]') as HTMLInputElement, '1.5')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await flushPromises()
    expect($('[data-test=ar-run-user-error]')).not.toBeNull()
    expect(cap.where('POST', '/auto-router/dry-run')).toHaveLength(0)
  })

  it('shows the actual forward and the simulated suggestion side by side in the conclusion card', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = { ...state.config, shadow_fallback_models: ['claude-opus-4-1'] }
      await putAutoRouterConfig(cfg, state.version)
    })
    await openSandbox()
    fillDryRun()
    await openMore()
    await pickOption('ar-run-mode-override', '影子观察')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))

    expect(text('[data-test=ar-run-shadow-fallback]')).toBe('claude-opus-4-1')
    expect(text('[data-test=ar-run-shadow-selected]')).toBe('gpt-4o')
    expect(text('[data-test=ar-run-shadow]')).toContain('线上实际转发')
    expect(text('[data-test=ar-run-shadow]')).toContain('路由模拟建议')
    expect(text('[data-test=ar-run-shadow]')).toContain('兜底可用')
    expect(text('[data-test=ar-run-shadow]')).toContain('仅记录日志，不发真实流量')
    expect(text('[data-test=ar-run-candidate-selected]')).toBe('模拟建议命中')
  })

  it('orders candidates by pool order and marks the selected one', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    await pickOption('ar-run-endpoint', 'Claude 原生 (/v1/messages)')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))

    const rows = $$('[data-test=ar-run-candidate]')
    expect(rows).toHaveLength(2)
    expect(rows[0].querySelector('[data-test=ar-run-candidate-rank]')?.textContent).toBe('1')
    expect(rows[0].querySelector('[data-test=ar-run-candidate-code]')?.textContent).toBe('gpt-4o')
    expect(rows[0].textContent).toContain('拒绝')
    expect(rows[0].textContent).toContain('端点不兼容')
    expect(rows[1].querySelector('[data-test=ar-run-candidate-rank]')?.textContent).toBe('2')
    expect(rows[1].querySelector('[data-test=ar-run-candidate-code]')?.textContent).toBe('claude-sonnet-4-5')
    expect(rows[1].querySelector('[data-test=ar-run-candidate-selected]')?.textContent).toBe('最终命中')
    expect(text('[data-test=ar-run-step2-tier]')).toBe('均衡档')
    expect(text('[data-test=ar-run-selected]')).toBe('claude-sonnet-4-5')
  })

  it('defaults the group selector to the first available group', async () => {
    await mount()
    await openSandbox()
    expect(text('[data-test=ar-run-group]')).toContain('Claude 标准 (#1)')
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect(cap.where('POST', '/auto-router/dry-run')[0].body).toMatchObject({ group_id: 1 })
  })

  it('falls back to a manual group id when the group list fails to load', async () => {
    await mount(async () => {
      setMockFault({ method: 'GET', path: '/groups/available', status: 500, body: { code: 500, message: 'boom' } })
    })
    await openSandbox()
    await waitFor(() => !!$('[data-test=ar-run-group-fallback]'))
    expect(text('[data-test=ar-run-group-fallback]')).toContain('可直接输入数字分组 ID')
    await selectGroup('7')
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect(cap.where('POST', '/auto-router/dry-run')[0].body).toMatchObject({ group_id: 7 })
  })

  it('defaults to the unsaved draft when the page is dirty', async () => {
    await mount()
    click($$('[data-test=ar-profile-row]')[1].querySelector('[data-test=ar-profile-enabled]'))
    await flushPromises()
    await openSandbox()
    expect($('[data-test=ar-run-use-draft]')?.getAttribute('aria-checked')).toBe('true')
    expect(text('[data-test=ar-run-draft-auto-hint]')).toContain('检测到页面有未保存修改')

    click($('[data-test=ar-run-use-draft]'))
    await flushPromises()
    expect($('[data-test=ar-run-use-draft]')?.getAttribute('aria-checked')).toBe('false')
    expect($('[data-test=ar-run-draft-auto-hint]')).toBeNull()

    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect(cap.where('POST', '/auto-router/dry-run')[0].body).not.toHaveProperty('draft_config')
  })

  it('keeps low-frequency conditions collapsed by default', async () => {
    await mount()
    await openSandbox()
    const more = $('[data-test=ar-run-more]') as HTMLElement
    expect(more.style.display).toBe('none')
    expect($('[data-test=ar-run-system]')).not.toBeNull()
    expect($('[data-test=ar-run-user]')).not.toBeNull()
    expect($('[data-test=ar-run-mode-override]')).not.toBeNull()
    expect($('[data-test=ar-run-classifier]')).not.toBeNull()
    expect($('[data-test=ar-run-has-tools]')).not.toBeNull()
    await openMore()
    expect(more.style.display).not.toBe('none')
  })

  it('uses human labels for endpoint and mode preview options', async () => {
    await mount()
    await openSandbox()
    expect(text('[data-test=ar-run-endpoint]')).toContain('OpenAI 对话 (/v1/chat/completions)')
    await pickOption('ar-run-endpoint', 'Claude 原生 (/v1/messages)')
    await flushPromises()
    expect(text('[data-test=ar-run-endpoint]')).toContain('Claude 原生 (/v1/messages)')
    await openMore()
    expect(text('[data-test=ar-run-mode-override]')).toContain('跟随当前配置（正式分流）')
    await pickOption('ar-run-mode-override', '影子观察')
    await flushPromises()
    expect(text('[data-test=ar-run-mode-override]')).toContain('影子观察')
  })

  it('sends the history turns in order before the current prompt', async () => {
    await mount()
    await openSandbox()
    await openMore()
    fillDryRun('latest turn')
    click($('[data-test=ar-run-message-add]'))
    await flushPromises()
    click($('[data-test=ar-run-message-add]'))
    await flushPromises()

    const roles = $$('[data-test=ar-run-message-role]')
    const contents = $$('[data-test=ar-run-message-content]')
    expect(roles).toHaveLength(2)
    expect(contents).toHaveLength(2)
    setInput(contents[0].querySelector('textarea'), 'first turn')
    setInput(contents[1].querySelector('textarea'), 'second turn')
    await flushPromises()

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    const body = cap.where('POST', '/auto-router/dry-run')[0].body as {
      messages: Array<{ role: string; content: string }>
      prompt: string
    }
    expect(body.messages).toEqual([
      { role: 'user', content: 'first turn' },
      { role: 'user', content: 'second turn' }
    ])
    expect(body.prompt).toBe('latest turn')
  })

  it('refuses an empty history turn without calling the API', async () => {
    await mount()
    await openSandbox()
    await openMore()
    fillDryRun()
    click($('[data-test=ar-run-message-add]'))
    await flushPromises()

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-messages-error]'))
    expect(text('[data-test=ar-run-messages-error]')).toBe('对话内容不能为空')
    expect(cap.where('POST', '/auto-router/dry-run')).toHaveLength(0)
  })

  it('sends tool_count with the tools switch and refuses an out-of-range count', async () => {
    await mount()
    await openSandbox()
    await openMore()
    fillDryRun()
    click($('[data-test=ar-run-has-tools]'))
    await flushPromises()
    setInput($('[data-test=ar-run-tool-count]') as HTMLInputElement, '20')
    await flushPromises()

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect(cap.where('POST', '/auto-router/dry-run')[0].body).toMatchObject({ has_tools: true, tool_count: 20 })

    setInput($('[data-test=ar-run-tool-count]') as HTMLInputElement, '65')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-tool-count-error]'))
    expect(text('[data-test=ar-run-tool-count-error]')).toContain('64')
    expect(cap.where('POST', '/auto-router/dry-run')).toHaveLength(1)
  })

  it('sends has_vision and has_reasoning only when switched on', async () => {
    await mount()
    await openSandbox()
    await openMore()
    fillDryRun()

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    const off = cap.where('POST', '/auto-router/dry-run')[0].body as Record<string, unknown>
    expect(off).not.toHaveProperty('has_vision')
    expect(off).not.toHaveProperty('has_reasoning')

    click($('[data-test=ar-run-has-vision]'))
    await flushPromises()
    click($('[data-test=ar-run-has-reasoning]'))
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => cap.where('POST', '/auto-router/dry-run').length === 2)
    const on = cap.where('POST', '/auto-router/dry-run')[1].body as Record<string, unknown>
    expect(on.has_vision).toBe(true)
    expect(on.has_reasoning).toBe(true)
  })

  it('shows the pre-shadow path and reason in Step 1', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    mockDryRun({
      step1: { path: 'shadow', reason: 'explicit_tier', shadow_path: 'heuristic', shadow_reason: 'heuristic:medium' },
      step3: { selected_model: 'gpt-4o' }
    })

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect(text('[data-test=ar-run-shadow-path]')).toBe('启发式规则')
    expect(text('[data-test=ar-run-shadow-reason]')).toBe('启发式规则（中等长度文本）')
    expect(text('[data-test=ar-run-shadow-reason]')).not.toContain('heuristic:')
  })

  it('renders the backend candidate order with its source, hit and soft skip', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    mockDryRun({
      step2: [
        { code: 'bal-1', priority: 1, source: 'override', allowed: true, reason: 'ok' },
        { code: 'bal-2', priority: 2, source: 'global', allowed: true, reason: 'ok', soft_skipped: true },
        { code: 'bal-3', priority: 3, source: 'global', allowed: false, reason: 'model_type_mismatch' }
      ],
      step3: { selected_model: 'bal-1' }
    })

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    const rows = $$('[data-test=ar-run-candidate]')
    expect(rows).toHaveLength(3)
    expect(rows.map((r) => r.querySelector('[data-test=ar-run-candidate-code]')?.textContent)).toEqual(['bal-1', 'bal-2', 'bal-3'])
    expect(rows.map((r) => r.querySelector('[data-test=ar-run-candidate-rank]')?.textContent)).toEqual(['1', '2', '3'])
    expect(rows[0].querySelector('[data-test=ar-run-candidate-selected]')?.textContent?.trim()).toBe('最终命中')
    expect(rows[0].querySelector('[data-test=ar-run-candidate-source]')?.textContent?.trim()).toBe('入口覆盖')
    expect(rows[1].querySelector('[data-test=ar-run-candidate-source]')?.textContent?.trim()).toBe('全局池')
    expect(rows[1].querySelector('[data-test=ar-run-candidate-soft-skipped]')?.textContent?.trim()).toBe('健康度软跳过')
    expect(rows[1].textContent).not.toContain('未采用')
    expect(rows[2].textContent).toContain('非对话类模型（能力不匹配）')
  })

  it('marks the shadow suggestion, not the real forward, in Step 2', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    // The gateway's shadow answer: SelectedModel is the real forward (the fallback), the rules' pick
    // rides in shadow_selected, so `selected` sits on the fallback row.
    mockDryRun({
      step2: [
        { code: 'bal-1', priority: 1, source: 'global', allowed: true, reason: 'ok', selected: false },
        { code: 'gpt-4o', priority: 2, source: 'global', allowed: true, reason: 'ok', selected: true }
      ],
      step3: {
        selected_model: 'gpt-4o',
        shadow: {
          active: true,
          shadow_selected: 'bal-1',
          shadow_fallback_model: 'gpt-4o',
          fallback_allowed: true,
          fallback_reason: 'ok'
        }
      }
    })

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))
    const rows = $$('[data-test=ar-run-candidate]')
    expect(rows).toHaveLength(2)
    expect(rows[0].querySelector('[data-test=ar-run-candidate-selected]')?.textContent?.trim()).toBe('模拟建议命中')
    expect(rows[0].querySelector('[data-test=ar-run-candidate-shadow-fallback]')).toBeNull()
    expect(rows[1].querySelector('[data-test=ar-run-candidate-selected]')).toBeNull()
    expect(rows[1].querySelector('[data-test=ar-run-candidate-shadow-fallback]')?.textContent?.trim()).toBe('线上实际转发')
  })

  it('marks the shadow suggestion even when the fallback is outside the pool', async () => {
    await mount()
    await openSandbox()
    fillDryRun()
    // The backend flags the fallback, but a fallback from another tier/dynamic source is not in Step 2:
    // the suggestion must still be marked, and no row claims the real forward.
    mockDryRun({
      step2: [{ code: 'bal-1', priority: 1, source: 'global', allowed: true, reason: 'ok', selected: false }],
      step3: {
        selected_model: 'dyn-1',
        shadow: {
          active: true,
          shadow_selected: 'bal-1',
          shadow_fallback_model: 'dyn-1',
          fallback_allowed: true,
          fallback_reason: 'ok'
        }
      }
    })

    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))
    const rows = $$('[data-test=ar-run-candidate]')
    expect(rows).toHaveLength(1)
    expect(rows[0].querySelector('[data-test=ar-run-candidate-selected]')?.textContent?.trim()).toBe('模拟建议命中')
    expect($$('[data-test=ar-run-candidate-selected]')).toHaveLength(1)
    expect($('[data-test=ar-run-candidate-shadow-fallback]')).toBeNull()
  })
})

describe('dry-run reason translation', () => {
  const tr = {
    t: (key: string, named?: Record<string, unknown>) => i18n.global.t(key, named ?? {}),
    te: (key: string) => i18n.global.te(key)
  }

  it('translates tier_fallback for any tier pair and keeps unknown codes', () => {
    expect(translateDryRunReason('tier_fallback:eco->quality', tr)).toBe('经济档无可用模型，已跨档回退至高质量档')
    expect(translateDryRunReason('tier_fallback:quality->balanced', tr)).toBe('高质量档无可用模型，已跨档回退至均衡档')
    expect(translateDryRunReason('sticky_reselect:tier_fallback:balanced->eco', tr)).toBe(
      '会话粘滞重选：均衡档无可用模型，已跨档回退至经济档'
    )
    expect(translateDryRunReason('mystery_code', tr)).toBe('mystery_code')
  })

  it('translates degraded reasons and keeps unknown codes', () => {
    expect(translateDegradedReason('classifier_timeout', tr)).toContain('分类服务超时')
    expect(translateDegradedReason('mystery', tr)).toBe('mystery')
  })

  it('reads a bare decision path and labels every known path', () => {
    expect(translateDryRunReason('shadow', tr)).toBe('影子记录')
    expect(translateDryRunPath('heuristic', tr)).toBe('启发式规则')
    expect(translateDryRunPath('escalated', tr)).toBe('工具报错升档')
    expect(translateDryRunPath('mystery_path', tr)).toBe('mystery_path')
    expect(translateDryRunPath(undefined, tr)).toBe('')
  })
})
