import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import * as tokenRefresh from '@/api/tokenRefresh'
import * as storage from '@/session/storage'
import { resetAutoRouterData, setMockAutoRouterCatalog, setMockAutoRouterState } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, putAutoRouterConfig } from '@/api/autoRouter'
import AutoRouterView from '../AutoRouterView.vue'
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
  await flushPromises()
}

async function openAgentTab() {
  click($('[data-test=ar-sandbox-tab-agent]'))
  await flushPromises()
}

function fillDryRun(group = '7', prompt = 'hello') {
  setInput($('[data-test=ar-run-group]') as HTMLInputElement, group)
  setInput($('[data-test=ar-run-prompt] textarea') as HTMLTextAreaElement, prompt)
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

    expect($('[data-test=ar-run-step1]')).not.toBeNull()
    expect(text('[data-test=ar-run-path]')).toContain('启发式规则')
    expect(text('[data-test=ar-run-tier]')).toContain('均衡档')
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
    await mount()
    await openSandbox()
    fillDryRun()
    await pickOption('ar-run-mode-override', 'shadow')
    await flushPromises()
    click($('[data-test=ar-run-submit]'))
    await waitFor(() => !!$('[data-test=ar-run-shadow]'))
    expect(text('[data-test=ar-run-shadow-kind]')).toContain('影子观察（跟随全局）')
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
    expect(text('[data-test=ar-run-simulated-mode]')).toBe('shadow')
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
    // Both tabs mount with the drawer: the initial summary has no group yet.
    expect(opts!.context).toMatchObject({ page: 'auto-router', model: 'auto' })
    expect(opts!.context).not.toHaveProperty('group_id')

    // Picking a group in Tab A pushes a new summary to the widget.
    setInput($('[data-test=ar-run-group]') as HTMLInputElement, '7')
    await flushPromises()
    expect(setContext).toHaveBeenCalledWith(expect.objectContaining({ group_id: 7, model: 'auto' }))

    setInput($('[data-test=ar-run-group]') as HTMLInputElement, '9')
    await flushPromises()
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
