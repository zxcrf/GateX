<template>
  <GxDrawer :show="show" :title="editing ? t('keys.form.editTitle') : t('keys.form.createTitle')" size="md" :close-on-click-outside="false" @close="requestClose">
    <form id="key-form" novalidate @submit.prevent="submit">
      <GxInput
        id="key-name"
        class="gx-form-item"
        v-model="form.name"
        :label="t('keys.form.name')"
        :placeholder="t('keys.form.namePlaceholder')"
        :error="errors.name"
        required
        maxlength="100"
        autocomplete="off"
      />

      <!-- A key's value is fixed once it exists, so the choice is offered on create only. -->
      <fieldset v-if="!editing" class="gx-form-item" data-test="key-mode">
        <legend class="gx-form-label">{{ t('keys.form.keyMode') }}</legend>
        <div class="flex gap-4">
          <label class="gx-check-label">
            <input v-model="form.key_mode" type="radio" name="key-mode" value="auto" class="gx-radio" data-test="key-mode-auto" />{{ t('keys.form.keyModeAuto') }}
          </label>
          <label class="gx-check-label">
            <input v-model="form.key_mode" type="radio" name="key-mode" value="custom" class="gx-radio" data-test="key-mode-custom" />{{ t('keys.form.keyModeCustom') }}
          </label>
        </div>
        <GxInput
          v-if="form.key_mode === 'custom'"
          id="key-custom"
          v-model="form.custom_key"
          class="mt-2"
          :aria-label="t('keys.form.customKeyLabel')"
          :placeholder="t('keys.form.customKeyPlaceholder')"
          :hint="t('keys.form.customKeyHint')"
          :error="errors.custom_key"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          data-test="custom-key"
        />
      </fieldset>

      <div class="gx-form-item">
        <label for="key-group" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('keys.form.group') }}</label>
        <GxSelect
          id="key-group"
          :model-value="form.group_id"
          :options="groupOptions"
          :placeholder="t('keys.form.groupPlaceholder')"
          :error="!!errors.group_id"
          :searchable="false"
          aria-describedby="err-group"
          @update:model-value="(v) => (form.group_id = v as number | null)"
        />
        <p v-if="errors.group_id" id="err-group" class="gx-form-error" data-test="err-group">{{ errors.group_id }}</p>
        <p v-else-if="billingHint" class="mt-1 text-caption text-fg-muted" data-test="billing-hint">{{ billingHint }}</p>
      </div>

      <!-- The model scope (#58): the administrator narrows the key to some of the member's models; none = all of them. -->
      <fieldset v-if="admin" class="gx-form-item" data-test="key-models" aria-describedby="key-models-hint">
        <legend class="gx-form-label flex w-full items-center justify-between">
          <span>{{ t('adminKeys.models.label') }}</span>
          <span class="text-caption font-normal text-fg-muted" data-test="key-models-count">
            {{ form.models.length ? t('adminKeys.models.picked', { n: form.models.length }) : t('adminKeys.models.all') }}
          </span>
        </legend>
        <p id="key-models-hint" class="mb-2 text-caption text-fg-muted">{{ t('adminKeys.models.hint') }}</p>
        <p v-if="modelChoices.length === 0" class="rounded border border-border px-3 py-3 text-body text-fg-muted" data-test="key-models-none">
          {{ t('adminKeys.models.none') }}
        </p>
        <template v-else>
          <div class="mb-2 flex items-center gap-2">
            <GxInput
              v-if="modelChoices.length > MODEL_FILTER_FROM"
              id="key-models-filter"
              v-model="modelFilter"
              class="flex-1"
              :aria-label="t('adminKeys.models.filter')"
              :placeholder="t('adminKeys.models.filter')"
              autocomplete="off"
              data-test="key-models-filter"
            />
            <GxButton v-if="form.models.length" size="sm" class="ml-auto" data-test="key-models-clear" @click="form.models = []">
              {{ t('adminKeys.models.clear') }}
            </GxButton>
          </div>
          <ul class="max-h-56 divide-y divide-border overflow-y-auto rounded border border-border" data-test="key-models-list">
            <li v-for="m in shownModels" :key="m.code">
              <label class="flex cursor-pointer items-center gap-3 px-3 py-1.5 text-body">
                <input
                  type="checkbox"
                  class="gx-checkbox"
                  :checked="form.models.includes(m.code)"
                  :data-model="m.code"
                  @change="toggleModel(m.code, ($event.target as HTMLInputElement).checked)"
                />
                <span class="min-w-0 flex-1 truncate font-mono text-fg">{{ m.code }}</span>
                <span v-if="m.stale" class="text-caption text-warning-700" data-test="key-model-stale">{{ t('adminKeys.models.stale') }}</span>
              </label>
            </li>
            <li v-if="shownModels.length === 0" class="px-3 py-2 text-body text-fg-muted" data-test="key-models-nomatch">{{ t('adminKeys.models.noMatch') }}</li>
          </ul>
        </template>
        <p v-if="staleCount" class="mt-1 text-caption text-warning-700" data-test="key-models-stale-note">{{ t('adminKeys.models.staleNote', { n: staleCount }) }}</p>
        <p v-if="form.models.length && scopeIneffective" class="mt-1 text-caption text-warning-700" data-test="key-models-other-group">{{ t('adminKeys.models.otherGroup') }}</p>
        <p v-if="errors.models" class="gx-form-error" data-test="err-models">{{ errors.models }}</p>
      </fieldset>

      <GxInput
        id="key-quota"
        class="gx-form-item"
        v-model="form.quota"
        type="number"
        :label="t('keys.form.quota')"
        :hint="t('keys.form.quotaHint')"
        :error="errors.quota"
        placeholder="0"
      />

      <GxInput
        id="key-expires"
        class="gx-form-item"
        v-model="form.expires"
        type="date"
        :label="t('keys.form.expires')"
        :hint="expiresHint"
        :error="errors.expires"
      />

      <div class="border-t border-border pt-3">
        <button
          type="button"
          class="flex items-center gap-1 text-body text-fg-muted hover:text-fg"
          :aria-expanded="advancedOpen"
          data-test="advanced-toggle"
          @click="advancedOpen = !advancedOpen"
        >
          <GxIcon name="chevronRight" :class="['transition-transform', advancedOpen && 'rotate-90']" />
          {{ t('keys.form.advanced') }}
        </button>
        <div v-if="advancedOpen" class="mt-3" data-test="advanced-fields">
          <GxTextArea id="key-ip-white" v-model="form.ip_whitelist" class="gx-form-item" :label="t('keys.form.ipWhitelist')" :hint="t('keys.form.ipHint')" rows="3" />
          <GxTextArea id="key-ip-black" v-model="form.ip_blacklist" class="gx-form-item" :label="t('keys.form.ipBlacklist')" :hint="t('keys.form.ipHint')" rows="3" />
          <div class="gx-form-item">
            <div class="grid grid-cols-3 gap-3">
              <GxInput id="key-rl5h" v-model="form.rate_limit_5h" type="number" :label="t('keys.form.rate5h')" :error="errors.rate_limit_5h" placeholder="0" />
              <GxInput id="key-rl1d" v-model="form.rate_limit_1d" type="number" :label="t('keys.form.rate1d')" :error="errors.rate_limit_1d" placeholder="0" />
              <GxInput id="key-rl7d" v-model="form.rate_limit_7d" type="number" :label="t('keys.form.rate7d')" :error="errors.rate_limit_7d" placeholder="0" />
            </div>
            <p class="mt-1 text-caption text-fg-muted">{{ t('keys.form.rateHint') }}</p>
          </div>
        </div>
      </div>
    </form>

    <template #footer>
      <GxButton :disabled="submitting" data-test="form-cancel" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="key-form" variant="primary" :loading="submitting" :disabled="submitting" data-test="form-save">
        {{ t('keys.form.save') }}
      </GxButton>
    </template>
  </GxDrawer>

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
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createKey, updateKey } from '@/api/keys'
import { adminCreateMemberKey, adminUpdateMemberKey, type AdminCreatedKey } from '@/api/teamKeys'
import type { ApiKey } from '@/api/types'
import { GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxTextArea, useToast } from '@/components/base'
import { encodeEntities, formatDate } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { errorKey, errorMessage } from '@/api/errors'
import { billingModeOf, groupLabel, isCatalogGroup } from '@/utils/groupLabel'
import {
  adminCreatePayload,
  adminUpdatePayload,
  blankForm,
  createPayload,
  customKeyProblem,
  expiresInDays,
  formFromKey,
  updatePayload,
  type CustomKeyProblem,
  type EditingKey,
  type FormState,
  type KeyGroup
} from './keyPayload'

