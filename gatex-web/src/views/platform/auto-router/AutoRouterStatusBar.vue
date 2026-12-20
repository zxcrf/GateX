<template>
  <section class="gx-card flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3" data-test="ar-status">
    <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
      <h2 class="text-title font-semibold text-fg">{{ t('autoRouter.title') }}</h2>
      <GxTag :tone="statusTone" data-test="ar-status-badge">{{ statusText }}</GxTag>
      <span class="text-caption text-fg-muted" data-test="ar-guidance">{{ t('autoRouter.header.guidance') }}</span>
    </div>

    <div class="ml-auto flex shrink-0 flex-wrap items-center gap-2">
      <GxButton :aria-expanded="advancedOpen" data-test="ar-advanced-toggle" @click="emit('toggle-advanced')">
        <template #icon><GxIcon :name="advancedOpen ? 'chevronUp' : 'chevronDown'" size="14px" /></template>
        {{ advancedOpen ? t('autoRouter.header.advancedHide') : t('autoRouter.header.advanced') }}
      </GxButton>
      <GxButton v-if="showShadowObserve" data-test="ar-shadow-observe-open" @click="emit('open-shadow-observe')">
        <template #icon><GxIcon name="eye" size="14px" /></template>
        {{ t('autoRouter.shadowObserve.headerButton') }}
        <GxTag tone="neutral" class="ml-1">{{ shadowTotal }}</GxTag>
      </GxButton>
      <GxButton data-test="ar-sandbox-open" @click="emit('open-sandbox')">
        <template #icon><GxIcon name="play" size="14px" /></template>
        {{ t('autoRouter.header.testRoute') }}
      </GxButton>
      <GxButton variant="primary" :disabled="!dirty || saving || conflict || invalid" :loading="saving" data-test="ar-save" @click="emit('save')">
        {{ saving ? t('autoRouter.header.saving') : t('autoRouter.header.save') }}
      </GxButton>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Mode } from '@/api/autoRouter'
import { GxButton, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * 智能路由页头：标题 + 全局生效状态徽标 + 一句引导；右侧「高级参数 / 测试路由 / 保存配置」。
 */
const props = defineProps<{
  /** The effective global mode (force_off already folded into off). */
  mode: Mode
  forceOff: boolean
  dirty: boolean
  saving: boolean
  conflict?: boolean
  invalid?: boolean
  advancedOpen: boolean
  shadowTotal: number
  showShadowObserve: boolean
}>()

const emit = defineEmits<{
  (e: 'save'): void
  (e: 'open-sandbox'): void
  (e: 'open-shadow-observe'): void
  (e: 'toggle-advanced'): void
}>()

const { t } = useI18n()

const statusText = computed(() => {
  if (props.forceOff) return t('autoRouter.header.status.force_off')
  return t(`autoRouter.header.status.${props.mode}`)
})

const statusTone = computed<'neutral' | 'success' | 'warning' | 'brand'>(() => {
  if (props.forceOff) return 'warning'
  if (props.mode === 'active') return 'success'
  if (props.mode === 'shadow') return 'brand'
  return 'neutral'
})
</script>
