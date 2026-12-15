import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { MicroApp } from 'qiankun'
import { createPinia, setActivePinia } from 'pinia'

const loadMicroApp = vi.hoisted(() => vi.fn())
vi.mock('qiankun', () => ({ loadMicroApp }))
import MicroAppHost from '../MicroAppHost.vue'
import { defaultPortalConfig, type PortalConfig } from '@/portal/config'

const development: NonNullable<PortalConfig['development']> = {
  portal: { contextPath: '/dev-shell' },
  apps: {
    gatex: {
      name: 'qa-gx',
      entry: '/remote-gx/dev.micro.html',
      routePrefix: '/workspace/gx-dev',
      apiBaseURL: '/gateway/gx-dev/api/v7'
    },
    aistack: {
      name: 'qa-ai',
      entry: '/workspace/ai-dev/micro.html',
      routePrefix: '/workspace/ai-dev',
      apiBaseURL: '/workspace/ai-dev/api/v1'
    }
  }
}

function fakeApp(mountPromise: Promise<unknown> = Promise.resolve()) {
  return {
    mountPromise,
    unmount: vi.fn().mockResolvedValue(undefined)
  } as unknown as MicroApp
}

beforeEach(() => {
  setActivePinia(createPinia())
  loadMicroApp.mockReset()
  ;(window as unknown as Record<string, unknown>).__PORTAL_CONFIG__ = {
    ...defaultPortalConfig,
    development
  }
  document.body.innerHTML = ''
})

afterEach(() => {
  delete (window as unknown as Record<string, unknown>).__PORTAL_CONFIG__
  document.body.innerHTML = ''
})

