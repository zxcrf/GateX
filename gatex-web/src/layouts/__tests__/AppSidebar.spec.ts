import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockComplianceRequired, setMockFlags } from '@/api/mock/adminData'
import { setMockFault } from '@/api/mock'
import { setMockHigressImport } from '@/api/mock/higressData'
import { setHttpHooks } from '@/api/http'
import { getAdminSettings } from '@/api/settings'
import { FEATURES_RETRY_BASE_MS, useFeaturesStore } from '@/stores/features'
import { useSessionStore } from '@/stores/session'
import AppSidebar from '../AppSidebar.vue'
import { SIDEBAR_COLLAPSED_KEY } from '../sidebarState'
import type { MenuItem } from '@/navigation/menu'
import { toMenuItems } from '@/portal/menu'
import { menuAnswer } from '@/portal/__tests__/menuFixture'
import { $, $$, captureRequests, loginAs, waitFor } from '../../views/team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

afterEach(() => {
  vi.restoreAllMocks()
  setHttpHooks({ getEpoch: () => 0, onGatexSessionInvalid: () => {}, recoverUpstreamSession: async () => false, onUpstreamSessionLost: () => {} })
  cleanup()
})

async function open(email: string, index = 0, path = '/dashboard', setup?: () => void, menuItems?: MenuItem[]) {
  const { pinia } = await loginAs(email, index)
  setup?.()
  const cap = captureRequests()
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
  await router.push(path)
  mountReal(AppSidebar, { props: { open: true, ...(menuItems ? { menuItems } : {}) }, global: { plugins: [router, pinia] } })
  await flushPromises()
  // Resolves once the reads the sidebar started have been answered (it sends nothing by itself then).
  const answered = () => useFeaturesStore(pinia).ensure({ admin: email === 'admin@gatex.dev' })
  const features = () => useFeaturesStore(pinia)
  return { router, cap, answered, features }
}

const labels = () => $$('nav a').map((a) => a.textContent!.trim())
// The group titles: the fold buttons of the collapsible groups (AIStack SidebarSection).
const sections = () => $$('nav [data-test=sidebar-section-title]').map((d) => d.textContent!.trim())
const settled = async () => {
  await flushPromises()
  await flushPromises()
}

