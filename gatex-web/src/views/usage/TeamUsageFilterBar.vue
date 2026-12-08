<template>
  <QueryFilter @search="emit('search')" @reset="onReset">
    <QueryField :label="t('team.members.team')">
      <template #default="{ id }">
        <TeamPicker :id="id" :model-value="teamId" :teams="teams" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
      </template>
    </QueryField>
    <QueryField :label="t('usage.filter.range')">
      <template #default>
        <GxDateRangePicker :start-date="range.from" :end-date="range.to" @change="onRange" />
        <p v-if="rangeError" class="gx-form-error" data-test="range-error">{{ rangeError }}</p>
      </template>
    </QueryField>
    <!-- AIStack's first row: the time, 请求 ID, 响应 ID; whose calls they are is under 更多筛选 with the rest. -->
    <QueryField :label="t('usage.filter.requestId')">
      <template #default="{ id }">
        <GxInput :id="id" :model-value="filters.request" :placeholder="t('usageAll.filter.request')" autocomplete="off" data-test="request-filter" @update:model-value="(v) => emit('draft', { request: String(v) })" />
      </template>
    </QueryField>
    <QueryField v-if="mode === 'calls'" :label="t('usageAll.filter.response')">
      <template #default="{ id }">
        <GxInput :id="id" :model-value="filters.response ?? ''" :placeholder="t('usageAll.filter.responseHint')" :maxlength="RESPONSE_ID_MAX" autocomplete="off" data-test="response-filter" @update:model-value="(v) => emit('draft', { response: String(v) })" />
      </template>
    </QueryField>
    <!-- 错误请求: the status the client got, in place of the response id (a failed request has none). -->
    <QueryField v-else :label="t('usageAll.filter.status')">
      <template #default="{ id }">
        <GxSelect :id="id" :aria-label="t('usageAll.filter.status')" :model-value="filters.status ?? null" :options="statusOptions" :placeholder="t('usageAll.filter.status')" :searchable="false" clearable data-test="status-filter" @update:model-value="(v) => emit('apply', { status: typeof v === 'number' ? v : null })" />
      </template>
    </QueryField>
    <template #more>
      <QueryField :label="t('usage.filter.member')" :active="filters.member !== null">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :aria-label="t('usage.filter.member')"
            :model-value="filters.member"
            :options="memberOptions"
            :placeholder="t('usageAll.filter.userAll')"
            :loading="members.loading"
            remote
            clearable
            data-test="member-filter"
            @search="searchMembers"
            @update:model-value="(v) => emit('apply', { member: typeof v === 'number' ? v : null, key: null })"
          />
        </template>
      </QueryField>
      <!-- A key is picked among the member's keys: the field is there once a member is (or a link names a key). -->
      <QueryField v-if="filters.member !== null || filters.key !== null" :label="t('usageAll.filter.key')" :active="filters.key !== null">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :aria-label="t('usageAll.filter.key')"
            :model-value="filters.key"
            :options="keyOptions"
            :placeholder="t('usageAll.filter.keyAll')"
            :loading="keys.loading"
            :searchable="false"
            clearable
            data-test="key-filter"
            @update:model-value="(v) => emit('apply', { key: typeof v === 'number' ? v : null })"
          />
        </template>
      </QueryField>
      <QueryField label-hidden :active="filters.subtree">
        <template #default="{ id }">
          <label class="gx-check-label h-ctl">
            <input :id="id" type="checkbox" :checked="filters.subtree" class="gx-checkbox" data-test="subtree" @change="emit('apply', { subtree: ($event.target as HTMLInputElement).checked, member: null, key: null })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </template>
      </QueryField>
      <QueryField :label="t('usage.filter.model')" :active="filters.model !== ''">
        <template #default="{ id }">
          <GxInput :id="id" :model-value="filters.model" :placeholder="t('usage.filter.modelExact')" autocomplete="off" @update:model-value="(v) => emit('draft', { model: String(v) })" />
        </template>
      </QueryField>
      <template v-if="mode === 'calls'">
        <QueryField :label="t('usage.filter.kind')" :active="!!filters.stream">
          <template #default="{ id }">
            <GxSelect :id="id" :aria-label="t('usage.filter.kind')" :model-value="filters.stream ?? ''" :options="streamChoices" :searchable="false" @update:model-value="(v) => emit('apply', { stream: v })" />
          </template>
        </QueryField>
        <QueryField :label="t('usage.filter.billing')" :active="!!filters.billing">
          <template #default="{ id }">
            <GxSelect :id="id" :aria-label="t('usage.filter.billing')" :model-value="filters.billing ?? ''" :options="billingChoices" :searchable="false" @update:model-value="(v) => emit('apply', { billing: v })" />
          </template>
        </QueryField>
      </template>
    </template>
    <template v-if="$slots.extra" #extra><slot name="extra" /></template>
  </QueryFilter>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { listMembers, memberKeys } from '@/api/team'
import type { TeamListItem } from '@/api/types'
import { GxDateRangePicker, GxInput, GxSelect } from '@/components/base'
import { decodeEntities, QueryField, QueryFilter, TeamPicker } from '@/components/house'
import { effectiveRange, rangeDays, RESPONSE_ID_MAX, TEAM_RANGE_MAX_DAYS, type TeamErrorFilterValues, type TeamUsageFilterValues } from './usageFilters'

/** What both team lists filter on, and what only one of them does (calls: response, stream, billing; errors: status). */
type TeamFilterDraft = Pick<TeamUsageFilterValues, 'team' | 'subtree' | 'range' | 'member' | 'key' | 'model' | 'request'> &
  Partial<Pick<TeamUsageFilterValues, 'response' | 'stream' | 'billing'>> &
  Partial<Pick<TeamErrorFilterValues, 'status'>>

