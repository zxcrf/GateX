<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('qos.drawer.editTitle', { name: editing.name }) : t('qos.drawer.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="qos-queue-form" class="space-y-4" novalidate autocomplete="off" @submit.prevent="submit">
      <!-- Card 1: Identity, preset templates, priority & routing -->
      <DrawerSection :title="t('qos.drawer.basicSection')">
        <div class="space-y-4">
          <div v-if="!editing && templates.length > 0" class="space-y-2">
            <span class="block text-caption text-fg-muted">{{ t('qos.drawer.presetsLabel') }}</span>
            <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
              <button
                v-for="tpl in templates"
                :key="tpl.id"
                type="button"
                :aria-pressed="form.template_id === tpl.id"
                :data-test="`qos-preset-${tpl.code}`"
                :class="[
                  'flex flex-col items-start gap-0.5 rounded-lg border px-3 py-2 text-left transition',
                  form.template_id === tpl.id ? 'border-brand-600 bg-surface-2 ring-1 ring-brand-600' : 'border-border bg-surface hover:border-ink-300'
                ]"
                @click="applyTemplate(tpl)"
              >
                <span class="w-full truncate text-caption font-medium text-fg">{{ tpl.name }}</span>
                <span class="text-caption tabular-nums text-fg-muted">
                  {{ t('qos.priorityLabel', { n: tpl.default_priority }) }} · {{ tpl.default_min_pct }}%
                </span>
              </button>
            </div>
          </div>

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
              :placeholder="t('qos.drawer.codePlaceholder')"
              :hint="t('qos.drawer.codeHint')"
              :error="msg('code')"
              :disabled="!!editing?.is_default"
              required
              maxlength="64"
              data-test="qos-code"
            />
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
            <GxInput
              id="qos-wait"
              v-model="form.max_wait_seconds"
              :label="t('qos.drawer.maxWaitSeconds')"
              :hint="t('qos.drawer.maxWaitHint')"
              :error="msg('max_wait_seconds')"
              inputmode="numeric"
              data-test="qos-wait"
            />
            <div>
              <label for="qos-overflow" class="gx-form-label">{{ t('qos.drawer.overflowMode') }}</label>
              <GxSelect id="qos-overflow" v-model="form.overflow_mode" :options="overflowOptions" data-test="qos-overflow" />
              <p class="gx-form-help">{{ t('qos.drawer.overflowHint') }}</p>
              <p v-if="form.overflow_mode === 'fallback'" class="mt-1 text-caption text-fg-muted" data-test="qos-overflow-fallback-guide">
                {{ t('qos.drawer.overflowFallbackGuide') }}
                <RouterLink to="/platform/models" class="gx-link">{{ t('qos.drawer.overflowCatalogLink') }} →</RouterLink>
              </p>
            </div>
            <div>
              <label for="qos-policy" class="gx-form-label">{{ t('qos.drawer.routingPolicy') }}</label>
              <GxSelect id="qos-policy" v-model="form.routing_policy_id" :options="policyOptions" clearable data-test="qos-policy" />
            </div>
          </div>

          <GxAlert v-if="highCacheHit" type="warning" data-test="qos-cache-warning">
            {{ t('qos.drawer.profileCacheWarning') }}
          </GxAlert>
        </div>
      </DrawerSection>

      <!-- Card 2: Concurrency min/max & hard reserve protection -->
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
              <span class="tabular-nums">{{ t('qos.balance.allocated', { n: previewAllocatedPct, def: previewDefaultPct }) }}</span>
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

      <!-- Card 3: Batch API key binding -->
      <DrawerSection :title="t('qos.drawer.keysSection')">
        <template #extra>
          <GxTag v-if="!keysLocked" tone="neutral" data-test="qos-selected-keys-count">
            {{ t('qos.drawer.selectedKeysCount', { n: selectedKeyIds.length }) }}
          </GxTag>
        </template>

        <div class="space-y-3">
          <p v-if="keysLocked" class="text-caption text-fg-muted">{{ t('qos.drawer.keysDisabledNote') }}</p>
          <template v-else>
            <p class="text-caption text-fg-muted">{{ t('qos.drawer.keysHint') }}</p>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label for="qos-key-team" class="gx-form-label">{{ t('qos.drawer.teamFilter') }}</label>
                <GxSelect id="qos-key-team" v-model="teamFilter" :options="teamOptions" data-test="qos-key-team" />
              </div>
              <GxInput
                id="qos-key-search"
                v-model="keySearch"
                :label="t('catalogAdmin.filter.search')"
                :placeholder="t('qos.drawer.keySearchPlaceholder')"
                data-test="qos-key-search"
              />
            </div>

            <GxSkeleton v-if="keysLoading" class="h-24 w-full" />
            <div v-else-if="filteredKeys.length === 0" class="rounded-lg border border-border p-4 text-center text-caption text-fg-muted">
              {{ t('qos.drawer.noKeysMatch') }}
            </div>
            <div v-else class="max-h-56 divide-y divide-border overflow-y-auto rounded-lg border border-border" data-test="qos-key-list">
              <label
                v-for="k in filteredKeys"
                :key="k.api_key_id"
                class="gx-check-label flex cursor-pointer items-center justify-between gap-3 px-3 py-2 hover:bg-surface-2"
              >
                <span class="flex min-w-0 items-center gap-2.5">
                  <input
                    type="checkbox"
                    class="gx-checkbox"
                    :checked="selectedSet.has(k.api_key_id)"
                    :data-test="`qos-key-chk-${k.api_key_id}`"
                    @change="toggleKey(k.api_key_id)"
                  />
                  <span class="min-w-0">
                    <span class="block truncate font-medium text-fg">{{ k.key_name }}</span>
                    <span class="block truncate font-mono text-caption text-fg-muted">{{ k.masked_key }} · {{ k.team_name }} · {{ k.user_email }}</span>
                  </span>
                </span>
                <GxTag v-if="k.queue_name" tone="neutral">{{ k.queue_name }}</GxTag>
              </label>
            </div>
          </template>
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
          <GxInput
            id="qos-per-key"
            v-model="form.per_key_max"
            :label="t('qos.drawer.perKeyMax')"
            :hint="t('qos.drawer.perKeyMaxHint')"
            :error="msg('per_key_max')"
            inputmode="numeric"
            data-test="qos-per-key"
          />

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
  QOS_CODE_RE,
  QOS_LIMITS,
  QOS_OVERFLOW_MODES,
  QOS_PRIORITIES,
  bindQoSQueueKeys,
  createQoSQueue,
  listQoSKeys,
  updateQoSQueue,
  type QoSBindableKey,
  type QoSOverflowMode,
  type QoSQueue,
  type QoSTemplate
} from '@/api/qos'
import type { RoutingPolicy } from '@/api/routingPolicies'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxSkeleton, GxTag, GxTextArea, GxToggle, useToast } from '@/components/base'
import { DrawerSection } from '@/components/house'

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
  description: string
  template_id: number | null
  priority: number
  max_wait_seconds: string
  overflow_mode: QoSOverflowMode
  routing_policy_id: number | null
  profile_isl: string
  profile_osl: string
  profile_cache_hit_pct: string
  min_pct: string
  max_pct: string
  hard_reserve: boolean
  per_key_max: string
}

