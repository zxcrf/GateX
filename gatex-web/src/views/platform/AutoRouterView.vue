<template>
  <Page>
    <GxSkeleton v-if="initialLoading" height="320px" data-test="ar-loading" />

    <GxAlert v-else-if="state.error.value" type="warning" data-test="ar-load-error">
      <span>{{ state.error.value }}</span>
      <template #action>
        <GxButton size="sm" @click="reload">{{ t('house.list.retry') }}</GxButton>
      </template>
    </GxAlert>

    <template v-else-if="server && draft">
      <!-- 还没有发布任何模型：候选池无从配置，整页只留一条去模型管理的路。 -->
      <section v-if="catalogEmpty" class="gx-card p-4" data-test="ar-empty">
        <GxEmptyState
          :title="t('autoRouter.empty.title')"
          :description="t('autoRouter.empty.body')"
          :action-text="t('autoRouter.empty.action')"
          :action-icon="false"
          data-test="ar-empty-state"
          @action="goModels"
        />
      </section>

      <template v-else>
        <AutoRouterStatusBar
          :mode="effectiveGlobalMode"
          :force-off="server.source === 'force_off'"
          :dirty="dirty"
          :saving="saving"
          :conflict="conflict"
          :invalid="!globalValid"
          :advanced-open="advancedOpen"
          :shadow-total="shadowTotal"
          :show-shadow-observe="showShadowObserve"
          @save="save"
          @open-sandbox="sandboxOpen = true"
          @open-shadow-observe="openShadowObserve()"
          @toggle-advanced="advancedOpen = !advancedOpen"
        />

        <div v-if="hasAlerts" class="space-y-3" data-test="ar-alerts">
          <GxAlert v-if="server.source === 'force_off'" type="warning" :title="t('autoRouter.alert.forceOffTitle')" data-test="ar-alert-forceoff">
            {{ t('autoRouter.alert.forceOffBody') }}
          </GxAlert>

          <GxAlert v-if="corrupt" type="error" :title="t('autoRouter.alert.corruptTitle')" data-test="ar-alert-corrupt">
            {{ t('autoRouter.alert.corruptBody') }}
            <template #action>
              <GxButton size="sm" :loading="saving" :disabled="saving" data-test="ar-fix-corrupt" @click="save">
                {{ t('autoRouter.alert.saveFix') }}
              </GxButton>
            </template>
          </GxAlert>

          <GxAlert v-if="conflict" type="error" :title="t('autoRouter.alert.conflictTitle')" data-test="ar-alert-conflict">
            {{ t('autoRouter.alert.conflictBody') }}
          </GxAlert>

          <GxAlert v-if="warningItems.length" type="info" :title="t('autoRouter.alert.warningsTitle')" data-test="ar-alert-warnings">
            <ul class="space-y-1">
              <li v-for="(w, i) in warningItems" :key="i">{{ w }}</li>
            </ul>
          </GxAlert>

          <GxAlert v-if="catalog.error.value" type="warning" data-test="ar-alert-catalog">
            <span>{{ catalog.error.value }}</span>
            <template #action>
              <GxButton size="sm" @click="catalog.reload">{{ t('house.list.retry') }}</GxButton>
            </template>
          </GxAlert>
        </div>

        <div v-if="dirty && !conflict" class="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-warning-50 px-4 py-2.5 text-caption text-warning-700 ring-1 ring-warning-300" data-test="ar-dirty-banner">
          <span class="font-medium">{{ t('autoRouter.dirtyBanner.title') }}</span>
          <div class="flex items-center gap-2">
            <GxButton size="sm" :disabled="saving" data-test="ar-discard" @click="discard">
              {{ t('autoRouter.dirtyBanner.discard') }}
            </GxButton>
            <GxButton variant="primary" size="sm" :disabled="saving || !globalValid" :loading="saving" data-test="ar-dirty-save" @click="save">
              {{ t('autoRouter.dirtyBanner.save') }}
            </GxButton>
          </div>
        </div>

        <AutoRouterControlBar
          :config="draft"
          :catalog="catalogModels"
          :source="server.source"
          :version="server.version"
          :classifier="server.classifier_health"
          :force-off="server.source === 'force_off'"
          :reloading="state.loading.value"
          @update:config="onControlUpdate"
          @update:valid="controlValid = $event"
          @update:error="controlError = $event"
          @reload="reload"
        />

        <AutoRouterGlobalPanel
          :config="draft"
          :open="advancedOpen"
          @update:config="onAdvancedUpdate"
          @update:valid="advancedValid = $event"
          @update:error="advancedError = $event"
        />

        <AutoRouterFocusSummary
          :model="focusedProfile.model_name || ''"
          :state="focusState"
          :tiers="hitTierLabels"
          :fallback="focusedShadowFallbacks.join(', ')"
        />

        <AutoRouterTopology
          :profiles="draft.profiles"
          :config="profileConfig"
          :catalog="catalogModels"
          :focus-id="focusId"
          :focus-state="focusState"
          :hit-tiers="hitTiers"
          :preview-hit-tiers="previewHitTiers"
          :shadow-fallbacks="focusedOwnShadowFallbacks"
          :global-fallbacks="draft.shadow_fallback_models ?? []"
          :override-tiers="overrideTiers"
          :max-profiles="maxProfiles"
          :advanced-open="advancedOpen"
          :shadow-stats="shadowGlobalStats"
          :shadow-loading="shadowGlobalLoading"
          :shadow-error="shadowGlobalError"
          @focus="focusId = $event"
          @create="openCreate"
          @edit="openEdit"
          @toggle="toggleProfile"
          @delete="deleteProfile"
          @switch-shadow="switchShadow"
          @switch-active="switchActive"
          @reset-follow="resetProfileFollow"
          @update:pools="onPoolsUpdate"
          @update:override="onOverrideUpdate"
          @clear-override="onOverrideClear"
          @update:fallbacks="onShadowFallbacksUpdate"
          @open-shadow-observe="openShadowObserve"
        />
      </template>
    </template>

    <AutoRouterSandboxDrawer
      :show="sandboxOpen"
      :config="draft ?? emptyConfig"
      :server-mode="effectiveGlobalMode"
      :catalog="catalogModels"
      :dirty="dirty"
      @close="sandboxOpen = false"
      @selection="sandboxSelection = $event"
    />

    <ShadowObserveDrawer
      :show="shadowDrawerOpen"
      :profile="shadowDrawerProfile"
      :profiles="draft?.profiles ?? []"
      :global-mode="effectiveGlobalMode"
      :stats="shadowDrawerStats"
      :loading="shadowDrawerLoading"
      :error="shadowDrawerError"
      @close="closeShadowObserve"
      @update:profile="onShadowProfileChange"
      @refresh="refreshShadow"
      @reset="resetShadow"
      @adjust-rules="adjustShadowRules"
      @switch-active="switchShadowActive"
    />

    <ProfileDrawer
      :show="drawer.open"
      :editing="drawer.editing"
      :profiles="draft?.profiles ?? []"
      :global-bias="draft?.bias ?? 'balanced'"
      :global-mode="effectiveGlobalMode"
      :global-fallbacks="draft?.shadow_fallback_models ?? []"
      :catalog="catalogModels"
      @close="drawer.open = false"
      @submit="onProfileSubmit"
    />

    <GxModal :show="leaveOpen" :title="t('autoRouter.dirty.title')" size="sm" @close="stay">
      <p class="text-body text-ink-600">{{ t('autoRouter.dirty.body') }}</p>
      <template #footer>
        <GxButton data-test="ar-stay" @click="stay">{{ t('autoRouter.dirty.stay') }}</GxButton>
        <GxButton variant="primary" data-test="ar-confirm-leave" @click="leave">{{ t('autoRouter.dirty.leave') }}</GxButton>
      </template>
    </GxModal>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { onBeforeRouteLeave, useRouter } from 'vue-router'
