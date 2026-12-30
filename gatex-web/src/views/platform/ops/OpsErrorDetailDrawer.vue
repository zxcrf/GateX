<template>
  <GxDrawer :show="show" :title="id ? t('ops.detail.titleWithId', { id }) : t('ops.detail.title')" size="lg" @close="emit('close')">
    <div class="space-y-4" data-test="ops-error-detail">
      <GxSkeleton v-if="loading" height="160px" />
      <PanelError v-else-if="error" :message="error" data-test="ops-detail-error" @retry="load" />
      <template v-else-if="detail">
        <KeyValue :items="meta" label-width="110px" data-test="ops-detail-meta">
          <template #value-request_id>
            <span class="flex items-center gap-2"><code class="break-all font-mono text-caption" data-test="ops-detail-request-id">{{ requestId || '-' }}</code><CopyButton v-if="requestId" :value="requestId" /></span>
          </template>
          <template #value-status><GxTag :tone="statusTone(detail.status_code)">{{ detail.status_code }}</GxTag></template>
          <template #value-upstream_status><GxTag :tone="statusTone(detail.upstream_status_code)">{{ detail.upstream_status_code }}</GxTag></template>
          <template #value-user><PersonCell :id="detail.user_id" :email="detail.user_email" :people="people.people.value" /></template>
          <template #value-model>
            <span v-if="hasModelMapping(detail)" class="font-mono">{{ detail.requested_model }} <span class="text-fg-muted">→</span> {{ detail.upstream_model }}</span>
            <span v-else>{{ displayModel(detail) || '-' }}</span>
          </template>
        </KeyValue>

        <p v-if="people.failed.value && kind === 'request'" class="text-caption text-fg-muted" data-test="ops-who-failed">{{ t('usage.resolveFailed') }}</p>

        <GxAlert v-if="cause" type="warning" :title="t('ops.detail.rootCause')" data-test="ops-detail-cause">
          <p class="break-words">{{ cause }}</p>
        </GxAlert>

        <section data-test="ops-detail-payloads">
          <h4 class="gx-card-title mb-2">{{ t('ops.detail.payloads') }}</h4>
          <p v-if="sections.length === 0" class="text-body text-fg-muted">{{ t('chart.noData') }}</p>
          <div v-for="s in sections" :key="s.key" class="mb-3">
            <p class="mb-1 text-caption text-fg-muted">{{ t(`ops.detail.payload.${s.key}`) }}</p>
            <pre class="max-h-[360px] overflow-auto rounded border border-border bg-canvas p-3 font-mono text-caption text-fg" data-test="ops-detail-payload"><code>{{ pretty(s.value) }}</code></pre>
          </div>
        </section>

        <!-- The upstream calls behind a failed request (a request error only) -->
        <section v-if="kind === 'request'" data-test="ops-detail-related">
          <h4 class="gx-card-title mb-2">{{ t('ops.errors.upstream') }}</h4>
          <GxSkeleton v-if="relatedLoading" height="48px" />
          <p v-else-if="relatedError" class="gx-form-error" data-test="ops-related-error">{{ relatedError }}</p>
          <p v-else-if="related.length === 0" class="text-body text-fg-muted" data-test="ops-related-empty">{{ t('chart.noData') }}</p>
          <ul v-else class="space-y-2">
            <li v-for="(ev, i) in related" :key="ev.id" class="rounded border border-border p-3" data-test="ops-related">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="text-body font-medium text-fg">#{{ i + 1 }} <span v-if="ev.type" class="ml-2 font-mono text-caption text-fg-muted">{{ ev.type }}</span></span>
                <span class="flex items-center gap-2">
                  <!-- Each upstream call: what the upstream answered, and what the client got for the request. -->
                  <GxTag v-if="ev.upstream_status_code" :tone="statusTone(ev.upstream_status_code)" :title="t('ops.detail.upstreamStatus')" data-test="ops-related-upstream-status">{{ t('ops.detail.upstreamShort') }} {{ ev.upstream_status_code }}</GxTag>
                  <GxTag :tone="statusTone(ev.status_code)" :title="t('ops.detail.clientStatus')" data-test="ops-related-client-status">{{ t('ops.detail.clientShort') }} {{ ev.status_code }}</GxTag>
                  <GxButton size="sm" variant="link" :disabled="!upstreamPreview(ev)" data-test="ops-related-toggle" @click="toggle(ev.id)">{{ opened.has(ev.id) ? t('ops.detail.collapse') : t('ops.detail.expand') }}</GxButton>
                </span>
              </div>
              <p class="mt-1 text-caption text-fg-muted">{{ ev.account_name || (ev.account_id ? `#${ev.account_id}` : '') }}<template v-if="ev.request_id"> · <code class="font-mono">{{ ev.request_id }}</code></template></p>
              <p v-if="ev.message" class="mt-1 break-words text-body text-fg">{{ ev.message }}</p>
              <pre v-if="opened.has(ev.id)" class="mt-2 max-h-[240px] overflow-auto rounded border border-border bg-canvas p-3 font-mono text-caption text-fg" data-test="ops-related-body"><code>{{ pretty(upstreamPreview(ev)) }}</code></pre>
            </li>
          </ul>
        </section>
      </template>

      <!-- The stored request and response of the failed call (the request log), read when the drawer opens. -->
      <div v-if="bodyShown" class="border-t border-border pt-4" data-test="ops-call-body">
        <CallBodySections :state="body.state" @retry="body.retry" />
      </div>
    </div>
    <template v-if="gatewayId" #footer>
      <RouterLink :to="usageLink" class="gx-btn gx-btn-md gx-btn-default" data-test="ops-detail-usage" @click="emit('close')">{{ t('ops.detail.toUsage') }}</RouterLink>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { errorKey, errorMessage } from '@/api/errors'
