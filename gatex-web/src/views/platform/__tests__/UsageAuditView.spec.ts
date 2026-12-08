import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { FARM_FP, mockAuditAllowlist, mockAuditKey, mockAuditRuns, setMockAuditAvailable, setMockAuditModelDown, setMockAuditRequestsPurged, setMockAuditReviewVerdict, setMockAuditSettings } from '@/api/mock/auditData'
import { auditPoll } from '../audit/auditLabels'
import UsageAuditView from '../UsageAuditView.vue'
import { $, $$, answered, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const BASE = '/gatex/admin/usage-audit'
const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const toasts = () => useToast().toasts.value.map((x) => x.message)
const runRow = (id: number) => $(`[data-test=audit-run][data-id="${id}"]`)!
const source = (fp: string) => $(`[data-test=audit-source][data-fp="${fp}"]`)!
const input = (id: string) => $<HTMLInputElement>(`#${id}`)!

async function open(setup?: () => void) {
  cap = captureRequests()
  await mountView(UsageAuditView, '/platform/usage-audit', 'admin@gatex.dev', 0, '/platform/usage-audit', async () => setup?.())
  await waitFor(() => $$('[data-test=audit-run]').length > 0 && !!$('[data-test=audit-settings-form]') && !!$('[data-test=audit-allowlist] [data-test=audit-allowlist-empty], [data-test=audit-allow-entry]'))
  await flushPromises()
}

async function openResult(id = 1) {
  click(runRow(id).querySelector('[data-test=audit-run-open]'))
  await waitFor(() => $$('[data-test=audit-source]').length > 0)
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
  auditPoll.ms = 30
})
afterEach(() => {
  auditPoll.ms = 5000
  cap?.stop()
  con.restore()
  cleanup()
})

