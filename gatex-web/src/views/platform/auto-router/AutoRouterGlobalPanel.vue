<template>
  <section v-show="open" class="gx-card space-y-4 p-4" data-test="ar-advanced">
    <CardHeader :title="t('autoRouter.advanced.title')" :subtitle="t('autoRouter.advanced.subtitle')" class="!mb-0" />

    <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2 xl:grid-cols-4">
      <div>
        <label for="ar-global-tool-floor" class="gx-form-label">{{ t('autoRouter.advanced.toolFloor') }}</label>
        <GxSelect
          id="ar-global-tool-floor"
          :model-value="config.tool_floor"
          :options="tierOptions"
          :searchable="false"
          :aria-label="t('autoRouter.advanced.toolFloor')"
          data-test="ar-global-tool-floor"
          @update:model-value="setToolFloor"
        />
        <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.advanced.toolFloorHint') }}</p>
      </div>
      <div>
        <label for="ar-global-decision-url" class="gx-form-label">{{ t('autoRouter.advanced.decisionServiceUrl') }}</label>
        <div class="flex items-start gap-2">
          <GxInput
            id="ar-global-decision-url"
            class="min-w-0 flex-1"
            :model-value="config.decision_service_url ?? ''"
            :placeholder="t('autoRouter.advanced.decisionServiceUrlPlaceholder')"
            data-test="ar-global-decision-url"
            @update:model-value="setDecisionURL"
          />
          <GxButton
            size="sm"
            class="shrink-0"
            :loading="testingClassifier"
            :disabled="testingClassifier"
            data-test="ar-test-classifier"
            @click="runTestClassifier"
          >
            {{ testingClassifier ? t('autoRouter.advanced.testingClassifier') : t('autoRouter.advanced.testClassifier') }}
          </GxButton>
        </div>
        <p
          v-if="classifierTestMsg"
          :class="['mt-1 text-caption', classifierTestOk ? 'text-success-600' : 'text-danger-600']"
          data-test="ar-test-classifier-result"
        >
          {{ classifierTestMsg }}
        </p>
        <p v-else class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.advanced.decisionServiceUrlHint') }}</p>
      </div>
      <div>
        <label for="ar-global-decision-timeout" class="gx-form-label">{{ t('autoRouter.advanced.decisionTimeoutMs') }}</label>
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
        <label for="ar-global-session-ttl" class="gx-form-label">{{ t('autoRouter.advanced.sessionTtlSec') }}</label>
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
        <p v-else class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.advanced.sessionTtlHint') }}</p>
      </div>
    </div>

    <div class="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
      <label class="gx-check-label">
        <GxToggle :model-value="!!config.expose_in_models_list" data-test="ar-global-expose" @update:model-value="(v) => patch({ expose_in_models_list: v })" />
        <span>{{ t('autoRouter.advanced.exposeInModelsList') }}</span>
      </label>
      <div>
        <label class="gx-check-label">
          <GxToggle :model-value="!!config.allow_tier_fallback" data-test="ar-global-allow-fallback" @update:model-value="(v) => patch({ allow_tier_fallback: v })" />
          <span>{{ t('autoRouter.advanced.allowTierFallback') }}</span>
        </label>
        <p class="mt-1 text-caption text-fg-muted" data-test="ar-global-allow-fallback-hint">
          {{ t('autoRouter.advanced.allowTierFallbackHint') }}
        </p>
      </div>
      <div>
        <label class="gx-check-label">
          <GxToggle :model-value="!!config.explicit_tier_fallback" data-test="ar-global-explicit-fallback" @update:model-value="(v) => patch({ explicit_tier_fallback: v })" />
          <span>{{ t('autoRouter.advanced.explicitTierFallback') }}</span>
        </label>
        <p class="mt-1 text-caption text-fg-muted" data-test="ar-global-explicit-fallback-hint">
          {{ t('autoRouter.advanced.explicitTierFallbackHint') }}
        </p>
      </div>
      <div>
        <label class="gx-check-label">
          <GxToggle :model-value="!!config.tool_error_upgrade" data-test="ar-global-tool-upgrade" @update:model-value="(v) => patch({ tool_error_upgrade: v })" />
          <span>{{ t('autoRouter.advanced.toolErrorUpgrade') }}</span>
        </label>
        <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.advanced.toolErrorUpgradeHint') }}</p>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AUTO_ROUTER_LIMITS,
  TIERS,
  testAutoRouterClassifier,
  type AutoRouterConfig,
  type Tier
} from '@/api/autoRouter'
import { errorMessage } from '@/api/errors'
import { GxButton, GxInput, GxSelect, GxToggle } from '@/components/base'
import { CardHeader } from '@/components/house'