describe('AppSidebar menu per role (v1-plan section 2)', () => {
  it('a member', async () => {
    await open('bob@gatex.dev', 0)
    expect(sections()).toEqual(['总览', '模型服务', '用量与计费'])
    expect(labels()).toEqual(['仪表盘', 'API 密钥', '模型广场', '模型体验', '调用明细', '账单 & 充值'])
    expect($$('nav a').find((a) => a.textContent!.trim() === '模型广场')!.getAttribute('href')).toBe('/catalog')
    expect($$('nav a').find((a) => a.textContent!.trim() === '模型体验')!.getAttribute('href')).toBe('/playground')
    // a member's one view is 我的
    expect($$('nav a').find((a) => a.textContent!.trim() === '仪表盘')!.getAttribute('href')).toBe('/dashboard')
  })

  it('a team admin', async () => {
    await open('alice@gatex.dev', 0)
    expect(sections()).toEqual(['总览', '模型服务', '用量与计费', '团队'])
    // one 仪表盘 entry (no separate 工作台), opening on 团队
    // 限流策略 is the platform administrator's: a team administrator sets a member's limits on 团队管理 → 成员
    expect(labels()).toEqual(['仪表盘', '运营报表', 'API 密钥', '模型广场', '模型体验', '调用明细', '用量透视', '账单 & 充值', '团队管理', '模型授权'])
    expect($$('nav a').find((a) => a.textContent!.trim() === '模型授权')!.getAttribute('href')).toBe('/team/model-grants')
    expect($$('nav a').find((a) => a.textContent!.trim() === '仪表盘')!.getAttribute('href')).toBe('/team/dashboard')
    expect($$('[data-test=external-mark]')).toHaveLength(0)
  })

  it('the platform admin: native pages only, no 高级控制台 section and no link into the console; Higress 迁移 is off by default', async () => {
    const { cap, answered } = await open('admin@gatex.dev', 0)
    await answered()
    await settled()
    expect(sections()).toEqual(['总览', '模型服务', '用量与计费', '团队', '系统'])
    expect(labels()).toEqual([
      '仪表盘', '运营报表', '运维监控', 'API 密钥',
      '模型广场', '模型体验', '模型供应商', '模型管理', '资源队列', '调度策略', '限流策略',
      '调用明细', '用量透视', '账单 & 充值', '套餐订购', 'FinOps',
      '团队管理', '模型授权',
      '用户管理', '公告管理', '审计日志', '用量审计', '系统状态', '后台任务与调度', '运维智能体', '系统设置'
    ])
    const href = (label: string) => $$('nav a').find((a) => a.textContent!.trim() === label)!.getAttribute('href')
    expect(href('仪表盘')).toBe('/platform/dashboard')
    expect(href('运维监控')).toBe('/platform/ops')
    expect(href('模型广场')).toBe('/catalog')
    expect(href('模型体验')).toBe('/playground')
    expect(href('模型管理')).toBe('/platform/models')
    expect(href('资源队列')).toBe('/platform/qos-queues')
    expect(href('调度策略')).toBe('/platform/routing-policies')
    expect(href('公告管理')).toBe('/platform/announcements')
    expect(href('审计日志')).toBe('/platform/audit')
    expect(href('用量审计')).toBe('/platform/usage-audit')
    expect(href('账单 & 充值')).toBe('/billing')
    expect(href('套餐订购')).toBe('/platform/subscriptions')
    expect(href('FinOps')).toBe('/platform/finops')
    expect(href('模型供应商')).toBe('/platform/providers')
    expect(href('限流策略')).toBe('/team/limits')
    expect(href('模型授权')).toBe('/team/model-grants')
    expect(href('用户管理')).toBe('/platform/users')
    expect(href('系统状态')).toBe('/platform/system')
    expect(href('后台任务与调度')).toBe('/platform/jobs')
    expect(href('运维智能体')).toBe('/platform/ops-agent')
    expect(href('系统设置')).toBe('/platform/settings')
    expect($$('nav a').some((a) => a.getAttribute('href')!.startsWith('/console'))).toBe(false)
    expect($$('[data-test=external-mark]')).toHaveLength(0)
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)
    expect(cap.where('GET', '/admin/settings')).toHaveLength(1)
  })

  it('the upstream switches add or remove no entry', async () => {
    const { answered } = await open('admin@gatex.dev', 0, '/dashboard', () => setMockFlags({ model_plaza_enabled: false, ops_monitoring_enabled: false }))
    await answered()
    await settled()
    expect(labels()).toHaveLength(26)
    expect(labels()).toEqual(expect.arrayContaining(['运维监控', '模型广场', '模型体验', '模型管理', '系统设置']))
  })
})

describe('AppSidebar: Higress 迁移 follows the server configuration (gatex.higress_import.enabled, off by default)', () => {
  it('switched on: the entry appears once the team context says so, last in 系统, leading to its page', async () => {
    const { answered } = await open('admin@gatex.dev')
    await answered()
    await settled()
    expect(labels()).not.toContain('Higress 迁移')
    setMockHigressImport(true)
    await useSessionStore().refreshTeamContext()
    await waitFor(() => labels().includes('Higress 迁移'))
    expect(labels().slice(-2)).toEqual(['系统设置', 'Higress 迁移'])
    expect($$('nav a').find((a) => a.textContent!.trim() === 'Higress 迁移')!.getAttribute('href')).toBe('/platform/higress-import')
    // Switched off again: the entry goes.
    setMockHigressImport(false)
    await useSessionStore().refreshTeamContext()
    await waitFor(() => !labels().includes('Higress 迁移'))
  })

  it('switched on: a team admin still does not see it', async () => {
    const { answered } = await open('alice@gatex.dev')
    await answered()
    setMockHigressImport(true)
    await useSessionStore().refreshTeamContext()
    await settled()
    expect(useSessionStore().higressImport).toBe(false)
    expect(labels()).not.toContain('Higress 迁移')
  })
})

