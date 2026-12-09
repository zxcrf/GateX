/**
 * Mock <-> handler parity for the 模型目录 API: the key sets are the ones TestCatalogOverHTTP
 * (backend/internal/gatex/catalog_integration_test.go) pins on the real handler; keep the two lists equal. Also
 * the behaviour the page leans on: pending_draft, copy on write, a save that changes nothing, access on its own.
 */
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import {
  createCatalogAliases,
  createCatalogModel,
  deleteCatalogAlias,
  deleteCatalogModel,
  delistCatalogModel,
  getCatalogGateway,
  getCatalogModel,
  listCatalogModels,
  listSourceCandidates,
  publishCatalogModel,
  reconcileCatalog,
  setCatalogAccess,
  updateCatalogAlias,
  updateCatalogModel,
  updateCatalogModelQoS,
  type CatalogAliasRow,
  type CatalogDetail,
  type CatalogListItem
} from '../catalog'
import { installMock, resetMockState } from '../mock'
import { failNextMockPublish, mockCatalogAliases } from '../mock/catalogData'
import { useSessionStore } from '@/stores/session'
import { formFromDetail, updateBody } from '@/views/platform/catalog/catalogForm'

const MODEL_KEYS = [
  'access',
  'aliases',
  'capped_cm',
  'code',
  'code_locked',
  'created_at',
  'fallback_models',
  'grant_count',
  'id',
  'last_publish_error',
  'passthrough',
  'pending_action',
  'pending_draft',
  'platform',
  'primary_cm',
  'published_at',
  'qos_mode',
  'qos_override_enabled',
  'row_version',
  'status',
  'updated_at'
]
/** TestCatalogPublishOverHTTP pins the same keys (JSONEq of the first GET /gateway). */
const GATEWAY_KEYS = ['applied_rev', 'available', 'channel_id', 'desired_rev', 'drift', 'group_id', 'last_error', 'last_reconciled_at', 'pending_models']
const DETAIL_KEYS = [...MODEL_KEYS, 'draft', 'published'].sort()
const LIST_KEYS = [...MODEL_KEYS, 'kind', 'version'].sort()
/** TestCatalogAliasesOverHTTP (catalog_alias_integration_test.go) pins the same keys. */
const ALIAS_KEYS = ['alias', 'created_at', 'id', 'kind', 'row_version', 'state', 'target', 'updated_at']
const ALIAS_TARGET_KEYS = ['access', 'code', 'display_name', 'id', 'pending_action', 'platform', 'status']
const VERSION_KEYS = ['billing_mode', 'context_window', 'description', 'display_name', 'frozen', 'id', 'model_type', 'prices', 'sources', 'updated_at', 'vendor', 'version_no']
const SOURCE_KEYS = ['account_id', 'account_name', 'account_platform', 'account_status', 'concurrency', 'enabled', 'fallback_priority', 'health', 'source_role', 'upstream_model']

const keys = (o: object | null | undefined) => Object.keys(o ?? {}).sort()

beforeEach(async () => {
  localStorage.clear()
  setActivePinia(createPinia())
  installMock()
  resetMockState()
  Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: (_n: string, cb: () => unknown) => cb() } })
  const s = useSessionStore()
  await s.login('admin@gatex.dev', 'gatex123')
  await s.selectTeam(s.memberships[0].member_id)
})

