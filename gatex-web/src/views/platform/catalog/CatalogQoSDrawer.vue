<template>
  <GxDrawer
    :show="show"
    :title="model ? t('catalogAdmin.qosDrawer.title', { code: model.code }) : ''"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <GxSkeleton v-if="loading && !detail" class="h-48 w-full" />

    <form v-else-if="detail" id="catalog-qos-form" class="space-y-5" novalidate autocomplete="off" @submit.prevent="submit">
      <div class="space-y-1.5">
        <label for="cq-mode" class="gx-form-label">{{ t('catalogAdmin.qosDrawer.modeLabel') }}</label>
        <GxSelect id="cq-mode" v-model="form.qos_mode" :options="modeOptions" :searchable="false" data-test="cq-mode" />
        <p class="text-caption text-fg-muted">{{ t('catalogAdmin.qosDrawer.modeHint') }}</p>
      </div>

      <GxAlert v-if="!isQueueActive" type="info" data-test="cq-queue-disabled-banner">
        {{ t('catalogAdmin.qosDrawer.queueDisabledBanner') }}
      </GxAlert>

      <div :class="['space-y-5', !isQueueActive && 'opacity-60']" :data-queue-active="isQueueActive ? 'true' : 'false'">
        <GxAlert v-if="effectivePassthrough" type="info" data-test="catalog-qos-passthrough">
          {{ t('catalogAdmin.qosDrawer.passthroughBanner') }}
        </GxAlert>

        <GxAlert
          v-for="w in liveSharedProviderWarnings"
          :key="w.account_id"
          type="error"
          data-test="cq-shared-provider-warning"
        >
          {{
            w.unlimited
              ? t('catalogAdmin.qosDrawer.sharedProviderUnlimitedWarning', { name: w.account_name, cap: w.concurrency })
              : t('catalogAdmin.qosDrawer.sharedProviderWarning', {
                  name: w.account_name,
                  current: previewCm,
                  others: w.other_codes.join('、'),
                  otherSum: w.other_cm,
                  cap: w.concurrency
                })
          }}
        </GxAlert>

        <GxAlert
          v-for="iw in detail.isolation_warnings ?? []"
          :key="iw.kind"
          type="warning"
          data-test="cq-isolation-warning"
        >
          {{ iw.detail }}
          <span v-if="iw.policy_names?.length" class="ml-1 font-medium">（{{ iw.policy_names.join('、') }}）</span>
        </GxAlert>

        <div class="space-y-2 border-t border-border pt-4">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="gx-form-label !mb-0">{{ t('catalogAdmin.qosDrawer.cappedCm') }}</span>
            <Segmented
              :model-value="form.cap_mode"
              :label="t('catalogAdmin.qosDrawer.cappedCm')"
              :options="capModeOptions"
              data-test="cq-cap-mode"
              @update:model-value="onCapModeChange"
            />
          </div>
          <p v-if="form.cap_mode === 'auto'" class="text-caption text-fg-muted" data-test="cq-cap-auto-hint">
            {{ t('catalogAdmin.qosDrawer.capAutoHint', { sum: healthySourceSum }) }}
          </p>
          <GxInput
            v-else
            id="cq-capped-cm"
            v-model="form.capped_cm"
            :placeholder="t('catalogAdmin.qosDrawer.capManualPlaceholder', { example: healthySourceSum > 0 ? healthySourceSum : 10 })"
            :hint="t('catalogAdmin.qosDrawer.cappedCmHint', { sum: healthySourceSum })"
            :error="cappedError"
            inputmode="numeric"
            data-test="cq-capped-cm"
          />
        </div>

        <!-- Healthy primary sources summary -->
        <section class="space-y-2 border-t border-border pt-4" data-test="cq-sources">
          <div class="text-body font-medium text-fg">
            {{ t('catalogAdmin.qosDrawer.sourcesTitle', { sum: healthySourceSum, raw: detail.raw_cm, effective: previewCm }) }}
          </div>
          <div v-if="detail.primary_sources.length" class="flex flex-wrap gap-2">
            <GxTag v-for="s in detail.primary_sources" :key="s.account_id" :tone="s.counted ? 'success' : 'neutral'">
              {{ s.account_name }} · {{ s.concurrency === 0 ? '∞' : s.concurrency }} ({{ t(`catalogAdmin.health.${s.health}`) }})
            </GxTag>
          </div>
          <p v-else class="text-caption text-fg-muted">{{ t('catalogAdmin.noSources') }}</p>
        </section>

        <!-- Per-model override toggle & live integer slot preview -->
        <section class="space-y-3 border-t border-border pt-4">
          <div class="flex items-start justify-between gap-3 rounded-lg border border-border p-3">
            <div>
              <div class="text-body font-medium text-fg">{{ t('catalogAdmin.qosDrawer.overrideToggle') }}</div>
              <p class="text-caption text-fg-muted">{{ t('catalogAdmin.qosDrawer.overrideHint', { defaultName: defaultQueueName }) }}</p>
            </div>
            <GxToggle v-model="form.qos_override_enabled" data-test="cq-override-toggle" />
          </div>

          <p v-if="overrideError" class="gx-form-error" data-test="cq-override-error">{{ overrideError }}</p>

          <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="cq-alloc-table">
            <GxDataTable :columns="allocColumns" :data="previewRows" row-key="queue_id">
              <template #cell-queue="{ row }">
                <div class="flex items-center gap-2">
                  <span class="font-medium text-fg">{{ row.queue_name }}</span>
                  <GxTag tone="brand">{{ t('qos.priorityLabel', { n: row.priority }) }}</GxTag>
                  <GxTag v-if="row.is_default" tone="neutral">{{ t('qos.defaultTag') }}</GxTag>
                </div>
                <span class="block font-mono text-caption text-fg-muted">{{ row.queue_code }}</span>
              </template>

              <template #cell-min_pct="{ row }">
                <div v-if="form.qos_override_enabled && !row.is_default" class="w-24">
                  <GxInput
                    :model-value="editableMin(row.queue_id)"
                    inputmode="numeric"
                    :data-test="`cq-min-${row.queue_id}`"
                    @update:model-value="(v) => setMinPct(row.queue_id, v)"
                  />
                </div>
                <span v-else class="tabular-nums text-fg">{{ row.effective_min_pct }}%</span>
              </template>

              <template #cell-max_pct="{ row }">
                <div v-if="form.qos_override_enabled" class="w-24">
                  <GxInput
                    :model-value="editableMax(row.queue_id)"
                    inputmode="numeric"
                    :data-test="`cq-max-${row.queue_id}`"
                    @update:model-value="(v) => setMaxPct(row.queue_id, v)"
                  />
                </div>
                <span v-else class="tabular-nums text-fg">{{ row.effective_max_pct }}%</span>
              </template>

              <template #cell-wait_depth="{ row }">
                <span v-if="row.overflow_mode === 'fail_fast'" class="text-caption text-fg-muted">
                  {{ t('catalogAdmin.qosDrawer.waitDepthPreviewNone') }}
                </span>
                <div v-else-if="form.qos_override_enabled" class="flex flex-wrap items-center gap-1.5">
                  <div class="w-28">
                    <GxSelect
                      :id="`cq-wd-mode-${row.queue_id}`"
                      :model-value="editableWaitDepthMode(row.queue_id)"
                      :options="waitDepthOverrideOptions"
                      :searchable="false"
                      :data-test="`cq-wd-mode-${row.queue_id}`"
                      @update:model-value="(v) => setWaitDepthMode(row.queue_id, String(v ?? 'inherit'))"
                    />
                  </div>
                  <div v-if="editableWaitDepthMode(row.queue_id) !== 'inherit'" class="w-20">
                    <GxInput
                      :model-value="editableWaitDepthVal(row.queue_id)"
                      inputmode="numeric"
                      :data-test="`cq-wd-val-${row.queue_id}`"
                      @update:model-value="(v) => setWaitDepthVal(row.queue_id, v)"
                    />
                  </div>
                </div>
                <span v-else class="text-caption tabular-nums text-fg-muted">
                  {{
                    row.effective_wait_depth_mode === 'fixed'
                      ? t('qos.waitDepthBadgeFixed', { n: row.effective_wait_depth_value ?? 0 })
                      : t('qos.waitDepthBadgePct', { n: row.effective_wait_depth_value ?? 50 })
                  }}
                </span>
              </template>

              <template #cell-preview="{ row }">
                <div class="flex flex-col gap-0.5">
                  <span v-if="effectivePassthrough" class="text-caption text-fg-muted">{{ t('catalogAdmin.passthrough') }}</span>
                  <span v-else class="tabular-nums font-medium text-fg" :data-test="`cq-preview-${row.queue_id}`">
                    {{ row.preview_min_slots }} ~ {{ row.preview_max_slots }}
                  </span>
                  <span
                    v-if="!effectivePassthrough"
                    class="text-caption tabular-nums text-fg-muted"
                    :data-test="`cq-preview-wait-${row.queue_id}`"
                  >
                    {{
                      row.preview_wait_depth > 0
                        ? t('catalogAdmin.qosDrawer.waitDepthPreviewMax', { n: row.preview_wait_depth })
                        : t('catalogAdmin.qosDrawer.waitDepthPreviewNone')
                    }}
                  </span>
                  <GxTag
                    v-if="row.hard_reserve_configured && !row.preview_hard_reserve"
                    tone="warning"
                    :data-test="`cq-hard-softened-${row.queue_id}`"
                  >
                    {{ t('qos.hardReserveSoftenedTag') }}
                  </GxTag>
                </div>
              </template>
            </GxDataTable>
          </div>
        </section>
      </div>
    </form>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted" data-test="cq-hot-reload-hint">{{ t('qos.drawer.hotReloadHint') }}</span>
      <GxButton @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" :disabled="!detail" data-test="cq-save" @click="submit">{{ t('catalogAdmin.qosDrawer.save') }}</GxButton>
    </template>

    <GxConfirmDialog
      :show="confirmDiscard"
      :title="t('house.form.unsavedTitle')"
      :message="t('house.form.unsavedMessage')"
      :confirm-text="t('house.form.discard')"
      :cancel-text="t('house.form.keepEditing')"
      danger
      @confirm="discard"
      @cancel="confirmDiscard = false"
    />
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { updateCatalogModelQoS, type CatalogListItem, type ModelQoSMode } from '@/api/catalog'
import { errorKey, errorMessage } from '@/api/errors'
import {
  QOS_LIMITS,
  allocateSlotsPreview,
  computeWaitDepthPreview,
  getQoSModelOverrides,
  isHardReserveEffective,
  updateQoSModelOverrides,
  type QoSGlobalMode,
  type QoSModelCapacityDetail,
  type QoSOverrideEntry,
  type QoSWaitDepthMode
} from '@/api/qos'
import { GxAlert, GxButton, GxConfirmDialog, GxDataTable, GxDrawer, GxInput, GxSelect, GxSkeleton, GxTag, GxToggle, useToast, type Column } from '@/components/base'
import { Segmented } from '@/components/house'

