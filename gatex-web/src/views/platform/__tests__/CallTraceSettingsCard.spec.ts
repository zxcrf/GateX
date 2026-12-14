import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockCallTraceSamplingMode } from '@/api/mock/callTraceData'
import CallTraceSettingsCard from '../CallTraceSettingsCard.vue'
import { $, captureRequests, click, loginAs, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

async function mountCard(setup?: () => void) {
  const { pinia } = await loginAs('admin@gatex.dev')
  if (setup) setup()
  cap = captureRequests()
  mountReal(CallTraceSettingsCard, { global: { plugins: [pinia] } })
  await waitFor(() => !!$('[data-test=call-trace-modes]') || !!$('[data-test=call-trace-load-error]'))
  await flushPromises()
}

const modeBtn = (m: 'all' | 'abnormal' | 'off') => $<HTMLButtonElement>(`[data-test=call-trace-mode-${m}]`)!
const isChecked = (m: 'all' | 'abnormal' | 'off') => modeBtn(m).getAttribute('aria-checked') === 'true'
const toasts = (type: string) => useToast().toasts.value.filter((x) => x.type === type).map((x) => x.message)

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('CallTraceSettingsCard (调用轨迹采样开关)', () => {
  it('loads the three sampling modes and switches between all, abnormal, and off', async () => {
    await mountCard()
    expect(isChecked('abnormal')).toBe(true)
    expect(isChecked('all')).toBe(false)
    expect(isChecked('off')).toBe(false)
    expect(modeBtn('all').textContent).toContain('全部采样')
    expect(modeBtn('abnormal').textContent).toContain('异常采样（推荐）')
    expect(modeBtn('off').textContent).toContain('关闭采样')
    expect($('[data-test=call-trace-stats]')!.textContent).toContain('7 天')

    click(modeBtn('all'))
    await waitFor(() => isChecked('all'))
    expect(cap.where('PUT', '/gatex/admin/call-trace/settings')[0].body).toEqual({ sampling_mode: 'all' })
    expect(toasts('success')).toEqual(['调用轨迹采样策略已更新'])

    click(modeBtn('off'))
    await waitFor(() => isChecked('off'))
    expect(cap.where('PUT', '/gatex/admin/call-trace/settings')[1].body).toEqual({ sampling_mode: 'off' })
  })

  it('keeps the previous mode and reports an error toast when saving fails', async () => {
    await mountCard(() => {
      setMockCallTraceSamplingMode('abnormal')
      setMockFault({ method: 'PUT', path: '/gatex/admin/call-trace/settings', status: 500, body: { code: 500, message: 'db unavailable' }, times: 1 })
    })
    click(modeBtn('all'))
    await waitFor(() => toasts('error').length === 1)
    expect(isChecked('abnormal')).toBe(true)
    expect(isChecked('all')).toBe(false)
    expect(toasts('error')[0]).toContain('db unavailable')
  })

  it('shows retry alert when initial load fails and recovers on retry', async () => {
    await mountCard(() => {
      setMockFault({ method: 'GET', path: '/gatex/admin/call-trace/settings', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    expect($('[data-test=call-trace-load-error]')).not.toBeNull()
    click($('[data-test=call-trace-load-error] button'))
    await waitFor(() => !!$('[data-test=call-trace-modes]'))
  })
})
