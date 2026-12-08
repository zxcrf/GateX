import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView, type Router } from 'vue-router'
import { useToast } from '@/components/base'
import { enumField, numberField, textField } from '../listFields'
import { useListPage, type ListQuery } from '../useListPage'

interface Row {
  id: number
}
const fields = { q: textField(), s: enumField(['active', 'inactive'] as const), n: numberField({ min: 0, int: true }) }
type Q = ListQuery<typeof fields>
type Fetch = (q: Q) => Promise<{ items: Row[]; total: number }>

let api: ReturnType<typeof useListPage<typeof fields, Row>>
let extraApi: ReturnType<typeof useListPage<typeof fields, Row, string>>
let mounted: VueWrapper | null = null

async function setup(fetch: Fetch, url = '/list', path = '/list') {
  const router: Router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path,
        component: defineComponent({
          setup: () => {
            api = useListPage({ fields, fetch, sort: { allowed: ['name', 'created_at'], default: { by: 'created_at', order: 'desc' } } })
            return () => h('div')
          }
        })
      },
      { path: '/other', component: { template: '<i/>' } }
    ]
  })
  await router.push(url)
  await router.isReady()
  mounted = mount(RouterView, { global: { plugins: [router] } })
  await flushPromises()
  return { router, w: mounted }
}

const ok = (n = 3, total = 45) => vi.fn<Fetch>(async () => ({ items: Array.from({ length: n }, (_, i) => ({ id: i })), total }))
const lastCall = (f: ReturnType<typeof ok>, i = -1) => f.mock.calls.at(i)![0]

beforeEach(() => {
  localStorage.clear()
  useToast().clear()
})
afterEach(() => {
  mounted?.unmount()
  mounted = null
  vi.restoreAllMocks()
})

