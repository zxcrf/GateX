import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import CatalogAdminView from '../CatalogAdminView.vue'
import { $, $$, answered, captureRequests, click, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('[data-test=row-code]'))
const rowOf = (code: string) => rows().find((r) => r.querySelector('[data-test=row-code]')!.textContent!.trim() === code)!

async function mount() {
  cap = captureRequests()
  const r = await mountView(CatalogAdminView, '/platform/models', 'admin@gatex.dev', 0, '/platform/models')
  await waitFor(() => rows().length > 0)
  await answered()
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('CatalogQoSDrawer', () => {
  it('loads model overrides, toggles auto/manual cap mode and queue switch, enables overrides, and saves PATCH + PUT in sequence', async () => {
    await mount()
    click(await menuItem(rowOf('gpt-5').querySelector('[data-test=row-more]')!, '并发配比'))
    await waitFor(() => cap.where('GET', '/gatex/admin/qos/models/1/overrides').length === 1 && !!$('[data-test=cq-cap-mode]'))
    await flushPromises()

    expect($('[data-test=cq-sources]')!.textContent).toBeTruthy()
    expect($('[data-test=cq-alloc-table]')!.textContent).toContain('realtime')
    // Default capped_cm=0 opens in auto mode without showing a confusing "0" input.
    expect($('#cq-capped-cm')).toBeNull()
    expect($('[data-test=cq-cap-auto-hint]')!.textContent).toContain('当前合计 10')

    // Mock defaults global_mode='off', so inherit label carries 未开启排队, banner is shown, and lower controls dim.
    expect($('#cq-mode')!.textContent).toContain('跟随全局（当前：未开启排队）')
    expect($('[data-test=cq-queue-disabled-banner]')).not.toBeNull()
    expect($('[data-queue-active]')!.getAttribute('data-queue-active')).toBe('false')

    // Enabling queue hides banner; forcing off restores it.
    await pickOption('cq-mode', '强制开启排队')
    await waitFor(() => !$('[data-test=cq-queue-disabled-banner]'))
    expect($('[data-queue-active]')!.getAttribute('data-queue-active')).toBe('true')
    await pickOption('cq-mode', '强制关闭排队（跳过队列）')
    await waitFor(() => !!$('[data-test=cq-queue-disabled-banner]'))
    expect($('[data-queue-active]')!.getAttribute('data-queue-active')).toBe('false')

    // Switch to manual cap mode -> shows #cq-capped-cm prefilled with healthy sum (10).
    click($('[data-test=cq-cap-mode] [data-value=manual]'))
    await waitFor(() => !!$('#cq-capped-cm'))
    expect(($<HTMLInputElement>('#cq-capped-cm')!).value).toBe('10')

    // Healthy primary sum for gpt-5 is 10 (acct 1 healthy=10, acct 6 rate-limited).
    // Entering a higher ceiling (12) still caps preview at 10 (3 ~ 7).
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '12')
    await waitFor(() => $('[data-test=cq-preview-2]')!.textContent!.trim() === '3 ~ 7')

    // Change capped_cm to 8 -> realtime (30%..70%) allocates 2 ~ 5 slots.
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '8')
    await waitFor(() => $('[data-test=cq-preview-2]')!.textContent!.trim() === '2 ~ 5')

    await pickOption('cq-mode', '强制开启排队')
    await waitFor(() => !$('[data-test=cq-queue-disabled-banner]'))
    expect($('[data-queue-active]')!.getAttribute('data-queue-active')).toBe('true')

    click($('[data-test=cq-override-toggle]'))
    await waitFor(() => !!$('[data-test=cq-min-2]'))
    setInput($<HTMLInputElement>('[data-test=cq-min-2]')!, '40')
    await waitFor(() => $('[data-test=cq-preview-2]')!.textContent!.trim() === '3 ~ 5')

    click($('[data-test=cq-save]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/catalog/models/1/qos').length === 1)
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/models/1/overrides').length === 1)

    const patchCall = cap.where('PATCH', '/gatex/admin/catalog/models/1/qos')[0]
    expect(patchCall.body).toEqual({
      row_version: 3,
      capped_cm: 8,
      qos_mode: 'enforce',
      qos_override_enabled: true
    })

    const putCall = cap.where('PUT', '/gatex/admin/qos/models/1/overrides')[0]
    expect(putCall.body).toMatchObject({
      row_version: 4,
      qos_override_enabled: true
    })

    await waitFor(() => !$('[data-test=cq-cap-mode]'))
    await waitFor(() => {
      const cell = rowOf('gpt-5').querySelector('[data-test=row-concurrency-qos]')
      return !!cell && cell.textContent!.includes('最大并发 8') && rowOf('gpt-5').querySelector('[data-test=row-qos-mode]')!.textContent!.trim() === '启用排队'
    })

    // Re-opening opens directly in manual mode (8), and switching back to auto saves capped_cm=0.
    click(await menuItem(rowOf('gpt-5').querySelector('[data-test=row-more]')!, '并发配比'))
    await waitFor(() => cap.where('GET', '/gatex/admin/qos/models/1/overrides').length === 2 && !!$('#cq-capped-cm'))
    expect(($<HTMLInputElement>('#cq-capped-cm')!).value).toBe('8')
    click($('[data-test=cq-cap-mode] [data-value=auto]'))
    await waitFor(() => !$('#cq-capped-cm'))
    click($('[data-test=cq-save]'))
    await waitFor(() => cap.where('PATCH', '/gatex/admin/catalog/models/1/qos').length === 2)
    expect(cap.where('PATCH', '/gatex/admin/catalog/models/1/qos')[1].body).toMatchObject({ capped_cm: 0 })
    await waitFor(() => !$('[data-test=cq-cap-mode]'))

    // Zero healthy sources (gemini-2.5-pro has unschedulable account 3) shows 最大并发 0, not 不限并发.
    expect(rowOf('gemini-2.5-pro').querySelector('[data-test=row-concurrency-qos]')!.textContent).toContain('最大并发 0')
  })

  it('supports per-model wait-depth override, inheritance, and softened hard-reserve preview badge', async () => {
    await mount()
    click(await menuItem(rowOf('gpt-5').querySelector('[data-test=row-more]')!, '并发配比'))
    await waitFor(() => cap.where('GET', '/gatex/admin/qos/models/1/overrides').length === 1 && !!$('[data-test=cq-cap-mode]'))
    await flushPromises()

    // Enable manual cap=1 to trigger small-capacity hard-reserve softening preview on realtime queue (id=2).
    click($('[data-test=cq-cap-mode] [data-value=manual]'))
    await waitFor(() => !!$('#cq-capped-cm'))
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '1')
    await waitFor(() => !!$('[data-test=cq-hard-softened-2]'))

    // Raise cap back to 10 so hard-reserve is effective again and wait-depth math is clear.
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '10')
    await waitFor(() => !$('[data-test=cq-hard-softened-2]'))

    // Enable override: realtime (id=2) is fail_fast so wait-depth selector stays hidden; set fixed wait depth on batch (id=3)
    click($('[data-test=cq-override-toggle]'))
    await waitFor(() => !!$('[data-test=cq-wd-mode-3]'))
    expect($('[data-test=cq-wd-mode-2]')).toBeNull()
    await pickOption('cq-wd-mode-3', '固定请求数')
    await waitFor(() => !!$('[data-test=cq-wd-val-3]'))
    setInput($<HTMLInputElement>('[data-test=cq-wd-val-3]')!, '7')
    await waitFor(() => !!$('[data-test=cq-preview-wait-3]')?.textContent?.includes('7'))

    click($('[data-test=cq-save]'))
    await waitFor(() => cap.where('PUT', '/gatex/admin/qos/models/1/overrides').length === 1)
    const putBody = cap.where('PUT', '/gatex/admin/qos/models/1/overrides')[0].body as {
      overrides: Array<{ queue_id: number; wait_depth_mode?: string | null; wait_depth_value?: number | null }>
    }
    expect(putBody.overrides.find((o) => o.queue_id === 3)).toMatchObject({
      queue_id: 3,
      wait_depth_mode: 'fixed',
      wait_depth_value: 7
    })
  })
})
