<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('qos.templates.form.editTitle', { name: editing.name }) : t('qos.templates.form.createTitle')"
    :width="640"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="qos-template-form" class="space-y-5" novalidate autocomplete="off" @submit.prevent="submit">
      <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
        <GxInput
          id="tpl-name"
          v-model="form.name"
          :label="t('qos.drawer.name')"
          :placeholder="t('qos.drawer.namePlaceholder')"
          :error="msg('name')"
          required
          maxlength="100"
          data-test="tpl-name"
        />
        <div>
          <div class="flex items-center pb-2">
            <label for="tpl-code" class="gx-form-label !pb-0">
              <span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('qos.drawer.code') }}
            </label>
            <GxTooltip :content="t('qos.drawer.codeHint')" width-class="w-72">
              <template #trigger>
                <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
              </template>
            </GxTooltip>
          </div>
          <GxInput
            id="tpl-code"
            v-model="form.code"
            :placeholder="t('qos.drawer.codePlaceholder')"
            :error="msg('code')"
            required
            maxlength="64"
            data-test="tpl-code"
          />
        </div>
        <div class="sm:col-span-2">
          <GxTextArea
            id="tpl-desc"
            v-model="form.description"
            :label="t('qos.drawer.description')"
            :placeholder="t('qos.drawer.descriptionPlaceholder')"
            rows="2"
            data-test="tpl-desc"
          />
        </div>
      </div>

      <section class="space-y-4 border-t border-border pt-4" data-test="tpl-queue-overflow-section">
        <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
          <div>
            <span class="gx-form-label">{{ t('qos.drawer.priority') }}</span>
            <div class="grid grid-cols-4 gap-1.5" role="group" :aria-label="t('qos.drawer.priority')" data-test="tpl-priority">
              <button
                v-for="p in QOS_PRIORITIES"
                :key="p"
                type="button"
                :data-value="String(p)"
                :aria-pressed="form.default_priority === p"
                :class="[
                  'h-ctl rounded-md border text-body tabular-nums transition-colors',
                  form.default_priority === p
                    ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                    : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                ]"
                @click="form.default_priority = p"
              >
                {{ t('qos.priorityLabel', { n: p }) }}
              </button>
            </div>
            <p v-if="msg('default_priority')" class="gx-form-error">{{ msg('default_priority') }}</p>
          </div>
          <div>
            <label for="tpl-policy" class="gx-form-label">{{ t('qos.drawer.routingPolicy') }}</label>
            <GxSelect id="tpl-policy" v-model="form.default_routing_policy_id" :options="policyOptions" clearable data-test="tpl-policy" />
          </div>
        </div>

        <div>
          <div class="flex items-center pb-2">
            <label for="tpl-overflow" class="gx-form-label !pb-0">{{ t('qos.drawer.overflowMode') }}</label>
            <GxTooltip :content="t('qos.drawer.overflowHint')" width-class="w-72">
              <template #trigger>
                <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
              </template>
            </GxTooltip>
          </div>
          <GxSelect id="tpl-overflow" v-model="form.default_overflow_mode" :options="overflowOptions" data-test="tpl-overflow" />
        </div>

        <GxAlert v-if="form.default_overflow_mode === 'fail_fast'" type="info" data-test="tpl-failfast-note">
          {{ t('qos.drawer.failFastNote') }}
        </GxAlert>

        <div v-else class="space-y-4">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
            <GxInput
              id="tpl-wait"
              v-model="form.default_max_wait_seconds"
              :label="t('qos.drawer.maxWaitSeconds')"
              :error="msg('default_max_wait_seconds')"
              inputmode="numeric"
              data-test="tpl-wait"
            />
            <div class="space-y-2">
              <span class="gx-form-label block">{{ t('qos.drawer.waitDepthMode') }}</span>
              <div class="grid grid-cols-2 gap-1.5" role="group" :aria-label="t('qos.drawer.waitDepthMode')" data-test="tpl-wait-depth-mode">
                <button
                  v-for="opt in waitDepthModeOptions"
                  :key="opt.value"
                  type="button"
                  :data-value="opt.value"
                  :aria-pressed="form.default_wait_depth_mode === opt.value"
                  :class="[
                    'h-ctl rounded-md border px-2 text-caption transition-colors',
                    form.default_wait_depth_mode === opt.value
                      ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                      : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                  ]"
                  @click="form.default_wait_depth_mode = opt.value"
                >
                  {{ opt.label }}
                </button>
              </div>
              <GxInput
                id="tpl-wait-depth-value"
                v-model="form.default_wait_depth_value"
                :label="form.default_wait_depth_mode === 'fixed' ? t('qos.drawer.waitDepthValueFixed') : t('qos.drawer.waitDepthValuePct')"
                :error="msg('default_wait_depth_value')"
                inputmode="numeric"
                data-test="tpl-wait-depth-value"
              />
            </div>
          </div>
          <GxAlert v-if="waitOver45" type="warning" data-test="tpl-wait-over45-warning">
            {{ t('qos.drawer.waitOver45Warning') }}
          </GxAlert>
        </div>
      </section>

      <section class="grid grid-cols-1 gap-x-4 gap-y-4 border-t border-border pt-4 sm:grid-cols-2">
        <GxInput
          id="tpl-min-pct"
          v-model="form.default_min_pct"
          :label="t('qos.drawer.minPct')"
          :error="msg('default_min_pct')"
          inputmode="numeric"
          data-test="tpl-min-pct"
        />
        <GxInput
          id="tpl-max-pct"
          v-model="form.default_max_pct"
          :label="t('qos.drawer.maxPct')"
          :error="msg('default_max_pct')"
          inputmode="numeric"
          data-test="tpl-max-pct"
        />
      </section>

      <section class="rounded-lg border border-border bg-surface-2/40" data-test="tpl-advanced-section">
        <button
          type="button"
          class="flex w-full items-center justify-between px-4 py-2.5 text-left text-body font-medium text-fg"
          :aria-expanded="advancedOpen"
          data-test="tpl-advanced-toggle"
          @click="advancedOpen = !advancedOpen"
        >
          <span>{{ t('qos.drawer.advancedSection') }}</span>
          <span class="inline-flex items-center gap-1 text-caption text-fg-muted">
            {{ advancedOpen ? t('qos.drawer.collapseAdvanced') : t('qos.drawer.expandAdvanced') }}
            <GxIcon name="chevronDown" size="14px" :class="['transition-transform', advancedOpen && 'rotate-180']" />
          </span>
        </button>
        <div v-show="advancedOpen" class="grid grid-cols-1 gap-x-4 gap-y-4 border-t border-border p-4 sm:grid-cols-2">
          <div class="sm:col-span-2">
            <div class="flex items-center pb-2">
              <label for="tpl-per-user" class="gx-form-label !pb-0">{{ t('qos.drawer.perUserMax') }}</label>
              <GxTooltip :content="t('qos.drawer.perUserMaxHint')" width-class="w-72">
                <template #trigger>
                  <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                </template>
              </GxTooltip>
            </div>
            <GxInput
              id="tpl-per-user"
              v-model="form.default_per_user_max"
              :error="msg('default_per_user_max')"
              inputmode="numeric"
              data-test="tpl-per-user"
            />
          </div>
          <GxInput
            id="tpl-isl"
            v-model="form.default_profile_isl"
            :label="t('qos.drawer.profileISL')"
            :error="msg('default_profile_isl')"
            inputmode="numeric"
            data-test="tpl-isl"
          />
          <GxInput
            id="tpl-osl"
            v-model="form.default_profile_osl"
            :label="t('qos.drawer.profileOSL')"
            :error="msg('default_profile_osl')"
            inputmode="numeric"
            data-test="tpl-osl"
          />
          <GxInput
            id="tpl-cache"
            v-model="form.default_profile_cache_hit_pct"
            :label="t('qos.drawer.profileCacheHit')"
            :error="msg('default_profile_cache_hit_pct')"
            inputmode="numeric"
            data-test="tpl-cache"
          />
        </div>
      </section>
    </form>

    <template #footer>
      <GxButton @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" data-test="tpl-save" @click="submit">{{ t('qos.templates.form.save') }}</GxButton>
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
import { errorKey, errorMessage } from '@/api/errors'
import {
  QOS_CODE_RE,
  QOS_LIMITS,
  QOS_OVERFLOW_MODES,
  QOS_PRIORITIES,
  createQoSTemplate,
  updateQoSTemplate,
  type QoSOverflowMode,
  type QoSTemplate,
  type QoSWaitDepthMode
} from '@/api/qos'
import type { RoutingPolicy } from '@/api/routingPolicies'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxTextArea, GxTooltip, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'

