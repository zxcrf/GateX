<template>
  <GxDrawer :show="show && !!target" :title="drawerTitle" size="lg" @close="emit('close')">
    <div v-if="target" class="space-y-5" data-test="panorama-detail">
      <!-- Model Detail -->
      <template v-if="pinnedModel">
        <div class="flex flex-wrap items-center gap-2 border-b border-border pb-3">
          <GxTag tone="brand">{{ t('qos.panorama.detail.kindModel') }}</GxTag>
          <span class="font-mono text-emphasis font-semibold text-fg" data-test="panorama-detail-title">{{ pinnedModel.model_code }}</span>
          <GxTag v-if="pinnedModel.effective_mode === 'off'" tone="neutral">{{ t('qos.panorama.card.offTag') }}</GxTag>
          <GxTag tone="neutral">{{ modelCapText(pinnedModel) }}</GxTag>
          <GxTag v-if="pinnedModel.waiting_total > 0" tone="warning">{{ t('qos.panorama.card.waitingPill', { n: pinnedModel.waiting_total }) }}</GxTag>
          <GxTag v-if="pinnedModel.debounce_pending" tone="brand">{{ t('qos.panorama.card.debounceTag') }}</GxTag>
        </div>

        <GxAlert v-if="pinnedModel.debounce_pending" type="info" data-test="panorama-detail-debounce">
          {{ t('qos.panorama.detail.debounceBanner', { eff: pinnedModel.effective_cm, raw: pinnedModel.raw_cm }) }}
        </GxAlert>

        <GxAlert
          v-for="w in pinnedModel.sharedProviderWarnings"
          :key="w.account_id"
          type="error"
          data-test="panorama-shared-provider-warning"
        >
          {{
            w.has_unlimited_model
              ? t('qos.panorama.detail.sharedProviderUnlimitedWarning', { name: w.account_name, cap: w.provider_concurrency })
              : t('qos.panorama.detail.sharedProviderWarning', { name: w.account_name, sum: w.sum_effective_cm, cap: w.provider_concurrency })
          }}
        </GxAlert>

        <GxAlert
          v-for="iw in pinnedModel.isolationWarnings"
          :key="iw.kind"
          type="warning"
          data-test="panorama-isolation-warning"
        >
          {{ iw.detail }}
          <span v-if="iw.policy_names?.length" class="ml-1 font-medium">（{{ iw.policy_names.join('、') }}）</span>
        </GxAlert>

        <section class="space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.modelQuotaTitle') }}</h4>
            <span class="text-caption text-fg-muted">
              {{ t(pinnedModel.qos_override_enabled ? 'qos.panorama.detail.modelQuotaOverride' : 'qos.panorama.detail.modelQuotaGlobal') }}
            </span>
          </div>

          <div v-if="!pinnedModel.passthrough && pinnedModel.queues.length > 0" class="flex h-2.5 w-full overflow-hidden rounded-full bg-surface-2">
            <div
              v-for="(qm, idx) in pinnedModel.queues"
              :key="qm.queue_id"
              :class="qm.is_default ? 'bg-ink-300' : SEG_TONES[idx % SEG_TONES.length]"
              :style="{ width: `${qm.min_pct}%` }"
              :title="`${qm.queue_name} ${qm.min_pct}%`"
            />
          </div>

          <div class="space-y-1.5">
            <div
              v-for="(qm, idx) in pinnedModel.queues"
              :key="qm.queue_id"
              class="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-canvas px-3 py-2"
            >
              <div class="flex min-w-0 flex-wrap items-center gap-2">
                <span :class="['inline-block h-2 w-2 shrink-0 rounded-full', qm.is_default ? 'bg-ink-300' : SEG_TONES[idx % SEG_TONES.length]]" />
                <button type="button" class="gx-link font-medium text-fg" @click="emit('select', { type: 'queue', id: qm.queue_id })">
                  {{ qm.queue_name }}
                </button>
                <GxTag tone="brand">{{ t('qos.panorama.card.priority', { n: qm.priority }) }}</GxTag>
                <GxTag v-if="qm.hard_reserve" tone="warning">{{ t('qos.panorama.card.hardReserve') }}</GxTag>
                <GxTag v-else-if="qm.hard_reserve_configured" tone="neutral" data-test="panorama-hard-softened">
                  {{ t('qos.hardReserveSoftenedTag') }}
                </GxTag>
                <GxTag v-if="qm.waiting > 0" tone="warning">{{ t('qos.panorama.card.waitingPill', { n: qm.waiting }) }}</GxTag>
              </div>
              <div class="flex flex-wrap items-center gap-3 text-caption tabular-nums text-fg-muted">
                <span>
                  {{
                    pinnedModel.passthrough
                      ? t('qos.panorama.detail.slotsUnlimited')
                      : t('qos.panorama.detail.slotsFmt', { min: qm.min_slots, max: qm.max_slots, minPct: qm.min_pct, maxPct: qm.max_pct })
                  }}
                </span>
                <span v-if="pinnedModel.effective_mode === 'off'" class="text-fg-muted">{{ t('qos.panorama.card.unmanagedTag') }}</span>
                <span v-else class="font-semibold text-fg">{{ t('qos.panorama.card.inflightInline', { n: qm.inflight }) }}</span>
                <span>{{ qm.enqueued_total > 0 || qm.wait_p95_ms > 0 ? t('qos.panorama.detail.waitP95', { n: qm.wait_p95_ms }) : t('qos.panorama.detail.noWaitSamples') }}</span>
              </div>
            </div>
          </div>
        </section>

        <section class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.chainTitle') }}</h4>
            <span class="text-caption tabular-nums text-fg-muted">
              {{
                t(statsScope === 'node_local' ? 'qos.panorama.detail.chainCountersLocal' : 'qos.panorama.detail.chainCounters', {
                  enqueued: pinnedModel.enqueuedTotal,
                  overflow: pinnedModel.overflowTotal,
                  rejected: pinnedModel.rejectedTotal
                })
              }}
              <template v-if="pinnedModel.rejectedTotal > 0">
                {{
                  t('qos.panorama.detail.chainRejectBreakdown', {
                    timeout: pinnedModel.timeoutRejectedTotal,
                    queueFull: pinnedModel.queueFullTotal,
                    busy: pinnedModel.busyRejectedTotal,
                    noCap: pinnedModel.noCapacityRejectedTotal
                  })
                }}
              </template>
            </span>
          </div>

          <div class="space-y-2">
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="mb-1.5 flex items-center justify-between text-caption text-fg-muted">
                <span class="font-semibold text-secondary">{{ t('qos.panorama.detail.step1Title') }}</span>
                <span>{{ t('qos.panorama.detail.step1Sub') }}</span>
              </div>
              <div v-if="pinnedModel.primarySources.length > 0" class="flex flex-wrap gap-1.5">
                <button
                  v-for="s in pinnedModel.primarySources"
                  :key="s.account_id"
                  type="button"
                  class="pano-chain-chip"
                  @click="emit('select', { type: 'provider', id: s.account_id })"
                >
                  <span :class="['pano-dot', s.health === 'healthy' ? 'is-ok' : 'is-err']" />
                  <span class="font-medium text-fg">{{ s.account_name }}</span>
                  <span class="tabular-nums text-fg-muted">{{ providerCapPair(s.account_id, s.concurrency) }}</span>
                  <span v-if="s.upstream_model" class="font-mono text-tertiary">→ {{ s.upstream_model }}</span>
                </button>
              </div>
              <p v-else class="m-0 text-caption text-fg-muted">{{ t('qos.panorama.detail.noPrimarySources') }}</p>
            </div>

            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="mb-1.5 text-caption font-semibold text-secondary">{{ t('qos.panorama.detail.step2Title') }}</div>
              <div v-if="pinnedModel.fallbackSources.length > 0" class="flex flex-wrap gap-1.5">
                <button
                  v-for="s in pinnedModel.fallbackSources"
                  :key="s.account_id"
                  type="button"
                  class="pano-chain-chip"
                  @click="emit('select', { type: 'provider', id: s.account_id })"
                >
                  <GxTag tone="warning">{{ t('qos.panorama.detail.priorityOrder', { n: s.fallback_priority }) }}</GxTag>
                  <span :class="['pano-dot', s.health === 'healthy' ? 'is-ok' : 'is-err']" />
                  <span class="font-medium text-fg">{{ s.account_name }}</span>
                  <span class="tabular-nums text-fg-muted">{{ providerCapPair(s.account_id, s.concurrency) }}</span>
                </button>
              </div>
              <p v-else class="m-0 text-caption text-fg-muted">{{ t('qos.panorama.detail.noFallbackSources') }}</p>
            </div>

            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="mb-1.5 text-caption font-semibold text-secondary">{{ t('qos.panorama.detail.step3Title') }}</div>
              <div v-if="pinnedModel.crossModelFallbacks.length > 0" class="flex flex-wrap gap-1.5">
                <button
                  v-for="(fb, idx) in pinnedModel.crossModelFallbacks"
                  :key="fb.model_id"
                  type="button"
                  class="pano-chain-chip"
                  @click="emit('select', { type: 'model', id: fb.model_id })"
                >
                  <span>{{ idx + 1 }}.</span>
                  <span class="font-mono font-semibold text-fg">{{ fb.code }}</span>
                  <span class="text-brand-600">{{ t('qos.panorama.detail.switchInspect') }} →</span>
                </button>
              </div>
              <p v-else class="m-0 text-caption text-fg-muted">{{ t('qos.panorama.detail.noCrossFallbacks') }}</p>
              <p
                v-if="pinnedModel.crossModelFallbacks.length > 0"
                class="mb-0 mt-1.5 text-caption text-fg-muted"
                data-test="panorama-cross-fallback-note"
              >
                {{ t('qos.panorama.detail.crossFallbackNonBlockingNote') }}
              </p>
            </div>
          </div>
        </section>
      </template>

      <!-- Queue Detail -->
      <template v-else-if="pinnedQueue">
        <div class="flex flex-wrap items-center gap-2 border-b border-border pb-3">
          <GxTag tone="brand">{{ t('qos.panorama.detail.kindQueue') }}</GxTag>
          <span class="text-emphasis font-semibold text-fg" data-test="panorama-detail-title">{{ pinnedQueue.queue.name }}</span>
          <GxTag tone="brand">{{ t('qos.panorama.card.priority', { n: pinnedQueue.queue.priority }) }}</GxTag>
          <GxTag v-if="pinnedQueue.queue.hard_reserve" tone="warning">{{ t('qos.panorama.card.hardReserve') }}</GxTag>
          <GxTag v-if="pinnedQueue.queue.is_default" tone="neutral">{{ t('qos.panorama.card.defaultTag') }}</GxTag>
          <GxTag v-if="pinnedQueue.queue.group_tag" tone="neutral" data-test="panorama-queue-group-tag">
            {{ pinnedQueue.queue.group_tag }}
          </GxTag>
        </div>

        <section class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.queueRulesTitle') }}</h4>
            <span class="text-caption tabular-nums text-fg-muted">
              {{ t('qos.panorama.detail.queueTotalSub', { inflight: pinnedQueue.inflight, waiting: pinnedQueue.waiting }) }}
            </span>
          </div>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.ruleQuotaTitle') }}</div>
              <div class="mt-0.5 text-body font-semibold tabular-nums text-fg">
                {{ t('qos.panorama.detail.ruleQuotaVal', { min: pinnedQueue.queue.min_pct, max: pinnedQueue.queue.max_pct }) }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">
                {{ t(pinnedQueue.queue.hard_reserve ? 'qos.panorama.detail.ruleHardDesc' : 'qos.panorama.detail.ruleSoftDesc') }}
              </div>
            </div>
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.ruleWaitTitle') }}</div>
              <div class="mt-0.5 text-body font-semibold tabular-nums text-fg">
                {{
                  pinnedQueue.queue.overflow_mode === 'fail_fast'
                    ? t('qos.panorama.detail.ruleWaitValFailFast', { overflow: t(`qos.overflow.${pinnedQueue.queue.overflow_mode}`) })
                    : t('qos.panorama.detail.ruleWaitVal', { sec: pinnedQueue.queue.max_wait_seconds, overflow: t(`qos.overflow.${pinnedQueue.queue.overflow_mode}`) })
                }}
              </div>
              <div v-if="pinnedQueue.queue.overflow_mode !== 'fail_fast'" class="mt-0.5 text-caption text-fg-muted" data-test="panorama-queue-wait-depth">
                {{ t('qos.panorama.detail.ruleWaitDepthFmt', { rule: waitDepthRuleText(pinnedQueue.queue) }) }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">
                {{
                  pinnedQueue.queue.overflow_mode === 'fail_fast'
                    ? t('qos.panorama.detail.ruleWaitFailFastDesc')
                    : t(pinnedQueue.queue.overflow_mode === 'fallback' ? 'qos.panorama.detail.ruleWaitFallbackDesc' : 'qos.panorama.detail.ruleWaitOtherDesc')
                }}
              </div>
            </div>
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.rulePolicyTitle') }}</div>
              <div class="mt-0.5 text-body font-semibold text-fg">
                {{ pinnedQueue.queue.routing_policy_name || t('qos.noPolicy') }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">{{ t('qos.panorama.detail.rulePolicyDesc') }}</div>
            </div>
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.ruleKeysTitle') }}</div>
              <div class="mt-0.5 text-body font-semibold tabular-nums text-fg" data-test="panorama-queue-caps">
                {{
                  t('qos.panorama.detail.ruleKeysVal', {
                    keys: pinnedQueue.queue.bound_key_count,
                    cap: pinnedQueue.queue.per_key_max > 0 ? t('qos.panorama.detail.ruleKeyCapVal', { n: pinnedQueue.queue.per_key_max }) : t('qos.panorama.detail.ruleKeyCapUnlimited'),
                    userCap:
                      (pinnedQueue.queue.per_user_max ?? 0) > 0
                        ? t('qos.panorama.detail.ruleUserCapVal', { n: pinnedQueue.queue.per_user_max })
                        : t('qos.panorama.detail.ruleUserCapUnlimited')
                  })
                }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">{{ t('qos.panorama.detail.ruleKeysDesc') }}</div>
            </div>
          </div>
        </section>

        <section class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.queueModelsTitle') }}</h4>
            <span class="text-caption text-fg-muted">{{ t('qos.panorama.detail.queueModelsSub') }}</span>
          </div>
          <div class="space-y-1.5">
            <div
              v-for="m in models"
              :key="m.model_id"
              class="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-canvas px-3 py-2"
            >
              <div class="flex min-w-0 flex-wrap items-center gap-2">
                <button type="button" class="gx-link font-mono font-semibold text-fg" @click="emit('select', { type: 'model', id: m.model_id })">
                  {{ m.model_code }}
                </button>
                <GxTag v-if="m.effective_mode === 'off'" tone="neutral">{{ t('qos.panorama.card.offTag') }}</GxTag>
                <GxTag v-if="queueMetric(m, pinnedQueue.queue.id).waiting > 0" tone="warning">
                  {{ t('qos.panorama.card.waitingPill', { n: queueMetric(m, pinnedQueue.queue.id).waiting }) }}
                </GxTag>
              </div>
              <div class="flex flex-wrap items-center gap-3 text-caption tabular-nums text-fg-muted">
                <span>
                  {{
                    m.effective_mode === 'off'
                      ? t('qos.panorama.detail.queueModelLegacy')
                      : m.passthrough
                        ? t('qos.panorama.detail.slotsUnlimited')
                        : t('qos.panorama.detail.queueModelSlots', {
                            min: queueMetric(m, pinnedQueue.queue.id).min_slots,
                            max: queueMetric(m, pinnedQueue.queue.id).max_slots,
                            pct: queueMetric(m, pinnedQueue.queue.id).min_pct
                          })
                  }}
                </span>
                <span v-if="m.effective_mode !== 'off'" class="font-semibold text-fg">{{ t('qos.panorama.card.inflightInline', { n: queueMetric(m, pinnedQueue.queue.id).inflight }) }}</span>
                <span v-if="queueMetric(m, pinnedQueue.queue.id).overflow_total > 0" class="text-warning-700">
                  {{ t('qos.panorama.card.overflowTag', { n: queueMetric(m, pinnedQueue.queue.id).overflow_total }) }}
                </span>
              </div>
            </div>
          </div>
        </section>
      </template>

      <!-- Provider Detail -->
      <template v-else-if="pinnedProvider">
        <div class="flex flex-wrap items-center gap-2 border-b border-border pb-3">
          <GxTag tone="neutral">{{ t('qos.panorama.detail.kindProvider') }}</GxTag>
          <span :class="['pano-dot', pinnedProvider.health === 'healthy' ? 'is-ok' : 'is-err']" />
          <span class="text-emphasis font-semibold text-fg" data-test="panorama-detail-title">{{ pinnedProvider.name }}</span>
          <GxTag :tone="pinnedProvider.region === 'internal' ? 'brand' : 'neutral'">
            {{ t(pinnedProvider.region === 'internal' ? 'qos.panorama.card.internalTag' : 'qos.panorama.card.externalTag') }}
          </GxTag>
          <GxTag v-if="pinnedProvider.tier === 'fast'" tone="success">{{ t('qos.panorama.card.fastTag') }}</GxTag>
        </div>

        <GxAlert
          v-if="pinnedProvider.sharedProviderWarning"
          type="error"
          data-test="panorama-shared-provider-warning"
        >
          {{
            pinnedProvider.sharedProviderWarning.has_unlimited_model
              ? t('qos.panorama.detail.sharedProviderUnlimitedWarning', {
                  name: pinnedProvider.sharedProviderWarning.account_name,
                  cap: pinnedProvider.sharedProviderWarning.provider_concurrency
                })
              : t('qos.panorama.detail.sharedProviderWarning', {
                  name: pinnedProvider.sharedProviderWarning.account_name,
                  sum: pinnedProvider.sharedProviderWarning.sum_effective_cm,
                  cap: pinnedProvider.sharedProviderWarning.provider_concurrency
                })
          }}
        </GxAlert>

        <section class="space-y-2.5">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.providerPhysicalTitle') }}</h4>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.providerConcurrencyLabel') }}</div>
              <div class="mt-0.5 text-body font-semibold tabular-nums text-fg">
                {{
                  pinnedProvider.cap > 0
                    ? `${pinnedProvider.cur} / ${pinnedProvider.cap}`
                    : t('qos.panorama.detail.providerConcurrencyUnlimited', { n: pinnedProvider.cur })
                }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">{{ t('qos.panorama.detail.providerConcurrencyDesc') }}</div>
            </div>
            <div class="rounded border border-border bg-canvas px-3 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('qos.panorama.detail.providerHealthLabel') }}</div>
              <div class="mt-0.5 text-body font-semibold text-fg">
                {{ t(pinnedProvider.health === 'healthy' ? 'qos.panorama.detail.providerHealthOk' : 'qos.panorama.detail.providerHealthBad') }}
              </div>
              <div class="mt-0.5 text-caption text-fg-muted">
                {{
                  pinnedProvider.ttft_threshold_ms > 0
                    ? t('qos.panorama.detail.providerTtftThreshold', { n: pinnedProvider.ttft_threshold_ms })
                    : t(`catalogAdmin.health.${pinnedProvider.health}`)
                }}
              </div>
            </div>
          </div>
        </section>

        <section class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('qos.panorama.detail.providerModelsTitle', { n: pinnedProvider.sharedModelCount }) }}</h4>
            <span class="text-caption text-fg-muted">
              {{ t(pinnedProvider.sharedModelCount > 1 ? 'qos.panorama.detail.providerModelsSharedSub' : 'qos.panorama.detail.providerModelsSingleSub') }}
            </span>
          </div>

          <div v-if="providerLinks.length > 0" class="space-y-1.5">
            <div
              v-for="link in providerLinks"
              :key="`${link.role}:${link.model_id}`"
              class="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-canvas px-3 py-2"
            >
              <div class="flex min-w-0 flex-wrap items-center gap-2">
                <button type="button" class="gx-link font-mono font-semibold text-fg" @click="emit('select', { type: 'model', id: link.model_id })">
                  {{ link.model_code }}
                </button>
                <GxTag :tone="link.role === 'primary' ? 'brand' : 'warning'">
                  {{
                    link.role === 'primary'
                      ? t('qos.panorama.detail.providerRolePrimary')
                      : t('qos.panorama.detail.providerRoleFallback', { n: link.fallback_priority })
                  }}
                </GxTag>
                <span v-if="link.upstream_model" class="font-mono text-caption text-fg-muted">
                  {{ t('qos.panorama.detail.upstreamModelName', { name: link.upstream_model }) }}
                </span>
              </div>
              <div class="flex items-center gap-2 text-caption tabular-nums text-fg-muted">
                <span>{{ t('qos.panorama.detail.modelPoolLabel', { pool: modelPoolLabel(link.model_id) }) }}</span>
              </div>
            </div>
          </div>
          <p v-else class="m-0 text-caption text-fg-muted">{{ t('qos.panorama.detail.providerNoModels') }}</p>
        </section>
      </template>
    </div>

    <template v-if="target" #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-2">
        <div class="flex flex-wrap items-center gap-3">
          <RouterLink :to="manageLink" class="gx-link text-caption">{{ manageLabel }}</RouterLink>
          <GxButton
            v-if="showLocate"
            variant="primary"
            size="sm"
            data-test="panorama-detail-locate"
            @click="emit('locate', target)"
          >
            {{ t('qos.panorama.detail.locateInTopology') }}
          </GxButton>
        </div>
        <GxButton variant="filled" size="sm" data-test="panorama-detail-close" @click="emit('close')">
          {{ t('qos.panorama.detail.collapse') }}
        </GxButton>
      </div>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { GxAlert, GxButton, GxDrawer, GxTag } from '@/components/base'
