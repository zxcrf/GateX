<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('autoRouter.form.editTitle', { name: editing.label || editing.model_name }) : t('autoRouter.form.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="ar-profile-form" class="space-y-4" novalidate autocomplete="off" data-test="ar-profile-form" @submit.prevent="submit">
      <DrawerSection :title="t('autoRouter.form.basicSection')">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <GxInput
            id="ar-id"
            v-model="form.id"
            :label="t('autoRouter.form.id')"
            :placeholder="t('autoRouter.form.idPlaceholder')"
            :hint="t('autoRouter.form.idHint')"
            :error="idError"
            :disabled="!!editing"
            required
            maxlength="32"
            data-test="ar-form-id"
          />
          <GxInput
            id="ar-model-name"
            :model-value="modelName"
            :label="t('autoRouter.form.modelName')"
            :hint="t('autoRouter.form.modelNameHint')"
            readonly
            data-test="ar-form-model-name"
          />
          <GxInput
            id="ar-label"
            v-model="form.label"
            :label="t('autoRouter.form.label')"
            :placeholder="t('autoRouter.form.labelPlaceholder')"
            maxlength="100"
            data-test="ar-form-label"
          />
          <div class="sm:col-span-2">
            <GxTextArea
              id="ar-desc"
              v-model="form.description"
              :label="t('autoRouter.form.description')"
              :placeholder="t('autoRouter.form.descriptionPlaceholder')"
              rows="2"
              data-test="ar-form-desc"
            />
          </div>
        </div>
        <label class="gx-check-label mt-4">
          <GxToggle
            :model-value="form.enabled"
            :disabled="builtin"
            :aria-label="t('autoRouter.form.enabled')"
            data-test="ar-form-enabled"
            @update:model-value="(v) => (form.enabled = v)"
          />
          <span>{{ t('autoRouter.form.enabled') }}</span>
        </label>
      </DrawerSection>

      <DrawerSection :title="t('autoRouter.form.routingSection')">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <div>
            <label for="ar-mode" class="gx-form-label">{{ t('autoRouter.form.routingMode') }}</label>
            <GxSelect
              id="ar-mode"
              :model-value="form.routing_mode"
              :options="modeOptions"
              :searchable="false"
              :disabled="builtin"
              :aria-label="t('autoRouter.form.routingMode')"
              data-test="ar-form-mode"
              @update:model-value="setMode"
            />
          </div>

          <template v-if="form.routing_mode === 'dynamic'">
            <div>
              <label for="ar-bias" class="gx-form-label">{{ t('autoRouter.form.bias') }}</label>
              <GxSelect
                id="ar-bias"
                :model-value="form.bias"
                :options="biasOptions"
                :searchable="false"
                :aria-label="t('autoRouter.form.bias')"
                data-test="ar-form-bias"
                @update:model-value="setBias"
              />
            </div>
            <div>
              <label for="ar-min" class="gx-form-label">{{ t('autoRouter.form.minTier') }}</label>
              <GxSelect
                id="ar-min"
                :model-value="form.min_tier"
                :options="tierOptions"
                :searchable="false"
                :error="!!errors.range"
                :aria-label="t('autoRouter.form.minTier')"
                data-test="ar-form-min"
                @update:model-value="(v) => (form.min_tier = tierOf(v))"
              />
            </div>
            <div>
              <label for="ar-max" class="gx-form-label">{{ t('autoRouter.form.maxTier') }}</label>
              <GxSelect
                id="ar-max"
                :model-value="form.max_tier"
                :options="tierOptions"
                :searchable="false"
                :error="!!errors.range"
                :aria-label="t('autoRouter.form.maxTier')"
                data-test="ar-form-max"
                @update:model-value="(v) => (form.max_tier = tierOf(v))"
              />
            </div>
            <p v-if="errors.range" class="gx-form-error sm:col-span-2" data-test="ar-form-range-error">
              {{ t('autoRouter.form.rangeError') }}
            </p>
            <div class="space-y-3 sm:col-span-2">
              <label class="gx-check-label">
                <GxToggle
                  :model-value="form.sticky"
                  :aria-label="t('autoRouter.form.sticky')"
                  data-test="ar-form-sticky"
                  @update:model-value="(v) => (form.sticky = v)"
                />
                <span>{{ t('autoRouter.form.sticky') }}</span>
              </label>
              <label class="gx-check-label">
                <GxToggle
                  :model-value="form.tool_error_upgrade"
                  :aria-label="t('autoRouter.form.toolErrorUpgrade')"
                  data-test="ar-form-escalation"
                  @update:model-value="(v) => (form.tool_error_upgrade = v)"
                />
                <span>{{ t('autoRouter.form.toolErrorUpgrade') }}</span>
              </label>
            </div>
          </template>

          <div v-else>
            <label for="ar-fixed" class="gx-form-label">{{ t('autoRouter.form.fixedTier') }}</label>
            <GxSelect
              id="ar-fixed"
              :model-value="form.fixed_tier"
              :options="tierOptions"
              :searchable="false"
              :aria-label="t('autoRouter.form.fixedTier')"
              data-test="ar-form-fixed"
              @update:model-value="(v) => (form.fixed_tier = tierOf(v))"
            />
          </div>
        </div>
      </DrawerSection>

      <DrawerSection :title="t('autoRouter.form.overrideSection')" :help="t('autoRouter.form.overrideHelp')">
        <div class="space-y-3">
          <div
            v-for="tier in TIERS"
            :key="tier"
            class="rounded-lg border border-border bg-surface-2 p-3"
            :data-test="`ar-override-${tier}`"
          >
            <div class="mb-2 flex items-center justify-between gap-2">
              <span class="text-body font-medium text-fg">{{ t(`autoRouter.layer2.tier.${tier}`) }}</span>
              <GxTag v-if="form.tier_overrides[tier].length === 0" tone="neutral">{{ t('autoRouter.form.overrideEmpty') }}</GxTag>
            </div>

            <ol v-if="form.tier_overrides[tier].length" class="mb-2 space-y-1">
              <li
                v-for="(code, index) in form.tier_overrides[tier]"
                :key="code"
                class="flex items-center gap-2 rounded-md border border-border bg-surface px-2 py-1"
                data-test="ar-override-row"
              >
                <span class="w-4 shrink-0 text-caption tabular-nums text-fg-muted">{{ index + 1 }}</span>
                <code class="min-w-0 flex-1 truncate font-mono text-caption text-fg">{{ code }}</code>
                <GxButton
                  variant="text"
                  size="sm"
                  :aria-label="t('autoRouter.action.remove')"
                  data-test="ar-override-remove"
                  @click="removeOverride(tier, index)"
                >
                  <template #icon><GxIcon name="trash" /></template>
                </GxButton>
              </li>
            </ol>

            <GxSelect
              :model-value="''"
              :options="overrideOptions(tier)"
              :placeholder="t('autoRouter.action.addModel')"
              :disabled="form.tier_overrides[tier].length >= maxPoolModels"
              :searchable="true"
              :aria-label="`${t('autoRouter.action.addModel')} · ${t(`autoRouter.layer2.tier.${tier}`)}`"
              :data-test="`ar-override-add-${tier}`"
              @update:model-value="(v) => addOverride(tier, v)"
            />
          </div>
        </div>
      </DrawerSection>
    </form>

    <template #footer>
      <GxButton @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="ar-profile-form" variant="primary" data-test="ar-form-submit">{{ t('common.save') }}</GxButton>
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
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AUTO_ROUTER_LIMITS,
  BIAS_PRESETS,
  ROUTING_MODES,
  TIERS,
  type BiasPreset,
  type CatalogModel,
  type Profile,
  type RoutingMode,
  type Tier
} from '@/api/autoRouter'
import { GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxTag, GxTextArea, GxToggle } from '@/components/base'
import { DrawerSection } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { catalogLabel } from './catalog'

