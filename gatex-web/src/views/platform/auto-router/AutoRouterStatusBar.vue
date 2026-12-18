<template>
  <section class="gx-card space-y-3 px-4 py-3" data-test="ar-status">
    <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
        <h2 class="text-title font-semibold text-fg">{{ t('autoRouter.title') }}</h2>
        <GxTag :tone="statusTone" data-test="ar-status-badge">{{ statusText }}</GxTag>
        <span class="text-caption text-fg-muted">{{ t('autoRouter.subtitle') }}</span>
      </div>

      <div class="ml-auto flex shrink-0 flex-wrap items-center gap-2">
        <GxButton data-test="ar-sandbox-open" @click="emit('open-sandbox')">
          <template #icon><GxIcon name="play" size="14px" /></template>
          {{ t('autoRouter.header.testRoute') }}
        </GxButton>
        <GxButton variant="primary" :disabled="!dirty || saving || conflict || invalid" :loading="saving" data-test="ar-save" @click="emit('save')">
          {{ saving ? t('autoRouter.header.saving') : t('autoRouter.header.save') }}
        </GxButton>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-x-5 gap-y-2 text-caption">
      <span class="inline-flex items-center gap-1.5" data-test="ar-source">
        <span class="text-fg-muted">{{ t('autoRouter.source.label') }}</span>
        <GxTag :tone="source === 'force_off' ? 'warning' : 'neutral'">{{ sourceText }}</GxTag>
      </span>

      <span class="tabular-nums text-fg-muted" data-test="ar-version">{{ t('autoRouter.status.version', { version }) }}</span>

      <span class="inline-flex items-center gap-1.5" data-test="ar-classifier">
        <span class="text-fg-muted">{{ t('autoRouter.status.classifier') }}</span>
        <GxTooltip v-if="classifier.status === 'unhealthy' && classifier.error" :content="classifier.error" width-class="w-72" class="!ml-0">
          <template #trigger>
            <GxTag tone="danger" class="cursor-help">{{ classifierText }}</GxTag>
          </template>
        </GxTooltip>
        <GxTag v-else :tone="CLASSIFIER_TONE[classifier.status]">{{ classifierText }}</GxTag>
      </span>

      <span class="inline-flex items-center gap-1.5" data-test="ar-sandbox">
        <span class="text-fg-muted">{{ t('autoRouter.status.sandbox') }}</span>
        <GxTag :tone="sandbox.enabled ? 'success' : 'neutral'">
          {{ sandbox.enabled ? t('autoRouter.status.sandboxOn') : t('autoRouter.status.sandboxOff') }}
        </GxTag>
        <span v-if="!sandbox.enabled && sandboxReasonText" class="text-fg-muted">{{ sandboxReasonText }}</span>
      </span>

      <GxButton class="ml-auto" size="sm" :disabled="saving" :loading="reloading" data-test="ar-reload" @click="emit('reload')">
        {{ t('autoRouter.header.reload') }}
      </GxButton>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ClassifierHealth, ClassifierStatus, ConfigSource, Mode, SandboxAgentStatus } from '@/api/autoRouter'
import { GxButton, GxTag, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * 智能路由页头：标题 + 当前状态徽标 + 一句话说明，右侧「测试路由 / 保存配置」；
 * 次行弱化展示配置来源、分类服务、AI 调优助手与刷新。
 */
const props = defineProps<{
  source: ConfigSource
  version: number
  classifier: ClassifierHealth
  sandbox: SandboxAgentStatus
  /** The effective global mode (force_off already folded into off). */
  mode: Mode
  forceOff: boolean
  dirty: boolean
  saving: boolean
  reloading: boolean
  /** A 409 conflict: the page holds a stale version, so saving again would only repeat it. */
  conflict?: boolean
  /** The global panel has an out-of-range or missing value; saving is blocked until fixed. */
  invalid?: boolean
}>()

const emit = defineEmits<{ (e: 'save'): void; (e: 'reload'): void; (e: 'open-sandbox'): void }>()

const { t, te } = useI18n()

const CLASSIFIER_TONE: Record<ClassifierStatus, 'neutral' | 'success' | 'danger'> = {
  unconfigured: 'neutral',
  unknown: 'neutral',
  healthy: 'success',
  unhealthy: 'danger'
}

const CLASSIFIER_LABEL: Record<ClassifierStatus, string> = {
  unconfigured: 'autoRouter.status.classifierUnconfigured',
  unknown: 'autoRouter.status.classifierUnknown',
  healthy: 'autoRouter.status.classifierHealthy',
  unhealthy: 'autoRouter.status.classifierUnhealthy'
}

const classifierText = computed(() => {
  const label = t(CLASSIFIER_LABEL[props.classifier.status] ?? CLASSIFIER_LABEL.unknown)
  const ms = props.classifier.latency_ms
  if (props.classifier.status === 'healthy' && typeof ms === 'number' && Number.isFinite(ms)) {
    return `${label} · ${t('autoRouter.status.classifierLatency', { ms: Math.round(ms) })}`
  }
  return label
})

/** A reason the console does not know yet is shown as the server sent it. */
const sandboxReasonText = computed(() => {
  const reason = String(props.sandbox.reason ?? '')
  if (!reason) return ''
  const key = `autoRouter.status.sandboxReason.${reason}`
  return te(key) ? t(key) : reason
})

const sourceText = computed(() => {
  if (props.source === 'db') return `${t('autoRouter.source.db')} ${t('autoRouter.status.version', { version: props.version })}`
  return t(`autoRouter.source.${props.source}`)
})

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
