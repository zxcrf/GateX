<template>
  <Page>
    <!-- Top action bar with compact QoS switch & panorama entry -->
    <PageHeader>
      <template #scope>
        <div class="flex flex-wrap items-center gap-2" data-test="qos-mode-control">
          <span class="text-body font-medium text-fg">{{ t('qos.modeBar.label') }}</span>
          <GxToggle
            :model-value="isQueueEnabled"
            :disabled="savingMode"
            :aria-label="t('qos.modeBar.label')"
            data-test="qos-mode-toggle"
            @update:model-value="requestToggleMode"
          />
          <GxTag :tone="modeTagTone" data-test="qos-mode-tag">{{ modeTagLabel }}</GxTag>
        </div>
      </template>
      <template #actions>
        <GxButton size="md" data-test="qos-open-guide" @click="guideOpen = true">
          <template #icon><GxIcon name="question" size="14px" /></template>
          {{ t('qos.openGuide') }}
        </GxButton>
        <button
          type="button"
          class="gx-btn gx-btn-md qos-topo-btn text-brand-600"
          data-test="qos-open-panorama"
          @click="openPanorama(null)"
        >
          <span class="gx-btn-icon inline-flex"><GxIcon name="serverNode" /></span>
          <span>{{ t('qos.actions.panorama') }}</span>
        </button>
        <div class="qos-refresh-pill" data-test="qos-refresh-group">
          <button
            type="button"
            :aria-pressed="autoRefresh"
            :aria-label="t('qos.panorama.autoRefresh')"
            :title="t('qos.panorama.autoRefreshToggleHint')"
            :class="['qos-refresh-toggle', autoRefresh && 'is-active']"
            data-test="qos-auto-refresh"
            @click="autoRefresh = !autoRefresh"
          >
            <span :class="['h-1.5 w-1.5 shrink-0 rounded-full', autoRefresh ? 'bg-success-500' : 'bg-ink-300']" aria-hidden="true" />
            <span>{{ autoRefresh ? t('qos.panorama.autoRefreshOn') : t('qos.panorama.autoRefreshPaused') }}</span>
            <span
              v-if="updatedAt"
              class="text-caption tabular-nums text-fg-muted max-sm:hidden"
              data-test="qos-updated-at"
            >
              · {{ updatedAt }}
            </span>
          </button>
          <span class="my-1 mx-0.5 w-px bg-border" aria-hidden="true" />
          <button
            type="button"
            :disabled="manualRefreshing"
            :title="t('qos.actions.refresh')"
            :aria-label="t('qos.actions.refresh')"
            class="qos-refresh-btn"
            data-test="qos-refresh-metrics"
            @click="manualReload"
          >
            <GxSpinner v-if="manualRefreshing" size="sm" color="current" />
            <GxIcon v-else name="refresh" size="14px" />
          </button>
        </div>
      </template>
    </PageHeader>

    <!-- Status banner shown only when global QoS is disabled or in legacy shadow mode -->
    <GxAlert v-if="currentMode === 'off'" type="info" data-test="qos-disabled-banner">
      {{ t('qos.modeBar.disabledBanner') }}
    </GxAlert>
    <GxAlert v-else-if="currentMode === 'shadow'" type="warning" data-test="qos-legacy-shadow-banner">
      {{ t('qos.modeBar.legacyShadowBanner') }}
    </GxAlert>

    <!-- Summary KPI cards -->
    <div class="grid grid-cols-2 gap-3 sm:grid-cols-4" data-test="qos-summary-cards">
      <MetricCard
        :title="t('qos.summary.capacityOccupancy')"
        :value="capacityValue"
        :sub="capacitySub"
        icon="lightning"
      />
      <MetricCard
        :title="t('qos.summary.waitingNow')"
        :value="String(totalWaiting)"
        :sub="t('qos.summary.waitingSub', { n: enabledQueueCount })"
        icon="clock"
      />
      <MetricCard
        :title="t('qos.summary.queuedOverflow')"
        :value="`${queueTotals.enqueued} / ${queueTotals.overflow}`"
        :sub="t(isNodeLocalStats ? 'qos.summary.queuedOverflowSubLocal' : 'qos.summary.queuedOverflowSub')"
        icon="cluster"
      />
      <MetricCard
        :title="t(isNodeLocalStats ? 'qos.summary.blockedTotalLocal' : 'qos.summary.blockedTotal')"
        :value="String(queueTotals.rejected)"
        :sub="
          t('qos.summary.blockedSub', {
            timeout: queueTotals.timeoutRejected,
            queueFull: queueTotals.queueFull,
            busy: queueTotals.busyRejected,
            noCap: queueTotals.noCapacityRejected
          })
        "
        icon="warning"
      />
    </div>

    <!-- On-demand hotspot banner (only appears when any model >= 80% load or waiting) -->
    <GxAlert v-if="hotModels.length > 0" type="warning" data-test="qos-hotspot-banner">
      <span>{{ t('qos.hotspot.prefix') }}{{ hotModels.slice(0, 3).map(formatHotModel).join('、') }}</span>
      <template #action>
        <GxButton size="sm" data-test="qos-hotspot-open" @click="openPanorama(hotModels[0].model_id)">
          {{ t('qos.hotspot.viewAll') }}
        </GxButton>
      </template>
    </GxAlert>

    <!-- Navigation tabs + contextual primary action -->
    <div class="flex flex-wrap items-end justify-between gap-3 border-b border-border">
      <div role="tablist" class="gx-tabs !border-b-0" :aria-label="t('nav.qosQueues')" data-test="qos-tabs">
        <button
          v-for="tab in tabOptions"
          :key="tab.value"
          type="button"
          role="tab"
          :aria-selected="activeTab === tab.value"
          :data-value="tab.value"
          :class="['gx-tab inline-flex items-center gap-1.5 transition-colors', activeTab === tab.value && 'is-selected']"
          @click="activeTab = tab.value"
        >
          <span>{{ tab.label }}</span>
          <span class="text-caption tabular-nums text-fg-muted">({{ tab.count }})</span>
        </button>
      </div>
      <GxButton v-if="activeTab === 'queues'" variant="primary" class="mb-2" data-test="qos-create-queue" @click="openQueueForm(null)">
        <template #icon><GxIcon name="plus" /></template>
        {{ t('qos.createQueue') }}
      </GxButton>
      <GxButton v-else variant="primary" class="mb-2" data-test="tpl-create" @click="openTemplateCreate">
        <template #icon><GxIcon name="plus" /></template>
        {{ t('qos.createTemplate') }}
      </GxButton>
    </div>

    <!-- Tab 1: Scenario Queues -->
    <template v-if="activeTab === 'queues'">
      <!-- 100% minimum concurrency allocation balance bar -->
      <section class="gx-card space-y-2.5 p-4" data-test="qos-balance-bar">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-body font-medium text-fg">{{ t('qos.balance.title') }}</span>
            <span class="text-caption tabular-nums text-fg-muted">{{ t('qos.balance.allocated', { n: allocatedNonDefaultPct, def: defaultQueuePct, defaultName: defaultQueueName }) }}</span>
          </div>
          <RouterLink to="/platform/models" class="gx-link text-caption">{{ t('qos.balance.modelLink') }}</RouterLink>
        </div>
        <div class="flex h-3 w-full overflow-hidden rounded-full bg-surface-2">
          <div
            v-for="seg in balanceSegments"
            :key="seg.id"
            :class="seg.color"
            :style="{ width: `${seg.pct}%` }"
            :title="`${seg.name}: ${seg.pct}%`"
          />
        </div>
        <div class="flex flex-wrap gap-x-4 gap-y-1 text-caption text-fg-muted">
          <span v-for="seg in balanceSegments" :key="seg.id" class="inline-flex items-center gap-1.5">
            <span class="inline-block h-2 w-2 rounded-full" :class="seg.color" />
            <span>{{ seg.name }} {{ seg.pct }}%</span>
            <span v-if="seg.isDefault" class="text-tertiary">({{ t('qos.balance.defaultTag') }})</span>
          </span>
        </div>
      </section>

      <div v-if="groupTagOptions.length > 1" class="flex items-center gap-2" data-test="qos-group-tag-filter-wrap">
        <label for="qos-group-tag-filter" class="gx-form-label !mb-0 shrink-0">{{ t('qos.groupTagLabel') }}</label>
        <div class="w-48">
          <GxSelect
            id="qos-group-tag-filter"
            v-model="selectedGroupTag"
            :options="groupTagOptions"
            :searchable="false"
            data-test="qos-group-tag-filter"
          />
        </div>
      </div>

      <RowActionsProvider>
        <div class="overflow-hidden rounded-lg border border-border bg-surface" :aria-busy="queues.loading.value" data-test="qos-queues-table">
          <GxDataTable
            :columns="columns"
            :data="filteredQueueRows"
            :loading="queues.loading.value && queueRows.length === 0"
            row-key="id"
            dense
            :row-class="(row) => (!row.enabled ? 'opacity-60' : undefined)"
          >
            <template #cell-queue="{ row }">
              <div class="flex max-w-[240px] min-w-0 flex-wrap items-center gap-1.5">
                <GxTooltip v-if="row.description" width-class="w-64" class="!ml-0 min-w-0">
                  <template #trigger>
                    <button type="button" class="cursor-help truncate font-medium text-fg underline decoration-ink-300 decoration-dotted underline-offset-4 hover:text-brand-600" data-test="qos-open" @click="openQueueForm(row as QoSQueue)">{{ row.name }}</button>
                  </template>
                  {{ row.description }}
                </GxTooltip>
                <button v-else type="button" class="truncate font-medium text-fg hover:text-brand-600" data-test="qos-open" @click="openQueueForm(row as QoSQueue)">{{ row.name }}</button>
                <GxTag v-if="row.is_default" tone="brand" data-test="qos-default-tag">{{ t('qos.defaultTag') }}</GxTag>
                <GxTag v-if="!row.enabled" tone="neutral" data-test="qos-row-disabled-tag">{{ t('qos.disabledNoQuotaTag') }}</GxTag>
                <GxTag v-if="row.group_tag" tone="neutral" data-test="qos-row-group-tag">{{ row.group_tag }}</GxTag>
              </div>
              <span class="block max-w-[180px] truncate font-mono text-caption text-fg-muted" data-test="qos-row-code">{{ row.code }}</span>
            </template>

            <template #cell-tierBilling="{ row }">
              <div class="flex flex-wrap items-center gap-1.5">
                <GxTag tone="brand" data-test="qos-row-priority">{{ t('qos.priorityLabel', { n: row.priority }) }}</GxTag>
                <GxTag :tone="BILLING_TONES[billingTierOf(row.billing_multiplier)]" class="whitespace-nowrap tabular-nums" data-test="qos-row-billing">
                  {{ formatBillingMultiplier(row.billing_multiplier ?? QOS_DEFAULT_BILLING_MULTIPLIER) }} {{ t(`qos.billingTier.${billingTierOf(row.billing_multiplier)}`) }}
                </GxTag>
              </div>
            </template>

            <template #cell-quota="{ row }">
              <div class="space-y-0.5" data-test="qos-row-quota">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="tabular-nums font-medium text-fg">{{ row.min_pct }}% ~ {{ row.max_pct }}%</span>
                  <GxTag :tone="row.hard_reserve ? 'warning' : 'neutral'">{{ t(row.hard_reserve ? 'qos.hardReserveTag' : 'qos.softQuotaTag') }}</GxTag>
                </div>
                <span v-if="row.per_key_max > 0" class="block text-caption tabular-nums text-fg-muted">{{ t('qos.perKeyCap', { n: row.per_key_max }) }}</span>
                <span v-if="(row.per_user_max ?? 0) > 0" class="block text-caption tabular-nums text-fg-muted" data-test="qos-row-per-user">{{ t('qos.perUserCap', { n: row.per_user_max }) }}</span>
              </div>
            </template>

            <template #cell-live="{ row }">
              <div class="flex flex-wrap items-center gap-1.5" data-test="qos-row-live">
                <GxTooltip v-if="modelBreakdownOf(row.id).items.length > 0" width-class="w-72" class="!ml-0">
                  <template #trigger>
                    <span class="cursor-help font-medium tabular-nums text-fg underline decoration-ink-300 decoration-dotted underline-offset-4">
                      {{ t('qos.liveInflight', { n: liveOf(row.id).inflight }) }}
                    </span>
                  </template>
                  <div class="space-y-1 text-caption text-white">
                    <div class="font-medium text-white/90">{{ t('qos.liveBreakdownTitle') }}</div>
                    <div
                      v-for="item in modelBreakdownOf(row.id).items"
                      :key="item.modelCode"
                      class="flex items-center justify-between gap-3 tabular-nums"
                    >
                      <span class="truncate font-mono text-white/90">{{ item.modelCode }}</span>
                      <span class="shrink-0 text-white">
                        {{
                          item.passthrough
                            ? t('qos.liveBreakdownUnlimited', { inflight: item.inflight })
                            : t('qos.liveBreakdownSlots', { inflight: item.inflight, min: item.minSlots, max: item.maxSlots })
                        }}{{ item.waiting > 0 ? ` · ${t('qos.waitingBadge', { n: item.waiting })}` : '' }}
                      </span>
                    </div>
                    <div v-if="modelBreakdownOf(row.id).hiddenCount > 0" class="text-white/70">
                      {{ t('qos.liveBreakdownMore', { n: modelBreakdownOf(row.id).hiddenCount }) }}
                    </div>
                  </div>
                </GxTooltip>
                <span v-else class="font-medium tabular-nums text-fg">{{ t('qos.liveInflight', { n: liveOf(row.id).inflight }) }}</span>
                <GxTag v-if="liveOf(row.id).waiting > 0" tone="warning">{{ t('qos.waitingBadge', { n: liveOf(row.id).waiting }) }}</GxTag>
                <span v-else class="text-caption tabular-nums text-fg-muted">{{ t('qos.liveWaitingZero') }}</span>
              </div>
            </template>

            <template #cell-waitOverflow="{ row }">
              <div class="space-y-0.5">
                <span v-if="row.overflow_mode === 'fail_fast'" class="block text-caption text-fg-muted">{{ t('qos.failFastNoQueue') }}</span>
                <div v-else class="flex flex-wrap items-center gap-1.5">
                  <span class="tabular-nums text-fg">{{ t('qos.waitSecondsUnit', { n: row.max_wait_seconds }) }}</span>
                  <span class="text-caption tabular-nums text-fg-muted">{{ waitDepthLabel(row as QoSQueue) }}</span>
                </div>
                <GxTag tone="neutral">{{ t(`qos.overflow.${row.overflow_mode}`) }}</GxTag>
              </div>
            </template>

            <template #cell-policy="{ row }">
              <span class="block max-w-[160px] truncate text-fg" :title="policyLabel(row as QoSQueue)">{{ policyLabel(row as QoSQueue) }}</span>
            </template>

            <template #cell-keys="{ row }">
              <div class="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
                <button
                  type="button"
                  class="gx-link whitespace-nowrap tabular-nums text-caption font-medium"
                  :title="row.is_default ? t('qos.boundDefaultTip') : undefined"
                  data-test="qos-row-keys"
                  @click="openKeysDrawer(row as QoSQueue, 'keys')"
                >
                  {{ t('qos.boundKeysChip', { n: row.bound_key_count }) }}
                </button>
                <span class="text-tertiary" aria-hidden="true">·</span>
                <button
                  type="button"
                  class="gx-link whitespace-nowrap tabular-nums text-caption font-medium"
                  :title="row.is_default ? t('qos.boundDefaultTip') : undefined"
                  data-test="qos-row-users"
                  @click="openKeysDrawer(row as QoSQueue, 'users')"
                >
                  {{ t('qos.boundUsersChip', { n: row.bound_user_count ?? 0 }) }}
                </button>
              </div>
            </template>

            <template #cell-enabled="{ row }">
              <GxToggle
                :model-value="row.enabled"
                :disabled="row.is_default || busyIds.has(row.id)"
                :title="row.is_default ? t('qos.disableBlockedDefault') : undefined"
                :aria-label="t('qos.statusOf', { name: row.name })"
                data-test="qos-enabled"
                @update:model-value="(v) => requestToggleEnabled(row as QoSQueue, v)"
              />
            </template>

            <template #cell-actions="{ row }">
              <div class="flex items-center gap-0.5 whitespace-nowrap">
                <GxButton size="sm" variant="text" data-test="qos-action-edit" @click="openQueueForm(row as QoSQueue)">
                  {{ t('qos.edit') }}
                </GxButton>
                <GxButton size="sm" variant="text" data-test="qos-action-bind" @click="openKeysDrawer(row as QoSQueue, 'keys')">
                  {{ t('qos.bindKeys') }}
                </GxButton>
                <GxDropdown align="right" :min-width="120">
                  <template #trigger="{ triggerAttrs }">
                    <button
                      type="button"
                      class="inline-flex h-7 w-7 items-center justify-center rounded-md text-fg-muted hover:bg-surface-2 hover:text-fg"
                      :aria-label="t('qos.col.actions')"
                      data-test="row-more"
                      v-bind="triggerAttrs"
                    >
                      <GxIcon name="moreHorizontal" size="15px" />
                    </button>
                  </template>
                  <GxDropdownItem
                    danger
                    :disabled="row.is_default"
                    :title="row.is_default ? t('qos.deleteBlockedDefault') : undefined"
                    data-test="qos-action-delete"
                    @click="askingDelete = row as QoSQueue"
                  >
                    <GxIcon name="trash" size="14px" class="mr-1.5" />
                    {{ t('qos.delete') }}
                  </GxDropdownItem>
                </GxDropdown>
              </div>
            </template>

            <template #empty>
              <TableEmpty :error="queues.error.value" :title="t('qos.emptyQueues')" @retry="queues.reload" />
            </template>
          </GxDataTable>
        </div>
      </RowActionsProvider>
    </template>

    <!-- Tab 2: Preset Templates & Rules Guide -->
    <QoSTemplatesPanel
      v-else
      ref="tplPanel"
      :templates="templates.data.value ?? []"
      :policies="policies.data.value ?? []"
      :default-queue-name="defaultQueueName"
      :loading="templates.loading.value"
      :error="templates.error.value"
      @reload="onTemplatesReload"
    />

    <QoSQueueDrawer
      :show="queueDrawer.open"
      :editing="queueDrawer.target"
      :queues="queueRows"
      :templates="templates.data.value ?? []"
      :policies="policies.data.value ?? []"
      :models="modelList"
      :catalog-models="supply.data.value?.catalogModels ?? []"
      @close="queueDrawer.open = false"
      @saved="onQueueSaved"
      @saved-and-bind="onQueueSavedAndBind"
    />

    <QoSQueueKeysDrawer
      :show="keysDrawer.open"
      :queue="activeKeysDrawerQueue"
      :initial-tab="keysDrawer.tab"
      :default-queue-name="defaultQueueName"
      @close="keysDrawer.open = false"
      @changed="onKeysChanged"
    />

    <QoSGuideModal :show="guideOpen" @close="guideOpen = false" />

    <GxConfirmDialog
      :show="pendingDisable !== null"
      :title="t('qos.disableQueueTitle')"
      :message="pendingDisable ? t('qos.disableQueueMessage', { name: pendingDisable.name, min: pendingDisable.min_pct, defaultName: defaultQueueName }) : ''"
      data-test="qos-disable-confirm"
      @confirm="confirmDisableQueue"
      @cancel="pendingDisable = null"
    />

    <GxConfirmDialog
      :show="askingDelete !== null"
      :title="t('qos.deleteQueueTitle')"
      :message="askingDelete ? t('qos.deleteQueueMessage', { name: askingDelete.name, defaultName: defaultQueueName }) : ''"
      danger
      data-test="qos-delete-confirm"
      @confirm="confirmDeleteQueue"
      @cancel="askingDelete = null"
    />

    <GxConfirmDialog
      :show="pendingMode !== null"
      :title="pendingMode === 'enforce' ? t('qos.modeBar.enableTitle') : t('qos.modeBar.disableTitle')"
      :message="pendingMode === 'enforce' ? t('qos.modeBar.enableMsg') : pendingMode === 'off' ? t('qos.modeBar.disableMsg') : ''"
      data-test="qos-mode-confirm"
      @confirm="confirmModeChange"
      @cancel="pendingMode = null"
    />
  </Page>
