import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { mockLogMirror, setMockLogMirror } from '@/api/mock/adminData'
import SettingsView from '../SettingsView.vue'
import { $, $$, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const MIRROR = '/gatex/admin/log-mirror'

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(SettingsView, '/platform/settings', 'admin@gatex.dev', 0, '/platform/settings', setup)
  await waitFor(() => !!$('[data-test=mirror-card]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('SettingsView: 现场日志镜像 (AIStack LogMirrorSettings)', () => {
  const card = () => $('[data-test=mirror-card]')!
  const toggle = () => $<HTMLButtonElement>('[data-test=mirror-enabled]')!
  const urls = () => $<HTMLTextAreaElement>('#mirror-urls')!
  const save = () => $<HTMLButtonElement>('[data-test=mirror-save]')!
  async function ready(setup?: () => Promise<void>) {
    await mount(setup)
    await waitFor(() => !!$('[data-test=mirror-form]'))
    await flushPromises()
  }
  const dialog = () => $('[role=dialog]')

  it('is the card after the retention card; the settings and the state, as the server has them', async () => {
    await ready()
    const cards = $$('[data-test=retention-card], [data-test=mirror-card]').map((c) => c.getAttribute('data-test'))
    expect(cards).toEqual(['retention-card', 'mirror-card'])
    expect(cap.where('GET', MIRROR)).toHaveLength(1)
    expect(card().querySelector('[data-test=card-header] h3')!.textContent!.trim()).toBe('现场日志镜像')
    expect($('[data-test=mirror-source]')!.textContent!.trim()).toBe('来源：部署配置')
    expect($('[data-test=mirror-active]')!.textContent!.trim()).toBe('本实例未生效')
    expect($('[data-test=mirror-failures]')!.textContent!.trim()).toBe('本实例写入失败：0')
    expect($('[data-test=mirror-dropped]')!.textContent!.trim()).toBe('本实例丢弃：0')
    expect(toggle().getAttribute('aria-checked')).toBe('false')
    expect(urls().value).toBe('http://es-1.internal:9200')
    expect($<HTMLInputElement>('[data-test=mirror-prefix]')!.value).toBe('ai_model_log_')
    expect($<HTMLInputElement>('[data-test=mirror-timezone]')!.value).toBe('Asia/Shanghai')
    expect($<HTMLInputElement>('[data-test=mirror-route]')!.value).toBe('{group}')
    expect(card().textContent).toContain('支持 {group}、{model}')
    expect($('[data-test=mirror-auth]')!.textContent!.trim()).toBe('认证方式：用户名密码')
    expect($('[data-test=mirror-tls]')!.textContent!.trim()).toBe('跳过 TLS 校验：关')
    expect(btn('保存', card())!.textContent!.trim()).toBe('保存')
  })

  it('保存 sends the draft: the switch is confirmed first, the addresses are split by line', async () => {
    await ready()
    click(toggle())
    await flushPromises()
    expect(dialog()!.textContent).toContain('启用现场日志镜像')
    expect(toggle().getAttribute('aria-checked')).toBe('false') // not before the confirmation
    click(btn('启用', dialog()!))
    await flushPromises()
    expect(toggle().getAttribute('aria-checked')).toBe('true')
    setInput(urls(), 'http://a:9200\n https://b:9200 ,\n')
    setInput($<HTMLInputElement>('[data-test=mirror-prefix]'), ' mirror_ ')
    setInput($<HTMLInputElement>('[data-test=mirror-route]'), '{group}-{model}')
    await flushPromises()
    click(save())
    await waitFor(() => cap.where('PUT', MIRROR).length === 1)
    expect(cap.where('PUT', MIRROR)[0].body).toEqual({
      enabled: true,
      urls: ['http://a:9200', 'https://b:9200'],
      index_prefix: 'mirror_',
      timezone: 'Asia/Shanghai',
      route_name_template: '{group}-{model}'
    })
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'success'))
    expect(useToast().toasts.value.find((x) => x.type === 'success')!.message).toBe('现场日志镜像配置已保存')
    expect(mockLogMirror()).toMatchObject({ source: 'runtime_setting', enabled: true })
    expect($('[data-test=mirror-source]')!.textContent!.trim()).toBe('来源：页面配置')
    expect($('[data-test=mirror-active]')!.textContent!.trim()).toBe('本实例未生效') // the status is the instance's own, not the saved switch
  })

  it('the status of the answering instance is read again every 15 s; the draft is kept', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      await ready()
      setInput($<HTMLInputElement>('[data-test=mirror-timezone]'), 'UTC')
      await flushPromises()
      setMockLogMirror({ status: { active: true, urls: ['http://es-1.internal:9200'], dropped: 5, failures: 2 } })
      vi.advanceTimersByTime(14000)
      await flushPromises()
      expect(cap.where('GET', MIRROR)).toHaveLength(1)
      vi.advanceTimersByTime(1000)
      await waitFor(() => cap.where('GET', MIRROR).length === 2)
      await waitFor(() => $('[data-test=mirror-active]')!.textContent!.trim() === '本实例生效中')
      expect($('[data-test=mirror-failures]')!.textContent!.trim()).toBe('本实例写入失败：2')
      expect($('[data-test=mirror-dropped]')!.textContent!.trim()).toBe('本实例丢弃：5')
      expect($<HTMLInputElement>('[data-test=mirror-timezone]')!.value).toBe('UTC')
    } finally {
      vi.useRealTimers()
    }
  })

  it('cancel in the enable confirmation keeps the switch off', async () => {
    await ready()
    click(toggle())
    await flushPromises()
    click(btn('取消', dialog()!))
    await flushPromises()
    expect(dialog()).toBeNull()
    expect(toggle().getAttribute('aria-checked')).toBe('false')
  })

  it('while a reset is in flight the form, the switch and the buttons are off', async () => {
    await ready(async () => {
      setMockLogMirror({ source: 'runtime_setting' })
      setMockFault({ method: 'DELETE', path: MIRROR, delayMs: 600, times: 1 })
    })
    click($('[data-test=mirror-reset]'))
    await flushPromises()
    click(btn('恢复部署配置', dialog()!))
    await waitFor(() => cap.where('DELETE', MIRROR).length === 1)
    await flushPromises()
    expect(toggle().disabled).toBe(true)
    expect(urls().disabled).toBe(true)
    expect($<HTMLInputElement>('[data-test=mirror-prefix]')!.disabled).toBe(true)
    expect(save().disabled).toBe(true)
    expect($<HTMLButtonElement>('[data-test=mirror-test]')!.disabled).toBe(true)
    await waitFor(() => !toggle().disabled)
  })

  it('a refused reset and a refused test are error toasts', async () => {
    await ready(async () => {
      setMockLogMirror({ source: 'runtime_setting' })
      setMockFault({ method: 'DELETE', path: MIRROR, status: 500, body: { code: 500, message: '暂不可用' }, times: 1 })
      setMockFault({ method: 'POST', path: `${MIRROR}/test`, status: 500, body: { code: 500, message: '暂不可用' }, times: 1 })
    })
    click($('[data-test=mirror-test]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.message.startsWith('现场日志镜像连接测试失败：')))
    click($('[data-test=mirror-reset]'))
    await flushPromises()
    click(btn('恢复部署配置', dialog()!))
    await waitFor(() => useToast().toasts.value.some((x) => x.message.startsWith('恢复部署配置失败：')))
    expect($('[data-test=mirror-reset]')).not.toBeNull()
  })

  it('测试连接 is off with no address or a bad one; a successful save clears the results', async () => {
    await ready()
    const test = () => $<HTMLButtonElement>('[data-test=mirror-test]')!
    setInput(urls(), '')
    await flushPromises()
    expect(test().disabled).toBe(true)
    setInput(urls(), 'ftp://x')
    await flushPromises()
    expect(test().disabled).toBe(true)
    setInput(urls(), 'http://up:9200\nhttp://up:9200')
    await flushPromises()
    click(test())
    await waitFor(() => $$('[data-test=mirror-results] li').length === 1) // duplicates are one address
    click(save())
    await waitFor(() => $('[data-test=mirror-results]') === null)
  })

  it('a lowercase prefix with . - _ inside is accepted', async () => {
    await ready()
    setInput($<HTMLInputElement>('[data-test=mirror-prefix]'), 'logs-a.b_')
    await flushPromises()
    expect(card().querySelector('.gx-form-error')).toBeNull()
    expect(save().disabled).toBe(false)
    click(save())
    await waitFor(() => cap.where('PUT', MIRROR).length === 1)
    expect(cap.where('PUT', MIRROR)[0].body).toMatchObject({ index_prefix: 'logs-a.b_' })
  })

  it.each(['-logs', '_logs', 'a b', 'a,b', 'a#b', 'a:b', 'a/b', 'Logs'])('prefix %j is refused as the server does', async (v) => {
    await ready()
    setInput($<HTMLInputElement>('[data-test=mirror-prefix]'), v)
    await flushPromises()
    expect(card().querySelector('.gx-form-error')!.textContent).toMatch(/^索引前缀须为小写/)
    expect(save().disabled).toBe(true)
  })

  it('an address with a space is refused', async () => {
    await ready()
    setInput(urls(), 'http://a b:9200')
    await flushPromises()
    expect(card().querySelector('.gx-form-error')!.textContent).toBe('ES 地址必须以 http:// 或 https:// 开头')
  })

  it('urls_locked: a save sends the server\'s addresses', async () => {
    await ready(async () => setMockLogMirror({ urls: ['http://locked:9200'], deployment: { raw_credentials: false, auth_mode: 'basic', insecure_skip_verify: false, urls_locked: true } }))
    click(save())
    await waitFor(() => cap.where('PUT', MIRROR).length === 1)
    expect((cap.where('PUT', MIRROR)[0].body as { urls: string[] }).urls).toEqual(['http://locked:9200'])
  })

  it('turning the switch off needs no confirmation', async () => {
    await ready(async () => setMockLogMirror({ enabled: true }))
    click(toggle())
    await flushPromises()
    expect(dialog()).toBeNull()
    expect(toggle().getAttribute('aria-checked')).toBe('false')
  })

  it.each([
    ['ftp://x:9200', 'ES 地址必须以 http:// 或 https:// 开头'],
    [Array.from({ length: 11 }, (_, i) => `http://h${i}:9200`).join('\n'), 'ES 地址最多 10 个']
  ])('addresses %j are refused in the field: no request', async (v, message) => {
    await ready()
    setInput(urls(), v)
    await flushPromises()
    expect(card().querySelector('.gx-form-error')!.textContent).toBe(message)
    expect(save().disabled).toBe(true)
    $('[data-test=mirror-form]')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await flushPromises()
    expect(cap.where('PUT', MIRROR)).toHaveLength(0)
  })

  it('an uppercase prefix or an empty timezone is refused in the field', async () => {
    await ready()
    setInput($<HTMLInputElement>('[data-test=mirror-prefix]'), 'Mirror_')
    setInput($<HTMLInputElement>('[data-test=mirror-timezone]'), ' ')
    await flushPromises()
    expect([...card().querySelectorAll('.gx-form-error')].map((e) => e.textContent!.slice(0, 6))).toEqual(['索引前缀须为', '请输入时区'])
    expect(save().disabled).toBe(true)
  })

  it('a refused save is an error toast; the form keeps what was typed', async () => {
    await ready(async () => setMockFault({ method: 'PUT', path: MIRROR, status: 400, body: { code: 400, message: 'bad', reason: 'GATEX_INVALID_REQUEST' }, times: 1 }))
    setInput($<HTMLInputElement>('[data-test=mirror-timezone]'), 'UTC')
    await flushPromises()
    click(save())
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect(useToast().toasts.value.find((x) => x.type === 'error')!.message).toMatch(/^现场日志镜像配置保存失败：/)
    expect($<HTMLInputElement>('[data-test=mirror-timezone]')!.value).toBe('UTC')
  })

  it('urls_locked: the addresses are read-only and said so; the test sends none', async () => {
    await ready(async () => setMockLogMirror({ deployment: { raw_credentials: false, auth_mode: 'api_key', insecure_skip_verify: true, urls_locked: true } }))
    expect(urls().disabled).toBe(true)
    expect(urls().readOnly).toBe(true)
    expect(card().textContent).toContain('部署配置已设置凭据，地址随部署配置锁定')
    expect($('[data-test=mirror-auth]')!.textContent!.trim()).toBe('认证方式：API Key')
    expect($('[data-test=mirror-tls]')!.textContent!.trim()).toBe('跳过 TLS 校验：开')
    click($('[data-test=mirror-test]'))
    await waitFor(() => cap.where('POST', `${MIRROR}/test`).length === 1)
    expect(cap.where('POST', `${MIRROR}/test`)[0].body).toEqual({ urls: [] })
  })

  it('恢复部署配置 only when the setting is saved on the page; it asks first and returns to the deployment config', async () => {
    await ready()
    expect($('[data-test=mirror-reset]')).toBeNull()
    cleanup()
    await ready(async () => setMockLogMirror({ source: 'runtime_setting', enabled: true, urls: ['http://x:9200'] }))
    expect($('[data-test=mirror-source]')!.textContent!.trim()).toBe('来源：页面配置')
    click($('[data-test=mirror-reset]'))
    await flushPromises()
    expect(dialog()!.textContent).toContain('将删除页面保存的现场日志镜像配置')
    expect(cap.where('DELETE', MIRROR)).toHaveLength(0)
    click(btn('恢复部署配置', dialog()!))
    await waitFor(() => cap.where('DELETE', MIRROR).length === 1)
    await waitFor(() => $('[data-test=mirror-reset]') === null)
    expect($('[data-test=mirror-source]')!.textContent!.trim()).toBe('来源：部署配置')
    expect(urls().value).toBe('http://es-1.internal:9200')
    expect(useToast().toasts.value.some((x) => x.message === '已恢复部署配置')).toBe(true)
  })

  it('测试连接 shows each address: ok with the version, or the reason', async () => {
    await ready()
    setInput(urls(), 'http://up:9200\nhttp://down:9200')
    await flushPromises()
    click($('[data-test=mirror-test]'))
    await waitFor(() => !!$('[data-test=mirror-results]'))
    expect(cap.where('POST', `${MIRROR}/test`)[0].body).toEqual({ urls: ['http://up:9200', 'http://down:9200'] })
    const rows = $$('[data-test=mirror-results] li').map((li) => li.textContent!.replace(/\s+/g, ' ').trim())
    expect(rows).toEqual(['http://up:9200连接正常（ES 7.17.9）', 'http://down:9200无法连接'])
  })

  it('raw credentials: on and warned; off and not', async () => {
    await ready()
    expect($('[data-test=mirror-raw]')!.textContent).toContain('明文凭据：关')
    expect($('[data-test=mirror-raw-warning]')).toBeNull()
    cleanup()
    await ready(async () => setMockLogMirror({ deployment: { raw_credentials: true, auth_mode: 'none', insecure_skip_verify: false, urls_locked: false } }))
    expect($('[data-test=mirror-raw]')!.textContent).toContain('明文凭据：开')
    expect($('[data-test=mirror-raw-warning]')!.textContent!.trim()).toBe('写入明文 API Key 与认证头')
  })

  it('a failed first read is a warning with retry; the other cards are not affected', async () => {
    await mount(async () => setMockFault({ method: 'GET', path: MIRROR, status: 500, body: { code: 500, message: '暂不可用' }, times: 1 }))
    await waitFor(() => !!$('[data-test=mirror-load-error]'))
    expect($('[data-test=mirror-load-error]')!.textContent).toContain('现场日志镜像配置加载失败')
    expect($('[data-test=settings-features]')).not.toBeNull()
    click(btn('重试', $('[data-test=mirror-load-error]')!))
    await waitFor(() => !!$('[data-test=mirror-form]'))
    expect(urls().value).toBe('http://es-1.internal:9200')
  })
})
