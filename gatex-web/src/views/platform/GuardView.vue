<template>
  <!--
    安全防护 (platform administrator): a compact runtime strip on top, then four tabs that cover the
    whole loop — policy, rules, exemptions and the audit trail. Publishing history and the dry run
    used to be tabs of their own; they are drawers now, opened from the strip. The tab lives in the
    query string so a refresh keeps it.
  -->
  <Page data-test="guard-view">
    <section class="gx-card flex flex-wrap items-center justify-between gap-3 px-4 py-3" data-test="guard-status-bar">
      <!-- 左：状态徽标 + 分隔符 + 生效快照 + 规则总数 + 引擎详情 -->
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <GxStatusBadge :status="statusTone" :label="stateLabel" data-test="guard-runtime-state" />
        <span class="text-border" aria-hidden="true">|</span>
        <span class="text-caption text-fg-muted">
          {{ t('guard.runtime.snapshot') }}
          <span class="tabular-nums text-fg" data-test="guard-runtime-snapshot">{{ snapshotLabel }}</span>
        </span>
        <span class="text-border" aria-hidden="true">|</span>
        <span class="text-caption text-fg-muted">
          {{ t('guard.runtime.rulesTotal') }}
          <span class="tabular-nums text-fg" data-test="guard-runtime-rules">{{ runtime ? runtime.loaded_rules : '—' }}</span>
        </span>
        <GxButton variant="text" size="sm" data-test="guard-engine-detail-open" @click="engineOpen = true">
          {{ t('guard.runtime.engineDetail') }}
        </GxButton>
      </div>
      <!-- 右：未发布提示 + 演练测试 + 发布历史 + 发布生效 -->
      <div class="flex flex-wrap items-center gap-2">
        <span v-if="dirty" class="text-caption text-warning-700" :title="t('guard.runtime.unpublishedHint')" data-test="guard-unpublished">
          {{ t('guard.runtime.unpublished') }}
        </span>
        <GxButton size="sm" data-test="guard-dry-run-open" @click="dryRunOpen = true">{{ t('guard.runtime.dryRun') }}</GxButton>
        <GxButton size="sm" data-test="guard-snapshots-open" @click="snapshotsOpen = true">{{ t('guard.runtime.snapshots') }}</GxButton>
        <GxButton variant="primary" data-test="guard-publish-open" @click="openPublish">{{ t('guard.runtime.publish') }}</GxButton>
      </div>
    </section>

    <GxAlert v-if="runtime && !runtime.ready" type="warning" data-test="guard-runtime-not-ready">
      <span>{{ t('guard.runtime.notReadyHint') }}</span>
      <template v-if="runtime.last_error" #action>
        <span class="text-caption">{{ t('guard.runtime.lastError') }}: {{ runtime.last_error }}</span>
      </template>
    </GxAlert>
    <GxAlert v-if="auditWarning" type="warning" data-test="guard-audit-warning">
      <span>{{ t('guard.runtime.auditWarning') }}</span>
    </GxAlert>

    <nav class="flex flex-wrap gap-1 border-b border-border" data-test="guard-tabs">
      <button
        v-for="tab in TABS"
        :key="tab"
        type="button"
        class="px-3 py-2 text-body"
        :class="activeTab === tab ? 'border-b-2 border-brand-500 font-medium text-fg' : 'text-fg-muted'"
        :data-test="`guard-tab-${tab}`"
        @click="selectTab(tab)"
      >
        {{ t(`guard.tabs.${tab}`) }}
      </button>
    </nav>

    <GuardPolicyTab v-if="activeTab === 'policy'" @saved="loadRuntime" />
    <GuardRulesTab v-else-if="activeTab === 'rules'" @dirty="dirty = true" />
    <GuardComplianceTab v-else-if="activeTab === 'compliance'" />
    <GuardEventsTab v-else-if="activeTab === 'events'" />

    <GxModal :show="publishOpen" :title="t('guard.publish.title')" size="md" @close="closePublish">
      <div class="space-y-3">
        <p class="text-body text-fg-muted">{{ t('guard.publish.hint') }}</p>
        <GxTextArea
          v-model="publishNote"
          :label="t('guard.publish.note')"
          :placeholder="t('guard.publish.notePlaceholder')"
          :maxlength="MAX_SNAPSHOT_NOTE"
          :error="publishNoteError"
          data-test="guard-publish-note"
        />
        <p v-if="publishError" class="text-danger-600" data-test="guard-publish-error">{{ publishError }}</p>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <GxButton data-test="guard-publish-cancel" @click="closePublish">{{ t('guard.common.cancel') }}</GxButton>
          <GxButton variant="primary" :loading="publishing" :disabled="!!publishNoteError" data-test="guard-publish-confirm" @click="publish">
            {{ t('guard.publish.confirm') }}
          </GxButton>
        </div>
      </template>
    </GxModal>

    <GxModal :show="engineOpen" :title="t('guard.runtime.engineDetailTitle')" size="md" @close="engineOpen = false">
      <!-- GxModal 的根是 Teleport，组件上的 data-test 不会落到 DOM，所以挂在内层给测试用 -->
      <div class="space-y-3" data-test="guard-engine-detail">
        <p class="text-caption text-fg-muted">{{ t('guard.runtime.engineDetailHint') }}</p>
        <p v-if="!runtime" class="text-body text-fg-muted" data-test="guard-engine-detail-empty">{{ t('guard.runtime.notReady') }}</p>
        <dl v-else class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div v-for="item in engineMeta" :key="item.test" class="min-w-0">
            <dt class="text-caption text-fg-muted">{{ item.label }}</dt>
            <dd class="break-all text-body text-fg" :data-test="item.test">{{ item.value }}</dd>
          </div>
        </dl>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <GxButton data-test="guard-engine-detail-close" @click="engineOpen = false">{{ t('guard.common.close') }}</GxButton>
          <GxButton :loading="runtimeLoading" data-test="guard-engine-detail-refresh" @click="loadRuntime">{{ t('guard.runtime.refresh') }}</GxButton>
        </div>
      </template>
    </GxModal>

    <GxDrawer :show="dryRunOpen" :title="t('guard.runtime.dryRun')" size="xl" @close="dryRunOpen = false">
      <!-- 同上：抽屉根是 Teleport，data-test 挂在内层才查得到 -->
      <div data-test="guard-dry-run-drawer">
        <GuardDryRunTab />
      </div>
    </GxDrawer>

    <GxDrawer :show="snapshotsOpen" :title="t('guard.runtime.snapshots')" size="xl" @close="snapshotsOpen = false">
      <div data-test="guard-snapshots-drawer">
        <GuardSnapshotsTab @published="onPublished" />
      </div>
    </GxDrawer>
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { GxAlert, GxButton, GxDrawer, GxModal, GxStatusBadge, GxTextArea, useToast } from '@/components/base'
import { Page } from '@/components/house'
import { MAX_SNAPSHOT_NOTE, getRuntime, publishSnapshot, type GuardRuntimeStatus } from '@/api/guard'
import GuardPolicyTab from './guard/GuardPolicyTab.vue'
import GuardRulesTab from './guard/GuardRulesTab.vue'
import GuardSnapshotsTab from './guard/GuardSnapshotsTab.vue'
import GuardDryRunTab from './guard/GuardDryRunTab.vue'
import GuardComplianceTab from './guard/GuardComplianceTab.vue'
import GuardEventsTab from './guard/GuardEventsTab.vue'

