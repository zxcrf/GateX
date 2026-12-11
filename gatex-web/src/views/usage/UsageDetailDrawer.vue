<template>
  <GxDrawer :show="show" :title="title" :width="720" @close="emit('close')">
    <div v-if="shown" class="space-y-6" data-test="usage-detail-body">
      <GxAlert v-if="failed" type="warning" data-test="usage-detail-failed">{{ t('usage.detailFailed') }}</GxAlert>

      <!-- AIStack 基本信息: a two-column grid of "label：value" on the canvas grey, then every other fact of the record. -->
      <section data-test="call-basic">
        <h3 class="mb-2 text-emphasis font-semibold text-fg">{{ t('usage.body.basic') }}</h3>
        <div class="grid grid-cols-2 gap-4 rounded-md bg-canvas p-4 text-body" data-test="call-basic-grid">
          <div v-for="item in basic" :key="item.key" class="min-w-0" :data-key="item.key" data-test="basic-item">
            <span class="text-fg-muted">{{ item.label }}：</span>
            <!-- The conversation of the call opens from its session id (会话 view). -->
            <button v-if="item.key === 'session' && sessionView && sessionId" type="button" class="gx-link break-all text-left" :title="t('usage.session.open', { id: sessionId })" data-test="detail-session" @click="emit('session', sessionId)">{{ item.value }}</button>
            <span v-else class="break-words">{{ item.value }}</span>
          </div>
        </div>
      </section>

      <CallBodySections v-if="bodyAllowed" :state="body.state" @retry="body.retry" />
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getUsageRecordBody, type UsageRecord } from '@/api/usageRecords'
import { GxAlert, GxDrawer } from '@/components/base'
import { formatDateTime, formatNumber } from '@/components/house'
import { cacheUsage, hitRateText } from './cacheUsage'
import { useCallBody } from './callBody'
import CallBodySections from './CallBodySections.vue'
import { callRequestModel } from './callStreamReply'
import { billingLabel, durationLabel, groupLabel, imageParts, keyLabel, kindLabel, memberLabel, rowCost, traceId } from './usageLabels'
import { outputRate, outputRateLabel } from './usageLatency'

const props = defineProps<{
  show: boolean
  /** The row of the list; shown at once. */
  record: UsageRecord | null
  /** Refreshes the record from the server by id; a failure keeps the row. */
  load?: (id: number, signal: AbortSignal) => Promise<UsageRecord>
  /** Which upstream route and model served the call is the operator's business: off except in the platform list. */
  showUpstream?: boolean
  /**
   * The viewer may ask for the stored request and response of this record: they are read when the drawer opens and
   * shown under 基本信息. Whether the server hands them out is its decision, per read.
   */
  bodyAllowed?: boolean
  /** The session id opens the call's conversation (`session`); off inside the 会话 view itself. */
  sessionView?: boolean
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'session', sessionId: string): void }>()
const { t } = useI18n()

/* ---- the record ---- */
const fresh = ref<UsageRecord | null>(null)
const failed = ref(false)
let controller: AbortController | null = null

/*
 * ---- the stored request and response ----
 * Read when the drawer opens on a record (AIStack), only for a viewer who may read it; every successful read is
 * written to the audit log with the reader's name. Closing the drawer or moving to another record drops it.
 */
const body = useCallBody()

// Two sources, compared one by one: the same record handed in again (its response id filled in) is not a new read.
watch(
  [() => props.show, () => props.record?.id],
  async ([open, id]) => {
    controller?.abort()
    body.close()
    fresh.value = null
    failed.value = false
    if (!open || id === undefined) return
    if (props.bodyAllowed) body.open((signal) => getUsageRecordBody(id, signal))
    if (!props.load) return
    controller = new AbortController()
    const mine = controller
    try {
      const r = await props.load(id, mine.signal)
      if (!mine.signal.aborted) fresh.value = r
    } catch {
      if (!mine.signal.aborted) failed.value = true
    }
  },
  { immediate: true }
)
onBeforeUnmount(() => controller?.abort())

const shown = computed(() => (fresh.value && fresh.value.id === props.record?.id ? { ...props.record, ...fresh.value } : props.record))
const sessionId = computed(() => (shown.value?.session_id ?? '').trim())

const title = computed(() => {
  const id = traceId(shown.value?.request_id)
  return id ? t('usage.detailTitleWithId', { id }) : t('usage.detailTitle')
})