import type { PanoramaFocusTarget, PanoramaModel, PanoramaProvider, PanoramaQueueSummary } from './panoramaModel'

const SEG_TONES = ['bg-brand-500', 'bg-success-500', 'bg-warning-500'] as const

const props = defineProps<{
  show: boolean
  target: PanoramaFocusTarget | null
  queues: PanoramaQueueSummary[]
  models: PanoramaModel[]
  providers: PanoramaProvider[]
  statsScope?: 'cluster_daily' | 'node_local' | string
  showLocate?: boolean
}>()

const emit = defineEmits<{
  (e: 'select', target: PanoramaFocusTarget): void
  (e: 'locate', target: PanoramaFocusTarget): void
  (e: 'close'): void
}>()

const { t } = useI18n()

const pinnedModel = computed(() =>
  props.target?.type === 'model' ? props.models.find((m) => m.model_id === props.target?.id) ?? null : null
)
const pinnedQueue = computed(() =>
  props.target?.type === 'queue' ? props.queues.find((q) => q.queue.id === props.target?.id) ?? null : null
)
const pinnedProvider = computed(() =>
  props.target?.type === 'provider' ? props.providers.find((p) => p.account_id === props.target?.id) ?? null : null
)

const drawerTitle = computed(() => {
  if (pinnedModel.value) return `${t('qos.panorama.detail.kindModel')} · ${pinnedModel.value.model_code}`
  if (pinnedQueue.value) return `${t('qos.panorama.detail.kindQueue')} · ${pinnedQueue.value.queue.name}`
  if (pinnedProvider.value) return `${t('qos.panorama.detail.kindProvider')} · ${pinnedProvider.value.name}`
  return t('qos.panorama.title')
})

