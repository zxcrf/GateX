<template>
  <GxDrawer :show="show" :width="920" :title="t('callTrace.drawer.title')" @close="emit('close')">
    <div class="ct-root space-y-3" data-test="call-trace-drawer-body">
      <!-- Top metadata header -->
      <div class="ct-header-card">
        <div class="ct-dh-row1">
          <div class="ct-dh-left">
            <span class="ct-req-id" data-test="call-trace-request-id">{{ displayRequestId || '-' }}</span>
            <button
              v-if="displayRequestId"
              type="button"
              class="ct-btn ct-btn-xs"
              data-test="call-trace-copy"
              @click="copyRequestId"
            >
              {{ t('callTrace.drawer.copy') }}
            </button>
            <span v-if="trace && trace.status_code > 0" class="ct-pill" :class="statusPillClass(trace.status_code)">
              HTTP {{ trace.status_code }}
            </span>
            <span v-if="view && view.found && !view.expired" class="ct-pill" :class="view.redacted ? 'pill-purple' : 'pill-blue'" data-test="call-trace-role-badge">
              {{ view.redacted ? t('callTrace.drawer.roleTeam') : t('callTrace.drawer.rolePlatform') }}
            </span>
          </div>
          <div v-if="trace && view?.found && !view.expired" class="ct-tl-actions">
            <button type="button" class="ct-btn ct-btn-xs" data-test="call-trace-expand-all" @click="expandAllStages(true)">
              {{ t('callTrace.drawer.expandAll') }}
            </button>
            <button type="button" class="ct-btn ct-btn-xs" data-test="call-trace-only-abnormal" @click="expandAllStages(false)">
              {{ t('callTrace.drawer.onlyAbnormal') }}
            </button>
          </div>
        </div>
        <div v-if="trace && view?.found && !view.expired" class="ct-dh-meta">
          <span>
            {{ t('callTrace.drawer.time') }}:
            <strong class="text-fg">{{ formatDateTime(trace.created_at) || '-' }}</strong>
          </span>
          <span>
            {{ t('callTrace.drawer.model') }}:
            <strong class="ct-mono text-fg">{{ trace.requested_model || '-' }}</strong>
          </span>
          <span>
            {{ t('callTrace.drawer.totalMs') }}:
            <strong class="ct-mono ct-num text-fg">{{ trace.total_ms }}ms</strong>
          </span>
        </div>
      </div>

      <!-- Loading -->
      <GxSkeleton v-if="loading" height="220px" data-test="call-trace-loading" />

      <!-- 403 Forbidden -->
      <div v-else-if="forbidden" class="ct-empty-state" data-test="call-trace-forbidden">
        <h3>{{ t('callTrace.drawer.forbiddenTitle') }}</h3>
        <p>{{ t('callTrace.drawer.forbiddenDesc') }}</p>
      </div>

      <!-- Load failure -->
      <GxAlert v-else-if="loadError" type="warning" data-test="call-trace-error">
        <span>{{ t('callTrace.drawer.loadFailed', { message: loadError }) }}</span>
        <template #action>
          <GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton>
        </template>
      </GxAlert>

      <!-- Expired / Not Sampled -->
      <div v-else-if="view && (!view.found || view.expired || !trace)" class="ct-empty-state" data-test="call-trace-expired">
        <h3>{{ t('callTrace.drawer.expiredTitle') }}</h3>
        <p>{{ t('callTrace.drawer.expiredDesc', { days: view.retention_days || 7 }) }}</p>
      </div>

      <!-- Trace Content -->
      <template v-else-if="trace">
        <!-- Pure Timeline + Key Outcome Pills -->
        <div class="ct-timeline-card" data-test="call-trace-timeline">
          <div class="ct-tl-top">
            <div class="ct-tl-tags">
              <span
                v-for="(pill, idx) in trace.outcome_pills ?? []"
                :key="idx"
                class="ct-pill"
                :class="pillClass(pill.tone)"
              >
                {{ pill.text }}
              </span>
            </div>
            <span class="ct-mono ct-num text-caption text-fg-muted">
              {{ t('callTrace.drawer.timelineTotal', { ms: trace.total_ms }) }}
            </span>
          </div>
          <div v-if="(trace.timeline?.length ?? 0) > 0" class="ct-tl-bar">
            <div
              v-for="(seg, idx) in trace.timeline"
              :key="idx"
              class="ct-tl-seg"
              :style="{ width: `${segPercent(seg.ms)}%`, background: seg.color }"
              :title="`${seg.label}: ${seg.ms}ms`"
            />
          </div>
          <div v-if="(trace.timeline?.length ?? 0) > 0" class="ct-tl-legend">
            <span v-for="(seg, idx) in trace.timeline" :key="idx" class="ct-tl-leg-item">
              <span class="ct-dot" :style="{ background: seg.color }" />
              {{ seg.label }} <strong>{{ seg.ms }}ms</strong>
            </span>
          </div>
        </div>

        <!-- Stage 1 -->
        <section
          v-if="trace.stage1"
          class="ct-stage-card"
          :class="[toneClass(trace.stage1.tone), stageOpen(1) && 'expanded']"
          data-test="stage-card-1"
        >
          <button type="button" class="ct-stage-head" @click="toggleStage(1)">
            <div class="ct-stage-head-left">
              <span class="ct-stage-num">1</span>
              <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s1Title') }}</span>
              <span class="ct-stage-summary">{{ trace.stage1.summary }}</span>
            </div>
            <div class="ct-stage-head-right">
              <span class="ct-stage-ms">{{ trace.stage1.duration_ms }}ms</span>
              <span class="ct-chev">▶</span>
            </div>
          </button>
          <div class="ct-stage-body">
            <div class="ct-kv-grid">
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s1.reqModel') }}</div>
                <div class="ct-kv-v ct-mono">{{ trace.stage1.requested_model || '-' }}</div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s1.channelMapping') }}</div>
                <div class="ct-kv-v ct-mono">
                  {{ trace.stage1.channel_mapped ? trace.stage1.mapped_model : t('callTrace.drawer.s1.channelDirect') }}
                </div>
                <div class="ct-kv-sub">
                  {{ t('callTrace.drawer.s1.billingSource', { src: trace.stage1.billing_source || 'requested' }) }}
                </div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s1.composite') }}</div>
                <div class="ct-kv-v">
                  {{ trace.stage1.composite_matched ? t('callTrace.drawer.s1.compositeMatched') : t('callTrace.drawer.s1.compositeNone') }}
                </div>
                <div class="ct-kv-sub">
                  {{
                    view?.redacted && trace.stage1.composite_matched
                      ? t('callTrace.drawer.s1.compositeRedacted')
                      : trace.stage1.composite_detail || '-'
                  }}
                </div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s1.allowlist') }}</div>
                <div class="ct-kv-v">{{ trace.stage1.allowlist_status || '-' }}</div>
              </div>
            </div>
          </div>
        </section>

        <!-- Stage 2 -->
        <section
          v-if="trace.stage2"
          class="ct-stage-card"
          :class="[toneClass(trace.stage2.tone), stageOpen(2) && 'expanded']"
          data-test="stage-card-2"
        >
          <button type="button" class="ct-stage-head" @click="toggleStage(2)">
            <div class="ct-stage-head-left">
              <span class="ct-stage-num">2</span>
              <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s2Title') }}</span>
              <span class="ct-stage-summary">{{ trace.stage2.summary }}</span>
            </div>
            <div class="ct-stage-head-right">
              <span class="ct-stage-ms">{{ trace.stage2.duration_ms }}ms</span>
              <span class="ct-chev">▶</span>
            </div>
          </button>
          <div class="ct-stage-body">
            <div v-if="!trace.stage2.enabled" class="ct-notice-box">
              {{ t('callTrace.drawer.s2.disabledHint') }}
            </div>
            <div v-else class="ct-kv-grid">
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s2.moderation') }}</div>
                <div class="ct-kv-v">
                  {{ trace.stage2.moderation_action || '-' }}
                  <span class="font-normal text-fg-muted">({{ trace.stage2.moderation_mode || 'off' }})</span>
                </div>
                <div class="ct-kv-sub">{{ trace.stage2.moderation_detail || '-' }}</div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s2.promptGuard') }}</div>
                <div class="ct-kv-v">
                  {{ trace.stage2.prompt_guard_decision || '-' }}
                  <span class="font-normal text-fg-muted">({{ trace.stage2.prompt_guard_mode || 'off' }})</span>
                </div>
                <div class="ct-kv-sub">{{ trace.stage2.prompt_guard_detail || '-' }}</div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s2.cyberSession') }}</div>
                <div class="ct-kv-v">
                  {{ trace.stage2.cyber_session_blocked ? t('callTrace.drawer.s2.cyberBlocked') : t('callTrace.drawer.s2.cyberPass') }}
                </div>
                <div class="ct-kv-sub">rejectIfCyberSessionBlocked</div>
              </div>
            </div>
          </div>
        </section>

        <!-- Stage 3 -->
        <section
          v-if="trace.stage3"
          class="ct-stage-card"
          :class="[toneClass(trace.stage3.tone), stageOpen(3) && 'expanded']"
          data-test="stage-card-3"
        >
          <button type="button" class="ct-stage-head" @click="toggleStage(3)">
            <div class="ct-stage-head-left">
              <span class="ct-stage-num">3</span>
              <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s3Title') }}</span>
              <span class="ct-stage-summary">{{ trace.stage3.summary }}</span>
            </div>
            <div class="ct-stage-head-right">
              <span class="ct-stage-ms">{{ trace.stage3.duration_ms }}ms</span>
              <span class="ct-chev">▶</span>
            </div>
          </button>
          <div class="ct-stage-body">
            <div class="ct-kv-grid">
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s3.queue') }}</div>
                <div class="ct-kv-v ct-mono">{{ trace.stage3.queue_code || (trace.stage3.queue_id ? `#${trace.stage3.queue_id}` : '-') }}</div>
                <div class="ct-kv-sub">
                  {{ trace.stage3.is_vip ? t('callTrace.drawer.s3.vipTag') : t('callTrace.drawer.s3.normalTag') }}
                </div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s3.path') }}</div>
                <div class="ct-kv-v">
                  <span class="ct-pill" :class="pillClass(trace.stage3.path_tone || 'slate')">
                    {{ trace.stage3.path || '-' }}
                  </span>
                </div>
                <div class="ct-kv-sub">{{ trace.stage3.level || trace.stage3.mode || '-' }}</div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s3.wait') }}</div>
                <div class="ct-kv-v ct-mono ct-num">{{ trace.stage3.wait_ms }}ms / {{ trace.stage3.max_wait_ms ?? 0 }}ms</div>
                <div class="ct-kv-sub">{{ t('callTrace.drawer.s3.rank', { rank: trace.stage3.rank ?? 0 }) }}</div>
              </div>
              <div class="ct-kv-item">
                <div class="ct-kv-k">{{ t('callTrace.drawer.s3.overflow') }}</div>
                <div class="ct-kv-v text-caption">{{ trace.stage3.overflow_policy || '-' }}</div>
              </div>
            </div>

            <div v-if="hasStage3Meter(trace.stage3)" class="ct-meter-box">
              <div class="ct-meter-head">
                <span>
                  {{
                    t('callTrace.drawer.s3.meterTitle', {
                      u: trace.stage3.queue_used ?? 0,
                      min: trace.stage3.queue_min_slots ?? 0,
                      max: trace.stage3.queue_max_slots ?? 0
                    })
                  }}
                </span>
                <span class="text-fg-muted">
                  {{
                    t('callTrace.drawer.s3.poolTotal', {
                      uTotal: trace.stage3.pool_used ?? 0,
                      cm: trace.stage3.pool_capacity ?? 0
                    })
                  }}
                </span>
              </div>
              <div class="ct-meter-track">
                <div class="ct-meter-guaranteed" :style="{ width: `${meterPct(trace.stage3).guar}%` }" />
                <div
                  class="ct-meter-borrowed"
                  :style="{ left: `${meterPct(trace.stage3).min}%`, width: `${meterPct(trace.stage3).borrow}%` }"
                />
                <div class="ct-meter-marker" :style="{ left: `${meterPct(trace.stage3).min}%` }" />
              </div>
              <div class="ct-meter-foot">
                <span>{{ trace.stage3.hard_reserve_note || '' }}</span>
                <span>
                  <span class="ct-dot ct-dot-guaranteed" /> {{ t('callTrace.drawer.s3.guaranteed') }}
                  &nbsp;
                  <span class="ct-dot ct-dot-borrowed" /> {{ t('callTrace.drawer.s3.borrowed') }}
                </span>
              </div>
            </div>

            <div v-if="trace.stage3.billing_checked" class="ct-sub-strip" :class="trace.stage3.billing_ok ? 'ok' : 'err'">
              <span>
                <strong>{{ t('callTrace.drawer.s3.billingTitle') }}</strong>
                {{ trace.stage3.billing_detail || '-' }}
              </span>
              <span class="ct-pill" :class="trace.stage3.billing_ok ? 'pill-green' : 'pill-red'">
                {{ trace.stage3.billing_ok ? t('callTrace.drawer.s3.billingPass') : t('callTrace.drawer.s3.billingFail') }}
              </span>
            </div>
          </div>
        </section>

        <!-- Stage 4 -->
        <section
          v-if="trace.stage4 && activeRound"
          class="ct-stage-card"
          :class="[toneClass(trace.stage4.tone), stageOpen(4) && 'expanded']"
          data-test="stage-card-4"
        >
          <button type="button" class="ct-stage-head" @click="toggleStage(4)">
            <div class="ct-stage-head-left">
              <span class="ct-stage-num">4</span>
              <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s4Title') }}</span>
              <span class="ct-stage-summary">{{ trace.stage4.summary }}</span>
            </div>
            <div class="ct-stage-head-right">
              <span class="ct-stage-ms">{{ trace.stage4.duration_ms }}ms</span>
              <span class="ct-chev">▶</span>
            </div>
          </button>
          <div class="ct-stage-body">
            <div v-if="(trace.stage4.rounds?.length ?? 0) > 1" class="ct-round-tabs">
              <button
                v-for="(r, idx) in trace.stage4.rounds"
                :key="idx"
                type="button"
                class="ct-round-tab"
                :class="idx === safeRoundIdx && 'active'"
                :data-test="`round-tab-${idx}`"
                @click="activeRoundIdx = idx"
              >
                {{ r.label }}
              </button>
            </div>

            <div v-if="(activeRound.pipeline?.length ?? 0) > 0" class="ct-pipeline">
              <div
                v-for="(step, idx) in activeRound.pipeline"
                :key="idx"
                class="ct-pipe-step"
                :class="[step.hit && 'hit', step.final && 'final']"
              >
                <div class="ct-pipe-name">{{ step.name }}</div>
                <div class="ct-pipe-val">{{ step.val }}</div>
              </div>
            </div>

            <div class="ct-formula-bar">
              <span>
                <strong>{{ t('callTrace.drawer.s4.modeLabel') }}</strong>
                <span class="ct-pill pill-blue">{{ activeRound.mode }}</span>
              </span>
              <span class="ct-formula-code">{{ activeRound.formula }}</span>
            </div>

            <div v-if="view?.redacted" class="ct-notice-box" data-test="call-trace-team-redacted">
              {{ t('callTrace.drawer.s4.teamRedactedHint', { count: activeRound.candidate_count }) }}
            </div>
            <div v-else-if="(activeRound.candidates?.length ?? 0) > 0" class="gx-table-frame overflow-x-auto">
              <table class="gx-table gx-table-compact ct-cand-table">
                <thead>
                  <tr>
                    <th>{{ t('callTrace.drawer.s4.colStatus') }}</th>
                    <th>{{ t('callTrace.drawer.s4.colAccount') }}</th>
                    <th>{{ t('callTrace.drawer.s4.colPrio') }}</th>
                    <th>{{ modeColHeaders(activeRound.mode)[0] }}</th>
                    <th>{{ modeColHeaders(activeRound.mode)[1] }}</th>
                    <th>{{ t('callTrace.drawer.s4.colReason') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="(cand, idx) in activeRound.candidates"
                    :key="idx"
                    :class="candRowClass(cand.status)"
                  >
                    <td>
                      <span class="ct-pill" :class="candPillClass(cand.status)">
                        {{ candStatusLabel(cand.status) }}
                      </span>
                    </td>
                    <td class="ct-mono font-semibold">{{ cand.account_name }}</td>
                    <td class="whitespace-nowrap">{{ cand.priority }}</td>
                    <td class="ct-mono">{{ cand.metric1 }}</td>
                    <td class="ct-mono">{{ cand.metric2 }}</td>
                    <td>{{ cand.reason }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </section>

        <!-- Stage 5 -->
        <section
          v-if="trace.stage5"
          class="ct-stage-card"
          :class="[toneClass(trace.stage5.tone), stageOpen(5) && 'expanded']"
          data-test="stage-card-5"
        >
          <button type="button" class="ct-stage-head" @click="toggleStage(5)">
            <div class="ct-stage-head-left">
              <span class="ct-stage-num">5</span>
              <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s5Title') }}</span>
              <span class="ct-stage-summary">{{ trace.stage5.summary }}</span>
            </div>
            <div class="ct-stage-head-right">
              <span class="ct-stage-ms">{{ trace.stage5.duration_ms }}ms</span>
              <span class="ct-chev">▶</span>
            </div>
          </button>
          <div class="ct-stage-body">
            <div class="ct-attempt-list">
              <div
                v-for="att in trace.stage5.attempts ?? []"
                :key="att.index"
                class="ct-attempt-card"
                :class="attemptCardClass(att.kind)"
              >
                <div v-if="att.banner" class="ct-att-banner">↪ {{ att.banner }}</div>
                <div class="ct-att-head">
                  <div class="ct-att-head-left">
                    <strong>Attempt #{{ att.index }}</strong>
                    <span class="ct-pill" :class="poolPillClass(att.pool)">{{ att.pool }}</span>
                    <span class="ct-mono font-semibold">{{ att.account_name }}</span>
                  </div>
                  <span class="ct-pill" :class="attemptPillClass(att.kind)">{{ att.http_status }}</span>
                </div>
                <div class="ct-att-body">
                  <div class="ct-att-metrics">
                    <div>
                      <div class="ct-att-mk">{{ t('callTrace.drawer.s5.upstreamModel') }}</div>
                      <div class="ct-att-mv ct-mono">{{ att.upstream_model || '-' }}</div>
                    </div>
                    <div>
                      <div class="ct-att-mk">{{ t('callTrace.drawer.s5.endpoint') }}</div>
                      <div class="ct-att-mv ct-mono">{{ att.endpoint || '-' }}</div>
                    </div>
                    <div>
                      <div class="ct-att-mk">{{ t('callTrace.drawer.s5.latency') }}</div>
                      <div class="ct-att-mv ct-mono ct-num">
                        {{ att.ttft_ms != null ? `${att.ttft_ms}ms` : '-' }} /
                        {{ att.stream_ms != null ? `${att.stream_ms}ms` : '-' }} /
                        {{ att.total_ms }}ms
                      </div>
                    </div>
                    <div>
                      <div class="ct-att-mk">{{ t('callTrace.drawer.s5.cyberPolicy') }}</div>
                      <div class="ct-att-mv">{{ att.cyber_policy || '-' }}</div>
                    </div>
                  </div>
                </div>
                <div class="ct-att-decision" :class="decisionClass(att.decision_tone)">
                  <span><strong>{{ att.decision_title }}</strong> · {{ att.decision_detail }}</span>
                </div>
              </div>
            </div>
          </div>
        </section>

        <!-- Short-circuit banner -->
        <div v-if="trace.short_circuit" class="ct-short-circuit" data-test="call-trace-short-circuit">
          ⏹ {{ t('callTrace.drawer.shortCircuit', { msg: trace.short_circuit }) }}
        </div>
      </template>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import {
  getCallTrace,
  normalizeTraceRequestId,
  type CallTraceStage3,
  type CallTraceView
} from '@/api/callTrace'
import { errorKey, errorMessage } from '@/api/errors'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, useToast } from '@/components/base'
import { formatDateTime } from '@/components/house'

const props = defineProps<{
  show: boolean
  requestId: string
  scope: 'platform' | 'team'
}>()

const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const toast = useToast()

const loading = ref(false)
const forbidden = ref(false)
const loadError = ref('')
const view = ref<CallTraceView | null>(null)
const activeRoundIdx = ref(0)
const stageOverrides = reactive<Record<number, boolean>>({})

let seq = 0
let controller: AbortController | null = null

const displayRequestId = computed(() => normalizeTraceRequestId(props.requestId))
const trace = computed(() => view.value?.trace ?? null)

const safeRoundIdx = computed(() => {
  const len = trace.value?.stage4?.rounds?.length ?? 0
  if (len === 0) return 0
  return Math.min(activeRoundIdx.value, len - 1)
})

const activeRound = computed(() => trace.value?.stage4?.rounds?.[safeRoundIdx.value] ?? null)

function defaultStageExpanded(num: number): boolean {
  const tr = trace.value
  if (!tr) return false
  switch (num) {
    case 1:
      return tr.stage1?.tone === 'warn' || tr.stage1?.tone === 'err'
    case 2:
      return tr.stage2?.tone === 'warn' || tr.stage2?.tone === 'err' || tr.stage2?.cyber_session_blocked === true
    case 3:
      return (
        tr.stage3?.tone === 'warn' ||
        tr.stage3?.tone === 'err' ||
        (tr.stage3?.wait_ms ?? 0) > 0 ||
        (tr.stage3?.billing_checked === true && tr.stage3?.billing_ok === false)
      )
    case 4:
      return (
        tr.stage4?.tone === 'warn' ||
        tr.stage4?.tone === 'err' ||
        (tr.stage4?.rounds?.length ?? 0) > 1 ||
        !!tr.stage4?.rounds?.some((r) => r.soft_drift_sticky || r.ttft_p99_overflow)
      )
    case 5:
      return (
        tr.stage5?.tone === 'warn' ||
        tr.stage5?.tone === 'err' ||
        (tr.stage5?.attempts?.length ?? 0) > 1 ||
        !!tr.stage5?.attempts?.some((a) => a.kind !== 'ok')
      )
    default:
      return false
  }
}

function stageOpen(num: number): boolean {
  if (num in stageOverrides) return stageOverrides[num]
  return defaultStageExpanded(num)
}

function toggleStage(num: number): void {
  stageOverrides[num] = !stageOpen(num)
}

function expandAllStages(all: boolean): void {
  for (const num of [1, 2, 3, 4, 5]) {
    stageOverrides[num] = all ? true : defaultStageExpanded(num)
  }
}

function resetOverrides(): void {
  for (const k of Object.keys(stageOverrides)) delete stageOverrides[Number(k)]
}

async function load(): Promise<void> {
  const rid = displayRequestId.value
  if (!props.show || !rid) return
  controller?.abort()
  const mine = (controller = new AbortController())
  const cur = ++seq
  loading.value = true
  forbidden.value = false
  loadError.value = ''
  view.value = null
  activeRoundIdx.value = 0
  resetOverrides()
  try {
    const res = await getCallTrace(rid, props.scope, mine.signal)
    if (mine.signal.aborted || cur !== seq) return
    view.value = res
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e) || cur !== seq) return
    const status = (e as Partial<ApiError> | null)?.status
    const key = errorKey(e)
    if (status === 403 || key === 'GATEX_CALL_TRACE_FORBIDDEN' || key === 'GATEX_NOT_TEAM_ADMIN') {
      forbidden.value = true
    } else {
      loadError.value = errorMessage(e)
    }
  } finally {
    if (cur === seq) loading.value = false
    if (controller === mine) controller = null
  }
}

