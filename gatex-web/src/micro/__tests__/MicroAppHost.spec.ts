import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { MicroApp } from 'qiankun'
import { createPinia, setActivePinia } from 'pinia'

const loadMicroApp = vi.hoisted(() => vi.fn())
vi.mock('qiankun', () => ({ loadMicroApp }))
import MicroAppHost from '../MicroAppHost.vue'

function fakeApp(mountPromise: Promise<unknown> = Promise.resolve()) {
  return {
    mountPromise,
    unmount: vi.fn().mockResolvedValue(undefined)
  } as unknown as MicroApp
}

beforeEach(() => {
  setActivePinia(createPinia())
  loadMicroApp.mockReset()
  document.body.innerHTML = ''
})

afterEach(() => {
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
      name: 'gatex',
      entry: '/',
      props: { basename: '/app/gatex/' }
    })
    expect(config.container).toBe(wrapper.find('[data-test="micro-container"]').element)
    expect(wrapper.text()).not.toContain('正在加载')

    wrapper.unmount()
    expect(app.unmount).toHaveBeenCalledTimes(1)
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
      name: 'aistack',
      entry: 'http://localhost:3002/app/aistack/micro.html',
      props: { basename: '/app/aistack/', navigate }
    })
    expect(vi.mocked(gatex.unmount).mock.invocationCallOrder[0]).toBeLessThan(loadMicroApp.mock.invocationCallOrder[1]!)
    wrapper.unmount()
    expect(aistack.unmount).toHaveBeenCalledTimes(1)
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
})
