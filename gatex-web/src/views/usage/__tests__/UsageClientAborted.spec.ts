import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { i18n } from '@/i18n'
import type { UsageRecord } from '@/api/usageRecords'
import UsageDetailDrawer from '../UsageDetailDrawer.vue'
import UsageRecordsTable from '../UsageRecordsTable.vue'
import { USAGE_COLUMNS, useColumnSettings, type UsageColumnKey } from '../platformColumns'

/**
 * 客户端中断 (client_aborted): GateX records it with the status whether or not the request log is on, so the list
 * and the drawer show it from the record alone.
 */

afterEach(() => {
  cleanup()
  window.localStorage.clear()
})

const row = (id: number, over: Partial<UsageRecord> = {}): UsageRecord => ({
  id,
  request_id: `req_${id}`,
  api_key_id: 1,
  group_id: null,
  model: 'gpt-4o',
  input_tokens: 1000,
  output_tokens: 200,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  input_cost: 0.0025,
  output_cost: 0.002,
  cache_creation_cost: 0,
  cache_read_cost: 0,
  total_cost: 0.0045,
  actual_cost: 0.0045,
  rate_multiplier: 1,
  billing_type: 0,
  billing_mode: 'token',
  request_type: 'stream',
  stream: true,
  duration_ms: 1500,
  first_token_ms: 300,
  image_count: 0,
  created_at: '2026-11-20T10:00:00Z',
  api_key: { id: 1, name: 'my key' },
  ...over
})

const text = (el: Element | null) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()

describe('the 状态码 cell', () => {
  it('shows 中断 under the status of a call the client left, with what it means on hover; nothing for the others', async () => {
    const api = useColumnSettings('client-aborted-test')
    api.state.hidden = USAGE_COLUMNS.map((c) => c.key).filter((k): k is UsageColumnKey => k !== 'time' && k !== 'status')
    const rows = [
      row(1, { status_code: 200, client_aborted: true }),
      row(2, { status_code: 200, client_aborted: false }),
      row(3, { status_code: null, client_aborted: true }), // left before anything was answered
      row(4, { status_code: null, client_aborted: null }) // not recorded
    ]
    mountReal(UsageRecordsTable, { props: { rows, api, order: 'desc' }, global: { plugins: [i18n] } })
    await flushPromises()
    // One per row, whatever the layout (a table, or cards below md as in jsdom).
    const cells = [...document.querySelectorAll('[data-col=status]')]
    expect(cells).toHaveLength(4)
    const shown = cells.map((c) => [text(c.querySelector('[data-test=status-code]')) || text(c), text(c.querySelector('[data-test=client-aborted]'))])
    expect(shown).toEqual([
      ['200', '中断'],
      ['200', ''],
      ['—中断', '中断'],
      ['—', '']
    ])
    const tag = cells[0].querySelector('[data-test=client-aborted]')!
    expect(tag.getAttribute('title')).toContain('客户端在回答结束前断开了连接')
    expect(tag.getAttribute('title')).toContain('仍按这份用量计费')
    expect(cells[1].querySelector('[data-test=client-aborted]')).toBeNull()
  })
})

describe('the detail drawer', () => {
  const basic = () => [...document.querySelectorAll('[data-test=basic-item]')].map(text)

  it('lists 客户端中断 from the record, without the stored request', async () => {
    mountReal(UsageDetailDrawer, { props: { show: true, record: row(1, { status_code: 200, client_aborted: true }) }, global: { plugins: [i18n] } })
    await flushPromises()
    expect(basic()).toContain('状态码：200')
    expect(basic()).toContain('客户端中断：是（仍按本条用量计费）')
  })

  it('says nothing of it for a call the client did not leave, or one not recorded', async () => {
    for (const client_aborted of [false, null]) {
      mountReal(UsageDetailDrawer, { props: { show: true, record: row(1, { status_code: 200, client_aborted }) }, global: { plugins: [i18n] } })
      await flushPromises()
      expect(basic().some((s) => s.startsWith('客户端中断'))).toBe(false)
      cleanup()
    }
  })
})