import { getOpsError, listOpsRelatedUpstreamErrors, type OpsErrorDetail, type OpsErrorKind } from '@/api/ops'
import { getErrorRecordBody } from '@/api/usageRecords'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, GxTag } from '@/components/base'
import { CopyButton, formatDateTime, KeyValue, type KeyValueItem } from '@/components/house'
import { useSessionStore } from '@/stores/session'
import PanelError from '@/views/dashboard/PanelError.vue'
import { useCallBody } from '@/views/usage/callBody'
import CallBodySections from '@/views/usage/CallBodySections.vue'
import { displayModel, hasModelMapping, payloadSections, pretty, rootCause, upstreamPreview } from './errorDetail'
import PersonCell from './PersonCell.vue'
import { useOpsPeople } from './people'
import { usageLinkOf } from './usageLink'

/**
 * 错误详情 (read only): what the page knows of one failure: who and what, the root cause, the payloads the
 * client and the upstream returned (as kept: monospaced, indented when JSON), and for a request error the upstream
 * calls behind it, each with its own body to unfold. Under them, while the request log is on, the stored request
 * and response of the call as 调用明细 shows them (GET /gatex/team/error-records/:id/body with this row's id:
 * request and upstream errors are both ops_error_logs rows), read when the drawer opens; every successful read
 * is audited. A gateway request id also leads to the call list.
 */
const props = defineProps<{ show: boolean; kind: OpsErrorKind; id: number | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'refused'): void }>()
const { t } = useI18n()
const people = useOpsPeople()

const detail = ref<OpsErrorDetail | null>(null)
const loading = ref(false)
const error = ref('')
const related = ref<OpsErrorDetail[]>([])
const relatedLoading = ref(false)
const relatedError = ref('')
const opened = ref(new Set<number>())

/** What is shown and copied: the gateway's request id, else the client's own. */
const requestId = computed(() => detail.value?.request_id || detail.value?.client_request_id || '')
/** Only the gateway's own id is what 调用明细 filters on; a client's id would find nothing there, so it is not made a link. */
const gatewayId = computed(() => detail.value?.request_id || '')
const cause = computed(() => rootCause(detail.value))
const sections = computed(() => payloadSections(detail.value))
const usageLink = computed(() => usageLinkOf(gatewayId.value, detail.value?.created_at))
const statusTone = (code: number | null | undefined): 'danger' | 'warning' | 'neutral' => ((code ?? 0) >= 500 ? 'danger' : (code ?? 0) >= 400 ? 'warning' : 'neutral')

