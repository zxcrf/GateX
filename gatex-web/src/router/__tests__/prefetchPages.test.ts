import { describe, expect, it, vi } from 'vitest'
import { PREFETCH_PATHS, collectLazyComponents, prefetchRoutes, type LazyRoute } from '../prefetchPages'

const dashboard = vi.fn(() => Promise.resolve())
const keys = vi.fn(() => Promise.resolve())
const keysTeam = vi.fn(() => Promise.resolve())
const usage = vi.fn(() => Promise.resolve())
const profile = vi.fn(() => Promise.resolve())
const keysmith = vi.fn(() => Promise.resolve())
const catalog = vi.fn(() => Promise.resolve())
const catalogDetail = vi.fn(() => Promise.resolve())
const staticPage = {}

const routes: LazyRoute[] = [
  { path: '/dashboard', component: dashboard },
  { path: '/keys', component: keys },
  { path: '/keys/team', component: keysTeam },
  { path: '/keysmith', component: keysmith },
  { path: '/usage', component: usage },
  { path: '/profile', component: profile },
  {
    path: '/catalog',
    component: catalog,
    children: [
      { path: ':code(.+)', component: catalogDetail },
      { path: 'settings', component: staticPage }
    ]
  },
  { path: '/team/teams', component: staticPage }
]

describe('collectLazyComponents', () => {
  it('collects only the loaders of routes under the given prefixes, recursing into children', () => {
    const loaders = collectLazyComponents(routes, ['/dashboard', '/keys', '/usage', '/catalog'])
    expect(loaders).toEqual([dashboard, keys, keysTeam, usage, catalog, catalogDetail])
  })

  it('does not invoke the loaders while collecting', () => {
    const loaders = collectLazyComponents(routes, ['/dashboard'])
    expect(loaders).toEqual([dashboard])
    expect(dashboard).not.toHaveBeenCalled()
  })
})

describe('prefetchRoutes', () => {
  it('lists the agreed common pages', () => {
    expect(PREFETCH_PATHS).toEqual([
      '/dashboard',
      '/keys',
      '/usage',
      '/billing',
      '/platform/qos-queues',
      '/platform/routing-policies',
      '/platform/models',
      '/platform/providers',
      '/platform/users',
      '/platform/audit',
      '/platform/system',
      '/platform/jobs',
      '/playground',
      '/catalog',
      '/team/teams'
    ])
  })

  it('does nothing when running under test', () => {
    expect(import.meta.env.MODE).toBe('test')
    prefetchRoutes(routes, ['/dashboard'])
    expect(dashboard).not.toHaveBeenCalled()
  })
})