/**
 * Two modes. Without `admin` the member edits their own key through upstream's key endpoints (`saved`). With
 * `admin` the platform administrator creates a key for the member `memberId` or edits a member's key through
 * GateX's admin endpoints (`adminSaved`; a created key carries its generated value once). The administrator also
 * picks the key's model scope among `modelOptions`, the models the member can call now.
 */
const props = defineProps<{
  show: boolean
  editing: EditingKey | null
  groups: KeyGroup[]
  admin?: boolean
  memberId?: number | null
  modelOptions?: string[]
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved', key: ApiKey, created: boolean): void
  (e: 'adminSaved', key: AdminCreatedKey, created: boolean): void
}>()

const { t } = useI18n()
const toast = useToast()

const form = reactive<FormState>(blankForm())
const errors = reactive<Record<string, string>>({})
const submitting = ref(false)
const advancedOpen = ref(false)
const confirmDiscard = ref(false)
/** The record as loaded (decoded); updates are diffed against it. */
let original = blankForm()
/** The edited key's model scope as loaded (reactive, unlike `original`: the choices list it). */
const scopedBefore = ref<string[]>([])
/** The model list gets a filter box once it is longer than this. */
const MODEL_FILTER_FROM = 8
const modelFilter = ref('')

const dirty = computed(() => JSON.stringify(form) !== JSON.stringify(original))