/**
 * The filter bar of the team call list (`calls`) and of the team's failed requests (`errors`). Team, range, 含下级,
 * member and status apply at once; the request id and the model (both exact matches on the server) and the response
 * id (a part of it) are typed and applied by 搜索.
 */
const props = withDefaults(defineProps<{
  /** The draft of the list page (useListPage `filters`). */
  filters: TeamFilterDraft
  /** The teams of the actor's scope. */
  teams: TeamListItem[]
  /** The team in use while the filter names none. */
  ownTeamId: number
  mode?: 'calls' | 'errors'
}>(), { mode: 'calls' })
const emit = defineEmits<{
  (e: 'search'): void
  /** 重置: everything but the picked team. */
  (e: 'reset'): void
  /** Commit these fields (and the rest of the draft) now. */
  (e: 'apply', patch: Record<string, unknown>): void
  /** Edit the draft only; 搜索 commits it. */
  (e: 'draft', patch: Record<string, unknown>): void
}>()
const { t } = useI18n()

const teamId = computed(() => props.filters.team ?? props.ownTeamId)
const range = computed(() => effectiveRange(props.filters.range))
const rangeError = ref('')

// A member belongs to one team: another team (or scope) starts without a member filter.
const onTeam = (id: number | null) => emit('apply', { team: id === null || id === props.ownTeamId ? null : id, member: null, key: null })

function onRange(r: { startDate: string; endDate: string }): void {
  rangeError.value = ''
  if (rangeDays(r.startDate, r.endDate) > TEAM_RANGE_MAX_DAYS) {
    rangeError.value = t('team.usage.rangeTooLarge', { max: TEAM_RANGE_MAX_DAYS })
    return
  }
  emit('apply', { range: { from: r.startDate, to: r.endDate } })
}

function onReset(): void {
  rangeError.value = ''
  emit('reset')
}

/*
 * ---- member filter: searched on the server (GET /teams/:id/members?q=), the first 20 matches ----
 * Removed members are offered too: their calls are still in the list.
 */
const members = reactive<{ loading: boolean; rows: Array<{ value: number; label: string }> }>({ loading: false, rows: [] })
/** Every member name seen so far, by member id. */
const names = reactive<Record<number, string>>({})
let memberController: AbortController | null = null

async function searchMembers(q: string): Promise<void> {
  memberController?.abort()
  const mine = (memberController = new AbortController())
  members.loading = true
  try {
    const res = await listMembers(teamId.value, { q: q || undefined, subtree: props.filters.subtree, status: 'all', page: 1, page_size: 20 }, mine.signal)
    if (mine.signal.aborted) return
    members.rows = res.items.map((m) => ({ value: m.id, label: m.person.display_name ? `${m.person.display_name}（${m.person.email}）` : m.person.email }))
    for (const m of members.rows) names[m.value] = m.label
  } catch {
    if (!mine.signal.aborted) members.rows = []
  } finally {
    if (!mine.signal.aborted) members.loading = false
  }
}
watch(() => [teamId.value, props.filters.subtree], () => void searchMembers(''), { immediate: true })
onBeforeUnmount(() => memberController?.abort())

/** The picked member stays selectable (and named) when the current search does not hold it. */
const memberOptions = computed(() => {
  const picked = props.filters.member
  if (picked === null || members.rows.some((m) => m.value === picked)) return members.rows
  return [{ value: picked, label: names[picked] ?? t('usage.filter.memberId', { id: picked }) }, ...members.rows]
})

/*
 * ---- key filter: the picked member's keys (GET /members/:id/keys, the first 100) ----
 * A key the list does not hold (deleted, or named by a link without its member) is shown by its id.
 */
const keys = reactive<{ loading: boolean; rows: Array<{ value: number; label: string }> }>({ loading: false, rows: [] })
let keyController: AbortController | null = null
async function loadKeys(member: number | null): Promise<void> {
  keyController?.abort()
  keys.rows = []
  if (member === null) {
    keys.loading = false
    return
  }
  const mine = (keyController = new AbortController())
  keys.loading = true
  try {
    const res = await memberKeys(member, { page: 1, page_size: 100 }, mine.signal)
    if (mine.signal.aborted) return
    keys.rows = res.items.map((k) => ({ value: k.id, label: decodeEntities(k.name) }))
  } catch {
    if (!mine.signal.aborted) keys.rows = []
  } finally {
    if (!mine.signal.aborted) keys.loading = false
  }
}
watch(() => props.filters.member, (m) => void loadKeys(m), { immediate: true })
onBeforeUnmount(() => keyController?.abort())
const keyOptions = computed(() => {
  const picked = props.filters.key
  if (picked === null || keys.rows.some((k) => k.value === picked)) return keys.rows
  return [{ value: picked, label: t('usage.filter.keyId', { id: picked }) }, ...keys.rows]
})

const all = { value: '', label: t('usage.filter.all') }
const streamChoices = computed(() => [all, { value: '1', label: t('usage.kind.stream') }, { value: '0', label: t('usage.filter.notStream') }])
const billingChoices = computed(() => [all, { value: '0', label: t('usage.billing.balance') }, { value: '1', label: t('usage.billing.subscription') }])
/** The usual statuses of a failed request, as the platform 错误请求 list offers them. */
const USUAL_CODES = [400, 401, 403, 404, 409, 413, 422, 429, 500, 502, 503, 504, 529]
const statusOptions = computed(() => USUAL_CODES.map((c) => ({ value: c, label: String(c) })))
</script>