import {
  AUTO_ROUTER_LIMITS,
  TIERS,
  effectiveProfileMode,
  effectiveShadowFallbacks,
  getAutoRouterConfig,
  getAutoRouterShadowStats,
  listAutoRouterCatalogModels,
  putAutoRouterConfig,
  resetAutoRouterShadowStats,
  type AutoRouterConfig,
  type Mode,
  type Profile,
  type ShadowStats,
  type Tier
} from '@/api/autoRouter'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxEmptyState, GxModal, GxSkeleton, useToast } from '@/components/base'
import { Page } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import AutoRouterControlBar from './auto-router/AutoRouterControlBar.vue'
import AutoRouterFocusSummary from './auto-router/AutoRouterFocusSummary.vue'
import AutoRouterGlobalPanel from './auto-router/AutoRouterGlobalPanel.vue'
import AutoRouterSandboxDrawer from './auto-router/AutoRouterSandboxDrawer.vue'
import AutoRouterStatusBar from './auto-router/AutoRouterStatusBar.vue'
import AutoRouterTopology from './auto-router/AutoRouterTopology.vue'
import { translateWarnings } from './auto-router/warnings'
import ProfileDrawer from './auto-router/ProfileDrawer.vue'
import ShadowObserveDrawer from './auto-router/ShadowObserveDrawer.vue'

