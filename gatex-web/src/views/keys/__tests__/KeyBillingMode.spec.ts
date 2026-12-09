import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal, $, $$ } from '@/components/base/__tests__/real'
import type { Group } from '@/api/types'
import { billingModeOf, groupLabel, groupNameLabel, isCatalogGroup, setPlanNames, subscriptionGroupLabel } from '@/utils/groupLabel'
import { groupLabel as usageGroupLabel, packageLabel } from '@/views/usage/usageLabels'
import KeyFormDrawer from '../KeyFormDrawer.vue'
import GroupTag from '../GroupTag.vue'
import { captureRequests, loginAs, waitFor } from './helpers'

/**
 * 计费方式: GateX's catalog serves the same models on two groups, gatex-public (billed from the balance) and
 * gatex-public-sub (billed against the subscription quota). A key picks one; the pages name them by billing mode.
 */
vi.setConfig({ testTimeout: 15000 })

const group = (id: number, name: string, subscription_type: string): Group => ({ id, name, description: '', platform: 'composite', rate_multiplier: 1, is_exclusive: true, status: 'active', subscription_type })
const PUB = group(41, 'gatex-public', 'standard')
const SUB = group(42, 'gatex-public-sub', 'subscription')

const click = (el: Element | null | undefined) => (el as HTMLElement).click()
const setInput = (el: HTMLInputElement, v: string) => {
  el.value = v
  el.dispatchEvent(new Event('input', { bubbles: true }))
}
const options = async () => {
  click(document.getElementById('key-group'))
  await waitFor(() => $$('[role=option]').length > 0)
  return $$('[role=option]')
}
const pick = async (label: string) => click((await options()).find((o) => o.textContent!.trim() === label))
const hint = () => $('[data-test=billing-hint]')?.textContent?.trim() ?? ''

afterEach(() => cleanup())

describe('the billing mode of a key', () => {
  it('names: the catalog groups by billing mode, another subscription group says so, the rest as they are', () => {
    expect(groupLabel(PUB)).toBe('余额计费')
    expect(groupLabel(SUB)).toBe('订阅计费')
    expect(groupLabel({ name: 'Claude 订阅', subscription_type: 'subscription' })).toBe('Claude 订阅（订阅）')
    expect(groupLabel({ name: 'Claude 标准', subscription_type: 'standard' })).toBe('Claude 标准')
    expect(groupNameLabel('gatex-public-sub')).toBe('订阅计费')
    expect(groupLabel(null)).toBe('')
    expect([billingModeOf(PUB), billingModeOf(SUB), billingModeOf({ name: 'x', subscription_type: 'subscription' })]).toEqual(['balance', 'subscription', 'subscription'])
    // on the subscription pages a plan's group is the plan (订阅套餐 while the plans are not known)
    expect(subscriptionGroupLabel('gatex-public-sub')).toBe('订阅套餐')
    expect(subscriptionGroupLabel('gatex-public-sub-7')).toBe('订阅套餐')
    expect(subscriptionGroupLabel('Claude 订阅')).toBe('Claude 订阅')
    // a usage record: the group column by billing mode, the 套餐 of a subscription call by its plan
    expect(usageGroupLabel({ group: { id: 42, name: 'gatex-public-sub' } })).toBe('订阅计费')
    expect(usageGroupLabel({ group: null })).toBe('—')
    expect(packageLabel({ billing_type: 1, group: { id: 42, name: 'gatex-public-sub' }, group_id: 42 })).toBe('订阅套餐')
    expect(packageLabel({ billing_type: 0, group: { id: 41, name: 'gatex-public' }, group_id: 41 })).toBe('按量计费')
  })

  it('names: once the plans are known, a plan\'s group is named by its plan (every plan group, not only the first)', () => {
    setPlanNames([
      { group_name: 'gatex-public-sub', name: 'Plus' },
      { group_name: 'gatex-public-sub-7', name: 'Max' }
    ])
    try {
      expect(groupLabel(SUB)).toBe('订阅计费 · Plus')
      expect(groupNameLabel('gatex-public-sub-7')).toBe('订阅计费 · Max')
      expect(billingModeOf({ name: 'gatex-public-sub-7' })).toBe('subscription')
      expect(isCatalogGroup('gatex-public-sub-7')).toBe(true)
      expect(isCatalogGroup('gatex-public-subx')).toBe(false)
      expect(subscriptionGroupLabel('gatex-public-sub-7')).toBe('Max')
      expect(packageLabel({ billing_type: 1, group: { id: 42, name: 'gatex-public-sub' }, group_id: 42 })).toBe('Plus')
      // a plan group whose plan is not known (yet) keeps the generic names
      expect(groupNameLabel('gatex-public-sub-9')).toBe('订阅计费')
      expect(subscriptionGroupLabel('gatex-public-sub-9')).toBe('订阅套餐')
    } finally {
      setPlanNames([])
    }
  })

  it('the key list tags a subscription key apart', () => {
    mountReal(GroupTag, { props: { group: SUB } })
    mountReal(GroupTag, { props: { group: PUB } })
    expect($$('[data-billing]').map((t) => [t.textContent!.trim(), t.getAttribute('data-billing')])).toEqual([
      ['订阅计费', 'subscription'],
      ['余额计费', 'balance']
    ])
  })

  it('both modes on offer: balance first, nothing preselected; each says how it bills; the key is created on the group picked', async () => {
    await loginAs('bob@gatex.dev')
    const cap = captureRequests()
    mountReal(KeyFormDrawer, { props: { show: true, editing: null, groups: [SUB, PUB] } })
    await waitFor(() => !!$('#key-name'))
    expect($('label[for=key-group]')!.textContent).toContain('计费方式')
    expect((await options()).map((o) => o.textContent!.trim())).toEqual(['余额计费', '订阅计费'])
    click($$('[role=option]')[1])
    await waitFor(() => hint() !== '')
    expect(hint()).toBe('订阅计费：调用消耗你的订阅额度（按日、周、月计），不扣余额；额度用完或订阅到期后，这把密钥暂停可用。')
    await pick('余额计费')
    await waitFor(() => hint().startsWith('按量计费'))
    expect(hint()).toBe('按量计费：调用费用从你的余额中扣除。')

    // saved with 订阅计费: the key is bound to the subscription group
    await pick('订阅计费')
    setInput($<HTMLInputElement>('#key-name')!, 'ci')
    click($('[data-test=form-save]'))
    await waitFor(() => cap.where('POST', '/keys').length === 1)
    expect(cap.where('POST', '/keys')[0].body).toMatchObject({ name: 'ci', group_id: 42 })
    cap.stop()
  })

  it('only the balance group (no subscription assigned): preselected, and the hint says where the subscription mode comes from', async () => {
    mountReal(KeyFormDrawer, { props: { show: true, editing: null, groups: [PUB] } })
    await waitFor(() => !!$('#key-name'))
    await flushPromises()
    expect($('#key-group')!.textContent).toContain('余额计费')
    expect(hint()).toBe('按量计费：调用费用从你的余额中扣除。如需订阅计费，请联系平台管理员为你分配订阅。')
  })

  it('no mode picked: the form says so instead of the hint', async () => {
    mountReal(KeyFormDrawer, { props: { show: true, editing: null, groups: [PUB, SUB] } })
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name')!, 'ci')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=err-group]'))
    expect($('[data-test=err-group]')!.textContent).toBe('请选择计费方式')
    expect(hint()).toBe('')
  })
})
