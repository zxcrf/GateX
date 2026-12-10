import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createAistackDevAutoLoginMiddleware } from '../devAutoLogin'

const options = { enabled: true, account: 'dev@example.com', password: 'secret', backendOrigin: 'https://aistack.example' }

function request(url: string, cookie?: string) {
  return { method: 'GET', url, headers: cookie ? { cookie } : {} } as any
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
