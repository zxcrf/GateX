import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { i18n } from '@/i18n'
import type { UsageRecord } from '@/api/usageRecords'
import UsageRecordsTable from '../UsageRecordsTable.vue'
import { USAGE_COLUMNS, useColumnSettings, type UsageColumnKey } from '../platformColumns'

afterEach(() => {
  cleanup()
  window.localStorage.clear()
})

const row = (id: number, over: Partial<UsageRecord>): UsageRecord =>
  ({ id, created_at: '2026-11-20T09:00:00Z', request_id: `req_${id}`, model: 'gpt-4o', output_tokens: 100, input_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, stream: true, request_type: 'stream', image_count: 0, image_output_tokens: 0, billing_mode: 'token', first_token_ms: 500, duration_ms: 2000, ...over }) as UsageRecord

async function mountRows(rows: UsageRecord[]) {
  const api = useColumnSettings('latency-cell-test')
  api.state.hidden = USAGE_COLUMNS.map((c) => c.key).filter((k): k is UsageColumnKey => k !== 'time' && k !== 'latency' && k !== 'actions')
  mountReal(UsageRecordsTable, { props: { rows, api, order: 'desc' }, global: { plugins: [i18n] } })
  await flushPromises()
  return [...document.querySelectorAll<HTMLElement>('[data-test=latency-cell]')]
}

const part = (cell: HTMLElement, name: 'first' | 'duration' | 'rate' | 'bar') => cell.querySelector<HTMLElement>(`[data-test=latency-${name}]`)!

describe('the 耗时 cell', () => {
  it('a call with a first token has a gradient bar from the first token\'s tier to the total time\'s; both figures are tiered', async () => {
    // first token 12s (warn), total 200s (slow)
    const [cell] = await mountRows([row(1, { first_token_ms: 12_000, duration_ms: 200_000, output_tokens: 1000 })])
    const bar = part(cell, 'bar').className
    expect(bar).toContain('bg-gradient-to-b')
    expect(bar).toContain('from-warning-400')
    expect(bar).toContain('to-warning-600')
    expect(part(cell, 'first').textContent).toBe('12.00s')
    expect(part(cell, 'first').className).toContain('text-warning-700')
    expect(part(cell, 'duration').textContent).toBe('3m 20s')
    expect(part(cell, 'duration').className).toContain('text-danger-700')
    // the rate counts the time after the first token only: 1000 tokens in 188 s (not 200 s: 5.0)
    expect(part(cell, 'rate').textContent).toBe('5.3 tok/s')
  })

  it('a call without a first token has a solid bar of the total time\'s tier alone, and - for the first token', async () => {
    const [cell] = await mountRows([row(1, { first_token_ms: null, duration_ms: 310_000, stream: false, request_type: 'sync' })])
    const bar = part(cell, 'bar').className
    expect(bar).not.toContain('bg-gradient-to-b')
    expect(bar).toContain('bg-danger-500')
    expect(part(cell, 'first').textContent).toBe('-')
    expect(part(cell, 'duration').className).toContain('text-danger-500')
    // no first token to take out: no rate
    expect(part(cell, 'rate').textContent).toBe('—')
  })

  it('every tier has its own text and bar classes, from good to critical', async () => {
    const cells = await mountRows([
      row(1, { first_token_ms: 100, duration_ms: 1000 }),
      row(2, { first_token_ms: 15_000, duration_ms: 90_000 }),
      row(3, { first_token_ms: 45_000, duration_ms: 200_000 }),
      row(4, { first_token_ms: 70_000, duration_ms: 400_000 })
    ])
    expect(cells.map((c) => part(c, 'first').className.match(/text-(success|warning|danger)-\d+/)![0])).toEqual(['text-success-600', 'text-warning-700', 'text-danger-700', 'text-danger-500'])
    expect(cells.map((c) => part(c, 'duration').className.match(/text-(success|warning|danger)-\d+/)![0])).toEqual(['text-success-600', 'text-warning-700', 'text-danger-700', 'text-danger-500'])
    expect(cells.map((c) => part(c, 'bar').className.match(/from-[a-z]+-\d+/)![0])).toEqual(['from-success-500', 'from-warning-400', 'from-warning-600', 'from-danger-500'])
  })
})