/**
 * 智能路由（平台管理员）：左右两列固定拓扑 + 实时 SVG 连线。
 * 左列一级路由（对外入口）→ 右列二级路由（三档模型池 + 影子兜底目标）；点击入口聚焦，右侧实时高亮。
 * 页面同时持有「服务端快照」与「编辑中草稿」，任何改动只进草稿，由顶部保存按钮统一 PUT（带乐观锁版本号）。
 */
const { t, te } = useI18n()
const toast = useToast()
const router = useRouter()

const maxProfiles = AUTO_ROUTER_LIMITS.maxProfiles

const state = useAsyncResource((signal) => getAutoRouterConfig(signal))
const catalog = useAsyncResource((signal) => listAutoRouterCatalogModels(signal))

const server = computed(() => state.data.value)
const catalogModels = computed(() => catalog.data.value ?? [])
const draft = ref<AutoRouterConfig | null>(null)
const saving = ref(false)
const conflict = ref(false)
const advancedOpen = ref(false)
const controlValid = ref(true)
const controlError = ref('')
const advancedValid = ref(true)
const advancedError = ref('')
const sandboxOpen = ref(false)
const sandboxSelection = ref<{ group_id?: number; model?: string }>({})
const focusId = ref('')
const shadowGlobalStats = ref<ShadowStats | null>(null)
const shadowGlobalLoading = ref(false)
const shadowGlobalError = ref('')
const shadowDrawerOpen = ref(false)
const shadowDrawerProfile = ref('')
const shadowDrawerStats = ref<ShadowStats | null>(null)
const shadowDrawerLoading = ref(false)
const shadowDrawerError = ref('')
let shadowGlobalSeq = 0
let shadowDrawerSeq = 0
let shadowPoll: ReturnType<typeof setInterval> | null = null

const initialLoading = computed(
  () => (!state.data.value && state.loading.value) || (!catalog.data.value && catalog.loading.value)
)
const catalogEmpty = computed(
  () => !catalog.loading.value && !catalog.error.value && catalogModels.value.length === 0
)

/** The effective global mode: force_off is the master switch. */
const effectiveGlobalMode = computed<Mode>(() => {
  if (server.value?.source === 'force_off') return 'off'
  return draft.value?.mode ?? 'off'
})

/** The draft with the effective global mode (force_off folded into off) for the entry cards and topology. */
const profileConfig = computed<AutoRouterConfig>(() => ({ ...(draft.value ?? emptyConfig), mode: effectiveGlobalMode.value }))

const shadowTotal = computed(() => shadowGlobalStats.value?.summary.total ?? 0)
const hasLocalShadowEntry = computed(() => (draft.value?.profiles ?? []).some((p) => p.enabled && p.mode === 'shadow'))
const showShadowObserve = computed(
  () => effectiveGlobalMode.value === 'shadow' || hasLocalShadowEntry.value || shadowTotal.value > 0
)

/** A fallback list never carries an auto alias: the router would point an entry at itself. */
function hasAutoCode(codes: string[] | undefined): boolean {
  return (codes ?? []).some((code) => {
    const value = String(code ?? '').trim()
    return value === 'auto' || value.startsWith('auto:')
  })
}

/**
 * No enabled shadow entry may carry an auto alias in its fallback list. Checked
 * across all entries (not just the focused one) so an invalid entry cannot be
 * saved by focusing another one; an empty list is valid (baseline pool fallback).
 */