watch(
  () => [props.show, props.requestId, props.scope] as const,
  ([open]) => {
    if (open) {
      void load()
    } else {
      controller?.abort()
      controller = null
    }
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  controller?.abort()
  controller = null
})

async function copyRequestId(): Promise<void> {
  const id = displayRequestId.value
  if (!id) return
  try {
    await navigator.clipboard?.writeText(id)
  } catch {
    /* ignore clipboard unavailability */
  }
  toast.success(t('callTrace.drawer.copied', { id }))
}

const totalTimelineMs = computed(() => {
  const segs = trace.value?.timeline ?? []
  const sum = segs.reduce((acc, s) => acc + Math.max(0, s.ms), 0)
  return Math.max(1, sum)
})

function segPercent(ms: number): number {
  return Math.max(2, (Math.max(0, ms) / totalTimelineMs.value) * 100)
}

function hasStage3Meter(s3: CallTraceStage3): boolean {
  return (s3.queue_max_slots ?? 0) > 0 || (s3.pool_capacity ?? 0) > 0
}

function meterPct(s3: CallTraceStage3): { min: number; guar: number; borrow: number } {
  const max = Math.max(1, s3.queue_max_slots ?? 0)
  const minSlots = s3.queue_min_slots ?? 0
  const used = s3.queue_used ?? 0
  const min = Math.min(100, (minSlots / max) * 100)
  const guar = Math.min(min, (Math.min(used, minSlots) / max) * 100)
  const borrow = used > minSlots ? Math.min(100 - min, ((used - minSlots) / max) * 100) : 0
  return { min, guar, borrow }
}

