<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('qos.drawer.editTitle', { name: editing.name }) : t('qos.drawer.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="qos-queue-form" class="space-y-4" novalidate autocomplete="off" @submit.prevent="submit">
      <!-- Card 1: Identity, preset quick-fill dropdown, priority & routing -->
      <DrawerSection :title="t('qos.drawer.basicSection')">
        <template v-if="!editing && templates.length > 0" #extra>
          <GxDropdown align="right" :min-width="240">
            <template #trigger="{ open, triggerAttrs }">
              <GxButton size="sm" data-test="qos-preset-trigger" v-bind="triggerAttrs">
                {{ t('qos.drawer.applyPreset') }}
                <GxIcon name="chevronDown" size="14px" :class="['ml-1 transition-transform', open && 'rotate-180']" />
              </GxButton>
            </template>
            <div class="max-h-72 overflow-y-auto">
              <GxDropdownItem
                v-for="tpl in templates"
                :key="tpl.id"
                :data-test="`qos-preset-${tpl.code}`"
                @click="applyTemplate(tpl)"
              >
                {{ tpl.name }}
                <template #hint>
                  {{ t('qos.drawer.presetItemHint', { p: tpl.default_priority, min: tpl.default_min_pct, wait: tpl.default_max_wait_seconds }) }}
                </template>
              </GxDropdownItem>
            </div>
            <div v-if="form.template_id !== null" class="my-1 h-px bg-border" role="separator"></div>
            <GxDropdownItem v-if="form.template_id !== null" data-test="qos-preset-reset" @click="resetToDefaults">
              {{ t('qos.drawer.resetDefaults') }}
            </GxDropdownItem>
          </GxDropdown>
        </template>
        <div class="space-y-4">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
            <GxInput
              id="qos-name"
              v-model="form.name"
              :label="t('qos.drawer.name')"
              :placeholder="t('qos.drawer.namePlaceholder')"
              :error="msg('name')"
              required
              maxlength="100"
              data-test="qos-name"
            />
            <GxInput
              id="qos-code"
              v-model="form.code"
              :label="t('qos.drawer.code')"
              :placeholder="t('qos.drawer.queueCodePlaceholder')"
              :hint="t('qos.drawer.queueCodeHint')"
              :error="msg('code')"
              required
              maxlength="64"
              data-test="qos-code"
            />
            <div class="sm:col-span-2">
              <GxInput
                id="qos-group-tag"
                v-model="form.group_tag"
                :label="t('qos.drawer.groupTag')"
                :placeholder="t('qos.drawer.groupTagPlaceholder')"
                :hint="t('qos.drawer.groupTagHint')"
                :error="msg('group_tag')"
                maxlength="64"
                data-test="qos-group-tag"
              />
            </div>
            <div class="sm:col-span-2">
              <GxTextArea
                id="qos-desc"
                v-model="form.description"
                :label="t('qos.drawer.description')"
                :placeholder="t('qos.drawer.descriptionPlaceholder')"
                rows="2"
                data-test="qos-desc"
              />
            </div>
            <div>
              <label for="qos-priority" class="gx-form-label">{{ t('qos.drawer.priority') }}</label>
              <GxSelect id="qos-priority" v-model="form.priority" :options="priorityOptions" data-test="qos-priority" />
              <p class="gx-form-help">{{ t('qos.drawer.priorityHint') }}</p>
              <p v-if="msg('priority')" class="gx-form-error">{{ msg('priority') }}</p>
            </div>
            <div>
              <label for="qos-policy" class="gx-form-label">{{ t('qos.drawer.routingPolicy') }}</label>
              <GxSelect id="qos-policy" v-model="form.routing_policy_id" :options="policyOptions" clearable data-test="qos-policy" />
            </div>
          </div>

          <GxAlert v-if="highCacheHit" type="warning" data-test="qos-cache-warning">
            {{ t('qos.drawer.profileCacheWarning') }}
          </GxAlert>
          <GxAlert v-if="longInputHighBorrow" type="warning" data-test="qos-long-input-warning">
            {{ t('qos.drawer.profileLongInputWarning') }}
          </GxAlert>
        </div>
      </DrawerSection>

      <!-- Card 2: Queueing & overflow policy (master overflow switch first; fail_fast hides wait controls) -->
      <DrawerSection :title="t('qos.drawer.queueOverflowSection')" data-test="qos-queue-overflow-section">
        <div class="space-y-4">
          <div>
            <label for="qos-overflow" class="gx-form-label">{{ t('qos.drawer.overflowMode') }}</label>
            <GxSelect id="qos-overflow" v-model="form.overflow_mode" :options="overflowOptions" data-test="qos-overflow" />
            <p class="gx-form-help">{{ t('qos.drawer.overflowHint') }}</p>
            <p v-if="form.overflow_mode === 'fallback'" class="mt-1 text-caption text-fg-muted" data-test="qos-overflow-fallback-guide">
              {{ t('qos.drawer.overflowFallbackGuide') }}
              <RouterLink to="/platform/models" class="gx-link">{{ t('qos.drawer.overflowCatalogLink') }} →</RouterLink>
            </p>
          </div>

          <GxAlert v-if="form.overflow_mode === 'fail_fast'" type="info" data-test="qos-failfast-note">
            {{ t('qos.drawer.failFastNote') }}
          </GxAlert>

          <div v-else class="space-y-4">
            <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
              <GxInput
                id="qos-wait"
                v-model="form.max_wait_seconds"
                :label="t('qos.drawer.maxWaitSeconds')"
                :hint="t('qos.drawer.maxWaitHint')"
                :error="msg('max_wait_seconds')"
                inputmode="numeric"
                data-test="qos-wait"
              />
              <div class="space-y-2">
                <span class="gx-form-label block">{{ t('qos.drawer.waitDepthMode') }}</span>
                <Segmented
                  v-model="form.wait_depth_mode"
                  :label="t('qos.drawer.waitDepthMode')"
                  :options="waitDepthModeOptions"
                  size="sm"
                  data-test="qos-wait-depth-mode"
                />
                <GxInput
                  id="qos-wait-depth-value"
                  v-model="form.wait_depth_value"
                  :label="form.wait_depth_mode === 'fixed' ? t('qos.drawer.waitDepthValueFixed') : t('qos.drawer.waitDepthValuePct')"
                  :hint="form.wait_depth_mode === 'fixed' ? t('qos.drawer.waitDepthHintFixed') : t('qos.drawer.waitDepthHintPct')"
                  :error="msg('wait_depth_value')"
                  inputmode="numeric"
                  data-test="qos-wait-depth-value"
                />
              </div>
            </div>
            <GxAlert v-if="waitOver45" type="warning" data-test="qos-wait-over45-warning">
              {{ t('qos.drawer.waitOver45Warning') }}
            </GxAlert>
          </div>
        </div>
      </DrawerSection>

      <!-- Card 2: QoS billing multiplier tier (lower QoS bills less, higher QoS bills more) -->
      <DrawerSection :title="t('qos.drawer.billingMultiplier')">
        <div class="space-y-2" data-test="qos-billing">
          <Segmented
            v-model="form.billing_multiplier"
            :label="t('qos.drawer.billingMultiplier')"
            :options="billingOptions"
            size="md"
            data-test="qos-billing-multiplier"
          />
          <p class="text-body text-fg" data-test="qos-billing-desc">{{ t(`qos.drawer.billingTierDesc.${billingTierOf(Number(form.billing_multiplier))}`) }}</p>
          <p class="gx-form-help">{{ t('qos.drawer.billingMultiplierHint') }}</p>
          <p v-if="msg('billing_multiplier')" class="gx-form-error">{{ msg('billing_multiplier') }}</p>
        </div>
      </DrawerSection>

      <!-- Card 3: Concurrency min/max & hard reserve protection -->
      <DrawerSection :title="t('qos.drawer.quotaSection')">
        <div class="space-y-4">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
            <GxInput
              id="qos-min-pct"
              v-model="form.min_pct"
              :label="t('qos.drawer.minPct')"
              :hint="minHint"
              :error="msg('min_pct')"
              :disabled="!!editing?.is_default"
              inputmode="numeric"
              data-test="qos-min-pct"
            />
            <GxInput
              id="qos-max-pct"
              v-model="form.max_pct"
              :label="t('qos.drawer.maxPct')"
              :hint="t('qos.drawer.maxPctHint')"
              :error="msg('max_pct')"
              inputmode="numeric"
              data-test="qos-max-pct"
            />
          </div>

          <!-- Live 100% balance preview -->
          <div class="space-y-1.5 rounded-lg border border-border bg-surface-2 p-3" data-test="qos-drawer-balance">
            <div class="flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
              <span>{{ t('qos.balance.title') }}</span>
              <span class="tabular-nums">{{ t('qos.balance.allocated', { n: previewAllocatedPct, def: previewDefaultPct, defaultName: defaultQueueName }) }}</span>
            </div>
            <div class="flex h-3 w-full overflow-hidden rounded-full bg-surface">
              <div
                v-for="seg in balanceSegments"
                :key="seg.key"
                :class="seg.color"
                :style="{ width: `${seg.pct}%` }"
                :title="`${seg.label}: ${seg.pct}%`"
              />
            </div>
            <div class="flex flex-wrap gap-x-4 gap-y-1 text-caption text-fg-muted">
              <span v-for="seg in balanceSegments" :key="seg.key" class="inline-flex items-center gap-1.5">
                <span class="inline-block h-2 w-2 rounded-full" :class="seg.color" />
                <span>{{ seg.label }} {{ seg.pct }}%</span>
              </span>
            </div>
          </div>

          <div class="flex items-start justify-between gap-3 rounded-lg border border-border p-3">
            <div>
              <div class="text-body font-medium text-fg">{{ t('qos.drawer.hardReserve') }}</div>
              <p class="text-caption text-fg-muted">{{ t('qos.drawer.hardReserveHint') }}</p>
            </div>
            <GxToggle v-model="form.hard_reserve" data-test="qos-hard-reserve" />
          </div>
        </div>
      </DrawerSection>

      <!-- Card 4: Collapsible advanced & reference settings -->
      <DrawerSection :title="t('qos.drawer.advancedSection')" :collapsed="!advancedOpen">
        <template #extra>
          <GxButton size="sm" variant="text" data-test="qos-advanced-toggle" @click="advancedOpen = !advancedOpen">
            {{ t(advancedOpen ? 'qos.drawer.collapseAdvanced' : 'qos.drawer.expandAdvanced') }}
          </GxButton>
        </template>

        <div class="space-y-4" data-test="qos-advanced-panel">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
            <GxInput
              id="qos-per-key"
              v-model="form.per_key_max"
              :label="t('qos.drawer.perKeyMax')"
              :hint="t('qos.drawer.perKeyMaxHint')"
              :error="msg('per_key_max')"
              inputmode="numeric"
              data-test="qos-per-key"
            />
            <GxInput
              id="qos-per-user"
              v-model="form.per_user_max"
              :label="t('qos.drawer.perUserMax')"
              :hint="t('qos.drawer.perUserMaxHint')"
              :error="msg('per_user_max')"
              inputmode="numeric"
              data-test="qos-per-user"
            />
          </div>

          <div class="space-y-3 border-t border-border pt-4">
            <GxAlert type="info">{{ t('qos.drawer.profileInfoAlert') }}</GxAlert>
            <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-3">
              <GxInput
                id="qos-isl"
                v-model="form.profile_isl"
                :label="t('qos.drawer.profileISL')"
                :error="msg('profile_isl')"
                inputmode="numeric"
                data-test="qos-isl"
              />
              <GxInput
                id="qos-osl"
                v-model="form.profile_osl"
                :label="t('qos.drawer.profileOSL')"
                :error="msg('profile_osl')"
                inputmode="numeric"
                data-test="qos-osl"
              />
              <GxInput
                id="qos-cache"
                v-model="form.profile_cache_hit_pct"
                :label="t('qos.drawer.profileCacheHit')"
                :error="msg('profile_cache_hit_pct')"
                inputmode="numeric"
                data-test="qos-cache"
              />
            </div>
          </div>
        </div>
      </DrawerSection>
    </form>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted" data-test="qos-hot-reload-hint">{{ t('qos.drawer.hotReloadHint') }}</span>
      <GxButton @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" data-test="qos-save" @click="submit">{{ t('qos.drawer.save') }}</GxButton>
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
import { RouterLink } from 'vue-router'
import { errorKey, errorMessage } from '@/api/errors'
import {
  QOS_BILLING_MULTIPLIERS,
  QOS_DEFAULT_BILLING_MULTIPLIER,
  QOS_LIMITS,
  QOS_OVERFLOW_MODES,
  QOS_PRIORITIES,
  QOS_QUEUE_CODE_RE,
  billingTierOf,
  createQoSQueue,
  formatBillingMultiplier,
  isQoSBillingMultiplier,
  normalizeQueueCode,
  updateQoSQueue,
  type QoSBillingMultiplier,
  type QoSOverflowMode,
  type QoSQueue,
  type QoSTemplate,
  type QoSWaitDepthMode
} from '@/api/qos'
import type { RoutingPolicy } from '@/api/routingPolicies'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxDropdown, GxDropdownItem, GxInput, GxSelect, GxTextArea, GxToggle, useToast } from '@/components/base'
import { DrawerSection, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'

interface Props {
  show: boolean
  editing: QoSQueue | null
  queues: QoSQueue[]
  templates: QoSTemplate[]
  policies: RoutingPolicy[]
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', q: QoSQueue): void }>()

const { t } = useI18n()
const toast = useToast()

const SEG_TONES = ['bg-brand-600', 'bg-success-500', 'bg-warning-500', 'bg-info-500'] as const

interface QueueForm {
  name: string
  code: string
  group_tag: string
  description: string
  template_id: number | null
  priority: number
  max_wait_seconds: string
  wait_depth_mode: QoSWaitDepthMode
  wait_depth_value: string
  overflow_mode: QoSOverflowMode
  routing_policy_id: number | null
  profile_isl: string
  profile_osl: string
  profile_cache_hit_pct: string
  min_pct: string
  max_pct: string
  hard_reserve: boolean
  per_key_max: string
  per_user_max: string
  /** The multiplier as text ("0.5" | "1" | "1.5"): the segmented switch takes string values. */
  billing_multiplier: string
}

const blankForm = (remainPct = 10): QueueForm => {
  const defMin = Math.min(10, Math.max(0, Math.floor(remainPct)))
  return {
    name: '',
    code: '',
    group_tag: '',
    description: '',
    template_id: null,
    priority: 2,
    max_wait_seconds: '10',
    wait_depth_mode: 'pct',
    wait_depth_value: '50',
    overflow_mode: 'retry_pool',
    routing_policy_id: null,
    profile_isl: '2000',
    profile_osl: '512',
    profile_cache_hit_pct: '0',
    min_pct: String(defMin),
    max_pct: String(Math.max(defMin, 60)),
    hard_reserve: false,
    per_key_max: '0',
    per_user_max: '0',
    billing_multiplier: String(QOS_DEFAULT_BILLING_MULTIPLIER)
  }
}

const formFrom = (q: QoSQueue): QueueForm => ({
  name: q.name,
  code: q.code,
  group_tag: q.group_tag ?? '',
  description: q.description ?? '',
  template_id: q.template_id,
  priority: q.priority,
  max_wait_seconds: String(q.max_wait_seconds),
  wait_depth_mode: q.wait_depth_mode === 'fixed' ? 'fixed' : 'pct',
  wait_depth_value: String(q.wait_depth_value ?? (q.wait_depth_mode === 'fixed' ? 0 : 50)),
  overflow_mode: q.overflow_mode,
  routing_policy_id: q.routing_policy_id,
  profile_isl: String(q.profile_isl),
  profile_osl: String(q.profile_osl),
  profile_cache_hit_pct: String(q.profile_cache_hit_pct),
  min_pct: String(q.min_pct),
  max_pct: String(q.max_pct),
  hard_reserve: q.hard_reserve,
  per_key_max: String(q.per_key_max),
  per_user_max: String(q.per_user_max ?? 0),
  billing_multiplier: String(isQoSBillingMultiplier(q.billing_multiplier) ? q.billing_multiplier : QOS_DEFAULT_BILLING_MULTIPLIER)
})

const form = reactive<QueueForm>(blankForm())
let initialForm = ''
const errors = ref<Record<string, string>>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const advancedOpen = ref(false)

const priorityOptions = computed(() => QOS_PRIORITIES.map((p) => ({ value: p, label: t('qos.priorityLabel', { n: p }) })))
const billingOptions = computed(() =>
  QOS_BILLING_MULTIPLIERS.map((m) => ({ value: String(m), label: `${formatBillingMultiplier(m)} ${t(`qos.billingTier.${billingTierOf(m)}`)}` }))
)
const overflowOptions = computed(() => QOS_OVERFLOW_MODES.map((m) => ({ value: m, label: t(`qos.overflow.${m}`) })))
const waitDepthModeOptions = computed<Array<{ value: QoSWaitDepthMode; label: string }>>(() => [
  { value: 'pct', label: t('qos.drawer.waitDepthPct') },
  { value: 'fixed', label: t('qos.drawer.waitDepthFixed') }
])
const policyOptions = computed(() => [
  { value: null, label: t('qos.drawer.routingPolicyGlobalDefault') },
  ...props.policies.map((p) => ({ value: p.id, label: p.name }))
])

const highCacheHit = computed(() => {
  const s = form.profile_cache_hit_pct.trim()
  return /^\d+$/.test(s) && Number(s) >= 50
})

const longInputHighBorrow = computed(() => {
  const isl = form.profile_isl.trim()
  const mx = form.max_pct.trim()
  return /^\d+$/.test(isl) && /^\d+$/.test(mx) && Number(isl) >= 16384 && Number(mx) > 50
})

const waitOver45 = computed(() => {
  if (form.overflow_mode === 'fail_fast') return false
  const s = form.max_wait_seconds.trim()
  return /^\d+$/.test(s) && Number(s) > QOS_LIMITS.waitWarnSeconds
})

const otherEnabledNonDefaultSum = computed(() =>
  props.queues.filter((q) => q.enabled && !q.is_default && q.id !== props.editing?.id).reduce((s, q) => s + q.min_pct, 0)
)

const remainingMinPct = computed(() => Math.max(0, 100 - otherEnabledNonDefaultSum.value))

const currentMinNum = computed(() => {
  const n = Number(form.min_pct.trim())
  return Number.isFinite(n) && n >= 0 ? Math.min(100, Math.floor(n)) : 0
})

const previewAllocatedPct = computed(() => {
  if (props.editing?.is_default) return otherEnabledNonDefaultSum.value
  if (props.editing && !props.editing.enabled) return otherEnabledNonDefaultSum.value
  return otherEnabledNonDefaultSum.value + currentMinNum.value
})

const previewDefaultPct = computed(() => Math.max(0, 100 - previewAllocatedPct.value))

const defaultQueueName = computed(() => {
  if (props.editing?.is_default) return form.name.trim() || props.editing.name
  return props.queues.find((q) => q.is_default)?.name || t('qos.defaultTag')
})

const minHint = computed(() => {
  if (props.editing?.is_default) return t('qos.drawer.defaultMinLockedHint', { n: previewDefaultPct.value })
  return t('qos.drawer.minPctHint', { remain: remainingMinPct.value, afterDefault: previewDefaultPct.value, defaultName: defaultQueueName.value })
})

const balanceSegments = computed(() => {
  const nonDef = props.queues.filter((q) => q.enabled && !q.is_default && q.id !== props.editing?.id).map((q) => ({ key: String(q.id), label: q.name, pct: q.min_pct }))
  if (!props.editing?.is_default && (!props.editing || props.editing.enabled)) {
    nonDef.push({ key: 'current', label: form.name.trim() || form.code.trim() || t('qos.createQueue'), pct: currentMinNum.value })
  }
  const segs: Array<{ key: string; label: string; pct: number; color: string }> = nonDef
    .filter((s) => s.pct > 0)
    .map((s, idx) => ({ ...s, color: SEG_TONES[idx % SEG_TONES.length] }))
  if (previewDefaultPct.value > 0) {
    segs.push({ key: 'default', label: defaultQueueName.value, pct: previewDefaultPct.value, color: 'bg-ink-300' })
  }
  return segs
})

const snapshot = () => JSON.stringify(form)
const isDirty = () => snapshot() !== initialForm

function reset(next: QueueForm): void {
  Object.assign(form, next)
  initialForm = snapshot()
  errors.value = {}
  confirmDiscard.value = false
  advancedOpen.value = Boolean(props.editing && (props.editing.per_key_max > 0 || (props.editing.per_user_max ?? 0) > 0))
}

watch(
  () => [props.show, props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    reset(props.editing ? formFrom(props.editing) : blankForm(remainingMinPct.value))
  },
  { immediate: true }
)

watch(
  () => snapshot(),
  () => {
    if (Object.keys(errors.value).length) errors.value = {}
  },
  { flush: 'sync' }
)

function resetToDefaults(): void {
  if (form.template_id === null) return
  const defaults = blankForm(remainingMinPct.value)
  form.template_id = null
  form.priority = defaults.priority
  form.max_wait_seconds = defaults.max_wait_seconds
  form.wait_depth_mode = defaults.wait_depth_mode
  form.wait_depth_value = defaults.wait_depth_value
  form.overflow_mode = defaults.overflow_mode
  form.routing_policy_id = defaults.routing_policy_id
  form.profile_isl = defaults.profile_isl
  form.profile_osl = defaults.profile_osl
  form.profile_cache_hit_pct = defaults.profile_cache_hit_pct
  form.min_pct = defaults.min_pct
  form.max_pct = defaults.max_pct
  form.per_user_max = defaults.per_user_max
  toast.info(t('qos.drawer.resetDefaultsToast'))
}

function applyTemplate(tpl: QoSTemplate): void {
  form.template_id = tpl.id
  form.priority = tpl.default_priority
  form.max_wait_seconds = String(tpl.default_max_wait_seconds)
  form.wait_depth_mode = tpl.default_wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
  form.wait_depth_value = String(tpl.default_wait_depth_value ?? (tpl.default_wait_depth_mode === 'fixed' ? 0 : 50))
  form.overflow_mode = tpl.default_overflow_mode
  form.routing_policy_id = tpl.default_routing_policy_id
  form.profile_isl = String(tpl.default_profile_isl)
  form.profile_osl = String(tpl.default_profile_osl)
  form.profile_cache_hit_pct = String(tpl.default_profile_cache_hit_pct)
  form.min_pct = String(Math.min(tpl.default_min_pct, remainingMinPct.value))
  form.max_pct = String(Math.max(tpl.default_max_pct, Number(form.min_pct)))
  form.per_user_max = String(tpl.default_per_user_max ?? 0)
  toast.info(t('qos.drawer.presetAppliedToast', { name: tpl.name }))
}

const msg = (field: string): string | undefined => {
  const k = errors.value[field]
  return k ? t(`qos.error.${k}`) : undefined
}

const isInt = (raw: string, min: number, max: number): boolean => {
  const s = raw.trim()
  if (!/^\d+$/.test(s)) return false
  const n = Number(s)
  return n >= min && n <= max
}

function validate(): Record<string, string> {
  const e: Record<string, string> = {}
  const name = form.name.trim()
  const code = normalizeQueueCode(form.code)
  if (!name) e.name = 'nameRequired'
  else if (name.length > QOS_LIMITS.nameMax) e.name = 'nameTooLong'
  if (!code) e.code = 'codeRequired'
  else if (!QOS_QUEUE_CODE_RE.test(code)) e.code = 'queueCodeInvalid'
  if (form.group_tag.trim().length > QOS_LIMITS.groupTagMax) e.group_tag = 'groupTagTooLong'
  if (!QOS_PRIORITIES.includes(form.priority as 1 | 2 | 3 | 4)) e.priority = 'priorityInvalid'
  if (form.overflow_mode !== 'fail_fast') {
    if (!isInt(form.max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)) e.max_wait_seconds = 'waitInvalid'
    if (form.wait_depth_mode === 'pct') {
      if (!isInt(form.wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)) e.wait_depth_value = 'waitDepthPctInvalid'
    } else if (!isInt(form.wait_depth_value, 0, 1_000_000)) {
      e.wait_depth_value = 'waitDepthFixedInvalid'
    }
  }
  if (!props.editing?.is_default) {
    if (!isInt(form.min_pct, 0, 100)) e.min_pct = 'minPctInvalid'
    else if ((!props.editing || props.editing.enabled) && Number(form.min_pct) > remainingMinPct.value) e.min_pct = 'minPctExceeded'
  }
  const minVal = props.editing?.is_default ? previewDefaultPct.value : Number(form.min_pct)
  if (!isInt(form.max_pct, 0, 100) || (Number.isFinite(minVal) && Number(form.max_pct) < minVal)) e.max_pct = 'maxPctInvalid'
  if (!isInt(form.per_key_max, 0, 1_000_000)) e.per_key_max = 'nonNegInt'
  if (!isInt(form.per_user_max, 0, 1_000_000)) e.per_user_max = 'nonNegInt'
  if (!isInt(form.profile_isl, 0, 1_000_000)) e.profile_isl = 'nonNegInt'
  if (!isInt(form.profile_osl, 0, 1_000_000)) e.profile_osl = 'nonNegInt'
  if (!isInt(form.profile_cache_hit_pct, 0, 100)) e.profile_cache_hit_pct = 'pctInvalid'
  if (!isQoSBillingMultiplier(Number(form.billing_multiplier))) e.billing_multiplier = 'billingMultiplierInvalid'
  return e
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const e = validate()
  if (Object.keys(e).length) {
    errors.value = e
    const advKeys = ['per_key_max', 'per_user_max', 'profile_isl', 'profile_osl', 'profile_cache_hit_pct']
    if (advKeys.some((k) => k in e)) {
      advancedOpen.value = true
    }
    return
  }
  const waitSec = isInt(form.max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)
    ? Number(form.max_wait_seconds.trim())
    : 10
  const wdVal =
    form.wait_depth_mode === 'pct'
      ? isInt(form.wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)
        ? Number(form.wait_depth_value.trim())
        : 50
      : isInt(form.wait_depth_value, 0, 1_000_000)
        ? Number(form.wait_depth_value.trim())
        : 0
  const base = {
    name: form.name.trim(),
    group_tag: form.group_tag.trim(),
    description: form.description.trim(),
    template_id: form.template_id,
    priority: form.priority,
    max_wait_seconds: waitSec,
    wait_depth_mode: form.wait_depth_mode,
    wait_depth_value: wdVal,
    overflow_mode: form.overflow_mode,
    max_pct: Number(form.max_pct.trim()),
    hard_reserve: form.hard_reserve,
    per_key_max: Number(form.per_key_max.trim()),
    per_user_max: Number(form.per_user_max.trim()),
    routing_policy_id: form.routing_policy_id,
    profile_isl: Number(form.profile_isl.trim()),
    profile_osl: Number(form.profile_osl.trim()),
    profile_cache_hit_pct: Number(form.profile_cache_hit_pct.trim()),
    billing_multiplier: Number(form.billing_multiplier) as QoSBillingMultiplier
  }
  submitting.value = true
  try {
    let saved: QoSQueue
    if (props.editing) {
      saved = await updateQoSQueue(props.editing.id, {
        code: normalizeQueueCode(form.code),
        ...(props.editing.is_default ? {} : { min_pct: Number(form.min_pct.trim()) }),
        ...base
      })
      toast.success(t('qos.toast.queueSaved'))
    } else {
      saved = await createQoSQueue({
        code: normalizeQueueCode(form.code),
        min_pct: Number(form.min_pct.trim()),
        enabled: true,
        ...base
      })
      toast.success(t('qos.toast.queueCreated'))
    }
    emit('saved', saved)
  } catch (err) {
    const reason = errorKey(err)
    const field = ((err as ApiError).data as { field?: string } | undefined)?.field ?? ''
    if (reason === 'GATEX_QOS_QUEUE_CODE_TAKEN') errors.value = { code: 'codeTaken' }
    else if (reason === 'GATEX_QOS_QUEUE_NAME_TAKEN') errors.value = { name: 'nameTaken' }
    else if (reason === 'GATEX_QOS_MIN_PCT_EXCEEDED') errors.value = { min_pct: 'minPctExceeded' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'min_pct') errors.value = { min_pct: 'minPctInvalid' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'max_pct') errors.value = { max_pct: 'maxPctInvalid' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'billing_multiplier') errors.value = { billing_multiplier: 'billingMultiplierInvalid' }
    else toast.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  if (isDirty()) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
