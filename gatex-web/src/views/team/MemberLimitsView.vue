<template>
  <Page>
    <TeamTabs />

    <PageHeader>
      <template #scope>
        <div class="flex flex-wrap items-center gap-3">
          <div class="w-[260px] max-w-full">
            <TeamPicker id="limits-team" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
          </div>
          <span v-if="session.isPlatformAdmin && qosModeHint" class="text-caption text-fg-muted" data-test="limits-qos-mode">{{ qosModeHint }}</span>
        </div>
      </template>
    </PageHeader>

    <QueryFilter @search="list.search" @reset="list.reset(['team'])">
      <QueryField :label="t('team.members.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('limitsView.memberLimits.keywordPlaceholder')" autocomplete="off" data-test="limits-search">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('limitsView.memberLimits.filterLabel')">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :aria-label="t('limitsView.memberLimits.filterLabel')"
            :model-value="list.filters.governance"
            :options="governanceOptions"
            :searchable="false"
            data-test="limits-governance-filter"
            @update:model-value="(v) => list.apply({ governance: v as MemberLimitsGovernanceFilter })"
          />
        </template>
      </QueryField>
      <QueryField label-hidden>
        <template #default="{ id }">
          <label class="gx-check-label h-ctl">
            <input :id="id" type="checkbox" :checked="list.filters.subtree" class="gx-checkbox" data-test="subtree" @change="list.apply({ subtree: ($event.target as HTMLInputElement).checked })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </template>
      </QueryField>
    </QueryFilter>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="limits-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-member="{ row }">
          <div class="flex items-center gap-2">
            <div class="min-w-0">
              <div class="flex items-center gap-1.5">
                <p class="truncate font-medium text-fg">{{ row.person.display_name || row.person.email }}</p>
                <GxTag v-if="session.isPlatformAdmin && (row as MemberLimits).governance?.qos_enabled && (row as MemberLimits).governance?.is_vip" tone="warning" data-test="limit-vip">VIP</GxTag>
              </div>
              <p v-if="row.person.display_name" class="truncate text-caption text-fg-muted">{{ row.person.email }}</p>
            </div>
            <GxTag v-if="displayStatus(row as MemberLimits) !== 'active'" :tone="displayStatus(row as MemberLimits) === 'removed' ? 'danger' : 'warning'" data-test="limit-member-status">{{ t(`team.memberStatus.${displayStatus(row as MemberLimits)}`) }}</GxTag>
          </div>
        </template>
        <template #cell-team="{ row }">{{ row.team.name }}</template>
        <template #cell-concurrency="{ row }">
          <div class="space-y-0.5 tabular-nums">
            <div class="font-medium text-fg" data-test="limit-concurrency">
              {{ formatConcPlain(effOf(row as MemberLimits).effectiveConcurrency) }}
            </div>
            <div class="text-caption text-fg-muted">{{ concSub(row as MemberLimits) }}</div>
          </div>
        </template>
        <template #cell-rate="{ row }">
          <div class="space-y-0.5 tabular-nums">
            <div class="flex flex-wrap items-center gap-1.5 whitespace-nowrap">
              <span class="font-medium text-fg" data-test="limit-rate-summary">{{ rateSummary(row as MemberLimits) }}</span>
              <GxTag v-if="effOf(row as MemberLimits).extraWindowCount > 0" tone="neutral">
                {{ t('limitsView.memberLimits.extraWindows', { n: effOf(row as MemberLimits).extraWindowCount }) }}
              </GxTag>
              <GxTag v-if="(row as MemberLimits).governance?.active_schedule_name" tone="warning">
                {{ t('limitsView.memberLimits.peakTag') }}
              </GxTag>
            </div>
            <div class="flex flex-wrap items-center gap-1.5 text-caption">
              <span v-if="effOf(row as MemberLimits).rpmCappedByBase" class="text-warning-700" data-test="limit-rpm-conflict">
                {{ t('limitsView.memberLimits.cappedByBase', { limit: effOf(row as MemberLimits).policy60sLimit }) }}
              </span>
              <span v-if="(row as MemberLimits).rate_policy" class="text-fg-muted" data-test="limit-rate-policy">
                {{ (row as MemberLimits).rate_policy!.name }}{{ (row as MemberLimits).rate_policy!.source === 'default' ? t('limitsView.memberLimits.defaultTag') : '' }}
              </span>
              <span v-else-if="!effOf(row as MemberLimits).rpmCappedByBase" class="text-fg-muted" data-test="limit-rate-policy">{{ t('limits.unlimited') }}</span>
              <GxTag v-if="(row as MemberLimits).platform_quotas.length > 0" tone="neutral" data-test="limit-quotas-count">
                {{ t('limitsView.memberLimits.quotasCount', { n: (row as MemberLimits).platform_quotas.length }) }}
              </GxTag>
            </div>
          </div>
        </template>
        <template #cell-keys="{ row }">
          <div v-if="(row as MemberLimits).governance" class="space-y-0.5 tabular-nums" data-test="limit-keys">
            <div class="font-medium text-fg">{{ t('limitsView.memberLimits.keysCount', { n: (row as MemberLimits).governance!.key_count }) }}</div>
            <div class="text-caption" :class="(row as MemberLimits).governance!.custom_rule_key_count > 0 ? 'text-brand-600' : 'text-fg-muted'">
              {{ (row as MemberLimits).governance!.custom_rule_key_count > 0
                ? t('limitsView.memberLimits.keysCustomCount', { n: (row as MemberLimits).governance!.custom_rule_key_count })
                : t('limitsView.memberLimits.keysAllInherited') }}
            </div>
          </div>
          <span v-else class="text-fg-muted">-</span>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <GxButton
              variant="text"
              size="sm"
              :aria-label="t('limitsView.memberLimits.viewGovernance')"
              :title="t('limitsView.memberLimits.viewGovernance')"
              data-test="limit-view"
              @click="openMemberDrawer(row as MemberLimits)"
            >
              <template #icon><GxIcon name="eye" /></template>
            </GxButton>
            <span v-if="blocked(row as MemberLimits)" class="max-w-[200px] text-caption text-fg-muted" data-test="limit-blocked">{{ blocked(row as MemberLimits) }}</span>
            <GxButton v-else variant="text" size="sm" :aria-label="t('limits.edit')" :title="t('limits.edit')" data-test="limit-edit" @click="openEdit(row as MemberLimits)">
              <template #icon><GxIcon name="pencil" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="list.error.value" :filtered="hasFilters" :title="t('team.members.empty')" @retry="list.reload" @reset="list.reset(['team'])" />
        </template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <AdminMemberGovernanceDrawer
      :show="memberDrawer.open"
      :member-id="memberDrawer.memberId"
      :initial-tab="memberDrawer.tab"
      :editable="memberDrawer.editable"
      @close="memberDrawer.open = false"
      @edit="onDrawerEdit"
      @drill-key="onDrillKey"
    />

    <AdminKeyGovernanceDrawer
      :show="drillDrawer.open"
      :key-id="drillDrawer.keyId"
      :back-label="drillDrawer.memberName"
      @close="drillDrawer.open = false"
      @back="onDrillBack"
    />

    <LimitsDialog :show="edit.open" :member-id="edit.row?.id ?? null" :label="edit.row?.person.email ?? ''" @close="edit.open = false" @saved="onSaved" @changed="() => list.reload()" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { listTeamLimits, type MemberLimits } from '@/api/limits'