const tomorrow = () => {
  const d = new Date()
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1)
}
/**
 * Create: the backend counts whole days from now, so tomorrow is the earliest. Edit, and the administrator's create
 * (which sends the end of the picked day): today.
 */
const computeMin = () => (props.editing || props.admin ? formatDate(new Date()) : formatDate(tomorrow()))
/** Recomputed every time the drawer opens (the page may stay mounted across midnight). */
const minDate = ref(computeMin())

const expiresHint = computed(() => {
  if (!form.expires) return t('keys.form.expiresHint')
  if (props.editing || props.admin) return t('keys.form.expiresEditHint')
  return t('keys.form.expiresCreateHint', { days: expiresInDays(form.expires) })
})

/** The group the edited key is bound to now, as a group (TeamKey rows carry only its id and name). */
const currentGroup = computed<KeyGroup | null>(() => {
  const k = props.editing
  if (!k || k.group_id === null) return null
  if (k.group) return k.group
  return k.group_name ? { id: k.group_id, name: k.group_name } : null
})

const focusField = (id: string) => document.getElementById(id)?.focus()
/** GxInput does not forward `min` to the <input>, so set it on the real control. */
const applyMin = () => document.getElementById('key-expires')?.setAttribute('min', minDate.value)

watch(
  () => props.show,
  (open) => {
    if (!open) return
    minDate.value = computeMin()
    original = props.editing ? formFromKey(props.editing) : blankForm()
    Object.assign(form, original, { models: [...original.models] })
    scopedBefore.value = original.models
    modelFilter.value = ''
    // Create: preselect the only group. With both billing modes on offer the member picks one.
    if (!props.editing && props.groups.length === 1) {
      form.group_id = props.groups[0].id
      original = { ...original, group_id: props.groups[0].id }
    }
    for (const k of Object.keys(errors)) delete errors[k]
    const k = props.editing
    advancedOpen.value = !!k && ((k.ip_whitelist?.length ?? 0) > 0 || (k.ip_blacklist?.length ?? 0) > 0 || k.rate_limit_5h > 0 || k.rate_limit_1d > 0 || k.rate_limit_7d > 0)
    confirmDiscard.value = false
    // After the drawer focused its panel.
    setTimeout(() => {
      applyMin()
      focusField('key-name')
    }, 0)
  },
  { immediate: true }
)