const manageLink = computed(() => {
  if (pinnedQueue.value) return '/platform/qos-queues'
  if (pinnedProvider.value) return '/platform/providers'
  return '/platform/models'
})

const manageLabel = computed(() => {
  if (pinnedQueue.value) return t('qos.panorama.detail.jumpQueues')
  if (pinnedProvider.value) return t('qos.panorama.detail.jumpProviders')
  return t('qos.panorama.detail.jumpCatalog')
})

const providerLinks = computed(() => {
  if (!pinnedProvider.value) return []
  return [...pinnedProvider.value.primaryModels, ...pinnedProvider.value.fallbackModels]
})

function waitDepthRuleText(q: PanoramaQueueSummary['queue']): string {
  const mode = q.wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
  const val = q.wait_depth_value ?? (mode === 'pct' ? 50 : 0)
  if (val <= 0) return t('qos.waitDepthNone')
  return mode === 'fixed'
    ? t('qos.waitDepthBadgeFixed', { n: val })
    : t('qos.waitDepthBadgePct', { n: val })
}

function modelCapText(m: PanoramaModel): string {
  if (m.passthrough) return t('qos.panorama.detail.modelCapUnlimited')
  if (m.capped_cm > 0) return t('qos.panorama.detail.modelCapCapped', { n: m.effective_cm, capped: m.capped_cm })
  return t('qos.panorama.detail.modelCapNatural', { n: m.effective_cm })
}

