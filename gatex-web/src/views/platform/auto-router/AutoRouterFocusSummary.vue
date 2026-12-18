<template>
  <section class="gx-card flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2.5" data-test="ar-focus-summary">
    <p class="min-w-0 flex-1 text-body text-fg" data-test="ar-focus-text">{{ summary }}</p>

    <div class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 text-caption text-fg-muted" data-test="ar-legend">
      <span class="inline-flex items-center gap-1.5">
        <svg width="28" height="8" viewBox="0 0 28 8" aria-hidden="true"><line x1="0" y1="4" x2="28" y2="4" class="stroke-brand-500" stroke-width="2" /></svg>
        {{ t('autoRouter.focus.legend.active') }}
      </span>
      <span class="inline-flex items-center gap-1.5">
        <svg width="28" height="8" viewBox="0 0 28 8" aria-hidden="true"><line x1="0" y1="4" x2="28" y2="4" class="stroke-brand-500" stroke-width="2" stroke-dasharray="5 4" /></svg>
        {{ t('autoRouter.focus.legend.shadowLog') }}
      </span>
      <span class="inline-flex items-center gap-1.5">
        <svg width="28" height="8" viewBox="0 0 28 8" aria-hidden="true"><line x1="0" y1="4" x2="28" y2="4" class="stroke-warning-500" stroke-width="2" /></svg>
        {{ t('autoRouter.focus.legend.shadowForward') }}
      </span>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

/**
 * 聚焦摘要条：一行自然人话总结当前选中入口的真实流向，右侧附 3 项线型图例。
 */
const props = defineProps<{
  model: string
  state: 'off' | 'disabled' | 'active' | 'shadow'
  /** Hit tier labels, e.g. ['均衡档', '高质量档']. */
  tiers: string[]
  /** The effective shadow fallback model (only used in shadow state). */
  fallback: string
}>()

const { t } = useI18n()

const summary = computed(() => {
  if (props.state === 'off') return t('autoRouter.focus.off')
  if (props.state === 'disabled') return t('autoRouter.focus.disabled')
  const tiers = props.tiers.join(' / ') || '—'
  if (props.state === 'shadow') {
    return t('autoRouter.focus.shadow', { model: props.model, tiers, fallback: props.fallback || '—' })
  }
  return t('autoRouter.focus.active', { model: props.model, tiers })
})
</script>