const meta = computed<KeyValueItem[]>(() => {
  const d = detail.value
  if (!d) return []
  const requestKind = props.kind === 'request'
  const requestType = ({ 1: t('ops.detail.sync'), 2: t('ops.detail.stream'), 3: 'WebSocket' } as Record<number, string>)[d.request_type ?? 0] ?? t('ops.detail.unknownType')
  return [
    { key: 'request_id', label: t('ops.detail.requestId') },
    { key: 'time', label: t('usage.col.time'), value: formatDateTime(d.created_at) },
    requestKind ? { key: 'user', label: t('usage.col.user') } : { key: 'account', label: t('usage.col.account'), value: d.account_name || (d.account_id ? `#${d.account_id}` : '-') },
    { key: 'platform', label: t('ops.platform'), value: d.platform || '-' },
    { key: 'group', label: t('ops.group'), value: d.group_name || (d.group_id ? `#${d.group_id}` : '-') },
    { key: 'model', label: t('usage.col.model') },
    { key: 'inbound', label: t('ops.detail.inbound'), value: d.inbound_endpoint || '-' },
    { key: 'upstream_endpoint', label: t('ops.detail.upstreamEndpoint'), value: d.upstream_endpoint || '-' },
    // status_code is what the gateway answered the client; the upstream's own answer is a line of its own whenever one was recorded.
    { key: 'status', label: t('ops.detail.clientStatus') },
    ...(d.upstream_status_code ? [{ key: 'upstream_status', label: t('ops.detail.upstreamStatus') }] : []),
    { key: 'phase', label: t('ops.errors.phase'), value: `${d.phase || '-'}${d.type ? ` · ${d.type}` : ''}` },
    { key: 'owner', label: t('ops.errors.owner'), value: d.error_owner || '-' },
    { key: 'type', label: t('ops.detail.requestType'), value: requestType },
    ...(d.api_key_prefix ? [{ key: 'prefix', label: t('ops.detail.keyPrefix'), value: d.api_key_prefix }] : []),
    // Where the time went: only what the gateway measured (a number; a missing one is not a zero).
    ...(
      [
        ['auth', d.auth_latency_ms],
        ['routing', d.routing_latency_ms],
        ['upstream', d.upstream_latency_ms],
        ['response', d.response_latency_ms],
        ['ttft', d.time_to_first_token_ms]
      ] as Array<[string, number | null | undefined]>
    )
      .filter(([, v]) => typeof v === 'number' && Number.isFinite(v))
      .map(([k, v]) => ({ key: `latency_${k}`, label: t(`ops.detail.latency.${k}`), value: `${v} ms` }))
  ]
})

let controller: AbortController | null = null
async function load(): Promise<void> {
  if (!props.show || !props.id) return
  controller?.abort()
  const mine = (controller = new AbortController())
  detail.value = null
  related.value = []
  opened.value = new Set()
  loading.value = true
  error.value = ''
  relatedError.value = ''
  try {
    const d = await getOpsError(props.kind, props.id, mine.signal)
    if (mine.signal.aborted) return
    detail.value = d
    if (props.kind === 'request') {
      void people.resolve([d.user_id], mine.signal)
      relatedLoading.value = true
      listOpsRelatedUpstreamErrors(props.id, mine.signal).then(
        (items) => {
          if (mine.signal.aborted) return
          related.value = items
          relatedLoading.value = false
        },
        (e) => {
          if (mine.signal.aborted || axios.isCancel(e)) return
          if (errorKey(e) === 'OPS_DISABLED') emit('refused')
          relatedError.value = errorMessage(e)
          relatedLoading.value = false
        }
      )
    }
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    // The page's own switch is off after all: the page goes to its off state.
    if (errorKey(e) === 'OPS_DISABLED') emit('refused')
    error.value = errorMessage(e)
  }
  if (!mine.signal.aborted) loading.value = false
}

function toggle(id: number): void {
  const next = new Set(opened.value)
  if (!next.delete(id)) next.add(id)
  opened.value = next
}

/*
 * The stored request and response: one read per opened row, apart from the detail (a retry of the detail does not
 * read the body again); the platform administrator may read any row's. Closing the drawer drops it.
 */
const session = useSessionStore()
const body = useCallBody()
const bodyShown = ref(false)
watch(
  () => [props.show, props.id] as const,
  ([open, id]) => {
    bodyShown.value = open && !!id && session.member?.request_log?.enabled === true
    if (bodyShown.value && id) body.open((signal) => getErrorRecordBody(id, signal))
    else body.close()
  },
  { immediate: true }
)

watch(() => [props.show, props.id, props.kind] as const, () => void load(), { immediate: true })
onBeforeUnmount(() => controller?.abort())
</script>
