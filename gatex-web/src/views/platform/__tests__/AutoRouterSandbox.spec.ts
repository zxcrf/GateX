import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import * as tokenRefresh from '@/api/tokenRefresh'
import * as storage from '@/session/storage'
import { setMockFault } from '@/api/mock'
import { resetAutoRouterData, setMockAutoRouterCatalog, setMockAutoRouterState } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, putAutoRouterConfig } from '@/api/autoRouter'
import { i18n } from '@/i18n'
import AutoRouterView from '../AutoRouterView.vue'
import { translateDegradedReason, translateDryRunReason } from '../auto-router/dryRunReason'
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
  await waitFor(() => text('[data-test=ar-run-group]').includes('Claude 标准') || !!$('[data-test=ar-run-group-fallback]'))
  await flushPromises()
}

async function openMore() {
  click($('[data-test=ar-run-more-toggle]'))
  await flushPromises()
}

async function openAgentTab() {
  click($('[data-test=ar-sandbox-tab-agent]'))
  await flushPromises()
}

function fillDryRun(prompt = 'hello') {
  setInput($('[data-test=ar-run-prompt] textarea') as HTMLTextAreaElement, prompt)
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
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
  vi.restoreAllMocks()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('AutoRouter sandbox · Tab A (dry-run)', () => {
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
      const cfg = { ...state.config, shadow_fallback_model: 'gpt-4o' }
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
        profiles: state.config.profiles.map((p) => (p.model_name === 'auto' ? { ...p, mode: 'shadow' as const, shadow_fallback_model: 'gpt-4o' } : p))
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

  it('hides the Anthropic hint in the dry-run result when the catalog has no Anthropic model', async () => {
    await mount(async () => {
      setMockAutoRouterCatalog([{ code: 'gpt-4o', platform: 'openai', supported_protocols: ['chat', 'responses'] }])
    })
    await openSandbox()
    fillDryRun()
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-result]'))
    expect($('[data-test=ar-run-warnings]')).toBeNull()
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
      const cfg = { ...state.config, shadow_fallback_model: 'claude-opus-4-1' }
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
      setMockFault({ method: 'GET', path: '/groups/available', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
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
})

describe('AutoRouter sandbox · Tab B (agent)', () => {
  it('explains a disabled sandbox and never loads embed.js', async () => {
    await mount()
    await openSandbox()
    await openAgentTab()
    expect($('[data-test=ar-agent-disabled]')).not.toBeNull()
    expect(text('[data-test=ar-agent-reason]')).toContain('sandbox_agent.enabled=false')
    expect(document.querySelector('script[src*="sandbox-agent/embed.js"]')).toBeNull()
  })

  it('mounts the widget with a compact summary and destroys it on close', async () => {
    let opts: Record<string, unknown> | null = null
    const destroy = vi.fn()
    const setContext = vi.fn()
    ;(window as unknown as { AgentKit?: unknown }).AgentKit = {
      mountInline: vi.fn((_el: HTMLElement, o: Record<string, unknown>) => {
        opts = o
        return { setToken: vi.fn(), setContext, destroy }
      })
    }
    await mount(async () => {
      setMockAutoRouterState({ sandbox_agent: { enabled: true, reason: 'ready' } })
    })
    await openSandbox()
    await openAgentTab()
    await waitFor(() => opts !== null)

    expect(opts).toMatchObject({
      baseUrl: '/api/v1/gatex/auto-router/sandbox-agent',
      layout: 'compact'
    })
    expect(typeof opts!.token).toBe('string')
    const ctx = opts!.context as Record<string, unknown>
    expect(ctx).toMatchObject({ page: 'auto-router', mode: 'active', profiles: 4 })
    expect(typeof ctx.profiles).toBe('number')
    expect(JSON.stringify(ctx).length).toBeLessThan(400)
    expect($('[data-test=ar-agent-container]')).not.toBeNull()

    // Closing the drawer tears the widget down.
    click($('.drawer-header .overlay-close'))
    await flushPromises()
    expect(destroy).toHaveBeenCalledTimes(1)
  })

  it('shows a retryable error when embed.js fails to load', async () => {
    const createElement = document.createElement.bind(document)
    const appendChild = document.head.appendChild.bind(document.head)
    vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
      if (tag === 'script') {
        const el = createElement('script')
        return el
      }
      return createElement(tag)
    }) as typeof document.createElement)
    vi.spyOn(document.head, 'appendChild').mockImplementation(((node: Node) => {
      if (node instanceof HTMLScriptElement) {
        node.onerror?.(new Event('error'))
        return node
      }
      return appendChild(node)
    }) as typeof document.head.appendChild)

    await mount(async () => {
      setMockAutoRouterState({ sandbox_agent: { enabled: true, reason: 'ready' } })
    })
    await openSandbox()
    await openAgentTab()
    await waitFor(() => !!$('[data-test=ar-agent-error]'))
    expect(text('[data-test=ar-agent-error]')).toContain('调优助手加载失败')

    // Retry after the script becomes available.
    vi.restoreAllMocks()
    ;(window as unknown as { AgentKit?: unknown }).AgentKit = {
      mountInline: vi.fn(() => ({ setToken: vi.fn(), destroy: vi.fn() }))
    }
    click($('[data-test=ar-agent-retry]'))
    await waitFor(() => !!$('[data-test=ar-agent-container]'))
  })

  it('the assistant context follows the dry-run selection', async () => {
    let opts: Record<string, unknown> | null = null
    const setContext = vi.fn()
    ;(window as unknown as { AgentKit?: unknown }).AgentKit = {
      mountInline: vi.fn((_el: HTMLElement, o: Record<string, unknown>) => {
        opts = o
        return { setToken: vi.fn(), setContext, destroy: vi.fn() }
      })
    }
    await mount(async () => {
      setMockAutoRouterState({ sandbox_agent: { enabled: true, reason: 'ready' } })
    })
    await openSandbox()
    await waitFor(() => opts !== null)
    // Both tabs mount with the drawer; the first available group is selected once the list loads.
    expect(opts!.context).toMatchObject({ page: 'auto-router', model: 'auto' })
    expect(setContext).toHaveBeenCalledWith(expect.objectContaining({ group_id: 1, model: 'auto' }))

    // Picking a group in Tab A pushes a new summary to the widget.
    await selectGroup('7')
    expect(setContext).toHaveBeenCalledWith(expect.objectContaining({ group_id: 7, model: 'auto' }))

    await selectGroup('9')
    expect(setContext).toHaveBeenCalledWith(expect.objectContaining({ group_id: 9 }))
  })

  it('handles 401 by refreshing the token and 403 with a forbidden notice', async () => {
    let opts: Record<string, unknown> | null = null
    const setToken = vi.fn()
    ;(window as unknown as { AgentKit?: unknown }).AgentKit = {
      mountInline: vi.fn((_el: HTMLElement, o: Record<string, unknown>) => {
        opts = o
        return { setToken, destroy: vi.fn() }
      })
    }
    await mount(async () => {
      setMockAutoRouterState({ sandbox_agent: { enabled: true, reason: 'ready' } })
    })
    await openSandbox()
    await openAgentTab()
    await waitFor(() => opts !== null)

    vi.spyOn(tokenRefresh, 'refreshAuthTokens').mockImplementation(async () => {
      localStorage.setItem(storage.UPSTREAM_KEYS.token, 'fresh-upstream-jwt')
      return { access_token: 'fresh-upstream-jwt', refresh_token: 'rt', expires_in: 900, token_type: 'Bearer' }
    })
    ;(opts!.onUnauthorized as () => void)()
    await flushPromises()
    expect(setToken).toHaveBeenCalledWith('fresh-upstream-jwt')

    // A second 401 with the same token must not loop setToken: it shows the banner instead.
    ;(opts!.onUnauthorized as () => void)()
    await flushPromises()
    expect(setToken).toHaveBeenCalledTimes(1)
    expect($('[data-test=ar-agent-auth-warning]')).not.toBeNull()

    ;(opts!.onForbidden as () => void)()
    await flushPromises()
    expect($('[data-test=ar-agent-forbidden]')).not.toBeNull()
  })
})