import type { MemberLimitsGovernanceFilter } from '@/api/limitsGovernance'
import { GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxTag, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { displayStatus, Page, PageHeader, QueryField, QueryFilter, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import AdminKeyGovernanceDrawer from '@/views/keys/AdminKeyGovernanceDrawer.vue'
import { computeMemberEffectiveView, formatAdminTokens, formatConcPlain, formatWindowUnitShort } from '@/views/keys/limitsBottleneck'
import AdminMemberGovernanceDrawer from './AdminMemberGovernanceDrawer.vue'
import LimitsDialog from './LimitsDialog.vue'
import TeamTabs from './TeamTabs.vue'

/**
 * 团队管理 · 成员限额 (team administrators in their scope; the platform administrator at any team):
 * one authoritative effective concurrency and rate per member, key override counts, and drill-down drawers.
 */
const { t } = useI18n()
const session = useSessionStore()
const scope = useTeamScope()

const GOV_FILTERS = ['explicit_policy', 'vip', 'conflict'] as const
const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)

const list = useListPage({
  fields: {
    team: idField(),
    subtree: boolField(),
    search: textField('', { maxLength: 100 }),
    governance: enumField(GOV_FILTERS)
  },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listTeamLimits(
      filters.team ?? ownTeamId.value,
      {
        subtree: filters.subtree,
        ...(filters.search.trim() ? { q: filters.search.trim() } : {}),
        ...(filters.governance ? { governance: filters.governance } : {}),
        page,
        page_size: pageSize
      },
      signal
    )
    return { items: res.items, total: res.total }
  }
})
const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id })
const hasFilters = computed(() => {
  const a = list.applied.value
  return !!a.search || !!a.governance || a.subtree
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const qosModeHint = computed(() => {
  if (!session.isPlatformAdmin) return ''
  const first = list.items.value[0]?.governance
  if (!first) return ''
  return first.qos_enabled ? t('limitsView.memberLimits.modeOn') : t('limitsView.memberLimits.modeOff')
})

const governanceOptions = computed(() =>
  session.isPlatformAdmin
    ? [
        { value: '', label: t('limitsView.memberLimits.filterAll') },
        { value: 'explicit_policy', label: t('limitsView.memberLimits.filterExplicit') },
        { value: 'vip', label: t('limitsView.memberLimits.filterVip') },
        { value: 'conflict', label: t('limitsView.memberLimits.filterConflict') }
      ]
    : [
        { value: '', label: t('limitsView.memberLimits.filterAll') },
        { value: 'explicit_policy', label: t('limitsView.memberLimits.filterExplicit') },
        { value: 'conflict', label: t('limitsView.memberLimits.filterConflict') }
      ]
)

const columns = computed<Column[]>(() => [
  { key: 'member', label: t('usage.col.member') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'concurrency', label: t('limitsView.memberLimits.colConcurrency') },
  { key: 'rate', label: t('limitsView.memberLimits.colRate') },
  { key: 'keys', label: t('limitsView.memberLimits.colKeys') },
  { key: 'actions', label: t('team.col.actions') }
])

const effOf = (m: MemberLimits) => computeMemberEffectiveView(m)

function concSub(m: MemberLimits): string {
  const eff = effOf(m)
  if (!session.isPlatformAdmin) return t('limitsView.memberLimits.accountConcSub')
  if (!eff.qosEnabled) return t('limitsView.memberLimits.baseConcurrency')
  const qName = m.governance?.queue_name || m.governance?.queue_code || ''
  return eff.effectiveConcurrency === 0 ? t('limitsView.memberLimits.queueConstrained', { queue: qName }) : qName
}

function rateSummary(m: MemberLimits): string {
  const eff = effOf(m)
  const req = eff.shortestReq
    ? `${eff.shortestReq.limit} ${formatWindowUnitShort(eff.shortestReq.window_seconds, false)}`
    : t('limitsView.memberLimits.reqUnlimited')
  const tok = eff.shortestTok
    ? `${formatAdminTokens(eff.shortestTok.limit)} ${formatWindowUnitShort(eff.shortestTok.window_seconds, true)}`
    : t('limitsView.memberLimits.tokenUnlimited')
  return `${req} · ${tok}`
}

/**
 * Why this row cannot be edited (shown in place of the button): a team administrator's own limits are set
 * by the administrator above them (403 GATEX_SELF_TARGET); a removed member's row is closed (409).
 */
function blocked(m: MemberLimits): string | undefined {
  if (m.id === selfMemberId.value && !session.isPlatformAdmin) return t('limits.blocked.self')
  if (m.status === 'removed') return t('team.members.removedRow')
  return undefined
}

const memberDrawer = reactive<{ open: boolean; memberId: number | null; tab: 'overview' | 'keys'; editable: boolean }>({
  open: false,
  memberId: null,
  tab: 'overview',
  editable: false
})
const drillDrawer = reactive<{ open: boolean; keyId: number | null; memberId: number | null; memberName: string }>({
  open: false,
  keyId: null,
  memberId: null,
  memberName: ''
})

function openMemberDrawer(m: MemberLimits): void {
  memberDrawer.memberId = m.id
  memberDrawer.tab = 'overview'
  memberDrawer.editable = !blocked(m)
  memberDrawer.open = true
}
function onDrillKey(keyId: number, memberName: string): void {
  drillDrawer.memberId = memberDrawer.memberId
  drillDrawer.memberName = memberName
  drillDrawer.keyId = keyId
  memberDrawer.open = false
  drillDrawer.open = true
}
function onDrillBack(): void {
  drillDrawer.open = false
  if (drillDrawer.memberId !== null) {
    memberDrawer.memberId = drillDrawer.memberId
    memberDrawer.tab = 'keys'
    memberDrawer.open = true
  }
}
function onDrawerEdit(m: MemberLimits): void {
  memberDrawer.open = false
  openEdit(m)
}

const edit = reactive<{ open: boolean; row: MemberLimits | null }>({ open: false, row: null })
function openEdit(m: MemberLimits): void {
  edit.row = m
  edit.open = true
}
async function onSaved(): Promise<void> {
  edit.open = false
  await list.reload()
}
</script>
