<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('autoRouter.drawer.editTitle', { name: editing.label || editing.model_name }) : t('autoRouter.drawer.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="ar-profile-form" class="space-y-4" novalidate autocomplete="off" data-test="ar-profile-form" @submit.prevent="submit">
      <DrawerSection :title="t('autoRouter.drawer.basicSection')">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <GxInput
            id="ar-id"
            v-model="form.id"
            :label="t('autoRouter.drawer.id')"
            :placeholder="t('autoRouter.drawer.idPlaceholder')"
            :hint="t('autoRouter.drawer.idHint')"
            :error="idError"
            :disabled="!!editing"
            required
            maxlength="32"
            data-test="ar-form-id"
          />
          <GxInput
            id="ar-model-name"
            :model-value="modelName"
            :label="t('autoRouter.drawer.modelName')"
            :hint="t('autoRouter.drawer.modelNameHint')"
            readonly
            data-test="ar-form-model-name"
          />
          <GxInput
            id="ar-label"
            v-model="form.label"
            :label="t('autoRouter.drawer.label')"
            :placeholder="t('autoRouter.drawer.labelPlaceholder')"
            maxlength="100"
            data-test="ar-form-label"
          />
          <div class="sm:col-span-2">
            <GxTextArea
              id="ar-desc"
              v-model="form.description"
              :label="t('autoRouter.drawer.description')"
              :placeholder="t('autoRouter.drawer.descriptionPlaceholder')"
              rows="2"
              data-test="ar-form-desc"
            />
          </div>
        </div>
        <label class="gx-check-label mt-4">
          <GxToggle
            :model-value="form.enabled"
            :disabled="builtin"
            :aria-label="t('autoRouter.drawer.enabled')"
            data-test="ar-form-enabled"
            @update:model-value="(v) => (form.enabled = v)"
          />
          <span>{{ t('autoRouter.drawer.enabled') }}</span>
        </label>
      </DrawerSection>

      <DrawerSection :title="t('autoRouter.drawer.routingSection')">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <div>
            <label for="ar-mode" class="gx-form-label">{{ t('autoRouter.drawer.routingMode') }}</label>
            <GxSelect
              id="ar-mode"
              :model-value="form.routing_mode"
              :options="modeOptions"
              :searchable="false"
              :disabled="builtin"
              :aria-label="t('autoRouter.drawer.routingMode')"
              data-test="ar-form-mode"
              @update:model-value="setMode"
            />
          </div>

          <template v-if="form.routing_mode === 'dynamic'">
            <div>
              <label for="ar-bias" class="gx-form-label">{{ t('autoRouter.drawer.bias') }}</label>
              <GxSelect
                id="ar-bias"
                :model-value="form.bias"
                :options="biasOptions"
                :searchable="false"
                :aria-label="t('autoRouter.drawer.bias')"
                data-test="ar-form-bias"
                @update:model-value="setBias"
              />
            </div>
            <div>
              <label for="ar-min" class="gx-form-label">{{ t('autoRouter.drawer.minTier') }}</label>
              <GxSelect
                id="ar-min"
                :model-value="form.min_tier"
                :options="tierOptions"
                :searchable="false"
                :error="!!errors.range"
                :aria-label="t('autoRouter.drawer.minTier')"
                data-test="ar-form-min"
                @update:model-value="(v) => (form.min_tier = tierOf(v))"
              />
            </div>
            <div>
              <label for="ar-max" class="gx-form-label">{{ t('autoRouter.drawer.maxTier') }}</label>
              <GxSelect
                id="ar-max"
                :model-value="form.max_tier"
                :options="tierOptions"
                :searchable="false"
                :error="!!errors.range"
                :aria-label="t('autoRouter.drawer.maxTier')"
                data-test="ar-form-max"
                @update:model-value="(v) => (form.max_tier = tierOf(v))"
              />
            </div>
            <p v-if="errors.range" class="gx-form-error sm:col-span-2" data-test="ar-form-range-error">
              {{ t('autoRouter.drawer.rangeError') }}
            </p>
          </template>

          <div v-else>
            <label for="ar-fixed" class="gx-form-label">{{ t('autoRouter.drawer.fixedTier') }}</label>
            <GxSelect
              id="ar-fixed"
              :model-value="form.fixed_tier"
              :options="tierOptions"
              :searchable="false"
              :aria-label="t('autoRouter.drawer.fixedTier')"
              data-test="ar-form-fixed"
              @update:model-value="(v) => (form.fixed_tier = tierOf(v))"
            />
          </div>
        </div>
      </DrawerSection>

      <DrawerSection :title="t('autoRouter.drawer.launchSection')" :help="t('autoRouter.drawer.launchHelp')">
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-3" role="radiogroup" :aria-label="t('autoRouter.drawer.launchSection')">
          <button
            v-for="opt in launchOptions"
            :key="opt.value"
            type="button"
            role="radio"
            :aria-checked="form.mode === opt.value"
            :class="[
              'flex flex-col items-start gap-1 rounded-lg border p-2.5 text-left transition-colors',
              form.mode === opt.value ? 'border-brand-400 bg-brand-50/40' : 'border-border bg-surface hover:border-brand-300'
            ]"
            :data-test="`ar-form-launch-${opt.key}`"
            @click="form.mode = opt.value"
          >
            <span class="text-body font-medium text-fg">{{ opt.label }}</span>
            <span class="text-caption text-fg-muted">{{ opt.hint }}</span>
          </button>
        </div>

        <div v-if="form.mode === 'shadow'" class="mt-4">
          <label class="gx-form-label">{{ t('autoRouter.drawer.fallback') }}</label>
          <OrderedModelPicker
            :model-value="form.shadow_fallback_models"
            :options="fallbackOptions"
            :placeholder="t('autoRouter.drawer.fallbackPlaceholder')"
            :empty-label="t('autoRouter.drawer.fallbackEmpty')"
            :hint="t('autoRouter.drawer.fallbackHint')"
            data-test="ar-fallback"
            @update:model-value="(v) => (form.shadow_fallback_models = v)"
          />
          <p v-if="fallbackError" class="gx-form-error" data-test="ar-fallback-error">{{ fallbackError }}</p>
        </div>
      </DrawerSection>

      <div>
        <button
          type="button"
          class="inline-flex items-center gap-1 text-caption text-brand-600 hover:text-brand-700"
          :aria-expanded="advancedOpen"
          data-test="ar-form-advanced-toggle"
          @click="advancedOpen = !advancedOpen"
        >
          <GxIcon :name="advancedOpen ? 'chevronUp' : 'chevronDown'" size="12px" />
          {{ advancedOpen ? t('autoRouter.drawer.advancedToggleHide') : t('autoRouter.drawer.advancedToggle') }}
        </button>

        <div v-show="advancedOpen" class="mt-4 space-y-4" data-test="ar-form-advanced">
          <div class="space-y-3">
            <label class="gx-check-label">
              <GxToggle
                :model-value="form.sticky"
                :aria-label="t('autoRouter.drawer.sticky')"
                data-test="ar-form-sticky"
                @update:model-value="(v) => (form.sticky = v)"
              />
              <span>{{ t('autoRouter.drawer.sticky') }}</span>
            </label>
            <label class="gx-check-label">
              <GxToggle
                :model-value="form.tool_error_upgrade"
                :aria-label="t('autoRouter.drawer.toolErrorUpgrade')"
                data-test="ar-form-escalation"
                @update:model-value="(v) => (form.tool_error_upgrade = v)"
              />
              <span>{{ t('autoRouter.drawer.toolErrorUpgrade') }}</span>
            </label>
          </div>

          <div>
            <h4 class="gx-form-label">{{ t('autoRouter.drawer.overrideSection') }}</h4>
            <p class="mb-2 text-caption text-fg-muted">{{ t('autoRouter.drawer.overrideHelp') }}</p>
            <div class="space-y-3">
              <div
                v-for="tier in TIERS"
                :key="tier"
                class="rounded-lg border border-border bg-surface-2 p-3"
                :data-test="`ar-override-${tier}`"
              >
                <div class="mb-2 flex items-center justify-between gap-2">
                  <span class="text-body font-medium text-fg">{{ t(`autoRouter.step1.tier.${tier}`) }}</span>
                  <GxTag v-if="form.tier_overrides[tier].length === 0" tone="neutral">{{ t('autoRouter.drawer.overrideEmpty') }}</GxTag>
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
                  :aria-label="`${t('autoRouter.action.addModel')} · ${t(`autoRouter.step1.tier.${tier}`)}`"
                  :data-test="`ar-override-add-${tier}`"
                  @update:model-value="(v) => addOverride(tier, v)"
                />
              </div>
            </div>
          </div>

          <div class="space-y-3 border-t border-border pt-3">
            <GxAlert v-if="groupsFailed" type="warning" data-test="ar-groups-fallback">
              {{ t('autoRouter.drawer.groupsLoadFailed') }}
            </GxAlert>

            <div>
              <h4 class="gx-form-label">{{ t('autoRouter.drawer.canaryGroups') }}</h4>
              <GroupIdPicker
                :model-value="form.canary_group_ids"
                :options="groupOptions"
                :placeholder="t('autoRouter.drawer.canaryGroupsPlaceholder')"
                :empty-label="t('autoRouter.drawer.canaryGroupsEmpty')"
                :hint="t('autoRouter.drawer.canaryGroupsHint')"
                :creatable-prefix="t('autoRouter.drawer.canaryGroupsCreatable')"
                data-test="ar-canary-groups"
                @update:model-value="(v) => (form.canary_group_ids = v)"
              />
            </div>

            <div>
              <h4 class="gx-form-label">{{ t('autoRouter.drawer.allowedGroups') }}</h4>
              <p v-if="allowedGroupsBuiltin" class="text-caption text-fg-muted" data-test="ar-allowed-groups-builtin">
                {{ t('autoRouter.drawer.allowedGroupsBuiltin') }}
              </p>
              <GroupIdPicker
                v-else
                :model-value="form.allowed_group_ids"
                :options="groupOptions"
                :placeholder="t('autoRouter.drawer.allowedGroupsPlaceholder')"
                :empty-label="t('autoRouter.drawer.allowedGroupsEmpty')"
                :hint="t('autoRouter.drawer.allowedGroupsHint')"
                data-test="ar-allowed-groups"
                @update:model-value="(v) => (form.allowed_group_ids = v)"
              />
            </div>
          </div>
        </div>
      </div>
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
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AUTO_ROUTER_LIMITS,
  BIAS_PRESETS,
  ROUTING_MODES,
  TIERS,
  type BiasPreset,
  type CatalogModel,
  type Mode,
  type Profile,
  type ProfileMode,
  type RoutingMode,
  type Tier
} from '@/api/autoRouter'
import { getAvailableGroups } from '@/api/groups'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxTag, GxTextArea, GxToggle } from '@/components/base'
import { DrawerSection } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { catalogLabel } from './catalog'
import GroupIdPicker from './GroupIdPicker.vue'
import OrderedModelPicker from './OrderedModelPicker.vue'