describe('用量审计: runs', () => {
  it('lists the runs with what each found; the settings and the allowlist are on the page', async () => {
    await open()
    expect(cap.where('GET', `${BASE}/runs`)).toHaveLength(1)
    const row = runRow(1)
    expect(text(row.querySelector('[data-test=audit-run-status]'))).toBe('已完成')
    expect(text(row)).toContain('每日自动')
    expect(text(row.querySelector('[data-test=audit-run-read]'))).toBe('2,600')
    expect(text(row.querySelector('[data-test=audit-run-sources]'))).toBe('57 个来源 · 复核 3/3')
    expect([...row.querySelectorAll('[data-test=audit-run-findings] > span > *')].map((x) => text(x))).toEqual(['刷量 1', '可疑 1'])
    // a window of whole days reads as its days (the scheduled run: yesterday)
    const y = new Date(Date.now() - 86400000)
    expect(text(row.querySelector('[data-test=audit-run-window]'))).toBe(`${y.getFullYear()}-${String(y.getMonth() + 1).padStart(2, '0')}-${String(y.getDate()).padStart(2, '0')}`)
    expect(input('audit-llm-url').value).toBe('http://10.0.0.5:8000/v1')
    expect(input('audit-llm-key').placeholder).toBe('已保存，留空不修改')
    expect(input('audit-llm-key').value).toBe('')
    expect($('[data-test=audit-allowlist-empty]')).not.toBeNull()
    expect($('[data-test=audit-unavailable]')).toBeNull()
  })

  it('starts a run over whole days; it is followed until it is done', async () => {
    await open()
    click($('[data-test=audit-7d]'))
    click($('[data-test=audit-start-btn]'))
    await waitFor(() => cap.where('POST', `${BASE}/runs`).length === 1)
    const body = cap.where('POST', `${BASE}/runs`)[0].body as { start: string; end: string }
    const start = new Date(body.start)
    const end = new Date(body.end)
    expect([start.getHours(), start.getMinutes(), end.getHours(), end.getMinutes()]).toEqual([0, 0, 0, 0])
    expect((end.getTime() - start.getTime()) / 86400000).toBeCloseTo(7, 0)
    await waitFor(() => toasts().includes('审计已开始，完成后可查看结果'))
    const id = mockAuditRuns().reduce((m, r) => Math.max(m, r.id), 0)
    // queued → running → done as the list is read again
    await waitFor(() => text(runRow(id).querySelector('[data-test=audit-run-status]')) === '已完成', 5000)
    expect(cap.where('GET', `${BASE}/runs`).length).toBeGreaterThanOrEqual(3)
    const reads = cap.where('GET', `${BASE}/runs`).length
    await new Promise((r) => setTimeout(r, 120))
    expect(cap.where('GET', `${BASE}/runs`)).toHaveLength(reads)
  })

  it('a run whose model fails counts the failed reviews apart from the judged ones', async () => {
    await open(() => setMockAuditModelDown(true))
    click($('[data-test=audit-start-btn]'))
    await waitFor(() => toasts().includes('审计已开始，完成后可查看结果'))
    const id = mockAuditRuns().reduce((m, r) => Math.max(m, r.id), 0)
    await waitFor(() => text(runRow(id).querySelector('[data-test=audit-run-status]')) === '已完成', 5000)
    const run = mockAuditRuns().find((r) => r.id === id)!
    expect(run.reviewed).toBe(0)
    expect(run.review_errors).toBeGreaterThan(0)
    expect(text(runRow(id).querySelector('[data-test=audit-run-review-errors]'))).toBe(`复核失败 ${run.review_errors} 个`)
    expect(text(runRow(id).querySelector('[data-test=audit-run-findings]'))).not.toContain('未发现')
    expect(text(runRow(id).querySelector('[data-test=audit-run-sources]'))).toContain('复核 0/')
  })

  it('a page left while a run is being started reads nothing more', async () => {
    await open()
    click($('[data-test=audit-start-btn]'))
    cleanup()
    await waitFor(() => cap.where('POST', `${BASE}/runs`).length === 1)
    const reads = cap.where('GET', `${BASE}/runs`).length
    await new Promise((r) => setTimeout(r, 200))
    expect(cap.where('GET', `${BASE}/runs`)).toHaveLength(reads)
  })

  it('refuses an inverted or too long window before asking; cancels a queued run', async () => {
    await open()
    setInput(input('audit-from'), '2026-11-20')
    setInput(input('audit-to'), '2026-11-10')
    click($('[data-test=audit-start-btn]'))
    await waitFor(() => text($('[data-test=audit-window-error]')) === '结束日期不能早于开始日期')
    setInput(input('audit-from'), '2026-09-01')
    click($('[data-test=audit-start-btn]'))
    await waitFor(() => text($('[data-test=audit-window-error]')) === '一次最多审计 31 天')
    expect(cap.where('POST', `${BASE}/runs`)).toHaveLength(0)

    auditPoll.ms = 60000 // the run stays queued
    click($('[data-test=audit-yesterday]'))
    click($('[data-test=audit-start-btn]'))
    await waitFor(() => cap.where('POST', `${BASE}/runs`).length === 1)
    await waitFor(() => toasts().some((m) => m.startsWith('审计已开始') || m.startsWith('发起审计失败')))
    expect(toasts()).toContain('审计已开始，完成后可查看结果')
    const id = mockAuditRuns().reduce((m, r) => Math.max(m, r.id), 0)
    await waitFor(() => !!runRow(id)?.querySelector('[data-test=audit-run-cancel]'))
    click(runRow(id).querySelector('[data-test=audit-run-cancel]'))
    await waitFor(() => text(runRow(id).querySelector('[data-test=audit-run-status]')) === '已取消')
    expect(cap.where('POST', `${BASE}/runs/${id}/cancel`)).toHaveLength(1)
  })

  it('without the request log: says so, no run can be started, the results stay readable', async () => {
    await open(() => setMockAuditAvailable(false))
    expect(text($('[data-test=audit-unavailable]'))).toContain('调用日志（Elasticsearch）未开启')
    expect($<HTMLButtonElement>('[data-test=audit-start-btn]')!.disabled).toBe(true)
    await openResult()
    expect($<HTMLButtonElement>('[data-test=audit-source-review]')!.disabled).toBe(true)
  })
})