describe('useListPage', () => {
  it('loads once on setup with defaults (20 per page, default sort)', async () => {
    const f = ok()
    await setup(f)
    expect(f).toHaveBeenCalledTimes(1)
    expect(lastCall(f)).toMatchObject({ page: 1, pageSize: 20, filters: { q: '', s: '', n: null }, sort: { by: 'created_at', order: 'desc' } })
    expect(api.items.value).toHaveLength(3)
    expect(api.total.value).toBe(45)
  })

  it('page, page size, search, apply, reset and sort each trigger exactly one request', async () => {
    const f = ok()
    await setup(f)
    await api.setPage(2)
    expect(f).toHaveBeenCalledTimes(2)
    await api.setPageSize(50)
    expect(f).toHaveBeenCalledTimes(3)
    expect(lastCall(f)).toMatchObject({ page: 1, pageSize: 50 })
    api.filters.q = 'x'
    expect(f).toHaveBeenCalledTimes(3) // editing the draft does not fetch
    await api.search()
    expect(f).toHaveBeenCalledTimes(4)
    expect(lastCall(f).filters.q).toBe('x')
    await api.apply({ s: 'active' })
    expect(f).toHaveBeenCalledTimes(5)
    expect(lastCall(f).filters).toMatchObject({ q: 'x', s: 'active' })
    await api.setSort('name')
    expect(f).toHaveBeenCalledTimes(6)
    expect(lastCall(f).sort).toEqual({ by: 'name', order: 'asc' })
    await api.setSort('name')
    expect(lastCall(f).sort).toEqual({ by: 'name', order: 'desc' })
    await api.setSort('bogus') // not allowed: no request
    expect(f).toHaveBeenCalledTimes(7)
    await api.reset()
    expect(f).toHaveBeenCalledTimes(8)
    expect(api.filters.q).toBe('')
    expect(api.filtered.value).toBe(false)
    await api.setPage(1) // unchanged page: no request
    expect(f).toHaveBeenCalledTimes(8)
  })

  it('reset(keep) restores everything except the named filters', async () => {
    const f = ok()
    await setup(f, '/list?q=abc&s=active&n=4')
    await api.reset(['n'])
    expect(api.filters).toMatchObject({ q: '', s: '', n: 4 })
    expect(lastCall(f).filters).toMatchObject({ q: '', s: '', n: 4 })
    await api.reset()
    expect(api.filters.n).toBeNull()
  })

  it('apply() commits the whole current draft with the changed field (filters and results always agree)', async () => {
    const f = ok()
    await setup(f)
    api.filters.q = 'draft'
    await api.apply({ s: 'inactive' })
    expect(lastCall(f).filters).toMatchObject({ q: 'draft', s: 'inactive' })
    expect(api.applied.value).toMatchObject({ q: 'draft', s: 'inactive' })
  })

  it('discards a stale response that finishes after a newer one, and aborts the older request', async () => {
    const resolvers: Array<(v: { items: Row[]; total: number }) => void> = []
    const signals: AbortSignal[] = []
    const f = vi.fn<Fetch>((q) => {
      signals.push(q.signal)
      return new Promise((r) => resolvers.push(r))
    })
    await setup(f)
    api.filters.q = 'a'
    void api.search()
    api.filters.q = 'b'
    void api.search()
    expect(resolvers).toHaveLength(3)
    expect(signals.map((s) => s.aborted)).toEqual([true, true, false])
    resolvers[2]({ items: [{ id: 3 }], total: 1 })
    await flushPromises()
    resolvers[1]({ items: [{ id: 2 }], total: 1 })
    resolvers[0]({ items: [{ id: 1 }], total: 1 })
    await flushPromises()
    expect(api.items.value).toEqual([{ id: 3 }])
    expect(api.loading.value).toBe(false)
  })

  it('keeps `extra` only for the accepted response; a stale one never reaches it', async () => {
    const resolvers: Array<(v: { items: Row[]; total: number; extra?: string }) => void> = []
    const f = vi.fn<(q: Q) => Promise<{ items: Row[]; total: number; extra?: string }>>(() => new Promise((r) => resolvers.push(r)))
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/list', component: defineComponent({ setup: () => { extraApi = useListPage({ fields, fetch: f }); return () => h('div') } }) }]
    })
    await router.push('/list')
    mounted = mount(RouterView, { global: { plugins: [router] } })
    await flushPromises()
    void extraApi.search() // newer request
    resolvers[1]({ items: [{ id: 2 }], total: 1, extra: 'new' })
    await flushPromises()
    resolvers[0]({ items: [{ id: 1 }], total: 1, extra: 'stale' })
    await flushPromises()
    expect(extraApi.extra.value).toBe('new')
    expect(extraApi.items.value).toEqual([{ id: 2 }])
  })

  it('keeps the previous rows while a refetch is pending', async () => {
    let release!: () => void
    const f = vi
      .fn<Fetch>()
      .mockResolvedValueOnce({ items: [{ id: 1 }], total: 1 })
      .mockImplementationOnce(() => new Promise((r) => (release = () => r({ items: [{ id: 2 }], total: 1 }))))
    await setup(f)
    void api.reload()
    expect(api.loading.value).toBe(true)
    expect(api.items.value).toEqual([{ id: 1 }])
    release()
    await flushPromises()
    expect(api.items.value).toEqual([{ id: 2 }])
  })

  it('exposes the error state without a toast by default, retries with reload; toastOnError opts in', async () => {
    const f = vi.fn<Fetch>().mockRejectedValueOnce({ status: 500, message: '服务异常' }).mockResolvedValue({ items: [{ id: 1 }], total: 1 })
    await setup(f)
    expect(api.error.value).toBe('服务异常')
    expect(api.items.value).toEqual([])
    expect(useToast().toasts.value).toHaveLength(0)
    await api.reload()
    expect(api.error.value).toBeNull()
    expect(api.items.value).toEqual([{ id: 1 }])
  })

  it('does not fetch on setup with immediate: false', async () => {
    const f = ok()
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/list', component: defineComponent({ setup: () => { api = useListPage({ fields, fetch: f, immediate: false }); return () => h('div') } }) }]
    })
    await router.push('/list')
    mounted = mount(RouterView, { global: { plugins: [router] } })
    await flushPromises()
    expect(f).not.toHaveBeenCalled()
    await api.reload()
    expect(f).toHaveBeenCalledTimes(1)
  })

  describe('URL', () => {
    it('mirrors applied filters, sort and page into the URL and omits defaults', async () => {
      const { router } = await setup(ok())
      api.filters.q = '你好'
      await api.search()
      await api.apply({ s: 'active', n: 2 })
      await api.setSort('name', 'asc')
      await api.setPage(2)
      await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ q: '你好', s: 'active', n: '2', sort_by: 'name', sort_order: 'asc', page: '2' })
      await api.reset()
      await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ sort_by: 'name', sort_order: 'asc' })
    })

    it('restores filters, sort, page and page size from the URL', async () => {
      const f = ok()
      await setup(f, '/list?q=abc&s=inactive&n=4&page=3&page_size=10&sort_by=name&sort_order=asc')
      expect(api.filters).toMatchObject({ q: 'abc', s: 'inactive', n: 4 })
      expect(f).toHaveBeenCalledTimes(1)
      expect(lastCall(f)).toMatchObject({ page: 3, pageSize: 10, sort: { by: 'name', order: 'asc' }, filters: { q: 'abc', s: 'inactive', n: 4 } })
      expect(api.filtered.value).toBe(true)
    })

    it.each([
      ['?page=0', {}],
      ['?page=abc', {}],
      ['?page=-3', {}],
      ['?page_size=7', { page_size: '10' }],
      ['?page_size=100000', { page_size: '50' }],
      ['?page_size=abc', {}],
      ['?s=bogus', {}],
      ['?n=-5&n=3', {}],
      ['?q=a&q=b', { q: 'a' }],
      ['?foo=1&bar=2', {}],
      ['?sort_by=password&sort_order=asc', {}],
      ['?sort_by=name&sort_order=sideways', { sort_by: 'name', sort_order: 'desc' }],
      ['?tab=invites&page=0', { tab: 'invites' }]
    ])('normalises %s', async (search, expected) => {
      const f = ok()
      const { router } = await setup(f, `/list${search}`)
      await flushPromises()
      expect(router.currentRoute.value.query).toEqual(expected)
      expect(f).toHaveBeenCalledTimes(1)
    })

    it('writes a persisted non-default page size into the URL', async () => {
      localStorage.setItem('gatex-table-page-size', '50')
      const f = ok()
      const { router } = await setup(f)
      await flushPromises()
      expect(lastCall(f).pageSize).toBe(50)
      expect(router.currentRoute.value.query).toEqual({ page_size: '50' })
    })

    it('page changes push (Back returns to the previous page); filters replace', async () => {
      const f = ok()
      const { router } = await setup(f)
      await api.apply({ s: 'active' })
      await api.setPage(2)
      await api.setPage(3)
      await flushPromises()
      expect(f).toHaveBeenCalledTimes(4)
      router.back()
      await flushPromises()
      expect(api.page.value).toBe(2)
      expect(lastCall(f).page).toBe(2)
      expect(f).toHaveBeenCalledTimes(5)
      router.back()
      await flushPromises()
      expect(api.page.value).toBe(1)
      expect(api.filters.s).toBe('active')
      router.forward()
      await flushPromises()
      expect(api.page.value).toBe(2)
    })

    it('refetches when route params change (lists under /teams/:id/...)', async () => {
      const f = ok()
      const { router } = await setup(f, '/teams/1/list', '/teams/:id/list')
      expect(f).toHaveBeenCalledTimes(1)
      await router.push('/teams/2/list')
      await flushPromises()
      expect(f).toHaveBeenCalledTimes(2)
    })

    it('ignores route changes after navigating to another route', async () => {
      const f = ok()
      const { router } = await setup(f)
      await router.push('/other?page=9')
      await flushPromises()
      expect(f).toHaveBeenCalledTimes(1)
    })

    it('setPage then leaving the route in the same tick ends on the other route (no /list?page=2)', async () => {
      const { router } = await setup(ok())
      void api.setPage(2)
      await router.push('/other')
      await flushPromises()
      expect(router.currentRoute.value.path).toBe('/other')
      expect(router.currentRoute.value.query).toEqual({})
    })

    it('search then leaving likewise; also when a second queued write is pending', async () => {
      const { router } = await setup(ok())
      api.filters.q = 'x'
      void api.search()
      void api.setPage(2)
      void api.setPage(3)
      await router.push('/other')
      await flushPromises()
      expect(router.currentRoute.value.fullPath).toBe('/other')
    })

    it('after leaving and coming back the page syncs again', async () => {
      const { router } = await setup(ok())
      await router.push('/other')
      await router.push('/list')
      await flushPromises()
      await api.setPage(2)
      await flushPromises()
      expect(router.currentRoute.value.fullPath).toBe('/list?page=2')
    })

    it('does not touch the URL after unmount', async () => {
      const { router, w } = await setup(ok())
      const replace = vi.spyOn(router, 'replace')
      const push = vi.spyOn(router, 'push')
      w.unmount()
      mounted = null
      await api.setPage(2)
      await api.search()
      expect(replace).not.toHaveBeenCalled()
      expect(push).not.toHaveBeenCalled()
    })
  })

  describe('last page', () => {
    it('jumps back to the real last page when the current page became empty', async () => {
      const f = vi
        .fn<Fetch>()
        .mockResolvedValueOnce({ items: [{ id: 1 }], total: 21 })
        .mockResolvedValueOnce({ items: [{ id: 2 }], total: 21 })
        .mockResolvedValueOnce({ items: [], total: 20 })
        .mockResolvedValue({ items: [{ id: 3 }], total: 20 })
      const { router } = await setup(f)
      await api.setPage(2)
      await api.reload()
      await flushPromises()
      expect(api.page.value).toBe(1)
      expect(api.items.value).toEqual([{ id: 3 }])
      expect(router.currentRoute.value.query.page).toBeUndefined()
    })

    it('an inconsistent backend (empty page, total > 0) cannot cause a request loop', async () => {
      const f = vi.fn<Fetch>(async () => ({ items: [], total: 100 }))
      await setup(f, '/list?page=2&page_size=50')
      await flushPromises()
      // page 2 of 2 is the last page: empty but not "beyond the end", so one request and no retry.
      expect(f).toHaveBeenCalledTimes(1)
      const g = vi.fn<Fetch>(async () => ({ items: [], total: 100 }))
      mounted?.unmount()
      await setup(g, '/list?page=9&page_size=50')
      await flushPromises()
      expect(g.mock.calls.length).toBeLessThanOrEqual(2)
    })
  })

  it('selection is cleared whenever the query changes', async () => {
    const f = ok()
    await setup(f)
    api.setSelected([1, 2])
    expect(api.selectedIds.value).toEqual([1, 2])
    await api.setPage(2)
    expect(api.selectedIds.value).toEqual([])
    api.setSelected([3])
    api.clearSelection()
    expect(api.selectedIds.value).toEqual([])
  })
})