describe('AppSidebar: 运维监控 is a native page, offered whatever ops_monitoring_enabled says', () => {
  it('off: the entry stays (the page says the switch is off) and leads to the native page', async () => {
    const { cap, answered } = await open('admin@gatex.dev', 0, '/dashboard', () => setMockFlags({ ops_monitoring_enabled: false }))
    await answered()
    await settled()
    expect(cap.where('GET', '/admin/settings')).toHaveLength(1)
    expect($$('nav a').find((a) => a.textContent!.trim() === '运维监控')!.getAttribute('href')).toBe('/platform/ops')
    expect(labels()).toContain('仪表盘')
  })

  it('unreadable (500): the link is shown', async () => {
    const { cap } = await open('admin@gatex.dev', 0, '/dashboard', () => {
      setMockFlags({ ops_monitoring_enabled: false })
      setMockFault({ method: 'GET', path: '/admin/settings', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    })
    await waitFor(() => labels().includes('运维监控'))
    expect(cap.where('GET', '/admin/settings')).toHaveLength(1)
  })

  it('unreadable because compliance is not acknowledged (423): the link is shown and nobody is sent to the confirmation page', async () => {
    const onComplianceRequired = vi.fn()
    setHttpHooks({ getEpoch: () => 0, onGatexSessionInvalid: () => {}, recoverUpstreamSession: async () => false, onUpstreamSessionLost: () => {}, onComplianceRequired })
    const { cap } = await open('admin@gatex.dev', 0, '/dashboard', () => setMockComplianceRequired(true))
    await waitFor(() => labels().includes('运维监控'))
    await settled()
    expect(cap.where('GET', '/admin/settings')).toHaveLength(1)
    expect(onComplianceRequired).not.toHaveBeenCalled()
    // A page's own read of the same endpoint still does (the hook is what navigates).
    await expect(getAdminSettings()).rejects.toMatchObject({ status: 423 })
    expect(onComplianceRequired).toHaveBeenCalledTimes(1)
  })

  it('only the platform administrator asks for the admin settings; everyone reads the public ones', async () => {
    const { cap, answered } = await open('alice@gatex.dev', 0)
    await answered()
    await settled()
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)
    expect(cap.where('GET', '/admin/settings')).toHaveLength(0)
    expect(labels()).not.toContain('运维监控')
  })
})

describe('AppSidebar: a failed read of the public settings is retried, with a backoff', () => {
  it('unknown counts as off; the next navigation after the backoff reads again and the flags arrive', async () => {
    const { cap, router, answered, features } = await open('admin@gatex.dev', 0, '/dashboard', () => setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'x' }, times: 1 }))
    await waitFor(() => labels().includes('运维监控'))
    await answered()
    expect(features().flags.model_plaza_enabled).toBe(false)
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)

    // Navigations inside the backoff send nothing: no tight loop.
    const start = Date.now()
    const now = vi.spyOn(Date, 'now').mockImplementation(() => start + 1000)
    await router.push('/keys')
    await settled()
    await router.push('/usage')
    await settled()
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)
    expect(features().flags.model_plaza_enabled).toBe(false)

    // After it, the next navigation reads again; this time the endpoint answers.
    now.mockImplementation(() => start + FEATURES_RETRY_BASE_MS + 1000)
    await router.push('/dashboard')
    await waitFor(() => features().flags.model_plaza_enabled === true)
    expect(cap.where('GET', '/settings/public')).toHaveLength(2)

    // Read: later navigations ask for neither settings again.
    await router.push('/keys')
    await settled()
    expect(cap.where('GET', '/settings/public')).toHaveLength(2)
    expect(cap.where('GET', '/admin/settings')).toHaveLength(1)
    now.mockRestore()
  })

  it('the wait doubles after a second failure', async () => {
    const { cap, router, answered } = await open('bob@gatex.dev', 0, '/dashboard', () => setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'x' }, times: 2 }))
    await answered()
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)
    const start = Date.now()
    const now = vi.spyOn(Date, 'now').mockImplementation(() => start + FEATURES_RETRY_BASE_MS + 500)
    await router.push('/keys')
    await waitFor(() => cap.where('GET', '/settings/public').length === 2) // fails again
    await answered()
    expect(cap.where('GET', '/settings/public')).toHaveLength(2)
    now.mockImplementation(() => start + FEATURES_RETRY_BASE_MS * 2 + 500) // one base wait after the second failure: too early
    await router.push('/usage')
    await settled()
    expect(cap.where('GET', '/settings/public')).toHaveLength(2)
    now.mockImplementation(() => start + FEATURES_RETRY_BASE_MS * 3 + 1000)
    await router.push('/dashboard')
    await waitFor(() => cap.where('GET', '/settings/public').length === 3)
    now.mockRestore()
  })
})