describe('用量审计: a result', () => {
  it('a run whose request ids the retention deleted says so instead of linking the call list', async () => {
    await open(() => setMockAuditRequestsPurged(1, '2026-12-01T02:00:00Z'))
    await openResult()
    expect(text($('[data-test=audit-result-purged]'))).toMatch(/^这次审计的请求号已按保留期清理（.+），调用明细中不能再按它的结论筛选。$/)
    expect($('[data-test=audit-result-calls]')).toBeNull()
  })

  it('opens the call list on the calls of the farming and suspicious sources (审计结论 刷量或可疑) over the run\'s window', async () => {
    await open()
    await openResult()
    const run = mockAuditRuns().find((r) => r.id === 1)!
    expect(run.farming + run.suspicious).toBeGreaterThan(0)
    const link = $<HTMLAnchorElement>('[data-test=audit-result-calls]')!
    expect(text(link)).toBe('在调用明细中查看刷量和可疑来源的全部调用')
    const url = new URL(link.getAttribute('href')!, 'http://x')
    expect(url.pathname).toBe('/usage/all')
    expect(url.searchParams.get('audit')).toBe('flagged')
    // wall times of the browser's clock, the end ten minutes past the window (a usage row is written as the call ends)
    expect(Date.parse(url.searchParams.get('time_from')!)).toBe(Date.parse(run.window_start))
    expect(Date.parse(url.searchParams.get('time_to')!)).toBe(Date.parse(run.window_end) + 600000)
  })

  it('shows each reviewed source: verdict, figures, signals, reasons and sample requests linked to the call list', async () => {
    await open()
    await openResult()
    expect(cap.where('GET', `${BASE}/runs/1/sources`)[0].params).toMatchObject({ view: 'candidates' })
    expect($$('[data-test=audit-source]')).toHaveLength(3)
    const farm = source(FARM_FP)
    expect(text(farm.querySelector('[data-test=audit-source-verdict]'))).toBe('刷量 92%')
    expect(text(farm.querySelector('[data-test=audit-source-score]'))).toBe('分数 80')
    expect(text(farm.querySelector('[data-test=audit-source-figures]'))).toMatch(/^1,440 次请求，占输出 62%，平均回答 3,600 字/)
    expect([...farm.querySelectorAll('[data-test=audit-source-flags] .gx-tag, [data-test=audit-source-flags] > *')].map((x) => text(x))).toContain('定时发送')
    expect(text(farm.querySelector('[data-test=audit-source-reasons]'))).toContain('越长越好')
    const link = farm.querySelector<HTMLAnchorElement>('[data-test=audit-source-sample]')!
    expect(link.textContent).toBe('farm-1-0')
    const url = new URL(link.getAttribute('href')!, 'http://x')
    expect(url.pathname).toBe('/usage/all')
    expect(url.searchParams.get('request')).toBe('farm-1-0')
    expect(url.searchParams.get('time_from')).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}$/)

    click($('[data-test=audit-result-view] [data-value=farming]'))
    await waitFor(() => $$('[data-test=audit-source]').length === 1)
    expect(cap.where('GET', `${BASE}/runs/1/sources`)[1].params).toMatchObject({ view: 'farming' })
    click($('[data-test=audit-result-view] [data-value=all]'))
    await waitFor(() => $$('[data-test=audit-source]').length === 4)
  })

  it('reviews a source again; a failed model call is a verdict of its own', async () => {
    await open(() => setMockAuditReviewVerdict('legit'))
    await openResult()
    click(source(FARM_FP).querySelector('[data-test=audit-source-review]'))
    await waitFor(() => text(source(FARM_FP).querySelector('[data-test=audit-source-verdict]')) === '正常 95%')
    expect(toasts()).toContain('复核完成')
    await waitFor(() => text(runRow(1).querySelector('[data-test=audit-run-findings]')) === '可疑 1', 3000)

    setMockAuditModelDown(true)
    click(source(FARM_FP).querySelector('[data-test=audit-source-review]'))
    await waitFor(() => text(source(FARM_FP).querySelector('[data-test=audit-source-verdict]')) === '复核失败')
    expect(text(source(FARM_FP).querySelector('[data-test=audit-source-reasons]'))).toContain('模型调用失败')
  })

  it('marks a source as known business with a note; the allowlist shows it and takes it back', async () => {
    await open()
    await openResult()
    click(source(FARM_FP).querySelector('[data-test=audit-source-allow]'))
    await waitFor(() => !!$('[data-test=audit-allow-form]'))
    setInput(input('audit-allow-note'), ' 夜间批量生成稿件 ')
    click($('[data-test=audit-allow-save]'))
    await waitFor(() => cap.where('PUT', `${BASE}/allowlist/${FARM_FP}`).length === 1)
    expect(cap.where('PUT', `${BASE}/allowlist/${FARM_FP}`)[0].body).toEqual({ note: '夜间批量生成稿件' })
    await waitFor(() => !!source(FARM_FP).querySelector('[data-test=audit-source-allowed]'))
    await waitFor(() => !!$(`[data-test=audit-allow-entry][data-fp="${FARM_FP}"]`))
    expect(text($(`[data-test=audit-allow-entry][data-fp="${FARM_FP}"]`))).toContain('夜间批量生成稿件')

    click($(`[data-test=audit-allow-entry][data-fp="${FARM_FP}"] [data-test=audit-allow-remove]`))
    await waitFor(() => cap.where('DELETE', `${BASE}/allowlist/${FARM_FP}`).length === 1)
    await waitFor(() => !!$('[data-test=audit-allowlist-empty]'))
    expect(mockAuditAllowlist()).toEqual([])
  })
})