</template>

<script setup lang="ts">
import axios from 'axios'
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import {
  QOS_DEFAULT_BILLING_MULTIPLIER,
  billingTierOf,
  deleteQoSQueue,
  formatBillingMultiplier,
  getQoSMetrics,
  getQoSSettings,
  listQoSQueues,
  listQoSTemplates,
  setQoSQueueStatus,
  updateQoSSettings,
  type QoSGlobalMode,
  type QoSBillingTier,
  type QoSModelMetrics,
  type QoSQueue
} from '@/api/qos'
import { listRoutingPolicies } from '@/api/routingPolicies'
import { GxAlert, GxButton, GxConfirmDialog, GxDataTable, GxDropdown, GxDropdownItem, GxSelect, GxSpinner, GxTag, GxToggle, GxTooltip, useToast, type Column } from '@/components/base'
import { MetricCard, Page, PageHeader, RowActionsProvider, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { usePolling } from '@/composables/usePolling'
import { buildPanoramaData, fetchAllProviders, fetchAllPublishedCatalogModels, resolveQueueRejectionBreakdown } from './qos/panoramaModel'
import QoSGuideModal from './qos/QoSGuideModal.vue'
import QoSQueueDrawer from './qos/QoSQueueDrawer.vue'
import QoSQueueKeysDrawer from './qos/QoSQueueKeysDrawer.vue'
import QoSTemplatesPanel from './qos/QoSTemplatesPanel.vue'

type QoSTab = 'queues' | 'templates'
const SEG_TONES = ['bg-brand-600', 'bg-success-500', 'bg-warning-500', 'bg-info-500'] as const

const { t } = useI18n()
const toast = useToast()
const router = useRouter()

const settings = useAsyncResource((signal) => getQoSSettings(signal))
const metrics = useAsyncResource((signal) => getQoSMetrics(signal))
const queues = useAsyncResource((signal) => listQoSQueues(signal))
const templates = useAsyncResource((signal) => listQoSTemplates(signal))
const policies = useAsyncResource((signal) => listRoutingPolicies(signal))
const supply = useAsyncResource(async (signal) => {
  const [catalogModels, providers] = await Promise.all([
    fetchAllPublishedCatalogModels(signal).catch(() => []),
    fetchAllProviders(signal).catch(() => [])
  ])
  return { catalogModels, providers }
})

const POLL_MS = 10_000
const isCanceled = (e: unknown): boolean => axios.isCancel(e) || (e as { code?: string } | null)?.code === 'ERR_CANCELED'
const nowClock = () =>
  new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' })

const activeTab = ref<QoSTab>('queues')
const pendingMode = ref<'off' | 'enforce' | null>(null)
const savingMode = ref(false)
const autoRefresh = ref(true)
const manualRefreshing = ref(false)
const updatedAt = ref('')
const busyIds = reactive(new Set<number>())
const queueDrawer = reactive<{ open: boolean; target: QoSQueue | null }>({ open: false, target: null })
const keysDrawer = reactive<{ open: boolean; target: QoSQueue | null; tab: 'keys' | 'users' }>({ open: false, target: null, tab: 'keys' })
const activeKeysDrawerQueue = computed<QoSQueue | null>(() => {
  const target = keysDrawer.target
  if (!target) return null
  return (queues.data.value ?? []).find((q) => q.id === target.id) ?? target
})
const guideOpen = ref(false)
const pendingDisable = ref<QoSQueue | null>(null)
const askingDelete = ref<QoSQueue | null>(null)
const tplPanel = ref<InstanceType<typeof QoSTemplatesPanel> | null>(null)

let liveSeq = 0
let liveController: AbortController | null = null

watch(
  () => metrics.data.value?.collected_at,
  (ts) => {
    if (ts) updatedAt.value = nowClock()
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  liveSeq++
  liveController?.abort()
})

const currentMode = computed<QoSGlobalMode>(() => settings.data.value?.global_mode ?? 'off')
const isQueueEnabled = computed(() => currentMode.value === 'enforce')
const modeTagTone = computed(() => (currentMode.value === 'enforce' ? 'success' : currentMode.value === 'shadow' ? 'warning' : 'neutral'))
const modeTagLabel = computed(() =>
  currentMode.value === 'enforce'
    ? t('qos.modeBar.enabledTag')
    : currentMode.value === 'shadow'
      ? t('qos.modeBar.legacyShadowTag')
      : t('qos.modeBar.disabledTag')
)

const queueRows = computed<QoSQueue[]>(() =>
  (queues.data.value ?? [])
    .slice()
    .sort((a, b) => a.priority - b.priority || Number(a.is_default) - Number(b.is_default) || a.id - b.id)
)
const selectedGroupTag = ref('')
const groupTagOptions = computed(() => {
  const tags = Array.from(new Set(queueRows.value.map((q) => (q.group_tag ?? '').trim()).filter(Boolean))).sort()
  return [
    { value: '', label: t('qos.groupTagAll') },
    ...tags.map((tag) => ({ value: tag, label: tag }))
  ]
})
const filteredQueueRows = computed<QoSQueue[]>(() => {
  const tag = selectedGroupTag.value.trim()
  if (!tag) return queueRows.value
  return queueRows.value.filter((q) => (q.group_tag ?? '').trim() === tag)
})
const isNodeLocalStats = computed(() => metrics.data.value?.stats_scope === 'node_local')
function waitDepthLabel(q: QoSQueue): string {
  const mode = q.wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
  const val = q.wait_depth_value ?? (mode === 'pct' ? 50 : 0)
  if (val <= 0) return t('qos.waitDepthNone')
  return mode === 'fixed' ? t('qos.waitDepthBadgeFixed', { n: val }) : t('qos.waitDepthBadgePct', { n: val })
}
const modelList = computed<QoSModelMetrics[]>(() => metrics.data.value?.models ?? [])

const tabOptions = computed(() => [
  { value: 'queues' as const, label: t('qos.tabs.queues'), count: queueRows.value.length },
  { value: 'templates' as const, label: t('qos.tabs.templates'), count: (templates.data.value ?? []).length }
])

const panoramaSummary = computed(() =>
  buildPanoramaData({
    metrics: modelList.value,
    queues: queueRows.value,
    catalogModels: supply.data.value?.catalogModels ?? [],
    providers: supply.data.value?.providers ?? []
  }).summary
)

const totalInflight = computed(() => modelList.value.reduce((s, m) => s + m.inflight_total, 0))
const totalCapacity = computed(() => modelList.value.reduce((s, m) => s + (!m.passthrough && m.effective_cm > 0 ? m.effective_cm : 0), 0))
const capacityValue = computed(() => {
  const s = panoramaSummary.value
  if (s.totalProviderCount > 0) {
    if (s.physicalCapacity > 0) {
      return s.unlimitedProviderCount > 0 ? `${s.physicalInflight} / ${s.physicalCapacity}+` : `${s.physicalInflight} / ${s.physicalCapacity}`
    }
    return t('qos.panorama.card.inflightInline', { n: s.physicalInflight })
  }
  return totalCapacity.value > 0 ? `${totalInflight.value} / ${totalCapacity.value}` : String(totalInflight.value)
})
const capacitySub = computed(() => {
  const s = panoramaSummary.value
  const models = modelList.value.length
  if (s.totalProviderCount > 0) {
    return s.unlimitedProviderCount > 0
      ? t('qos.summary.capacitySubWithUnlimited', { healthy: s.healthyProviderCount, total: s.totalProviderCount, unlimited: s.unlimitedProviderCount, models })
      : t('qos.summary.capacitySub', { healthy: s.healthyProviderCount, total: s.totalProviderCount, models })
  }
  return t('qos.summary.capacitySubFallback', { models })
})
const totalWaiting = computed(() => modelList.value.reduce((s, m) => s + m.waiting_total, 0))
const enabledQueueCount = computed(() => queueRows.value.filter((q) => q.enabled).length)

const queueTotals = computed(() => {
  let enqueued = 0
  let overflow = 0
  let timeout = 0
  let queueFull = 0
  let rejected = 0
  let timeoutRejected = 0
  let busyRejected = 0
  let noCapacityRejected = 0
  for (const m of modelList.value) {
    for (const q of m.queues ?? []) {
      enqueued += q.enqueued_total
      overflow += q.overflow_total
      timeout += q.timeout_total
      queueFull += q.queue_full_total
      rejected += q.rejected_total
      const bd = resolveQueueRejectionBreakdown(q)
      timeoutRejected += bd.timeoutRejected
      busyRejected += bd.busyRejected
      noCapacityRejected += bd.noCapacityRejected
    }
  }
  return { enqueued, overflow, timeout, queueFull, rejected, timeoutRejected, busyRejected, noCapacityRejected }
})

const liveByQueue = computed(() => {
  const map = new Map<number, { inflight: number; waiting: number }>()
  for (const m of modelList.value) {
    for (const q of m.queues ?? []) {
      const prev = map.get(q.queue_id) ?? { inflight: 0, waiting: 0 }
      prev.inflight += q.inflight
      prev.waiting += q.waiting
      map.set(q.queue_id, prev)
    }
  }
  return map
})

const liveOf = (queueId: number) => liveByQueue.value.get(queueId) ?? { inflight: 0, waiting: 0 }

interface QueueModelBreakdownItem {
  modelCode: string
  inflight: number
  waiting: number
  minSlots: number
  maxSlots: number
  passthrough: boolean
}

function modelBreakdownOf(queueId: number): { items: QueueModelBreakdownItem[]; hiddenCount: number } {
  const all: QueueModelBreakdownItem[] = []
  for (const m of modelList.value) {
    if (m.effective_mode === 'off') continue
    const qm = (m.queues ?? []).find((q) => q.queue_id === queueId)
    if (!qm) continue
    all.push({
      modelCode: m.model_code,
      inflight: qm.inflight,
      waiting: qm.waiting,
      minSlots: qm.min_slots,
      maxSlots: qm.max_slots,
      passthrough: m.passthrough
    })
  }
  all.sort((a, b) => b.inflight - a.inflight || b.waiting - a.waiting || a.modelCode.localeCompare(b.modelCode))
  return {
    items: all.slice(0, 8),
    hiddenCount: Math.max(0, all.length - 8)
  }
}

const hotModels = computed<QoSModelMetrics[]>(() =>
  modelList.value
    .filter((m) => m.waiting_total > 0 || (!m.passthrough && m.effective_cm > 0 && m.inflight_total / m.effective_cm >= 0.8))
    .slice()
    .sort((a, b) => {
      if (b.waiting_total !== a.waiting_total) return b.waiting_total - a.waiting_total
      const ra = !a.passthrough && a.effective_cm > 0 ? a.inflight_total / a.effective_cm : -1
      const rb = !b.passthrough && b.effective_cm > 0 ? b.inflight_total / b.effective_cm : -1
      if (rb !== ra) return rb - ra
      return b.inflight_total - a.inflight_total
    })
)

function formatHotModel(m: QoSModelMetrics): string {
  if (m.passthrough || m.effective_cm <= 0) {
    return t('qos.hotspot.itemUnlimitedWaiting', { code: m.model_code, inflight: m.inflight_total, waiting: m.waiting_total })
  }
  if (m.waiting_total > 0) {
    return t('qos.hotspot.itemWaiting', { code: m.model_code, inflight: m.inflight_total, capacity: m.effective_cm, waiting: m.waiting_total })
  }
  return t('qos.hotspot.item', { code: m.model_code, inflight: m.inflight_total, capacity: m.effective_cm })
}

const allocatedNonDefaultPct = computed(() => queueRows.value.filter((q) => q.enabled && !q.is_default).reduce((s, q) => s + q.min_pct, 0))
const defaultQueueName = computed(() => queueRows.value.find((q) => q.is_default)?.name || t('qos.defaultTag'))
const defaultQueuePct = computed(() => {
  const def = queueRows.value.find((q) => q.is_default)
  return def ? def.min_pct : Math.max(0, 100 - allocatedNonDefaultPct.value)
})

const balanceSegments = computed(() => {
  const nonDef = queueRows.value.filter((q) => q.enabled && !q.is_default && q.min_pct > 0)
  const out: Array<{ id: number; name: string; pct: number; isDefault: boolean; color: string }> = nonDef.map((q, i) => ({
    id: q.id,
    name: q.name,
    pct: q.min_pct,
    isDefault: false,
    color: SEG_TONES[i % SEG_TONES.length]
  }))
  const def = queueRows.value.find((q) => q.is_default)
  if (def && def.min_pct > 0) {
    out.push({ id: def.id, name: def.name, pct: def.min_pct, isDefault: true, color: 'bg-ink-300' })
  }
  return out
})

/** Economy reads green (cheaper), premium amber (costlier), standard neutral. */
const BILLING_TONES: Record<QoSBillingTier, 'success' | 'neutral' | 'warning'> = { economy: 'success', standard: 'neutral', premium: 'warning' }

const columns = computed<Column[]>(() => [
  { key: 'queue', label: t('qos.col.queue') },
  { key: 'tierBilling', label: t('qos.col.tierBilling'), width: 132 },
  { key: 'quota', label: t('qos.col.quota') },
  { key: 'live', label: t('qos.col.live'), width: 124 },
  { key: 'waitOverflow', label: t('qos.col.waitOverflow') },
  { key: 'policy', label: t('qos.col.policy'), defaultHidden: true },
  { key: 'keys', label: t('qos.col.keys'), width: 128 },
  { key: 'enabled', label: t('qos.col.enabled'), width: 76 },
  { key: 'actions', label: t('qos.col.actions'), width: 148 }
])

function requestToggleMode(nextEnabled: boolean): void {
  const target: 'off' | 'enforce' = nextEnabled ? 'enforce' : 'off'
  if (target === currentMode.value) return
  pendingMode.value = target
}

async function confirmModeChange(): Promise<void> {
  if (!pendingMode.value || savingMode.value) return
  const next = pendingMode.value
  savingMode.value = true
  try {
    await updateQoSSettings(next)
    toast.success(t(next === 'enforce' ? 'qos.modeBar.changedEnable' : 'qos.modeBar.changedDisable'))
    pendingMode.value = null
    await Promise.all([settings.reload(), metrics.reload()])
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    savingMode.value = false
  }
}

function openPanorama(modelId: number | null): void {
  if (modelId) {
    void router.push({ path: '/platform/qos-queues/panorama', query: { model: String(modelId) } })
    return
  }
  void router.push('/platform/qos-queues/panorama')
}

async function refreshLive(silent: boolean): Promise<boolean> {
  const id = ++liveSeq
  liveController?.abort()
  liveController = new AbortController()
  try {
    const signal = liveController.signal
    const [settingsRes, metricsRes, queuesRes, catalogModels, providers] = await Promise.all([
      getQoSSettings(signal),
      getQoSMetrics(signal),
      listQoSQueues(signal),
      fetchAllPublishedCatalogModels(signal).catch(() => []),
      fetchAllProviders(signal).catch(() => [])
    ])
    if (id !== liveSeq) return true
    settings.data.value = settingsRes
    settings.error.value = null
    metrics.data.value = metricsRes
    metrics.error.value = null
    queues.data.value = queuesRes
    queues.error.value = null
    supply.data.value = { catalogModels, providers }
    supply.error.value = null
    updatedAt.value = nowClock()
    return true
  } catch (err) {
    if (id !== liveSeq || isCanceled(err)) return true
    if (!silent) toast.error(errorMessage(err))
    return false
  }
}

async function manualReload(): Promise<void> {
  if (manualRefreshing.value) return
  manualRefreshing.value = true
  try {
    await refreshLive(false)
  } finally {
    manualRefreshing.value = false
  }
}

usePolling(async () => {
  if (!autoRefresh.value || queueDrawer.open || keysDrawer.open) return true
  return await refreshLive(true)
}, POLL_MS)

function policyLabel(q: QoSQueue): string {
  if (q.routing_policy_name) return q.routing_policy_name
  if (q.routing_policy_id != null) {
    const found = (policies.data.value ?? []).find((p) => p.id === q.routing_policy_id)
    if (found) return found.name
  }
  return t('qos.noPolicy')
}

function openQueueForm(q: QoSQueue | null): void {
  queueDrawer.target = q
  queueDrawer.open = true
}

function openTemplateCreate(): void {
  tplPanel.value?.openCreate()
}

function openKeysDrawer(q: QoSQueue, tab: 'keys' | 'users' = 'keys'): void {
  keysDrawer.target = q
  keysDrawer.tab = tab
  keysDrawer.open = true
}

function requestToggleEnabled(q: QoSQueue, next: boolean): void {
  if (q.is_default || busyIds.has(q.id)) return
  if (!next && q.enabled) {
    pendingDisable.value = q
    return
  }
  void toggleEnabled(q, next)
}

async function confirmDisableQueue(): Promise<void> {
  const q = pendingDisable.value
  pendingDisable.value = null
  if (!q) return
  await toggleEnabled(q, false)
}

async function toggleEnabled(q: QoSQueue, next: boolean): Promise<void> {
  if (q.is_default || busyIds.has(q.id)) return
  busyIds.add(q.id)
  try {
    await setQoSQueueStatus(q.id, next)
    toast.success(t('qos.toast.statusUpdated'))
    await Promise.all([queues.reload(), metrics.reload()])
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyIds.delete(q.id)
  }
}

async function confirmDeleteQueue(): Promise<void> {
  const q = askingDelete.value
  askingDelete.value = null
  if (!q) return
  try {
    await deleteQoSQueue(q.id)
    toast.success(t('qos.toast.queueDeleted'))
    await Promise.all([queues.reload(), metrics.reload()])
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

function onQueueSaved(): void {
  queueDrawer.open = false
  void Promise.all([queues.reload(), metrics.reload()])
}

function onQueueSavedAndBind(saved: QoSQueue): void {
  queueDrawer.open = false
  void Promise.all([queues.reload(), metrics.reload()])
  openKeysDrawer(saved, 'keys')
}

function onKeysChanged(): void {
  void Promise.all([queues.reload(), metrics.reload()])
}

function onTemplatesReload(): void {
  void Promise.all([templates.reload(), queues.reload()])
}
</script>

<style scoped>
.qos-topo-btn {
  background: var(--color-primary-bg);
  border-color: var(--color-primary-border);
  color: var(--color-link);
}

.qos-topo-btn:hover {
  background: var(--color-primary-bg-hover);
  border-color: var(--color-primary-hover);
}

.qos-refresh-pill {
  display: inline-flex;
  align-items: stretch;
  height: var(--control-height);
  padding: 2px;
  border-radius: var(--border-radius);
  background: var(--segmented-track-bg);
}

.qos-refresh-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 9px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  line-height: calc(var(--control-height) - 4px);
  color: var(--color-text-secondary);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.qos-refresh-toggle:hover:not(.is-active) {
  color: var(--color-text);
  background: var(--segmented-item-hover-bg);
}

.qos-refresh-toggle.is-active {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.qos-refresh-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(var(--control-height) - 4px);
  border-radius: var(--border-radius-sm);
  color: var(--icon);
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.qos-refresh-btn:hover:not(:disabled) {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.qos-refresh-btn:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}
</style>
