import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { resetAutoRouterData, setMockAutoRouterCatalog } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, putAutoRouterConfig, type AutoRouterConfig, type CatalogModel } from '@/api/autoRouter'
import { $, $$, captureRequests, click, loginAs, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import SandboxDiagnoseTab from '../auto-router/SandboxDiagnoseTab.vue'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
let config: AutoRouterConfig

const text = (sel: string) => $(sel)?.textContent?.trim() ?? ''
const diagnoseCalls = () => cap.where('POST', '/auto-router/diagnose')

/**
 * 诊断矩阵直接挂载（它只读 props，不写页面状态）：分组列表与 diagnose 走真实 mock 后端，
 * 因此断言到的是「请求体 + 渲染结果」，不依赖抽屉的接线。
 */
async function mountTab(
  opts: { dirty?: boolean; open?: boolean; setup?: () => Promise<void>; catalog?: CatalogModel[]; config?: (base: AutoRouterConfig) => AutoRouterConfig } = {}
) {
  cap = captureRequests()
  await loginAs('admin@gatex.dev')
  resetAutoRouterData()
  if (opts.setup) await opts.setup()
  config = (await getAutoRouterConfig()).config
  if (opts.config) config = opts.config(config)
  const w = mountReal(SandboxDiagnoseTab, {
    props: { config, catalog: opts.catalog ?? [], dirty: opts.dirty ?? false, open: opts.open ?? true }
  })
  await waitFor(() => text('[data-test=ar-diagnose-group]').includes('Claude 标准'))
  await flushPromises()
  return w
}

/** Run the diagnosis and wait for the matrix. */
async function runDiagnose() {
  click($('[data-test=ar-diagnose-submit]'))
  await waitFor(() => $$('[data-test=ar-diagnose-cell]').length === 36)
  await flushPromises()
}

/** Replace the eco pool with an OpenAI-only one: /v1/messages then finds no candidate. */
async function setEcoPool(pool: string[]) {
  const state = await getAutoRouterConfig()
  await putAutoRouterConfig({ ...state.config, tier_pools: { ...state.config.tier_pools, eco: pool } }, state.version)
}

/** The seed catalog with the eco models left unpriced: the cost estimate becomes partial. */
const UNPRICED_CATALOG = (): CatalogModel[] => [
  { code: 'gpt-4o-mini', platform: 'openai', supported_protocols: ['chat', 'responses'] },
  { code: 'gpt-4o', platform: 'openai', supported_protocols: ['chat', 'responses'], price: { input_price: 2.5, output_price: 10 } },
  { code: 'claude-haiku-4-5', platform: 'anthropic', supported_protocols: ['chat', 'messages'], price: { input_price: 1, output_price: 5 } },
  { code: 'claude-sonnet-4-5', platform: 'anthropic', supported_protocols: ['chat', 'messages'], price: { input_price: 3, output_price: 15 } },
  { code: 'claude-opus-4-1', platform: 'anthropic', supported_protocols: ['chat', 'messages'], price: { input_price: 15, output_price: 75 } }
]

beforeEach(() => {
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('AutoRouter sandbox · Tab C (12 场景诊断矩阵)', () => {
  it('先给 idle 提示，点「开始诊断」后渲染 12 行 × 3 列矩阵', async () => {
    await mountTab()
    expect($('[data-test=ar-diagnose-idle]')).not.toBeNull()
    expect(text('[data-test=ar-diagnose-idle]')).toContain('选择分组后点击「开始诊断」')
    expect($('[data-test=ar-diagnose-matrix]')).toBeNull()

    await runDiagnose()

    expect($('[data-test=ar-diagnose-idle]')).toBeNull()
    expect($$('[data-test=ar-diagnose-row]')).toHaveLength(12)
    expect($$('[data-test=ar-diagnose-cell]')).toHaveLength(36)

    const matrix = text('[data-test=ar-diagnose-matrix]')
    // 场景用中文名 + 后端 key；协议列表头取协议显示名（Chat / Responses / Messages）
    expect(matrix).toContain('简单问候')
    expect(matrix).toContain('scenario_1')
    expect(matrix).toContain('Chat')
    expect(matrix).toContain('Responses')
    expect(matrix).toContain('Messages')
    // 每格给出命中模型、档位、耗时
    const first = $$('[data-test=ar-diagnose-cell]')[0]
    expect(first.getAttribute('data-status')).toBe('ok')
    expect(first.textContent).toContain('gpt-4o-mini')
    expect(first.textContent).toContain('经济档')
    expect(first.textContent).toContain('ms')

    // 汇总：场景数 / 总调用数 / 三档分布
    expect(text('[data-test=ar-diagnose-summary]')).toContain('诊断汇总')
    expect(text('[data-test=ar-diagnose-kpi-scenarios]')).toContain('12')
    expect(text('[data-test=ar-diagnose-kpi-calls]')).toContain('36')
    expect(text('[data-test=ar-diagnose-risk]')).toBe('0')
    expect($$('[data-test=ar-diagnose-tier-row]')).toHaveLength(4)
    expect(text('[data-test=ar-diagnose-tier-distribution]')).toContain('均衡档')
    expect(text('[data-test=ar-diagnose-cost]')).toContain('预计降本')
    expect($('[data-test=ar-diagnose-price-incomplete]')).toBeNull()
    expect(text('[data-test=ar-diagnose-saving]')).toMatch(/^\d+\.\d%$/)
  })

  it('部分模型缺定价时降级展示：给告警且不展示精确降本', async () => {
    await mountTab({ setup: async () => setMockAutoRouterCatalog(UNPRICED_CATALOG()) })
    await runDiagnose()

    expect($('[data-test=ar-diagnose-price-incomplete]')).not.toBeNull()
    const alert = text('[data-test=ar-diagnose-price-incomplete]')
    expect(alert).toContain('部分模型缺少定价')
    // 已定价样本数由后端给出：eco 档的 chat / responses 共 8 格无价
    expect(alert).toContain('28 / 36')
    expect(text('[data-test=ar-diagnose-saving]')).toBe('—')
    // 两个成本数字仍然展示（只是覆盖已定价部分）
    expect(text('[data-test=ar-diagnose-cost-estimated]')).toMatch(/\d/)
    expect(text('[data-test=ar-diagnose-cost-baseline]')).toMatch(/\d/)
  })

  it('风险格：no_candidate 显示中文状态并计入 404 风险', async () => {
    await mountTab({ setup: () => setEcoPool(['gpt-4o-mini']) })
    await runDiagnose()

    const risky = $$('[data-test=ar-diagnose-cell]').filter((c) => c.getAttribute('data-status') === 'no_candidate')
    expect(risky).toHaveLength(4)
    expect(risky[0].textContent).toContain('无可用模型')
    expect(risky[0].textContent).toContain('—')
    expect(risky[0].textContent).not.toContain('no_candidate')
    expect(text('[data-test=ar-diagnose-risk]')).toBe('4')
    expect(text('[data-test=ar-diagnose-risk]')).not.toBe('0')
  })

  it('渲染确定性建议与配置告警，并把 warning 代码翻成中文', async () => {
    await mountTab({ setup: () => setEcoPool([]) })
    await runDiagnose()

    expect(text('[data-test=ar-diagnose-recommendations]')).toContain('确定性优化建议')
    expect(text('[data-test=ar-diagnose-recommendations]')).toContain('无可用候选')

    const warnings = text('[data-test=ar-diagnose-warnings]')
    expect(warnings).toContain('配置告警')
    expect(warnings).toContain('经济档的候选池为空')
    expect(warnings).not.toContain('pool_empty')
  })

  it('分类服务默认关闭，打开后才请求分类服务', async () => {
    await mountTab()
    expect($('[data-test=ar-diagnose-use-classifier]')?.getAttribute('aria-checked')).toBe('false')

    await runDiagnose()
    expect(diagnoseCalls()).toHaveLength(1)
    expect(diagnoseCalls()[0].body).toMatchObject({ group_id: 1, use_classifier: false })
    expect(diagnoseCalls()[0].body?.model).toBe('auto')

    click($('[data-test=ar-diagnose-use-classifier]'))
    await flushPromises()
    expect($('[data-test=ar-diagnose-use-classifier]')?.getAttribute('aria-checked')).toBe('true')

    click($('[data-test=ar-diagnose-submit]'))
    await waitFor(() => diagnoseCalls().length === 2)
    expect(diagnoseCalls()[1].body).toMatchObject({ use_classifier: true })
  })

  it('页面有未保存修改时默认按草稿诊断，并下发 draft_config', async () => {
    await mountTab({ dirty: true })
    expect($('[data-test=ar-diagnose-use-draft]')?.getAttribute('aria-checked')).toBe('true')
    expect(text('[data-test=ar-diagnose-draft-auto-hint]')).toContain('检测到页面有未保存修改')

    await runDiagnose()
    expect(diagnoseCalls()[0].body).toMatchObject({ group_id: 1 })
    expect((diagnoseCalls()[0].body?.draft_config as { profiles: unknown[] }).profiles).toHaveLength(4)

    // 关掉后不再下发草稿
    click($('[data-test=ar-diagnose-use-draft]'))
    await flushPromises()
    expect($('[data-test=ar-diagnose-use-draft]')?.getAttribute('aria-checked')).toBe('false')
    expect($('[data-test=ar-diagnose-draft-auto-hint]')).toBeNull()

    click($('[data-test=ar-diagnose-submit]'))
    await waitFor(() => diagnoseCalls().length === 2)
    expect(diagnoseCalls()[1].body).not.toHaveProperty('draft_config')
  })

  it('分组不是正整数时不发请求并给出中文校验提示', async () => {
    await mountTab()

    // 选择器可创建：直接输入一个非法 ID
    click(document.getElementById('ar-diagnose-group'))
    await waitFor(() => !!document.querySelector('.select-search-input'))
    setInput(document.querySelector('.select-search-input') as HTMLInputElement, '0')
    await flushPromises()
    const creatable = $$('[role=option]').find((o) => o.textContent?.includes('使用分组 ID'))
    click(creatable)
    await flushPromises()

    click($('[data-test=ar-diagnose-submit]'))
    await flushPromises()
    expect(text('[data-test=ar-diagnose-group-error]')).toBe('请选择或填写测试分组')
    expect(diagnoseCalls()).toHaveLength(0)
  })

  it('草稿超过 24 KiB 时拒绝发送 draft_config', async () => {
    await mountTab({
      dirty: true,
      config: (base) => ({ ...base, decision_service_url: `http://decision/${'x'.repeat(25 << 10)}` })
    })
    expect($('[data-test=ar-diagnose-use-draft]')?.getAttribute('aria-checked')).toBe('true')

    click($('[data-test=ar-diagnose-submit]'))
    await flushPromises()
    expect(text('[data-test=ar-diagnose-draft-error]')).toContain('无法作为 draft_config 发送')
    expect(diagnoseCalls()).toHaveLength(0)

    // 关掉草稿后同一份配置可以正常诊断
    click($('[data-test=ar-diagnose-use-draft]'))
    await flushPromises()
    await runDiagnose()
    expect(diagnoseCalls()).toHaveLength(1)
    expect(diagnoseCalls()[0].body).not.toHaveProperty('draft_config')
  })

  it('诊断失败时给出中文错误提示，矩阵保持不渲染', async () => {
    const { setMockFault } = await import('@/api/mock')
    await mountTab()
    setMockFault({ method: 'POST', path: '/gatex/admin/auto-router/diagnose', status: 500, body: { code: 500, message: 'boom' }, times: 1 })

    click($('[data-test=ar-diagnose-submit]'))
    await waitFor(() => !!$('[data-test=ar-diagnose-error]'))
    expect(text('[data-test=ar-diagnose-error]')).toContain('诊断失败')
    expect(text('[data-test=ar-diagnose-error]')).not.toBe('诊断失败')
    expect($('[data-test=ar-diagnose-matrix]')).toBeNull()
    expect($('[data-test=ar-diagnose-idle]')).toBeNull()
  })
})