function providerCapPair(accountId: number, fallbackConc: number): string {
  const p = props.providers.find((x) => x.account_id === accountId)
  if (!p) return fallbackConc > 0 ? String(fallbackConc) : t('qos.panorama.matrix.unlimitedShort')
  return p.cap > 0 ? `${p.cur}/${p.cap}` : `${p.cur}/${t('qos.panorama.matrix.unlimitedShort')}`
}

function queueMetric(m: PanoramaModel, queueId: number) {
  return (
    m.queues.find((q) => q.queue_id === queueId) ?? {
      inflight: 0,
      waiting: 0,
      min_slots: 0,
      max_slots: 0,
      min_pct: 0,
      overflow_total: 0
    }
  )
}

function modelPoolLabel(modelId: number): string {
  const m = props.models.find((x) => x.model_id === modelId)
  if (!m) return '—'
  if (m.effective_mode === 'off') {
    return m.passthrough ? t('qos.panorama.card.offTag') : `—/${m.effective_cm}`
  }
  return m.passthrough ? t('qos.panorama.card.inflightInline', { n: m.inflight_total }) : `${m.inflight_total}/${m.effective_cm}`
}
</script>

<style scoped>
.pano-chain-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 8px;
  border-radius: var(--border-radius-sm);
  border: 1px solid var(--border-primary);
  background: var(--surface);
  font-size: var(--font-size-sm);
  cursor: pointer;
}

.pano-chain-chip:hover {
  border-color: var(--color-primary-hover);
  background: var(--color-primary-bg);
}

.pano-dot {
  width: 8px;
  height: 8px;
  border-radius: 9999px;
  flex-shrink: 0;
  display: inline-block;
}

.pano-dot.is-ok {
  background: var(--color-success);
}

.pano-dot.is-err {
  background: var(--color-error);
}
</style>
