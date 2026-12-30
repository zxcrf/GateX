<template>
  <div class="flex flex-wrap items-center gap-2" data-test="ops-filters">
    <div class="w-[150px] max-w-full">
      <GxSelect :model-value="filters.platform" :options="platformOptions" :aria-label="t('ops.platform')" :searchable="false" data-test="ops-platform" @update:model-value="(v) => emit('update:filters', { ...filters, platform: String(v ?? ''), groupId: groupStays(String(v ?? '')) ? filters.groupId : null })" />
    </div>
    <div class="w-[190px] max-w-full">
      <GxSelect :model-value="filters.groupId ?? 0" :options="groupOptions" :aria-label="t('ops.group')" data-test="ops-group" @update:model-value="(v) => emit('update:filters', { ...filters, groupId: typeof v === 'number' && v > 0 ? v : null })" />
    </div>
    <div class="w-[200px] max-w-full">
      <GxSelect :model-value="filters.model" :options="modelOptions" :aria-label="t('ops.model')" data-test="ops-model" @update:model-value="(v) => emit('update:filters', { ...filters, model: String(v ?? '') })" />
    </div>
    <Segmented size="md" :model-value="filters.range" :options="rangeOptions" :label="t('ops.window')" data-test="ops-range" @update:model-value="pickRange" />
    <!-- The custom window is named beside the switch (wrapping on a narrow screen), not inside its button. -->
    <span v-if="filters.range === 'custom' && filters.start && filters.end" class="max-w-full text-caption tabular-nums text-fg-muted" data-test="ops-custom-range">{{ bucketLabel(filters.start, true) }} ~ {{ bucketLabel(filters.end, true) }}</span>

    <GxModal :show="dialog" :title="t('ops.customTitle')" size="sm" @close="dialog = false">
      <form id="ops-custom-form" novalidate @submit.prevent="apply">
        <label class="gx-form-item block">
          <span class="gx-form-label">{{ t('ops.customStart') }}</span>
          <input v-model="from" type="datetime-local" class="gx-input h-ctl px-[11px]" data-test="ops-custom-start" />
        </label>
        <label class="gx-form-item block">
          <span class="gx-form-label">{{ t('ops.customEnd') }}</span>
          <input v-model="to" type="datetime-local" class="gx-input h-ctl px-[11px]" data-test="ops-custom-end" />
        </label>
        <p v-if="invalid" class="gx-form-error" data-test="ops-custom-error">{{ invalid === 'long' ? t('ops.customTooLong', { days: MAX_DAYS }) : t('ops.customInvalid') }}</p>
      </form>
      <template #footer>
        <GxButton @click="dialog = false">{{ t('common.cancel') }}</GxButton>
        <GxButton variant="primary" type="submit" form="ops-custom-form" data-test="ops-custom-apply">{{ t('common.confirm') }}</GxButton>
      </template>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { platformLabel, QUOTA_PLATFORMS } from '@/api/limits'
import { OPS_TIME_RANGES } from '@/api/ops'
import type { GroupOption } from '@/api/types'
import { GxButton, GxModal, GxSelect } from '@/components/base'
import { Segmented } from '@/components/house'
import { bucketLabel, toLocalInput, type OpsFilters, type OpsRangeKey } from './opsFilters'

/**
 * The filters of the page: platform, group (only those of the platform), model (those with traffic in the window), and the window: a preset or a custom
 * start and end (asked for in a dialog; applied only when the end is after the start).
 */
const props = defineProps<{ filters: OpsFilters; groups: GroupOption[]; models: string[] }>()
const emit = defineEmits<{ (e: 'update:filters', f: OpsFilters): void }>()
const { t } = useI18n()

/**
 * The platforms: the backend's platform list (the one upstream's `listPlatforms()` reads; QUOTA_PLATFORMS is
 * its mirror, kept equal to domain/platforms.go by a test), and any platform a group of this installation
 * already names that the list does not know yet (so a newly registered platform is selectable at once).
 */
const platformOptions = computed(() => {
  const known = new Set<string>(QUOTA_PLATFORMS.map((p) => p.id))
  const extra = [...new Set(props.groups.map((g) => g.platform).filter((p) => p && !known.has(p)))]
  return [{ value: '', label: t('ops.allPlatforms') }, ...QUOTA_PLATFORMS.map((p) => ({ value: p.id, label: p.label })), ...extra.map((p) => ({ value: p, label: platformLabel(p) }))]
})
const groupOptions = computed(() => [
  { value: 0, label: t('ops.allGroups') },
  ...props.groups.filter((g) => !props.filters.platform || g.platform === props.filters.platform).map((g) => ({ value: g.id, label: g.name }))
])
/** The models with traffic in the window (GET /admin/ops/dashboard/models), and the one picked even when it has none now (a link, or traffic that stopped). */
const modelOptions = computed(() => {
  const names = props.filters.model && !props.models.includes(props.filters.model) ? [props.filters.model, ...props.models] : props.models
  return [{ value: '', label: t('ops.allModels') }, ...names.map((m) => ({ value: m, label: m }))]
})
/** A group of another platform than the one picked is dropped from the filter. */
const groupStays = (platform: string): boolean => !platform || props.groups.find((g) => g.id === props.filters.groupId)?.platform === platform

const rangeOptions = computed(() => [...OPS_TIME_RANGES.map((r) => ({ value: r as OpsRangeKey, label: t(`ops.range.${r}`) })), { value: 'custom' as OpsRangeKey, label: t('ops.range.custom') }])

const dialog = ref(false)
const from = ref('')
const to = ref('')
/** Why the dialog refuses its window: the end is not after the start, or the window is longer than the server answers for. */
const invalid = ref<'' | 'order' | 'long'>('')
/** ops_handler.go parseOpsTimeRange: a custom window longer than 30 days is a 400. */
const MAX_DAYS = 30

function pickRange(r: OpsRangeKey): void {
  if (r !== 'custom') {
    emit('update:filters', { ...props.filters, range: r, start: null, end: null })
    return
  }
  // The dialog starts from the window on screen, or the last hour.
  const end = props.filters.range === 'custom' && props.filters.end ? new Date(props.filters.end) : new Date()
  const start = props.filters.range === 'custom' && props.filters.start ? new Date(props.filters.start) : new Date(end.getTime() - 3600_000)
  from.value = toLocalInput(start)
  to.value = toLocalInput(end)
  invalid.value = ''
  dialog.value = true
}

function apply(): void {
  const start = new Date(from.value)
  const end = new Date(to.value)
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime()) || end <= start) {
    invalid.value = 'order'
    return
  }
  if (end.getTime() - start.getTime() > MAX_DAYS * 86400000) {
    invalid.value = 'long'
    return
  }
  dialog.value = false
  emit('update:filters', { ...props.filters, range: 'custom', start: start.toISOString(), end: end.toISOString() })
}
</script>
