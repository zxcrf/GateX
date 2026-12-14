<template>
  <section class="gx-card space-y-3 p-4" data-test="call-trace-settings-card">
    <CardHeader :title="t('callTrace.settings.title')" :subtitle="t('callTrace.settings.subtitle')" class="!mb-0" />

    <GxAlert v-if="!current && loadError" type="warning" data-test="call-trace-load-error">
      <span>{{ t('callTrace.settings.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!current" height="108px" />

    <template v-else>
      <div role="radiogroup" :aria-label="t('callTrace.settings.title')" class="grid grid-cols-1 gap-3 md:grid-cols-3" data-test="call-trace-modes">
        <button
          v-for="item in MODES"
          :key="item.value"
          type="button"
          role="radio"
          :aria-checked="current.sampling_mode === item.value"
          :disabled="saving"
          :data-test="`call-trace-mode-${item.value}`"
          class="flex flex-col items-start gap-1.5 rounded-lg border p-3 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-60"
          :class="
            current.sampling_mode === item.value
              ? 'ct-mode-active'
              : 'border-border bg-surface hover:border-border-strong'
          "
          @click="selectMode(item.value)"
        >
          <div class="flex w-full items-center justify-between gap-2">
            <span class="inline-flex items-center gap-2 text-body font-medium text-fg">
              <span
                class="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full border"
                :class="current.sampling_mode === item.value ? 'border-brand-500' : 'border-border-strong'"
              >
                <span v-if="current.sampling_mode === item.value" class="h-2 w-2 rounded-full bg-brand-500" />
              </span>
              {{ item.label }}
            </span>
            <GxTag v-if="item.badge" tone="brand">{{ item.badge }}</GxTag>
          </div>
          <p class="pl-6 text-caption leading-relaxed text-fg-muted">{{ item.desc }}</p>
        </button>
      </div>

      <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-t border-border pt-3 text-caption text-fg-muted tabular-nums" data-test="call-trace-stats">
        <span>{{ t('callTrace.settings.meta.retention', { days: current.retention_days }) }}</span>
        <span>{{ t('callTrace.settings.meta.slowThreshold', { ms: formatNumber(current.slow_threshold_ms) }) }}</span>
        <span>{{ t('callTrace.settings.meta.enqueued', { n: formatNumber(current.stats.enqueued) }) }}</span>
        <span>{{ t('callTrace.settings.meta.written', { n: formatNumber(current.stats.written) }) }}</span>
        <span>{{ t('callTrace.settings.meta.dropped', { n: formatNumber(current.stats.dropped) }) }}</span>
        <span>{{ t('callTrace.settings.meta.errors', { n: formatNumber(current.stats.errors) }) }}</span>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getCallTraceSettings, setCallTraceSamplingMode, type CallTraceSamplingMode, type CallTraceSettings } from '@/api/callTrace'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxSkeleton, GxTag, useToast } from '@/components/base'
import { CardHeader, formatNumber } from '@/components/house'

const { t } = useI18n()
const toast = useToast()

const current = ref<CallTraceSettings | null>(null)
const loadError = ref('')
const saving = ref(false)
let controller: AbortController | null = null

const MODES = computed<Array<{ value: CallTraceSamplingMode; label: string; badge?: string; desc: string }>>(() => {
  const slowLabel = `${current.value?.slow_threshold_ms ?? 5000} ms`
  return [
    {
      value: 'all',
      label: t('callTrace.settings.modes.all.label'),
      desc: t('callTrace.settings.modes.all.desc')
    },
    {
      value: 'abnormal',
      label: t('callTrace.settings.modes.abnormal.label'),
      badge: t('callTrace.settings.modes.abnormal.badge'),
      desc: t('callTrace.settings.modes.abnormal.desc', { slow: slowLabel })
    },
    {
      value: 'off',
      label: t('callTrace.settings.modes.off.label'),
      desc: t('callTrace.settings.modes.off.desc')
    }
  ]
})

async function load(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  loadError.value = ''
  try {
    const res = await getCallTraceSettings(mine.signal)
    if (mine.signal.aborted) return
    current.value = res
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    loadError.value = errorMessage(e)
  } finally {
    if (controller === mine) controller = null
  }
}

async function selectMode(mode: CallTraceSamplingMode): Promise<void> {
  if (!current.value || saving.value || current.value.sampling_mode === mode) return
  saving.value = true
  try {
    const updated = await setCallTraceSamplingMode(mode)
    current.value = updated
    toast.success(t('callTrace.settings.saved'))
  } catch (e) {
    toast.error(t('callTrace.settings.saveFailed', { message: errorMessage(e) }))
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void load()
})

onBeforeUnmount(() => {
  controller?.abort()
  controller = null
})
</script>

<style scoped>
.ct-mode-active {
  border-color: var(--color-primary);
  background: var(--color-primary-bg);
}
</style>
