<template>
  <section class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-0.5" data-test="ar-focus-summary">
    <div class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
      <div
        v-if="model"
        class="inline-flex items-center gap-1.5 rounded-full border border-border bg-surface py-0.5 pl-3 pr-1 text-caption text-fg-muted"
        data-test="ar-usage-copy"
      >
        <span>{{ t('autoRouter.focus.usagePrefix') }}</span>
        <code class="rounded bg-brand-50 px-1.5 py-0.5 font-mono text-brand-600">"model": "{{ model }}"</code>
        <GxButton variant="text" size="sm" :aria-label="t('autoRouter.focus.copy')" data-test="ar-usage-copy-btn" @click="copyModel">
          {{ t('autoRouter.focus.copy') }}
        </GxButton>
      </div>
      <p class="min-w-0 text-caption text-fg-muted" data-test="ar-focus-text">{{ summary }}</p>
    </div>

    <div class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 text-caption text-fg-muted" data-test="ar-legend">
      <span class="inline-flex items-center gap-1.5">
        <svg width="24" height="8" viewBox="0 0 24 8" aria-hidden="true"><line x1="0" y1="4" x2="24" y2="4" class="stroke-brand-500" stroke-width="2" /></svg>
        {{ t('autoRouter.focus.legend.active') }}
      </span>
      <span class="inline-flex items-center gap-1.5">
        <svg width="24" height="8" viewBox="0 0 24 8" aria-hidden="true"><line x1="0" y1="4" x2="24" y2="4" class="stroke-brand-500" stroke-width="2" stroke-dasharray="5 4" /></svg>
        {{ t('autoRouter.focus.legend.shadowLog') }}
      </span>
      <span class="inline-flex items-center gap-1.5">
        <svg width="24" height="8" viewBox="0 0 24 8" aria-hidden="true"><line x1="0" y1="4" x2="24" y2="4" class="stroke-warning-500" stroke-width="2" /></svg>
        {{ t('autoRouter.focus.legend.shadowForward') }}
      </span>
      <span class="inline-flex items-center gap-1.5">
        <svg width="24" height="8" viewBox="0 0 24 8" aria-hidden="true"><line x1="0" y1="4" x2="24" y2="4" class="stroke-fg-muted opacity-60" stroke-width="1.75" stroke-dasharray="5 4" /></svg>
        {{ t('autoRouter.focus.legend.preview') }}
      </span>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, useToast } from '@/components/base'

/**
 * 拓扑顶部紧凑条：左侧展示可一键复制的接入示例与当前入口流向说明，右侧附 4 项 SVG 线型图例。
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
const toast = useToast()

const summary = computed(() => {
  if (props.state === 'off') return t('autoRouter.focus.off')
  if (props.state === 'disabled') return t('autoRouter.focus.disabled')
  const tiers = props.tiers.join(' / ') || '—'
  if (props.state === 'shadow') {
    return t('autoRouter.focus.shadow', { model: props.model, tiers, fallback: props.fallback || '—' })
  }
  return t('autoRouter.focus.active', { model: props.model, tiers })
})

function copyModel(): void {
  if (!props.model) return
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    void navigator.clipboard.writeText(props.model).catch(() => {})
  }
  toast.success(t('autoRouter.focus.copied', { model: props.model }))
}
</script>
