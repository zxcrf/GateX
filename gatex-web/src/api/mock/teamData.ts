/**
 * Mock of the GateX team API (`/gatex/team/*`, `/gatex/admin/members/:id/mint|deduct`). Shapes, reasons, status
 * codes and rules mirror backend/internal/gatex/httpapi (dto.go, handlers_team.go, errors.go) and
 * teamsvc (actor.go, teams.go, members.go, balance.go, groups.go) and usage/usage.go.
 *
 * Triggers for the awkward outcomes (a team whose CODE contains the word, or a member e-mail):
 *  - `pending`: group / status changes and member creation answer 202 GATEX_PROJECTION_PENDING;
 *  - `failing`: group changes answer 500 GATEX_REVOCATION_OPEN, deletion 500 GATEX_PURGE_INCOMPLETE,
 *    both with a `failed[]` report.
 */
import { GROUPS, keyApps, keysOf, lockedKeys } from './userData'
import { maskKey, NO_LATENCY, rankAnswer, rankQuery, rankShape, type MockRankDirectory, type MockRankRow } from './rankingData'
import { pivotDirectory, rows as requestRows, wall as wallInstant } from './dashboardData'
import { pivotAnswer, pivotCut, pivotQuery, pivotWindow } from './pivotData'
// Circular with rateData.ts and qosData.ts (all only call each other inside route handlers).
import { mockBoundRateKeyIDs, mockBoundRateMemberIDs, mockRatePolicyDetailOfKey, mockRatePolicyDetailOfMember, mockRatePolicyOf } from './rateData'
import { mockGovernanceQoSKeyFilter, mockResolveQoSDetail, mockVIPGatexUserIDs } from './qosData'
import { people, teams as seedTeams } from './seed'
import { QUOTA_PLATFORMS, type MemberLimits, type PlatformQuota } from '../limits'
import type { TeamKey } from '../teamKeys'
import type {
  ActiveKeyBrief,
  ApiKey,
  BatchMemberOutcome,
  BatchResult,
  CreateMemberResult,
  GrantResult,
  GroupBrief,
  HeldBalance,
  LedgerRow,
  MemberKey,
  MemberRole,
  MemberRow,
  MemberStatus,
  MemberView,
  MoveMissingGroup,
  MovePrecheckItem,
  MovePrecheckResult,
  PaginatedResponse,
  PersonInfo,
  RolePolicy,
  RowFailure,
  TeamGroup,
  TeamNode,
  TeamUsageResult,
  TransferRow,
  UsageMetrics,
  UserLatency
} from '../types'

export class MockReply {
  constructor(
    readonly status: number,
    readonly body: Record<string, unknown>
  ) {}
}

export interface TeamActor {
  memberId: number
  nativeId: number
  platform: boolean
  role: MemberRole
  teamId: number
}

export interface TeamCtx {
  actor: (config: Req) => TeamActor
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  pending: (data: unknown) => MockReply
}

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

interface MTeam extends TeamNode {
  deleted: boolean
}
interface MPerson extends PersonInfo {}
interface MMember extends MemberRow {
  /** Soft-deleted after a team purge: no list shows it, its usage is the unlisted bucket. */
  purged?: boolean
}

const NOW = () => new Date().toISOString()
const DAY = 86400000

let teams: MTeam[] = []
let persons: MPerson[] = []
let members: MMember[] = []
let grants: TeamGroup[] = []
let balances = new Map<number, number>()
let ledger: Array<TransferRow & { key?: string; actorNative: number; sig: string }> = []
let seq = { team: 100, person: 100, member: 100, ledger: 1 }

const nativeOf = (memberId: number) => 1000 + memberId

export function resetTeamData(): void {
  const iso = new Date(Date.now() - 30 * DAY).toISOString()
  teams = Object.values(seedTeams).map((t) => ({
    id: t.id,
    code: t.code,
    name: t.name,
    parent_id: t.id === 1 ? null : Number(t.path.split('/').filter(Boolean).slice(-2)[0]),
    kind: t.id === 1 ? 'root' : 'business',
    status: 'active',
    path: t.path,
    depth: t.path.split('/').filter(Boolean).length - 1,
    created_at: iso,
    updated_at: iso,
    deleted: false
  }))
  persons = people.map((p) => ({
    id: p.id,
    email: p.email,
    display_name: p.display_name,
    status: 'active',
    must_change_password: p.must_change_password,
    last_login_at: new Date(Date.now() - p.id * 3600_000).toISOString()
  }))
  members = people.flatMap((p) =>
    p.members.map((m) => ({
      id: m.member_id,
      team_id: m.team_id,
      gatex_user_id: p.id,
      role: m.role,
      status: 'active' as MemberStatus,
      native_user_id: nativeOf(m.member_id),
      created_at: iso,
      updated_at: iso
    }))
  )
  // Extra people who cannot log in: they only fill the lists.
  const extra: Array<[number, string, string, number, MemberRole, MemberStatus]> = [
    [10, 'carol@gatex.dev', 'Carol', 3, 'team_member', 'active'],
    [11, 'dave@gatex.dev', 'Dave', 2, 'team_member', 'active'],
    [12, 'erin@gatex.dev', 'Erin', 4, 'team_member', 'disabled'],
    [13, 'frank@gatex.dev', 'Frank', 3, 'team_member', 'removed'],
    [14, 'gone@gatex.dev', 'Gone', 3, 'team_member', 'removed']
  ]
  for (const [id, email, name, teamId, role, status] of extra) {
    persons.push({ id, email, display_name: name, status: 'active', must_change_password: false })
    members.push({ id: id, team_id: teamId, gatex_user_id: id, role, status, native_user_id: nativeOf(id), created_at: iso, updated_at: iso, purged: id === 14 })
  }
  grants = [
    { team_id: 1, group_id: 1, granted_by_member_id: null, created_at: iso },
    { team_id: 1, group_id: 2, granted_by_member_id: null, created_at: iso },
    { team_id: 1, group_id: 3, granted_by_member_id: null, created_at: iso },
    { team_id: 2, group_id: 1, granted_by_member_id: 1, created_at: iso },
    { team_id: 2, group_id: 2, granted_by_member_id: 1, created_at: iso },
    { team_id: 4, group_id: 1, granted_by_member_id: 1, created_at: iso }
  ]
  balances = new Map([
    [nativeOf(1), 1000],
    [nativeOf(2), 500],
    [nativeOf(3), 200],
    [nativeOf(4), 50],
    [nativeOf(10), 12.5],
    [nativeOf(11), 0]
  ])
  ledger = []
  seq = { team: 100, person: 100, member: 100, ledger: 1 }
  resetLimitsData()
}

/** The people of the mock (gatex_users) for the platform admin routes in adminData.ts. */
export const mockPersons = (): PersonInfo[] => persons

const team = (id: number) => teams.find((t) => t.id === id && !t.deleted)
const liveTeams = () => teams.filter((t) => !t.deleted)
const inScope = (scope: string, path: string) => path.startsWith(scope)
const person = (id: number) => persons.find((p) => p.id === id)!
const memberById = (id: number) => members.find((m) => m.id === id)

/** A live team's name and the ids of its path from the root (the task breakdown rolls teams up by them). */
export function mockTeamOf(id: number): { name: string; path: number[] } | null {
  const t = team(id)
  return t ? { name: t.name, path: t.path.split('/').filter(Boolean).map(Number) } : null
}

/**
 * Who the platform ranking lists: every live member row (live team, not purged), any status, with its keys; and the
 * rows that are not live (purged, or of a deleted team), which name a former member's usage (store.ResolveNativeUsers).
 */
export function rankDirectory(): MockRankDirectory {
  const isLive = (m: (typeof members)[number]) => !m.purged && !!team(m.team_id)
  const live = members.filter(isLive)
  const row = (m: (typeof members)[number]) => {
    const t = teams.find((x) => x.id === m.team_id)!
    const p = persons.find((x) => x.id === m.gatex_user_id)
    return {
      member_id: m.id,
      native_user_id: m.native_user_id,
      gatex_user_id: m.gatex_user_id,
      email: p?.email ?? '',
      display_name: p?.display_name ?? '',
      member_status: m.status,
      member_purged: !!m.purged,
      team_id: t.id,
      team_code: t.code,
      team_name: t.name,
      team_deleted: !!t.deleted
    }
  }
  return {
    members: live.map(row),
    former: members.filter((m) => !isLive(m)).map(row),
    keys: live.flatMap((m) =>
      keysOf(m.id).map((k) => ({
        key_id: k.id,
        user: m.native_user_id,
        key_name: k.name,
        masked_key: maskKey(k.key),
        key_status: k.status,
        key_deleted: false,
        group_id: k.group_id ?? undefined,
        group_name: GROUPS.find((g) => g.id === k.group_id)?.name ?? '',
        key_created_at: k.created_at,
        last_used_at: k.last_used_at
      }))
    )
  }
}

/** Every membership of a person in live teams (any status), by team path: GET /gatex/admin/users/:id/memberships. */
export const mockMembershipsOf = (personId: number): MemberView[] =>
  members
    .filter((m) => m.gatex_user_id === personId && team(m.team_id))
    .sort((a, b) => (team(a.team_id)!.path < team(b.team_id)!.path ? -1 : team(a.team_id)!.path > team(b.team_id)!.path ? 1 : a.id - b.id))
    .map(view)

function chainActive(t: MTeam): boolean {
  return t.path
    .split('/')
    .filter(Boolean)
    .every((id) => team(Number(id))?.status === 'active')
}

function view(m: MMember): MemberView {
  const t = team(m.team_id) ?? teams.find((x) => x.id === m.team_id)!
  const p = person(m.gatex_user_id)
  const eff = m.status !== 'active' ? m.status : chainActive(t) && p.status === 'active' ? 'active' : 'disabled'
  const { deleted: _d, ...tn } = t
  void _d
  const l = rowLimits(m.native_user_id)
  // dto.go: display_status is `removed` for a removed membership, else the effective status.
  return { ...m, person: p, team: tn, effective_status: eff, display_status: m.status === 'removed' ? 'removed' : eff, balance: balances.get(m.native_user_id) ?? 0, concurrency: l.concurrency, rpm_limit: l.rpm }
}

const isPlatformRow = (m: MMember) => m.team_id === 1 && m.role === 'team_admin'

/* ---- keys, limits, held balance (F-wave-4) ---- */

/** dto.go keyDTO: the key masked, with the membership that owns it. */
function keyView(k: ApiKey, m: MMember): TeamKey {
  const t = teams.find((x) => x.id === m.team_id)!
  const p = person(m.gatex_user_id)
  return {
    id: k.id,
    name: k.name,
    masked_key: `${k.key.slice(0, 7)}…${k.key.slice(-4)}`,
    group_id: k.group_id,
    group_name: GROUPS.find((g) => g.id === k.group_id)?.name ?? '',
    status: k.status,
    admin_locked: lockedKeys.has(k.id),
    app_name: keyApps.get(k.id) ?? '',
    last_used_at: k.last_used_at,
    created_at: k.created_at,
    updated_at: k.updated_at,
    expires_at: k.expires_at,
    quota: k.quota,
    quota_used: k.quota_used,
    ip_whitelist: k.ip_whitelist ?? [],
    ip_blacklist: k.ip_blacklist ?? [],
    rate_limit_5h: k.rate_limit_5h,
    rate_limit_1d: k.rate_limit_1d,
    rate_limit_7d: k.rate_limit_7d,
    usage_5h: k.usage_5h,
    usage_1d: k.usage_1d,
    usage_7d: k.usage_7d,
    window_5h_start: k.window_5h_start ?? null,
    window_1d_start: k.window_1d_start ?? null,
    window_7d_start: k.window_7d_start ?? null,
    reset_5h_at: null,
    reset_1d_at: null,
    reset_7d_at: null,
    member_id: m.id,
    member_email: p.email,
    member_display_name: p.display_name,
    member_status: m.status,
    team_id: t.id,
    team_code: t.code,
    team_name: t.name
  }
}

type MockQuota = Omit<PlatformQuota, 'daily_window_resets_at' | 'weekly_window_resets_at' | 'monthly_window_resets_at'>
const QUOTA_PLATFORM_IDS = QUOTA_PLATFORMS.map((p) => p.id)
/** native user id -> concurrency / rpm (default 5 / unlimited). */
let rowLimitsStore = new Map<number, { concurrency: number; rpm: number }>()
let quotas = new Map<number, MockQuota[]>()
/** member id -> frozen balance (an upstream hold that has not settled). */
let frozen = new Map<number, number>()
/** Removed members whose purge did not finish (the leftovers list shows them with `claimed`). */
let claimed = new Set<number>()