interface Props {
  show: boolean
  model: CatalogListItem | null
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved'): void }>()

const { t } = useI18n()
const toast = useToast()

const loading = ref(false)
const submitting = ref(false)
const detail = ref<QoSModelCapacityDetail | null>(null)
const confirmDiscard = ref(false)
const cappedError = ref('')
const overrideError = ref('')

type CapMode = 'auto' | 'manual'
type WaitDepthOvChoice = 'inherit' | QoSWaitDepthMode

const form = reactive<{
  cap_mode: CapMode
  capped_cm: string
  qos_mode: ModelQoSMode
  qos_override_enabled: boolean
  overrides: Record<number, { min_pct: string; max_pct: string; wd_mode: WaitDepthOvChoice; wd_val: string }>
}>({
  cap_mode: 'auto',
  capped_cm: '',
  qos_mode: 'inherit',
  qos_override_enabled: false,
  overrides: {}
})

let initial = ''
let initialOverrideEnabled = false

const snapshot = () => JSON.stringify(form)

const globalMode = computed<QoSGlobalMode>(() => {
  if (detail.value?.global_mode) return detail.value.global_mode
  if (detail.value?.qos_mode === 'inherit') return detail.value.effective_mode
  return 'enforce'
})

const effectiveMode = computed<QoSGlobalMode>(() => (form.qos_mode === 'inherit' ? globalMode.value : form.qos_mode))
const isQueueActive = computed(() => effectiveMode.value !== 'off')
const defaultQueueName = computed(() => detail.value?.allocations.find((a) => a.is_default)?.queue_name || t('qos.defaultTag'))

const inheritModeLabel = computed(() => {
  if (globalMode.value === 'off') return t('catalogAdmin.qosDrawer.modeInheritOff')
  if (globalMode.value === 'shadow') return t('catalogAdmin.qosDrawer.modeInheritShadow')
  return t('catalogAdmin.qosDrawer.modeInheritEnforce')
})

const modeOptions = computed(() => {
  const labelFor = (m: ModelQoSMode): string => {
    switch (m) {
      case 'inherit':
        return inheritModeLabel.value
      case 'enforce':
        return t('catalogAdmin.qosDrawer.modeEnforce')
      case 'off':
        return t('catalogAdmin.qosDrawer.modeOff')
      case 'shadow':
        return t('catalogAdmin.qosDrawer.modeShadow')
    }
  }
  const visible: ModelQoSMode[] = form.qos_mode === 'shadow' ? ['inherit', 'enforce', 'off', 'shadow'] : ['inherit', 'enforce', 'off']
  return visible.map((m) => ({ value: m, label: labelFor(m) }))
})

const capModeOptions = computed<Array<{ value: CapMode; label: string }>>(() => [
  { value: 'auto', label: t('catalogAdmin.qosDrawer.capModeAuto') },
  { value: 'manual', label: t('catalogAdmin.qosDrawer.capModeManual') }
])

function onCapModeChange(next: CapMode): void {
  if (next === form.cap_mode) return
  form.cap_mode = next
  if (next === 'manual') {
    const cur = form.capped_cm.trim()
    if (!cur || cur === '0') {
      form.capped_cm = healthySourceSum.value > 0 ? String(healthySourceSum.value) : ''
    }
  } else if (detail.value && detail.value.capped_cm <= 0) {
    form.capped_cm = ''
  }
}

const parsedCapped = computed(() => {
  if (form.cap_mode === 'auto') return 0
  const s = form.capped_cm.trim()
  if (!/^\d+$/.test(s)) return null
  const n = Number(s)
  return n > 0 ? n : null
})

const healthySourceSum = computed(() =>
  (detail.value?.primary_sources ?? [])
    .filter((s) => s.health === 'healthy' && s.concurrency > 0)
    .reduce((acc, s) => acc + s.concurrency, 0)
)

const hasHealthyUnlimited = computed(() =>
  (detail.value?.primary_sources ?? []).some((s) => s.health === 'healthy' && s.concurrency <= 0)
)

const effectivePassthrough = computed(() => {
  if (!detail.value) return false
  const cap = form.cap_mode === 'auto' ? 0 : (parsedCapped.value ?? detail.value.capped_cm)
  if (cap > 0) return false
  return hasHealthyUnlimited.value
})

const previewCm = computed(() => {
  if (!detail.value || effectivePassthrough.value) return 0
  const cap = form.cap_mode === 'auto' ? 0 : (parsedCapped.value ?? detail.value.capped_cm)
  if (cap > 0) {
    if (hasHealthyUnlimited.value) return cap
    if (healthySourceSum.value <= 0) return 0
    return Math.min(cap, healthySourceSum.value)
  }
  return healthySourceSum.value
})

const liveSharedProviderWarnings = computed(() => {
  if (!detail.value) return []
  const out: Array<{ account_id: number; account_name: string; concurrency: number; other_cm: number; other_codes: string[]; unlimited: boolean }> = []
  for (const s of detail.value.primary_sources ?? []) {
    const others = s.shared_model_codes ?? []
    if (s.concurrency <= 0 || others.length === 0) continue
    const otherCM = s.shared_other_cm ?? 0
    if (effectivePassthrough.value) {
      out.push({ account_id: s.account_id, account_name: s.account_name, concurrency: s.concurrency, other_cm: otherCM, other_codes: others, unlimited: true })
    } else if (previewCm.value + otherCM > s.concurrency) {
      out.push({ account_id: s.account_id, account_name: s.account_name, concurrency: s.concurrency, other_cm: otherCM, other_codes: others, unlimited: false })
    }
  }
  return out
})

const waitDepthOverrideOptions = computed<Array<{ value: WaitDepthOvChoice; label: string }>>(() => [
  { value: 'inherit', label: t('catalogAdmin.qosDrawer.waitDepthInherit') },
  { value: 'pct', label: t('catalogAdmin.qosDrawer.waitDepthPctOption') },
  { value: 'fixed', label: t('catalogAdmin.qosDrawer.waitDepthFixedOption') }
])

const allocColumns = computed<Column[]>(() => [
  { key: 'queue', label: t('catalogAdmin.qosDrawer.queueCol') },
  { key: 'min_pct', label: t('catalogAdmin.qosDrawer.minPctCol') },
  { key: 'max_pct', label: t('catalogAdmin.qosDrawer.maxPctCol') },
  { key: 'wait_depth', label: t('catalogAdmin.qosDrawer.waitDepthCol') },
  { key: 'preview', label: t('catalogAdmin.qosDrawer.previewCol', { cm: previewCm.value }) }
])

const previewRows = computed(() => {
  if (!detail.value) return []
  const allocs = detail.value.allocations
  let nonDefSum = 0
  for (const a of allocs) {
    if (a.is_default) continue
    const mn = form.qos_override_enabled ? Number(form.overrides[a.queue_id]?.min_pct ?? a.min_pct) : a.global_min_pct
    if (Number.isFinite(mn) && mn >= 0) nonDefSum += Math.floor(mn)
  }
  const rem = Math.max(0, 100 - nonDefSum)
  const specs = allocs.map((a: QoSOverrideEntry) => {
    const rawMin = form.qos_override_enabled
      ? a.is_default
        ? rem
        : Number(form.overrides[a.queue_id]?.min_pct ?? a.min_pct)
      : a.global_min_pct
    const rawMax = form.qos_override_enabled ? Number(form.overrides[a.queue_id]?.max_pct ?? a.max_pct) : a.global_max_pct
    const minPct = Number.isFinite(rawMin) ? Math.max(0, Math.min(100, Math.floor(rawMin))) : 0
    const maxPct = Number.isFinite(rawMax) ? Math.max(minPct, Math.min(100, Math.floor(rawMax))) : minPct
    return { queue_id: a.queue_id, priority: a.priority, min_pct: minPct, max_pct: maxPct, is_default: a.is_default }
  })
  const map = allocateSlotsPreview(previewCm.value, specs)
  const sumHardMin = allocs.reduce((acc, a) => {
    const configured = a.hard_reserve_configured ?? a.hard_reserve
    if (!configured) return acc
    return acc + (map.get(a.queue_id)?.min_slots ?? 0)
  }, 0)
  return allocs.map((a, i) => {
    const s = specs[i]
    const slot = map.get(a.queue_id) ?? { min_slots: 0, max_slots: 0 }
    const ov = form.overrides[a.queue_id]
    const gMode: QoSWaitDepthMode = a.global_wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
    const gVal = a.global_wait_depth_value ?? (gMode === 'pct' ? 50 : 0)
    const effWDMode: QoSWaitDepthMode = form.qos_override_enabled && ov && ov.wd_mode !== 'inherit' ? ov.wd_mode : gMode
    const effWDVal =
      form.qos_override_enabled && ov && ov.wd_mode !== 'inherit'
        ? /^\d+$/.test(ov.wd_val.trim())
          ? Number(ov.wd_val.trim())
          : 0
        : gVal
    const hardConfigured = a.hard_reserve_configured ?? a.hard_reserve
    return {
      ...a,
      effective_min_pct: s.min_pct,
      effective_max_pct: s.max_pct,
      effective_wait_depth_mode: effWDMode,
      effective_wait_depth_value: effWDVal,
      preview_min_slots: slot.min_slots,
      preview_max_slots: slot.max_slots,
      preview_wait_depth: computeWaitDepthPreview(slot.max_slots, effWDMode, effWDVal, a.overflow_mode),
      hard_reserve_configured: hardConfigured,
      preview_hard_reserve: isHardReserveEffective(previewCm.value, slot.min_slots, hardConfigured, sumHardMin)
    }
  })
})

function ensureOverride(queueId: number) {
  if (!form.overrides[queueId]) {
    form.overrides[queueId] = { min_pct: '0', max_pct: '100', wd_mode: 'inherit', wd_val: '50' }
  }
  return form.overrides[queueId]
}

function editableMin(queueId: number): string {
  return form.overrides[queueId]?.min_pct ?? '0'
}

function editableMax(queueId: number): string {
  return form.overrides[queueId]?.max_pct ?? '100'
}

function editableWaitDepthMode(queueId: number): WaitDepthOvChoice {
  return form.overrides[queueId]?.wd_mode ?? 'inherit'
}

function editableWaitDepthVal(queueId: number): string {
  return form.overrides[queueId]?.wd_val ?? '50'
}

function setMinPct(queueId: number, v: string | number | null | undefined): void {
  ensureOverride(queueId).min_pct = String(v ?? '')
}

function setMaxPct(queueId: number, v: string | number | null | undefined): void {
  ensureOverride(queueId).max_pct = String(v ?? '')
}

function setWaitDepthMode(queueId: number, mode: string): void {
  const entry = ensureOverride(queueId)
  const next: WaitDepthOvChoice = mode === 'pct' || mode === 'fixed' ? mode : 'inherit'
  entry.wd_mode = next
  if (next === 'pct' && !entry.wd_val.trim()) entry.wd_val = '50'
  if (next === 'fixed' && !entry.wd_val.trim()) entry.wd_val = '0'
}

function setWaitDepthVal(queueId: number, v: string | number | null | undefined): void {
  ensureOverride(queueId).wd_val = String(v ?? '')
}

function hydrate(d: QoSModelCapacityDetail): void {
  detail.value = d
  form.cap_mode = d.capped_cm > 0 ? 'manual' : 'auto'
  form.capped_cm = d.capped_cm > 0 ? String(d.capped_cm) : ''
  form.qos_mode = d.qos_mode
  form.qos_override_enabled = d.qos_override_enabled
  initialOverrideEnabled = d.qos_override_enabled
  const ov: Record<number, { min_pct: string; max_pct: string; wd_mode: WaitDepthOvChoice; wd_val: string }> = {}
  for (const a of d.allocations) {
    const wdMode: WaitDepthOvChoice = a.wait_depth_mode === 'pct' || a.wait_depth_mode === 'fixed' ? a.wait_depth_mode : 'inherit'
    const wdVal = wdMode === 'inherit' ? String(a.global_wait_depth_value ?? 50) : String(a.wait_depth_value ?? 0)
    ov[a.queue_id] = { min_pct: String(a.min_pct), max_pct: String(a.max_pct), wd_mode: wdMode, wd_val: wdVal }
  }
  form.overrides = ov
  initial = snapshot()
  cappedError.value = ''
  overrideError.value = ''
}

async function load(modelId: number): Promise<void> {
  loading.value = true
  try {
    hydrate(await getQoSModelOverrides(modelId))
  } catch (err) {
    toast.error(errorMessage(err))
    emit('close')
  } finally {
    loading.value = false
  }
}

watch(
  () => [props.show, props.model?.id] as const,
  ([open, id]) => {
    if (!open || !id) {
      detail.value = null
      return
    }
    confirmDiscard.value = false
    void load(id)
  },
  { immediate: true }
)

watch(
  () => snapshot(),
  () => {
    cappedError.value = ''
    overrideError.value = ''
  },
  { flush: 'sync' }
)

async function submit(): Promise<void> {
  if (!detail.value || submitting.value) return
  if (parsedCapped.value === null) {
    cappedError.value = t('catalogAdmin.qosDrawer.cappedInvalid')
    return
  }

  let nonDefSum = 0
  const overridesPayload: Array<{
    queue_id: number
    min_pct: number
    max_pct: number
    wait_depth_mode?: QoSWaitDepthMode | null
    wait_depth_value?: number | null
  }> = []
  if (form.qos_override_enabled) {
    for (const a of detail.value.allocations) {
      const entry = form.overrides[a.queue_id]
      const minRaw = entry?.min_pct?.trim() ?? ''
      const maxRaw = entry?.max_pct?.trim() ?? ''
      const mn = a.is_default ? 0 : /^\d+$/.test(minRaw) ? Number(minRaw) : -1
      const mx = /^\d+$/.test(maxRaw) ? Number(maxRaw) : -1
      if (mn < 0 || mn > 100) {
        overrideError.value = t('qos.error.minPctInvalid')
        return
      }
      if (!a.is_default && (mx < mn || mx > 100)) {
        overrideError.value = t('qos.error.maxPctInvalid')
        return
      }
      let wdMode: QoSWaitDepthMode | null = null
      let wdVal: number | null = null
      if (a.overflow_mode !== 'fail_fast' && entry && entry.wd_mode !== 'inherit') {
        const wdRaw = entry.wd_val.trim()
        if (!/^\d+$/.test(wdRaw)) {
          overrideError.value = t(entry.wd_mode === 'pct' ? 'qos.error.waitDepthPctInvalid' : 'qos.error.waitDepthFixedInvalid')
          return
        }
        const parsedWD = Number(wdRaw)
        if (entry.wd_mode === 'pct' && parsedWD > QOS_LIMITS.maxWaitDepthPct) {
          overrideError.value = t('qos.error.waitDepthPctInvalid')
          return
        }
        wdMode = entry.wd_mode
        wdVal = parsedWD
      }
      if (!a.is_default) nonDefSum += mn
      overridesPayload.push({
        queue_id: a.queue_id,
        min_pct: mn,
        max_pct: mx,
        wait_depth_mode: wdMode,
        wait_depth_value: wdVal
      })
    }
    if (nonDefSum > 100) {
      overrideError.value = t('qos.error.minPctExceeded')
      return
    }
    const rem = 100 - nonDefSum
    for (const item of overridesPayload) {
      const alloc = detail.value.allocations.find((x) => x.queue_id === item.queue_id)
      if (alloc?.is_default) {
        item.min_pct = rem
        if (item.max_pct < rem || item.max_pct > 100) item.max_pct = Math.max(rem, Math.min(100, item.max_pct))
      }
    }
  }

  submitting.value = true
  try {
    const saved = await updateCatalogModelQoS(detail.value.model_id, {
      row_version: detail.value.row_version,
      capped_cm: parsedCapped.value,
      qos_mode: form.qos_mode,
      qos_override_enabled: form.qos_override_enabled
    })
    if (form.qos_override_enabled || initialOverrideEnabled) {
      await updateQoSModelOverrides(detail.value.model_id, {
        row_version: saved.row_version,
        qos_override_enabled: form.qos_override_enabled,
        overrides: form.qos_override_enabled ? overridesPayload : []
      })
    }
    toast.success(t('catalogAdmin.qosDrawer.saved'))
    emit('saved')
  } catch (err) {
    if (errorKey(err) === 'GATEX_MODEL_CHANGED' || errorKey(err) === 'GATEX_QOS_MODEL_CHANGED') {
      toast.error(t('catalogAdmin.toast.stale'))
      await load(detail.value.model_id)
    } else if (errorKey(err) === 'GATEX_QOS_MIN_PCT_EXCEEDED') {
      overrideError.value = t('qos.error.minPctExceeded')
    } else {
      toast.error(errorMessage(err))
    }
  } finally {
    submitting.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  if (detail.value && snapshot() !== initial) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
