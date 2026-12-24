<template>
  <!-- Below md GxDataTable shows cards, which draw no header: 列设置 sits above them instead. -->
  <div v-if="!desktop" class="flex justify-end border-b border-border px-2 py-1" data-test="column-settings-bar">
    <ColumnSettingsMenu :api="api" />
  </div>
  <GxDataTable
    :columns="columns"
    :data="rows"
    :loading="loading"
    row-key="id"
    server-side-sort
    dense
    :column-settings="false"
    default-sort-key="time"
    :default-sort-order="order"
    data-test="usage-records"
    @sort="(_k: string, o: 'asc' | 'desc') => emit('sort', o)"
  >
    <template v-for="c in columns" :key="`h-${c.key}`" #[`header-${c.key}`]>
      <!-- AIStack DataTable: the 列设置 gear sits in the last header cell (操作), after its title. -->
      <div v-if="c.key === 'actions'" class="flex items-center gap-1" :style="widthStyle(c.key)">
        <span class="truncate">{{ c.label }}</span>
        <ColumnSettingsMenu :api="api" />
      </div>
      <div v-else class="flex items-center" :style="widthStyle(c.key)">
        <span class="truncate" :title="columnHelp(c.key)" :data-test="`head-${c.key}`">{{ c.label }}</span>
        <span
          role="separator"
          aria-orientation="vertical"
          :aria-label="t('usageAll.columns.resize', { name: c.label })"
          :aria-valuenow="api.widthOf(c.key)"
          :aria-valuemin="COLUMN_MIN_WIDTH"
          :aria-valuemax="COLUMN_MAX_WIDTH"
          tabindex="0"
          class="absolute -right-1 top-1/2 h-5 w-2 -translate-y-1/2 cursor-col-resize rounded-sm after:absolute after:inset-y-0 after:left-1/2 after:w-px after:bg-transparent hover:after:bg-brand-500 focus-visible:after:bg-brand-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-brand-500"
          :data-test="`resize-${c.key}`"
          @click.stop
          @pointerdown.stop.prevent="(e) => startResize(e, c.key)"
          @keydown.left.prevent.stop="api.setWidth(c.key, api.widthOf(c.key) - 16)"
          @keydown.right.prevent.stop="api.setWidth(c.key, api.widthOf(c.key) + 16)"
        ></span>
      </div>
    </template>

    <template v-for="c in columns" :key="`c-${c.key}`" #[`cell-${c.key}`]="{ row }">
      <div class="min-w-0 truncate" :style="widthStyle(c.key)" :data-col="c.key">
        <span v-if="c.key === 'time'" class="whitespace-nowrap font-mono tabular-nums">{{ formatDateTime(row.created_at) }}</span>

        <!-- AIStack CallTraceIDCell: the id cut short, the whole of it on hover and by the copy button. -->
        <span v-else-if="c.key === 'request' || c.key === 'response'" class="flex min-w-0 items-center gap-1" :data-test="`${c.key}-id`">
          <span class="min-w-0 flex-1 truncate font-mono text-caption text-fg-muted" :title="idOf(row, c.key) || undefined">{{ idOf(row, c.key) || NONE }}</span>
          <CopyButton v-if="idOf(row, c.key)" :value="idOf(row, c.key)" :label="t(`usageAll.copy.${c.key}`)" class="shrink-0" :data-test="`copy-${c.key}`" />
        </span>

        <span v-else-if="c.key === 'key'" :title="keyLabel(row)">{{ keyLabel(row) }}</span>

        <!-- The model the client asked for, as plain text (AIStack). With 上游模型 hidden, it carries the mismatch marker
             (the stored flag, as the filter reads it). -->
        <span v-else-if="c.key === 'model'" class="flex min-w-0 items-center gap-1">
          <span class="min-w-0 truncate" :title="row.model || undefined">{{ row.model || NONE }}</span>
          <span
            v-if="!upstreamShown && row.upstream_model_mismatch === true"
            class="inline-flex shrink-0 text-warning-700"
            role="img"
            :aria-label="t('usageAll.mismatch', { model: row.upstream_response_model || NONE })"
            :title="t('usageAll.mismatch', { model: row.upstream_response_model || NONE })"
            data-test="model-mismatch"
          ><GxIcon name="exclamationTriangle" size="14px" /></span>
        </span>

        <template v-else-if="c.key === 'upstream'">
          <span v-if="!row.upstream_model" class="text-fg-muted">{{ NONE }}</span>
          <!-- Marked by the stored flag the 模型映射 filter reads, so a marked row is one the filter finds. -->
          <span v-else-if="row.upstream_model_mismatch === true" class="text-warning-700" :title="t('usageAll.mismatch', { model: row.upstream_response_model || NONE })" data-test="upstream-mismatch">{{ row.upstream_model }}</span>
          <span v-else class="text-fg-muted" :title="row.upstream_model">{{ row.upstream_model }}</span>
        </template>

        <span v-else-if="c.key === 'account'" :title="row.account ? `${providerLabel(row)}（ID: ${row.account.id}）` : undefined">{{ providerLabel(row) }}</span>
        <span v-else-if="c.key === 'package'" :title="packageLabel(row)">{{ packageLabel(row) }}</span>
        <span v-else-if="c.key === 'group'" :title="row.group?.name">{{ groupLabel(row) }}</span>
        <span v-else-if="c.key === 'billing'">{{ billingTypeLabel(row) }}</span>
        <span v-else-if="c.key === 'mode'">{{ modeLabel(row) }}</span>

        <!-- AIStack UserIdentityCell: the name on one line, the address on hover. -->
        <template v-else-if="c.key === 'user'">
          <span v-if="row.who" :title="row.who.email">{{ row.who.name }}</span>
          <span v-else-if="row.member" :title="row.member.email">{{ memberLabel(row.member) }}</span>
          <!-- An upstream user no member stands behind: the address alone (the team column is empty), 非成员 on hover. -->
          <span v-else-if="row.user" :title="`${row.user.email}（${t('usageAll.nonMember')}）`" data-test="non-member">{{ row.user.email }}</span>
          <span v-else>{{ NONE }}</span>
        </template>

        <span v-else-if="c.key === 'team'" class="flex min-w-0 items-center gap-1.5">
          <template v-if="teamOf(row)">
            <span class="truncate" :title="teamOf(row)!.name">{{ teamOf(row)!.name }}</span>
            <GxTag v-if="teamOf(row)!.status !== 'active' && te(`team.memberStatus.${teamOf(row)!.status}`)" :tone="teamOf(row)!.status === 'removed' ? 'danger' : 'warning'">{{ t(`team.memberStatus.${teamOf(row)!.status}`) }}</GxTag>
          </template>
          <span v-else>{{ NONE }}</span>
        </span>

        <span v-else-if="c.key === 'ip'" :title="row.ip_address ?? undefined">{{ row.ip_address || NONE }}</span>
        <!-- The status the client got, and under it 中断 when the client left before the answer was over (still billed). -->
        <span v-else-if="c.key === 'status'" class="flex flex-col items-start gap-1">
          <GxTag v-if="typeof row.status_code === 'number'" :tone="row.status_code >= 500 ? 'danger' : row.status_code >= 400 ? 'warning' : 'neutral'" data-test="status-code">{{ row.status_code }}</GxTag>
          <span v-else>{{ NONE }}</span>
          <span v-if="row.client_aborted === true" :title="t('usage.clientAbortedHelp')" data-test="client-aborted"><GxTag tone="warning">{{ t('usage.clientAbortedShort') }}</GxTag></span>
        </span>
        <span v-else-if="c.key === 'stream'">{{ streamLabel(row) }}</span>
        <span v-else-if="c.key === 'kind'">{{ kindLabel(row) }}</span>

        <!-- Upstream's 延迟 cell: the first token, the total time and the output rate, one under the other. The bar on the
             left runs from the first token's tier (top) to the total time's (bottom); a call without a first token has the
             total time's tier alone. -->
        <div v-else-if="c.key === 'latency'" class="flex items-stretch gap-2" data-test="latency-cell">
          <span
            class="w-1 shrink-0 rounded-full"
            :class="row.first_token_ms != null ? ['bg-gradient-to-b from-40% to-60%', LATENCY_BAR_FROM[firstTokenSeverity(row.first_token_ms)], LATENCY_BAR_TO[durationSeverity(row.duration_ms ?? 0)]] : LATENCY_BAR[durationSeverity(row.duration_ms ?? 0)]"
            aria-hidden="true"
            data-test="latency-bar"
          ></span>
          <div class="grid grid-cols-[max-content_max-content] items-baseline gap-x-2 gap-y-0.5 text-caption" data-field="latency">
            <span class="text-fg-muted">{{ t('usageAll.latency.firstToken') }}</span>
            <span v-if="row.first_token_ms != null" class="font-mono font-medium tabular-nums" :class="LATENCY_TEXT[firstTokenSeverity(row.first_token_ms)]" data-test="latency-first">{{ formatDuration(row.first_token_ms) }}</span>
            <span v-else class="text-fg-muted" data-test="latency-first">-</span>
            <span class="text-fg-muted">{{ t('usageAll.latency.duration') }}</span>
            <span class="font-mono font-medium tabular-nums" :class="LATENCY_TEXT[durationSeverity(row.duration_ms ?? 0)]" data-test="latency-duration">{{ formatDuration(row.duration_ms) }}</span>
            <span class="text-fg-muted" :title="t('usageAll.latency.rateHint')">{{ t('usageAll.latency.rate') }}</span>
            <span class="font-mono font-medium tabular-nums text-fg" data-test="latency-rate">{{ outputRateLabel(row) }}</span>
          </div>
        </div>

        <!-- All the input (the cache included) and the output; a call that used the cache adds its mix (命中 / 写入 /
             未缓存) and its hit rate on a second line. The split is on hover; the ⓘ's label reads it out.
             As a card (below md) both lines sit at the right, with the other values. -->
        <span v-else-if="c.key === 'tokens'" class="flex min-w-0 flex-col items-end gap-0.5 md:items-start" data-test="tokens-cell">
          <span class="inline-flex items-center gap-1.5 whitespace-nowrap font-mono text-caption tabular-nums">
            <span data-test="tokens-in"><span class="text-fg-muted">↑</span>{{ formatNumber(cacheUsage(row).total) }}</span>
            <span data-test="tokens-out"><span class="text-fg-muted">↓</span>{{ formatNumber(row.output_tokens) }}</span>
            <!-- As wide as its longest line (命中率 with 9-digit counts is the longest), each line on one line; never wider
                 than the screen. -->
            <GxTooltip width-class="w-max max-w-[calc(100vw-16px)]">
              <template #trigger>
                <span tabindex="0" role="img" class="inline-flex text-icon outline-none hover:text-brand-500 focus-visible:text-brand-500" :aria-label="tokenSummary(row)" data-test="tokens-info"><GxIcon name="infoCircle" size="14px" /></span>
              </template>
              <dl class="space-y-0.5 font-mono" data-test="tokens-breakdown">
                <!-- The image tokens are already in the input and output above: set apart, for information. -->
                <div v-for="[k, v] in tokenRows(row)" :key="k" class="flex justify-between gap-4" :class="k === firstImageKey(row) && 'mt-1 border-t border-white/10 pt-1'"><dt class="whitespace-nowrap text-ink-300">{{ t(`usageAll.tokens.${k}`) }}</dt><dd class="whitespace-nowrap">{{ v }}</dd></div>
              </dl>
            </GxTooltip>
          </span>
          <span v-if="usedCache(cacheUsage(row))" class="flex min-w-0 items-center gap-1.5 whitespace-nowrap text-caption text-fg-muted" data-test="tokens-cache">
            <span aria-hidden="true" class="flex h-1 w-12 shrink-0 gap-px overflow-hidden rounded-full" data-test="cache-bar">
              <template v-for="s in cacheSegments(cacheUsage(row))" :key="s.key">
                <span v-if="s.tokens > 0" class="h-full min-w-0.5" :class="s.color" :style="{ flexGrow: s.tokens }" :data-segment="s.key"></span>
              </template>
            </span>
            <span class="truncate tabular-nums">{{ cacheLine(cacheUsage(row)) }}</span>
          </span>
        </span>

        <span v-else-if="c.key === 'cost'" class="inline-flex items-center">
          <GxTooltip width-class="w-80">
            <template #trigger>
              <span tabindex="0" class="cursor-help tabular-nums underline decoration-dotted decoration-border-strong underline-offset-4 outline-none focus-visible:text-brand-500" data-test="cost-cell">{{ rowCost(row.actual_cost) }}</span>
            </template>
            <dl class="space-y-0.5 font-mono" data-test="cost-breakdown" :title="t('usageAll.cost.unitHelp')">
              <div v-for="[k, unit, v] in costRows(row)" :key="k" class="flex items-baseline gap-3" :class="k === 'standard' && 'mt-1 border-t border-white/10 pt-1'">
                <dt class="whitespace-nowrap text-ink-300">{{ t(`usageAll.cost.${k}`) }}</dt>
                <span v-if="unit" class="ml-auto whitespace-nowrap text-caption text-ink-300" data-test="cost-unit">{{ unit }}</span>
                <dd class="whitespace-nowrap" :class="!unit && 'ml-auto'">{{ v }}</dd>
              </div>
            </dl>
          </GxTooltip>
        </span>

        <div v-else-if="c.key === 'actions'" class="inline-flex items-center gap-0.5">
          <RowDetailButton data-test="usage-detail" @click="emit('detail', row)" />
          <GxButton
            v-if="showTrace && traceId(row.request_id)"
            variant="text"
            size="sm"
            :aria-label="t('callTrace.entry.label')"
            :title="t('callTrace.entry.label')"
            data-test="usage-trace"
            @click="emit('trace', row)"
          >
            <template #icon><GxIcon name="branch" /></template>
          </GxButton>
        </div>
      </div>
    </template>
    <template #empty><slot name="empty" /></template>
  </GxDataTable>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { UsageRecord } from '@/api/usageRecords'