/**
 * 一条路由策略的新建 / 编辑抽屉。只产出 Profile 对象交给页面写进草稿，不直接落库。
 * 虚拟模型名由策略标识推导（内置 auto 固定为 auto），因此只读展示。
 */
const props = defineProps<{
  show: boolean
  editing: Profile | null
  /** 全部策略，用于标识与虚拟模型名的重复校验。 */
  profiles: Profile[]
  /** 全局倾向预设，用于「跟随全局」选项的文案。 */
  globalBias: BiasPreset
  catalog: CatalogModel[]
}>()

const emit = defineEmits<{ (e: 'close'): void; (e: 'submit', profile: Profile): void }>()

const { t } = useI18n()

interface ProfileForm {
  id: string
  label: string
  description: string
  enabled: boolean
  routing_mode: RoutingMode
  bias: BiasPreset | ''
  min_tier: Tier | ''
  max_tier: Tier | ''
  fixed_tier: Tier
  sticky: boolean
  tool_error_upgrade: boolean
  tier_overrides: Record<Tier, string[]>
}

const maxPoolModels = AUTO_ROUTER_LIMITS.maxPoolModels

const blankForm = (): ProfileForm => ({
  id: '',
  label: '',
  description: '',
  enabled: true,
  routing_mode: 'dynamic',
  bias: '',
  min_tier: 'eco',
  max_tier: 'quality',
  fixed_tier: 'balanced',
  sticky: true,
  tool_error_upgrade: true,
  tier_overrides: { eco: [], balanced: [], quality: [] }
})