describe('用量审计: settings', () => {
  it('saves the form; the key only when typed or cleared; refuses a value out of range', async () => {
    await open()
    setInput(input('audit-samples'), '0')
    click($('[data-test=audit-save]'))
    await waitFor(() => text($('[data-test=audit-settings-form]')).includes('请输入 1 到 10 的整数'))
    expect(cap.where('PUT', `${BASE}/settings`)).toHaveLength(0)

    setInput(input('audit-samples'), '3')
    setInput(input('audit-top'), '10')
    click($('[data-test=audit-save]'))
    await waitFor(() => cap.where('PUT', `${BASE}/settings`).length === 1)
    expect(cap.where('PUT', `${BASE}/settings`)[0].body).toEqual({
      llm_base_url: 'http://10.0.0.5:8000/v1', llm_model: 'qwen3-32b', samples: 3, top: 10, min_score: 30, biggest: 5, max_docs: 200000, keep_days: 365, keep_request_days: 90, schedule_enabled: true, schedule_hour: 3
    })
    await waitFor(() => toasts().includes('审计设置已保存'))
    expect(mockAuditKey()).toBe('sk-private')

    setInput(input('audit-llm-key'), 'sk-new')
    click($('[data-test=audit-save]'))
    await waitFor(() => cap.where('PUT', `${BASE}/settings`).length === 2)
    expect(cap.where('PUT', `${BASE}/settings`)[1].body).toMatchObject({ llm_api_key: 'sk-new' })
    await waitFor(() => mockAuditKey() === 'sk-new')
    await waitFor(() => input('audit-llm-key').value === '')

    click($('[data-test=audit-llm-key-clear]'))
    click($('[data-test=audit-save]'))
    await waitFor(() => cap.where('PUT', `${BASE}/settings`).length === 3)
    expect(cap.where('PUT', `${BASE}/settings`)[2].body).toMatchObject({ llm_api_key: '' })
    await waitFor(() => input('audit-llm-key').placeholder === '模型不需要密钥时可以留空')
    // The placeholder follows the toggle, not the answer: wait for the save to be answered, or its answer
    // (the cleared key, the toast) lands in the next test.
    await answered()
    expect(mockAuditKey()).toBe('')
  })

  it('an address moved to another host does not take the stored key along', async () => {
    await open()
    const form = () => text($('[data-test=audit-settings-form]'))
    expect(form()).toContain('已保存密钥；输入新的会替换它')
    setInput(input('audit-llm-url'), 'http://10.0.0.5:8000/v2')
    await flushPromises()
    expect(form()).not.toContain('换了主机')
    setInput(input('audit-llm-url'), 'http://10.0.0.9:8000/v1')
    await waitFor(() => form().includes('模型地址换了主机：已保存的 Key 不会发给新地址，需要时请重新输入'))
    expect(input('audit-llm-key').placeholder).toBe('模型不需要密钥时可以留空')
    click($('[data-test=audit-save]'))
    await waitFor(() => toasts().includes('审计设置已保存'))
    expect(cap.where('PUT', `${BASE}/settings`)[0].body).not.toHaveProperty('llm_api_key')
    await waitFor(() => mockAuditKey() === '')
  })

  it('the retention: request ids kept at most as long as the runs', async () => {
    await open()
    expect(input('audit-keep-days').value).toBe('365')
    expect(input('audit-keep-request-days').value).toBe('90')
    setInput(input('audit-keep-days'), '60')
    click($('[data-test=audit-save]'))
    await waitFor(() => text($('[data-test=audit-settings-form]')).includes('不能长于审计记录保留'))
    expect(cap.where('PUT', `${BASE}/settings`)).toHaveLength(0)
    setInput(input('audit-keep-request-days'), '30')
    click($('[data-test=audit-save]'))
    await waitFor(() => toasts().includes('审计设置已保存'))
    expect(cap.where('PUT', `${BASE}/settings`)[0].body).toMatchObject({ keep_days: 60, keep_request_days: 30 })
    setInput(input('audit-keep-days'), '3651')
    click($('[data-test=audit-save]'))
    await waitFor(() => text($('[data-test=audit-settings-form]')).includes('请输入 1 到 3650 的整数'))
  })

  it('tests the model of the form without saving it', async () => {
    await open()
    click($('[data-test=audit-test]'))
    await waitFor(() => toasts().includes('模型连接正常'))
    setInput(input('audit-llm-url'), 'http://down.internal/v1')
    click($('[data-test=audit-test]'))
    await waitFor(() => toasts().includes('模型连接失败：unreachable'))
    expect(cap.where('POST', `${BASE}/settings/test`)[1].body).toMatchObject({ llm_base_url: 'http://down.internal/v1' })
    expect(cap.where('PUT', `${BASE}/settings`)).toHaveLength(0)
  })

  it('without a model: a run only scores, and says so', async () => {
    await open(() => setMockAuditSettings({ llm_base_url: '', llm_model: '' }))
    expect(text($('[data-test=audit-no-model]'))).toContain('只做规则打分')
    expect(btn('重新复核')).toBeUndefined()
  })
})