/**
 * 一个对外入口的新建 / 编辑抽屉。只产出 Profile 对象交给页面写进草稿，不直接落库。
 * 虚拟模型名由入口标识推导（主入口 auto 固定为 auto），因此只读展示。
 */
const props = defineProps<{
  show: boolean
  editing: Profile | null
  /** 全部入口，用于标识与虚拟模型名的重复校验。 */
  profiles: Profile[]
  /** 全局偏好策略，用于「跟随全局」选项的文案。 */
  globalBias: BiasPreset
  /** 全局生效方式，用于「跟随全局」提示。 */
  globalMode: Mode
  /** 全局影子兜底列表；生效列表 = 本入口列表 + 全局列表（拼接），校验 auto 系列时一并检查。 */
  globalFallbacks: string[]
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
  mode: ProfileMode
  shadow_fallback_models: string[]
  canary_group_ids: number[]
  allowed_group_ids: number[]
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
  tier_overrides: { eco: [], balanced: [], quality: [] },
  mode: '',
  shadow_fallback_models: [],
  canary_group_ids: [],
  allowed_group_ids: []
})

const formFrom = (p: Profile): ProfileForm => ({
  id: p.id,
  label: p.label,
  description: p.description,
  // 主入口 auto 必须启用且动态分档（服务端校验）。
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
  },
  mode: p.mode === 'shadow' || p.mode === 'active' ? p.mode : '',
  shadow_fallback_models: [...(p.shadow_fallback_models ?? [])],
  canary_group_ids: [...(p.canary_group_ids ?? [])],
  allowed_group_ids: [...(p.allowed_group_ids ?? [])]
})

