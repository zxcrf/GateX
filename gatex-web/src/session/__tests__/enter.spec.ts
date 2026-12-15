import { describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { roleSafeRedirect } from '../enter'

const router = createRouter({
  history: createMemoryHistory(),
  routes: [
    { path: '/platform/dashboard', component: {}, meta: { access: 'member', roles: ['platform_admin'] } },
    { path: '/team/dashboard', component: {}, meta: { access: 'member', roles: ['team_admin', 'platform_admin'] } },
    { path: '/dashboard', component: {}, meta: { access: 'member' } },
    { path: '/keys', component: {}, meta: { access: 'member' } },
    { path: '/login', component: {}, meta: { access: 'public', layout: 'auth' } }
  ]
})

describe('roleSafeRedirect', () => {
  it('sends a member back to their dashboard instead of a platform-only target', () => {
    expect(roleSafeRedirect(router, '/platform/dashboard', { roles: ['team_member'], hasMember: true })).toBe('/dashboard')
    expect(roleSafeRedirect(router, '/platform/dashboard', { roles: ['team_admin'], hasMember: true })).toBe('/team/dashboard')
  })

  it('keeps the redirect when the person has the required role', () => {
    expect(roleSafeRedirect(router, '/platform/dashboard', { roles: ['platform_admin'], hasMember: true })).toBe('/platform/dashboard')
    expect(roleSafeRedirect(router, '/keys', { roles: ['team_member'], hasMember: true })).toBe('/keys')
  })

  it('falls back to the dashboard for auth pages and unknown targets', () => {
    expect(roleSafeRedirect(router, '/login?redirect=/keys', { roles: ['team_member'], hasMember: true })).toBe('/dashboard')
    expect(roleSafeRedirect(router, '/not-a-page', { roles: ['team_member'], hasMember: true })).toBe('/dashboard')
  })
})
