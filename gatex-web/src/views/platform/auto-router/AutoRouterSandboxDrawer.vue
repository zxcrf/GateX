<template>
  <GxDrawer :show="show" :title="t('autoRouter.sandbox.title')" :width="960" :close-on-click-outside="false" @close="emit('close')">
    <p class="mb-4 text-caption text-fg-muted">{{ t('autoRouter.sandbox.subtitle') }}</p>

    <div role="tablist" class="gx-tabs mb-4" data-test="ar-sandbox-tabs" @keydown="onKeydown">
      <button
        v-for="tab in tabs"
        :id="`ar-sandbox-tab-${tab.key}`"
        :key="tab.key"
        type="button"
        role="tab"
        :aria-selected="active === tab.key"
        :aria-controls="`ar-sandbox-panel-${tab.key}`"
        :tabindex="active === tab.key ? 0 : -1"
        :class="['gx-tab transition-colors', active === tab.key && 'is-selected']"
        :data-test="`ar-sandbox-tab-${tab.key}`"
        @click="select(tab.key)"
      >
        {{ tab.label }}
        <span v-if="tab.key === 'dry-run' && draftUsed" class="ml-1 text-caption text-brand-600">· {{ t('autoRouter.sandbox.dryRun.useDraft') }}</span>
      </button>
    </div>

    <div
      :id="`ar-sandbox-panel-${active}`"
      role="tabpanel"
      :aria-labelledby="`ar-sandbox-tab-${active}`"
      data-test="ar-sandbox-panel"
    >
      <!-- Both tabs stay mounted so a running simulation and the matrix survive a switch. -->
      <SandboxDryRunTab
        v-show="active === 'dry-run'"
        :config="config"
        :server-mode="serverMode"
        :catalog="catalog"
        :dirty="dirty"
        :open="show"
        @draft-changed="draftUsed = $event"
        @selection="emit('selection', $event)"
      />
      <SandboxDiagnoseTab
        v-show="active === 'diagnose'"
        :config="config"
        :catalog="catalog"
        :dirty="dirty"
        :open="show"
      />
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AutoRouterConfig, CatalogModel, Mode } from '@/api/autoRouter'
import { GxDrawer } from '@/components/base'
import SandboxDiagnoseTab from './SandboxDiagnoseTab.vue'
import SandboxDryRunTab from './SandboxDryRunTab.vue'

/**
 * 测试路由：左 Tab 是与网关同一条路由与候选评估的确定性试跑，
 * 右 Tab 是 12 个典型场景 × 3 种协议的确定性诊断矩阵。
 * 两个 Tab 都保持挂载（切走再切回不丢结果、不重挂表单）。
 */
defineProps<{
  show: boolean
  /** The page's unsaved draft: both tabs may preview it. */
  config: AutoRouterConfig
  serverMode: Mode
  /** The published catalog, forwarded to the dry-run and diagnose hints. */
  catalog: CatalogModel[]
  /** The page has unsaved edits: the tests default to simulating the draft. */
  dirty: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'selection', sel: { group_id?: number; model?: string }): void
}>()

const { t } = useI18n()

type TabKey = 'dry-run' | 'diagnose'
const tabs = computed<Array<{ key: TabKey; label: string }>>(() => [
  { key: 'diagnose', label: t('autoRouter.sandbox.tabDiagnose') },
  { key: 'dry-run', label: t('autoRouter.sandbox.tabDryRun') }
])

const active = ref<TabKey>('diagnose')
const draftUsed = ref(false)

function select(key: TabKey): void {
  active.value = key
}

/** Left/right arrows move between the two tabs (WAI-ARIA tabs pattern). */
function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  e.preventDefault()
  active.value = active.value === 'dry-run' ? 'diagnose' : 'dry-run'
  document.getElementById(`ar-sandbox-tab-${active.value}`)?.focus()
}
</script>
