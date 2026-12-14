import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import * as tokenRefresh from '@/api/tokenRefresh'
import * as storage from '@/session/storage'
import OpsAgentView from '../OpsAgentView.vue'
import { $, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let con: ReturnType<typeof spyConsole>
const originalFetch = globalThis.fetch

beforeEach(() => {
  con = spyConsole()
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
})

afterEach(() => {
  globalThis.fetch = originalFetch
  delete (window as unknown as { AgentKit?: unknown }).AgentKit
  vi.restoreAllMocks()
  con.restore()
  cleanup()
})

describe('OpsAgentView', () => {
  it('shows configuration guide card on 503 disabled without loading embed.js', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: 'disabled', reason: 'GATEX_OPS_AGENT_DISABLED', message: '服务未启用' }), {
        status: 503,
        headers: { 'Content-Type': 'application/json' }
      })
    )
    globalThis.fetch = fetchMock as unknown as typeof fetch

    await mountView(OpsAgentView, '/platform/ops-agent', 'admin@gatex.dev')
    await waitFor(() => !!$('[data-test=ops-agent-disabled]'))

    expect($('[data-test=ops-agent-disabled]')!.textContent).toContain('服务未启用')
    expect($('[data-test=ops-agent-env-hints]')!.textContent).toContain('GATEX_OPS_AGENT_ENABLED=true')
    expect(document.querySelector('script[src*="ops-agent/embed.js"]')).toBeNull()
  })

  it('mounts inline widget with console defaults, refreshes unauthorized token, handles host navigation, and destroys on unmount', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: 'ok' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' }
      })
    )
    globalThis.fetch = fetchMock as unknown as typeof fetch

    let capturedOpts: Record<string, unknown> | null = null
    const setToken = vi.fn()
    const resetSession = vi.fn()
    const destroy = vi.fn()
    ;(window as unknown as { AgentKit?: unknown }).AgentKit = {
      mountInline: vi.fn((_el: HTMLElement, opts: Record<string, unknown>) => {
        capturedOpts = opts
        return { setToken, resetSession, destroy }
      })
    }

    const { w, router } = await mountView(OpsAgentView, '/platform/ops-agent', 'admin@gatex.dev')
    await waitFor(() => capturedOpts !== null)

    expect(capturedOpts).toMatchObject({
      baseUrl: '/api/v1/gatex/ops-agent',
      layout: 'console',
      sidebarOpen: true,
      theme: 'light',
      height: '100%'
    })
    expect(typeof capturedOpts!.token).toBe('string')
    expect((capturedOpts!.token as string).length).toBeGreaterThan(0)

    // Token refresh on unauthorized
    vi.spyOn(tokenRefresh, 'refreshAuthTokens').mockImplementation(async () => {
      localStorage.setItem(storage.UPSTREAM_KEYS.token, 'fresh-upstream-jwt')
      return { access_token: 'fresh-upstream-jwt', refresh_token: 'rt', expires_in: 900, token_type: 'Bearer' }
    })
    ;(capturedOpts!.onUnauthorized as () => void)()
    await flushPromises()
    expect(setToken).toHaveBeenCalledWith('fresh-upstream-jwt')

    // Host navigation via both navigate:<path> and host:navigate payload forms
    const pushSpy = vi.spyOn(router, 'push').mockResolvedValue(undefined)
    ;(capturedOpts!.onAction as (action: string, payload?: unknown) => void)('navigate:/platform/system', {})
    ;(capturedOpts!.onAction as (action: string, payload?: unknown) => void)('host:navigate', { path: '/platform/ops' })
    ;(capturedOpts!.onAction as (action: string, payload?: unknown) => void)('navigate://evil.example', {})
    expect(pushSpy).toHaveBeenCalledWith('/platform/system')
    expect(pushSpy).toHaveBeenCalledWith('/platform/ops')
    expect(pushSpy).toHaveBeenCalledTimes(2)

    w.unmount()
    expect(destroy).toHaveBeenCalledTimes(1)
  })
})
