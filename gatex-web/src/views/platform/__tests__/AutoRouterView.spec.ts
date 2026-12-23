import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { autoRouterRoutes, resetAutoRouterData, setMockAutoRouterCatalog, setMockAutoRouterState } from '@/api/mock/autoRouterData'
import { getAutoRouterConfig, putAutoRouterConfig } from '@/api/autoRouter'
import AutoRouterView from '../AutoRouterView.vue'
import { $, $$, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const toasts = () => useToast().toasts.value
const text = (sel: string) => $(sel)?.textContent?.trim() ?? ''
const poolCodes = (tier: string) =>
  $$(`[data-test=ar-pool-${tier}] [data-test=ar-pool-code]`).map((e) => e.textContent!.trim())
const profileNames = () => $$('[data-test=ar-profile-id]').map((e) => e.textContent!.trim())
const rowOf = (tier: string, code: string) =>
  $$(`[data-test=ar-pool-${tier}] [data-test=ar-pool-row]`).find((r) => r.querySelector('[data-test=ar-pool-code]')?.textContent?.trim() === code)!

/** Add a catalog model to an ordered fallback picker (its data-test carries an -add select). */
async function addFallback(dataTest: string, label: string) {
  click(document.getElementById(`${dataTest}-add`))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.trim().endsWith(label)))
  await flushPromises()
}