interface Props {
  show: boolean
  editing: QoSTemplate | null
  policies: RoutingPolicy[]
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', tpl: QoSTemplate): void }>()

const { t } = useI18n()
const toast = useToast()

interface TplForm {
  name: string
  code: string
  description: string
  default_priority: number
  default_max_wait_seconds: string
  default_wait_depth_mode: QoSWaitDepthMode
  default_wait_depth_value: string
  default_per_user_max: string
  default_overflow_mode: QoSOverflowMode
  default_routing_policy_id: number | null
  default_min_pct: string
  default_max_pct: string
  default_profile_isl: string
  default_profile_osl: string
  default_profile_cache_hit_pct: string
}

const blankForm = (): TplForm => ({
  name: '',
  code: '',
  description: '',
  default_priority: 2,
  default_max_wait_seconds: '10',
  default_wait_depth_mode: 'pct',
  default_wait_depth_value: '50',
  default_per_user_max: '0',
  default_overflow_mode: 'retry_pool',
  default_routing_policy_id: null,
  default_min_pct: '20',
  default_max_pct: '80',
  default_profile_isl: '2000',
  default_profile_osl: '512',
  default_profile_cache_hit_pct: '0'
})

const formFrom = (tpl: QoSTemplate): TplForm => ({
  name: tpl.name,
  code: tpl.code,
  description: tpl.description ?? '',
  default_priority: tpl.default_priority,
  default_max_wait_seconds: String(tpl.default_max_wait_seconds),
  default_wait_depth_mode: tpl.default_wait_depth_mode === 'fixed' ? 'fixed' : 'pct',
  default_wait_depth_value: String(tpl.default_wait_depth_value ?? (tpl.default_wait_depth_mode === 'fixed' ? 0 : 50)),
  default_per_user_max: String(tpl.default_per_user_max ?? 0),
  default_overflow_mode: tpl.default_overflow_mode,
  default_routing_policy_id: tpl.default_routing_policy_id,
  default_min_pct: String(tpl.default_min_pct),
  default_max_pct: String(tpl.default_max_pct),
  default_profile_isl: String(tpl.default_profile_isl),
  default_profile_osl: String(tpl.default_profile_osl),
  default_profile_cache_hit_pct: String(tpl.default_profile_cache_hit_pct)
})

const form = reactive<TplForm>(blankForm())
let initial = ''
const errors = ref<Record<string, string>>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const advancedOpen = ref(false)

const overflowOptions = computed(() => QOS_OVERFLOW_MODES.map((m) => ({ value: m, label: t(`qos.overflow.${m}`) })))
const waitDepthModeOptions = computed<Array<{ value: QoSWaitDepthMode; label: string }>>(() => [
  { value: 'pct', label: t('qos.drawer.waitDepthPct') },
  { value: 'fixed', label: t('qos.drawer.waitDepthFixed') }
])
const waitOver45 = computed(() => {
  if (form.default_overflow_mode === 'fail_fast') return false
  const s = form.default_max_wait_seconds.trim()
  return /^\d+$/.test(s) && Number(s) > QOS_LIMITS.waitWarnSeconds
})
const policyOptions = computed(() => [
  { value: null, label: t('qos.drawer.routingPolicyGlobalDefault') },
  ...props.policies.map((p) => ({ value: p.id, label: p.name }))
])

const snapshot = () => JSON.stringify(form)

function reset(next: TplForm): void {
  Object.assign(form, next)
  initial = snapshot()
  errors.value = {}
  confirmDiscard.value = false
  advancedOpen.value = Boolean(props.editing && (props.editing.default_per_user_max ?? 0) > 0)
}

watch(
  () => [props.show, props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    reset(props.editing ? formFrom(props.editing) : blankForm())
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
  const code = form.code.trim().toLowerCase()
  if (!name) e.name = 'nameRequired'
  else if (name.length > QOS_LIMITS.nameMax) e.name = 'nameTooLong'
  if (!code) e.code = 'codeRequired'
  else if (!QOS_CODE_RE.test(code)) e.code = 'codeInvalid'
  if (form.default_overflow_mode !== 'fail_fast') {
    if (!isInt(form.default_max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)) e.default_max_wait_seconds = 'waitInvalid'
    if (form.default_wait_depth_mode === 'pct') {
      if (!isInt(form.default_wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)) e.default_wait_depth_value = 'waitDepthPctInvalid'
    } else if (!isInt(form.default_wait_depth_value, 0, 1_000_000)) {
      e.default_wait_depth_value = 'waitDepthFixedInvalid'
    }
  }
  if (!isInt(form.default_per_user_max, 0, 1_000_000)) e.default_per_user_max = 'nonNegInt'
  if (!isInt(form.default_min_pct, 0, 100)) e.default_min_pct = 'minPctInvalid'
  if (!isInt(form.default_max_pct, 0, 100) || Number(form.default_max_pct) < Number(form.default_min_pct)) e.default_max_pct = 'maxPctInvalid'
  if (!isInt(form.default_profile_isl, 0, 1_000_000)) e.default_profile_isl = 'nonNegInt'
  if (!isInt(form.default_profile_osl, 0, 1_000_000)) e.default_profile_osl = 'nonNegInt'
  if (!isInt(form.default_profile_cache_hit_pct, 0, 100)) e.default_profile_cache_hit_pct = 'pctInvalid'
  return e
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const e = validate()
  if (Object.keys(e).length) {
    errors.value = e
    if (['default_per_user_max', 'default_profile_isl', 'default_profile_osl', 'default_profile_cache_hit_pct'].some((k) => k in e)) {
      advancedOpen.value = true
    }
    return
  }
  const waitSec = isInt(form.default_max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)
    ? Number(form.default_max_wait_seconds.trim())
    : 10
  const wdVal =
    form.default_wait_depth_mode === 'pct'
      ? isInt(form.default_wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)
        ? Number(form.default_wait_depth_value.trim())
        : 50
      : isInt(form.default_wait_depth_value, 0, 1_000_000)
        ? Number(form.default_wait_depth_value.trim())
        : 0
  const common = {
    name: form.name.trim(),
    description: form.description.trim(),
    default_priority: form.default_priority,
    default_max_wait_seconds: waitSec,
    default_wait_depth_mode: form.default_wait_depth_mode,
    default_wait_depth_value: wdVal,
    default_per_user_max: Number(form.default_per_user_max.trim()),
    default_overflow_mode: form.default_overflow_mode,
    default_routing_policy_id: form.default_routing_policy_id,
    default_min_pct: Number(form.default_min_pct.trim()),
    default_max_pct: Number(form.default_max_pct.trim()),
    default_profile_isl: Number(form.default_profile_isl.trim()),
    default_profile_osl: Number(form.default_profile_osl.trim()),
    default_profile_cache_hit_pct: Number(form.default_profile_cache_hit_pct.trim())
  }
  submitting.value = true
  try {
    let saved: QoSTemplate
    if (props.editing) {
      saved = await updateQoSTemplate(props.editing.id, {
        code: form.code.trim().toLowerCase(),
        ...common
      })
      toast.success(t('qos.toast.templateSaved'))
    } else {
      saved = await createQoSTemplate({ code: form.code.trim().toLowerCase(), ...common })
      toast.success(t('qos.toast.templateCreated'))
    }
    emit('saved', saved)
  } catch (err) {
    const reason = errorKey(err)
    if (reason === 'GATEX_QOS_TEMPLATE_CODE_TAKEN') errors.value = { code: 'codeTaken' }
    else if (reason === 'GATEX_QOS_TEMPLATE_NAME_TAKEN') errors.value = { name: 'nameTaken' }
    else toast.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  if (snapshot() !== initial) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