describe('AppSidebar highlight', () => {
  it('调用明细 opens on the widest view of the role and is highlighted on all of them', async () => {
    const link = () => $$('nav a').find((a) => a.textContent!.trim() === '调用明细')!
    await open('admin@gatex.dev', 0, '/usage/all')
    expect(link().className).toContain('nav-link-active')
    expect(link().getAttribute('href')).toBe('/usage/all')
    for (const path of ['/usage', '/usage/team']) {
      cleanup()
      await open('admin@gatex.dev', 0, path)
      expect(link().className, path).toContain('nav-link-active')
    }
    cleanup()
    await open('alice@gatex.dev', 0, '/usage/team')
    expect(link().className).toContain('nav-link-active')
    expect(link().getAttribute('href')).toBe('/usage/team')
    cleanup()
    await open('alice@gatex.dev', 0, '/usage')
    expect(link().className).toContain('nav-link-active')
    cleanup()
    await open('alice@gatex.dev', 0, '/keys')
    expect(link().className).not.toContain('nav-link-active')
    cleanup()
    await open('bob@gatex.dev', 0, '/keys')
    expect(link().getAttribute('href')).toBe('/usage')
  })

  it('账单 & 充值 is one entry for every role and highlighted on its team and platform views; the console subscriptions link is not in the menu', async () => {
    const link = () => $$('nav a').filter((a) => a.textContent!.trim() === '账单 & 充值')
    await open('admin@gatex.dev', 0, '/billing/all')
    expect(link()).toHaveLength(1)
    expect(link()[0].className).toContain('nav-link-active')
    expect(link()[0].getAttribute('href')).toBe('/billing')
    expect($$('nav a').some((a) => a.getAttribute('href') === '/console/admin/subscriptions')).toBe(false)
    cleanup()
    await open('alice@gatex.dev', 0, '/billing/team')
    expect(link()[0].className).toContain('nav-link-active')
    cleanup()
    await open('bob@gatex.dev', 0, '/billing')
    expect(link()).toHaveLength(1)
    expect(link()[0].className).toContain('nav-link-active')
    cleanup()
    await open('alice@gatex.dev', 0, '/keys')
    expect(link()[0].className).not.toContain('nav-link-active')
  })

  it('仪表盘 is one entry that stays highlighted on every view and on the drill-downs', async () => {
    const link = () => $$('nav a').find((a) => a.textContent!.trim() === '仪表盘')!
    await open('admin@gatex.dev', 0, '/team/dashboard')
    expect(link().className).toContain('nav-link-active')
    expect($$('nav a').filter((a) => a.textContent!.trim() === '仪表盘')).toHaveLength(1)
    // it opens on the widest view of the role
    expect(link().getAttribute('href')).toBe('/platform/dashboard')
    for (const path of ['/platform/dashboard', '/dashboard', '/platform/dashboard/models', '/platform/dashboard/users/3', '/platform/dashboard/users/3/models']) {
      cleanup()
      await open('admin@gatex.dev', 0, path)
      expect(link().className, path).toContain('nav-link-active')
    }
    cleanup()
    await open('alice@gatex.dev', 0, '/dashboard')
    expect(link().className).toContain('nav-link-active')
    expect(link().getAttribute('href')).toBe('/team/dashboard')
  })

  it('团队管理 is highlighted on both of its pages, and 模型广场 stays highlighted on detail pages', async () => {
    await open('alice@gatex.dev', 0, '/team/members')
    const link = $$('nav a').find((a) => a.textContent!.trim() === '团队管理')!
    expect(link.className).toContain('nav-link-active')
    expect($('nav a[href="/team/teams"]')).not.toBeNull()

    cleanup()
    await open('bob@gatex.dev', 0, '/catalog/qwen3-0-6b')
    const plaza = $$('nav a').find((a) => a.textContent!.trim() === '模型广场')!
    expect(plaza.className).toContain('nav-link-active')
  })
})

