import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { mockTaskTagRuntime, setMockTaskTagKey } from '@/api/mock/adminData'
import SettingsView from '../SettingsView.vue'
import { $, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const TASK_TAG = '/gatex/admin/task-tag'

async function ready(setup?: () => Promise<void>) {
  cap = captureRequests()
  await mountView(SettingsView, '/platform/settings', 'admin@gatex.dev', 0, '/platform/settings', setup)
  await waitFor(() => !!$('[data-test=tasktag-form]'))
  await flushPromises()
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

describe('SettingsView: 任务打标', () => {
  const card = () => $('[data-test=tasktag-card]')!
  const input = (k: string) => $<HTMLInputElement>(`[data-test=tasktag-${k}]`)!
  const source = (k: string) => $(`[data-test=tasktag-source-${k}]`)!.textContent!.trim()

  it('shows every value with where it comes from; the rate in percent; the key is never shown', async () => {
    await ready()
    expect(cap.where('GET', TASK_TAG)).toHaveLength(1)
    expect(card().querySelector('[data-test=card-header] h3')!.textContent!.trim()).toBe('任务打标')
    expect(input('title_headers').value).toBe('X-Aistack-Title, X-Title')
    expect(input('referer_headers').value).toBe('Http-Referer, Referer')
    expect(input('sample_rate').value).toBe('0.25')
    expect(input('sample_min_samples').value).toBe('30')
    expect(source('sample_rate')).toBe('默认值')
    expect($('[data-test=tasktag-model-source]')!.textContent!.trim()).toBe('分类模型：用量审计的模型设置')
    expect($('[data-test=tasktag-key]')!.textContent).toContain('不计入被抽样调用方的账单')
    expect($('[data-test=tasktag-reset]')).toBeNull()
  })

  it('保存 keeps only what differs from the deployment; the source turns to 页面配置', async () => {
    await ready()
    setInput(input('sample_rate'), '1')
    setInput(input('title_headers'), 'X-My-App , X-Title')
    setInput(input('llm_model'), 'qwen-small')
    await flushPromises()
    click($('[data-test=tasktag-save]'))
    await waitFor(() => cap.where('PUT', TASK_TAG).length === 1)
    expect(cap.where('PUT', TASK_TAG)[0].body).toEqual({ sample_rate: 0.01, title_headers: ['X-My-App', 'X-Title'], llm_model: 'qwen-small' })
    await waitFor(() => source('sample_rate') === '页面配置')
    expect(source('sample_max_per_minute')).toBe('默认值')
    expect(mockTaskTagRuntime()).toEqual({ sample_rate: 0.01, title_headers: ['X-My-App', 'X-Title'], llm_model: 'qwen-small' })
    expect($('[data-test=tasktag-reset]')).not.toBeNull()
  })

  it('refuses out-of-range values and bad header names before sending', async () => {
    await ready()
    setInput(input('sample_rate'), '120')
    setInput(input('referer_headers'), 'bad header')
    await flushPromises()
    expect(card().textContent).toContain('请输入 0 到 100 之间的数')
    expect(card().textContent).toContain('请填写有效的请求头名')
    expect($<HTMLButtonElement>('[data-test=tasktag-save]')!.disabled).toBe(true)
    expect(cap.where('PUT', TASK_TAG)).toHaveLength(0)
  })

  it('a deployment key locks the classifier address', async () => {
    await ready(async () => setMockTaskTagKey(true))
    expect(input('llm_base_url').disabled).toBe(true)
    expect(card().textContent).toContain('部署配置里设了模型密钥')
    expect($('[data-test=tasktag-key]')!.textContent).toContain('模型密钥已在部署配置中设置')
  })

  it('恢复部署配置 drops the page settings', async () => {
    await ready()
    setInput(input('sample_max_per_minute'), '10')
    await flushPromises()
    click($('[data-test=tasktag-save]'))
    await waitFor(() => !!$('[data-test=tasktag-reset]'))
    click($('[data-test=tasktag-reset]'))
    await flushPromises()
    click(btn('恢复部署配置', $('[role=dialog]')!))
    await waitFor(() => cap.where('DELETE', TASK_TAG).length === 1)
    await waitFor(() => input('sample_max_per_minute').value === '60')
    expect(mockTaskTagRuntime()).toEqual({})
  })
})