describe('catalog mock: the wire shape of the handler', () => {
  it('list item, detail, version and source keys', async () => {
    const page = await listCatalogModels({ page: 1, page_size: 20, kind: 'standard' })
    expect(keys(page)).toEqual(['items', 'page', 'page_size', 'pages', 'total'])
    for (const row of page.items as CatalogListItem[]) {
      expect(keys(row)).toEqual(LIST_KEYS)
      expect(row.kind).toBe('standard')
      if (row.version) expect(keys(row.version)).toEqual(VERSION_KEYS)
      for (const s of row.version?.sources ?? []) expect(keys(s)).toEqual(SOURCE_KEYS)
    }
    const aliases = await listCatalogModels({ page: 1, page_size: 20, kind: 'alias' })
    expect(aliases.items.length).toBeGreaterThan(0)
    for (const row of aliases.items as CatalogAliasRow[]) {
      expect(keys(row)).toEqual(ALIAS_KEYS)
      expect(keys(row.target)).toEqual(ALIAS_TARGET_KEYS)
    }
    const d = await getCatalogModel(2)
    expect(keys(d)).toEqual(DETAIL_KEYS)
    expect(keys(d.draft)).toEqual(VERSION_KEYS)
    expect(keys(d.published)).toEqual(VERSION_KEYS)
    expect(keys(d.draft!.sources[0])).toEqual(SOURCE_KEYS)
  })

  it('gateway keys; reconcile reports what it did', async () => {
    const g = await getCatalogGateway()
    expect(keys(g)).toEqual(GATEWAY_KEYS)
    for (const d of g.drift) expect(keys(d)).toEqual(['detail', 'kind', 'ref'])
    const r = await reconcileCatalog()
    expect(keys(r)).toEqual(['changes', 'delisted', 'published'])
  })

  it('candidates need the platform', async () => {
    await expect(listSourceCandidates('')).rejects.toMatchObject({ status: 400, reason: 'GATEX_MODEL_INVALID', data: { field: 'platform', reason: 'required' } })
    const c = await listSourceCandidates('openai')
    expect(c.length).toBeGreaterThan(0)
    expect(c.every((x) => x.platform === 'openai')).toBe(true)
  })
})

describe('catalog mock: 映射', () => {
  it('the list mixes both kinds; an alias is served while its model is', async () => {
    const all = await listCatalogModels({ page: 1, page_size: 100 })
    const kinds = new Set(all.items.map((r) => r.kind))
    expect(kinds).toEqual(new Set(['standard', 'alias']))
    const byName = Object.fromEntries((all.items.filter((r) => r.kind === 'alias') as CatalogAliasRow[]).map((r) => [r.alias, r]))
    expect(byName['GPT-5']).toMatchObject({ state: 'active', target: { code: 'gpt-5', status: 'published' } })
    expect(byName['Opus-Old'].state).toBe('target_delisted')
    expect(byName['Kimi-Latest'].state).toBe('target_draft')
    // Platform and status are the model's; the search matches the alias or its model's code.
    const anthropic = await listCatalogModels({ page: 1, page_size: 100, kind: 'alias', platform: 'anthropic' })
    expect((anthropic.items as CatalogAliasRow[]).map((r) => r.alias).sort()).toEqual(['Claude-Sonnet', 'Opus-Old'])
    const found = await listCatalogModels({ page: 1, page_size: 100, kind: 'alias', search: 'gpt-5' })
    expect((found.items as CatalogAliasRow[]).map((r) => r.alias).sort()).toEqual(['GPT-5', 'gpt5-legacy'])
    expect((await getCatalogModel(1)).aliases).toEqual(['GPT-5', 'gpt5-legacy'])
  })

  it('names are checked without regard to case, all or none', async () => {
    await expect(createCatalogAliases(1, ['gpt-4O'])).rejects.toMatchObject({ status: 409, reason: 'GATEX_ALIAS_CONFLICT', data: { field: 'aliases', reason: 'taken', alias: 'gpt-4O', conflict_with: 'gpt-4o' } })
    await expect(createCatalogAliases(1, ['gpt-5'])).rejects.toMatchObject({ status: 409, data: { reason: 'own_code' } })
    await expect(createCatalogAliases(2, ['gpt5-LEGACY'])).rejects.toMatchObject({ status: 409, data: { reason: 'taken', conflict_with: 'gpt5-legacy' } })
    await expect(createCatalogAliases(2, ['ok-name', 'qwen3:32b'])).rejects.toMatchObject({ status: 400, reason: 'GATEX_ALIAS_INVALID', data: { reason: 'format', alias: 'qwen3:32b' } })
    await expect(createCatalogAliases(2, ['A', 'a'])).rejects.toMatchObject({ status: 400, data: { reason: 'duplicate' } })
    await expect(createCatalogAliases(999, ['x'])).rejects.toMatchObject({ status: 400, reason: 'GATEX_ALIAS_TARGET_INVALID', data: { field: 'model_id' } })
    expect(mockCatalogAliases()).not.toHaveProperty('ok-name')
    const rows = await createCatalogAliases(2, ['GPT-4o', 'gpt4o-old'])
    expect(rows.map((r) => r.alias)).toEqual(['GPT-4o', 'gpt4o-old'])
    expect(rows[0]).toMatchObject({ kind: 'alias', state: 'active', target: { id: 2, code: 'gpt-4o' } })
    // A code may not take an alias's name.
    await expect(createCatalogModel({ code: 'gpt4o-old', platform: 'openai', display_name: '', vendor: '', model_type: 'chat', context_window: 0, description: '', billing_mode: 'token', prices: {}, sources: [] })).rejects.toMatchObject({
      status: 409,
      reason: 'GATEX_MODEL_CODE_TAKEN',
      data: { conflict_alias: 'gpt4o-old' }
    })
  })

  it('retarget and delete check the row version; deleting a draft deletes its aliases', async () => {
    const [a] = await createCatalogAliases(2, ['legacy-4o'])
    await expect(updateCatalogAlias(a.id, a.row_version + 1, 1)).rejects.toMatchObject({ status: 409, reason: 'GATEX_ALIAS_CHANGED' })
    const moved = await updateCatalogAlias(a.id, a.row_version, 1)
    expect(moved).toMatchObject({ row_version: a.row_version + 1, target: { id: 1, code: 'gpt-5' } })
    await expect(deleteCatalogAlias(a.id, a.row_version)).rejects.toMatchObject({ status: 409 })
    await deleteCatalogAlias(a.id, moved.row_version)
    expect(mockCatalogAliases()).not.toHaveProperty('legacy-4o')

    const kimi = await getCatalogModel(6)
    expect(kimi.aliases).toEqual(['Kimi-Latest'])
    await deleteCatalogModel(6, kimi.row_version)
    expect(mockCatalogAliases()).not.toHaveProperty('Kimi-Latest')
  })
})

