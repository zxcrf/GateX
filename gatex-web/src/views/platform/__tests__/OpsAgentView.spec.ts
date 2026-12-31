import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { loadOpsAgentOptions, type OpsAgentOptionsResponse, type OpsAgentOptionsResult } from '@/api/opsAgent'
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
  default_key_id: 11,
  selected_key_id: 11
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
  setup?: (session: Awaited<ReturnType<typeof loginAs>>['session']) => void,
  mockImpl?: (keyId?: number | null) => Promise<OpsAgentOptionsResult>
) {
  if (mockImpl) mockedLoad.mockImplementation((keyId) => mockImpl(keyId))
  else if ('kind' in options) mockedLoad.mockResolvedValue(options)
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
    const keyGroup = $('[data-test=ops-agent-key-group]')!
    const modelGroup = $('[data-test=ops-agent-model-group]')!
    expect(keyGroup.compareDocumentPosition(modelGroup) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(keyGroup.textContent).toContain('API 密钥')
    expect(modelGroup.textContent).toContain('模型')
  })

  it('switches model and compatible key by calling setContext only (never resetSession), updates context window, and isolates localStorage per user', async () => {
    const w = installWidget()
    const { session } = await mountOpsAgent(cloneOptions(), 'admin@gatex.dev', undefined, async (keyId) => ({
      kind: 'ok',
      data: cloneOptions({ selected_key_id: keyId === 12 ? 12 : 11 })
    }))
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
    await waitFor(() => w.setContext.mock.calls.some((c) => c[0]?.api_key_id === 12))
    expect(mockedLoad).toHaveBeenLastCalledWith(12)
    expect(w.setContext).toHaveBeenLastCalledWith(expect.objectContaining({ model: 'glm-5.4', api_key_id: 12 }))
    expect(w.resetSession).not.toHaveBeenCalled()
    expect(storage.getOpsAgentSelection(owner)).toEqual({ model: 'glm-5.4', keyId: 12 })
  })

  it('restores the remembered key first by fetching its models, then restores the remembered model', async () => {
    const w = installWidget()
    await mountOpsAgent(
      cloneOptions(),
      'admin@gatex.dev',
      (s) => {
        storage.setOpsAgentSelection(s.member!.native_user_id, { model: 'glm-5.4', keyId: 12 })
      },
      async (keyId) => ({
        kind: 'ok',
        data:
          keyId === 12
            ? cloneOptions({ selected_key_id: 12, default_model: 'deepseek-v4.1-flash' })
            : cloneOptions()
      })
    )
    await waitFor(() => w.opts !== null)

    expect(mockedLoad).toHaveBeenNthCalledWith(1)
    expect(mockedLoad).toHaveBeenNthCalledWith(2, 12)
    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('GLM 5.4')
    expect($('[data-test=ops-agent-key-select]')!.textContent).toContain('sk-2****efgh')
    expect(w.opts!.context).toMatchObject({ model: 'glm-5.4', api_key_id: 12 })
  })

  it('switching to a key with different models falls back to that key default when the old model is unavailable', async () => {
    const w = installWidget()
    const exclusive = {
      code: 'exclusive-chat',
      display_name: 'Exclusive Chat',
      vendor: 'gatex',
      platform: 'anthropic',
      context_window: 64000,
      available: true,
      description: ''
    }
    await mountOpsAgent(cloneOptions(), 'admin@gatex.dev', undefined, async (keyId) => ({
      kind: 'ok',
      data:
        keyId === 12
          ? cloneOptions({
              keys: OPTIONS.keys,
              models: [exclusive],
              default_model: 'exclusive-chat',
              selected_key_id: 12,
              default_key_id: 11
            })
          : cloneOptions()
    }))
    await waitFor(() => w.opts !== null)
    await pickModel('GLM 5.4')

    await pickKey('backup-key')
    await waitFor(() => w.setContext.mock.calls.some((c) => c[0]?.api_key_id === 12))

    expect(mockedLoad).toHaveBeenLastCalledWith(12)
    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('Exclusive Chat')
    expect($('[data-test=ops-agent-context-pill]')!.textContent).toContain('64K')
    expect(w.setContext).toHaveBeenLastCalledWith(expect.objectContaining({ model: 'exclusive-chat', api_key_id: 12 }))
    expect(w.resetSession).not.toHaveBeenCalled()
  })

  it('ignores a stale key response when the user switches keys out of order', async () => {
    const w = installWidget()
    const keys = [
      ...OPTIONS.keys,
      { id: 13, name: 'third-key', masked_key: 'sk-3****ijkl', group_id: 2, group_name: 'anthropic' }
    ]
    const model = (code: string, window = 64000) => ({
      code,
      display_name: code,
      vendor: 'gatex',
      platform: 'anthropic',
      context_window: window,
      available: true,
      description: ''
    })
    const pending = new Map<number, (data: OpsAgentOptionsResponse) => void>()
    await mountOpsAgent(
      cloneOptions(),
      'admin@gatex.dev',
      undefined,
      (keyId) => {
        if (keyId === 12 || keyId === 13) {
          return new Promise<OpsAgentOptionsResult>((resolve) => {
            pending.set(keyId, (data) => resolve({ kind: 'ok', data }))
          })
        }
        return Promise.resolve({ kind: 'ok', data: cloneOptions({ keys }) })
      }
    )
    await waitFor(() => w.opts !== null)

    await pickKey('backup-key')
    await waitFor(() => pending.has(12))
    await pickKey('third-key')
    await waitFor(() => pending.has(13))

    pending.get(13)!(
      cloneOptions({ keys, models: [model('third-model')], default_model: 'third-model', selected_key_id: 13 })
    )
    await waitFor(() => $('[data-test=ops-agent-model-select]')!.textContent!.includes('third-model'))
    pending.get(12)!(cloneOptions({ keys, models: [model('stale-model')], default_model: 'stale-model', selected_key_id: 12 }))
    await flushPromises()

    expect($('[data-test=ops-agent-model-select]')!.textContent).toContain('third-model')
    expect($('[data-test=ops-agent-key-select]')!.textContent).toContain('sk-3****ijkl')
    expect(w.setContext).toHaveBeenLastCalledWith(expect.objectContaining({ model: 'third-model', api_key_id: 13 }))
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
        default_key_id: 21,
        selected_key_id: 21
      })
    })
    session.member = { ...session.member!, member_id: 99, team: { ...session.member!.team, code: 'other-team' } }

    await waitFor(() => mockedLoad.mock.calls.length === 2)
    await waitFor(() => w.resetSession.mock.calls.length === 1)
    expect(w.setContext).toHaveBeenLastCalledWith(
      expect.objectContaining({ team: 'other-team', model: 'glm-5.4', api_key_id: 21 })
    )
  })

  it('shows only the missing-key guidance, disables the model select, and hides the context pill when no key is usable', async () => {
    const w = installWidget()
    await mountOpsAgent(
      cloneOptions({
        models: [],
        keys: [],
        default_model: '',
        default_key_id: null,
        selected_key_id: null
      })
    )
    await waitFor(() => w.opts !== null)

    const alert = $('[data-test=ops-agent-prereq-alert]')
    expect(alert).not.toBeNull()
    expect(alert!.textContent).toContain('启用、未过期、已绑定有效分组且未设置 IP 白/黑名单')
    expect($('[data-test=ops-agent-go-keys]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=ops-agent-create-key]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=ops-agent-no-key]')).not.toBeNull()
    expect($('[data-test=ops-agent-no-model]')).toBeNull()
    const modelTrigger = document.getElementById('ops-agent-model-select')!
    expect(modelTrigger.hasAttribute('disabled')).toBe(true)
    expect(modelTrigger.textContent).toContain('请先选择 API 密钥')
    expect($('[data-test=ops-agent-context-pill]')).toBeNull()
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