function rowLimits(nativeId: number): { concurrency: number; rpm: number } {
  let l = rowLimitsStore.get(nativeId)
  if (!l) rowLimitsStore.set(nativeId, (l = { concurrency: 5, rpm: 0 }))
  return l
}

function limitsView(m: MMember): MemberLimits {
  const l = rowLimits(m.native_user_id)
  const at = new Date(Date.now() + 6 * 3600_000).toISOString()
  return {
    ...view(m),
    concurrency: l.concurrency,
    rpm_limit: l.rpm,
    platform_quotas: (quotas.get(m.native_user_id) ?? []).map((x) => ({ ...x, daily_window_resets_at: at, weekly_window_resets_at: at, monthly_window_resets_at: at })),
    limits_version: versionOf(m.native_user_id)
  }
}

/**
 * limits_version as the server makes it (teamsvc limitsVersion): 16 lowercase hex characters derived from the
 * LIMITS themselves (concurrency, rpm_limit, the three limits of each platform), not from the usage. So a
 * usage reset does not move it, and neither does a save that changes nothing. Opaque to the client.
 */
const hash32 = (text: string, seed: number): string => {
  let h = seed >>> 0
  for (let i = 0; i < text.length; i++) h = Math.imul(h ^ text.charCodeAt(i), 16777619) >>> 0
  return h.toString(16).padStart(8, '0')
}
const versionOf = (nativeId: number): string => {
  const l = rowLimits(nativeId)
  const set = [...(quotas.get(nativeId) ?? [])].sort((a, b) => a.platform.localeCompare(b.platform)).map((x) => [x.platform, x.daily_limit_usd, x.weekly_limit_usd, x.monthly_limit_usd])
  const text = JSON.stringify([l.concurrency, l.rpm, set])
  return hash32(text, 2166136261) + hash32(text, 40503)
}
/** Test hook: the limits_version a read of this member would carry right now. */
export const mockLimitsVersion = (memberId: number): string => versionOf(nativeOf(memberId))

/**
 * Test hook: another administrator changes a member's limits behind the page's back (the version moves with
 * the limits). `quotas` replaces the member's set as a PATCH would.
 */
export function mockOtherAdminSetsLimits(memberId: number, change: { concurrency?: number; rpm?: number; quotas?: MockQuota[] }): void {
  const nativeId = nativeOf(memberId)
  const cur = rowLimits(nativeId)
  if (change.concurrency !== undefined) cur.concurrency = change.concurrency
  if (change.rpm !== undefined) cur.rpm = change.rpm
  if (change.quotas) quotas.set(nativeId, change.quotas)
}

const heldOf = (m: MMember): HeldBalance => ({ member_id: m.id, native_user_id: m.native_user_id, team_id: m.team_id, team_code: teams.find((x) => x.id === m.team_id)?.code ?? '', balance: balances.get(m.native_user_id) ?? 0, frozen: frozen.get(m.id) ?? 0 })

function resetLimitsData(): void {
  rowLimitsStore = new Map([[nativeOf(4), { concurrency: 3, rpm: 60 }]])
  // bob (member 4): two platforms, so replacing the set is observable.
  quotas = new Map([
    [
      nativeOf(4),
      [
        { platform: 'anthropic', daily_limit_usd: 10, weekly_limit_usd: null, monthly_limit_usd: 100, daily_usage_usd: 2.5, weekly_usage_usd: 0, monthly_usage_usd: 40 },
        { platform: 'openai', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 50, daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: 5.25 }
      ]
    ]
  ])
  frozen = new Map()
  claimed = new Set()
}
// The first fill, here because every piece of state above must be declared before it runs.
resetTeamData()

/** Test hooks: the balance / frozen hold of a member's upstream row. */
/** A person who lost their last team: disabled with the reason no_team. */
export function mockSeedNoTeamPerson(email: string): void {
  persons.push({ id: seq.person++, email, display_name: '', status: 'disabled', disabled_reason: 'no_team', must_change_password: true })
}

export function setMockBalance(memberId: number, amount: number): void {
  balances.set(nativeOf(memberId), amount)
}
export function setMockFrozen(memberId: number, amount: number): void {
  frozen.set(memberId, amount)
}
/** Test hook: a ledger row between two members (by member id; null for none), as if its actor had made it. */
export function mockSeedTransfer(row: { from: number | null; to: number | null; actorMemberId: number; amount?: number; kind?: string }): void {
  ledger.push({
    id: seq.ledger++,
    kind: row.kind ?? 'transfer',
    amount: row.amount ?? 5,
    notes: '',
    created_at: NOW(),
    actor_member_id: row.actorMemberId,
    from: row.from === null ? null : nativeOf(row.from),
    to: row.to === null ? null : nativeOf(row.to),
    actor_external: false,
    from_external: false,
    to_external: false,
    actorNative: nativeOf(row.actorMemberId),
    sig: `seed|${seq.ledger}`
  })
}
/** Test hook: a team holds a group (any group id: the real server also accepts a subscription group, where it means nothing). */
export function mockGrantTeamGroup(teamId: number, groupId: number): void {
  grants.push({ team_id: teamId, group_id: groupId, granted_by_member_id: null, created_at: NOW() })
}
/** Test hook: the member row is claimed for a purge that did not finish. */
export function setMockClaimed(memberId: number): void {
  claimed.add(memberId)
}
/** The frozen hold of a member's upstream row (upstream `GET /auth/me` reports it as `frozen_balance`). */
export const frozenOfMember = (memberId: number): number => frozen.get(memberId) ?? 0

function paginate<T>(rows: T[], q: Record<string, string>): PaginatedResponse<T> {
  const num = (v: string | undefined) => (v !== undefined && /^\d+$/.test(v) ? Number(v) : NaN)
  const page = num(q.page) > 0 ? num(q.page) : 1
  const size = num(q.page_size) > 0 ? Math.min(num(q.page_size), 100) : 20
  return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
}

