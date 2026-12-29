import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockCanonicalizeSettings } from '@/api/mock/canonicalizeData'
import CanonicalizeToolArgsCard from '../CanonicalizeToolArgsCard.vue'
import { $, captureRequests, click, loginAs, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

async function mountCard(setup?: () => void) {
  const { pinia } = await loginAs('admin@gatex.dev')
  if (setup) setup()
  cap = captureRequests()
  mountReal(CanonicalizeToolArgsCard, { global: { plugins: [pinia] } })
  await waitFor(() => !!$('[data-test=canonicalize-modes]') || !!$('[data-test=canonicalize-load-error]'))
  await flushPromises()
}

type Mode = 'off' | 'allowlist' | 'all'
const modeBtn = (m: Mode) => $<HTMLButtonElement>(`[data-test=canonicalize-mode-${m}]`)!
const isChecked = (m: Mode) => modeBtn(m).getAttribute('aria-checked') === 'true'
const saveBtn = () => $<HTMLButtonElement>('[data-test=canonicalize-save]')!
const toasts = (type: string) => useToast().toasts.value.filter((x) => x.type === type).map((x) => x.message)
const puts = () => cap.where('PUT', '/gatex/admin/canonicalize-tool-args')

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('CanonicalizeToolArgsCard (对话重排)', () => {
  it('offers off / allowlist / all; off by default with the key list hidden', async () => {
    await mountCard()
    expect($('[data-test=canonicalize-mode-shadow]')).toBeNull()
    expect(isChecked('off')).toBe(true)
    expect($('[data-test=canonicalize-allowlist-section]')).toBeNull()
    expect(saveBtn().disabled).toBe(true)
  })

  it('allowlist needs at least one key; the keys typed are saved sorted and unique', async () => {
    await mountCard()
    click(modeBtn('allowlist'))
    await flushPromises()
    expect($('[data-test=canonicalize-scoped-empty-warn]')).not.toBeNull()
    expect(saveBtn().disabled).toBe(true)

    setInput($<HTMLInputElement>('[data-test=canonicalize-id-input]'), '0')
    await flushPromises()
    click($('[data-test=canonicalize-add-id]')!)
    await flushPromises()
    expect($('[data-test=canonicalize-chip-0]')).toBeNull()
    expect(cap.where('GET', '/admin/usage/search-api-keys')).toHaveLength(0)

    setInput($<HTMLInputElement>('[data-test=canonicalize-id-input]'), '204, 178 204')
    await flushPromises()
    click($('[data-test=canonicalize-add-id]')!)
    await flushPromises()
    expect($('[data-test=canonicalize-chip-178]')).not.toBeNull()
    expect($('[data-test=canonicalize-chip-204]')).not.toBeNull()

    click($('[data-test=canonicalize-remove-204]')!)
    await flushPromises()
    click(saveBtn())
    await waitFor(() => puts().length === 1)
    await flushPromises()

    expect(puts()[0].body).toEqual({ mode: 'allowlist', api_key_ids: [178] })
    expect(toasts('success')).toEqual(['对话重排配置已保存'])
    expect(saveBtn().disabled).toBe(true)
  })

  it('a name is searched with the platform key search; a picked key is added with its name', async () => {
    await mountCard()
    click(modeBtn('allowlist'))
    await flushPromises()

    setInput($<HTMLInputElement>('[data-test=canonicalize-id-input]'), 'no-such-key-xyz')
    await flushPromises()
    click($('[data-test=canonicalize-add-id]')!)
    await waitFor(() => !!$('[data-test=canonicalize-search-results]'))
    expect($('[data-test=canonicalize-search-empty]')).not.toBeNull()

    setInput($<HTMLInputElement>('[data-test=canonicalize-id-input]'), '生产环境')
    await flushPromises()
    click($('[data-test=canonicalize-add-id]')!)
    await waitFor(() => !!$('[data-test^=canonicalize-search-result-]'))
    const searches = cap.where('GET', '/admin/usage/search-api-keys')
    expect(searches.at(-1)!.params).toMatchObject({ q: '生产环境' })

    const hit = $<HTMLButtonElement>('[data-test^=canonicalize-search-result-]')!
    const id = Number(hit.dataset.test!.replace('canonicalize-search-result-', ''))
    click(hit)
    await flushPromises()
    expect($('[data-test=canonicalize-search-results]')).toBeNull()
    expect($(`[data-test=canonicalize-chip-${id}]`)!.textContent).toContain('生产环境')

    click(saveBtn())
    await waitFor(() => puts().length === 1)
    expect(puts()[0].body).toEqual({ mode: 'allowlist', api_key_ids: [id] })
  })

  it('switches an enabled setting back to off', async () => {
    await mountCard(() => setMockCanonicalizeSettings({ mode: 'all', api_key_ids: [] }))
    expect(isChecked('all')).toBe(true)
    click(modeBtn('off'))
    await flushPromises()
    click(saveBtn())
    await waitFor(() => puts().length === 1)
    expect(puts()[0].body).toEqual({ mode: 'off', api_key_ids: [] })
  })

  it('shows a retry alert when the first read fails and recovers on retry', async () => {
    await mountCard(() => {
      setMockFault({ method: 'GET', path: '/gatex/admin/canonicalize-tool-args', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    expect($('[data-test=canonicalize-load-error]')).not.toBeNull()
    click($('[data-test=canonicalize-load-error] button'))
    await waitFor(() => !!$('[data-test=canonicalize-modes]'))
  })
})