const shadowFallbackValid = computed(() => {
  const d = draft.value
  if (!d) return true
  if (effectiveGlobalMode.value === 'shadow' && hasAutoCode(d.shadow_fallback_models)) return false
  return !d.profiles.some(
    (p) => p.enabled && effectiveProfileMode(profileConfig.value, p) === 'shadow' && hasAutoCode(p.shadow_fallback_models)
  )
})

const globalValid = computed(() => controlValid.value && advancedValid.value && shadowFallbackValid.value)

const focusedProfile = computed<Profile>(() => {
  const list = draft.value?.profiles ?? []
  return list.find((p) => p.id === focusId.value) ?? list[0] ?? ({} as Profile)
})

/** The focused entry's effective state: off / disabled / active / shadow. */
const focusState = computed<'off' | 'disabled' | 'active' | 'shadow'>(() => {
  const p = focusedProfile.value
  if (!p.id) return 'off'
  if (effectiveGlobalMode.value === 'off') return 'off'
  if (!p.enabled) return 'disabled'
  const eff = effectiveProfileMode({ mode: effectiveGlobalMode.value }, p)
  if (eff === 'active') return 'active'
  if (eff === 'shadow') return 'shadow'
  return 'off'
})

/** Tiers the focused entry structurally maps to (kept even when off/disabled for preview wires). */
const previewHitTiers = computed<Tier[]>(() => {
  const p = focusedProfile.value
  if (!p.id) return []
  if (p.routing_mode === 'fixed') {
    const tier = p.fixed_tier || 'balanced'
    return TIERS.includes(tier) ? [tier] : []
  }
  const min = p.min_tier || 'eco'
  const max = p.max_tier || 'quality'
  const lo = TIERS.indexOf(min)
  const hi = TIERS.indexOf(max)
  if (lo < 0 || hi < 0 || lo > hi) return []
  return TIERS.slice(lo, hi + 1)
})

/** Tiers the focused entry can hit: fixed → [fixed_tier]; dynamic → [min, max] inclusive. */
const hitTiers = computed<Tier[]>(() => {
  if (focusState.value === 'off' || focusState.value === 'disabled') return []
  return previewHitTiers.value
})

const hitTierLabels = computed(() => hitTiers.value.map((tier) => t(`autoRouter.step1.tier.${tier}`)))

/** The focused entry's effective fallbacks: its own list first, then the global one. */
const focusedShadowFallbacks = computed<string[]>(() => effectiveShadowFallbacks(draft.value ?? emptyConfig, focusedProfile.value))

/**
 * The focused entry's own fallback list only (no global merge): the shadow card edits
 * exactly this list, so editing an entry never pins the inherited global codes into it.
 */
const focusedOwnShadowFallbacks = computed<string[]>(() => [...(focusedProfile.value.shadow_fallback_models ?? [])])

const overrideTiers = computed<Tier[]>(() => {
  const overrides = focusedProfile.value.tier_overrides ?? {}
  return TIERS.filter((tier) => (overrides[tier]?.length ?? 0) > 0)
})

/** Default focus: the first entry in shadow; else the builtin auto; else the first entry. */
function pickDefaultFocus(): string {
  const list = draft.value?.profiles ?? []
  if (!list.length) return ''
  const shadow = list.find((p) => p.enabled && effectiveProfileMode({ mode: effectiveGlobalMode.value }, p) === 'shadow')
  if (shadow) return shadow.id
  const auto = list.find((p) => p.model_name === 'auto')
  return (auto ?? list[0]).id
}

watch(
  () => draft.value?.profiles,
  (list) => {
    if (!list || !list.length) {
      focusId.value = ''
      return
    }
    if (!focusId.value || !list.some((p) => p.id === focusId.value)) focusId.value = pickDefaultFocus()
  },
  { immediate: true }
)

/* ---- 草稿与服务端快照的比对 ---- */

/** 局部覆写里空的档位等于「复用全局」，比对与提交时都按缺省处理。 */
function pruneOverrides(o?: Partial<Record<Tier, string[]>>): Partial<Record<Tier, string[]>> {
  const out: Partial<Record<Tier, string[]>> = {}
  for (const tier of TIERS) {
    const list = o?.[tier]
    if (list && list.length) out[tier] = [...list]
  }
  return out
}

