import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import MembersView from '../MembersView.vue'
import { $, $$, click, mountView, pickOption, setInput, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('[data-test=member-email]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=member-email]')!.textContent === email)!
const checkboxOf = (email: string) => rowOf(email).querySelector('[data-test=select-row]') as HTMLInputElement

async function selectMembers(...emails: string[]) {
  for (const email of emails) {
    click(checkboxOf(email))
    await flushPromises()
  }
}

async function mount(email: string, index = 0, url = '/team/members') {
  const r = await mountView(MembersView, '/team/members', email, index, url)
  await waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('MembersView batch operations (Option B)', () => {
  it('shows all 6 batch actions for platform admin and hides move/mint for team admin; disables self/root checkboxes', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=2')
    await waitFor(() => rows().some((r) => r.textContent!.includes('dave@gatex.dev')))
    click(checkboxOf('alice@gatex.dev'))
    await waitFor(() => !!$('[data-test=batch-bar]'))
    expect($('[data-test=batch-move]')).toBeTruthy()
    expect($('[data-test=batch-mint]')).toBeTruthy()
    expect($('[data-test=batch-transfer]')).toBeTruthy()
    expect($('[data-test=batch-limits]')).toBeTruthy()
    expect($('[data-test=batch-enable]')).toBeTruthy()
    expect($('[data-test=batch-disable]')).toBeTruthy()
    cleanup()

    await mount('alice@gatex.dev', 0)
    expect(checkboxOf('alice@gatex.dev').disabled).toBe(true)
    expect(checkboxOf('dave@gatex.dev').disabled).toBe(false)
    click(checkboxOf('dave@gatex.dev'))
    await waitFor(() => !!$('[data-test=batch-bar]'))
    expect($('[data-test=batch-move]')).toBeNull()
    expect($('[data-test=batch-mint]')).toBeNull()
    expect($('[data-test=batch-transfer]')).toBeTruthy()
    expect($('[data-test=batch-limits]')).toBeTruthy()
    expect($('[data-test=batch-enable]')).toBeTruthy()
    expect($('[data-test=batch-disable]')).toBeTruthy()
  })

  it('batch mint validates notes, calculates totals, auto-skips disabled members and displays result dialog', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=1&subtree=1&status=all')
    await waitFor(() => rows().some((r) => r.textContent!.includes('bob@gatex.dev')) && rows().some((r) => r.textContent!.includes('erin@gatex.dev')))
    await selectMembers('bob@gatex.dev', 'erin@gatex.dev')
    await waitFor(() => $('[data-test=batch-count]')?.textContent?.trim() === '2')
    click($('[data-test=batch-mint]'))
    await waitFor(() => !!$('[data-test=batch-mint-formula]'))
    click($('[data-test=batch-amt-500]'))
    await waitFor(() => !!$('[data-test=batch-balance-skipped-warn]'))
    expect(($('[data-test=batch-balance-confirm]') as HTMLButtonElement).disabled).toBe(true)
    await setInput($('[data-test=batch-balance-notes]') as HTMLInputElement, 'Q1 budget')
    await waitFor(() => !($('[data-test=batch-balance-confirm]') as HTMLButtonElement).disabled)
    click($('[data-test=batch-balance-confirm]'))
    await waitFor(() => !!$('[data-test=result-ok-count]'))
    expect($('[data-test=result-ok-count]')!.textContent).toBe('1')
    expect($('[data-test=result-skip-count]')!.textContent).toBe('1')
    click($('[data-test=result-done]'))
    await flushPromises()
  })

  it('batch transfer blocks when actor balance is insufficient and succeeds after lowering amount', async () => {
    await mount('alice@gatex.dev', 0, '/team/members?team=3')
    await waitFor(() => rows().some((r) => r.textContent!.includes('bob@gatex.dev')) && rows().some((r) => r.textContent!.includes('newbie@gatex.dev')))
    await selectMembers('bob@gatex.dev', 'newbie@gatex.dev')
    await waitFor(() => $('[data-test=batch-count]')?.textContent?.trim() === '2')
    click($('[data-test=batch-transfer]'))
    await waitFor(() => !!$('[data-test=batch-transfer-meter]'))
    await setInput($('[data-test=batch-balance-amount]') as HTMLInputElement, '600')
    await setInput($('[data-test=batch-balance-notes]') as HTMLInputElement, 'project alloc')
    await waitFor(() => !!$('[data-test=batch-balance-insufficient]'))
    expect(($('[data-test=batch-balance-confirm]') as HTMLButtonElement).disabled).toBe(true)

    click($('[data-test=batch-amt-100]'))
    await waitFor(() => !($('[data-test=batch-balance-confirm]') as HTMLButtonElement).disabled)
    click($('[data-test=batch-balance-confirm]'))
    await waitFor(() => !!$('[data-test=result-ok-count]'))
    expect($('[data-test=result-ok-count]')!.textContent).toBe('2')
  })

  it('batch limits uses explicit keep/set/unlimited segmented controls and updates selected rows', async () => {
    await mount('alice@gatex.dev', 0)
    click(checkboxOf('dave@gatex.dev'))
    await waitFor(() => !!$('[data-test=batch-limits]'))
    click($('[data-test=batch-limits]'))
    await waitFor(() => !!$('[data-test=limits-conc-set]'))
    expect(($('[data-test=limits-confirm]') as HTMLButtonElement).disabled).toBe(true)
    click($('[data-test=limits-conc-set]'))
    await waitFor(() => !!$('[data-test=limits-conc-input]'))
    await setInput($('[data-test=limits-conc-input]') as HTMLInputElement, '20')
    click($('[data-test=limits-rpm-unlimited]'))
    await waitFor(() => !($('[data-test=limits-confirm]') as HTMLButtonElement).disabled)
    click($('[data-test=limits-confirm]'))
    await waitFor(() => !!$('[data-test=result-ok-count]'))
    expect($('[data-test=result-ok-count]')!.textContent).toBe('1')
    click($('[data-test=result-done]'))
    await waitFor(() => rowOf('dave@gatex.dev').querySelector('[data-test=member-limits]')!.textContent!.includes('20'))
  })

  it('batch disable shows active key preview and executes cleanly', async () => {
    await mount('alice@gatex.dev', 0)
    click(checkboxOf('dave@gatex.dev'))
    await waitFor(() => !!$('[data-test=batch-disable]'))
    click($('[data-test=batch-disable]'))
    await waitFor(() => !!$('[data-test=status-confirm]'))
    expect($('[data-test=status-action-count]')!.textContent).toContain('1')
    click($('[data-test=status-confirm]'))
    await waitFor(() => !!$('[data-test=result-ok-count]'))
    expect($('[data-test=result-ok-count]')!.textContent).toBe('1')
  })

  it('keeps both members selected when clicking two checkboxes synchronously in the same tick', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    await waitFor(() => rows().some((r) => r.textContent!.includes('bob@gatex.dev')) && rows().some((r) => r.textContent!.includes('carol@gatex.dev')))
    const bobCb = checkboxOf('bob@gatex.dev')
    const carolCb = checkboxOf('carol@gatex.dev')
    bobCb.click()
    carolCb.click()
    await waitFor(() => $('[data-test=batch-count]')?.textContent?.trim() === '2')
    expect(bobCb.checked).toBe(true)
    expect(carolCb.checked).toBe(true)
  })

  it('batch move blocks missing group target and lets platform admin move after picking a valid target', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    await waitFor(() => rows().some((r) => r.textContent!.includes('bob@gatex.dev')) && rows().some((r) => r.textContent!.includes('carol@gatex.dev')))
    await selectMembers('bob@gatex.dev', 'carol@gatex.dev')
    await waitFor(() => $('[data-test=batch-count]')?.textContent?.trim() === '2')
    click($('[data-test=batch-move]'))
    await waitFor(() => !!$('[data-test=move-target-team]'))
    await pickOption('move-target-team', '市场部（mkt）')
    await waitFor(() => !!$('[data-test=move-precheck-block]'))
    expect(($('[data-test=move-confirm]') as HTMLButtonElement).disabled).toBe(true)
    await pickOption('move-target-team', '研发中心（rd）')
    await waitFor(() => !!$('[data-test=move-precheck-pass]'))
    expect(($('[data-test=move-confirm]') as HTMLButtonElement).disabled).toBe(false)
    click($('[data-test=move-confirm]'))
    await waitFor(() => !!$('[data-test=result-ok-count]'))
    expect($('[data-test=result-ok-count]')!.textContent).toBe('2')
    click($('[data-test=result-done]'))
    await waitFor(() => !rows().some((r) => r.textContent!.includes('bob@gatex.dev')) && !rows().some((r) => r.textContent!.includes('carol@gatex.dev')))
  })
})
