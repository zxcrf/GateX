<template>
  <GxModal :show="show" :title="title" size="lg" @close="emit('close')">
    <div class="space-y-4">
      <p class="text-caption text-fg-muted">{{ t('team.batch.result.finishedAt', { time: finishedAt }) }}</p>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ t('team.batch.result.statOk') }}</div>
          <div class="gx-kpi-value tabular-nums text-success-600" data-test="result-ok-count">{{ succeeded.length }}</div>
        </div>
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ t('team.batch.result.statSkipped') }}</div>
          <div :class="['gx-kpi-value tabular-nums', skipped.length > 0 ? 'text-warning-600' : 'text-fg-muted']" data-test="result-skip-count">{{ skipped.length }}</div>
        </div>
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ t('team.batch.result.statFailed') }}</div>
          <div :class="['gx-kpi-value tabular-nums', failed.length > 0 ? 'text-danger-600' : 'text-fg-muted']" data-test="result-fail-count">{{ failed.length }}</div>
        </div>
      </div>

      <GxAlert :type="bannerType" data-test="result-banner">{{ bannerText }}</GxAlert>

      <div class="space-y-2">
        <div class="flex flex-wrap items-center gap-1.5">
          <button
            v-for="tab in tabs"
            :key="tab.key"
            type="button"
            :class="['gx-pill px-2.5 py-0.5', filter === tab.key && 'is-active']"
            :data-test="`result-filter-${tab.key}`"
            @click="filter = tab.key"
          >
            {{ tab.label }}
          </button>
        </div>

        <div class="gx-table-frame max-h-64 overflow-auto">
          <table class="gx-table gx-table-compact gx-table-sticky">
            <thead>
              <tr>
                <th>{{ t('team.batch.move.colMember') }}</th>
                <th>{{ t('team.batch.result.colChange') }}</th>
                <th>{{ t('team.batch.result.colStatus') }}</th>
                <th>{{ t('team.batch.result.colDetail') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in visibleRows" :key="`${row.status}-${row.member_id}`">
                <td>
                  <div class="font-medium text-fg">{{ row.email || `#${row.member_id}` }}</div>
                  <div v-if="row.display_name" class="text-caption text-fg-muted">{{ row.display_name }}</div>
                </td>
                <td class="tabular-nums text-fg-muted">{{ changeText(row) }}</td>
                <td>
                  <GxStatusBadge :status="badgeStatus(row.status)" :label="badgeLabel(row.status)" />
                </td>
                <td class="text-fg-muted">{{ detailText(row) }}</td>
              </tr>
              <tr v-if="visibleRows.length === 0">
                <td colspan="4" class="py-5 text-center text-fg-muted">{{ t('team.batch.move.emptyFilter') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted">{{ t('team.batch.result.auditNote') }}</span>
      <GxButton v-if="failed.length > 0" data-test="copy-failed-emails" @click="copyFailed">
        <template #icon><GxIcon name="copy" /></template>
        {{ t('team.batch.result.copyFailed') }}
      </GxButton>
      <GxButton variant="primary" data-test="result-done" @click="emit('close')">{{ t('team.batch.result.done') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BatchMemberOutcome, BatchResult } from '@/api/types'
import { GxAlert, GxButton, GxModal, GxStatusBadge, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'

const props = defineProps<{
  show: boolean
  title: string
  result: BatchResult | null
  finishedAt: string
}>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t, te } = useI18n()
const toast = useToast()

type Filter = 'all' | 'ok' | 'skip' | 'failed'
const filter = ref<Filter>('all')

watch(
  () => props.show,
  (open) => {
    if (open) filter.value = 'all'
  }
)

const succeeded = computed(() => props.result?.succeeded ?? [])
const skipped = computed(() => props.result?.skipped ?? [])
const failed = computed(() => props.result?.failed ?? [])
const allRows = computed(() => [...succeeded.value, ...skipped.value, ...failed.value])

const tabs = computed(() => [
  { key: 'all' as Filter, label: t('team.batch.filter.all', { n: allRows.value.length }) },
  { key: 'ok' as Filter, label: t('team.batch.filter.ok', { n: succeeded.value.length }) },
  { key: 'skip' as Filter, label: t('team.batch.filter.skipped', { n: skipped.value.length }) },
  { key: 'failed' as Filter, label: t('team.batch.filter.failed', { n: failed.value.length }) }
])

const visibleRows = computed(() => {
  if (filter.value === 'ok') return succeeded.value
  if (filter.value === 'skip') return skipped.value
  if (filter.value === 'failed') return failed.value
  return allRows.value
})

const bannerType = computed(() => (failed.value.length > 0 ? 'warning' : skipped.value.length > 0 ? 'info' : 'success'))
const bannerText = computed(() => {
  if (failed.value.length > 0) {
    return skipped.value.length > 0
      ? t('team.batch.result.bannerPartial', { ok: succeeded.value.length, skip: skipped.value.length, fail: failed.value.length })
      : t('team.batch.result.bannerPartialNoSkip', { ok: succeeded.value.length, fail: failed.value.length })
  }
  if (skipped.value.length > 0) {
    return t('team.batch.result.bannerSkipped', { ok: succeeded.value.length, skip: skipped.value.length })
  }
  return t('team.batch.result.bannerAllOk', { n: succeeded.value.length })
})

const badgeStatus = (s: BatchMemberOutcome['status']) =>
  s === 'ok' ? 'active' : s === 'pending' ? 'inactive' : s === 'skipped' ? 'default' : 'error'

const badgeLabel = (s: BatchMemberOutcome['status']) => {
  if (s === 'ok') return t('team.batch.result.badgeOk')
  if (s === 'pending') return t('team.batch.result.badgePending')
  if (s === 'skipped') return t('team.batch.result.badgeSkipped')
  return t('team.batch.result.badgeFailed')
}

function formatLimitWord(val: string): string {
  return val.replace(/\bunlimited\b/g, t('team.members.unlimited'))
}

function changeText(row: BatchMemberOutcome): string {
  if (!row.before && !row.after) return '-'
  const b = row.before === 'active' || row.before === 'disabled' ? t(`team.memberStatus.${row.before}`) : formatLimitWord(row.before ?? '-')
  const a = row.after === 'active' || row.after === 'disabled' ? t(`team.memberStatus.${row.after}`) : formatLimitWord(row.after ?? '-')
  if (!row.after || b === a) return b
  return `${b} → ${a}`
}

function detailText(row: BatchMemberOutcome): string {
  const key = `team.batch.result.code.${row.code}`
  if (te(key)) return t(key, { detail: row.detail ?? '' })
  return row.detail || t('team.batch.result.code.error')
}

async function copyFailed(): Promise<void> {
  const emails = failed.value.map((r) => r.email).filter(Boolean)
  if (emails.length === 0) return
  try {
    await navigator.clipboard.writeText(emails.join('\n'))
    toast.success(t('team.batch.result.copiedFailed', { n: emails.length }))
  } catch {
    toast.info(emails.join(', '))
  }
}
</script>