const TABS = ['policy', 'rules', 'compliance', 'events'] as const
type Tab = (typeof TABS)[number]

/** 旧链接（快照发布 / 在线演练曾是独立 Tab）落到默认 Tab 并打开对应抽屉。 */
const LEGACY_TABS: Record<string, 'dryRun' | 'snapshots'> = { dryRun: 'dryRun', snapshots: 'snapshots' }

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToast()

const runtime = ref<GuardRuntimeStatus | null>(null)
const runtimeLoading = ref(false)

const engineOpen = ref(false)
const dryRunOpen = ref(false)
const snapshotsOpen = ref(false)

/** 本会话内有过成功的规则草稿写操作且尚未发布。策略保存立即生效，不算草稿。 */
const dirty = ref(false)

const activeTab = computed<Tab>(() => {
  const raw = String(route.query.tab ?? '')
  return (TABS as readonly string[]).includes(raw) ? (raw as Tab) : 'policy'
})

/** replace, not push: switching tabs must not fill the browser history. */
function selectTab(tab: Tab) {
  void router.replace({ query: { ...route.query, tab } })
}

const statusTone = computed(() => {
  const r = runtime.value
  if (!r || !r.ready) return 'danger'
  return r.enabled ? 'success' : 'warning'
})

const stateLabel = computed(() => {
  if (!runtime.value) return t('guard.runtime.notReady')
  if (!runtime.value.ready) return t('guard.runtime.notReady')
  return runtime.value.enabled ? t('guard.runtime.ready') : t('guard.runtime.readyDisabled')
})

