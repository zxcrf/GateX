/**
 * Mock of the member model grants API (backend/internal/gatex/httpapi/handlers_grants.go, grants/manage.go) under
 * /gatex/team, for team administrators and the platform administrator. The rules that bite: the platform admin may
 * grant every model with access `granted`, a team admin only the ones they hold (转授; a model they do not hold is
 * always 404 GATEX_GRANT_MODEL_NOT_FOUND, held or existing not told apart); granting an open model is 409
 * GATEX_GRANT_MODEL_OPEN; a granter outside the viewer's scope shows as 上级管理员; a failed grant names the member
 * in the error metadata; grants are kept when a model's access turns `all` (grant_count);
 * members are scoped by team path (outside or removed: 404 GATEX_GRANT_MEMBER_NOT_FOUND); a team admin cannot target
 * themselves (403 GATEX_SELF_TARGET); one request grants all or nothing. Models come from the catalog mock, members
 * from the team mock.
 */
import type { GrantableModel, GrantHolder } from '../modelGrants'
import { mockCatalogGrantView, setMockGrantCounter, setMockGrantDropper } from './catalogData'
import { mockGrantMember, mockScopePath, setMockCallableModels, type TeamActor } from './teamData'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface GrantsCtx {
  actor: (config: Req) => TeamActor
  fail: (status: number, reason: string, message: string, metadata?: Record<string, string>) => never
}

interface StoredGrant {
  model_id: number
  member_id: number
  granted_by_member_id: number | null
  created_at: string
}

/** claude-opus-5-5 (model 4, access granted): Alice (研发中心 admin), Bob (平台组), Erin (市场部, disabled). */
function seed(): StoredGrant[] {
  const at = (days: number) => new Date(Date.now() - days * 86400_000).toISOString()
  return [
    { model_id: 4, member_id: 2, granted_by_member_id: 1, created_at: at(5) },
    { model_id: 4, member_id: 4, granted_by_member_id: 2, created_at: at(3) },
    { model_id: 4, member_id: 12, granted_by_member_id: 1, created_at: at(2) }
  ]
}

let grants: StoredGrant[] = seed()

export function resetModelGrantsData(): void {
  grants = seed()
}

setMockGrantCounter((modelId) => grants.filter((g) => g.model_id === modelId).length)
setMockGrantDropper((modelId) => {
  grants = grants.filter((g) => g.model_id !== modelId)
})

/** Test hook: the grants the mock holds. */
export const mockModelGrants = (): StoredGrant[] => grants.map((g) => ({ ...g }))

/** store.CallableModelCodes: the published models open to everybody, and the granted ones the member holds. */
setMockCallableModels((memberId) =>
  mockCatalogGrantView()
    .filter((m) => m.status === 'published' && (m.access === 'all' || grants.some((g) => g.model_id === m.id && g.member_id === memberId)))
    .map((m) => m.code)
)

