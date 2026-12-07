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
  it('loads model overrides, previews capped_cm slot math, enables overrides, and saves PATCH + PUT in sequence', async () => {
    await mount()
    click(await menuItem(rowOf('gpt-5').querySelector('[data-test=row-more]')!, '并发配比'))
    await waitFor(() => cap.where('GET', '/gatex/admin/qos/models/1/overrides').length === 1 && !!$('#cq-capped-cm'))
    await flushPromises()

    expect($('[data-test=cq-sources]')!.textContent).toBeTruthy()
    expect($('[data-test=cq-alloc-table]')!.textContent).toContain('realtime')

    // Healthy primary sum for gpt-5 is 10 (acct 1 healthy=10, acct 6 rate-limited).
    // Entering a higher ceiling (12) still caps preview at 10 (3 ~ 7).
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '12')
    await waitFor(() => $('[data-test=cq-preview-2]')!.textContent!.trim() === '3 ~ 7')

    // Change capped_cm to 8 -> realtime (30%..70%) allocates 2 ~ 5 slots.
    setInput($<HTMLInputElement>('#cq-capped-cm')!, '8')
    await waitFor(() => $('[data-test=cq-preview-2]')!.textContent!.trim() === '2 ~ 5')

    await pickOption('cq-mode', '启用排队')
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

    await waitFor(() => !$('#cq-capped-cm'))
    await waitFor(() => {
      const cell = rowOf('gpt-5').querySelector('[data-test=row-concurrency-qos]')
      return !!cell && cell.textContent!.includes('最大并发 8') && rowOf('gpt-5').querySelector('[data-test=row-qos-mode]')!.textContent!.trim() === '启用排队'
    })

    // Zero healthy sources (gemini-2.5-pro has unschedulable account 3) shows 最大并发 0, not 不限并发.
    expect(rowOf('gemini-2.5-pro').querySelector('[data-test=row-concurrency-qos]')!.textContent).toContain('最大并发 0')
  })
})