function modeColHeaders(mode: string): [string, string] {
  if (mode === 'ModeTTFT') return [t('callTrace.drawer.s4.col1.ttft'), t('callTrace.drawer.s4.col2.latency')]
  if (mode === 'ModeTPOT') return [t('callTrace.drawer.s4.col1.tpot'), t('callTrace.drawer.s4.col2.latency')]
  if (mode === 'ModeWeight') return [t('callTrace.drawer.s4.col1.weight'), t('callTrace.drawer.s4.col2.weight')]
  return [t('callTrace.drawer.s4.col1.def'), t('callTrace.drawer.s4.col2.def')]
}

function pillClass(tone: string): string {
  switch (tone) {
    case 'green':
      return 'pill-green'
    case 'amber':
      return 'pill-amber'
    case 'red':
      return 'pill-red'
    case 'blue':
      return 'pill-blue'
    case 'purple':
      return 'pill-purple'
    default:
      return 'pill-slate'
  }
}

function statusPillClass(status: number): string {
  if (status === 499) return 'pill-slate'
  if (status === 429 || status === 402) return 'pill-amber'
  if (status >= 400) return 'pill-red'
  return 'pill-green'
}

function toneClass(tone: string): string {
  if (tone === 'err') return 'tone-err'
  if (tone === 'warn') return 'tone-warn'
  return 'tone-ok'
}