export function modelGrantRoutes(ctx: GrantsCtx): Record<string, Handler> {
  const fail = ctx.fail
  /** RequireAdmin and the scope (a team path ending in '/'). */
  const admin = (c: Req) => {
    const a = ctx.actor(c)
    if (!a.platform && a.role !== 'team_admin') fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
    return { a, scope: mockScopePath(a) }
  }
  const holds = (modelId: number, memberId: number) => grants.some((g) => g.model_id === modelId && g.member_id === memberId)
  const modelIdOf = (c: Req): number => Number(/\/model-grants\/(\d+)/.exec(String(c.url))?.[1])
  const inScope = (scope: string, memberId: number) => !!mockGrantMember(memberId)?.team_path.startsWith(scope)

  /** grants.checkModel. */
  function checkModel(a: TeamActor, modelId: number, granting: boolean): void {
    const m = mockCatalogGrantView().find((x) => x.id === modelId)
    if (!m) fail(404, 'GATEX_GRANT_MODEL_NOT_FOUND', 'model not found')
    if (!a.platform && !holds(modelId, a.memberId)) fail(404, 'GATEX_GRANT_MODEL_NOT_FOUND', 'model not found')
    if (granting && m!.access !== 'granted') fail(409, 'GATEX_GRANT_MODEL_OPEN', 'the model is open to every member; set its access to granted first')
  }

  /** grants.lockTarget: in scope, not the team admin themselves, not removed (a revoke tolerates removed). */
  function checkTarget(a: TeamActor, scope: string, memberId: number, revoking: boolean): void {
    const meta = { member_id: String(memberId) }
    const m = mockGrantMember(memberId)
    if (!m || !m.team_path.startsWith(scope)) fail(404, 'GATEX_GRANT_MEMBER_NOT_FOUND', 'member not found', meta)
    if (!a.platform && memberId === a.memberId) fail(403, 'GATEX_SELF_TARGET', 'you cannot target yourself', meta)
    if (m!.removed && !revoking) fail(404, 'GATEX_GRANT_MEMBER_NOT_FOUND', 'member not found', meta)
  }

  return {
    'GET /gatex/team/model-grants': (c): { items: GrantableModel[] } => {
      const { a, scope } = admin(c)
      const items = mockCatalogGrantView()
        .filter((m) => m.access === 'granted' && (a.platform || holds(m.id, a.memberId)))
        .sort((x, y) => x.code.localeCompare(y.code))
        .map((m) => ({ id: m.id, code: m.code, display_name: m.display_name, platform: m.platform, status: m.status, holders: grants.filter((g) => g.model_id === m.id && inScope(scope, g.member_id)).length }))
      return { items }
    },
    'GET /gatex/team/model-grants/:id/members': (c): { items: GrantHolder[] } => {
      const { a, scope } = admin(c)
      const modelId = modelIdOf(c)
      checkModel(a, modelId, false)
      const rows = grants
        .filter((g) => g.model_id === modelId && inScope(scope, g.member_id))
        .map((g) => ({ g, m: mockGrantMember(g.member_id)! }))
        .sort((x, y) => (x.m.team_path < y.m.team_path ? -1 : x.m.team_path > y.m.team_path ? 1 : x.m.email.localeCompare(y.m.email)))
      const nameOf = (id: number | null) => {
        const b = id === null ? null : mockGrantMember(id)
        if (!b) return ''
        return b.team_path.startsWith(scope) ? b.display_name || b.email : '上级管理员'
      }
      return {
        items: rows.map(({ g, m }) => ({
          member_id: m.member_id,
          email: m.email,
          display_name: m.display_name,
          team_id: m.team_id,
          team_name: m.team_name,
          member_status: m.status,
          effective: m.effective,
          granted_by_name: nameOf(g.granted_by_member_id),
          created_at: g.created_at
        }))
      }
    },
    'POST /gatex/team/model-grants/:id/members': (c, body) => {
      const { a, scope } = admin(c)
      const modelId = modelIdOf(c)
      const raw = (body ?? {}) as { member_ids?: unknown }
      const ids = Array.isArray(raw.member_ids) ? raw.member_ids : null
      if (!ids || ids.length === 0 || ids.length > 100) fail(400, 'GATEX_INVALID_REQUEST', 'invalid grant request')
      if (ids!.some((id) => !Number.isInteger(id) || (id as number) <= 0) || new Set(ids).size !== ids!.length) fail(400, 'GATEX_INVALID_REQUEST', 'invalid grant request')
      checkModel(a, modelId, true)
      // One transaction: every target is checked before anything is written.
      // Ascending: the server locks the members in this order and stops at the first one it refuses.
      const sorted = [...(ids as number[])].sort((x, y) => x - y)
      for (const id of sorted) checkTarget(a, scope, id, false)
      let added = 0
      for (const id of sorted) {
        if (holds(modelId, id)) continue
        grants.push({ model_id: modelId, member_id: id, granted_by_member_id: a.memberId || null, created_at: new Date().toISOString() })
        added++
      }
      return { added }
    },
    'DELETE /gatex/team/model-grants/:id/members/:id': (c) => {
      const { a, scope } = admin(c)
      const modelId = modelIdOf(c)
      const memberId = Number(/\/members\/(\d+)/.exec(String(c.url))?.[1])
      if (!(memberId > 0)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid grant request')
      checkModel(a, modelId, false)
      checkTarget(a, scope, memberId, true)
      const before = grants.length
      grants = grants.filter((g) => !(g.model_id === modelId && g.member_id === memberId))
      return { removed: grants.length < before }
    }
  }
}