/** Type a model code the catalog does not carry into an ordered fallback picker (creatable select). */
async function createFallback(dataTest: string, code: string) {
  click(document.getElementById(`${dataTest}-add`))
  await waitFor(() => !!document.querySelector('.select-search-input'))
  setInput(document.querySelector('.select-search-input') as HTMLInputElement, code)
  await flushPromises()
  click($$('[role=option]').find((o) => (o.textContent ?? '').includes(code)))
  await flushPromises()
}

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(AutoRouterView, '/platform/auto-router', 'admin@gatex.dev', 0, '/platform/auto-router', setup)
  await waitFor(() => !!$('[data-test=ar-status]') || !!$('[data-test=ar-load-error]') || !!$('[data-test=ar-empty]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  resetAutoRouterData()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('AutoRouterView', () => {
  it('shows the source, version and classifier health', async () => {
    await mount()
    expect(text('[data-test=ar-source]')).toContain('平台配置')
    expect(text('[data-test=ar-version]')).toContain('v2')
    expect(text('[data-test=ar-classifier]')).toContain('正常')
    expect(text('[data-test=ar-classifier]')).toContain('12 ms')
  })

  it('no longer renders the removed assistant status block', async () => {
    await mount()
    // The control bar's assistant status block (and its sandbox state) is gone; the rest stays.
    expect($('[data-test=ar-sandbox]')).toBeNull()
    expect($('[data-test=ar-source]')).not.toBeNull()
    expect($('[data-test=ar-classifier]')).not.toBeNull()
  })

  it('names the yaml and force-off sources, and warns that a save will not apply', async () => {
    await mount(async () => {
      setMockAutoRouterState({ source: 'force_off', warnings: ['force_off_active'] })
    })
    expect(text('[data-test=ar-source]')).toContain('强制关闭')
    expect($('[data-test=ar-alert-forceoff]')).not.toBeNull()
    // The generic warning list does not repeat the force-off code.
    expect($('[data-test=ar-alert-warnings]')).toBeNull()
  })

  it('reports a corrupt row with a one-click repair, and lists pool warnings by tier', async () => {
    await mount(async () => {
      setMockAutoRouterState({ warnings: ['db_config_corrupt', 'pool_empty:quality', 'mystery_warning'] })
    })
    expect($('[data-test=ar-alert-corrupt]')).not.toBeNull()
    expect($('[data-test=ar-fix-corrupt]')).not.toBeNull()
    const warnings = text('[data-test=ar-alert-warnings]')
    expect(warnings).toContain('高质量档的候选池为空')
    // An unknown code falls back to the raw warning.
    expect(warnings).toContain('mystery_warning')
    // db_config_corrupt has its own alert and is not repeated.
    expect(warnings).not.toContain('数据库中的配置已损坏')
  })

  it('renders the Anthropic hint as the backend sends it, whatever the catalog holds', async () => {
    await mount(async () => {
      setMockAutoRouterCatalog([{ code: 'gpt-4o', platform: 'openai', supported_protocols: ['chat', 'responses'] }])
      setMockAutoRouterState({ warnings: ['pool_missing_anthropic:eco', 'pool_missing_anthropic:balanced'] })
    })
    // The backend suppresses the code for an OpenAI-only deployment; the page no longer decides.
    expect(text('[data-test=ar-alert-warnings]')).toContain('经济档、均衡档未配置 Claude（Anthropic 协议）模型')
  })

  it('merges the Anthropic hints for several tiers into one message', async () => {
    await mount(async () => {
      setMockAutoRouterState({ warnings: ['pool_missing_anthropic:eco', 'pool_missing_anthropic:balanced'] })
    })
    const warnings = text('[data-test=ar-alert-warnings]')
    expect(warnings).toContain('经济档、均衡档未配置 Claude（Anthropic 协议）模型')
    expect($$('[data-test=ar-alert-warnings] li')).toHaveLength(1)
  })

  it('lists the four preset entries with their effective mode and ranges', async () => {
    await mount()
    expect(profileNames()).toEqual(['auto', 'auto:eco', 'auto:balanced', 'auto:quality'])
    const rows = $$('[data-test=ar-profile-row]')
    expect(rows[0].textContent).toContain('主入口')
    expect(rows[0].textContent).toContain('正式分流')
    expect(rows[0].textContent).toContain('经济档 → 高质量档')
    // The backend's built-in fixed-tier shortcuts live in the compact preset group.
    const presetGroup = $('[data-test=ar-preset-group]')!
    expect(presetGroup.textContent).toContain('预置固定档位快捷入口')
    expect(rows[1].textContent).toContain('固定 · 经济档')
    expect([rows[1], rows[2], rows[3]].every((r) => presetGroup.contains(r))).toBe(true)
    // The preset's description would repeat the rule line, so it is not shown.
    expect(rows[1].textContent).not.toContain('固定使用 eco 档位')
    // The builtin auto switch cannot be turned off.
    expect((rows[0].querySelector('[data-test=ar-profile-enabled]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('shows the master switch as off in the entry table under force_off', async () => {
    await mount(async () => {
      setMockAutoRouterState({ source: 'force_off', warnings: ['force_off_active'] })
    })
    const rows = $$('[data-test=ar-profile-row]')
    expect(rows[0].querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('总闸已关闭')
    expect(rows[0].querySelector('[data-test=ar-profile-switch-shadow]')).toBeNull()
  })

  it('renders the two-column topology with the focus summary and connectors', async () => {
    await mount()
    expect($('[data-test=ar-topology]')).not.toBeNull()
    expect($('[data-test=ar-focus-summary]')).not.toBeNull()
    expect($('[data-test=ar-connectors]')).not.toBeNull()
    const left = $('[data-test=ar-profiles]')!
    const right = $('[data-test=ar-tierpools]')!
    expect(left.compareDocumentPosition(right) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('shows the shadow fallback only for the shadow mode card', async () => {
    await mount()
    expect($('[data-test=ar-global-shadow]')).toBeNull()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    expect($('[data-test=ar-global-shadow]')).not.toBeNull()
    click($('[data-test=ar-mode-active]'))
    await flushPromises()
    expect($('[data-test=ar-global-shadow]')).toBeNull()
  })

  it('keeps the advanced parameters collapsed by default and keeps every field', async () => {
    await mount()
    const advanced = $('[data-test=ar-advanced]') as HTMLElement
    expect(advanced.style.display).toBe('none')
    click($('[data-test=ar-advanced-toggle]'))
    await flushPromises()
    expect(advanced.style.display).not.toBe('none')
    for (const sel of [
      '[data-test=ar-global-tool-floor]',
      '[data-test=ar-global-decision-url]',
      '[data-test=ar-global-decision-timeout]',
      '[data-test=ar-global-session-ttl]',
      '[data-test=ar-global-expose]',
      '[data-test=ar-global-allow-fallback]',
      '[data-test=ar-global-explicit-fallback]',
      '[data-test=ar-global-tool-upgrade]'
    ]) {
      expect($(sel), sel).not.toBeNull()
    }
    expect(text('[data-test=ar-global-allow-fallback-hint]')).toBe('当前档位没有可用模型时，允许自动尝试其他档位')
    expect(text('[data-test=ar-global-explicit-fallback-hint]')).toBe(
      '用户直接指定固定档位（如 auto:eco）但该档无可用模型时，也允许跨档回退'
    )
  })

  it('renders the three tier pools in order with protocol badges and an unknown-model hint', async () => {
    await mount(async () => {
      setMockAutoRouterState({})
    })
    expect(poolCodes('eco')).toEqual(['gpt-4o-mini', 'claude-haiku-4-5'])
    expect(poolCodes('balanced')).toEqual(['gpt-4o', 'claude-sonnet-4-5'])
    expect(poolCodes('quality')).toEqual(['claude-opus-4-1'])
    expect(rowOf('eco', 'gpt-4o-mini').textContent).toContain('chat+responses')
    expect(rowOf('eco', 'claude-haiku-4-5').textContent).toContain('chat+messages')
    expect($('[data-test=ar-pool-unknown]')).toBeNull()
  })

  it('keeps a model the catalog no longer knows, with a hint', async () => {
    await mount(async () => {
      setMockAutoRouterCatalog([
        { code: 'gpt-4o', platform: 'openai', supported_protocols: ['chat', 'responses'] }
      ])
    })
    // gpt-4o-mini and the Claude codes are gone from the catalog but stay in the pools.
    expect(poolCodes('eco')).toEqual(['gpt-4o-mini', 'claude-haiku-4-5'])
    expect($$('[data-test=ar-pool-unknown]').length).toBeGreaterThan(0)
    expect(text('[data-test=ar-pool-unknown]')).toContain('目录中找不到该模型')
  })

  it('shows the empty state when nothing is published, linking to 模型管理', async () => {
    await mount(async () => {
      setMockAutoRouterCatalog([])
    })
    expect($('[data-test=ar-empty]')).not.toBeNull()
    expect(text('[data-test=ar-empty]')).toContain('还没有可配置的模型')
    expect($('[data-test=ar-status]')).toBeNull()
  })

  it('moving a model down dirties the form and saves with the current version', async () => {
    await mount()
    expect((($('[data-test=ar-save]') as HTMLButtonElement) ?? null)?.disabled).toBe(true)
    click(rowOf('eco', 'gpt-4o-mini').querySelector('[data-test=ar-move-down]'))
    await flushPromises()
    expect(poolCodes('eco')).toEqual(['claude-haiku-4-5', 'gpt-4o-mini'])
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)

    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().length > 0)
    expect(toasts().some((x) => x.message.includes('智能路由配置已保存'))).toBe(true)
    // The version advanced.
    expect(text('[data-test=ar-version]')).toContain('v3')
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('reordering with the arrow buttons reaches the API in the new order', async () => {
    await mount()
    click(rowOf('eco', 'claude-haiku-4-5').querySelector('[data-test=ar-move-up]'))
    await flushPromises()
    expect(poolCodes('eco')).toEqual(['claude-haiku-4-5', 'gpt-4o-mini'])
    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().some((x) => x.message.includes('已保存')))
    const state = await getAutoRouterConfig()
    expect(state.config.tier_pools.eco).toEqual(['claude-haiku-4-5', 'gpt-4o-mini'])
    expect(state.version).toBe(3)
  })

  it('a stale version answers 409 and shows the conflict alert instead of a toast', async () => {
    await mount()
    click(rowOf('eco', 'claude-haiku-4-5').querySelector('[data-test=ar-move-up]'))
    await flushPromises()
    // Another administrator saves first: this page now holds an old version.
    await putAutoRouterConfig((await getAutoRouterConfig()).config, 2)
    click($('[data-test=ar-save]'))
    await waitFor(() => !!$('[data-test=ar-alert-conflict]'))
    expect(text('[data-test=ar-alert-conflict]')).toContain('配置已被其他人修改')
    expect(toasts()).toHaveLength(0)
  })

  it('reload replaces the draft with the server state', async () => {
    await mount()
    click(rowOf('eco', 'claude-haiku-4-5').querySelector('[data-test=ar-move-up]'))
    await flushPromises()
    expect(poolCodes('eco')).toEqual(['claude-haiku-4-5', 'gpt-4o-mini'])
    click($('[data-test=ar-reload]'))
    await waitFor(() => poolCodes('eco')[0] === 'gpt-4o-mini')
    expect(text('[data-test=ar-alert-conflict]')).toBe('')
    expect(toasts().some((x) => x.message.includes('已刷新'))).toBe(true)
  })

  it('creates a profile through the drawer, deriving auto:<id> and rejecting a bad slug', async () => {
    await mount()
    click($('[data-test=ar-profile-create]'))
    await waitFor(() => !!$('[data-test=ar-profile-form]'))

    // A bad slug is refused before submit.
    setInput($('[data-test=ar-form-id]') as HTMLInputElement, 'Bad Slug!')
    await flushPromises()
    click($('[data-test=ar-form-submit]'))
    await flushPromises()
    expect(profileNames()).toEqual(['auto', 'auto:eco', 'auto:balanced', 'auto:quality'])

    setInput($('[data-test=ar-form-id]') as HTMLInputElement, 'coding')
    setInput($('[data-test=ar-form-label]') as HTMLInputElement, '编码')
    await flushPromises()
    expect(($('[data-test=ar-form-model-name]') as HTMLInputElement).value).toBe('auto:coding')
    click($('[data-test=ar-form-submit]'))
    await waitFor(() => profileNames().includes('auto:coding'))
    expect(profileNames()).toContain('auto:coding')
  })

  it('deletes a custom profile after confirmation, but never the builtin auto', async () => {
    await mount()
    const builtinRow = $$('[data-test=ar-profile-row]')[0]
    expect((builtinRow.querySelector('[data-test=ar-profile-delete]') as HTMLButtonElement).disabled).toBe(true)

    click($$('[data-test=ar-profile-row]')[1].querySelector('[data-test=ar-profile-delete]'))
    await waitFor(() => !!$('[data-test=ar-confirm-delete]'))
    click($('[data-test=ar-confirm-delete]'))
    await waitFor(() => !profileNames().includes('auto:eco'))
    expect(profileNames()).toEqual(['auto', 'auto:balanced', 'auto:quality'])
  })

  it('toggling a custom profile marks the form dirty', async () => {
    await mount()
    click($$('[data-test=ar-profile-row]')[1].querySelector('[data-test=ar-profile-enabled]'))
    await flushPromises()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('edits the global runtime settings and submits them with the PUT', async () => {
    await mount()
    // mode: active → off
    click($('[data-test=ar-mode-off]'))
    await flushPromises()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)

    // advanced: decision_service_url
    click($('[data-test=ar-advanced-toggle]'))
    await flushPromises()
    setInput($('[data-test=ar-global-decision-url]') as HTMLInputElement, 'http://decision:9000')
    await flushPromises()

    // global bias: balanced → cost
    click($('[data-test=ar-bias-cost]'))
    await flushPromises()

    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().some((x) => x.message.includes('已保存')))
    const state = await getAutoRouterConfig()
    expect(state.config.mode).toBe('off')
    expect(state.config.decision_service_url).toBe('http://decision:9000')
    expect(state.config.bias).toBe('cost')
  })

  it('blocks saving when session_ttl_sec or decision_timeout_ms is out of range', async () => {
    await mount()
    click($('[data-test=ar-advanced-toggle]'))
    await flushPromises()

    setInput($('[data-test=ar-global-session-ttl]') as HTMLInputElement, '99999')
    await flushPromises()
    expect($('[data-test=ar-global-ttl-error]')).not.toBeNull()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)

    setInput($('[data-test=ar-global-session-ttl]') as HTMLInputElement, '1800')
    setInput($('[data-test=ar-global-decision-timeout]') as HTMLInputElement, '0')
    await flushPromises()
    expect($('[data-test=ar-global-timeout-error]')).not.toBeNull()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)

    setInput($('[data-test=ar-global-decision-timeout]') as HTMLInputElement, '250')
    await flushPromises()
    expect($('[data-test=ar-global-timeout-error]')).toBeNull()
    // Back to the server values: no longer dirty.
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('lets an empty global fallback list through: shadow mode saves without one', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    expect(text('[data-test=ar-global-shadow]')).toContain('未配置（自动回退到基准档位池）')
    expect($('[data-test=ar-global-shadow-error]')).toBeNull()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)

    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().some((x) => x.message.includes('已保存')))
    const state = await getAutoRouterConfig()
    expect(state.config.mode).toBe('shadow')
    expect(state.config.shadow_fallback_models).toEqual([])
  })

  it('saves the global shadow fallbacks as an ordered list', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()

    await addFallback('ar-global-shadow', 'Claude Opus 4.1 · anthropic')
    await addFallback('ar-global-shadow', 'GPT-4o · openai')
    const rows = () => $$('[data-test=ar-global-shadow-row]').map((r) => r.querySelector('[data-test=ar-global-shadow-code]')!.textContent!.trim())
    expect(rows()).toEqual(['claude-opus-4-1', 'gpt-4o'])
    expect($('[data-test=ar-global-shadow-error]')).toBeNull()

    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().some((x) => x.message.includes('已保存')))
    const put = cap.where('PUT', '/config')[0].body as { config: { shadow_fallback_models: string[] } }
    expect(put.config.shadow_fallback_models).toEqual(['claude-opus-4-1', 'gpt-4o'])
    const state = await getAutoRouterConfig()
    expect(state.config.shadow_fallback_models).toEqual(['claude-opus-4-1', 'gpt-4o'])
  })

  it('refuses an auto alias in the global fallback list and keeps the save blocked', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()

    await createFallback('ar-global-shadow', 'auto:eco')
    expect(text('[data-test=ar-global-shadow-error]')).toContain('兜底模型不能是 auto 系列')
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)

    // Focusing another entry must not lift the block: the global list is still invalid.
    click($$('[data-test=ar-profile-row]')[1])
    await flushPromises()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(true)

    // Removing the alias unblocks saving.
    click($('[data-test=ar-global-shadow-remove]'))
    await flushPromises()
    expect($('[data-test=ar-global-shadow-error]')).toBeNull()
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('edits only the own fallback list of the entry and shows the inherited global one', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    await addFallback('ar-global-shadow', 'GPT-4o · openai')
    await addFallback('ar-global-shadow', 'Claude Haiku 4.5 · anthropic')
    expect($$('[data-test=ar-global-shadow-row]')).toHaveLength(2)
    // 切影子 needs the global mode to be active; the global list survives the switch back.
    click($('[data-test=ar-mode-active]'))
    await flushPromises()

    // A local shadow entry with no list of its own inherits the global one.
    const row = $$('[data-test=ar-profile-row]')[1]
    click(row.querySelector('[data-test=ar-profile-switch-shadow]'))
    await flushPromises()
    expect(text('[data-test=ar-shadow-chain]')).toContain('gpt-4o')
    click($('[data-test=ar-shadow-local-toggle]'))
    await flushPromises()
    expect($$('[data-test=ar-shadow-fallback-row]')).toHaveLength(0)
    // The empty state names the entry's own list and points at the global list below it,
    // never at the control bar's baseline-pool copy (that would misstate the real落点).
    expect(text('[data-test=ar-shadow-fallback-empty]')).toBe('本入口未配置（按下方全局兜底 → 基准档位池依次回退）')
    expect(text('[data-test=ar-shadow-fallback-empty]')).not.toContain('自动回退到基准档位池')
    expect(text('[data-test=ar-shadow-inherited]')).toBe('全局兜底（拼接在本入口之后）：gpt-4o，claude-haiku-4-5')

    // Adding one code edits the entry's own list only: the global codes are not copied into it.
    await addFallback('ar-shadow-fallback', 'Claude Opus 4.1 · anthropic')
    expect($$('[data-test=ar-shadow-fallback-row]')).toHaveLength(1)
    expect($('[data-test=ar-shadow-fallback-empty]')).toBeNull()
    expect(text('[data-test=ar-shadow-inherited]')).toBe('全局兜底（拼接在本入口之后）：gpt-4o，claude-haiku-4-5')

    click($('[data-test=ar-save]'))
    await waitFor(() => toasts().some((x) => x.message.includes('已保存')))
    const put = cap.where('PUT', '/config')[0].body as {
      config: { shadow_fallback_models: string[]; profiles: Array<{ model_name: string; shadow_fallback_models: string[] }> }
    }
    expect(put.config.profiles.find((p) => p.model_name === 'auto:eco')!.shadow_fallback_models).toEqual(['claude-opus-4-1'])
    expect(put.config.shadow_fallback_models).toEqual(['gpt-4o', 'claude-haiku-4-5'])

    // Removing the entry's own code falls back to the global list, it does not copy it in.
    click($('[data-test=ar-shadow-fallback-remove]'))
    await flushPromises()
    expect($$('[data-test=ar-shadow-fallback-row]')).toHaveLength(0)
    expect($('[data-test=ar-shadow-fallback-empty]')).not.toBeNull()
    expect(text('[data-test=ar-shadow-inherited]')).toBe('全局兜底（拼接在本入口之后）：gpt-4o，claude-haiku-4-5')
  })

  it('switches an entry to local shadow and back to active', async () => {
    await mount()
    // Give the global mode a fallback so 切影子 can switch directly.
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    await pickOption('ar-global-shadow-add', 'GPT-4o · openai')
    await flushPromises()
    click($('[data-test=ar-mode-active]'))
    await flushPromises()

    const row = $$('[data-test=ar-profile-row]')[1]
    click(row.querySelector('[data-test=ar-profile-switch-shadow]'))
    await flushPromises()
    expect(row.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('局部影子')
    expect(text('[data-test=ar-shadow-card]')).toContain('gpt-4o')

    click(row.querySelector('[data-test=ar-profile-switch-active]'))
    await flushPromises()
    expect(row.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('正式分流')
  })

  it('shows 转正式 on entries following the global shadow and switches them to active', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    await pickOption('ar-global-shadow-add', 'GPT-4o · openai')
    await flushPromises()

    const rows = $$('[data-test=ar-profile-row]')
    expect(rows[0].querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('跟随全局影子')
    expect(rows[0].querySelector('[data-test=ar-profile-switch-active]')).not.toBeNull()
    expect(rows[1].querySelector('[data-test=ar-profile-switch-active]')).not.toBeNull()

    click(rows[1].querySelector('[data-test=ar-profile-switch-active]'))
    await flushPromises()
    expect(rows[1].querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('正式分流')
    expect($('[data-test=ar-shadow-card]')).toBeNull()
  })

  it('switches an entry to local shadow without opening the drawer when no fallback is set', async () => {
    await mount()
    const row = $$('[data-test=ar-profile-row]')[1]
    click(row.querySelector('[data-test=ar-profile-switch-shadow]'))
    await flushPromises()
    // Empty fallbacks are valid now: the entry switches in place instead of forcing a choice.
    expect($('[data-test=ar-profile-form]')).toBeNull()
    expect(row.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('局部影子')
    expect($('[data-test=ar-shadow-card]')).not.toBeNull()
    expect($('[data-test=ar-shadow-fallback-error]')).toBeNull()
  })

  it('creates a local shadow entry without any fallback', async () => {
    await mount()
    click($('[data-test=ar-profile-create]'))
    await waitFor(() => !!$('[data-test=ar-profile-form]'))
    setInput($('[data-test=ar-form-id]') as HTMLInputElement, 'coding')
    click($('[data-test=ar-form-launch-shadow]'))
    await flushPromises()
    expect($('[data-test=ar-fallback-error]')).toBeNull()
    click($('[data-test=ar-form-submit]'))
    await flushPromises()
    expect(profileNames()).toContain('auto:coding')
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('the profile drawer follows the draft global bias', async () => {
    await mount()
    click($('[data-test=ar-bias-quality]'))
    await flushPromises()
    click($('[data-test=ar-profile-create]'))
    await waitFor(() => !!$('[data-test=ar-profile-form]'))
    click(document.getElementById('ar-bias'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').some((o) => o.textContent!.includes('跟随全局（质量优先）'))).toBe(true)
    expect(text('[data-test=ar-profile-form]')).toContain('偏好策略')
    expect(text('[data-test=ar-profile-form]')).not.toContain('倾向预设')
  })

  it('focuses the default auto entry and switches focus on click', async () => {
    await mount()
    const focused = () => $$('[data-test=ar-profile-row]').find((r) => r.getAttribute('data-focused') === 'true')!
    expect(focused().querySelector('[data-test=ar-profile-id]')?.textContent).toBe('auto')
    expect(text('[data-test=ar-focus-text]')).toContain('auto')

    click($$('[data-test=ar-profile-row]')[1])
    await flushPromises()
    expect(focused().querySelector('[data-test=ar-profile-id]')?.textContent).toBe('auto:eco')
    expect(text('[data-test=ar-focus-text]')).toContain('auto:eco')
  })

  it('highlights hit tiers and dims the rest for a fixed entry', async () => {
    await mount()
    click($$('[data-test=ar-profile-row]')[1])
    await flushPromises()
    expect($('[data-test=ar-pool-eco]')?.getAttribute('data-hit')).toBe('true')
    expect($('[data-test=ar-pool-balanced]')?.getAttribute('data-hit')).toBe('false')
    expect($('[data-test=ar-pool-quality]')?.getAttribute('data-hit')).toBe('false')
    expect($('[data-test=ar-pool-eco] [data-test=ar-pool-state]')?.textContent).toContain('可命中')
    expect($('[data-test=ar-pool-balanced] [data-test=ar-pool-state]')?.textContent).toContain('当前入口不命中')
    expect($$('[data-test=ar-connector]')).toHaveLength(1)
  })

  it('draws one connector per hit tier for a dynamic entry', async () => {
    await mount()
    // The default auto entry is dynamic eco → quality: all three tiers are hit.
    expect($$('[data-test=ar-connector]')).toHaveLength(3)
    expect($$('[data-test=ar-connector]').every((p) => p.getAttribute('data-kind') === 'active')).toBe(true)
  })

  it('shows the shadow fallback card and switches to active in place', async () => {
    await mount()
    click($('[data-test=ar-mode-shadow]'))
    await flushPromises()
    await pickOption('ar-global-shadow-add', 'GPT-4o · openai')
    await flushPromises()
    click($('[data-test=ar-mode-active]'))
    await flushPromises()

    const row = $$('[data-test=ar-profile-row]')[1]
    click(row.querySelector('[data-test=ar-profile-switch-shadow]'))
    await flushPromises()
    expect($('[data-test=ar-shadow-card]')).not.toBeNull()
    expect($('[data-test=ar-pool-eco] [data-test=ar-pool-state]')?.textContent).toContain('影子演习评估')
    const kinds = $$('[data-test=ar-connector]').map((p) => p.getAttribute('data-kind'))
    expect(kinds).toContain('shadow-forward')
    expect(kinds).toContain('shadow-log')
    expect(kinds).toHaveLength(2)

    click($('[data-test=ar-shadow-switch-active]'))
    await flushPromises()
    expect($('[data-test=ar-shadow-card]')).toBeNull()
    expect(row.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('正式分流')
    expect($$('[data-test=ar-connector]')).toHaveLength(1)
  })

  it('shows dashed preview connectors and keeps hit pools readable when the master switch is off', async () => {
    await mount()
    click($('[data-test=ar-mode-off]'))
    await flushPromises()
    expect(text('[data-test=ar-focus-text]')).toContain('总闸已关闭')
    const kinds = $$('[data-test=ar-connector]').map((p) => p.getAttribute('data-kind'))
    expect(kinds).toEqual(['preview', 'preview', 'preview'])
    expect($('[data-test=ar-shadow-card]')).toBeNull()
    expect($('[data-test=ar-pool-eco]')?.className).not.toContain('opacity-60')
    expect($('[data-test=ar-pool-eco] [data-test=ar-pool-state]')?.textContent).toContain('预览命中')
  })

  it('shows dashed preview connectors and keeps hit pools readable under force_off', async () => {
    await mount(async () => {
      setMockAutoRouterState({ source: 'force_off', warnings: ['force_off_active'] })
    })
    expect(text('[data-test=ar-focus-text]')).toContain('总闸已关闭')
    const kinds = $$('[data-test=ar-connector]').map((p) => p.getAttribute('data-kind'))
    expect(kinds).toEqual(['preview', 'preview', 'preview'])
    expect($('[data-test=ar-shadow-card]')).toBeNull()
    expect($('[data-test=ar-pool-eco]')?.className).not.toContain('opacity-60')
  })

  it('shows the disabled hint and preview connector for a disabled entry', async () => {
    await mount()
    const row = $$('[data-test=ar-profile-row]')[1]
    click(row.querySelector('[data-test=ar-profile-enabled]'))
    await flushPromises()
    click(row)
    await flushPromises()
    expect(text('[data-test=ar-focus-text]')).toContain('当前入口已停用')
    expect($$('[data-test=ar-connector]').map((p) => p.getAttribute('data-kind'))).toEqual(['preview'])
    expect($('[data-test=ar-shadow-card]')).toBeNull()
  })

  it('updates bias explanation live, makes auto follow global bias, and discards unsaved changes', async () => {
    await mount()
    expect($('[data-test=ar-dirty-banner]')).toBeNull()
    expect(text('[data-test=ar-profile-rule]')).toContain('跟随全局（均衡）')
    click($('[data-test=ar-bias-cost]'))
    await flushPromises()
    expect(text('[data-test=ar-bias-explain]')).toContain('省钱优先')
    expect(text('[data-test=ar-profile-rule]')).toContain('跟随全局（省钱优先）')
    expect($('[data-test=ar-dirty-banner]')).not.toBeNull()

    click($('[data-test=ar-discard]'))
    await flushPromises()
    expect($('[data-test=ar-dirty-banner]')).toBeNull()
    expect(text('[data-test=ar-profile-rule]')).toContain('跟随全局（均衡）')
  })

  it('tests classifier connectivity from the advanced panel and resets local mode override', async () => {
    await mount()
    click($('[data-test=ar-advanced-toggle]'))
    await flushPromises()
    setInput($('[data-test=ar-global-decision-url]') as HTMLInputElement, 'http://decision-service:8000')
    await flushPromises()
    click($('[data-test=ar-test-classifier]'))
    await waitFor(() => !!$('[data-test=ar-test-classifier-result]'))
    expect(text('[data-test=ar-test-classifier-result]')).toContain('连通正常')
    expect(cap.where('POST', '/auto-router/test-classifier')).toHaveLength(1)

    // Switch auto to local shadow, verify override label, then reset to follow global.
    const autoRow = $$('[data-test=ar-profile-row]')[0]
    click(autoRow.querySelector('[data-test=ar-profile-switch-shadow]'))
    await flushPromises()
    expect(autoRow.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('局部影子')
    click(autoRow.querySelector('[data-test=ar-profile-reset-follow]'))
    await flushPromises()
    expect(autoRow.querySelector('[data-test=ar-profile-mode-tag]')?.textContent).toContain('正式分流')
  })

  it('edits the focused entry override pool honestly and restores global pool on clear', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      await putAutoRouterConfig(
        {
          ...state.config,
          profiles: state.config.profiles.map((p) =>
            p.model_name === 'auto' ? { ...p, tier_overrides: { eco: ['gpt-4o'] } } : p
          )
        },
        state.version
      )
    })
    expect(text('[data-test=ar-pool-eco] [data-test=ar-pool-override]')).toContain('本入口专属池')
    expect(text('[data-test=ar-pool-eco] [data-test=ar-pool-code]')).toBe('gpt-4o')

    click($('[data-test=ar-pool-eco] [data-test=ar-pool-clear-override]'))
    await flushPromises()
    expect($('[data-test=ar-pool-eco] [data-test=ar-pool-override]')).toBeNull()
    expect(text('[data-test=ar-pool-eco] [data-test=ar-pool-code]')).toBe('gpt-4o-mini')
  })

  it('shows built-in rule engine status as healthy when classifier URL is empty', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      await putAutoRouterConfig({ ...state.config, decision_service_url: null }, state.version)
      setMockAutoRouterState({ classifier_health: { status: 'unconfigured' } })
    })
    expect(text('[data-test=ar-classifier]')).toContain('分档引擎')
    expect(text('[data-test=ar-classifier]')).toContain('内置规则（开箱可用）')
  })

  it('keeps a local shadow entry\'s own fallback list across focus changes', async () => {
    await mount()
    // A local shadow entry with its own fallback list (the global one is empty).
    click($('[data-test=ar-profile-create]'))
    await waitFor(() => !!$('[data-test=ar-profile-form]'))
    setInput($('[data-test=ar-form-id]') as HTMLInputElement, 'coding')
    click($('[data-test=ar-form-launch-shadow]'))
    await flushPromises()
    await addFallback('ar-fallback', 'GPT-4o · openai')
    click($('[data-test=ar-form-submit]'))
    await waitFor(() => profileNames().includes('auto:coding'))
    expect(($('[data-test=ar-save]') as HTMLButtonElement).disabled).toBe(false)
    expect(text('[data-test=ar-shadow-fallback]')).toContain('gpt-4o')

    // The card shows the focused entry's own list; focusing the builtin auto entry shows the empty global one.
    click($$('[data-test=ar-profile-row]')[0])
    await flushPromises()
    expect($('[data-test=ar-shadow-card]')).toBeNull()
    click($$('[data-test=ar-profile-row]').find((r) => r.querySelector('[data-test=ar-profile-id]')?.textContent === 'auto:coding')!)
    await flushPromises()
    expect(text('[data-test=ar-shadow-fallback]')).toContain('gpt-4o')
    expect($('[data-test=ar-shadow-fallback-error]')).toBeNull()
  })

  it('moves focus to the remaining first entry after deleting the focused one', async () => {
    await mount()
    const rows = $$('[data-test=ar-profile-row]')
    click(rows[1])
    await flushPromises()
    expect(rows[1].getAttribute('data-focused')).toBe('true')

    click(rows[1].querySelector('[data-test=ar-profile-delete]'))
    await waitFor(() => !!$('[data-test=ar-confirm-delete]'))
    click($('[data-test=ar-confirm-delete]'))
    await waitFor(() => !profileNames().includes('auto:eco'))
    const focused = $$('[data-test=ar-profile-row]').find((r) => r.getAttribute('data-focused') === 'true')!
    expect(focused.querySelector('[data-test=ar-profile-id]')?.textContent).toBe('auto')
  })

  it('defaults focus to the first shadow entry', async () => {
    await mount(async () => {
      const state = await getAutoRouterConfig()
      const cfg = {
        ...state.config,
        profiles: state.config.profiles.map((p) =>
          p.model_name === 'auto:eco' ? { ...p, mode: 'shadow' as const, shadow_fallback_models: ['gpt-4o'] } : p
        )
      }
      await putAutoRouterConfig(cfg, state.version)
    })
    const focused = $$('[data-test=ar-profile-row]').find((r) => r.getAttribute('data-focused') === 'true')!
    expect(focused.querySelector('[data-test=ar-profile-id]')?.textContent).toBe('auto:eco')
    expect($('[data-test=ar-shadow-card]')).not.toBeNull()
  })
})

describe('autoRouterData mock', () => {
  it('exposes the route table the page uses', () => {
    const routes = autoRouterRoutes({
      platform: () => true,
      fail: (status, reason, message) => {
        throw Object.assign(new Error(message), { status, reason })
      },
      reply: (_status, data) => data
    })
    expect(Object.keys(routes).sort()).toEqual([
      'GET /gatex/admin/auto-router/catalog-models',
      'GET /gatex/admin/auto-router/config',
      'GET /gatex/admin/auto-router/shadow-stats',
      'POST /gatex/admin/auto-router/diagnose',
      'POST /gatex/admin/auto-router/dry-run',
      'POST /gatex/admin/auto-router/shadow-stats/reset',
      'POST /gatex/admin/auto-router/test-classifier',
      'PUT /gatex/admin/auto-router/config'
    ])
  })

  it('seeds the same shapes the backend answers', async () => {
    const routes = autoRouterRoutes({
      platform: () => true,
      fail: (status, reason, message) => {
        throw Object.assign(new Error(message), { status, reason })
      },
      reply: (_status, data) => data
    })
    resetAutoRouterData()
    const state = routes['GET /gatex/admin/auto-router/config']({ headers: {} }, undefined) as Record<string, unknown>
    expect(state.source).toBe('db')
    expect(state.version).toBe(2)
    const config = state.config as { profiles: unknown[]; tier_pools: Record<string, string[]> }
    expect(config.profiles).toHaveLength(4)
    expect(config.tier_pools.eco).toEqual(['gpt-4o-mini', 'claude-haiku-4-5'])
    expect(state.classifier_health).toMatchObject({ status: 'healthy' })
    expect(state.sandbox_agent).toBeUndefined()

    const models = (routes['GET /gatex/admin/auto-router/catalog-models']({ headers: {} }, undefined) as {
      models: { code: string; supported_protocols: string[] }[]
    }).models
    expect(models.map((m) => m.code)).toEqual([
      'gpt-4o-mini',
      'gpt-4o',
      'claude-haiku-4-5',
      'claude-sonnet-4-5',
      'claude-opus-4-1'
    ])
    expect(models[0].supported_protocols).toEqual(['chat', 'responses'])
    expect(models[2].supported_protocols).toEqual(['chat', 'messages'])
  })

  it('refuses a stale expected_version with 409 and an invalid profile set with 400', () => {
    const routes = autoRouterRoutes({
      platform: () => true,
      fail: (status, reason, message) => {
        throw Object.assign(new Error(message), { status, reason })
      },
      reply: (_status, data) => data
    })
    resetAutoRouterData()
    const put = routes['PUT /gatex/admin/auto-router/config']
    const state = routes['GET /gatex/admin/auto-router/config']({ headers: {} }, undefined) as { config: Record<string, unknown> }
    expect(() => put({ url: 'PUT /gatex/admin/auto-router/config', headers: {} }, { config: state.config, expected_version: 1 })).toThrowError(/changed in the meantime/)
    const broken = { ...state.config, profiles: (state.config.profiles as { model_name: string }[]).filter((p) => p.model_name !== 'auto') }
    expect(() => put({ headers: {} }, { config: broken, expected_version: 2 })).toThrowError(/builtin auto/)
  })
})