/* ---- 基本信息 ---- */
interface Item {
  key: string
  label: string
  value: string
}
const orDash = (value: string | number | null | undefined): string => (value === null || value === undefined || value === '' ? '-' : String(value))
const field = (key: string, value: string | number | null | undefined): Item => ({ key, label: t(`usage.field.${key}`), value: orDash(value) })
const basicField = (key: string, value: string | number | null | undefined): Item => ({ key, label: t(`usage.basic.${key}`), value: orDash(value) })

const basic = computed<Item[]>(() => {
  const r = shown.value!
  const b = body.state.status === 'ok' ? body.state.data : null
  const team = r.team ? `${r.team.name}（${r.team.code}）` : props.showUpstream && r.who ? `${r.who.team_name}（${r.who.team_code}）` : ''
  const cache = cacheUsage(r)
  const img = imageParts(r)
  return [
    // AIStack's items, from what a GateX record has (the method and the path from the stored request once it is read).
    basicField('url', r.inbound_endpoint || (b ? `${b.path}${b.path_truncated ? ' …' : ''}` : '')),
    basicField('method', b?.method || 'POST'),
    basicField('team', team),
    basicField('ip', r.ip_address),
    ...(props.showUpstream ? [basicField('provider', r.account?.name), basicField('providerModel', r.upstream_model || r.model)] : []),
    basicField('model', r.model || b?.model || (b ? callRequestModel(b.request_body) : undefined)),
    // What the stored response adds (the status the list row carries until it is read).
    ...(b || typeof r.status_code === 'number' ? [basicField('status', b?.status_code ?? r.status_code)] : []),
    ...(b?.client_aborted ? [basicField('aborted', t('common.yes'))] : []),
    // Then every other fact of the record.
    field('requestId', r.request_id),
    ...(r.response_id ? [field('responseId', r.response_id)] : []),
    field('time', formatDateTime(r.created_at)),
    ...(r.member ? [field('member', r.member.display_name ? `${memberLabel(r.member)}（${r.member.email}）` : memberLabel(r.member))] : []),
    // Own rows carry the caller's upstream user as well; naming it is only of use in the platform list.
    // The platform list: the person behind the upstream user when it is not the member row above, then that user itself.
    ...(props.showUpstream && r.who && !r.member ? [field('who', r.who.name === r.who.email ? r.who.email : `${r.who.name}（${r.who.email}）`)] : []),
    ...(props.showUpstream && r.user ? [field('user', r.user.email)] : []),
    field('key', keyLabel(r)),
    field('group', r.group?.name ? groupLabel(r) : undefined),
    field('kind', kindLabel(r)),
    field('billing', billingLabel(r)),
    ...(props.showUpstream ? [field('upstreamEndpoint', r.upstream_endpoint)] : []),
    field('tier', r.service_tier),
    field('effort', r.reasoning_effort),
    // The stored input is the part outside the cache: all of it is that plus what the cache gave and took.
    field('totalInput', formatNumber(cache.total)),
    field('input', formatNumber(cache.uncached)),
    field('cacheCreate', formatNumber(cache.write)),
    field('cacheRead', formatNumber(cache.read)),
    field('hitRate', cache.ratio === null ? '' : `${hitRateText(cache)}（${formatNumber(cache.read)} / ${formatNumber(cache.total)}）`),
    field('output', formatNumber(r.output_tokens)),
    // For information: the image tokens are already inside the input and output above.
    ...(img.inputTokens > 0 ? [field('imageInput', formatNumber(img.inputTokens))] : []),
    ...(img.outputTokens > 0 ? [field('imageOutput', formatNumber(img.outputTokens))] : []),
    ...(r.image_count > 0 ? [field('images', formatNumber(r.image_count))] : []),
    field('firstToken', durationLabel(r.first_token_ms)),
    field('duration', durationLabel(r.duration_ms)),
    // no rate: the empty string, which orDash shows as - like every other field here
    field('outputRate', outputRate(r) === null ? '' : outputRateLabel(r)),
    // Billing prices the image tokens apart: with their parts the costs add up to 标准费用.
    field('inputCost', rowCost(r.input_cost)),
    ...(img.inputCost > 0 ? [field('imageInputCost', rowCost(img.inputCost))] : []),
    field('outputCost', rowCost(r.output_cost)),
    ...(img.outputCost > 0 ? [field('imageOutputCost', rowCost(img.outputCost))] : []),
    field('cacheCreateCost', rowCost(r.cache_creation_cost)),
    field('cacheReadCost', rowCost(r.cache_read_cost)),
    field('cost', rowCost(r.total_cost)),
    field('rate', `${r.rate_multiplier}×`),
    field('actualCost', rowCost(r.actual_cost)),
    field('userAgent', r.user_agent),
    field('session', r.session_id)
  ]
})
</script>
