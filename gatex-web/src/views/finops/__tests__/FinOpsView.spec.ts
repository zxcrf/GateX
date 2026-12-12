import { afterEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import FinOpsView from '../FinOpsView.vue'

const NOW = new Date(2026, 11, 12)
let wrapper: VueWrapper | null = null

function render() {
  wrapper = mount(FinOpsView, { props: { now: NOW }, global: { stubs: { RouterLink: RouterLinkStub } }, attachTo: document.body })
  return wrapper
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

describe('FinOpsView', () => {
  it('says what it is: last month, the fleet, and that the figures are a demo', () => {
    const w = render()
    const scope = w.get('[data-test=finops-scope]').text()
    expect(scope).toContain('2026-11-01 ~ 2026-11-30')
    expect(scope).toContain('12 台 × 8 卡 RTX 6000D（共 96 卡）')
    expect(w.get('[data-test=finops-demo]').text()).toBe('演示数据')
  })

  it('shows the bill, the utilisation and the advice', () => {
    const w = render()
    expect(w.get('[data-test=finops-kpi-total]').text()).toContain('上月算力总成本')
    expect(w.get('[data-test=finops-kpi-util]').text()).toMatch(/3\d\.\d%/)
    expect(w.findAll('[data-test=finops-bill-table] tbody tr')).toHaveLength(6) // five items and the total
    expect(w.get('[data-test=finops-bill-depreciation]').text()).toContain('36 个月直线折旧')
    expect(w.findAll('[data-test=finops-heat-cell]')).toHaveLength(7 * 24)
    expect(w.findAll('[data-test=finops-node-row]')).toHaveLength(12)
    expect(w.findAll('[data-test=finops-advice-list] > li')).toHaveLength(6)
    expect(w.get('[data-test=finops-advice-rightsize]').text()).toContain('合并在线副本')
    expect(w.get('[data-test=finops-advice-powerCap]').text()).toContain('现金节省')
    expect(w.getComponent(RouterLinkStub).props('to')).toBe('/usage/all')
    // every message is found: no raw key on the page
    expect(w.text()).not.toMatch(/finops\.[a-zA-Z]/)
  })

  it('opens the assumptions behind the figures', async () => {
    const w = render()
    expect(document.querySelector('[data-test=finops-assumptions-body]')).toBeNull()
    await w.get('[data-test=finops-assumptions]').trigger('click')
    const body = document.querySelector('[data-test=finops-assumptions-body]')!
    expect(body.textContent).toContain('84 GB GDDR7')
    expect(body.textContent).toContain('NVIDIA 未公布官方规格')
  })
})
