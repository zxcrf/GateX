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
          :source="server.source"
          :version="server.version"
          :classifier="server.classifier_health"
          :sandbox="server.sandbox_agent"
          :dirty="dirty"
          :saving="saving"
          :reloading="state.loading.value"
          :conflict="conflict"
          :invalid="!globalValid"
          @save="save"
          @reload="reload"
          @open-sandbox="sandboxOpen = true"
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

        <AutoRouterGlobalPanel
          :config="draft"
          :catalog="catalogModels"
          @update:config="onGlobalUpdate"
          @update:valid="globalValid = $event"
        />

        <AutoRouterProfiles
          :profiles="draft.profiles"
          :max-profiles="maxProfiles"
          @create="openCreate"
          @edit="openEdit"
          @toggle="toggleProfile"
          @delete="deleteProfile"
        />

        <TierPoolsPanel :pools="draft.tier_pools" :catalog="catalogModels" @update:pools="onPoolsUpdate" />
      </template>
    </template>

    <AutoRouterSandboxDrawer
      :show="sandboxOpen"
      :config="draft ?? emptyConfig"
      :server-mode="server?.config.mode ?? 'off'"
      :sandbox="server?.sandbox_agent ?? { enabled: false, reason: 'disabled' }"
      :context="sandboxContext"
      @close="sandboxOpen = false"
      @selection="sandboxSelection = $event"
    />

    <ProfileDrawer
      :show="drawer.open"
      :editing="drawer.editing"
      :profiles="draft?.profiles ?? []"
      :global-bias="draft?.bias ?? 'balanced'"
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
  getAutoRouterConfig,
  listAutoRouterCatalogModels,
  parseWarning,
  putAutoRouterConfig,
  type AutoRouterConfig,
  type Profile,
  type Tier
} from '@/api/autoRouter'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxEmptyState, GxModal, GxSkeleton, useToast } from '@/components/base'
import { Page } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import AutoRouterGlobalPanel from './auto-router/AutoRouterGlobalPanel.vue'
import AutoRouterSandboxDrawer from './auto-router/AutoRouterSandboxDrawer.vue'
import AutoRouterProfiles from './auto-router/AutoRouterProfiles.vue'
import AutoRouterStatusBar from './auto-router/AutoRouterStatusBar.vue'
import ProfileDrawer from './auto-router/ProfileDrawer.vue'
import TierPoolsPanel from './auto-router/TierPoolsPanel.vue'

/**
 * 智能路由（平台管理员）：auto / auto:<策略> 的分档规则与三档候选池。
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
/** The global panel's numeric/shadow validation; an invalid draft cannot be saved. */
const globalValid = ref(true)
const sandboxOpen = ref(false)
const sandboxSelection = ref<{ group_id?: number; model?: string }>({})

const initialLoading = computed(
  () => (!state.data.value && state.loading.value) || (!catalog.data.value && catalog.loading.value)
)
const catalogEmpty = computed(
  () => !catalog.loading.value && !catalog.error.value && catalogModels.value.length === 0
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

function cloneConfig(c: AutoRouterConfig): AutoRouterConfig {
  return {
    ...c,
    tier_pools: {
      eco: [...(c.tier_pools.eco ?? [])],
      balanced: [...(c.tier_pools.balanced ?? [])],
      quality: [...(c.tier_pools.quality ?? [])]
    },
    profiles: c.profiles.map((p) => ({ ...p, tier_overrides: pruneOverrides(p.tier_overrides) }))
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
  tier_pools: {
    eco: c.tier_pools.eco ?? [],
    balanced: c.tier_pools.balanced ?? [],
    quality: c.tier_pools.quality ?? []
  },
  profiles: c.profiles.map((p) => ({ ...p, tier_overrides: pruneOverrides(p.tier_overrides) }))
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

const warningItems = computed(() => {
  const out: string[] = []
  for (const w of server.value?.warnings ?? []) {
    const { code, arg } = parseWarning(w)
    // db_config_corrupt 与 force_off_active 各有自己的告警条，不在这里重复。
    if (code === 'db_config_corrupt' || code === 'force_off_active') continue
    const key = `autoRouter.alert.warning.${code}`
    if (!te(key)) {
      out.push(t('autoRouter.alert.warning.unknown', { warning: w }))
      continue
    }
    const tierKey = `autoRouter.layer2.tier.${arg}`
    out.push(t(key, { tier: te(tierKey) ? t(tierKey) : arg }))
  }
  return out
})

/** A compact summary for the assistant: counts and the current mode, never the whole draft. */
const sandboxContext = computed<Record<string, unknown>>(() => {
  const d = draft.value
  if (!d) return { page: 'auto-router' }
  return {
    page: 'auto-router',
    mode: d.mode,
    profiles: d.profiles.length,
    tier_pools: {
      eco: d.tier_pools.eco?.length ?? 0,
      balanced: d.tier_pools.balanced?.length ?? 0,
      quality: d.tier_pools.quality?.length ?? 0
    },
    ...(sandboxSelection.value.group_id ? { group_id: sandboxSelection.value.group_id } : {}),
    ...(sandboxSelection.value.model ? { model: sandboxSelection.value.model } : {})
  }
})

const emptyConfig: AutoRouterConfig = {
  mode: 'off',
  shadow_fallback_model: null,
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
  if (!s || !d || saving.value || !globalValid.value) return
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
  } catch (e) {
    if (errorKey(e) === 'GATEX_CONFIG_VERSION_CONFLICT') conflict.value = true
    else toast.error(errorMessage(e))
  } finally {
    saving.value = false
  }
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
}

/* ---- 策略 ---- */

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
  if (d) d.profiles = d.profiles.filter((p) => p.id !== id)
}

function onProfileSubmit(profile: Profile): void {
  const d = draft.value
  if (!d) return
  const index = d.profiles.findIndex((p) => p.id === profile.id)
  if (index >= 0) d.profiles[index] = profile
  else d.profiles.push(profile)
  drawer.open = false
  drawer.editing = null
}

function onPoolsUpdate(pools: Partial<Record<Tier, string[]>>): void {
  if (draft.value) draft.value.tier_pools = pools
}

function onGlobalUpdate(config: AutoRouterConfig): void {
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

onMounted(() => window.addEventListener('beforeunload', onBeforeUnload))
onBeforeUnmount(() => window.removeEventListener('beforeunload', onBeforeUnload))
</script>
