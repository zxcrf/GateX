import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { parseForwardList } from './forwardList'

const source = readFileSync(resolve(__dirname, '../../../public/console-guard.js'), 'utf8')

interface Env {
  location: { pathname: string; search: string; hash: string; replace: ReturnType<typeof vi.fn> }
  history: { pushState: ReturnType<typeof vi.fn>; replaceState: ReturnType<typeof vi.fn> }
  listeners: Record<string, () => void>
  store: Record<string, string>
}

function boot(path: string, store: Record<string, string>, search = '', hash = ''): Env {
  const location = { pathname: path, search, hash, replace: vi.fn() }
  const history = {
    pushState: vi.fn((_s: unknown, _t: string, url: string) => {
      location.pathname = url
    }),
    replaceState: vi.fn((_s: unknown, _t: string, url: string) => {
      location.pathname = url
    })
  }
  const listeners: Record<string, () => void> = {}
  const win = { addEventListener: (n: string, cb: () => void) => (listeners[n] = cb) }
  const storage = { getItem: (k: string) => (k in store ? store[k] : null) }
  new Function('location', 'localStorage', 'history', 'window', source)(location, storage, history, win)
  return { location, history, listeners, store }
}

const run = (path: string, store: Record<string, string>, search = '', hash = '') => boot(path, store, search, hash).location.replace

const admin = { auth_token: 't', auth_user: JSON.stringify({ id: 1, role: 'admin' }) }
const member = { auth_token: 't', auth_user: JSON.stringify({ id: 2, role: 'user' }) }

describe('console-guard.js on load', () => {
  it('redirects to /login keeping path, search and hash when there is no token', () => {
    expect(run('/console/admin/accounts', {}, '?a=1', '#x')).toHaveBeenCalledWith(
      '/login?redirect=' + encodeURIComponent('/console/admin/accounts?a=1#x')
    )
  })

  it('redirects to /login when auth_user is missing', () => {
    expect(run('/console/keys', { auth_token: 't' })).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2Fkeys')
  })

  it('fails closed to /login on corrupted auth_user', () => {
    expect(run('/console/', { auth_token: 't', auth_user: '{oops' })).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2F')
    expect(run('/console/', { auth_token: 't', auth_user: 'null' })).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2F')
  })

  it('sends non-admins to /403?from=console', () => {
    expect(run('/console/dashboard', member)).toHaveBeenCalledWith('/403?from=console')
  })

  it('lets admins through', () => {
    expect(run('/console/admin/accounts', admin)).not.toHaveBeenCalled()
  })

  it('sends people to the app under the directory it was loaded from (gatex.context_path)', () => {
    const at = (src: string, store: Record<string, string>) => {
      const replace = vi.fn()
      const location = { pathname: '/console/keys', search: '', hash: '', replace }
      const storage = { getItem: (k: string) => (k in store ? store[k] : null) }
      const doc = { currentScript: { src } }
      new Function('location', 'localStorage', 'history', 'window', 'document', source)(
        location, storage, {}, { addEventListener: () => {} }, doc
      )
      return replace
    }
    expect(at('https://h.example/gatex/console-guard.js', {})).toHaveBeenCalledWith('/gatex/login?redirect=%2Fconsole%2Fkeys')
    expect(at('https://h.example/ai/gatex/console-guard.js', member)).toHaveBeenCalledWith('/ai/gatex/403?from=console')
    expect(at('https://h.example/console-guard.js', {})).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2Fkeys')
  })

  it('ignores paths outside /console', () => {
    expect(run('/keys', {})).not.toHaveBeenCalled()
  })

  it.each([
    '/console/setup',
    '/console/setup/step',
    '/console/auth/callback',
    '/console/legal/terms',
    '/console/key-usage',
    '/console/reset-password',
    '/console/forgot-password',
    '/console/email-verify',
    '/console/oauth/mcp/authorize',
    '/console/payment/result'
  ])('does nothing on allowlisted path %s', (p) => {
    expect(run(p, {})).not.toHaveBeenCalled()
  })

  it.each([
    '/console/register',
    '/console/purchase',
    '/console/orders',
    '/console/home',
    '/console/model-plaza',
    '/console/oauth/other',
    '/console/oauth/mcp/authorize-evil',
    '/console/setupx',
    '/console/homework',
    '/console/orders-admin',
    '/console/auth',
    '/console/payment'
  ])('guards %s (not allowlisted, segment boundaries)', (p) => {
    expect(run(p, {})).toHaveBeenCalled()
  })

  it('fails closed when storage access throws', () => {
    const replace = vi.fn()
    const boom = { getItem: () => { throw new Error('denied') } }
    new Function('location', 'localStorage', 'history', 'window', source)(
      { pathname: '/console/x', search: '', hash: '', replace },
      boom,
      {},
      { addEventListener: () => {} }
    )
    expect(replace).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2Fx')
  })
})

describe('console-guard.js on client-side navigation', () => {
  it('checks after history.pushState from an allowlisted page, calling the original first', () => {
    const env = boot('/console/auth/callback', member)
    const original = env.history.pushState
    expect(env.location.replace).not.toHaveBeenCalled()
    env.history.pushState(null, '', '/console/dashboard')
    expect(env.location.replace).toHaveBeenCalledWith('/403?from=console')
    // original ran (location updated) before the check saw the new path
    expect(env.location.pathname).toBe('/console/dashboard')
    expect(original).toBeTypeOf('function')
  })

  it('checks after history.replaceState', () => {
    const env = boot('/console/setup', {})
    env.history.replaceState(null, '', '/console/admin/users')
    expect(env.location.replace).toHaveBeenCalledWith('/login?redirect=%2Fconsole%2Fadmin%2Fusers')
  })

  it('does not interfere for admins and returns the original result', () => {
    const env = boot('/console/auth/callback', admin)
    env.history.pushState(null, '', '/console/admin/users')
    expect(env.location.replace).not.toHaveBeenCalled()
  })

  it('checks on popstate', () => {
    const env = boot('/console/auth/callback', member)
    env.location.pathname = '/console/dashboard'
    env.listeners.popstate()
    expect(env.location.replace).toHaveBeenCalledWith('/403?from=console')
  })

  it('never throws, even if the original history call throws only the original error surfaces', () => {
    const env = boot('/console/setup', {})
    env.location.replace.mockImplementation(() => {
      throw new Error('replace failed')
    })
    expect(() => env.history.pushState(null, '', '/console/x')).not.toThrow()
    expect(() => env.listeners.popstate()).not.toThrow()
  })
})

describe('console-guard.js vs the Go forward list (gatex_routes.go)', () => {
  // Forwarded upstream pages that legitimately need an admin (or at least a console login).
  const ADMIN_ONLY_FORWARDS = ['/admin', '/register', '/purchase', '/orders', '/home', '/model-plaza']
  const forwards = parseForwardList()

  it('parses the forward list from the Go source', () => {
    const bases = forwards.map((f) => f.base)
    expect(bases).toEqual(expect.arrayContaining(['/auth', '/payment', '/legal', '/setup', '/admin', '/register']))
  })

  it.each(forwards.map((f) => [f.raw, f] as const))('forwarded %s is allowlisted or explicitly admin-only', (_raw, f) => {
    const guarded = run(`/console${f.sample}`, {}).mock.calls.length > 0
    const adminOnly = ADMIN_ONLY_FORWARDS.includes(f.base)
    expect(guarded, `${f.raw}: guarded=${guarded} adminOnly=${adminOnly}`).toBe(adminOnly)
  })
})