function cloneProfile(p: Profile): Profile {
  return {
    ...p,
    tier_overrides: pruneOverrides(p.tier_overrides),
    shadow_fallback_models: [...(p.shadow_fallback_models ?? [])],
    canary_group_ids: [...(p.canary_group_ids ?? [])],
    allowed_group_ids: [...(p.allowed_group_ids ?? [])]
  }
}

function cloneConfig(c: AutoRouterConfig): AutoRouterConfig {
  return {
    ...c,
    shadow_fallback_models: [...(c.shadow_fallback_models ?? [])],
    tier_pools: {
      eco: [...(c.tier_pools.eco ?? [])],
      balanced: [...(c.tier_pools.balanced ?? [])],
      quality: [...(c.tier_pools.quality ?? [])]
    },
    profiles: c.profiles.map(cloneProfile)
  }
}

/** Key order must not decide whether the form is dirty, so objects are serialized with sorted keys. */
function stable(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(stable).join(',')}]`
  if (v && typeof v === 'object') {
    const o = v as Record<string, unknown>
    return `{${Object.keys(o)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${stable(o[k])}`)
      .join(',')}}`
  }
  return JSON.stringify(v) ?? 'null'
}

const shape = (c: AutoRouterConfig): unknown => ({
  ...c,
  shadow_fallback_models: c.shadow_fallback_models ?? [],
  tier_pools: {
    eco: c.tier_pools.eco ?? [],
    balanced: c.tier_pools.balanced ?? [],
    quality: c.tier_pools.quality ?? []
  },
  profiles: c.profiles.map(cloneProfile)
})

const dirty = computed(() => {
  const s = server.value
  const d = draft.value
  return !!s && !!d && stable(shape(d)) !== stable(shape(s.config))
})

watch(
  server,
  (v) => {
    draft.value = v ? cloneConfig(v.config) : null
  },
  { immediate: true }
)

/* ---- 告警 ---- */

const corrupt = computed(() => (server.value?.warnings ?? []).includes('db_config_corrupt'))

const warningItems = computed(() =>
  translateWarnings(server.value?.warnings, { t: (key, named) => t(key, named ?? {}), te: (key) => te(key) })
)

const emptyConfig: AutoRouterConfig = {
  mode: 'off',
  shadow_fallback_models: [],
  expose_in_models_list: true,
  allow_tier_fallback: true,
  explicit_tier_fallback: false,
  bias: 'balanced',
  tool_floor: 'balanced',
  tool_error_upgrade: true,
  session_ttl_sec: 1800,
  decision_service_url: null,
  decision_timeout_ms: 250,
  tier_pools: { eco: [], balanced: [], quality: [] },
  profiles: []
}

const hasAlerts = computed(
  () => server.value?.source === 'force_off' || corrupt.value || conflict.value || warningItems.value.length > 0 || !!catalog.error.value
)

/* ---- 保存 / 刷新 ---- */

async function save(): Promise<void> {
  const s = server.value
  const d = draft.value
  if (!s || !d || saving.value) return
  if (!globalValid.value) {
    // An invalid advanced value is easy to miss while collapsed: expand it and say why.
    if (!advancedValid.value) advancedOpen.value = true
    toast.error(advancedError.value || controlError.value || t('autoRouter.toast.advancedInvalid'))
    return
  }
  saving.value = true
  conflict.value = false
  try {
    const res = await putAutoRouterConfig(d, s.version)
    // The first save persists the YAML base into the database: the source is now db.
    const source = s.source === 'yaml' ? 'db' : s.source
    state.data.value = { ...s, source, config: res.config, version: res.version, warnings: res.warnings }
    draft.value = cloneConfig(res.config)
    if (res.applied) toast.success(t('autoRouter.toast.saved'))
    else toast.warning(t('autoRouter.toast.savedInactive'))
    void loadShadowGlobal()
  } catch (e) {
    if (errorKey(e) === 'GATEX_CONFIG_VERSION_CONFLICT') conflict.value = true
    else toast.error(errorMessage(e))
  } finally {
    saving.value = false
  }
}