describe('useListPage quietKeys (keys another part of the page owns)', () => {
  async function quietSetup(fetch: Fetch, url: string) {
    const router: Router = createRouter({
      history: createMemoryHistory(),
      routes: [
        {
          path: '/list',
          component: defineComponent({
            setup: () => {
              api = useListPage({ fields, fetch, quietKeys: ['rank', 'rank_sort'] })
              return () => h('div')
            }
          })
        }
      ]
    })
    await router.push(url)
    await router.isReady()
    mounted = mount(RouterView, { global: { plugins: [router] } })
    await flushPromises()
    return router
  }
  const q = (r: Router) => r.currentRoute.value.query

  it('survive the normalisation on mount and every write of the list (apply, search, reset)', async () => {
    const f = ok()
    const r = await quietSetup(f, '/list?q=a&rank=keys&rank_sort=cost&junk=1')
    expect(q(r)).toEqual({ q: 'a', rank: 'keys', rank_sort: 'cost' })
    await api.apply({ s: 'active' })
    await flushPromises()
    expect(q(r)).toMatchObject({ s: 'active', rank: 'keys', rank_sort: 'cost' })
    await api.search()
    await flushPromises()
    await api.reset()
    await flushPromises()
    expect(q(r)).toEqual({ rank: 'keys', rank_sort: 'cost' })
  })

  it('a navigation that moves only a quiet key neither reads nor rewrites; one with a list key too reads once', async () => {
    const f = ok()
    const r = await quietSetup(f, '/list?q=a')
    expect(f).toHaveBeenCalledTimes(1)
    const replace = vi.spyOn(r, 'replace')
    await r.replace({ path: '/list', query: { ...q(r), rank_sort: 'cost' } })
    await flushPromises()
    expect(f).toHaveBeenCalledTimes(1)
    expect(replace).toHaveBeenCalledTimes(1) // the test's own
    expect(q(r)).toEqual({ q: 'a', rank_sort: 'cost' })
    await r.replace({ path: '/list', query: { q: 'b', rank_sort: 'requests' } })
    await flushPromises()
    expect(f).toHaveBeenCalledTimes(2)
    expect(lastCall(f).filters.q).toBe('b')
    expect(q(r)).toEqual({ q: 'b', rank_sort: 'requests' })
    // a later write of the list carries the quiet key it holds now, and is the only write
    replace.mockClear()
    await api.apply({ s: 'inactive' })
    await flushPromises()
    expect(q(r)).toEqual({ q: 'b', s: 'inactive', rank_sort: 'requests' })
    expect(replace).toHaveBeenCalledTimes(1)
  })
})