const blankForm = (remainPct = 10): QueueForm => {
  const defMin = Math.min(10, Math.max(0, Math.floor(remainPct)))
  return {
    name: '',
    code: '',
    description: '',
    template_id: null,
    priority: 2,
    max_wait_seconds: '10',
    overflow_mode: 'retry_pool',
    routing_policy_id: null,
    profile_isl: '2000',
    profile_osl: '512',
    profile_cache_hit_pct: '0',
    min_pct: String(defMin),
    max_pct: String(Math.max(defMin, 60)),
    hard_reserve: false,
    per_key_max: '0'
  }
}

const formFrom = (q: QoSQueue): QueueForm => ({
  name: q.name,
  code: q.code,
  description: q.description ?? '',
  template_id: q.template_id,
  priority: q.priority,
  max_wait_seconds: String(q.max_wait_seconds),
  overflow_mode: q.overflow_mode,
  routing_policy_id: q.routing_policy_id,
  profile_isl: String(q.profile_isl),
  profile_osl: String(q.profile_osl),
  profile_cache_hit_pct: String(q.profile_cache_hit_pct),
  min_pct: String(q.min_pct),
  max_pct: String(q.max_pct),
  hard_reserve: q.hard_reserve,
  per_key_max: String(q.per_key_max)
})

const form = reactive<QueueForm>(blankForm())
const allKeys = ref<QoSBindableKey[]>([])
const keysLoading = ref(false)
const teamFilter = ref<number>(0)
const keySearch = ref('')
const selectedKeyIds = ref<number[]>([])
let initialKeyIds: number[] = []
let initialForm = ''
let loadGen = 0
const errors = ref<Record<string, string>>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const advancedOpen = ref(false)