/** The instant a `YYYY-MM-DD` day begins in an IANA time zone (UTC when the zone is missing or unknown). */
function startOfDay(day: string, timeZone: string | undefined): number {
  const utc = Date.parse(`${day}T00:00:00Z`)
  if (!timeZone) return utc
  try {
    const offsetAt = (at: number): number => {
      const parts = Object.fromEntries(
        new Intl.DateTimeFormat('en-US', { timeZone, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' })
          .formatToParts(new Date(at))
          .map((x) => [x.type, x.value])
      )
      return Date.UTC(+parts.year, +parts.month - 1, +parts.day, +parts.hour, +parts.minute, +parts.second) - at
    }
    // Two passes settle zones whose offset changes between the guess and the answer.
    const first = utc - offsetAt(utc)
    return utc - offsetAt(first)
  } catch {
    return utc
  }
}

const q = (c: Req) => (c.params ?? {}) as Record<string, string>
const idOf = (c: Req, after: string): number => {
  const m = new RegExp(`/${after}/(\\d+)`).exec(String(c.url))
  return Number(m?.[1])
}

const CODE = /^[a-z][a-z0-9_-]{1,63}$/

function failedRows(teamId: number, exposed: boolean): RowFailure[] {
  return members
    .filter((m) => m.team_id === teamId && m.status !== 'removed')
    .slice(0, 2)
    .map((m) => ({
      member_id: m.id,
      native_user_id: m.native_user_id,
      reason: exposed ? 'REVOCATION_NOT_CONTAINED' : 'PROJECTION_FAILED',
      disabled: !exposed,
      exposed
    }))
}

/** Deterministic usage per member row. Carol has requests but no billed rows (cost 0). */
function metricsOf(memberId: number): UsageMetrics & { cost: number } {
  const n = (memberId * 37) % 11 + 1
  const requests = n * 120
  const input = requests * 400
  const output = requests * 120
  const cc = memberId % 3 === 0 ? requests * 10 : 0
  const cr = requests * 30
  return {
    requests,
    input_tokens: input,
    output_tokens: output,
    cache_creation_tokens: cc,
    cache_read_tokens: cr,
    total_tokens: input + output + cc + cr,
    cost: memberId === 10 ? 0 : +(requests * 0.0123).toFixed(4)
  }
}
const zero = (): UsageMetrics => ({ requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0 })
const addM = (a: UsageMetrics, b: UsageMetrics): UsageMetrics => ({
  requests: a.requests + b.requests,
  input_tokens: a.input_tokens + b.input_tokens,
  output_tokens: a.output_tokens + b.output_tokens,
  cache_creation_tokens: a.cache_creation_tokens + b.cache_creation_tokens,
  cache_read_tokens: a.cache_read_tokens + b.cache_read_tokens,
  total_tokens: a.total_tokens + b.total_tokens
})
const pickMetrics = (m: UsageMetrics): UsageMetrics => ({
  requests: m.requests,
  input_tokens: m.input_tokens,
  output_tokens: m.output_tokens,
  cache_creation_tokens: m.cache_creation_tokens,
  cache_read_tokens: m.cache_read_tokens,
  total_tokens: m.total_tokens
})

export function teamRoutes(ctx: TeamCtx): Record<string, Handler> {
  const fail: TeamCtx['fail'] = ctx.fail

  /** RequireTeamAdmin + scope: members of the team role never reach the handlers. */
  const admin = (c: Req) => {
    const a = ctx.actor(c)
    if (!a.platform && a.role !== 'team_admin') fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
    const own = team(a.teamId)!
    return { a, scope: a.platform ? '/1/' : own.path, own }
  }
  const scopedTeam = (c: Req, id: number) => {
    const { a, scope } = admin(c)
    const t = team(id)
    if (!t || !inScope(scope, t.path)) fail(404, 'GATEX_NOT_FOUND', 'not found')
    return { a, scope, t }
  }
  const scopedMember = (c: Req, id: number) => {
    const { a, scope } = admin(c)
    const m = memberById(id)
    const t = m && team(m.team_id)
    if (!m || !t || !inScope(scope, t.path) || (!a.platform && isUpstreamAdmin(m))) fail(404, 'GATEX_NOT_FOUND', 'not found')
    return { a, m }
  }
  const target = (c: Req, id: number) => {
    const r = scopedMember(c, id)
    if (r.a.memberId === r.m.id && !r.a.platform) fail(403, 'GATEX_SELF_TARGET', 'you cannot target yourself')
    return r
  }
  const isUpstreamAdmin = (m: MMember) => people.some((p) => p.upstream_role === 'admin' && p.members.some((x) => x.member_id === m.id))
  const holder = (m: MMember) => isUpstreamAdmin(m) && isPlatformRow(m)

  const toTeam = (t: MTeam): TeamNode => {
    const { deleted: _d, ...rest } = t
    void _d
    return rest
  }

  const range = (c: Req) => {
    const p = q(c)
    const day = (s: string) => (/^\d{4}-\d{2}-\d{2}$/.test(s) ? Date.parse(`${s}T00:00:00Z`) : /^\d{4}-\d{2}-\d{2}T/.test(s) ? Date.parse(s) : NaN)
    if (!p.start && !p.end) return { start: Date.now() - 30 * DAY, end: Date.now() }
    if (!p.start || !p.end) fail(400, 'GATEX_INVALID_REQUEST', 'start and end go together')
    const start = day(p.start)
    let end = day(p.end)
    if (Number.isNaN(start)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid start')
    if (Number.isNaN(end)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid end')
    if (/^\d{4}-\d{2}-\d{2}$/.test(p.end)) end += DAY
    if (end <= start) fail(400, 'GATEX_INVALID_RANGE', 'end must be after start')
    if (end - start > 93 * DAY) fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
    return { start, end }
  }

  /**
   * from / to are NATIVE user ids (teamsvc/balance.go TransferView). An id outside the viewer's scope (or not a
   * GateX member at all) is masked: null plus the matching *_external flag.
   */
  const transferRows = (rows: typeof ledger, c: Req, a: TeamActor, scopePath: string) => {
    const p = q(c)
    let out = rows
    if (p.from) out = out.filter((r) => Date.parse(r.created_at) >= Date.parse(p.from))
    if (p.to) out = out.filter((r) => Date.parse(r.created_at) < Date.parse(p.to) + (/^\d{4}-\d{2}-\d{2}$/.test(p.to) ? DAY : 0))
    const visible = (nid: number | null): boolean => {
      if (nid === null) return true
      const m = memberOfNative(nid)
      if (!m) return false
      return a.platform || inScope(scopePath, team(m.team_id)?.path ?? '')
    }
    const mask = out
      .slice()
      .sort((x, y) => y.id - x.id)
      .map(({ key: _k, actorNative: _a, sig: _s, ...r }) => {
        void _k
        void _a
        void _s
        return {
          ...r,
          from: r.from !== null && visible(r.from) ? r.from : null,
          to: r.to !== null && visible(r.to) ? r.to : null,
          from_external: r.from !== null && !visible(r.from),
          to_external: !visible(r.to)
        }
      })
    return paginate(mask, p)
  }

  const memberOfNative = (nid: number) => members.find((m) => m.native_user_id === nid)

  /** The `kind`, `start` and `end` filters of the own and the platform ledgers (ledgerFilter in handlers_team.go). */
  const ledgerWindow = (rows: typeof ledger, c: Req): typeof ledger => {
    const p = q(c)
    if (p.kind && !['transfer', 'reclaim', 'mint', 'deduct'].includes(p.kind)) fail(400, 'GATEX_INVALID_INPUT', 'kind must be transfer, reclaim, mint or deduct')
    // A date without a time is a day of the request's own time zone (`timezone`, which http.ts adds to every GET).
    const bound = (s: string, name: string) => {
      const t = /^\d{4}-\d{2}-\d{2}$/.test(s) ? startOfDay(s, p.timezone) : Date.parse(s)
      if (Number.isNaN(t)) fail(400, 'GATEX_INVALID_REQUEST', `invalid ${name}`)
      return t
    }
    let out = p.kind ? rows.filter((r) => r.kind === p.kind) : rows
    if (p.start) out = out.filter((r) => Date.parse(r.created_at) >= bound(p.start, 'start'))
    if (p.end) out = out.filter((r) => Date.parse(r.created_at) < bound(p.end, 'end') + (/^\d{4}-\d{2}-\d{2}$/.test(p.end) ? DAY : 0))
    return out
  }

  /**
   * transfer / reclaim move money between the actor and the member; mint creates it on the member (no `from`),
   * deduct takes it off the member (no `to`: the money leaves, teamsvc/balance.go Deduct). Mint and deduct are
   * for platform administrators and need a live member (teamsvc requireLive: an active membership in a live team).
   */
  function movement(c: Req, body: Record<string, unknown>, kind: 'transfer' | 'reclaim' | 'mint' | 'deduct', memberId: number): LedgerRow {
    const platformOnly = kind === 'mint' || kind === 'deduct'
    const { a, m } = platformOnly ? { a: ctx.actor(c), m: memberById(memberId) } : target(c, memberId)
    if (!m || (platformOnly && (m.purged || !team(m.team_id)))) fail(404, 'GATEX_NOT_FOUND', 'not found')
    const amount = body.amount
    if (typeof amount !== 'number' || !(amount > 0) || amount > 1e9) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: amount')
    if (Math.abs(Math.round(amount * 1e8) - amount * 1e8) > 1e-3) fail(400, 'GATEX_INVALID_AMOUNT', 'invalid amount')
    const notes = String(body.notes ?? '').trim()
    if (notes.length > 500) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: notes')
    const hdr = (c.headers as { get?: (n: string) => unknown; [k: string]: unknown })
    const key = String((typeof hdr.get === 'function' ? hdr.get('Idempotency-Key') : undefined) ?? hdr['Idempotency-Key'] ?? '').trim()
    const from = kind === 'reclaim' || kind === 'deduct' ? m.native_user_id : kind === 'mint' ? null : a.nativeId
    const to = kind === 'reclaim' ? a.nativeId : kind === 'deduct' ? null : m.native_user_id
    const sig = `${kind}|${from}|${to}|${amount}|${notes}`
    if (key) {
      const prior = ledger.find((r) => r.key === key && r.actorNative === a.nativeId)
      if (prior) {
        if (prior.sig !== sig) fail(409, 'GATEX_IDEMPOTENCY_CONFLICT', 'the idempotency key was used with different parameters')
        return ledgerRow(prior, a.nativeId)
      }
    }
    if (platformOnly) {
      if (m.status !== 'active') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
    } else {
      if (a.nativeId === m.native_user_id) fail(403, 'GATEX_SELF_TARGET', 'you cannot target yourself')
      if (m.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
    }
    const bal = (id: number | null) => (id === null ? Infinity : balances.get(id) ?? 0)
    if (kind === 'deduct' && bal(from) < amount) fail(409, 'GATEX_MEMBER_BALANCE_INSUFFICIENT', "the member's balance is lower than the deduction")
    if (from !== null && bal(from) < amount) fail(409, 'GATEX_INSUFFICIENT_BALANCE', 'insufficient balance')
    if (to !== null && bal(to) < 0 && bal(to) + amount < 0) fail(409, 'GATEX_RECIPIENT_BALANCE_NEGATIVE', "the recipient's balance would remain negative")
    if (from !== null) balances.set(from, +(bal(from) - amount).toFixed(8))
    if (to !== null) balances.set(to, +(bal(to) + amount).toFixed(8))
    const row = {
      id: seq.ledger++,
      kind,
      amount,
      notes,
      created_at: NOW(),
      actor_member_id: a.memberId || null,
      from,
      to,
      actor_external: false,
      from_external: false,
      to_external: false,
      key: key || undefined,
      actorNative: a.nativeId,
      sig
    }
    ledger.push(row)
    return ledgerRow(row, a.nativeId)
  }
  const ledgerRow = (r: (typeof ledger)[number], actorNative: number): LedgerRow => ({
    id: r.id,
    kind: r.kind,
    amount: r.amount,
    notes: r.notes,
    created_at: r.created_at,
    actor_member_id: r.actor_member_id,
    from_native_user_id: r.from,
    to_native_user_id: r.to,
    actor_native_user_id: actorNative
  })

  const routes: Record<string, Handler> = {
    'GET /gatex/team/teams': (c) => {
      const { a, scope } = admin(c)
      return liveTeams()
        .filter((t) => inScope(scope, t.path))
        .sort((x, y) => x.depth - y.depth || x.id - y.id)
        .map((t) => ({ ...toTeam(t), member_count: members.filter((m) => m.team_id === t.id && m.status !== 'removed' && !m.purged && (a.platform || !isUpstreamAdmin(m))).length }))
    },
    'POST /gatex/team/teams': (c, raw) => {
      const body = (raw ?? {}) as { parent_id?: number; code?: string; name?: string }
      const { t: parent } = scopedTeam(c, Number(body.parent_id))
      const code = String(body.code ?? '').trim()
      const name = String(body.name ?? '').trim()
      if (!code || code.length > 64 || !name || name.length > 100) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request')
      if (code === 'root') fail(400, 'GATEX_RESERVED_TEAM_CODE', 'this team code is reserved')
      if (!CODE.test(code)) fail(400, 'GATEX_INVALID_TEAM_CODE', 'invalid team code')
      if (parent.depth + 1 > 8) fail(400, 'GATEX_DEPTH_EXCEEDED', 'team depth exceeds the maximum')
      if (parent.status !== 'active') fail(409, 'GATEX_TEAM_DISABLED', 'the team is disabled')
      if (liveTeams().some((t) => t.code === code)) fail(409, 'GATEX_CONFLICT', 'conflict')
      const id = seq.team++
      const created: MTeam = {
        id, code, name, parent_id: parent.id, kind: 'business', status: 'active', path: `${parent.path}${id}/`, depth: parent.depth + 1,
        created_at: NOW(), updated_at: NOW(), deleted: false
      }
      teams.push(created)
      return toTeam(created)
    },
    'GET /gatex/team/teams/:id': (c) => toTeam(scopedTeam(c, idOf(c, 'teams')).t),
    'PATCH /gatex/team/teams/:id': (c, raw) => {
      const body = (raw ?? {}) as { name?: string; status?: string }
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      if ((body.name === undefined) === (body.status === undefined)) fail(400, 'GATEX_INVALID_REQUEST', 'provide exactly one of name or status')
      if (body.name !== undefined) {
        const name = body.name.trim()
        if (!name || name.length > 100) fail(400, 'GATEX_INVALID_NAME', 'invalid name')
        t.name = name
        t.updated_at = NOW()
        return toTeam(t)
      }
      if (body.status !== 'active' && body.status !== 'disabled') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: status')
      if (a.teamId === t.id && !a.platform) fail(403, 'GATEX_OWN_TEAM', 'you cannot target your own team')
      if (t.kind === 'root') fail(403, 'GATEX_ROOT_IMMUTABLE', 'operation not allowed on the root team')
      t.status = body.status
      t.updated_at = NOW()
      // handlers_team.go: a 202 GATEX_PROJECTION_PENDING carries no data (`{}`), a 200 the team.
      return t.code.includes('pending') ? ctx.pending({}) : { ...toTeam(t) }
    },
    'POST /gatex/team/teams/:id/move': (c, raw) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const { t: parent } = scopedTeam(c, Number((raw as { new_parent_id?: number })?.new_parent_id))
      if (t.kind === 'root') fail(403, 'GATEX_ROOT_IMMUTABLE', 'operation not allowed on the root team')
      if (parent.path.startsWith(t.path)) fail(400, 'GATEX_CYCLE', 'a team cannot be moved under itself or its descendant')
      const subtree = liveTeams().filter((x) => x.path.startsWith(t.path))
      const height = Math.max(...subtree.map((x) => x.depth)) - t.depth
      if (parent.depth + 1 + height > 8) fail(400, 'GATEX_DEPTH_EXCEEDED', 'team depth exceeds the maximum')
      const oldPath = t.path
      const newPath = `${parent.path}${t.id}/`
      for (const x of teams.filter((y) => y.path.startsWith(oldPath))) {
        x.path = newPath + x.path.slice(oldPath.length)
        x.depth = x.path.split('/').filter(Boolean).length - 1
        x.updated_at = NOW()
      }
      t.parent_id = parent.id
      return {}
    },
    'DELETE /gatex/team/teams/:id': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      if (t.kind === 'root') fail(403, 'GATEX_ROOT_IMMUTABLE', 'operation not allowed on the root team')
      if (members.some((m) => m.team_id === t.id && m.status !== 'removed')) fail(409, 'GATEX_HAS_MEMBERS', 'the team has members')
      if (liveTeams().some((x) => x.parent_id === t.id)) fail(409, 'GATEX_HAS_CHILDREN', 'the team has child teams')
      // Removed members whose upstream row still holds (or owes) balance block the deletion.
      const held = members.filter((m) => m.team_id === t.id && !m.purged && (balances.get(m.native_user_id) ?? 0) !== 0).map(heldOf)
      if (held.length > 0) fail(409, 'GATEX_TEAM_HAS_BALANCE', 'a member of the team still holds balance; reclaim it first', { held })
      const purged = members.filter((m) => m.team_id === t.id).map((m) => m.id)
      if (t.code.includes('failing')) {
        const report = { purged: [], failed: purged.slice(0, 1).map((id) => ({ member_id: id, native_user_id: nativeOf(id), reason: 'PROJECTION_FAILED', disabled: false, exposed: false })) }
        fail(500, 'GATEX_PURGE_INCOMPLETE', 'the team purge is incomplete; run it again or reconcile', report)
      }
      t.deleted = true
      return { purged, failed: [] }
    },
    'GET /gatex/team/teams/:id/counts': (c) => {
      const { t } = scopedTeam(c, idOf(c, 'teams'))
      const sub = ['1', 'true'].includes(String(q(c).subtree))
      const rows = members.filter((m) => {
        const mt = team(m.team_id)
        return !m.purged && mt && (sub ? mt.path.startsWith(t.path) : mt.id === t.id)
      })
      const out: Record<string, number> = {}
      for (const m of rows) out[m.status] = (out[m.status] ?? 0) + 1
      return out
    },
    'GET /gatex/team/teams/:id/groups': (c) => {
      const { t } = scopedTeam(c, idOf(c, 'teams'))
      return grants.filter((g) => g.team_id === t.id)
    },
    'PUT /gatex/team/teams/:id/groups': (c, raw) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const ids = (raw as { group_ids?: unknown })?.group_ids
      if (!Array.isArray(ids) || ids.length > 1000 || ids.some((x) => !Number.isInteger(x) || x <= 0)) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: group_ids')
      const want = [...new Set(ids as number[])].sort((x, y) => x - y)
      // teamsvc SetTeamGroups checks the escalation first; the store rejects unknown ids afterwards.
      if (!a.platform) {
        const held = new Set(grants.filter((g) => g.team_id === a.teamId).map((g) => g.group_id))
        if (want.some((id) => !held.has(id))) fail(403, 'GATEX_ESCALATION', "groups exceed your own team's grants")
      }
      if (want.some((id) => !GROUPS.some((g) => g.id === id))) fail(400, 'GATEX_INVALID_GROUPS', 'some groups do not exist or are deleted')
      const old = grants.filter((g) => g.team_id === t.id).map((g) => g.group_id)
      const result: GrantResult = {
        granted: want.filter((id) => !old.includes(id)),
        revoked: old.filter((id) => !want.includes(id)),
        members_synced: members.filter((m) => m.team_id === t.id && m.status !== 'removed').length,
        failed: []
      }
      if (t.code.includes('failing')) {
        result.failed = failedRows(t.id, true)
        fail(500, 'GATEX_REVOCATION_OPEN', 'a revoked grant is still active on some rows; see the report', result)
      }
      grants = grants.filter((g) => g.team_id !== t.id).concat(want.map((group_id) => ({ team_id: t.id, group_id, granted_by_member_id: a.memberId || null, created_at: NOW() })))
      return t.code.includes('pending') ? ctx.pending(result) : result
    },
    'GET /gatex/team/teams/:id/members': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const p = q(c)
      const sub = ['1', 'true'].includes(String(p.subtree))
      if (p.status && !['all', 'active', 'disabled', 'removed'].includes(p.status)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid status')
      // handlers_team.go: `q` (trimmed, at most 100 characters) and `role` are validated, then applied server side.
      const query = String(p.q ?? '').trim()
      if ([...query].length > 100) fail(400, 'GATEX_INVALID_REQUEST', 'invalid q')
      if (p.role && p.role !== 'team_admin' && p.role !== 'team_member') fail(400, 'GATEX_INVALID_REQUEST', 'invalid role')
      const needle = query.toLowerCase()
      let rows = members.filter((m) => {
        const mt = team(m.team_id)
        if (!mt || !(sub ? mt.path.startsWith(t.path) : mt.id === t.id)) return false
        if (m.purged || (!a.platform && isUpstreamAdmin(m))) return false
        if (p.role && m.role !== p.role) return false
        if (needle) {
          const who = person(m.gatex_user_id)
          if (!who.email.toLowerCase().includes(needle) && !who.display_name.toLowerCase().includes(needle)) return false
        }
        return p.status === 'all' ? true : p.status ? m.status === p.status : m.status !== 'removed'
      })
      rows = rows.sort((x, y) => x.id - y.id)
      return paginate(rows.map(view), p)
    },
    'POST /gatex/team/teams/:id/members': (c, raw) => {
      const body = (raw ?? {}) as { email?: string; display_name?: string; role?: string }
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const role = (body.role || 'team_member') as MemberRole
      if (role !== 'team_admin' && role !== 'team_member') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: role')
      if (t.kind === 'root' && role === 'team_admin' && !a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const email = String(body.email ?? '').trim().toLowerCase()
      if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) fail(400, 'GATEX_INVALID_EMAIL', 'invalid email')
      if (t.status !== 'active') fail(409, 'GATEX_TEAM_DISABLED', 'the team is disabled')
      let p = persons.find((x) => x.email === email)
      let created: MMember
      let res: CreateMemberResult
      const make = (personId: number): MMember => {
        const id = seq.member++
        const m: MMember = { id, team_id: t.id, gatex_user_id: personId, role, status: 'active', native_user_id: nativeOf(id), created_at: NOW(), updated_at: NOW() }
        members.push(m)
        balances.set(m.native_user_id, 0)
        return m
      }
      if (p) {
        const existing = members.find((m) => m.team_id === t.id && m.gatex_user_id === p!.id)
        if (existing && existing.status !== 'removed') fail(409, 'GATEX_CANNOT_ADD_PERSON', 'this person cannot be added to the team')
        // A person who had no team becomes usable with the first membership.
        if (p.disabled_reason === 'no_team') {
          p.status = 'active'
          delete p.disabled_reason
        }
        if (existing) {
          existing.status = 'active'
          existing.role = role
          created = existing
          res = { member: existing, person: p, new_person: false, reactivated: true }
        } else {
          created = make(p.id)
          res = { member: created, person: p, new_person: false, reactivated: false }
        }
      } else {
        p = { id: seq.person++, email, display_name: String(body.display_name ?? '').trim(), status: 'active', must_change_password: true }
        persons.push(p)
        created = make(p.id)
        res = { member: created, person: p, new_person: true, reactivated: false, temp_password: `Tmp-${Math.random().toString(36).slice(2, 10)}A1` }
      }
      return email.includes('pending') || t.code.includes('pending') ? ctx.pending(res) : new MockReply(201, { code: 0, message: 'success', data: res })
    },
    'GET /gatex/team/members/:id': (c) => view(scopedMember(c, idOf(c, 'members')).m),
    'PATCH /gatex/team/members/:id': (c, raw) => {
      const body = (raw ?? {}) as { role?: string; status?: string }
      const { m } = target(c, idOf(c, 'members'))
      if ((body.role === undefined) === (body.status === undefined)) fail(400, 'GATEX_INVALID_REQUEST', 'provide exactly one of role or status')
      const a = ctx.actor(c)
      if (body.role !== undefined) {
        if (body.role !== 'team_admin' && body.role !== 'team_member') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: role')
        if (team(m.team_id)!.kind === 'root' && body.role === 'team_admin' && !a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
        if (holder(m)) fail(409, 'GATEX_PLATFORM_ADMIN_HOLDER', 'a platform administrator cannot be demoted, disabled or removed through GateX')
        if (m.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
        m.role = body.role
      } else {
        if (body.status !== 'active' && body.status !== 'disabled') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: status')
        if (holder(m)) fail(409, 'GATEX_PLATFORM_ADMIN_HOLDER', 'a platform administrator cannot be demoted, disabled or removed through GateX')
        if (m.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
        m.status = body.status
      }
      m.updated_at = NOW()
      return view(m)
    },
    'DELETE /gatex/team/members/:id': (c) => {
      const { a, m } = target(c, idOf(c, 'members'))
      if (m.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      if (holder(m)) fail(409, 'GATEX_PLATFORM_ADMIN_HOLDER', 'a platform administrator cannot be demoted, disabled or removed through GateX')
      // A hold that has not settled: nothing is removed, the row is named.
      if ((frozen.get(m.id) ?? 0) !== 0) fail(409, 'GATEX_MEMBER_HAS_FROZEN_BALANCE', 'the member has a frozen balance that has not settled yet; try again later', { held: [heldOf(m)] })
      // The removal moves the member's balance to the acting administrator's own row.
      const bal = balances.get(m.native_user_id) ?? 0
      const reclaimed = bal > 0 ? bal : 0
      if (reclaimed > 0) {
        if ((balances.get(a.nativeId) ?? 0) < 0 && (balances.get(a.nativeId) ?? 0) + reclaimed < 0) fail(409, 'GATEX_RECIPIENT_BALANCE_NEGATIVE', "the recipient's balance would remain negative")
        balances.set(m.native_user_id, 0)
        balances.set(a.nativeId, +((balances.get(a.nativeId) ?? 0) + reclaimed).toFixed(8))
        ledger.push({ id: seq.ledger++, kind: 'reclaim', amount: reclaimed, notes: 'gatex:removed_member', created_at: NOW(), actor_member_id: a.memberId || null, from: m.native_user_id, to: a.nativeId, actor_external: false, from_external: false, to_external: false, actorNative: a.nativeId, sig: `removed|${m.id}` })
      }
      m.status = 'removed'
      m.updated_at = NOW()
      const last = !members.some((x) => x.gatex_user_id === m.gatex_user_id && x.id !== m.id && x.status !== 'removed')
      return { person_disabled: last, admin_row_untouched: false, reclaimed_amount: reclaimed }
    },
    'POST /gatex/team/members/:id/force-logout': (c) => {
      target(c, idOf(c, 'members'))
      return {}
    },
    'GET /gatex/team/members/:id/keys': (c) => {
      const { m } = scopedMember(c, idOf(c, 'members'))
      const rows: MemberKey[] = keysOf(m.id).map((k) => ({
        id: k.id,
        name: k.name,
        masked_key: `${k.key.slice(0, 7)}…${k.key.slice(-4)}`,
        group_id: k.group_id,
        status: k.status,
        last_used_at: k.last_used_at,
        created_at: k.created_at,
        expires_at: k.expires_at,
        quota: k.quota,
        quota_used: k.quota_used
      }))
      return paginate(rows, q(c))
    },
    'POST /gatex/team/members/:id/balance': (c, raw) => {
      const body = (raw ?? {}) as Record<string, unknown>
      if (body.direction !== 'grant' && body.direction !== 'reclaim') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: direction')
      return movement(c, body, body.direction === 'grant' ? 'transfer' : 'reclaim', idOf(c, 'members'))
    },

    /* ---- batch operations & member move ---- */
    'POST /gatex/team/members/batch-move/precheck': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const body = (raw ?? {}) as { member_ids?: unknown; target_team_id?: unknown; role_policy?: unknown }
      const rawIds = Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []
      const ids = Array.from(new Set(rawIds.filter((x) => Number.isInteger(x) && x > 0)))
      if (ids.length === 0 || ids.length > 50) fail(400, 'GATEX_INVALID_INPUT', 'invalid member_ids')
      const targetId = Number(body.target_team_id)
      const target = team(targetId)
      const policy = (body.role_policy ? String(body.role_policy) : 'keep') as RolePolicy
      const targetGroupIds = target ? grants.filter((g) => g.team_id === target.id).map((g) => g.group_id) : []
      const targetGroupSet = new Set(targetGroupIds)
      const targetGroups: GroupBrief[] = targetGroupIds.map((gid) => ({ id: gid, name: GROUPS.find((g) => g.id === gid)?.name ?? `#${gid}` }))
      const targetBlock = !target ? 'target_team_not_found' : target.kind === 'root' ? 'target_team_root' : !chainActive(target) ? 'target_team_disabled' : ''

      let passCount = 0
      let blockCount = 0
      const items: MovePrecheckItem[] = ids.map((id) => {
        const m = memberById(id)
        if (!m || m.purged) {
          blockCount++
          return { member_id: id, email: '', display_name: '', current_team_name: '', current_team_code: '', current_role: 'team_member', next_role: 'team_member', status: 'removed', balance: 0, active_keys: [], ok: false, block_code: 'member_not_found', missing_groups: [] }
        }
        const t = teams.find((x) => x.id === m.team_id)!
        const p = person(m.gatex_user_id)
        const activeKeys: ActiveKeyBrief[] = keysOf(m.id).filter((k) => k.status === 'active').map((k) => ({
          id: k.id, name: k.name, group_id: k.group_id, group_name: GROUPS.find((g) => g.id === k.group_id)?.name ?? ''
        }))
        const nextRole: MemberRole = policy === 'keep' ? m.role : policy
        let blockCode = targetBlock
        let missing: MoveMissingGroup[] = []
        if (!blockCode && a.memberId === m.id) blockCode = 'self_target'
        else if (!blockCode && t.kind === 'root') blockCode = 'root_member'
        else if (!blockCode && m.status === 'removed') blockCode = 'member_removed'
        else if (!blockCode && target && m.team_id === target.id) blockCode = 'same_team'
        else if (!blockCode && target) {
          const existing = members.find((x) => !x.purged && x.team_id === target.id && x.gatex_user_id === m.gatex_user_id && x.id !== m.id)
          if (existing) blockCode = existing.status === 'removed' ? 'removed_record_exists' : 'already_member'
        }
        if (!blockCode) {
          const byGrp = new Map<number, MoveMissingGroup>()
          for (const k of activeKeys) {
            if (k.group_id && !targetGroupSet.has(k.group_id)) {
              let entry = byGrp.get(k.group_id)
              if (!entry) byGrp.set(k.group_id, (entry = { group_id: k.group_id, group_name: k.group_name || `#${k.group_id}`, key_names: [] }))
              entry.key_names.push(k.name)
            }
          }
          if (byGrp.size > 0) {
            blockCode = 'missing_groups'
            missing = Array.from(byGrp.values())
          }
        }
        const ok = !blockCode
        if (ok) passCount++
        else blockCount++
        return {
          member_id: m.id, email: p.email, display_name: p.display_name,
          current_team_name: t.name, current_team_code: t.code,
          current_role: m.role, next_role: nextRole, status: m.status,
          balance: balances.get(m.native_user_id) ?? 0, active_keys: activeKeys,
          ok, ...(blockCode ? { block_code: blockCode } : {}), missing_groups: missing
        }
      })
      const emptyTeam: TeamNode = target
        ? (() => { const { deleted: _d, ...tn } = target; void _d; return tn })()
        : { id: 0, code: '', name: '', parent_id: null, kind: 'business', status: 'disabled', path: '', depth: 0, created_at: NOW(), updated_at: NOW() }
      return { target_team: emptyTeam, target_groups: targetGroups, items, pass_count: passCount, block_count: blockCount } satisfies MovePrecheckResult
    },
    'POST /gatex/team/members/:id/move': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const m = memberById(idOf(c, 'members'))
      if (!m || m.purged) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const body = (raw ?? {}) as { target_team_id?: unknown; role_policy?: unknown }
      const target = team(Number(body.target_team_id))
      if (!target) fail(409, 'GATEX_TEAM_DELETED', 'team deleted')
      if (target.kind === 'root') fail(403, 'GATEX_ROOT_IMMUTABLE', 'root immutable')
      if (!chainActive(target)) fail(409, 'GATEX_TEAM_DISABLED', 'team disabled')
      const policy = (body.role_policy ? String(body.role_policy) : 'keep') as RolePolicy
      m.team_id = target.id
      if (policy !== 'keep') m.role = policy
      m.updated_at = NOW()
      return view(m)
    },
    'POST /gatex/team/members/batch-move': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const body = (raw ?? {}) as { member_ids?: unknown; target_team_id?: unknown; role_policy?: unknown }
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      const target = team(Number(body.target_team_id))
      if (!target) fail(409, 'GATEX_TEAM_DELETED', 'team deleted')
      if (target.kind === 'root') fail(403, 'GATEX_ROOT_IMMUTABLE', 'root immutable')
      if (!chainActive(target)) fail(409, 'GATEX_TEAM_DISABLED', 'team disabled')
      const policy = (body.role_policy ? String(body.role_policy) : 'keep') as RolePolicy
      const targetGroupSet = new Set(grants.filter((g) => g.team_id === target.id).map((g) => g.group_id))
      const out: BatchResult = { succeeded: [], skipped: [], failed: [] }
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged) { out.failed.push({ member_id: id, email: '', display_name: '', status: 'failed', code: 'member_not_found' }); continue }
        const p = person(m.gatex_user_id)
        const srcTeam = teams.find((x) => x.id === m.team_id)!
        const base: BatchMemberOutcome = { member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: '', before: srcTeam.name }
        const activeKeys = keysOf(m.id).filter((k) => k.status === 'active')
        const missingNames = Array.from(new Set(activeKeys.filter((k) => k.group_id && !targetGroupSet.has(k.group_id)).map((k) => GROUPS.find((g) => g.id === k.group_id)?.name ?? `#${k.group_id}`)))
        const existing = members.find((x) => !x.purged && x.team_id === target.id && x.gatex_user_id === m.gatex_user_id && x.id !== m.id)
        if (m.team_id === target.id) { base.code = 'same_team'; out.failed.push(base); continue }
        if (existing) { base.code = existing.status === 'removed' ? 'removed_record_exists' : 'already_member'; out.failed.push(base); continue }
        if (missingNames.length > 0) { base.code = 'missing_groups'; base.detail = missingNames.join(', '); out.failed.push(base); continue }
        m.team_id = target.id
        if (policy !== 'keep') m.role = policy
        m.updated_at = NOW()
        base.status = 'ok'; base.code = 'moved'; base.after = target.name
        out.succeeded.push(base)
      }
      return out
    },
    'POST /gatex/admin/members/batch-mint': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const body = (raw ?? {}) as { member_ids?: unknown; amount?: unknown; notes?: unknown }
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      const amount = Number(body.amount)
      const notes = String(body.notes ?? '').trim()
      if (!(amount > 0) || !notes) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      const out: BatchResult = { succeeded: [], skipped: [], failed: [] }
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged) { out.failed.push({ member_id: id, email: '', display_name: '', status: 'failed', code: 'member_not_found' }); continue }
        const p = person(m.gatex_user_id)
        const before = balances.get(m.native_user_id) ?? 0
        if (m.status === 'disabled') { out.skipped.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'skipped', code: 'member_disabled', before: before.toFixed(4), after: before.toFixed(4) }); continue }
        if (m.status === 'removed') { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'member_removed' }); continue }
        const after = +(before + amount).toFixed(8)
        balances.set(m.native_user_id, after)
        ledger.push({ id: seq.ledger++, kind: 'mint', amount, notes, created_at: NOW(), actor_member_id: a.memberId || null, from: null, to: m.native_user_id, actor_external: false, from_external: false, to_external: false, actorNative: a.nativeId, sig: `batch-mint|${m.id}|${amount}|${notes}` })
        out.succeeded.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'ok', code: 'minted', before: before.toFixed(4), after: after.toFixed(4) })
      }
      return out
    },
    'POST /gatex/team/members/batch-transfer': (c, raw) => {
      const a = ctx.actor(c)
      const { scope } = admin(c)
      const body = (raw ?? {}) as { member_ids?: unknown; amount?: unknown; notes?: unknown }
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      const amount = Number(body.amount)
      const notes = String(body.notes ?? '').trim()
      if (!(amount > 0) || !notes) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      const eligible = ids.map(memberById).filter((m): m is MMember => !!m && !m.purged && inScope(scope, teams.find((x) => x.id === m.team_id)?.path ?? '') && m.status === 'active' && m.id !== a.memberId)
      const ownBal = balances.get(a.nativeId) ?? 0
      const required = +(amount * eligible.length).toFixed(8)
      if (ownBal < required) fail(409, 'GATEX_INSUFFICIENT_BALANCE', 'insufficient balance')
      const out: BatchResult = { succeeded: [], skipped: [], failed: [] }
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged || !inScope(scope, teams.find((x) => x.id === m.team_id)?.path ?? '')) { out.failed.push({ member_id: id, email: '', display_name: '', status: 'failed', code: 'member_not_found' }); continue }
        const p = person(m.gatex_user_id)
        const before = balances.get(m.native_user_id) ?? 0
        if (m.id === a.memberId || m.native_user_id === a.nativeId) { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'self_target' }); continue }
        if (m.status === 'disabled') { out.skipped.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'skipped', code: 'member_disabled', before: before.toFixed(4), after: before.toFixed(4) }); continue }
        if (m.status === 'removed') { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'member_removed' }); continue }
        const after = +(before + amount).toFixed(8)
        balances.set(a.nativeId, +((balances.get(a.nativeId) ?? 0) - amount).toFixed(8))
        balances.set(m.native_user_id, after)
        ledger.push({ id: seq.ledger++, kind: 'transfer', amount, notes, created_at: NOW(), actor_member_id: a.memberId || null, from: a.nativeId, to: m.native_user_id, actor_external: false, from_external: false, to_external: false, actorNative: a.nativeId, sig: `batch-tr|${m.id}|${amount}|${notes}` })
        out.succeeded.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'ok', code: 'transferred', before: before.toFixed(4), after: after.toFixed(4) })
      }
      return out
    },
    'POST /gatex/team/members/batch-limits': (c, raw) => {
      const a = ctx.actor(c)
      const { scope } = admin(c)
      const body = (raw ?? {}) as { member_ids?: unknown; concurrency?: number; rpm_limit?: number }
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      if (body.concurrency === undefined && body.rpm_limit === undefined) fail(400, 'GATEX_INVALID_INPUT', 'provide concurrency or rpm_limit')
      const fmtLim = (v: number) => (v > 0 ? String(v) : 'unlimited')
      const out: BatchResult = { succeeded: [], skipped: [], failed: [] }
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged || !inScope(scope, teams.find((x) => x.id === m.team_id)?.path ?? '')) { out.failed.push({ member_id: id, email: '', display_name: '', status: 'failed', code: 'member_not_found' }); continue }
        const p = person(m.gatex_user_id)
        const lim = rowLimits(m.native_user_id)
        const before = `${fmtLim(lim.concurrency)} / ${fmtLim(lim.rpm)}`
        if (m.id === a.memberId) { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'self_target' }); continue }
        if (m.status === 'removed') { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'member_removed' }); continue }
        const sameC = body.concurrency === undefined || lim.concurrency === body.concurrency
        const sameR = body.rpm_limit === undefined || lim.rpm === body.rpm_limit
        if (sameC && sameR) { out.skipped.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'skipped', code: 'no_change', before, after: before }); continue }
        if (body.concurrency !== undefined) lim.concurrency = body.concurrency
        if (body.rpm_limit !== undefined) lim.rpm = body.rpm_limit
        const after = `${fmtLim(lim.concurrency)} / ${fmtLim(lim.rpm)}`
        out.succeeded.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'ok', code: 'limits_updated', before, after })
      }
      return out
    },
    'POST /gatex/team/members/batch-status': (c, raw) => {
      const a = ctx.actor(c)
      const { scope } = admin(c)
      const body = (raw ?? {}) as { member_ids?: unknown; status?: unknown }
      const next = body.status === 'active' || body.status === 'disabled' ? body.status : fail(400, 'GATEX_INVALID_INPUT', 'invalid status')
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      const out: BatchResult = { succeeded: [], skipped: [], failed: [] }
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged || !inScope(scope, teams.find((x) => x.id === m.team_id)?.path ?? '')) { out.failed.push({ member_id: id, email: '', display_name: '', status: 'failed', code: 'member_not_found' }); continue }
        const p = person(m.gatex_user_id)
        if (m.id === a.memberId) { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'self_target' }); continue }
        if (m.status === 'removed') { out.failed.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'failed', code: 'member_removed' }); continue }
        if (m.status === next) { out.skipped.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'skipped', code: 'already_in_status', before: m.status, after: m.status }); continue }
        const before = m.status
        m.status = next
        m.updated_at = NOW()
        out.succeeded.push({ member_id: m.id, email: p.email, display_name: p.display_name, status: 'ok', code: 'status_updated', before, after: next })
      }
      return out
    },
    'POST /gatex/team/members/active-keys': (c, raw) => {
      const { scope } = admin(c)
      const body = (raw ?? {}) as { member_ids?: unknown }
      const ids = Array.from(new Set((Array.isArray(body.member_ids) ? body.member_ids.map(Number) : []).filter((x) => x > 0)))
      const out: Record<string, ActiveKeyBrief[]> = {}
      for (const id of ids) {
        const m = memberById(id)
        if (!m || m.purged || !inScope(scope, teams.find((x) => x.id === m.team_id)?.path ?? '')) continue
        out[String(id)] = keysOf(m.id).filter((k) => k.status === 'active').map((k) => ({
          id: k.id, name: k.name, group_id: k.group_id, group_name: GROUPS.find((g) => g.id === k.group_id)?.name ?? ''
        }))
      }
      return out
    },
    'GET /gatex/team/members/:id/transfers': (c) => {
      const { a, m } = scopedMember(c, idOf(c, 'members'))
      const { scope } = admin(c)
      return transferRows(ledger.filter((r) => r.from === m.native_user_id || r.to === m.native_user_id || r.actor_member_id === m.id), c, a, scope)
    },
    'GET /gatex/team/teams/:id/transfers': (c) => {
      const { a, scope, t } = scopedTeam(c, idOf(c, 'teams'))
      // The ledger of a team covers the team and every team below it (teamsvc/balance.go: path LIKE), deleted ones too.
      const natives = new Set(members.filter((m) => inScope(t.path, teams.find((x) => x.id === m.team_id)?.path ?? '')).map((m) => m.native_user_id))
      return transferRows(ledger.filter((r) => (r.from !== null && natives.has(r.from)) || (r.to !== null && natives.has(r.to))), c, a, scope)
    },

    /* ---- 账单 & 充值 (handlers_balances.go, handlers_keys.go ownTransfers) ---- */
    'GET /gatex/team/me/transfers': (c) => {
      const a = ctx.actor(c)
      const scope = a.platform ? '/1/' : team(a.teamId)?.path ?? '/-/'
      const page = transferRows(ledgerWindow(ledger.filter((r) => r.from === a.nativeId || r.to === a.nativeId), c), c, a, scope)
      // The direction is the caller's own side of the row, read before any masking. Each side that is the team admin of the
      // caller's team or one above it, or a platform administrator, also comes with its name and role (even when it is masked).
      const named = (nid: number | null): { name: string | null; role: string | null } => {
        const m = nid === null ? undefined : memberOfNative(nid)
        const person = m && persons.find((p) => p.id === m.gatex_user_id)
        if (!m || !person) return { name: null, role: null }
        if (isUpstreamAdmin(m)) return { name: person.display_name, role: 'platform_admin' }
        if (m.role === 'team_admin' && scope.startsWith(team(m.team_id)?.path ?? '/-/')) return { name: person.display_name, role: 'team_admin' }
        return { name: null, role: null }
      }
      return {
        ...page,
        items: page.items.map((r) => {
          const raw = ledger.find((x) => x.id === r.id)!
          const [actor, from, to] = [named(raw.actorNative), named(raw.from), named(raw.to)]
          return { ...r, direction: raw.to === a.nativeId ? 'in' : 'out', actor_name: actor.name, actor_role: actor.role, from_name: from.name, from_role: from.role, to_name: to.name, to_role: to.role }
        })
      }
    },
    'GET /gatex/team/teams/:id/balances': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const sub = ['1', 'true'].includes(String(q(c).subtree))
      const inScopeTeams = liveTeams()
        .filter((x) => x.id === t.id || (sub && inScope(t.path, x.path)))
        .sort((x, y) => x.path.localeCompare(y.path))
      const rows = inScopeTeams.map((x) => {
        const mine = members.filter((m) => m.team_id === x.id && (a.platform || !isUpstreamAdmin(m)))
        const live = mine.filter((m) => m.status !== 'removed')
        const bal = (m: MMember) => balances.get(m.native_user_id) ?? 0
        return {
          team: { id: x.id, code: x.code, name: x.name, path: x.path, depth: x.depth, status: x.status },
          member_count: live.length,
          balance_total: +live.reduce((s, m) => s + bal(m), 0).toFixed(8),
          frozen_total: +live.reduce((s, m) => s + (frozen.get(m.id) ?? 0), 0).toFixed(8),
          negative_count: live.filter((m) => bal(m) < 0).length,
          removed_with_balance: mine.filter((m) => m.status === 'removed' && (bal(m) !== 0 || (frozen.get(m.id) ?? 0) !== 0)).length
        }
      })
      const sum = (f: (r: (typeof rows)[number]) => number) => +rows.reduce((s, r) => s + f(r), 0).toFixed(8)
      return {
        ...paginate(rows, q(c)),
        totals: { balance: sum((r) => r.balance_total), frozen: sum((r) => r.frozen_total), members: sum((r) => r.member_count), negative: sum((r) => r.negative_count), removed_with_balance: sum((r) => r.removed_with_balance) }
      }
    },
    'GET /gatex/admin/transfers': (c) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      let rows = ledger
      if (q(c).team_id) {
        if (!/^\d+$/.test(q(c).team_id)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid team_id')
        const root = teams.find((x) => x.id === Number(q(c).team_id))
        if (!root) fail(404, 'GATEX_NOT_FOUND', 'not found')
        const natives = new Set(members.filter((m) => inScope(root.path, teams.find((x) => x.id === m.team_id)?.path ?? '')).map((m) => m.native_user_id))
        rows = rows.filter((r) => (r.from !== null && natives.has(r.from)) || (r.to !== null && natives.has(r.to)))
      }
      rows = ledgerWindow(rows, c)
      const out = rows.slice().sort((x, y) => y.id - x.id).map(({ key: _k, actorNative: _a, sig: _s, ...r }) => (void _k, void _a, void _s, r))
      return paginate(out, q(c))
    },
    'GET /gatex/admin/leftovers': (c) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const rows = members
        // store/leftovers.go: a balance, a hold, an unfinished purge, or a team that was deleted around the row.
        .filter((m) => m.status === 'removed' && ((balances.get(m.native_user_id) ?? 0) !== 0 || (frozen.get(m.id) ?? 0) !== 0 || claimed.has(m.id) || !!teams.find((x) => x.id === m.team_id)?.deleted))
        .sort((x, y) => x.id - y.id)
        .map((m) => {
          const p = person(m.gatex_user_id)
          const t = teams.find((x) => x.id === m.team_id)!
          return {
            member_id: m.id,
            native_user_id: m.native_user_id,
            person: { id: p.id, email: p.email, display_name: p.display_name, deleted: false },
            team: { id: t.id, code: t.code, name: t.name, deleted: t.deleted },
            member_status: m.status,
            claimed: claimed.has(m.id),
            balance: balances.get(m.native_user_id) ?? 0,
            frozen: frozen.get(m.id) ?? 0
          }
        })
      return paginate(rows, q(c))
    },
    'GET /gatex/team/teams/:id/usage': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const { start, end } = range(c)
      const sub = ['1', 'true'].includes(String(q(c).subtree))
      const span = Math.max(1, Math.round((end - start) / DAY)) / 30
      const scoped = (m: MMember) => {
        const mt = teams.find((x) => x.id === m.team_id)!
        return (sub ? mt.path.startsWith(t.path) : mt.id === t.id) && (a.platform || !isUpstreamAdmin(m))
      }
      const all = members.filter(scoped)
      const listed = all
      const scale = (x: UsageMetrics & { cost?: number }) => ({
        ...Object.fromEntries(Object.entries(x).map(([k, v]) => [k, k === 'cost' ? +((v as number) * span).toFixed(4) : Math.round((v as number) * span)]))
      }) as unknown as UsageMetrics & { cost: number }
      // usage.go: every member row of the team(s) is listed, removed ones included (member_status says so);
      // only soft-deleted (purged) rows have no row of their own and sum up in unlisted_*.
      const byMember = listed
        .filter((m) => !m.purged)
        .map((m) => {
          const x = scale(metricsOf(m.id))
          const mt = team(m.team_id)!
          const p = person(m.gatex_user_id)
          // The member's TTFT / TPOT (usage.go Latency): none without a request in the range; member 4 never streamed.
          const ttft = (p: number): number => Math.round((300 + (m.id % 5) * 120) * p)
          const tpot = (p: number): number => Math.round((20 + (m.id % 3) * 7) * p)
          const latency: UserLatency | undefined =
            x.requests === 0
              ? undefined
              : m.id === 4
                ? NO_LATENCY
                : {
                    ttft_samples: x.requests,
                    ttft_p50_ms: ttft(1),
                    ttft_p75_ms: ttft(2),
                    ttft_p90_ms: ttft(3),
                    ttft_p95_ms: ttft(4),
                    ttft_p99_ms: ttft(6),
                    tpot_samples: x.requests,
                    tpot_p50_ms: tpot(1),
                    tpot_p75_ms: tpot(1.5),
                    tpot_p90_ms: tpot(2),
                    tpot_p95_ms: tpot(2.5),
                    tpot_p99_ms: tpot(4),
                    stream_requests: x.requests,
                    ttft_censored: 0,
                    incomplete: 0
                  }
          return { member_id: m.id, native_user_id: m.native_user_id, gatex_user_id: m.gatex_user_id, email: p.email, display_name: p.display_name, team_id: mt.id, team_code: mt.code, member_status: m.status, today_cost: +(x.cost / 30).toFixed(4), ...x, ...(latency ? { latency } : {}) }
        })
      const purged = listed.filter((m) => m.purged).map((m) => scale(metricsOf(m.id)))
      const unlistedUsage = purged.reduce<UsageMetrics>((acc, r) => addM(acc, pickMetrics(r)), zero())
      const unlistedCost = +purged.reduce((acc, r) => acc + r.cost, 0).toFixed(4)
      const total = byMember.reduce<UsageMetrics>((acc, r) => addM(acc, pickMetrics(r)), unlistedUsage)
      const totalCost = +(byMember.reduce((acc, r) => acc + r.cost, 0) + unlistedCost).toFixed(4)
      const res: TeamUsageResult = {
        total_cost: totalCost,
        today_cost: +(totalCost / 30).toFixed(4),
        unlisted_cost: unlistedCost,
        unlisted_usage: unlistedUsage,
        by_member: byMember,
        member_count: all.filter((m) => !m.purged).length,
        ...total
      }
      if (sub) {
        res.by_team = liveTeams()
          .filter((x) => x.path.startsWith(t.path))
          .sort((x, y) => x.depth - y.depth || x.id - y.id)
          .map((x) => {
            const own = byMember.filter((r) => r.team_id === x.id)
            const m = own.reduce<UsageMetrics>((acc, r) => addM(acc, pickMetrics(r)), zero())
            const cost = +own.reduce((acc, r) => acc + r.cost, 0).toFixed(4)
            const subCost = +byMember.filter((r) => team(r.team_id)!.path.startsWith(x.path)).reduce((acc, r) => acc + r.cost, 0).toFixed(4)
            return { team_id: x.id, code: x.code, name: x.name, path: x.path, cost, today_cost: +(cost / 30).toFixed(4), subtree_cost: subCost, ...m }
          })
      }
      return res
    },
    /**
     * 用量排行 of a team (usage.TeamRanking): the member rows and figures of GET /usage (its by_member), so the two
     * agree; in dim key a member's usage is on its first key. The purged rows' usage is `unlisted`, as there.
     */
    /**
     * 用量透视 of a team (usage.TeamPivot): the platform dashboard's request rows of the users whose member row (removed
     * ones included) is in the team, or its subtree; an upstream admin's only for the platform administrator.
     */
    'GET /gatex/team/teams/:id/usage/pivot': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const sub = ['1', 'true'].includes(String(q(c).subtree))
      const w = pivotWindow(q(c), fail, wallInstant)
      const qy = pivotQuery(q(c), fail)
      const cut = pivotCut(w, Date.now(), fail)
      const inScope = (native: number): boolean => {
        const m = members.find((x) => x.native_user_id === native)
        const mt = m && teams.find((x) => x.id === m.team_id)
        return !!m && !!mt && (sub ? mt.path.startsWith(t.path) : mt.id === t.id) && (a.platform || !isUpstreamAdmin(m))
      }
      const mine = (from: number, to: number) => requestRows(from, to, w.zone).filter((r) => inScope(r.user))
      return pivotAnswer(mine(w.start, cut.effectiveEnd), mine(w.prevStart, cut.prevEffectiveEnd), qy, pivotDirectory(rankDirectory()), w, cut)
    },
    'GET /gatex/team/teams/:id/usage/ranking': (c) => {
      // (the scope and the range first, as the server: a team admin's bad query is a 403 / 404 before a 400)
      const usage = routes['GET /gatex/team/teams/:id/usage'](c, undefined) as TeamUsageResult
      const qy = rankQuery(q(c), fail)
      const none = { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }
      const rows: MockRankRow[] = []
      for (const r of usage.by_member) {
        const mt = teams.find((x) => x.id === r.team_id)!
        const who = {
          known: true,
          member_id: r.member_id,
          native_user_id: r.native_user_id,
          gatex_user_id: r.gatex_user_id,
          email: r.email,
          display_name: r.display_name,
          member_status: r.member_status,
          member_purged: false,
          team_id: mt.id,
          team_code: mt.code,
          team_name: mt.name,
          team_deleted: false
        }
        const used = { requests: r.requests, input_tokens: r.input_tokens, output_tokens: r.output_tokens, cache_creation_tokens: r.cache_creation_tokens, cache_read_tokens: r.cache_read_tokens, total_tokens: r.total_tokens, cost: r.cost }
        const prompt = r.input_tokens + r.cache_creation_tokens + r.cache_read_tokens
        const hit = prompt > 0 ? r.cache_read_tokens / prompt : null
        const latency = r.latency ?? NO_LATENCY
        // Every request of the mock reports its usage.
        const shape = rankShape(r, r.requests)
        const ks = keysOf(r.member_id)
        if (qy.dim === 'user') {
          const lastUsed = ks.map((k) => k.last_used_at).filter((v): v is string => !!v).sort().pop() ?? null
          rows.push({ id: r.native_user_id, ...who, ...used, cache_hit_rate: hit, last_used_at: lastUsed, latency, ...shape })
          continue
        }
        ks.forEach((k, i) =>
          rows.push({
            id: k.id,
            ...who,
            key_id: k.id,
            key_name: k.name,
            masked_key: maskKey(k.key),
            key_status: k.status,
            key_deleted: false,
            group_id: k.group_id ?? undefined,
            group_name: GROUPS.find((g) => g.id === k.group_id)?.name ?? '',
            key_created_at: k.created_at,
            ...(i === 0 ? used : none),
            cache_hit_rate: i === 0 ? hit : null,
            last_used_at: k.last_used_at,
            latency: i === 0 ? latency : NO_LATENCY,
            ...(i === 0 ? shape : rankShape(none, 0))
          })
        )
      }
      return rankAnswer(rows, qy, { ...pickMetrics(usage.unlisted_usage), cost: usage.unlisted_cost })
    },
    /* ---- team keys (handlers_keys.go teamKeys / patchKey, teamsvc/keys.go) ---- */
    'GET /gatex/team/teams/:id/keys': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const p = q(c)
      const sub = ['1', 'true'].includes(String(p.subtree))
      if (p.status && !['active', 'inactive', 'disabled', 'quota_exhausted', 'expired'].includes(p.status)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid status')
      if (p.governance && !['key_policy', 'vip', 'key_queue'].includes(p.governance)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid governance filter')
      if (!a.platform && (p.governance === 'vip' || p.governance === 'key_queue')) fail(403, 'GATEX_FORBIDDEN', 'platform admin only')
      const needle = String(p.q ?? '').trim().toLowerCase()
      const govKeyIds = p.governance === 'key_policy' ? new Set(mockBoundRateKeyIDs()) : p.governance === 'vip' || p.governance === 'key_queue' ? new Set(mockGovernanceQoSKeyFilter(p.governance as 'vip' | 'key_queue').keyIds) : null
      const govUserIds = p.governance === 'vip' ? new Set(mockGovernanceQoSKeyFilter('vip').gatexUserIds) : null
      const rows = members
        .filter((m) => {
          const mt = team(m.team_id)
          return !!mt && (sub ? mt.path.startsWith(t.path) : mt.id === t.id) && !m.purged && (a.platform || !isUpstreamAdmin(m))
        })
        .filter((m) => !p.member_id || m.id === Number(p.member_id))
        .flatMap((m) =>
          keysOf(m.id).map((k) => {
            const lim = rowLimits(m.native_user_id)
            const qd = mockResolveQoSDetail(m.gatex_user_id, k.id)
            const keyPol = mockRatePolicyDetailOfKey(k.id) ?? undefined
            const memPol = mockRatePolicyDetailOfMember(m.id) ?? undefined
            const keyEffConc = qd.enabled ? (qd.per_key_max > 0 && qd.per_user_max > 0 ? Math.min(qd.per_key_max, qd.per_user_max) : qd.per_key_max > 0 ? qd.per_key_max : qd.per_user_max) : lim.concurrency
            return {
              ...keyView(k, m),
              _gatexUserId: m.gatex_user_id,
              governance: {
                effective_concurrency: keyEffConc,
                member_concurrency: lim.concurrency,
                member_rpm_limit: lim.rpm,
                ...(keyPol ? { key_policy: keyPol } : {}),
                ...(memPol ? { member_policy: memPol } : {}),
                ...(a.platform
                  ? {
                      qos_enabled: qd.enabled,
                      queue_code: qd.queue_code,
                      queue_name: qd.queue_name,
                      queue_source: qd.queue_source,
                      per_key_max: qd.per_key_max,
                      per_key_overridden: qd.per_key_overridden,
                      per_user_max: qd.per_user_max,
                      is_vip: qd.is_vip,
                      vip_source: qd.vip_source
                    }
                  : {})
              }
            }
          })
        )
        .filter((k) => (!p.status || k.status === p.status) && (!p.group_id || k.group_id === Number(p.group_id)))
        .filter((k) => !govKeyIds || govKeyIds.has(k.id) || (govUserIds ? govUserIds.has(k._gatexUserId) : false))
        .filter((k) => !needle || k.name.toLowerCase().includes(needle) || k.member_email.toLowerCase().includes(needle) || k.member_display_name.toLowerCase().includes(needle))
        .sort((x, y) => y.id - x.id)
        .map(({ _gatexUserId: _g, ...rest }) => {
          void _g
          return rest
        })
      return paginate(rows, p)
    },
    'PATCH /gatex/team/keys/:id': (c, raw) => {
      const { a } = admin(c)
      const next = (raw as { status?: string })?.status
      if (next !== 'active' && next !== 'inactive') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: status')
      const keyId = idOf(c, 'keys')
      const owner = members.find((m) => !m.purged && keysOf(m.id).some((k) => k.id === keyId))
      // Out of scope is the same answer as a key that does not exist.
      if (!owner) fail(404, 'GATEX_NOT_FOUND', 'not found')
      scopedMember(c, owner.id)
      const key = keysOf(owner.id).find((k) => k.id === keyId)!
      if (owner.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      const stored = key.status as string
      if (stored === 'disabled' && !a.platform) fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      if (stored !== 'active' && stored !== 'inactive' && stored !== 'disabled') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      const own = owner.id === a.memberId
      // The owner never lifts a lock, not even as an administrator.
      if (own && next === 'active' && lockedKeys.has(key.id)) fail(403, 'GATEX_KEY_ADMIN_LOCKED', 'this key was disabled by an administrator')
      if (!own) {
        if (next === 'inactive') lockedKeys.add(key.id)
        else lockedKeys.delete(key.id)
      }
      key.status = next
      key.updated_at = NOW()
      return keyView(key, owner)
    },

    /* ---- Key 应用名 (handlers_keys.go putKeyApp / ownKeyApps, teamsvc/key_apps.go) ---- */
    'PUT /gatex/team/keys/:id/app': (c, raw) => {
      const a = ctx.actor(c)
      const keyId = idOf(c, 'keys')
      const v = (raw as { app_name?: unknown })?.app_name
      if (typeof v !== 'string') fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: app_name')
      const name = v.trim()
      if ([...name].length > 64 || [...name].some((ch) => ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid application name')
      const owner = members.find((m) => !m.purged && keysOf(m.id).some((k) => k.id === keyId))
      if (!owner) fail(404, 'GATEX_NOT_FOUND', 'not found')
      // The owner names their own key; an administrator the keys in scope; anyone else: as if it did not exist.
      if (owner.id !== a.memberId) {
        if (!a.platform && a.role !== 'team_admin') fail(404, 'GATEX_NOT_FOUND', 'not found')
        scopedMember(c, owner.id)
      }
      if (name) keyApps.set(keyId, name)
      else keyApps.delete(keyId)
      return { api_key_id: keyId, app_name: name }
    },
    'GET /gatex/team/me/key-apps': (c) => {
      const a = ctx.actor(c)
      return keysOf(a.memberId)
        .filter((k) => keyApps.has(k.id))
        .map((k) => ({ api_key_id: k.id, app_name: keyApps.get(k.id)! }))
    },

    /* ---- member limits (handlers_keys.go teamLimits / patchMemberLimits / resetMemberQuota) ---- */
    'GET /gatex/team/teams/:id/limits': (c) => {
      const { a, t } = scopedTeam(c, idOf(c, 'teams'))
      const p = q(c)
      const sub = ['1', 'true'].includes(String(p.subtree))
      if (p.governance && !['explicit_policy', 'vip', 'conflict'].includes(p.governance)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid governance filter')
      if (!a.platform && p.governance === 'vip') fail(403, 'GATEX_FORBIDDEN', 'platform admin only')
      const needle = String(p.q ?? '').trim().toLowerCase()
      const explicitIds = p.governance === 'explicit_policy' ? new Set(mockBoundRateMemberIDs()) : null
      const vipIds = p.governance === 'vip' ? new Set(mockVIPGatexUserIDs()) : null
      const rows = members
        .filter((m) => {
          const mt = team(m.team_id)
          if (!mt || !(sub ? mt.path.startsWith(t.path) : mt.id === t.id) || m.purged || m.status === 'removed' || (!a.platform && isUpstreamAdmin(m))) return false
          if (needle) {
            const who = person(m.gatex_user_id)
            if (!who.email.toLowerCase().includes(needle) && !who.display_name.toLowerCase().includes(needle)) return false
          }
          if (explicitIds && !explicitIds.has(m.id)) return false
          if (vipIds && !vipIds.has(m.gatex_user_id)) return false
          return true
        })
        .sort((x, y) => x.id - y.id)
        .map((m) => {
          const rate = mockRatePolicyOf(m.id)
          const polDetail = mockRatePolicyDetailOfMember(m.id)
          const qd = mockResolveQoSDetail(m.gatex_user_id, 0)
          const base = limitsView(m)
          const effConc = qd.enabled ? qd.per_user_max : base.concurrency
          const mKeys = keysOf(m.id)
          let customCount = 0
          for (const k of mKeys) {
            const hasPol = Boolean(mockRatePolicyDetailOfKey(k.id))
            const kqd = a.platform && qd.enabled ? mockResolveQoSDetail(m.gatex_user_id, k.id) : null
            if (hasPol || (kqd && (kqd.queue_id !== qd.queue_id || kqd.per_key_overridden))) customCount++
          }
          const governance = {
            effective_concurrency: effConc,
            ...(a.platform
              ? {
                  qos_enabled: qd.enabled,
                  queue_code: qd.queue_code,
                  queue_name: qd.queue_name,
                  queue_source: qd.queue_source,
                  per_user_max: qd.per_user_max,
                  per_key_max: qd.per_key_max,
                  is_vip: qd.is_vip
                }
              : {}),
            ...(polDetail?.active_schedule_name ? { active_schedule_name: polDetail.active_schedule_name } : {}),
            request_rules: polDetail?.request_rules ?? [],
            token_rules: polDetail?.token_rules ?? [],
            key_count: mKeys.length,
            custom_rule_key_count: customCount
          }
          return rate ? { ...base, rate_policy: rate, governance } : { ...base, governance }
        })
        .filter((row) => {
          if (p.governance !== 'conflict') return true
          const p60 = row.governance.request_rules.find((r) => r.window_seconds === 60)?.limit ?? 0
          return row.rpm_limit > 0 && p60 > 0 && row.rpm_limit < p60
        })
      return paginate(rows, p)
    },
    // One member's limits as they are now: what the edit dialog starts from.
    // Same scope as the list and, like the list, not for removed members (404). A team administrator may read
    // their own item (only changing it is refused).
    'GET /gatex/team/members/:id/limits': (c) => {
      const { m } = scopedMember(c, idOf(c, 'members'))
      if (m.status === 'removed' || m.purged) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const rate = mockRatePolicyOf(m.id)
      return rate ? { ...limitsView(m), rate_policy: rate } : limitsView(m)
    },
    'PATCH /gatex/team/members/:id/limits': (c, raw) => {
      const { m } = target(c, idOf(c, 'members'))
      const body = (raw ?? {}) as { concurrency?: unknown; rpm_limit?: unknown; platform_quotas?: unknown; limits_version?: unknown }
      if (body.limits_version !== undefined && (typeof body.limits_version !== 'string' || body.limits_version.length > 64)) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: limits_version')
      if (body.concurrency === undefined && body.rpm_limit === undefined && body.platform_quotas === undefined) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      const whole = (v: unknown, min: number) => typeof v === 'number' && Number.isInteger(v) && v >= min && v <= 1_000_000
      if (body.concurrency !== undefined && !whole(body.concurrency, 1)) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      if (body.rpm_limit !== undefined && !whole(body.rpm_limit, 0)) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      let next: MockQuota[] | null = null
      if (body.platform_quotas !== undefined && body.platform_quotas !== null) {
        if (!Array.isArray(body.platform_quotas)) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: platform_quotas')
        const seen = new Set<string>()
        const old = quotas.get(m.native_user_id) ?? []
        next = []
        for (const item of body.platform_quotas as Array<Record<string, unknown>>) {
          const platform = String(item.platform ?? '')
          if (!QUOTA_PLATFORM_IDS.includes(platform) || seen.has(platform)) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
          seen.add(platform)
          const lim = (k: string): number | null => {
            const v = item[k]
            if (v === null || v === undefined) return null
            if (typeof v !== 'number' || !Number.isFinite(v) || v < 0) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
            return v
          }
          const limits = { daily_limit_usd: lim('daily_limit_usd'), weekly_limit_usd: lim('weekly_limit_usd'), monthly_limit_usd: lim('monthly_limit_usd') }
          // A platform with no limit at all is not stored.
          if (limits.daily_limit_usd === null && limits.weekly_limit_usd === null && limits.monthly_limit_usd === null) continue
          const prior = old.find((x) => x.platform === platform)
          next.push({ platform, ...limits, daily_usage_usd: prior?.daily_usage_usd ?? 0, weekly_usage_usd: prior?.weekly_usage_usd ?? 0, monthly_usage_usd: prior?.monthly_usage_usd ?? 0 })
        }
      }
      if (m.status === 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      // Scope, self and validation are decided above; only then the version. One that is not the current one
      // means somebody else wrote in between: nothing is saved and the current item is the data. An absent or
      // empty version is an unversioned change and is not checked.
      if (typeof body.limits_version === 'string' && body.limits_version !== '' && body.limits_version !== versionOf(m.native_user_id)) fail(409, 'GATEX_LIMITS_CHANGED', "the member's limits were changed in the meantime; review the current values and try again", limitsView(m))
      const cur = rowLimits(m.native_user_id)
      if (typeof body.concurrency === 'number') cur.concurrency = body.concurrency
      if (typeof body.rpm_limit === 'number') cur.rpm = body.rpm_limit
      // REPLACES the whole set: a platform that was not sent is gone, with its usage.
      if (next) quotas.set(m.native_user_id, next)
      return limitsView(m)
    },
    'POST /gatex/team/members/:id/limits/reset-quota': (c, raw) => {
      const { m } = target(c, idOf(c, 'members'))
      const body = (raw ?? {}) as { platform?: string; window?: string }
      if (!body.platform || !body.window) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request')
      if (!QUOTA_PLATFORM_IDS.includes(body.platform) || !['daily', 'weekly', 'monthly'].includes(body.window)) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      const quota = (quotas.get(m.native_user_id) ?? []).find((x) => x.platform === body.platform)
      if (!quota) fail(404, 'GATEX_PLATFORM_QUOTA_NOT_FOUND', 'the member has no quota for this platform')
      quota[`${body.window as 'daily' | 'weekly' | 'monthly'}_usage_usd`] = 0
      // The version follows the LIMITS, not the usage: a reset does not move it.
      return limitsView(m)
    },

    /* ---- platform: people, settle, resolve (handlers_keys.go createUser / deleteUser / settleMember, handlers_admin.go) ---- */
    'POST /gatex/admin/users': (c, raw) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const body = (raw ?? {}) as { email?: string; display_name?: string; team_id?: number; role?: MemberRole }
      const email = String(body.email ?? '').trim().toLowerCase()
      const team = teams.find((x) => x.id === body.team_id)
      if (!team) fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: team_id')
      if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) fail(400, 'GATEX_INVALID_EMAIL', 'invalid email')
      if (persons.some((x) => x.email === email)) fail(409, 'GATEX_PERSON_EXISTS', 'a person with this email already exists')
      if (team.status !== 'active') fail(409, 'GATEX_TEAM_DISABLED', 'the team is disabled')
      const p: MPerson = { id: seq.person++, email, display_name: String(body.display_name ?? '').trim(), status: 'active', must_change_password: true }
      persons.push(p)
      const id = seq.member++
      const m: MMember = { id, team_id: team.id, gatex_user_id: p.id, role: body.role ?? 'team_member', status: 'active', native_user_id: nativeOf(id), created_at: NOW(), updated_at: NOW() }
      members.push(m)
      balances.set(m.native_user_id, 0)
      return new MockReply(201, { code: 0, message: 'success', data: { member: m, person: p, new_person: true, reactivated: false, temp_password: `New-${Math.random().toString(36).slice(2, 10)}A1` } })
    },
    'DELETE /gatex/admin/users/:id': (c) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const p = persons.find((x) => x.id === idOf(c, 'users'))
      if (!p) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const own = members.filter((m) => m.gatex_user_id === p.id && !m.purged)
      if (own.some((m) => isUpstreamAdmin(m) && isPlatformRow(m))) fail(409, 'GATEX_PLATFORM_ADMIN_HOLDER', 'a platform administrator cannot be demoted, disabled or removed through GateX')
      if (own.some((m) => m.status !== 'removed')) fail(409, 'GATEX_PERSON_HAS_MEMBERSHIPS', 'the person still has memberships; remove them first')
      const held = own.filter((m) => (balances.get(m.native_user_id) ?? 0) !== 0).map(heldOf)
      if (held.length > 0) fail(409, 'GATEX_PERSON_HAS_BALANCE', 'a removed membership still holds balance; reclaim it first', { held })
      if (p.email.includes('failing')) {
        fail(500, 'GATEX_PURGE_INCOMPLETE', 'the team purge is incomplete; run it again or reconcile', { purged: [], failed: own.slice(0, 1).map((m) => ({ member_id: m.id, native_user_id: m.native_user_id, reason: 'PROJECTION_FAILED', disabled: false, exposed: false })) })
      }
      for (const m of own) m.purged = true
      persons = persons.filter((x) => x !== p)
      return { purged: own.map((m) => m.id), failed: [] }
    },
    'POST /gatex/admin/members/:id/settle': (c) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const m = memberById(idOf(c, 'members'))
      if (!m) fail(404, 'GATEX_NOT_FOUND', 'not found')
      if (m.status !== 'removed') fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      if ((frozen.get(m.id) ?? 0) !== 0) fail(409, 'GATEX_MEMBER_HAS_FROZEN_BALANCE', 'the member has a frozen balance that has not settled yet; try again later', { held: [heldOf(m)] })
      const bal = balances.get(m.native_user_id) ?? 0
      balances.set(m.native_user_id, 0)
      if (bal === 0) return { direction: 'none', amount: 0 }
      if (bal > 0) balances.set(a.nativeId, +((balances.get(a.nativeId) ?? 0) + bal).toFixed(8))
      ledger.push({ id: seq.ledger++, kind: bal > 0 ? 'reclaim' : 'mint', amount: Math.abs(bal), notes: 'gatex:settle', created_at: NOW(), actor_member_id: a.memberId, from: bal > 0 ? m.native_user_id : null, to: bal > 0 ? a.nativeId : m.native_user_id, actor_external: false, from_external: false, to_external: false, actorNative: a.nativeId, sig: `settle|${m.id}` })
      return { direction: bal > 0 ? 'reclaimed' : 'covered', amount: Math.abs(bal) }
    },
    'GET /gatex/admin/native-users/resolve': (c) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const raw = q(c).ids
      if (raw === undefined) fail(400, 'GATEX_INVALID_REQUEST', 'ids is required')
      const ids = String(raw).trim() === '' ? [] : String(raw).split(',').map((s) => s.trim())
      if (ids.some((s) => !/^-?\d+$/.test(s))) fail(400, 'GATEX_INVALID_REQUEST', 'invalid ids')
      if (ids.length > 200) fail(400, 'GATEX_INVALID_REQUEST', 'too many ids')
      const resolved: unknown[] = []
      const unknown: number[] = []
      for (const id of [...new Set(ids.map(Number))]) {
        const m = members.find((x) => x.native_user_id === id)
        const p = m && persons.find((x) => x.id === m.gatex_user_id)
        const t = m && teams.find((x) => x.id === m.team_id)
        if (!m || !p || !t) {
          unknown.push(id)
          continue
        }
        resolved.push({
          native_user_id: id,
          member_id: m.id,
          member_status: m.status,
          member_purged: !!m.purged,
          person: { id: p.id, email: p.email, display_name: p.display_name, deleted: false },
          team: { id: t.id, code: t.code, name: t.name, path: t.path, deleted: t.deleted }
        })
      }
      return { resolved, unknown }
    },
    'GET /gatex/admin/native-users/search': (c) => {
      if (!ctx.actor(c).platform) fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
      const needle = String(q(c).q ?? '').trim().toLowerCase()
      if ([...needle].length > 100) fail(400, 'GATEX_INVALID_INPUT', 'invalid input')
      if (!needle) return []
      const gone = (m: (typeof members)[number]) => m.status === 'removed' || !!m.purged
      return members
        .map((m) => ({ m, p: persons.find((x) => x.id === m.gatex_user_id), t: teams.find((x) => x.id === m.team_id) }))
        .filter((x): x is { m: (typeof members)[number]; p: (typeof persons)[number]; t: (typeof teams)[number] } => !!x.p && !!x.t)
        .filter(({ p, t }) => [p.email, p.display_name, `${t.code}-${p.email}`].some((s) => s.toLowerCase().includes(needle)))
        .sort((a, b) => Number(gone(a.m)) - Number(gone(b.m)) || a.p.email.localeCompare(b.p.email) || a.m.native_user_id - b.m.native_user_id)
        .slice(0, 30)
        .map(({ m, p, t }) => ({
          native_user_id: m.native_user_id,
          email: `${t.code}-${p.email}`,
          deleted: false,
          resolved: {
            native_user_id: m.native_user_id,
            member_id: m.id,
            member_status: m.status,
            member_purged: !!m.purged,
            person: { id: p.id, email: p.email, display_name: p.display_name, deleted: false },
            team: { id: t.id, code: t.code, name: t.name, path: t.path, deleted: t.deleted }
          }
        }))
    },
    'POST /gatex/admin/members/:id/mint': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_FORBIDDEN', 'forbidden')
      const body = (raw ?? {}) as Record<string, unknown>
      return movement(c, body, 'mint', idOf(c, 'members'))
    },
    'POST /gatex/admin/members/:id/deduct': (c, raw) => {
      const a = ctx.actor(c)
      if (!a.platform) fail(403, 'GATEX_FORBIDDEN', 'forbidden')
      const body = (raw ?? {}) as Record<string, unknown>
      return movement(c, body, 'deduct', idOf(c, 'members'))
    },
    /** Test hook: the balance of an upstream row. */
    'GET /__mock/balance': () => Object.fromEntries(balances)
  }
  return routes
}