import { GxButton, GxDataTable, GxTag, GxTooltip, type Column } from '@/components/base'
import { CopyButton, formatDateTime, formatNumber, RowDetailButton } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { cacheUsage, hitRateText, usedCache, type CacheUsage } from './cacheUsage'
import ColumnSettingsMenu from './ColumnSettingsMenu.vue'
import { COLUMN_MAX_WIDTH, COLUMN_MIN_WIDTH, type ColumnSettingsApi, type UsageColumnKey } from './platformColumns'
import { billingTypeLabel, groupLabel, imageParts, keyLabel, kindLabel, memberLabel, modeLabel, NONE, packageLabel, providerLabel, rowCost, streamLabel, traceId, unitPrice } from './usageLabels'
import { durationSeverity, firstTokenSeverity, formatDuration, LATENCY_BAR, LATENCY_BAR_FROM, LATENCY_BAR_TO, LATENCY_TEXT, outputRateLabel } from './usageLatency'

/**
 * The call table of every scope (AIStack's call-details table): the columns the settings show, in their order and
 * at their widths (drag a header's edge, or focus it and use ←/→); the table scrolls sideways, the time and 操作 stay
 * in place. Token is one cell: all the input (the cache in it, see cacheUsage.ts) and the output, the cache's mix and
 * hit rate under them when the call used it, the split on hover; the cost shows its breakdown on hover. Only the time sorts
 * (the order of the server). A value the row does not have is AIStack's —.
 */