describe('MicroAppHost', () => {
  it('mounts GateX with the integrated basename and unmounts with the host', async () => {
    const app = fakeApp()
    loadMicroApp.mockReturnValue(app)
    const wrapper = mount(MicroAppHost, { attachTo: document.body })
    await flushPromises()

    expect(loadMicroApp).toHaveBeenCalledTimes(1)
    const config = loadMicroApp.mock.calls[0]![0]
    expect(config).toMatchObject({
      name: development.apps.gatex.name,
      entry: development.apps.gatex.entry,
      props: {
        basename: `${development.apps.gatex.routePrefix}/`,
        apiBaseURL: development.apps.gatex.apiBaseURL
      }
    })
    expect(config.sandbox).toEqual({
      globals: {
        __POWERED_BY_QIANKUN__: true,
        __GATEX_MICRO_APP_NAME__: development.apps.gatex.name
      }
    })
    expect(config.container).toBe(wrapper.find('[data-test="micro-container"]').element)
    expect(wrapper.text()).not.toContain('正在加载')

    wrapper.unmount()
    expect(app.unmount).toHaveBeenCalledTimes(1)
  })

  it('shows three breathing dots while loading and no visible loading text', async () => {
    const app = fakeApp(new Promise<void>(() => {})) // stays pending so the loading state is observable
    loadMicroApp.mockReturnValue(app)
    const wrapper = mount(MicroAppHost)
    await vi.waitFor(() => expect(loadMicroApp).toHaveBeenCalledTimes(1))

    const status = wrapper.find('.micro-status')
    expect(status.exists()).toBe(true)
    expect(status.attributes('role')).toBe('status')
    const dots = wrapper.findAll('.micro-loading-dot')
    expect(dots).toHaveLength(3)
    expect(dots.map((d) => (d.element as HTMLElement).style.animationDelay)).toEqual(['0s', '0.15s', '0.3s'])
    // the visible text is gone; the status region keeps only a screen-reader label
    expect(status.text()).not.toContain('正在加载')
    expect(wrapper.find('.micro-sr-only').text()).toBe('加载中')

    wrapper.unmount()
  })

  it('unmounts GateX before mounting AIStack and forwards the host navigate prop', async () => {
    const gatex = fakeApp()
    const aistack = fakeApp()
    const navigate = vi.fn()
    loadMicroApp.mockReturnValueOnce(gatex).mockReturnValueOnce(aistack)
    const wrapper = mount(MicroAppHost, { props: { navigate } })
    await flushPromises()

    await wrapper.setProps({ app: 'aistack' })
    await flushPromises()

    expect(gatex.unmount).toHaveBeenCalledTimes(1)
    expect(loadMicroApp).toHaveBeenCalledTimes(2)
    expect(loadMicroApp.mock.calls[1]![0]).toMatchObject({
      name: development.apps.aistack.name,
      entry: development.apps.aistack.entry,
      props: {
        basename: `${development.apps.aistack.routePrefix}/`,
        contextPath: development.apps.aistack.routePrefix,
        requestBasePath: development.apps.aistack.routePrefix,
        apiBaseURL: development.apps.aistack.apiBaseURL,
        navigate
      }
    })
    expect(loadMicroApp.mock.calls[1]![0].sandbox).toEqual({
      globals: {
        __POWERED_BY_QIANKUN__: true,
        __AISTACK_MICRO_APP_NAME__: development.apps.aistack.name
      }
    })
    expect(vi.mocked(gatex.unmount).mock.invocationCallOrder[0]).toBeLessThan(loadMicroApp.mock.invocationCallOrder[1]!)
    wrapper.unmount()
    expect(aistack.unmount).toHaveBeenCalledTimes(1)
  })

  it('tells AIStack its path prefix in production without derived prefixes too', async () => {
    vi.stubEnv('DEV', false)
    ;(window as unknown as Record<string, unknown>).__PORTAL_CONFIG__ = defaultPortalConfig
    loadMicroApp.mockReturnValue(fakeApp())
    const wrapper = mount(MicroAppHost, { props: { app: 'aistack' } })
    await flushPromises()
    const { props } = loadMicroApp.mock.calls[0]![0]
    expect(props.contextPath).toBe('/app/aistack')
    expect(props.requestBasePath).toBeUndefined()
    wrapper.unmount()
    vi.unstubAllEnvs()
  })

  it('gives AIStack the language and no credential: both apps read the same cookie', async () => {
    loadMicroApp.mockReturnValue(fakeApp())
    const wrapper = mount(MicroAppHost, { props: { app: 'aistack' } })
    await flushPromises()

    const { getAccessToken, locale } = loadMicroApp.mock.calls[0]![0].props
    expect(getAccessToken).toBeUndefined()
    // AIStack shows the Portal's language, not the one it stored itself.
    expect(locale).toBe('zh-CN')

    await wrapper.setProps({ app: 'gatex' })
    await flushPromises()
    expect(loadMicroApp.mock.calls[1]![0].props.locale).toBeUndefined()
    wrapper.unmount()
  })

  it('shows a failed load and retries with a fresh micro app', async () => {
    const failed = fakeApp(Promise.reject(new Error('network down')))
    const recovered = fakeApp()
    loadMicroApp.mockReturnValueOnce(failed).mockReturnValueOnce(recovered)
    const wrapper = mount(MicroAppHost)
    await flushPromises()

    expect(wrapper.text()).toContain('GateX 页面加载失败')
    await wrapper.get('button').trigger('click')
    await flushPromises()

    expect(loadMicroApp).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).not.toContain('GateX 页面加载失败')
    wrapper.unmount()
  })

  it('unmounts a micro app whose mount finishes after the host is destroyed', async () => {
    let resolveMount: (() => void) | undefined
    const app = fakeApp(new Promise<void>((resolve) => { resolveMount = resolve }))
    loadMicroApp.mockReturnValue(app)
    const wrapper = mount(MicroAppHost)
    await vi.waitFor(() => expect(loadMicroApp).toHaveBeenCalledTimes(1))

    wrapper.unmount()
    resolveMount!()
    await flushPromises()

    expect(app.unmount).toHaveBeenCalledTimes(1)
  })

  it('keeps the GateX dots until its first route is ready and hides them on onReady', async () => {
    let resolveMount: (() => void) | undefined
    const app = fakeApp(new Promise<void>((resolve) => { resolveMount = resolve }))
    loadMicroApp.mockReturnValue(app)
    const wrapper = mount(MicroAppHost)
    await vi.waitFor(() => expect(loadMicroApp).toHaveBeenCalledTimes(1))

    const onReady = loadMicroApp.mock.calls[0]![0].props.onReady as () => void
    expect(onReady).toBeTypeOf('function')
    expect(wrapper.find('.micro-status').exists()).toBe(true)

    // the mount finished but GateX's first route has not: the host dots stay, no empty gap
    resolveMount!()
    await flushPromises()
    expect(wrapper.find('.micro-status').exists()).toBe(true)

    onReady()
    await flushPromises()
    expect(wrapper.find('.micro-status').exists()).toBe(false)
    wrapper.unmount()
  })

  it('hides the GateX dots when the first-route signal is lost and the timeout fires', async () => {
    vi.useFakeTimers()
    loadMicroApp.mockReturnValue(fakeApp())
    const wrapper = mount(MicroAppHost)
    for (let i = 0; i < 10; i++) await Promise.resolve()
    expect(wrapper.find('.micro-status').exists()).toBe(true)

    vi.advanceTimersByTime(5_000)
    for (let i = 0; i < 10; i++) await Promise.resolve()
    expect(wrapper.find('.micro-status').exists()).toBe(false)
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('hides AIStack dots as soon as its mount resolves and never receives onReady', async () => {
    let resolveMount: (() => void) | undefined
    const app = fakeApp(new Promise<void>((resolve) => { resolveMount = resolve }))
    loadMicroApp.mockReturnValue(app)
    const wrapper = mount(MicroAppHost, { props: { app: 'aistack' } })
    await vi.waitFor(() => expect(loadMicroApp).toHaveBeenCalledTimes(1))

    expect(loadMicroApp.mock.calls[0]![0].props.onReady).toBeUndefined()
    expect(wrapper.find('.micro-status').exists()).toBe(true)

    resolveMount!()
    await flushPromises()
    expect(wrapper.find('.micro-status').exists()).toBe(false)
    wrapper.unmount()
  })
})
