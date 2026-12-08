import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { listPersonMemberships } from '@/api/admin'
import type { MemberView } from '@/api/types'
import BalanceDialog from '../BalanceDialog.vue'
import { $, $$, captureRequests, click, loginAs, setInput, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
beforeEach(() => useToast().clear())
afterEach(() => {
  cap?.stop()
  cleanup()
})

const deducts = () => cap.where('POST', '/deduct')
const save = () => click($('[data-test=balance-save]'))

/** The dialog as a platform administrator; `memberships` switches it to the account choice. */
async function open(props: Record<string, unknown>) {
  const { pinia } = await loginAs('admin@gatex.dev')
  cap = captureRequests()
  const w = mountReal(BalanceDialog, { props: { show: true, memberId: null, label: 'alice@gatex.dev', ...props }, global: { plugins: [pinia] } })
  await waitFor(() => !!$('#balance-amount'))
  await flushPromises()
  return w
}

const alice = async (): Promise<MemberView[]> => {
  await loginAs('admin@gatex.dev')
  return listPersonMemberships(2) // 研发中心 (member 2, 500) and 平台组 (member 3, 200)
}

describe('BalanceDialog · deduct', () => {
  it('全部 never rounds above a balance with more than 8 decimals (the server would refuse it)', async () => {
    await open({ mode: 'deduct', memberId: 4, memberBalance: 12.123456789 })
    click($('[data-test=balance-all]'))
    await flushPromises()
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('12.12345678')
    expect($('#balance-amount-desc')!.textContent).toBe('大于 0，最多 8 位小数') // the hint, no error
  })

  it('the preview follows the amount and stays "-" while it is not a valid one', async () => {
    await open({ mode: 'deduct', memberId: 4, memberBalance: 50 })
    expect($('[data-test=balance-current]')!.textContent).toContain('¥50.0000')
    expect($('[data-test=balance-after]')!.textContent).toContain('-')
    for (const [typed, after] of [['abc', '-'], ['1.123456789', '-'], ['12.25', '¥37.7500'], ['0', '-']]) {
      setInput($<HTMLInputElement>('#balance-amount'), typed)
      await flushPromises()
      expect($('[data-test=balance-after]')!.textContent!.replace('操作后余额', '').trim(), typed).toBe(after)
    }
  })

  it('a member without a known balance leaves the limit to the server', async () => {
    await open({ mode: 'deduct', memberId: 4, memberBalance: null })
    expect(($('[data-test=balance-all]') as HTMLButtonElement).disabled).toBe(true)
    setInput($<HTMLInputElement>('#balance-amount'), '20')
    save()
    await waitFor(() => deducts().length === 1)
    expect(deducts()[0].body).toEqual({ amount: 20 })
  })
})

describe('BalanceDialog · the account choice', () => {
  it('reopening after an unknown outcome picks that account again and resumes the same key', async () => {
    const memberships = await alice()
    const w = await open({ mode: 'deduct', memberships })
    setMockFault({ method: 'POST', path: '/gatex/admin/members/:id/deduct', status: 502, body: { code: 502, message: 'bad gateway', reason: 'INTERNAL_ERROR' }, times: 1 })
    click(document.getElementById('balance-account'))
    await waitFor(() => $$('[role=option]').length === 2)
    click($$('[role=option]').find((o) => o.textContent!.includes('研发中心')))
    await flushPromises()
    setInput($<HTMLInputElement>('#balance-amount'), '3')
    save()
    await waitFor(() => !!$('[data-test=balance-unknown]'))
    await w.setProps({ show: false })
    await flushPromises()
    await w.setProps({ show: true })
    await waitFor(() => !!$('#balance-amount'))
    expect($('#balance-account')!.textContent).toContain('研发中心（rd）')
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('3')
    expect($('[data-test=balance-unknown]')).not.toBeNull()
    save()
    await waitFor(() => deducts().length === 2 && !!useToast().toasts.value.length)
    expect(deducts()[1].headers['Idempotency-Key']).toBe(deducts()[0].headers['Idempotency-Key'])
    expect(deducts()[1].url).toContain('/members/2/deduct')
  })

  it('removed memberships are not offered; with none left the dialog says why and sends nothing', async () => {
    const memberships = (await alice()).map((m) => ({ ...m, status: 'removed' as const }))
    await open({ mode: 'mint', topUp: true, memberships })
    expect($('.modal-title')!.textContent!.trim()).toBe('充值：alice@gatex.dev')
    expect($('[data-test=balance-no-account]')).not.toBeNull()
    expect($('[data-test=balance-preview]')).toBeNull()
    save()
    await flushPromises()
    expect(cap.where('POST', '/mint')).toHaveLength(0)
  })
})