const keysLocked = computed(() => !!props.editing?.is_default || (props.editing ? !props.editing.enabled : false))
const selectedSet = computed(() => new Set(selectedKeyIds.value))

const priorityOptions = computed(() => QOS_PRIORITIES.map((p) => ({ value: p, label: t('qos.priorityLabel', { n: p }) })))
const overflowOptions = computed(() => QOS_OVERFLOW_MODES.map((m) => ({ value: m, label: t(`qos.overflow.${m}`) })))
const policyOptions = computed(() => [
  { value: null, label: t('qos.drawer.routingPolicyGlobalDefault') },
  ...props.policies.map((p) => ({ value: p.id, label: p.name }))
])

const highCacheHit = computed(() => {
  const s = form.profile_cache_hit_pct.trim()
  return /^\d+$/.test(s) && Number(s) >= 50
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

const minHint = computed(() => {
  if (props.editing?.is_default) return t('qos.drawer.defaultMinLockedHint', { n: previewDefaultPct.value })
  return t('qos.drawer.minPctHint', { remain: remainingMinPct.value, afterDefault: previewDefaultPct.value })
})

const balanceSegments = computed(() => {
  const nonDef = props.queues.filter((q) => q.enabled && !q.is_default && q.id !== props.editing?.id).map((q) => ({ key: String(q.id), label: q.name, pct: q.min_pct }))
  if (!props.editing?.is_default && (!props.editing || props.editing.enabled)) {
    nonDef.push({ key: 'current', label: form.name.trim() || form.code.trim() || t('qos.createQueue'), pct: currentMinNum.value })
  }
  const segs: Array<{ key: string; label: string; pct: number; color: string }> = nonDef
    .filter((s) => s.pct > 0)
    .map((s, idx) => ({ ...s, color: SEG_TONES[idx % SEG_TONES.length] }))
  const defQ = props.queues.find((q) => q.is_default)
  if (previewDefaultPct.value > 0) {
    segs.push({ key: 'default', label: defQ?.name ?? 'default', pct: previewDefaultPct.value, color: 'bg-ink-300' })
  }
  return segs
})

const teamOptions = computed(() => {
  const map = new Map<number, string>()
  for (const k of allKeys.value) map.set(k.team_id, k.team_name)
  return [{ value: 0, label: t('qos.drawer.allTeams') }, ...[...map.entries()].map(([id, name]) => ({ value: id, label: name }))]
})

const filteredKeys = computed(() => {
  const q = keySearch.value.trim().toLowerCase()
  return allKeys.value.filter((k) => {
    if (teamFilter.value > 0 && k.team_id !== teamFilter.value) return false
    if (!q) return true
    return [k.key_name, k.masked_key, k.user_email, k.team_name].some((s) => s.toLowerCase().includes(q))
  })
})

const formSnapshot = () => JSON.stringify(form)
const keysSnapshot = () => JSON.stringify([...selectedKeyIds.value].sort((a, b) => a - b))
const snapshot = () => `${formSnapshot()}|${keysSnapshot()}`
const isDirty = () => formSnapshot() !== initialForm || keysSnapshot() !== JSON.stringify(initialKeyIds)

function reset(next: QueueForm): void {
  Object.assign(form, next)
  teamFilter.value = 0
  keySearch.value = ''
  selectedKeyIds.value = []
  initialKeyIds = []
  initialForm = formSnapshot()
  errors.value = {}
  confirmDiscard.value = false
  advancedOpen.value = Boolean(props.editing && props.editing.per_key_max > 0)
}

async function loadBindableKeys(): Promise<void> {
  if (keysLocked.value) return
  const gen = ++loadGen
  keysLoading.value = true
  try {
    const res = await listQoSKeys({ page: 1, page_size: 100 })
    if (gen !== loadGen || !props.show) return
    allKeys.value = res.items
    if (props.editing) {
      const bound = res.items.filter((k) => k.queue_id === props.editing!.id).map((k) => k.api_key_id)
      selectedKeyIds.value = bound
      initialKeyIds = [...bound].sort((a, b) => a - b)
    }
  } catch {
    if (gen === loadGen) allKeys.value = []
  } finally {
    if (gen === loadGen) keysLoading.value = false
  }
}

watch(
  () => [props.show, props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    reset(props.editing ? formFrom(props.editing) : blankForm(remainingMinPct.value))
    void loadBindableKeys()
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

function applyTemplate(tpl: QoSTemplate): void {
  form.template_id = tpl.id
  form.priority = tpl.default_priority
  form.max_wait_seconds = String(tpl.default_max_wait_seconds)
  form.overflow_mode = tpl.default_overflow_mode
  form.routing_policy_id = tpl.default_routing_policy_id
  form.profile_isl = String(tpl.default_profile_isl)
  form.profile_osl = String(tpl.default_profile_osl)
  form.profile_cache_hit_pct = String(tpl.default_profile_cache_hit_pct)
  form.min_pct = String(Math.min(tpl.default_min_pct, remainingMinPct.value))
  form.max_pct = String(Math.max(tpl.default_max_pct, Number(form.min_pct)))
}

function toggleKey(keyId: number): void {
  if (selectedSet.value.has(keyId)) selectedKeyIds.value = selectedKeyIds.value.filter((id) => id !== keyId)
  else selectedKeyIds.value = [...selectedKeyIds.value, keyId]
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
  const code = form.code.trim().toLowerCase()
  if (!name) e.name = 'nameRequired'
  else if (name.length > QOS_LIMITS.nameMax) e.name = 'nameTooLong'
  if (!code) e.code = 'codeRequired'
  else if (!QOS_CODE_RE.test(code)) e.code = 'codeInvalid'
  if (!QOS_PRIORITIES.includes(form.priority as 1 | 2 | 3 | 4)) e.priority = 'priorityInvalid'
  if (!isInt(form.max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)) e.max_wait_seconds = 'waitInvalid'
  if (!props.editing?.is_default) {
    if (!isInt(form.min_pct, 0, 100)) e.min_pct = 'minPctInvalid'
    else if ((!props.editing || props.editing.enabled) && Number(form.min_pct) > remainingMinPct.value) e.min_pct = 'minPctExceeded'
  }
  const minVal = props.editing?.is_default ? previewDefaultPct.value : Number(form.min_pct)
  if (!isInt(form.max_pct, 0, 100) || (Number.isFinite(minVal) && Number(form.max_pct) < minVal)) e.max_pct = 'maxPctInvalid'
  if (!isInt(form.per_key_max, 0, 1_000_000)) e.per_key_max = 'nonNegInt'
  if (!isInt(form.profile_isl, 0, 1_000_000)) e.profile_isl = 'nonNegInt'
  if (!isInt(form.profile_osl, 0, 1_000_000)) e.profile_osl = 'nonNegInt'
  if (!isInt(form.profile_cache_hit_pct, 0, 100)) e.profile_cache_hit_pct = 'pctInvalid'
  return e
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const e = validate()
  if (Object.keys(e).length) {
    errors.value = e
    const advKeys = ['per_key_max', 'profile_isl', 'profile_osl', 'profile_cache_hit_pct']
    if (advKeys.some((k) => k in e)) {
      advancedOpen.value = true
    }
    return
  }
  const base = {
    name: form.name.trim(),
    description: form.description.trim(),
    template_id: form.template_id,
    priority: form.priority,
    max_wait_seconds: Number(form.max_wait_seconds.trim()),
    overflow_mode: form.overflow_mode,
    max_pct: Number(form.max_pct.trim()),
    hard_reserve: form.hard_reserve,
    per_key_max: Number(form.per_key_max.trim()),
    routing_policy_id: form.routing_policy_id,
    profile_isl: Number(form.profile_isl.trim()),
    profile_osl: Number(form.profile_osl.trim()),
    profile_cache_hit_pct: Number(form.profile_cache_hit_pct.trim())
  }
  submitting.value = true
  try {
    let saved: QoSQueue
    if (props.editing) {
      saved = await updateQoSQueue(props.editing.id, {
        ...(props.editing.is_default ? {} : { code: form.code.trim().toLowerCase(), min_pct: Number(form.min_pct.trim()) }),
        ...base
      })
      const sortedNow = [...selectedKeyIds.value].sort((a, b) => a - b)
      if (!keysLocked.value && JSON.stringify(sortedNow) !== JSON.stringify(initialKeyIds)) {
        await bindQoSQueueKeys(saved.id, sortedNow, 'replace')
      }
      toast.success(t('qos.toast.queueSaved'))
    } else {
      saved = await createQoSQueue({
        code: form.code.trim().toLowerCase(),
        min_pct: Number(form.min_pct.trim()),
        enabled: true,
        ...(selectedKeyIds.value.length ? { api_key_ids: selectedKeyIds.value } : {}),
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
