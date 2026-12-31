import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { loadOpsAgentOptions, type OpsAgentOptionsResponse } from '@/api/opsAgent'
import * as tokenRefresh from '@/api/tokenRefresh'
import * as storage from '@/session/storage'
import OpsAgentView from '../OpsAgentView.vue'
import { $, $$, click, loginAs, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.mock('@/api/opsAgent', () => ({ loadOpsAgentOptions: vi.fn() }))

vi.setConfig({ testTimeout: 15000 })

const mockedLoad = vi.mocked(loadOpsAgentOptions)

let con: ReturnType<typeof spyConsole>

const OPTIONS: OpsAgentOptionsResponse = {
  enabled: true,
  models: [
    {
      code: 'deepseek-v4.1-flash',
      display_name: 'DeepSeek V4.1 Flash',
      vendor: 'deepseek',
      platform: 'openai',
      context_window: 128000,
      available: true,
      description: ''
    },
    {
      code: 'glm-5.4',
      display_name: 'GLM 5.4',
      vendor: 'zhipu',
      platform: 'openai',
      context_window: 200000,
      available: true,
      description: ''
    },
    {
      code: 'retired-model',
      display_name: 'Retired',
      vendor: 'x',
      platform: 'openai',
      context_window: 64000,
      available: false,
      description: ''
    }
  ],
  keys: [
    { id: 11, name: 'default-key', masked_key: 'sk-1****abcd', group_id: 1, group_name: 'gatex-public' },
    { id: 12, name: 'backup-key', masked_key: 'sk-2****efgh', group_id: 1, group_name: 'gatex-public' }
  ],
  default_model: 'deepseek-v4.1-flash',
  default_key_id: 11
}

function cloneOptions(overrides: Partial<OpsAgentOptionsResponse> = {}): OpsAgentOptionsResponse {
  return {
    ...OPTIONS,
    models: OPTIONS.models.map((m) => ({ ...m })),
    keys: OPTIONS.keys.map((k) => ({ ...k })),
    ...overrides
  }
}

async function mountOpsAgent(
  options: OpsAgentOptionsResponse | { kind: 'disabled'; message: string } = cloneOptions(),
  email = 'admin@gatex.dev',
  setup?: (session: Awaited<ReturnType<typeof loginAs>>['session']) => void
) {
  if ('kind' in options) mockedLoad.mockResolvedValue(options)
  else mockedLoad.mockResolvedValue({ kind: 'ok', data: options })

  const { pinia, session } = await loginAs(email, 0)
  setup?.(session)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/platform/ops-agent', name: 'platform-ops-agent', component: OpsAgentView },
      { path: '/keys', component: { template: '<i/>' } },
      { path: '/platform/models', component: { template: '<i/>' } },
      { path: '/platform/system', component: { template: '<i/>' } },
      { path: '/platform/ops', component: { template: '<i/>' } }
    ]
  })
  await router.push('/platform/ops-agent')
  await router.isReady()
  mountReal(OpsAgentView, { global: { plugins: [router, pinia] } })
  await flushPromises()
  return { router, session }
}

function installWidget() {
  let capturedOpts: Record<string, unknown> | null = null
  const setToken = vi.fn()
  const setContext = vi.fn()
  const resetSession = vi.fn()
  const destroy = vi.fn()
  const mountInline = vi.fn((_el: HTMLElement, opts: Record<string, unknown>) => {
    capturedOpts = opts
    return { setToken, setContext, resetSession, destroy }
  })
  ;(window as unknown as { AgentKit?: unknown }).AgentKit = { mountInline }
  return {
    get opts() {
      return capturedOpts
    },
    mountInline,
    setToken,
    setContext,
    resetSession,
    destroy
  }
}

async function pickModel(label: string) {
  click(document.getElementById('ops-agent-model-select'))
  await waitFor(() => $$('[role=option]').length > 0)
  const option = $$('[role=option]').find((o) => o.textContent!.includes(label))
  if (!option) throw new Error(`model option ${label} not found`)
  click(option)
  await flushPromises()
}

async function pickKey(label: string) {
  click(document.getElementById('ops-agent-key-select'))
  await waitFor(() => $$('[role=option]').length > 0)
  const option = $$('[role=option]').find((o) => o.textContent!.includes(label))
  if (!option) throw new Error(`key option ${label} not found`)
  click(option)
  await flushPromises()
}

beforeEach(() => {
  con = spyConsole()
  localStorage.clear()
  mockedLoad.mockReset()
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
})

