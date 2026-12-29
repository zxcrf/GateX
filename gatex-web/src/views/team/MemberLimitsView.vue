<template>
  <Page>
    <TeamTabs />

    <PageHeader>
      <template #scope>
        <div class="flex flex-wrap items-center gap-4">
          <div class="w-[260px] max-w-full">
            <TeamPicker id="limits-team" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
          </div>
          <label class="gx-check-label h-ctl">
            <input type="checkbox" :checked="list.filters.subtree" class="gx-checkbox" data-test="subtree" @change="list.apply({ subtree: ($event.target as HTMLInputElement).checked })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </div>
      </template>
    </PageHeader>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="limits-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-member="{ row }">
          <div class="flex items-center gap-2">
            <div class="min-w-0">
              <p class="truncate font-medium text-fg">{{ row.person.display_name || row.person.email }}</p>
              <p v-if="row.person.display_name" class="truncate text-caption text-fg-muted">{{ row.person.email }}</p>
            </div>
            <GxTag v-if="displayStatus(row as MemberLimits) !== 'active'" :tone="displayStatus(row as MemberLimits) === 'removed' ? 'danger' : 'warning'" data-test="limit-member-status">{{ t(`team.memberStatus.${displayStatus(row as MemberLimits)}`) }}</GxTag>
          </div>
        </template>
        <template #cell-team="{ row }">{{ row.team.name }}</template>
        <template #cell-concurrency="{ row }">
          <span v-if="row.concurrency > 0" class="tabular-nums" data-test="limit-concurrency">{{ formatNumber(row.concurrency) }}</span>
          <span v-else class="text-fg-muted" data-test="limit-concurrency">{{ t('limits.unlimited') }}</span>
        </template>
        <template #cell-rpm="{ row }">
          <span v-if="row.rpm_limit > 0" class="tabular-nums" data-test="limit-rpm">{{ formatNumber(row.rpm_limit) }}</span>
          <span v-else class="text-fg-muted" data-test="limit-rpm">{{ t('limits.unlimited') }}</span>
        </template>
        <template #cell-rate="{ row }">
          <span v-if="(row as MemberLimits).rate_policy" class="inline-flex items-center gap-1.5 whitespace-nowrap" data-test="limit-rate-policy">
            {{ (row as MemberLimits).rate_policy!.name }}
            <GxTag v-if="(row as MemberLimits).rate_policy!.source === 'default'" tone="neutral">{{ t('rate.defaultTag') }}</GxTag>
          </span>
          <span v-else class="text-fg-muted" data-test="limit-rate-policy">{{ t('limits.unlimited') }}</span>
        </template>
        <template #cell-quotas="{ row }">
          <ul v-if="(row as MemberLimits).platform_quotas.length" class="space-y-1" data-test="limit-quotas">
            <li v-for="q in (row as MemberLimits).platform_quotas" :key="q.platform" class="flex flex-wrap gap-x-3">
              <span class="font-medium text-fg">{{ platformLabel(q.platform) }}</span>
              <span v-for="w in windowsOf(q)" :key="w.key" class="whitespace-nowrap tabular-nums text-fg-muted">{{ w.label }} {{ usageMoney(w.usage) }} / {{ formatMoney(w.limit) }}</span>
            </li>
          </ul>
          <span v-else class="text-fg-muted">{{ t('limits.unlimited') }}</span>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <span v-if="blocked(row as MemberLimits)" class="max-w-[200px] text-caption text-fg-muted" data-test="limit-blocked">{{ blocked(row as MemberLimits) }}</span>
            <GxButton v-else variant="text" size="sm" :aria-label="t('limits.edit')" :title="t('limits.edit')" data-test="limit-edit" @click="openEdit(row as MemberLimits)">
              <template #icon><GxIcon name="pencil" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="list.error.value" :title="t('team.members.empty')" @retry="list.reload" />
        </template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <LimitsDialog :show="edit.open" :member-id="edit.row?.id ?? null" :label="edit.row?.person.email ?? ''" @close="edit.open = false" @saved="onSaved" @changed="() => list.reload()" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { listTeamLimits, platformLabel, QUOTA_WINDOWS, type MemberLimits, type PlatformQuota } from '@/api/limits'
import { GxButton, GxDataTable, GxPagination, GxTag, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { displayStatus, formatMoney, formatNumber, Page, PageHeader, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, idField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import LimitsDialog from './LimitsDialog.vue'
import TeamTabs from './TeamTabs.vue'

/**
 * 团队管理 · 成员限额 (team administrators in their scope; the platform administrator at any team): how many
 * requests a member may run at once and per minute, the rate-limit policy that applies, and how much each
 * platform may cost them per day, week and month. One member's limits are also a row action on 成员.
 */
const { t } = useI18n()
const session = useSessionStore()
const scope = useTeamScope()

const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)

const list = useListPage({
  fields: { team: idField(), subtree: boolField() },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listTeamLimits(filters.team ?? ownTeamId.value, { subtree: filters.subtree, page, page_size: pageSize }, signal)
    return { items: res.items, total: res.total }
  }
})
const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id })
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'member', label: t('usage.col.member') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'concurrency', label: t('limits.concurrency'), class: 'text-right' },
  { key: 'rpm', label: t('limits.rpm'), class: 'text-right' },
  { key: 'rate', label: t('limits.ratePolicy') },
  { key: 'quotas', label: t('limits.quotas') },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

/** A usage below one cent keeps four decimals, so a little use does not read as none. */
const usageMoney = (n: number): string => formatMoney(n, n > 0 && n < 0.01 ? 4 : 2)

/** The windows of a quota that carry a limit: usage of the running window against it. */
const windowsOf = (q: PlatformQuota) =>
  QUOTA_WINDOWS.filter((w) => q[`${w}_limit_usd`] !== null).map((w) => ({ key: w, label: t(`limits.windowShort.${w}`), usage: q[`${w}_usage_usd`], limit: q[`${w}_limit_usd`] as number }))

/**
 * Why this row cannot be edited (shown in place of the button): a team administrator's own limits are set
 * by the administrator above them (403 GATEX_SELF_TARGET); a removed member's row is closed (409).
 */
function blocked(m: MemberLimits): string | undefined {
  if (m.id === selfMemberId.value && !session.isPlatformAdmin) return t('limits.blocked.self')
  if (m.status === 'removed') return t('team.members.removedRow')
  return undefined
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
