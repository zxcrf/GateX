<template>
  <section class="gx-card space-y-4 p-4" data-test="ar-global">
    <CardHeader :title="t('autoRouter.global.title')" :subtitle="t('autoRouter.global.help')" class="!mb-0" />

    <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2 xl:grid-cols-4">
      <div>
        <label for="ar-global-mode" class="gx-form-label">{{ t('autoRouter.global.mode') }}</label>
        <GxSelect
          id="ar-global-mode"
          :model-value="config.mode"
          :options="modeOptions"
          :searchable="false"
          :aria-label="t('autoRouter.global.mode')"
          data-test="ar-global-mode"
          @update:model-value="setMode"
        />
        <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.global.modeHint') }}</p>
      </div>

      <div v-if="config.mode === 'shadow'">
        <label for="ar-global-shadow" class="gx-form-label">{{ t('autoRouter.global.shadowFallback') }}</label>
        <GxSelect
          id="ar-global-shadow"
          :model-value="config.shadow_fallback_model ?? ''"
          :options="fallbackOptions"
          :placeholder="t('autoRouter.global.shadowFallbackPlaceholder')"
          :searchable="true"
          :creatable="true"
          :error="!!shadowError"
          :aria-label="t('autoRouter.global.shadowFallback')"
          data-test="ar-global-shadow"
          @update:model-value="setShadowFallback"
        />
        <p v-if="shadowError" class="gx-form-error" data-test="ar-global-shadow-error">{{ shadowError }}</p>
        <p v-else class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.global.shadowFallbackHint') }}</p>
      </div>

      <div>
        <label for="ar-global-bias" class="gx-form-label">{{ t('autoRouter.global.bias') }}</label>
        <GxSelect
          id="ar-global-bias"
          :model-value="config.bias"
          :options="biasOptions"
          :searchable="false"
          :aria-label="t('autoRouter.global.bias')"
          data-test="ar-global-bias"
          @update:model-value="setBias"
        />
        <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.global.biasHint') }}</p>
      </div>

      <div>
        <label for="ar-global-tool-floor" class="gx-form-label">{{ t('autoRouter.global.toolFloor') }}</label>
        <GxSelect
          id="ar-global-tool-floor"
          :model-value="config.tool_floor"
          :options="tierOptions"
          :searchable="false"
          :aria-label="t('autoRouter.global.toolFloor')"
          data-test="ar-global-tool-floor"
          @update:model-value="setToolFloor"
        />
        <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.global.toolFloorHint') }}</p>
      </div>
    </div>

    <div>
      <button
        type="button"
        class="inline-flex items-center gap-1 text-caption text-brand-600 hover:text-brand-700"
        :aria-expanded="advancedOpen"
        data-test="ar-global-advanced-toggle"
        @click="advancedOpen = !advancedOpen"
      >
        <GxIcon :name="advancedOpen ? 'chevronUp' : 'chevronDown'" size="12px" />
        {{ advancedOpen ? t('autoRouter.global.advancedToggleHide') : t('autoRouter.global.advancedToggle') }}
      </button>

      <div v-show="advancedOpen" class="mt-4 space-y-4" data-test="ar-global-advanced">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
          <div>
            <label for="ar-global-decision-url" class="gx-form-label">{{ t('autoRouter.global.decisionServiceUrl') }}</label>
            <GxInput
              id="ar-global-decision-url"
              :model-value="config.decision_service_url ?? ''"
              :placeholder="t('autoRouter.global.decisionServiceUrlPlaceholder')"
              data-test="ar-global-decision-url"
              @update:model-value="setDecisionURL"
            />
          </div>
          <div>
            <label for="ar-global-decision-timeout" class="gx-form-label">{{ t('autoRouter.global.decisionTimeoutMs') }}</label>
            <GxInput
              id="ar-global-decision-timeout"
              type="number"
              :model-value="config.decision_timeout_ms === null ? '' : String(config.decision_timeout_ms)"
              :min="String(AUTO_ROUTER_LIMITS.decisionTimeoutMs.min)"
              :max="String(AUTO_ROUTER_LIMITS.decisionTimeoutMs.max)"
              :error="timeoutError"
              data-test="ar-global-decision-timeout"
              @update:model-value="(v) => setNumber('decision_timeout_ms', v)"
            />
            <p v-if="timeoutError" class="gx-form-error" data-test="ar-global-timeout-error">{{ timeoutError }}</p>
          </div>
          <div>
            <label for="ar-global-session-ttl" class="gx-form-label">{{ t('autoRouter.global.sessionTtlSec') }}</label>
            <GxInput
              id="ar-global-session-ttl"
              type="number"
              :model-value="config.session_ttl_sec === null ? '' : String(config.session_ttl_sec)"
              :min="String(AUTO_ROUTER_LIMITS.sessionTtlSec.min)"
              :max="String(AUTO_ROUTER_LIMITS.sessionTtlSec.max)"
              :error="ttlError"
              data-test="ar-global-session-ttl"
              @update:model-value="(v) => setNumber('session_ttl_sec', v)"
            />
            <p v-if="ttlError" class="gx-form-error" data-test="ar-global-ttl-error">{{ ttlError }}</p>
          </div>
        </div>

        <div class="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
          <label class="gx-check-label">
            <GxToggle :model-value="!!config.expose_in_models_list" data-test="ar-global-expose" @update:model-value="(v) => patch({ expose_in_models_list: v })" />
            <span>{{ t('autoRouter.global.exposeInModelsList') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle :model-value="!!config.allow_tier_fallback" data-test="ar-global-allow-fallback" @update:model-value="(v) => patch({ allow_tier_fallback: v })" />
            <span>{{ t('autoRouter.global.allowTierFallback') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle :model-value="!!config.explicit_tier_fallback" data-test="ar-global-explicit-fallback" @update:model-value="(v) => patch({ explicit_tier_fallback: v })" />
            <span>{{ t('autoRouter.global.explicitTierFallback') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle :model-value="!!config.tool_error_upgrade" data-test="ar-global-tool-upgrade" @update:model-value="(v) => patch({ tool_error_upgrade: v })" />
            <span>{{ t('autoRouter.global.toolErrorUpgrade') }}</span>
          </label>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AUTO_ROUTER_LIMITS,
  BIAS_PRESETS,
  MODES,
  TIERS,
  type AutoRouterConfig,
  type BiasPreset,
  type CatalogModel,
  type Mode,
  type Tier
} from '@/api/autoRouter'
import { GxInput, GxSelect, GxToggle } from '@/components/base'
import { CardHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { catalogLabel } from './catalog'

/**
 * 全局运行设置（DBConfig 顶层字段）：运行模式、影子回退、全局倾向、工具最低档，
 * 以及分类服务地址/超时、会话 TTL 与四个布尔开关。只改草稿，由页面统一保存。
 */
const props = defineProps<{
  config: AutoRouterConfig
  catalog: CatalogModel[]
}>()

const emit = defineEmits<{
  (e: 'update:config', config: AutoRouterConfig): void
  (e: 'update:valid', valid: boolean): void
}>()

const { t } = useI18n()

const advancedOpen = ref(false)

const modeOptions = computed(() => MODES.map((m) => ({ value: m, label: t(`autoRouter.global.modeOption.${m}`) })))
const biasOptions = computed(() => BIAS_PRESETS.map((b) => ({ value: b, label: t(`autoRouter.form.biasPreset.${b}`) })))
const tierOptions = computed(() => TIERS.map((tier) => ({ value: tier, label: t(`autoRouter.layer2.tier.${tier}`) })))

/** The shadow fallback must be a real model, never an auto alias. */
const fallbackOptions = computed(() =>
  props.catalog.filter((m) => m.code !== 'auto' && !m.code.startsWith('auto:')).map((m) => ({ value: m.code, label: catalogLabel(m) }))
)

function patch(partial: Partial<AutoRouterConfig>): void {
  emit('update:config', { ...props.config, ...partial })
}

function setMode(value: string | number | boolean | null): void {
  const mode = MODES.find((m) => m === value) ?? 'off'
  patch({ mode: mode as Mode })
}

function setShadowFallback(value: string | number | boolean | null): void {
  const code = typeof value === 'string' ? value.trim() : ''
  patch({ shadow_fallback_model: code || null })
}

function setBias(value: string | number | boolean | null): void {
  const bias = BIAS_PRESETS.find((b) => b === value) ?? 'balanced'
  patch({ bias: bias as BiasPreset })
}

function setToolFloor(value: string | number | boolean | null): void {
  const tier = TIERS.find((x) => x === value) ?? 'balanced'
  patch({ tool_floor: tier as Tier })
}

function setDecisionURL(value: string): void {
  const url = value.trim()
  patch({ decision_service_url: url || null })
}

function setNumber(field: 'session_ttl_sec' | 'decision_timeout_ms', raw: string): void {
  const s = raw.trim()
  if (!s) {
    patch({ [field]: null })
    return
  }
  const n = Number(s)
  patch({ [field]: Number.isFinite(n) ? n : null })
}

const ttlError = computed(() => {
  const v = props.config.session_ttl_sec
  if (v === null) return ''
  const { min, max } = AUTO_ROUTER_LIMITS.sessionTtlSec
  return Number.isInteger(v) && v >= min && v <= max ? '' : t('autoRouter.global.rangeError', { min, max })
})

const timeoutError = computed(() => {
  const v = props.config.decision_timeout_ms
  if (v === null) return ''
  const { min, max } = AUTO_ROUTER_LIMITS.decisionTimeoutMs
  return Number.isInteger(v) && v >= min && v <= max ? '' : t('autoRouter.global.rangeError', { min, max })
})

const shadowError = computed(() => {
  if (props.config.mode !== 'shadow') return ''
  const fb = (props.config.shadow_fallback_model ?? '').trim()
  if (!fb) return t('autoRouter.global.shadowRequired')
  if (fb === 'auto' || fb.startsWith('auto:')) return t('autoRouter.global.shadowAuto')
  return ''
})

const valid = computed(() => !ttlError.value && !timeoutError.value && !shadowError.value)

watch(valid, (v) => emit('update:valid', v), { immediate: true })
</script>