const form = reactive<ProfileForm>(blankForm())
let initial = ''
const errors = ref<{ id?: 'slug' | 'duplicate'; range?: boolean; fallback?: 'auto' }>({})
const confirmDiscard = ref(false)
const advancedOpen = ref(false)

const builtin = computed(() => !!props.editing?.builtin)

const modelName = computed(() => {
  if (props.editing) return props.editing.model_name
  const id = form.id.trim()
  return id ? `auto:${id}` : ''
})

/** 主入口 auto 对所有分组开放，因此不渲染可用分组选择器。 */
const allowedGroupsBuiltin = computed(() => builtin.value || modelName.value === 'auto')

const modeOptions = computed(() => ROUTING_MODES.map((value) => ({ value, label: t(`autoRouter.drawer.routingMode${value === 'dynamic' ? 'Dynamic' : 'Fixed'}`) })))
const tierOptions = computed(() => TIERS.map((value) => ({ value, label: t(`autoRouter.step1.tier.${value}`) })))
const biasOptions = computed(() => [
  { value: '', label: t('autoRouter.drawer.biasInherit', { bias: t(`autoRouter.drawer.biasPreset.${props.globalBias}`) }) },
  ...BIAS_PRESETS.map((value) => ({ value, label: t(`autoRouter.drawer.biasPreset.${value}`) }))
])