const snapshotLabel = computed(() => {
  const r = runtime.value
  return r && r.snapshot_version > 0 ? `v${r.snapshot_version}` : t('guard.runtime.snapshotNone')
})

/** 底层引擎指标：只在「引擎详情」弹窗里展示，排查加载与审计队列问题用。 */
const engineMeta = computed(() => {
  const r = runtime.value
  if (!r) return []
  return [
    { test: 'guard-engine-ac-nodes', label: t('guard.runtime.acNodes'), value: String(r.ac_nodes) },
    { test: 'guard-engine-build-ms', label: t('guard.runtime.buildMS'), value: `${r.last_build_ms} ms` },
    { test: 'guard-engine-policy', label: t('guard.runtime.policyVersion'), value: `v${r.policy_version}` },
    {
      test: 'guard-engine-fail-mode',
      label: t('guard.runtime.failMode'),
      value: r.fail_mode === 'fail_closed' ? t('guard.runtime.failClosed') : t('guard.runtime.failOpen')
    },
    { test: 'guard-engine-audit-inflight', label: t('guard.runtime.auditInFlightLabel'), value: String(r.audit_queue_len) },
    { test: 'guard-engine-audit-dropped', label: t('guard.runtime.auditDroppedLabel'), value: String(r.audit_dropped_total) },
    { test: 'guard-engine-audit-errors', label: t('guard.runtime.auditErrorsLabel'), value: String(r.audit_errors_total) },
    {
      test: 'guard-engine-cache-hits',
      label: t('guard.runtime.cacheHits'),
      value: `${r.cache_l1_hits} / ${r.cache_l2_hits} / ${r.cache_misses}`
    }
  ]
})

const auditWarning = computed(() => {
  const r = runtime.value
  return !!r && (r.audit_dropped_total > 0 || r.audit_errors_total > 0)
})

async function loadRuntime() {
  runtimeLoading.value = true
  try {
    runtime.value = await getRuntime()
  } catch {
    // The strip is informational: a failed refresh keeps the last reading.
  } finally {
    runtimeLoading.value = false
  }
}

const publishOpen = ref(false)
const publishNote = ref('')
const publishing = ref(false)
const publishError = ref('')

const publishNoteError = computed(() =>
  publishNote.value.length > MAX_SNAPSHOT_NOTE ? t('guard.publish.noteTooLong', { max: MAX_SNAPSHOT_NOTE }) : ''
)

function openPublish() {
  publishNote.value = ''
  publishError.value = ''
  publishOpen.value = true
}

function closePublish() {
  publishOpen.value = false
}

async function publish() {
  if (publishNoteError.value) return
  publishing.value = true
  publishError.value = ''
  try {
    const snap = await publishSnapshot(publishNote.value)
    toast.success(t('guard.publish.success', { version: snap.version }))
    publishOpen.value = false
    dirty.value = false
    await loadRuntime()
  } catch (e) {
    publishError.value = t('guard.publish.failed', { message: (e as Error).message })
  } finally {
    publishing.value = false
  }
}

/** 抽屉里发布成功：草稿已生效，运行态也要跟着刷新。 */
async function onPublished() {
  dirty.value = false
  await loadRuntime()
}

onMounted(() => {
  const legacy = LEGACY_TABS[String(route.query.tab ?? '')]
  if (legacy) {
    if (legacy === 'dryRun') dryRunOpen.value = true
    else snapshotsOpen.value = true
    void router.replace({ query: { ...route.query, tab: 'policy' } })
  }
  void loadRuntime()
})
</script>