const props = defineProps<{ rows: UsageRecord[]; loading?: boolean; api: ColumnSettingsApi; order: 'asc' | 'desc'; showTrace?: boolean }>()
const emit = defineEmits<{ (e: 'detail', row: UsageRecord): void; (e: 'trace', row: UsageRecord): void; (e: 'sort', order: 'asc' | 'desc'): void }>()
const { t, te } = useI18n()

/** GxDataTable's switch: a table from md up, cards below (its own media query). */
const DESKTOP_QUERY = '(min-width: 768px)'
const media = typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia(DESKTOP_QUERY) : null
const desktop = ref(media?.matches ?? true)
const onMedia = (e: MediaQueryListEvent) => (desktop.value = e.matches)
onMounted(() => media?.addEventListener?.('change', onMedia))
onBeforeUnmount(() => media?.removeEventListener?.('change', onMedia))

const columns = computed<Array<Column & { key: UsageColumnKey }>>(() =>
  props.api.state.order
    .filter((k) => !props.api.state.hidden.includes(k))
    // GxDataTable writes this width to the th; cards have no header and keep their fluid layout.
    .map((k) => ({ key: k, label: t(`usageAll.column.${k}`), sortable: k === 'time', width: desktop.value ? props.api.widthOf(k) : null }))
)