/* ---- for the usage-record, trend and model routes (teamUsageData.ts) ---- */

export interface MockUsageMember {
  member_id: number
  native_user_id: number
  email: string
  display_name: string
  status: string
  team: { id: number; code: string; name: string; path: string }
  /** The row is an upstream administrator's (hidden from team admins). */
  upstreamAdmin: boolean
}

const upstreamAdminRow = (m: MMember) => people.some((p) => p.upstream_role === 'admin' && p.members.some((x) => x.member_id === m.id))

function usageMember(m: MMember): MockUsageMember {
  const t = teams.find((x) => x.id === m.team_id)!
  const p = person(m.gatex_user_id)
  return { member_id: m.id, native_user_id: m.native_user_id, email: p.email, display_name: p.display_name, status: m.status, team: { id: t.id, code: t.code, name: t.name, path: t.path }, upstreamAdmin: upstreamAdminRow(m) }
}

/** The path where the actor's scope starts. */
export const mockScopePath = (a: TeamActor): string => (a.platform ? '/1/' : team(a.teamId)?.path ?? '/-/')

/**
 * usage.scopeIDs: the member rows a usage query of `teamId` covers (removed ones included; upstream-admin
 * rows only for the platform). `null` = the team does not exist or lies outside the actor's scope.
 */