// A field's message goes away as soon as the user edits it.
for (const k of Object.keys(blankForm()) as Array<keyof FormState>) {
  watch(() => form[k], () => delete errors[k])
}
// Switching to a typed-in key: the field appears, so put the cursor in it; switching back drops its message.
watch(
  () => form.key_mode,
  (mode) => {
    delete errors.custom_key
    if (mode === 'custom') void nextTick(() => focusField('key-custom'))
  }
)

/** Each group by how it bills (the catalog's two: 余额计费 / 订阅计费), balance first. */
const groupOptions = computed(() => {
  const opts = props.groups.map((g) => ({ value: g.id, label: groupLabel(g), mode: billingModeOf(g) }))
  const cur = currentGroup.value
  if (cur && !opts.some((o) => o.value === cur.id)) opts.push({ value: cur.id, label: groupLabel(cur), mode: billingModeOf(cur) })
  return opts.sort((a, b) => Number(a.mode === 'subscription') - Number(b.mode === 'subscription'))
})

/**
 * What the chosen group's billing means. A balance group mentions the subscription mode when the member has no
 * subscription group to pick (upstream lists one only with an active subscription). Written to the member, so the
 * administrator's form does not show it.
 */
const billingHint = computed(() => {
  if (props.admin) return ''
  const g = props.groups.find((x) => x.id === form.group_id) ?? (currentGroup.value?.id === form.group_id ? currentGroup.value : undefined)
  if (!g) return ''
  if (billingModeOf(g) === 'subscription') return t('keys.form.billingSubscription')
  if (!isCatalogGroup(g.name)) return ''
  const canSubscribe = props.groups.some((x) => billingModeOf(x) === 'subscription')
  return canSubscribe ? t('keys.form.billingBalance') : `${t('keys.form.billingBalance')}${t('keys.form.billingNoSubscription')}`
})

/**
 * The scope's choices: the member's callable models, then any code the key is scoped to that the member can no longer
 * call (a revoked grant). Such a code is inert until it is granted again, and stays listed so it can be unchecked.
 */
const modelChoices = computed(() => {
  const callable = new Set(props.modelOptions ?? [])
  const out = [...callable].sort().map((code) => ({ code, stale: false }))
  for (const code of scopedBefore.value) if (!callable.has(code)) out.push({ code, stale: true })
  return out
})
const shownModels = computed(() => {
  const q = modelFilter.value.trim().toLowerCase()
  return q ? modelChoices.value.filter((m) => m.code.toLowerCase().includes(q)) : modelChoices.value
})
const staleCount = computed(() => modelChoices.value.filter((m) => m.stale && form.models.includes(m.code)).length)

/** The gateway narrows by model on the catalog groups (余额计费 / 订阅计费) only: on another group a scope does nothing. */
const scopeIneffective = computed(() => {
  const g = props.groups.find((x) => x.id === form.group_id) ?? (currentGroup.value?.id === form.group_id ? currentGroup.value : undefined)
  return !!g && !isCatalogGroup(g.name)
})

/** Kept sorted, so checking a box and unchecking it again leaves the form unchanged. */
function toggleModel(code: string, on: boolean) {
  const rest = form.models.filter((m) => m !== code)
  form.models = on ? [...rest, code].sort() : rest
}

function requestClose() {
  if (submitting.value) return
  if (dirty.value) confirmDiscard.value = true
  else emit('close')
}

function discard() {
  confirmDiscard.value = false
  emit('close')
}

const badNum = (s: string): boolean => s.trim() !== '' && !(Number.isFinite(Number(s)) && Number(s) >= 0)
const FIELD_IDS: Record<string, string> = {
  name: 'key-name',
  custom_key: 'key-custom',
  group_id: 'key-group',
  quota: 'key-quota',
  expires: 'key-expires',
  rate_limit_5h: 'key-rl5h',
  rate_limit_1d: 'key-rl1d',
  rate_limit_7d: 'key-rl7d'
}

const CUSTOM_KEY_MESSAGES: Record<CustomKeyProblem, string> = {
  required: 'keys.form.customKeyRequired',
  invalidChars: 'keys.form.customKeyInvalidChars',
  tooShort: 'keys.form.customKeyTooShort',
  tooLong: 'keys.form.customKeyTooLong'
}
/** Upstream's refusals of a typed-in key value (APIKeyService.Create): shown under the key field, not in a toast. */
const CUSTOM_KEY_REASONS = new Set(['API_KEY_EXISTS', 'API_KEY_TOO_SHORT', 'API_KEY_TOO_LONG', 'API_KEY_INVALID_CHARS', 'API_KEY_RATE_LIMITED'])