const launchOptions = computed<Array<{ key: string; value: ProfileMode; label: string; hint: string }>>(() => [
  { key: 'follow', value: '', label: t('autoRouter.drawer.launch.follow'), hint: t('autoRouter.drawer.launch.followHint') },
  { key: 'shadow', value: 'shadow', label: t('autoRouter.drawer.launch.shadow'), hint: t('autoRouter.drawer.launch.shadowHint') },
  { key: 'active', value: 'active', label: t('autoRouter.drawer.launch.active'), hint: t('autoRouter.drawer.launch.activeHint') }
])

/** The shadow fallback must be a real model, never an auto alias. */
const fallbackOptions = computed(() =>
  props.catalog.filter((m) => m.code !== 'auto' && !m.code.startsWith('auto:')).map((m) => ({ value: m.code, label: catalogLabel(m) }))
)

const idError = computed(() => {
  if (errors.value.id === 'slug') return t('autoRouter.drawer.slugError')
  if (errors.value.id === 'duplicate') return t('autoRouter.drawer.duplicateError')
  return undefined
})

const fallbackError = computed(() => {
  if (errors.value.fallback === 'auto') return t('autoRouter.drawer.fallbackAuto')
  return undefined
})

/** 可选分组列表；加载失败时退化为空列表，操作员仍可直接输入分组 ID。 */
const groups = ref<Array<{ id: number; name: string }>>([])
const groupsFailed = ref(false)
const groupOptions = computed(() => groups.value)

onMounted(async () => {
  try {
    const list = await getAvailableGroups()
    groups.value = list.map((g) => ({ id: g.id, name: g.name }))
  } catch {
    groupsFailed.value = true
  }
})

const snapshot = (): string => JSON.stringify(form)

function reset(next: ProfileForm): void {
  Object.assign(form, next)
  initial = snapshot()
  errors.value = {}
  confirmDiscard.value = false
  advancedOpen.value = false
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
    if (errors.value.id || errors.value.range || errors.value.fallback) errors.value = {}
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
  const e: { id?: 'slug' | 'duplicate'; range?: boolean; fallback?: 'auto' } = {}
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
  if (form.mode === 'shadow') {
    // 兜底列表允许留空：留空表示本入口不额外配置，生效列表 = 本入口列表 + 全局列表（拼接），
    // 两者都空时回退基准档位池。生效列表里不能出现 auto 系列，否则影子流量会转给自身；
    // 由于生效列表包含全局列表，全局列表里的 auto 系列同样非法，因此本入口留空时一并检查全局列表。
    const isAuto = (code: string) => code === 'auto' || code.startsWith('auto:')
    const effective = form.shadow_fallback_models.length ? form.shadow_fallback_models : props.globalFallbacks
    if (effective.some(isAuto)) e.fallback = 'auto'
  }
  errors.value = e
  return !e.id && !e.range && !e.fallback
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
    tier_overrides: overrides,
    mode: form.mode,
    shadow_fallback_models: [...form.shadow_fallback_models],
    canary_group_ids: [...form.canary_group_ids],
    // 主入口 auto 固定不限制分组。
    allowed_group_ids: allowedGroupsBuiltin.value ? [] : [...form.allowed_group_ids]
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
