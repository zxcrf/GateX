import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createAistackDevAutoLoginMiddleware } from '../devAutoLogin'
import type { DevelopmentRouting } from '../devProxy'

const options = { enabled: true, account: 'dev@example.com', password: 'secret', backendOrigin: 'https://aistack.example' }
const development: DevelopmentRouting = {
  contextPath: '/qa/shell',
  routePrefix: '/qa/shell/work/gx',
  apiBaseURL: '/qa/shell/work/gx/api/v1',
  aistack: {
    entry: '/qa/shell/ai/micro.html',
    routePrefix: '/qa/shell/ai',
    apiBaseURL: '/qa/shell/ai/api/v1'
  }
}

function request(url: string, cookie?: string, accept = 'text/html') {
  return { method: 'GET', url, headers: { accept, ...(cookie ? { cookie } : {}) } } as any
}

function response() {
  return { setHeader: vi.fn() } as any
}

describe('AIStack dev auto login', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('creates a session before the first AIStack page and forwards auth cookies', async () => {
    const cookies = ['token_nexus_access=access; Path=/; HttpOnly', 'token_nexus_refresh=refresh; Path=/; HttpOnly']
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, headers: { getSetCookie: () => cookies } })
    vi.stubGlobal('fetch', fetchMock)
    const middleware = createAistackDevAutoLoginMiddleware(options)
    const res = response()
    const next = vi.fn()

    await middleware(request('/app/aistack/admin/gpu-instances'), res, next)

      expect(fetchMock).toHaveBeenCalledWith('https://aistack.example/token/api/v1/auth/login', expect.objectContaining({ method: 'POST' }))
      expect(res.setHeader).toHaveBeenCalledWith('Set-Cookie', cookies)
      expect(next).toHaveBeenCalledTimes(1)
  })

  it('replaces an existing access cookie so a stale account session cannot persist', async () => {
    const cookies = ['token_nexus_access=new-access; Path=/; HttpOnly', 'token_nexus_refresh=new-refresh; Path=/; HttpOnly']
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, headers: { getSetCookie: () => cookies } })
    vi.stubGlobal('fetch', fetchMock)
    const middleware = createAistackDevAutoLoginMiddleware(options)
    const res = response()

    await middleware(request('/app/aistack/gpu-templates', 'token_nexus_access=old-admin'), res, vi.fn())

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(res.setHeader).toHaveBeenCalledWith('Set-Cookie', cookies)
  })

  it('does not run when disabled or outside Portal pages', async () => {
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    const disabled = createAistackDevAutoLoginMiddleware({ ...options, enabled: false })
    const other = createAistackDevAutoLoginMiddleware(options)

    await disabled(request('/app/gatex/keys'), response(), vi.fn())
    await other(request('/dashboard'), response(), vi.fn())

    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('uses configured Portal pages and never intercepts micro resources or APIs', async () => {
    const cookies = ['token_nexus_access=access; Path=/; HttpOnly']
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, headers: { getSetCookie: () => cookies } })
    vi.stubGlobal('fetch', fetchMock)
    const middleware = createAistackDevAutoLoginMiddleware({ ...options, development })

    await middleware(request('/qa/shell/work/gx/dashboard'), response(), vi.fn())
    await middleware(request('/qa/shell/ai/admin/models'), response(), vi.fn())
    await middleware(request('/qa/shell/ai/api/v1/users/me', undefined, 'application/json'), response(), vi.fn())
    await middleware(request('/qa/shell/ai/micro.html'), response(), vi.fn())
    await middleware(request('/qa/shell/ai/qa-ai.js', undefined, '*/*'), response(), vi.fn())

    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('logs in once on a Portal entry page load so later SPA clicks use the dev account', async () => {
    const cookies = ['token_nexus_access=access; Path=/; HttpOnly', 'token_nexus_refresh=refresh; Path=/; HttpOnly']
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, headers: { getSetCookie: () => cookies } })
    vi.stubGlobal('fetch', fetchMock)
    const middleware = createAistackDevAutoLoginMiddleware(options)
    const res = response()

    await middleware(request('/app/gatex/dashboard'), res, vi.fn())

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(res.setHeader).toHaveBeenCalledWith('Set-Cookie', cookies)
  })
})
