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
      <!-- Both tabs stay mounted so a running simulation and the widget survive a switch. -->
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
      <SandboxAgentTab
        v-show="active === 'agent'"
        :enabled="sandbox.enabled"
        :reason="sandbox.reason"
        :context="context"
      />
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AutoRouterConfig, CatalogModel, Mode, SandboxAgentStatus } from '@/api/autoRouter'
import { GxDrawer } from '@/components/base'
import SandboxAgentTab from './SandboxAgentTab.vue'
import SandboxDryRunTab from './SandboxDryRunTab.vue'

/**
 * 试跑沙箱：左 Tab 是与网关同一条路由与候选评估的确定性试跑，右 Tab 是只读的 AI 调优助手。
 * 两个 Tab 都保持挂载（切走再切回不丢结果、不重挂 widget）。
 */
defineProps<{
  show: boolean
  /** The page's unsaved draft: the dry-run may preview it, the assistant only sees a summary. */
  config: AutoRouterConfig
  serverMode: Mode
  /** The published catalog, forwarded to the dry-run warning hints. */
  catalog: CatalogModel[]
  /** The page has unsaved edits: the dry-run defaults to simulating the draft. */
  dirty: boolean
  sandbox: SandboxAgentStatus
  /** A small summary for the assistant, never the whole draft. */
  context: Record<string, unknown>
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'selection', sel: { group_id?: number; model?: string }): void
}>()

const { t } = useI18n()

type TabKey = 'dry-run' | 'agent'
const tabs = computed<Array<{ key: TabKey; label: string }>>(() => [
  { key: 'dry-run', label: t('autoRouter.sandbox.tabDryRun') },
  { key: 'agent', label: t('autoRouter.sandbox.tabAgent') }
])

const active = ref<TabKey>('dry-run')
const draftUsed = ref(false)

function select(key: TabKey): void {
  active.value = key
}

/** Left/right arrows move between the two tabs (WAI-ARIA tabs pattern). */
function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  e.preventDefault()
  active.value = active.value === 'dry-run' ? 'agent' : 'dry-run'
  document.getElementById(`ar-sandbox-tab-${active.value}`)?.focus()
}
</script>