function validate(): boolean {
  for (const k of Object.keys(errors)) delete errors[k]
  const name = form.name.trim()
  if (!name) errors.name = t('keys.form.nameRequired')
  else if (encodeEntities(name).length > 100) errors.name = t('keys.form.nameTooLong')
  if (!props.editing && form.key_mode === 'custom') {
    const problem = customKeyProblem(form.custom_key)
    if (problem) errors.custom_key = t(CUSTOM_KEY_MESSAGES[problem])
  }
  if (form.group_id === null) errors.group_id = t('keys.form.groupRequired')
  if (badNum(form.quota)) errors.quota = t('keys.form.numberInvalid')
  for (const k of ['rate_limit_5h', 'rate_limit_1d', 'rate_limit_7d'] as const) {
    if (badNum(form[k])) {
      errors[k] = t('keys.form.numberInvalid')
      advancedOpen.value = true
    }
  }
  // Only a changed date is validated (an existing past expiry must not block renaming).
  if (form.expires && form.expires !== original.expires && form.expires < minDate.value) errors.expires = t(props.editing ? 'keys.form.expiresPastEdit' : 'keys.form.expiresPast')
  // A changed scope is checked whole by the server, so a revoked model still checked would refuse it.
  if (props.admin && staleCount.value > 0 && JSON.stringify(form.models) !== JSON.stringify(original.models)) errors.models = t('adminKeys.models.staleBlock')
  return Object.keys(errors).length === 0
}

/** The body of a save of an edited key: the administrator's also carries the model scope. */
const editBody = () => (props.admin ? adminUpdatePayload(original, form) : updatePayload(original, form))

/** Base inputs do not forward aria-invalid / aria-describedby, so mark the real controls here. */
async function markInvalid() {
  await nextTick()
  for (const [field, id] of Object.entries(FIELD_IDS)) {
    const el = document.getElementById(id)
    if (!el) continue
    if (errors[field]) {
      el.setAttribute('aria-invalid', 'true')
      const msg = el.closest('div')?.parentElement?.querySelector('p.text-danger-500') ?? el.parentElement?.parentElement?.querySelector('p.text-danger-500')
      if (msg) {
        msg.id = msg.id || `err-${id}`
        el.setAttribute('aria-describedby', msg.id)
      }
    } else {
      el.removeAttribute('aria-invalid')
    }
  }
  const firstBad = Object.keys(FIELD_IDS).find((f) => errors[f])
  if (firstBad) focusField(FIELD_IDS[firstBad])
}

async function submit() {
  if (submitting.value) return
  if (!validate()) {
    await markInvalid()
    return
  }
  if (props.editing && Object.keys(editBody()).length === 0) {
    emit('close')
    return
  }
  submitting.value = true
  try {
    if (props.admin) {
      if (props.editing) {
        const saved = await adminUpdateMemberKey(props.editing.id, adminUpdatePayload(original, form))
        toast.success(t('keys.toast.updated'))
        emit('adminSaved', saved, false)
      } else if (props.memberId) {
        emit('adminSaved', await adminCreateMemberKey(props.memberId, adminCreatePayload(form)), true)
      }
    } else if (props.editing) {
      const saved = await updateKey(props.editing.id, updatePayload(original, form))
      toast.success(t('keys.toast.updated'))
      emit('saved', saved, false)
    } else {
      const saved = await createKey(createPayload(form))
      emit('saved', saved, true)
    }
  } catch (e) {
    if (!props.editing && form.key_mode === 'custom' && CUSTOM_KEY_REASONS.has(errorKey(e))) {
      errors.custom_key = errorMessage(e)
      await markInvalid()
    } else if (props.admin && errorKey(e) === 'GATEX_KEY_MODELS_INVALID') {
      // A grant revoked while the form was open: said under the model list, which the administrator then corrects.
      errors.models = errorMessage(e)
    } else {
      toast.error(errorMessage(e, t('keys.toast.saveFailed')))
    }
  } finally {
    submitting.value = false
  }
}

</script>