function candRowClass(status: string): string {
  if (status === 'selected') return 'cand-row-selected'
  if (status === 'excluded') return 'cand-row-excluded'
  return ''
}

function candPillClass(status: string): string {
  if (status === 'selected') return 'pill-green'
  if (status === 'excluded') return 'pill-red'
  return 'pill-slate'
}

function candStatusLabel(status: string): string {
  if (status === 'selected') return t('callTrace.drawer.s4.statusSelected')
  if (status === 'excluded') return t('callTrace.drawer.s4.statusExcluded')
  return t('callTrace.drawer.s4.statusBackup')
}

function attemptCardClass(kind: string): string {
  if (kind === 'ok') return 'att-ok'
  if (kind === 'veto') return 'att-veto'
  if (kind === 'cancel') return 'att-cancel'
  return 'att-fail'
}

function attemptPillClass(kind: string): string {
  if (kind === 'ok') return 'pill-green'
  if (kind === 'veto') return 'pill-amber'
  if (kind === 'cancel') return 'pill-slate'
  return 'pill-red'
}

function poolPillClass(pool: string): string {
  if (pool.includes('跨模型')) return 'pill-purple'
  if (pool.includes('备源')) return 'pill-amber'
  return 'pill-blue'
}

function decisionClass(tone: string): string {
  if (tone === 'ok') return 'dec-ok'
  if (tone === 'retry') return 'dec-retry'
  if (tone === 'cancel') return 'dec-cancel'
  return 'dec-stop'
}
</script>