afterEach(() => {
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
  vi.restoreAllMocks()
  con.restore()
  cleanup()
})

describe('OpsAgentView', () => {
  it('loads options and mounts the widget with the default available model and public-group key, showing the toolbar and context window', async () => {
    const w = installWidget()
    const { session } = await mountOpsAgent()

    await waitFor(() => w.opts !== null)

    expect(w.opts).toMatchObject({
      baseUrl: '/api/v1/gatex/ops-agent',
      layout: 'console',
      sidebarOpen: true,
      theme: 'light',
      height: '100%'
    })
    expect(w.opts!.context).toMatchObject({
      platform: 'GateX',
      route: '/platform/ops-agent',
      role: 'platform_admin',
      team: session.member?.team?.code,
      model: 'deepseek-v4.1-flash',
      api_key_id: 11
    })
    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('DeepSeek V4.1 Flash')
    expect($('[data-test=ops-agent-key-select]')!.textContent).toContain('sk-1****abcd')
    expect($('[data-test=ops-agent-key-select]')!.textContent).toContain('gatex-public')
    expect($('[data-test=ops-agent-context-pill]')!.textContent).toContain('128K')
    expect($('[data-test=ops-agent-container]')).not.toBeNull()
    expect($('[data-test=ops-agent-prereq-alert]')).toBeNull()
    expect($('[data-test=ops-agent-disabled]')).toBeNull()
    expect($$('[data-test=ops-agent-model-select]')).toHaveLength(1)
  })

  it('switches model and key by calling setContext only (never resetSession), updates context window, and isolates localStorage per user', async () => {
    const w = installWidget()
    const { session } = await mountOpsAgent()
    await waitFor(() => w.opts !== null)

    const owner = session.member!.native_user_id
    const otherOwner = owner + 999
    storage.setOpsAgentSelection(otherOwner, { model: 'glm-5.4', keyId: 12 })

    // Another user's memory must not leak into this account: the default is still used.
    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('DeepSeek V4.1 Flash')

    await pickModel('GLM 5.4')
    await waitFor(() => w.setContext.mock.calls.length > 0)

    expect(w.setContext).toHaveBeenLastCalledWith(
      expect.objectContaining({ model: 'glm-5.4', api_key_id: 11, team: session.member?.team?.code })
    )
    expect(w.resetSession).not.toHaveBeenCalled()
    expect($('[data-test=ops-agent-context-pill]')!.textContent).toContain('200K')
    expect(storage.getOpsAgentSelection(owner)).toEqual({ model: 'glm-5.4', keyId: 11 })
    expect(storage.getOpsAgentSelection(otherOwner)).toEqual({ model: 'glm-5.4', keyId: 12 })

    await pickKey('backup-key')
    await waitFor(() => w.setContext.mock.calls.length > 1)
    expect(w.setContext).toHaveBeenLastCalledWith(expect.objectContaining({ model: 'glm-5.4', api_key_id: 12 }))
    expect(w.resetSession).not.toHaveBeenCalled()
    expect(storage.getOpsAgentSelection(owner)).toEqual({ model: 'glm-5.4', keyId: 12 })
  })

  it('restores the remembered model and key for the current user', async () => {
    const w = installWidget()
    await mountOpsAgent(cloneOptions(), 'admin@gatex.dev', (s) => {
      storage.setOpsAgentSelection(s.member!.native_user_id, { model: 'glm-5.4', keyId: 12 })
    })
    await waitFor(() => w.opts !== null)

    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('GLM 5.4')
    expect($('[data-test=ops-agent-key-select]')!.textContent).toContain('sk-2****efgh')
    expect(w.opts!.context).toMatchObject({ model: 'glm-5.4', api_key_id: 12 })
  })

  it('reloads options and calls resetSession when the team identity changes', async () => {
    const w = installWidget()
    const { session } = await mountOpsAgent()
    await waitFor(() => w.opts !== null)
    expect(mockedLoad).toHaveBeenCalledTimes(1)

    mockedLoad.mockResolvedValue({
      kind: 'ok',
      data: cloneOptions({
        keys: [{ id: 21, name: 'other-key', masked_key: 'sk-9****zzzz', group_id: 2, group_name: 'sub-group' }],
        default_model: 'glm-5.4',
        default_key_id: 21
      })
    })
    session.member = { ...session.member!, member_id: 99, team: { ...session.member!.team, code: 'other-team' } }

    await waitFor(() => mockedLoad.mock.calls.length === 2)
    await waitFor(() => w.resetSession.mock.calls.length === 1)
    expect(w.setContext).toHaveBeenLastCalledWith(
      expect.objectContaining({ team: 'other-team', model: 'glm-5.4', api_key_id: 21 })
    )
  })

  it('shows a prerequisite GxAlert with the key conditions and /keys link while still mounting the widget (no 503 page)', async () => {
    const w = installWidget()
    await mountOpsAgent(
      cloneOptions({
        models: OPTIONS.models.filter((m) => !m.available),
        keys: [],
        default_model: '',
        default_key_id: null
      })
    )
    await waitFor(() => w.opts !== null)

    const alert = $('[data-test=ops-agent-prereq-alert]')
    expect(alert).not.toBeNull()
    expect(alert!.textContent).toContain('启用、未过期、属于公共/订阅分组且未设置 IP 白/黑名单')
    expect($('[data-test=ops-agent-go-keys]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=ops-agent-create-key]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=ops-agent-no-model]')!.textContent).toContain('没有可用的对话模型')
    expect($('[data-test=ops-agent-container]')).not.toBeNull()
    expect(w.opts!.context).not.toHaveProperty('model')
    expect(w.opts!.context).not.toHaveProperty('api_key_id')
    expect($('[data-test=ops-agent-disabled]')).toBeNull()
  })

  it('shows a concise disabled card with retry (no GATEX_OPS_AGENT_LLM_* hints) and recovers on retry', async () => {
    const w = installWidget()
    await mountOpsAgent({ kind: 'disabled', message: '服务未启用' })
    await waitFor(() => !!$('[data-test=ops-agent-disabled]'))

    const card = $('[data-test=ops-agent-disabled]')!
    expect(card.textContent).toContain('平台运维智能体已关闭')
    expect(card.textContent).toContain('服务未启用')
    expect(document.body.textContent).not.toContain('GATEX_OPS_AGENT_LLM_')
    expect(document.body.textContent).not.toContain('<your-api-key>')
    expect(w.mountInline).not.toHaveBeenCalled()

    mockedLoad.mockResolvedValue({ kind: 'ok', data: cloneOptions() })
    click($('[data-test=ops-agent-retry]'))
    await waitFor(() => w.opts !== null)
    expect(w.mountInline).toHaveBeenCalledTimes(1)
  })

  it('shows an error alert on load failure and retries', async () => {
    const w = installWidget()
    mockedLoad.mockRejectedValueOnce(new Error('boom'))
    await mountOpsAgent()
    await waitFor(() => !!$('[data-test=ops-agent-error]'))
    expect($('[data-test=ops-agent-error]')!.textContent).toContain('boom')

    mockedLoad.mockResolvedValue({ kind: 'ok', data: cloneOptions() })
    click($('[data-test=ops-agent-error-retry]'))
    await waitFor(() => w.opts !== null)
  })

  it('refreshes the token on unauthorized, handles host navigation, and destroys the widget on unmount', async () => {
    const w = installWidget()
    const { router } = await mountOpsAgent()
    await waitFor(() => w.opts !== null)

    vi.spyOn(tokenRefresh, 'refreshAuthTokens').mockImplementation(async () => {
      localStorage.setItem(storage.UPSTREAM_KEYS.token, 'fresh-upstream-jwt')
      return { access_token: 'fresh-upstream-jwt', refresh_token: 'rt', expires_in: 900, token_type: 'Bearer' }
    })
    ;(w.opts!.onUnauthorized as () => void)()
    await flushPromises()
    expect(w.setToken).toHaveBeenCalledWith('fresh-upstream-jwt')

    const pushSpy = vi.spyOn(router, 'push').mockResolvedValue(undefined)
    const onAction = w.opts!.onAction as (action: string, payload?: unknown) => void
    onAction('navigate:/platform/system', {})
    onAction('host:navigate', { path: '/platform/ops' })
    onAction('navigate://evil.example', {})
    expect(pushSpy).toHaveBeenCalledWith('/platform/system')
    expect(pushSpy).toHaveBeenCalledWith('/platform/ops')
    expect(pushSpy).toHaveBeenCalledTimes(2)

    ;(w.opts!.onForbidden as () => void)()
    await flushPromises()
    expect($('[data-test=ops-agent-auth-warning]')!.textContent).toContain('仅平台管理员')

    cleanup()
    expect(w.destroy).toHaveBeenCalledTimes(1)
  })
})