describe('catalog mock: drafts', () => {
  const save = (d: CatalogDetail, edit: (f: ReturnType<typeof formFromDetail>) => void = () => {}) => {
    const f = formFromDetail(d)
    edit(f)
    return updateCatalogModel(d.id, updateBody(f, d.row_version))
  }

  it('an edit of a published model is a new draft version; the published one stays', async () => {
    const d = await getCatalogModel(1)
    expect(d.pending_draft).toBe(false)
    expect(d.draft!.id).toBe(d.published!.id)
    const e = await save(d, (f) => (f.display_name = 'GPT-5 (beta)'))
    expect(e.pending_draft).toBe(true)
    expect(e.draft!.id).not.toBe(e.published!.id)
    expect(e.draft!.version_no).toBe(d.published!.version_no + 1)
    expect(e.published!.display_name).toBe('GPT-5')
    expect(e.row_version).toBe(d.row_version + 1)
    // Edited back: the draft is dropped, nothing is pending.
    const back = await save(e, (f) => (f.display_name = 'GPT-5'))
    expect(back.pending_draft).toBe(false)
    expect(back.draft!.id).toBe(back.published!.id)
  })

  it('a save that changes nothing writes nothing', async () => {
    const d = await getCatalogModel(1)
    const same = await save(d)
    expect(same.pending_draft).toBe(false)
    expect(same.row_version).toBe(d.row_version)
    expect(same.updated_at).toBe(d.updated_at)
    const draft = await getCatalogModel(2)
    const again = await save(draft)
    expect(again.row_version).toBe(draft.row_version)
    expect(again.draft!.id).toBe(draft.draft!.id)
  })

  it('access is the model’s: applied at once, no draft', async () => {
    const d = await getCatalogModel(1)
    const a = await setCatalogAccess(1, d.row_version, 'granted')
    expect(a.access).toBe('granted')
    expect(a.pending_draft).toBe(false)
    expect(a.draft!.id).toBe(d.published!.id)
    expect(a.row_version).toBe(d.row_version + 1)
    await expect(setCatalogAccess(1, d.row_version, 'all')).rejects.toMatchObject({ status: 409, reason: 'GATEX_MODEL_CHANGED' })
    // The draft save does not carry it.
    expect(updateBody(formFromDetail(a), a.row_version)).not.toHaveProperty('access')
  })

  it('publish freezes the draft; a failed reconciliation keeps the intent until 重新对账', async () => {
    // A draft without a source cannot be published.
    const kimi = await getCatalogModel(6)
    await expect(publishCatalogModel(6, kimi.row_version)).rejects.toMatchObject({ status: 400, reason: 'GATEX_MODEL_NOT_PUBLISHABLE' })

    const g = await getCatalogModel(5)
    failNextMockPublish('create route gemini-2.5-pro: upstream error')
    const err = await publishCatalogModel(5, g.row_version).catch((e: unknown) => e)
    expect(err).toMatchObject({ status: 502, reason: 'GATEX_MODEL_PUBLISH_FAILED' })
    const kept = (err as { data: { model: CatalogDetail } }).data.model
    expect(kept).toMatchObject({ status: 'draft', pending_action: 'publish', last_publish_error: 'create route gemini-2.5-pro: upstream error' })
    expect(kept.draft!.frozen).toBe(true)
    expect((await getCatalogGateway()).last_error).toBe('create route gemini-2.5-pro: upstream error')

    const r = await reconcileCatalog()
    expect(r.published).toContain(5)
    const done = await getCatalogModel(5)
    expect(done).toMatchObject({ status: 'published', pending_action: '', last_publish_error: '', code_locked: true })
    expect(done.published_at).not.toBeNull()
    const gw = await getCatalogGateway()
    expect(gw.drift).toEqual([])
    expect(gw.last_error).toBe('')

    // Delist, then publish again (relist).
    const off = await delistCatalogModel(5, done.row_version)
    expect(off.status).toBe('delisted')
    const on = await publishCatalogModel(5, off.row_version)
    expect(on.status).toBe('published')
  })

  it('errors name their field or source account', async () => {
    const d = await getCatalogModel(5)
    await expect(save(d, (f) => (f.code = 'gpt-5'))).rejects.toMatchObject({ status: 409, reason: 'GATEX_MODEL_CODE_TAKEN', data: { field: 'code' } })
    await expect(save(d, (f) => f.sources.push({ account_id: 1, upstream_model: 'gpt-4o', enabled: true, source_role: 'primary', fallback_priority: '' }))).rejects.toMatchObject({ reason: 'GATEX_MODEL_PLATFORM_MISMATCH', data: { account_id: 1 } })
    await expect(updateCatalogModel(5, { ...updateBody(formFromDetail(d), d.row_version), prices: { input_price: 1e-6, cache_write_1h_price: 1e-6 } as never })).rejects.toMatchObject({
      status: 400,
      data: { field: 'prices.cache_write_1h_price', reason: 'unknown price' }
    })
  })

  it('updateCatalogModelQoS updates capped_cm / qos_mode / qos_override_enabled and enforces row_version', async () => {
    const before = await getCatalogModel(1)
    const saved = await updateCatalogModelQoS(1, {
      row_version: before.row_version,
      capped_cm: 12,
      qos_mode: 'enforce',
      qos_override_enabled: true
    })
    expect(saved).toMatchObject({
      id: 1,
      capped_cm: 12,
      qos_mode: 'enforce',
      qos_override_enabled: true,
      row_version: before.row_version + 1
    })
    await expect(
      updateCatalogModelQoS(1, { row_version: before.row_version, capped_cm: 8, qos_mode: 'shadow', qos_override_enabled: false })
    ).rejects.toMatchObject({ status: 409, reason: 'GATEX_MODEL_CHANGED' })
  })
})