<style scoped>
.ct-root {
  font-size: 13px;
  color: var(--text);
}

.ct-mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; }
.ct-num { font-variant-numeric: tabular-nums; }

.ct-header-card,
.ct-timeline-card,
.ct-stage-card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
}

.ct-header-card { padding: 12px 14px; }
.ct-dh-row1 { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
.ct-dh-left { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.ct-req-id { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 14px; font-weight: 700; }
.ct-tl-actions { display: flex; align-items: center; gap: 6px; }
.ct-dh-meta { margin-top: 8px; display: flex; align-items: center; gap: 16px; flex-wrap: wrap; font-size: 12px; color: var(--text-muted); }

.ct-btn {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--border-primary);
  background: var(--surface);
  color: var(--text);
  border-radius: 6px;
  cursor: pointer;
  font-weight: 500;
}
.ct-btn:hover { background: var(--surface-2); }
.ct-btn-xs { padding: 3px 8px; font-size: 11.5px; }

.ct-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 500;
  white-space: nowrap;
  border: 1px solid transparent;
}
.pill-green { background: var(--color-success-bg); color: var(--color-success-text); border-color: var(--color-success-border); }
.pill-amber { background: var(--color-warning-bg); color: var(--color-warning-text); border-color: var(--color-warning-border); }
.pill-red { background: var(--color-error-bg); color: var(--color-error-text); border-color: var(--color-error-border); }
.pill-blue { background: var(--color-primary-bg); color: var(--color-primary); border-color: var(--color-primary-border); }
.pill-purple { background: var(--color-info-bg); color: var(--color-info-text); border-color: var(--color-info-border); }
.pill-slate { background: var(--color-fill-tertiary); color: var(--color-text-secondary); border-color: var(--border); }

