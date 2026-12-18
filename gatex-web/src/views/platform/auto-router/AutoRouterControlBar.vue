<template>
  <section class="gx-card space-y-3 px-4 py-3" data-test="ar-control">
    <div class="flex flex-wrap items-center gap-x-5 gap-y-3">
      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="text-caption text-fg-muted">{{ t('autoRouter.control.mode') }}</span>
        <div class="inline-flex overflow-hidden rounded-md border border-border" role="radiogroup" :aria-label="t('autoRouter.control.mode')">
          <button
            v-for="m in MODES"
            :key="m"
            type="button"
            role="radio"
            :aria-checked="config.mode === m"
            :class="[
              'px-3 py-1 text-caption transition-colors',
              config.mode === m ? 'bg-brand-500 text-white' : 'bg-surface text-fg-muted hover:text-fg'
            ]"
            :data-test="`ar-mode-${m}`"
            @click="setMode(m)"
          >
            {{ t(`autoRouter.control.mode${m === 'off' ? 'Off' : m === 'shadow' ? 'Shadow' : 'Active'}`) }}
          </button>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="text-caption text-fg-muted">{{ t('autoRouter.control.bias') }}</span>
        <div class="inline-flex overflow-hidden rounded-md border border-border" role="radiogroup" :aria-label="t('autoRouter.control.bias')">
          <button
            v-for="b in BIAS_PRESETS"
            :key="b"
            type="button"
            role="radio"
            :aria-checked="config.bias === b"
            :class="[
              'px-3 py-1 text-caption transition-colors',
              config.bias === b ? 'bg-brand-500 text-white' : 'bg-surface text-fg-muted hover:text-fg'
            ]"
            :data-test="`ar-bias-${b}`"
            @click="setBias(b)"
          >
            {{ t(`autoRouter.drawer.biasPreset.${b}`) }}
          </button>
        </div>
      </div>

      <div v-if="config.mode === 'shadow'" class="flex min-w-[240px] flex-1 flex-wrap items-center gap-x-2 gap-y-1">
        <span class="text-caption text-fg-muted">{{ t('autoRouter.control.shadowFallback') }}</span>
        <GxSelect
          id="ar-global-shadow"
          class="min-w-[200px] flex-1"
          :model-value="config.shadow_fallback_model ?? ''"
          :options="fallbackOptions"
          :placeholder="t('autoRouter.control.shadowFallbackPlaceholder')"
          :searchable="true"
          :creatable="true"
          :error="!!shadowError"
          :aria-label="t('autoRouter.control.shadowFallback')"
          data-test="ar-global-shadow"
          @update:model-value="setShadowFallback"
        />
        <p v-if="shadowError" class="gx-form-error w-full" data-test="ar-global-shadow-error">{{ shadowError }}</p>
      </div>

      <div class="ml-auto flex flex-wrap items-center gap-x-4 gap-y-1 text-caption">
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

        <GxButton size="sm" :disabled="reloading" :loading="reloading" data-test="ar-reload" @click="emit('reload')">
          {{ t('autoRouter.control.refresh') }}
        </GxButton>
      </div>
    </div>

    <p v-if="forceOff" class="rounded-md bg-warning-50 px-3 py-1.5 text-caption text-warning-700 ring-1 ring-warning-200" data-test="ar-forceoff-notice">
      {{ t('autoRouter.control.forceOff') }}
    </p>
  </section>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  BIAS_PRESETS,
  MODES,
  type AutoRouterConfig,
  type BiasPreset,
  type CatalogModel,
  type ClassifierHealth,
  type ClassifierStatus,
  type ConfigSource,
  type Mode,
  type SandboxAgentStatus
} from '@/api/autoRouter'
import { GxButton, GxSelect, GxTag, GxTooltip } from '@/components/base'
import { catalogLabel } from './catalog'

/**
 * 全局控制条：全局总开关（关闭 / 全局影子 / 正式启用）、默认偏好、全局影子兜底模型，
 * 以及配置来源 / 分类服务 / 助手状态 / 刷新。force_off 时给出明确提示。
 */
const props = defineProps<{
  config: AutoRouterConfig
  catalog: CatalogModel[]
  source: ConfigSource
  version: number
  classifier: ClassifierHealth
  sandbox: SandboxAgentStatus
  forceOff: boolean
  reloading: boolean
}>()

const emit = defineEmits<{
  (e: 'update:config', config: AutoRouterConfig): void
  (e: 'update:valid', valid: boolean): void
  (e: 'update:error', message: string): void
  (e: 'reload'): void
}>()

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

const sandboxReasonText = computed(() => {
  const reason = String(props.sandbox.reason ?? '')
  if (!reason) return ''
  const key = `autoRouter.status.sandboxReason.${reason}`
  return te(key) ? t(key) : reason
})

const sourceText = computed(() => t(`autoRouter.source.${props.source}`))

/** The shadow fallback must be a real model, never an auto alias. */
const fallbackOptions = computed(() =>
  props.catalog.filter((m) => m.code !== 'auto' && !m.code.startsWith('auto:')).map((m) => ({ value: m.code, label: catalogLabel(m) }))
)

function patch(partial: Partial<AutoRouterConfig>): void {
  emit('update:config', { ...props.config, ...partial })
}

function setMode(mode: Mode): void {
  patch({ mode })
}

function setBias(bias: BiasPreset): void {
  patch({ bias })
}

function setShadowFallback(value: string | number | boolean | null): void {
  const code = typeof value === 'string' ? value.trim() : ''
  patch({ shadow_fallback_model: code || null })
}

const shadowError = computed(() => {
  if (props.config.mode !== 'shadow') return ''
  const fb = (props.config.shadow_fallback_model ?? '').trim()
  if (!fb) return t('autoRouter.control.shadowFallbackRequired')
  if (fb === 'auto' || fb.startsWith('auto:')) return t('autoRouter.control.shadowFallbackAuto')
  return ''
})

const valid = computed(() => !shadowError.value)

watch(
  [valid, shadowError],
  ([v, err]) => {
    emit('update:valid', v)
    emit('update:error', err)
  },
  { immediate: true }
)
</script>