export function mockUsageScope(a: TeamActor, teamId: number, subtree: boolean): MockUsageMember[] | null {
  const t = team(teamId)
  if (!t || !inScope(mockScopePath(a), t.path)) return null
  return members
    .filter((m) => {
      const mt = teams.find((x) => x.id === m.team_id)!
      return !m.purged && (subtree ? mt.path.startsWith(t.path) : mt.id === t.id) && (a.platform || !upstreamAdminRow(m))
    })
    .map(usageMember)
}

/** Every member row (the platform-wide list), and one by id. */
export const mockAllUsageMembers = (): MockUsageMember[] => members.filter((m) => !m.purged).map(usageMember)
export const mockUsageMember = (memberId: number): MockUsageMember | null => {
  const m = memberById(memberId)
  return m ? usageMember(m) : null
}

/** 限流策略 bindings (rateData.ts): the key and the member row that owns it (null: no such key). */
export function mockKeyOwner(keyId: number): { key: { id: number; name: string }; member: MockUsageMember } | null {
  for (const m of members) {
    if (m.purged) continue
    const k = keysOf(m.id).find((x) => x.id === keyId)
    if (k) return { key: { id: k.id, name: k.name }, member: usageMember(m) }
  }
  return null
}

/** 模型授权 (modelGrantsData.ts): a member row as the grant routes read it (null: no such row). */
export function mockGrantMember(memberId: number): { member_id: number; email: string; display_name: string; team_id: number; team_name: string; team_path: string; removed: boolean; status: string; effective: boolean } | null {
  const m = memberById(memberId)
  if (!m) return null
  const v = view(m)
  return { member_id: m.id, email: v.person.email, display_name: v.person.display_name, team_id: m.team_id, team_name: v.team.name, team_path: v.team.path, removed: m.status === 'removed' || !!m.purged, status: m.status, effective: v.effective_status === 'active' }
}

/** The actor's own balance (upstream /auth/me `balance`). */
export const balanceOf = (nativeId: number): number => balances.get(nativeId) ?? 0
export const teamPlatformRow = (memberId: number): boolean => isPlatformRow(memberById(memberId)!)
export const mockLimitsViewOfMember = (memberId: number): MemberLimits | null => {
  const m = memberById(memberId)
  return m && !m.purged && m.status !== 'removed' ? limitsView(m) : null
}
export const mockTeamKeyView = (keyId: number): TeamKey | null => {
  for (const m of members) {
    if (m.purged) continue
    const k = keysOf(m.id).find((x) => x.id === keyId)
    if (k) return keyView(k, m)
  }
  return null
}