/** What a header means where its name alone does not say it (the timing columns), as the header's title. */
const columnHelp = (k: UsageColumnKey): string | undefined => (te(`usageAll.columnHelp.${k}`) ? t(`usageAll.columnHelp.${k}`) : undefined)

const upstreamShown = computed(() => props.api.state.order.includes('upstream') && !props.api.state.hidden.includes('upstream'))

/** What the id cells show and copy: the request id without its `client:` prefix, the response id as it is. */
const idOf = (r: UsageRecord, k: 'request' | 'response'): string => (k === 'request' ? traceId(r.request_id) : (r.response_id ?? '').trim())

/** The team of the row: the one GateX names for the platform list's user, or the member's (team list). */
function teamOf(r: UsageRecord): { name: string; status: string } | null {
  if (r.who) return { name: r.who.team_name, status: r.who.member_status }
  if (r.team) return { name: r.team.name, status: r.member?.status ?? 'active' }
  return null
}

/** Desktop headers and cells share the stored width even with no rows; cards stay fluid. */
const widthStyle = (k: UsageColumnKey) => {
  if (!desktop.value) return {}
  const w = `${props.api.widthOf(k)}px`
  return { width: w, minWidth: w, maxWidth: w }
}

type Line = [string, string]
const when = (on: boolean, line: Line): Line[] => (on ? [line] : [])