describe('AppSidebar menu injection', () => {
  const injected = toMenuItems(menuAnswer('platform_admin'))

  it('uses resolved Portal labels while standalone entries keep using their translation keys', async () => {
    await open('admin@gatex.dev', 0, '/dashboard', undefined, [
      {
        key: 'dynamic', labelKey: 'nav.notFound', label: '动态分组', icon: 'grid', children: [
          { key: 'resolved', labelKey: 'nav.notFound', label: '服务器名称', icon: 'home', to: '/resolved' },
          { key: 'standalone', labelKey: 'nav.keys', icon: 'key', to: '/standalone' }
        ]
      }
    ])
    expect(sections()).toEqual(['动态分组'])
    expect(labels()).toEqual(['服务器名称', 'API 密钥'])
  })

  it('uses only the supplied menu without changing the default navigation', async () => {
    await open('admin@gatex.dev', 0, '/app/gatex/keys', undefined, injected)

    expect(labels()).toEqual([
      '仪表盘', '运营报表', '运维监控', 'API 密钥',
      '模型广场', '模型体验', '模型供应商', '模型管理', '资源队列', '调度策略', '限流策略',
      '调用明细', '用量透视', '账单 & 充值', '套餐订购', 'FinOps',
      'GPU 实例', '实例模板', '存储', '存储类型', 'SSH 公钥',
      '模型库', '模型部署', '推理后端', '缓存服务', '模型文件',
      '模型端点', '数据集', 'Tokenizer', '压测任务', '测试方案', '测试报告',
      'GPU 利用率', '运维看板', '集群', '节点', 'GPU',
      '团队管理', '模型授权',
      '用户管理', '公告管理', '审计日志', '用量审计', '系统状态', '后台任务与调度', '运维智能体', '系统设置', '算力配置', 'Higress 迁移'
    ])
    expect($$('nav a').every((a) => a.getAttribute('href')!.startsWith('/app/'))).toBe(true)
    expect($('nav a[href="/app/aistack/admin/model-library"]')).not.toBeNull()
  })

  it('keeps the dashboard entry active on team and platform dashboard views', async () => {
    for (const path of ['/app/gatex/team/dashboard', '/app/gatex/platform/dashboard']) {
      cleanup()
      await open('admin@gatex.dev', 0, path, undefined, injected)
      const dashboard = $$('nav a').find((a) => a.textContent!.trim() === '仪表盘')!
      expect(dashboard.className, path).toContain('nav-link-active')
    }
  })

  it('an AIStack page under another entry\'s path lights only its own entry (longest prefix wins)', async () => {
    const active = () => $$('nav a.nav-link-active').map((a) => a.textContent!.trim())
    const cases: [string, string][] = [
      ['/app/aistack/admin/models', '模型部署'],
      ['/app/aistack/admin/models/7/metrics', '模型部署'],
      ['/app/aistack/admin/models/benchmark', '压测任务'],
      ['/app/aistack/admin/models/benchmark/12', '压测任务'],
      ['/app/aistack/admin/models/benchmark-reports', '测试报告'],
      ['/app/aistack/admin/models/benchmark-library/datasets', '数据集'],
      ['/app/aistack/admin/ops-dashboard', '运维看板'],
      ['/app/aistack/admin/clusters', '集群'],
      ['/app/aistack/admin/clusters/7', '集群']
    ]
    for (const [path, label] of cases) {
      cleanup()
      await open('admin@gatex.dev', 0, path, undefined, injected)
      expect(active(), path).toEqual([label])
    }
  })
})