function discard(): void {
  if (!server.value) return
  draft.value = cloneConfig(server.value.config)
  conflict.value = false
  toast.info(t('autoRouter.action.discard'))
}

/** 丢弃草稿，重新取服务端配置。 */
async function reload(): Promise<void> {
  if (saving.value) return
  await state.reload()
  if (state.error.value) {
    toast.error(state.error.value)
    return
  }
  conflict.value = false
  toast.success(t('autoRouter.toast.reloaded'))
  void loadShadowGlobal()
}

/* ---- 影子观察 ---- */

async function loadShadowGlobal(): Promise<void> {
  const seq = ++shadowGlobalSeq
  shadowGlobalLoading.value = true
  shadowGlobalError.value = ''
  try {
    const res = await getAutoRouterShadowStats({ limit: 1 })
    if (seq === shadowGlobalSeq) shadowGlobalStats.value = res
  } catch (e) {
    if (seq === shadowGlobalSeq) shadowGlobalError.value = errorMessage(e)
  } finally {
    if (seq === shadowGlobalSeq) shadowGlobalLoading.value = false
  }
}

async function loadShadowDrawer(): Promise<void> {
  const seq = ++shadowDrawerSeq
  shadowDrawerLoading.value = true
  shadowDrawerError.value = ''
  try {
    const res = await getAutoRouterShadowStats({
      profile: shadowDrawerProfile.value || undefined,
      limit: 50
    })
    if (seq === shadowDrawerSeq) shadowDrawerStats.value = res
  } catch (e) {
    if (seq === shadowDrawerSeq) shadowDrawerError.value = errorMessage(e)
  } finally {
    if (seq === shadowDrawerSeq) shadowDrawerLoading.value = false
  }
}

function openShadowObserve(profile?: string): void {
  shadowDrawerProfile.value = profile ?? ''
  shadowDrawerOpen.value = true
  void loadShadowDrawer()
}

function closeShadowObserve(): void {
  shadowDrawerOpen.value = false
}

function onShadowProfileChange(profile: string): void {
  shadowDrawerProfile.value = profile
  void loadShadowDrawer()
}

function refreshShadow(): void {
  void loadShadowGlobal()
  if (shadowDrawerOpen.value) void loadShadowDrawer()
}

async function resetShadow(profile?: string): Promise<void> {
  try {
    await resetAutoRouterShadowStats(profile || undefined)
    toast.success(t('autoRouter.shadowObserve.resetDone'))
    await Promise.all([loadShadowGlobal(), shadowDrawerOpen.value ? loadShadowDrawer() : Promise.resolve()])
  } catch (e) {
    toast.error(errorMessage(e))
  }
}

function adjustShadowRules(profileName?: string): void {
  shadowDrawerOpen.value = false
  const list = draft.value?.profiles ?? []
  const target = profileName ? list.find((p) => p.model_name === profileName) : undefined
  if (target) {
    focusId.value = target.id
    openEdit(target)
    return
  }
  const firstShadow = list.find((p) => p.enabled && effectiveProfileMode(profileConfig.value, p) === 'shadow')
  const fallback = firstShadow ?? list[0]
  if (fallback) focusId.value = fallback.id
}

function switchShadowActive(profileName?: string): void {
  shadowDrawerOpen.value = false
  if (profileName) {
    const p = draft.value?.profiles.find((x) => x.model_name === profileName)
    if (p) switchActive(p)
  } else if (draft.value && effectiveGlobalMode.value === 'shadow') {
    draft.value.mode = 'active'
  }
  void loadShadowGlobal()
}

/* ---- 入口 ---- */

const drawer = reactive<{ open: boolean; editing: Profile | null }>({ open: false, editing: null })

function openCreate(): void {
  drawer.editing = null
  drawer.open = true
}

function openEdit(p: Profile): void {
  drawer.editing = p
  drawer.open = true
}

function toggleProfile(id: string, enabled: boolean): void {
  const p = draft.value?.profiles.find((x) => x.id === id)
  if (p) p.enabled = enabled
}