.ct-timeline-card { padding: 14px 16px; }
.ct-tl-top { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
.ct-tl-tags { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.ct-tl-bar { height: 10px; border-radius: 999px; background: var(--color-fill-tertiary); overflow: hidden; display: flex; width: 100%; gap: 1px; }
.ct-tl-seg { height: 100%; min-width: 4px; }
.ct-tl-legend { margin-top: 9px; display: flex; align-items: center; gap: 14px; flex-wrap: wrap; font-size: 12px; color: var(--color-text-secondary); }
.ct-tl-leg-item { display: inline-flex; align-items: center; gap: 5px; font-variant-numeric: tabular-nums; }
.ct-dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; flex-shrink: 0; }
.ct-dot-guaranteed { background: var(--color-success); }
.ct-dot-borrowed { background: var(--color-warning); }

.ct-stage-card { overflow: hidden; }
.ct-stage-card.tone-ok { border-left: 3px solid var(--color-success); }
.ct-stage-card.tone-warn { border-left: 3px solid var(--color-warning); }
.ct-stage-card.tone-err { border-left: 3px solid var(--color-error); }

.ct-stage-head {
  width: 100%;
  border: none;
  background: var(--surface);
  padding: 11px 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  cursor: pointer;
  text-align: left;
}
.ct-stage-head:hover { background: var(--surface-2); }
.ct-stage-head-left { display: flex; align-items: center; gap: 9px; min-width: 0; flex-wrap: wrap; }
.ct-stage-num {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--color-primary);
  color: var(--color-text-light-solid);
  font-size: 12px;
  font-weight: 700;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.ct-stage-card.tone-ok .ct-stage-num { background: var(--color-success); }
.ct-stage-card.tone-warn .ct-stage-num { background: var(--color-warning); }
.ct-stage-card.tone-err .ct-stage-num { background: var(--color-error); }
.ct-stage-title { font-size: 13.5px; font-weight: 600; color: var(--text); white-space: nowrap; }
.ct-stage-summary { font-size: 12px; color: var(--text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 440px; }
.ct-stage-head-right { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.ct-stage-ms { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 11.5px; color: var(--text-muted); }
.ct-chev { font-size: 11px; color: var(--text-muted); transition: transform 0.15s; display: inline-block; }
.ct-stage-card.expanded .ct-chev { transform: rotate(90deg); }

.ct-stage-body { display: none; padding: 12px 16px 15px; border-top: 1px solid var(--border); background: var(--surface); }
.ct-stage-card.expanded .ct-stage-body { display: block; }

.ct-kv-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(175px, 1fr)); gap: 10px 14px; }
.ct-kv-item { background: var(--surface-2); border: 1px solid var(--border); border-radius: 6px; padding: 8px 10px; }
.ct-kv-k { font-size: 11px; color: var(--text-muted); margin-bottom: 3px; }
.ct-kv-v { font-size: 12.5px; font-weight: 600; color: var(--text); word-break: break-word; }
.ct-kv-sub { font-size: 11px; color: var(--text-muted); margin-top: 2px; }

.ct-meter-box { margin-top: 10px; padding: 10px 12px; background: var(--surface-2); border: 1px solid var(--border); border-radius: 6px; }
.ct-meter-head { display: flex; justify-content: space-between; align-items: center; font-size: 12px; margin-bottom: 6px; flex-wrap: wrap; gap: 6px; }
.ct-meter-track { height: 10px; background: var(--color-fill-secondary); border-radius: 999px; position: relative; overflow: hidden; }
.ct-meter-guaranteed { position: absolute; left: 0; top: 0; bottom: 0; background: var(--color-success); }
.ct-meter-borrowed { position: absolute; top: 0; bottom: 0; background: var(--color-warning); }
.ct-meter-marker { position: absolute; top: -2px; bottom: -2px; width: 2px; background: var(--text); }
.ct-meter-foot { margin-top: 6px; display: flex; justify-content: space-between; font-size: 11.5px; color: var(--text-muted); flex-wrap: wrap; gap: 8px; }

.ct-sub-strip { margin-top: 10px; padding: 8px 11px; border-radius: 6px; border: 1px solid var(--border); display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; font-size: 12px; }
.ct-sub-strip.ok { background: var(--color-success-bg); border-color: var(--color-success-border); color: var(--color-success-text); }
.ct-sub-strip.err { background: var(--color-error-bg); border-color: var(--color-error-border); color: var(--color-error-text); }

.ct-round-tabs { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; margin-bottom: 10px; }
.ct-round-tab { border: 1px solid var(--border-primary); background: var(--surface-2); color: var(--color-text-secondary); padding: 5px 10px; border-radius: 7px; font-size: 12px; font-weight: 500; cursor: pointer; }
.ct-round-tab.active { background: var(--color-primary-bg); border-color: var(--color-primary); color: var(--color-primary); font-weight: 600; }

.ct-pipeline { display: flex; align-items: stretch; gap: 6px; flex-wrap: wrap; margin-bottom: 10px; }
.ct-pipe-step { flex: 1 1 110px; background: var(--surface-2); border: 1px solid var(--border); border-radius: 6px; padding: 6px 8px; font-size: 11.5px; }
.ct-pipe-step.hit { background: var(--color-warning-bg); border-color: var(--color-warning-border); }
.ct-pipe-step.final { background: var(--color-primary-bg); border-color: var(--color-primary-border); }
.ct-pipe-name { color: var(--text-muted); font-size: 11px; }
.ct-pipe-val { font-weight: 600; color: var(--text); margin-top: 2px; }

.ct-formula-bar { padding: 7px 10px; background: var(--surface-2); border: 1px dashed var(--border-primary); border-radius: 6px; font-size: 12px; color: var(--color-text-secondary); margin-bottom: 10px; display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
.ct-formula-code { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 11.5px; color: var(--text); }

.ct-cand-table { font-size: 12px; }
.ct-cand-table > tbody > tr.cand-row-selected > td { background: var(--color-success-bg); }
.ct-cand-table > tbody > tr.cand-row-excluded > td { background: var(--color-fill-quaternary); color: var(--text-muted); }

.ct-attempt-list > * + * { margin-top: 10px; }
.ct-attempt-card { border: 1px solid var(--border); border-radius: 8px; overflow: hidden; background: var(--surface); }
.ct-attempt-card.att-ok { border-color: var(--color-success-border); }
.ct-attempt-card.att-fail { border-color: var(--color-error-border); }
.ct-attempt-card.att-veto { border-color: var(--color-warning-border); }
.ct-attempt-card.att-cancel { border-color: var(--border-primary); }

.ct-att-banner { padding: 6px 12px; font-size: 11.5px; background: var(--color-info-bg); color: var(--color-info-text); border-bottom: 1px solid var(--color-info-border); }
.ct-att-head { padding: 9px 12px; background: var(--surface-2); border-bottom: 1px solid var(--border); display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
.ct-att-head-left { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; }
.ct-att-body { padding: 10px 12px; }
.ct-att-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(145px, 1fr)); gap: 8px; }
.ct-att-mk { font-size: 11px; color: var(--text-muted); }
.ct-att-mv { font-size: 12px; font-weight: 600; color: var(--text); margin-top: 1px; }

.ct-att-decision { padding: 8px 12px; border-top: 1px solid var(--border); font-size: 12px; }
.ct-att-decision.dec-ok { background: var(--color-success-bg); color: var(--color-success-text); }
.ct-att-decision.dec-retry { background: var(--color-warning-bg); color: var(--color-warning-text); }
.ct-att-decision.dec-stop { background: var(--color-error-bg); color: var(--color-error-text); }
.ct-att-decision.dec-cancel { background: var(--color-fill-tertiary); color: var(--color-text-secondary); }

.ct-short-circuit { padding: 10px 14px; border-radius: 6px; background: var(--color-fill-tertiary); border: 1px dashed var(--border-primary); color: var(--color-text-secondary); font-size: 12px; }
.ct-notice-box { padding: 12px 14px; border-radius: 6px; background: var(--surface-2); border: 1px solid var(--border); color: var(--color-text-secondary); font-size: 12.5px; }
.ct-empty-state { background: var(--surface); border: 1px solid var(--border); border-radius: 10px; padding: 36px 24px; text-align: center; color: var(--color-text-secondary); }
.ct-empty-state h3 { font-size: 15px; font-weight: 600; color: var(--text); margin-bottom: 6px; }
.ct-empty-state p { font-size: 12.5px; color: var(--text-muted); max-width: 460px; margin: 0 auto; }
</style>