/**
 * 高级参数折叠面板（默认折叠，由顶栏「高级参数」展开/收起）：收纳全部低频全局参数，
 * 不丢失任何既有 DBConfig 可编辑字段。只改草稿，由页面统一保存。
 */
const props = defineProps<{
  config: AutoRouterConfig
  open: boolean
}>()

const emit = defineEmits<{
  (e: 'update:config', config: AutoRouterConfig): void
  (e: 'update:valid', valid: boolean): void
  (e: 'update:error', message: string): void
}>()

const { t } = useI18n()

const tierOptions = computed(() => TIERS.map((tier) => ({ value: tier, label: t(`autoRouter.step1.tier.${tier}`) })))

function patch(partial: Partial<AutoRouterConfig>): void {
  emit('update:config', { ...props.config, ...partial })
}

function setToolFloor(value: string | number | boolean | null): void {
  const tier = TIERS.find((x) => x === value) ?? 'balanced'
  patch({ tool_floor: tier as Tier })
}

const testingClassifier = ref(false)
const classifierTestMsg = ref('')
const classifierTestOk = ref(false)

function setDecisionURL(value: string): void {
  const url = value.trim()
  classifierTestMsg.value = ''
  classifierTestOk.value = false
  patch({ decision_service_url: url || null })
}

async function runTestClassifier(): Promise<void> {
  const raw = (props.config.decision_service_url ?? '').trim()
  if (!/^https?:\/\/[^/\s]+/i.test(raw)) {
    classifierTestOk.value = false
    classifierTestMsg.value = t('autoRouter.advanced.testClassifierEmpty')
    return
  }
  const timeout = Math.min(2000, Math.max(50, Math.round(props.config.decision_timeout_ms ?? 1000)))
  testingClassifier.value = true
  classifierTestMsg.value = ''
  try {
    const res = await testAutoRouterClassifier(raw, timeout)
    classifierTestOk.value = res.ok
    if (res.ok) {
      const backend = res.backend ? `（${res.backend}）` : ''
      classifierTestMsg.value = t('autoRouter.advanced.testClassifierOk', {
        ms: Math.round(res.latency_ms),
        backend
      })
    } else {
      classifierTestMsg.value = t('autoRouter.advanced.testClassifierFail', {
        error: res.error || res.status || 'unknown'
      })
    }
  } catch (e) {
    classifierTestOk.value = false
    classifierTestMsg.value = t('autoRouter.advanced.testClassifierFail', { error: errorMessage(e) })
  } finally {
    testingClassifier.value = false
  }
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
  return Number.isInteger(v) && v >= min && v <= max ? '' : t('autoRouter.advanced.rangeError', { min, max })
})

const timeoutError = computed(() => {
  const v = props.config.decision_timeout_ms
  if (v === null) return ''
  const { min, max } = AUTO_ROUTER_LIMITS.decisionTimeoutMs
  return Number.isInteger(v) && v >= min && v <= max ? '' : t('autoRouter.advanced.rangeError', { min, max })
})

const valid = computed(() => !ttlError.value && !timeoutError.value)
const firstError = computed(() => ttlError.value || timeoutError.value)

watch(
  [valid, firstError],
  ([v, err]) => {
    emit('update:valid', v)
    emit('update:error', err)
  },
  { immediate: true }
)
</script>