function deleteProfile(id: string): void {
  const d = draft.value
  if (!d) return
  d.profiles = d.profiles.filter((p) => p.id !== id)
  // The focus falls to the remaining first entry (not the shadow default): the
  // list just shrank under the operator's cursor.
  if (focusId.value === id) focusId.value = d.profiles[0]?.id ?? ''
}

function onProfileSubmit(profile: Profile): void {
  const d = draft.value
  if (!d) return
  const index = d.profiles.findIndex((p) => p.id === profile.id)
  if (index >= 0) d.profiles[index] = profile
  else d.profiles.push(profile)
  focusId.value = profile.id
  drawer.open = false
  drawer.editing = null
}

/**
 * 一键切影子：直接切入局部影子。兜底列表可以留空——后端会按分组授权模型自动
 * 回退到基准档位池，因此不再强制先选兜底模型。
 */
function switchShadow(p: Profile): void {
  const d = draft.value
  if (!d) return
  focusId.value = p.id
  const target = d.profiles.find((x) => x.id === p.id)
  if (target) target.mode = 'shadow'
}

/**
 * 一键转正式：全局在影子观察时把本入口设为局部正式分流（局部放量）；
 * 全局已正式启用时清掉本入口的覆盖，恢复跟随全局。
 */
function switchActive(p: Profile): void {
  const d = draft.value
  if (!d) return
  focusId.value = p.id
  const target = d.profiles.find((x) => x.id === p.id)
  if (!target) return
  target.mode = d.mode === 'shadow' ? 'active' : ''
}

/** The shadow fallback card writes the focused entry's own ordered fallback list. */
function onShadowFallbacksUpdate(codes: string[]): void {
  const d = draft.value
  if (!d) return
  const target = d.profiles.find((x) => x.id === focusId.value)
  if (target) target.shadow_fallback_models = [...codes]
}

function resetProfileFollow(id: string): void {
  const target = draft.value?.profiles.find((x) => x.id === id)
  if (target) target.mode = ''
}

function onOverrideUpdate(tier: Tier, models: string[]): void {
  const target = draft.value?.profiles.find((x) => x.id === focusId.value)
  if (!target) return
  const next = { ...(target.tier_overrides ?? {}) }
  if (models.length) next[tier] = [...models]
  else delete next[tier]
  target.tier_overrides = next
}

function onOverrideClear(tier: Tier): void {
  const target = draft.value?.profiles.find((x) => x.id === focusId.value)
  if (!target || !target.tier_overrides) return
  const next = { ...target.tier_overrides }
  delete next[tier]
  target.tier_overrides = next
}

function onPoolsUpdate(pools: Partial<Record<Tier, string[]>>): void {
  if (draft.value) draft.value.tier_pools = pools
}

function onControlUpdate(config: AutoRouterConfig): void {
  draft.value = config
}

function onAdvancedUpdate(config: AutoRouterConfig): void {
  draft.value = config
}

function goModels(): void {
  void router.push('/platform/models')
}

/* ---- 未保存离开拦截 ---- */

const leaveOpen = ref(false)
let allowLeave = false
let pendingPath = ''

onBeforeRouteLeave((to) => {
  if (allowLeave || !dirty.value) return true
  pendingPath = to.fullPath
  leaveOpen.value = true
  return false
})

function stay(): void {
  leaveOpen.value = false
  pendingPath = ''
}

function leave(): void {
  leaveOpen.value = false
  const path = pendingPath
  pendingPath = ''
  if (!path) return
  allowLeave = true
  void router.push(path).finally(() => {
    allowLeave = false
  })
}

/** 刷新 / 关闭页：草稿还没保存时让浏览器先问一句。 */
function onBeforeUnload(e: BeforeUnloadEvent): void {
  if (!dirty.value) return
  e.preventDefault()
  e.returnValue = ''
}

/** The shadow badge stays current while the page is open (the instance keeps recording). */
const SHADOW_POLL_MS = 30000

onMounted(() => {
  window.addEventListener('beforeunload', onBeforeUnload)
  void loadShadowGlobal()
  if (typeof setInterval === 'function') shadowPoll = setInterval(() => void loadShadowGlobal(), SHADOW_POLL_MS)
})

onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', onBeforeUnload)
  if (shadowPoll) clearInterval(shadowPoll)
  shadowPoll = null
})
</script>