const formFrom = (p: Profile): ProfileForm => ({
  id: p.id,
  label: p.label,
  description: p.description,
  // 内置 auto 必须启用且动态分档（服务端校验）。
  enabled: p.builtin ? true : p.enabled,
  routing_mode: p.builtin ? 'dynamic' : p.routing_mode,
  bias: p.bias ?? '',
  // A fixed profile ignores min/max: keep them empty instead of writing defaults back.
  min_tier: p.routing_mode === 'dynamic' ? p.min_tier || 'eco' : p.min_tier || '',
  max_tier: p.routing_mode === 'dynamic' ? p.max_tier || 'quality' : p.max_tier || '',
  fixed_tier: p.fixed_tier || 'balanced',
  sticky: p.sticky,
  tool_error_upgrade: p.tool_error_upgrade,
  tier_overrides: {
    eco: [...(p.tier_overrides?.eco ?? [])],
    balanced: [...(p.tier_overrides?.balanced ?? [])],
    quality: [...(p.tier_overrides?.quality ?? [])]
  }
})

const form = reactive<ProfileForm>(blankForm())
let initial = ''
const errors = ref<{ id?: 'slug' | 'duplicate'; range?: boolean }>({})
const confirmDiscard = ref(false)

const builtin = computed(() => !!props.editing?.builtin)

const modelName = computed(() => {
  if (props.editing) return props.editing.model_name
  const id = form.id.trim()
  return id ? `auto:${id}` : ''
})

const modeOptions = computed(() => ROUTING_MODES.map((value) => ({ value, label: t(`autoRouter.layer1.mode.${value}`) })))
const tierOptions = computed(() => TIERS.map((value) => ({ value, label: t(`autoRouter.layer2.tier.${value}`) })))
const biasOptions = computed(() => [
  { value: '', label: t('autoRouter.form.biasInherit', { bias: t(`autoRouter.form.biasPreset.${props.globalBias}`) }) },
  ...BIAS_PRESETS.map((value) => ({ value, label: t(`autoRouter.form.biasPreset.${value}`) }))
])

const idError = computed(() => {
  if (errors.value.id === 'slug') return t('autoRouter.form.slugError')
  if (errors.value.id === 'duplicate') return t('autoRouter.form.duplicateError')
  return undefined
})

const snapshot = (): string => JSON.stringify(form)

function reset(next: ProfileForm): void {
  Object.assign(form, next)
  initial = snapshot()
  errors.value = {}
  confirmDiscard.value = false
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
    if (errors.value.id || errors.value.range) errors.value = {}
  },
  { flush: 'sync' }
)

function setMode(value: string | number | boolean | null): void {
  form.routing_mode = value === 'fixed' ? 'fixed' : 'dynamic'
  if (form.routing_mode === 'dynamic') {
    if (!form.min_tier) form.min_tier = 'eco'
    if (!form.max_tier) form.max_tier = 'quality'
  }
}

function setBias(value: string | number | boolean | null): void {
  form.bias = value === 'cost' || value === 'balanced' || value === 'quality' ? value : ''
}

function tierOf(value: string | number | boolean | null): Tier {
  return value === 'eco' || value === 'balanced' || value === 'quality' ? value : 'balanced'
}

function overrideOptions(tier: Tier): Array<{ value: string; label: string }> {
  const held = form.tier_overrides[tier]
  return props.catalog.filter((m) => !held.includes(m.code)).map((m) => ({ value: m.code, label: catalogLabel(m) }))
}

function addOverride(tier: Tier, value: string | number | boolean | null): void {
  const code = typeof value === 'string' ? value : ''
  const held = form.tier_overrides[tier]
  if (!code || held.includes(code) || held.length >= maxPoolModels) return
  form.tier_overrides[tier] = [...held, code]
}

function removeOverride(tier: Tier, index: number): void {
  form.tier_overrides[tier] = form.tier_overrides[tier].filter((_, i) => i !== index)
}

function validate(): boolean {
  const e: { id?: 'slug' | 'duplicate'; range?: boolean } = {}
  if (!props.editing) {
    const id = form.id.trim()
    if (!AUTO_ROUTER_LIMITS.profileSlugRe.test(id)) e.id = 'slug'
    else if (props.profiles.some((p) => p.id === id || p.model_name === `auto:${id}`)) e.id = 'duplicate'
  }
  if (form.routing_mode === 'dynamic') {
    const min = form.min_tier || 'eco'
    const max = form.max_tier || 'quality'
    if (TIERS.indexOf(min) > TIERS.indexOf(max)) e.range = true
  }
  errors.value = e
  return !e.id && !e.range
}

function submit(): void {
  if (!validate()) return
  const overrides: Partial<Record<Tier, string[]>> = {}
  for (const tier of TIERS) {
    const list = form.tier_overrides[tier]
    if (list.length) overrides[tier] = [...list]
  }
  emit('submit', {
    id: props.editing ? props.editing.id : form.id.trim(),
    model_name: modelName.value,
    label: form.label.trim(),
    description: form.description.trim(),
    builtin: props.editing?.builtin ?? false,
    enabled: builtin.value ? true : form.enabled,
    routing_mode: form.routing_mode,
    bias: form.bias,
    min_tier: form.min_tier,
    max_tier: form.max_tier,
    fixed_tier: form.fixed_tier,
    sticky: form.sticky,
    tool_error_upgrade: form.tool_error_upgrade,
    tier_overrides: overrides
  })
}

function requestClose(): void {
  if (snapshot() !== initial) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