/**
 * The split on hover (and, read out, the label of the ⓘ): the input by the cache, the output, the hit rate; then,
 * for information, the image tokens (already inside the input and output, so they change none of the above).
 */
const tokenRows = (r: UsageRecord): Line[] => {
  const c = cacheUsage(r)
  const img = imageParts(r)
  return [
    ['uncached', formatNumber(c.uncached)],
    ['cacheRead', formatNumber(c.read)],
    ...when(c.write > 0, ['cacheWrite', formatNumber(c.write)]),
    ['totalInput', formatNumber(c.total)],
    ['output', formatNumber(r.output_tokens)],
    ['hitRate', c.ratio === null ? NONE : `${hitRateText(c)} (${formatNumber(c.read)} / ${formatNumber(c.total)})`],
    ...when(img.inputTokens > 0, ['imageInput', formatNumber(img.inputTokens)]),
    ...when(img.outputTokens > 0, ['imageOutput', formatNumber(img.outputTokens)])
  ]
}
/** The first image line of the split, set apart from the input above it. */
const firstImageKey = (r: UsageRecord): string | null => {
  const img = imageParts(r)
  return img.inputTokens > 0 ? 'imageInput' : img.outputTokens > 0 ? 'imageOutput' : null
}
const tokenSummary = (r: UsageRecord) => tokenRows(r).map(([k, v]) => `${t(`usageAll.tokens.${k}`)} ${v}`).join('，')
/** `缓存 99.9% · 写入 1,234`: the write only when there was one. */
const cacheLine = (c: CacheUsage): string =>
  [t('usageAll.tokens.cacheLine', { rate: hitRateText(c) }), ...(c.write > 0 ? [t('usageAll.tokens.writeLine', { n: formatNumber(c.write) })] : [])].join(' · ')
/** The bar's parts, in the order of the line: 命中, 写入, 未缓存. */
const cacheSegments = (c: CacheUsage) => [
  { key: 'read', tokens: c.read, color: 'bg-success-500' },
  { key: 'write', tokens: c.write, color: 'bg-warning-400' },
  { key: 'uncached', tokens: c.uncached, color: 'bg-ink-200' }
]
/** A line of the cost split: what, the price it was charged at per million tokens (parts only), how much. */
type CostLine = [string, string | null, string]
/**
 * The cost by part (the image parts when there are any: billing prices them apart), each with the price it was
 * charged at (cost ÷ tokens, see unitPrice); then the total, the rate, the charge. The image tokens are inside the
 * input and output counts, so the text parts are priced on what is left of them.
 */
const costRows = (r: UsageRecord): CostLine[] => {
  const img = imageParts(r)
  const c = cacheUsage(r)
  const price = (cost: number | null | undefined, tokens: number): string | null => {
    const p = unitPrice(r, cost, tokens)
    return p === null ? null : t('usageAll.cost.perMillion', { price: p })
  }
  const part = (on: boolean, k: string, cost: number, tokens: number): CostLine[] => (on ? [[k, price(cost, tokens), rowCost(cost)]] : [])
  return [
    ...part(true, 'input', r.input_cost, c.uncached - img.inputTokens),
    ...part(img.inputCost > 0, 'imageInput', img.inputCost, img.inputTokens),
    ...part(true, 'output', r.output_cost, r.output_tokens - img.outputTokens),
    ...part(img.outputCost > 0, 'imageOutput', img.outputCost, img.outputTokens),
    ...part(true, 'cacheWrite', r.cache_creation_cost, c.write),
    ...part(true, 'cacheRead', r.cache_read_cost, c.read),
    ['standard', null, rowCost(r.total_cost)],
    ['rate', null, `×${r.rate_multiplier}`],
    ['actual', null, rowCost(r.actual_cost)]
  ]
}

/*
 * ---- resizing: pointer drag on a header's edge; the width is stored with the other settings when the drag ends ----
 * One drag at a time: a new one ends the previous. A cancelled pointer (the system took it) ends it too, keeping the
 * width reached so far.
 */
let stop: (() => void) | null = null
function startResize(e: PointerEvent, k: UsageColumnKey): void {
  stop?.()
  const x0 = e.clientX
  const w0 = props.api.widthOf(k)
  const move = (ev: PointerEvent) => props.api.setWidth(k, w0 + ev.clientX - x0, false)
  const end = () => stop?.()
  stop = () => {
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', end)
    window.removeEventListener('pointercancel', end)
    document.body.style.cursor = ''
    stop = null
    props.api.save()
  }
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', end)
  window.addEventListener('pointercancel', end)
  document.body.style.cursor = 'col-resize'
}
onBeforeUnmount(() => stop?.())
</script>
