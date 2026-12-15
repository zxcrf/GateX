import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick, type WritableComputedRef } from 'vue'
import { getPortalMenu } from '@/api/portalMenu'
import { i18n } from '@/i18n'
import { menuAnswer } from './__tests__/menuFixture'
import { MENU_RETRY_BASE_MS, usePortalMenuStore } from './menuStore'

vi.mock('@/api/portalMenu', () => ({ getPortalMenu: vi.fn() }))
const read = vi.mocked(getPortalMenu)
const locale = i18n.global.locale as WritableComputedRef<string>

beforeEach(() => {
  vi.useFakeTimers()
  read.mockReset()
  setActivePinia(createPinia())
})
afterEach(() => {
  locale.value = 'zh-CN'
  vi.useRealTimers()
})

describe('the Portal menu store', () => {
  it('holds what the server sent', async () => {
    read.mockResolvedValue(menuAnswer('team_member'))
    const store = usePortalMenuStore()
    await store.load()
    expect(store.items.flatMap((g) => g.children!.map((c) => c.key))).toEqual(['dashboard', 'keys', 'catalog', 'playground', 'usage', 'bills'])
  })

  it('keeps raw entries and resolves labels again on locale changes without another request', async () => {
    const entries = [{
      key: 'dashboard', icon: 'dashboard', path: '/app/gatex/dashboard',
      labels: { 'zh-CN': '仪表盘', 'en': 'Dashboard' }
    }]
    read.mockResolvedValue(entries)
    const store = usePortalMenuStore()
    await store.load()
    expect(store.entries).toEqual(entries)
    expect(store.items[0].label).toBe('仪表盘')

    locale.value = 'en'
    await nextTick()
    expect(store.items[0].label).toBe('Dashboard')
    expect(read).toHaveBeenCalledTimes(1)

    locale.value = 'fr-FR'
    await nextTick()
    expect(store.items[0].label).toBe('仪表盘')
    expect(read).toHaveBeenCalledTimes(1)
  })

  it('reads again after a failure, and stops when signed out', async () => {
    read.mockRejectedValueOnce(new Error('503')).mockResolvedValue(menuAnswer('team_member'))
    const store = usePortalMenuStore()
    await store.load()
    expect(store.items).toEqual([])
    await vi.advanceTimersByTimeAsync(MENU_RETRY_BASE_MS)
    expect(store.items).not.toEqual([])

    read.mockRejectedValue(new Error('503'))
    await store.load()
    const calls = read.mock.calls.length
    store.clear()
    await vi.advanceTimersByTimeAsync(10 * 60_000)
    expect(read).toHaveBeenCalledTimes(calls)
  })

  it('drops an answer for the previous identity', async () => {
    let answer!: (v: ReturnType<typeof menuAnswer>) => void
    read.mockImplementationOnce(() => new Promise((r) => (answer = r)))
    read.mockResolvedValueOnce(menuAnswer('team_member'))
    const store = usePortalMenuStore()
    const first = store.load()
    await store.load()
    answer(menuAnswer('platform_admin'))
    await first
    expect(store.items.some((g) => g.key === 'system')).toBe(false)
  })

  it('exposes loading from the start of the request until it settles', async () => {
    let answer!: (v: ReturnType<typeof menuAnswer>) => void
    read.mockImplementationOnce(() => new Promise((r) => (answer = r)))
    const store = usePortalMenuStore()
    const loading = store.load()
    expect(store.loading).toBe(true)
    answer(menuAnswer('team_member'))
    await loading
    expect(store.loading).toBe(false)
  })

  it('stays loading through a failure and its retry wait, and clears on the retried success', async () => {
    read.mockRejectedValueOnce(new Error('503')).mockResolvedValue(menuAnswer('team_member'))
    const store = usePortalMenuStore()
    await store.load()
    expect(store.loading).toBe(true)
    await vi.advanceTimersByTimeAsync(MENU_RETRY_BASE_MS)
    expect(store.loading).toBe(false)
    expect(store.items).not.toEqual([])
  })

  it('clear drops the loading state and a stale answer does not resurrect it', async () => {
    let answer!: (v: ReturnType<typeof menuAnswer>) => void
    read.mockImplementationOnce(() => new Promise((r) => (answer = r)))
    const store = usePortalMenuStore()
    const loading = store.load()
    expect(store.loading).toBe(true)
    store.clear()
    expect(store.loading).toBe(false)
    answer(menuAnswer('team_member'))
    await loading
    expect(store.loading).toBe(false)
  })
})