describe('AppSidebar menu skeleton while the Portal menu loads', () => {
  it('shows the skeleton while loading with no entries, and the real menu once entries arrive', async () => {
    const { pinia } = await loginAs('admin@gatex.dev', 0)
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
    await router.push('/dashboard')
    const injected = toMenuItems(menuAnswer('platform_admin'))
    const wrapper = mountReal(AppSidebar, { props: { open: true, loading: true, menuItems: [] }, global: { plugins: [router, pinia] } })
    await flushPromises()

    const skeleton = $('[data-test=sidebar-skeleton]')
    expect(skeleton).not.toBeNull()
    // three groups in the rhythm of the real menu: each a title bar, then 2-3 rows of icon + text
    // (3+2+3 rows); expanded that is 3 title bars + 8 rows x (icon + bar) = 19 placeholders
    expect(skeleton!.querySelectorAll('[data-test=sidebar-skeleton-group]')).toHaveLength(3)
    expect(skeleton!.querySelectorAll('.gx-skeleton')).toHaveLength(19)
    expect(skeleton!.querySelectorAll('.gx-skeleton[style*="20px"]')).toHaveLength(8) // one icon block per row
    expect($$('nav a')).toHaveLength(0)

    await wrapper.setProps({ loading: false, menuItems: injected })
    await flushPromises()
    expect($('[data-test=sidebar-skeleton]')).toBeNull()
    expect(sections()).toEqual(injected.map((s) => s.label!))
    expect(labels().length).toBeGreaterThan(0)
    wrapper.unmount()
  })

  it('a collapsed rail shows icon blocks only', async () => {
    const { pinia } = await loginAs('admin@gatex.dev', 0)
    localStorage.setItem(SIDEBAR_COLLAPSED_KEY, '1')
    try {
      const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
      await router.push('/dashboard')
      mountReal(AppSidebar, { props: { open: true, loading: true, menuItems: [] }, global: { plugins: [router, pinia] } })
      await flushPromises()

      expect($('aside')!.getAttribute('data-collapsed')).toBe('true')
      const skeleton = $('[data-test=sidebar-skeleton]')!
      // one icon block per placeholder row, no group titles and no text bars
      expect(skeleton.querySelectorAll('.gx-skeleton')).toHaveLength(8)
      expect(skeleton.querySelectorAll('[data-test=sidebar-skeleton-group]')).toHaveLength(3)
      // the logo row is untouched by the skeleton
      expect($('[data-test=sidebar-logo]')).not.toBeNull()
    } finally {
      localStorage.removeItem(SIDEBAR_COLLAPSED_KEY)
    }
  })

  it('softens the loading skeleton on its own class, not on the shared .gx-skeleton', async () => {
    const { pinia } = await loginAs('admin@gatex.dev', 0)
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
    await router.push('/dashboard')
    mountReal(AppSidebar, { props: { open: true, loading: true, menuItems: [] }, global: { plugins: [router, pinia] } })
    await flushPromises()

    // the gentler tone (opacity, slow blur sweep) lives on the sidebar's own wrapper class, so the
    // shared .gx-skeleton keeps its default look everywhere else
    const skeleton = $('[data-test=sidebar-skeleton]')!
    expect(skeleton.classList.contains('sidebar-skeleton')).toBe(true)
    expect(skeleton.classList.contains('gx-skeleton')).toBe(false)
  })

  it('no skeleton once items exist, even while still loading (an in-flight refresh)', async () => {
    const { pinia } = await loginAs('admin@gatex.dev', 0)
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<i/>' } }] })
    await router.push('/dashboard')
    const wrapper = mountReal(AppSidebar, {
      props: { open: true, loading: true, menuItems: toMenuItems(menuAnswer('team_member')) },
      global: { plugins: [router, pinia] }
    })
    await flushPromises()
    expect($('[data-test=sidebar-skeleton]')).toBeNull()
    expect(sections()).toEqual(['总览', '模型服务', '用量与计费'])
    wrapper.unmount()
  })
})
