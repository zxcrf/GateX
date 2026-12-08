<template>
  <section class="gx-card min-w-0 p-4" data-test="ops-error-dist">
    <div class="mb-4 flex min-h-[24px] flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 items-center gap-2">
        <h3 class="gx-card-title">{{ t('ops.errorDist') }}</h3>
        <GxTag v-if="scope" class="max-w-[240px] truncate" :title="scope" data-test="ops-error-scope">{{ scope }}</GxTag>
      </div>
      <div class="flex items-center gap-2">
        <span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-dist">{{ stale }}</span>
        <GxButton v-if="selectable" size="sm" data-test="ops-all-errors" @click="emit('open', { codes: null })">{{ t('ops.allErrors') }}</GxButton>
      </div>
    </div>

    <GxSkeleton v-if="!data && !state.error" height="200px" />
    <PanelError v-else-if="!data" :message="state.error" data-test="ops-dist-error" @retry="emit('retry')" />
    <template v-else>
      <!-- The figures, and under each its classes: what counts against the SLA and what does not, by who it is on. -->
      <!-- The total is the one large figure of the card; the two it splits into stand beside it, parted by hairlines, each with its classes. -->
      <div class="flex flex-wrap gap-y-4 divide-border sm:divide-x" data-test="ops-error-figures">
        <div class="min-w-[112px] pr-6">
          <div class="gx-kpi-label">{{ t('ops.errorSummary.total') }}</div>
          <div class="gx-kpi-value gx-kpi-value-lg" :title="why" data-test="ops-error-total">{{ figure(totals?.total) }}</div>
        </div>
        <!-- The two share the rest of the row and wrap their classes inside it; a group moves to a line of its own only where it has less than 14rem. -->
        <div v-for="g in groups" :key="g.key" class="min-w-0 flex-1 basis-56 pr-6 sm:pl-6">
          <div class="gx-kpi-label">{{ g.label }}</div>
          <div class="gx-kpi-value" :title="why" :data-test="`ops-error-${g.key}`">{{ figure(g.count) }}</div>
          <!-- A class without errors steps back (its dot fades, its nought is muted): the ones that have some stand out. -->
          <ul v-if="totals" class="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-caption text-fg-muted">
            <li v-for="c in g.classes" :key="c.cls" class="inline-flex items-center gap-1.5" :title="t(`ops.errorClassDesc.${c.cls}`)" data-test="ops-error-class" :data-class="c.cls">
              <span class="h-2 w-2 shrink-0 rounded-sm" :class="[CLASS_BG[c.cls], c.count > 0 ? '' : 'opacity-40']" />
              <span>{{ t(`ops.errorClass.${c.cls}`) }}</span>
              <span :class="['tabular-nums', c.count > 0 ? 'font-medium text-fg' : '']">{{ formatNumber(c.count) }}</span>
            </li>
          </ul>
        </div>
      </div>

      <!-- No trustworthy error log for the window (ops monitoring off, or older than the log is kept): a dash and why, never 0. -->
      <p v-if="!totals" class="mt-3 text-caption text-fg-muted" data-test="ops-error-unavailable">{{ why }}</p>
      <template v-else>
        <!-- The share of each class: one bar, the same colours as the columns below. -->
        <div v-if="totals.total > 0" class="gx-meter mt-4" role="img" :aria-label="splitText" data-test="ops-error-split">
          <span v-for="c in split" :key="c.cls" :class="CLASS_BG[c.cls]" :style="{ flexGrow: c.count }" :title="`${t(`ops.errorClass.${c.cls}`)} ${pct(c.share)}`" />
        </div>
        <p v-if="totals.recovered > 0" class="mt-2 text-caption text-fg-muted" :title="t('ops.errorSummary.recoveredTitle')" data-test="ops-error-recovered">{{ t('ops.errorSummary.recovered', { n: formatNumber(totals.recovered) }) }}</p>

        <GxEmpty v-if="totals.total <= 0" class="py-6" data-test="ops-dist-empty">{{ t('ops.noErrors') }}</GxEmpty>
        <div v-else class="mt-4 grid grid-cols-1 gap-x-5 gap-y-4 border-t border-border pt-4 xl:grid-cols-5">
          <!-- A column a bucket of the page's granularity (the server's wall clock), split by class. -->
          <div class="min-w-0 xl:col-span-2">
            <div class="mb-2 flex items-baseline justify-between">
              <h4 class="gx-card-section">{{ t('ops.errorSummary.chart') }}</h4>
              <span class="text-caption text-fg-muted tabular-nums">{{ formatNumber(peak) }}</span>
            </div>
            <div ref="chart" class="flex h-[160px] items-end border-b border-border" :class="dense ? 'gap-0' : 'gap-px'" role="img" :aria-label="chartText" data-test="ops-error-chart">
              <div v-for="col in columns" :key="col.key" class="flex h-full min-w-0 flex-1 flex-col-reverse" :title="titleOf(col)" data-test="ops-error-bucket">
                <div class="flex flex-col-reverse overflow-hidden" :class="dense ? '' : 'rounded-t-sm'" :style="{ height: `${(col.total / peak) * 100}%` }">
                  <span v-for="p in col.parts" :key="p.cls" :class="CLASS_BG[p.cls]" :style="{ height: `${(p.count / col.total) * 100}%` }" />
                </div>
              </div>
            </div>
            <div class="relative mt-1 h-4 text-caption text-fg-muted tabular-nums" data-test="ops-error-axis">
              <span v-for="m in marks" :key="m.key" class="absolute whitespace-nowrap" :class="m.edge ? '' : '-translate-x-1/2'" :style="m.edge === 'end' ? { right: '0' } : { left: m.edge === 'start' ? '0' : `${m.at * 100}%` }">{{ m.label }}</span>
            </div>
          </div>

          <!-- The reasons: a name and what it means, how many, which codes, which classes. -->
          <div class="min-w-0 gx-table-frame max-h-[236px] overflow-auto xl:col-span-3">
            <table class="gx-table gx-table-compact gx-table-sticky min-w-[560px]" data-test="ops-error-reasons">
              <thead>
                <tr>
                  <th class="text-left">{{ t('ops.errorSummary.reason') }}</th>
                  <th class="w-20 text-right">{{ t('ops.errorSummary.count') }}</th>
                  <th class="w-16 text-right">{{ t('ops.errorSummary.share') }}</th>
                  <th class="w-24 text-left">{{ t('ops.errorSummary.codes') }}</th>
                  <th class="w-28 text-left">{{ t('ops.errorSummary.classes') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in reasons" :key="r.key" :class="selectable && r.list ? 'cursor-pointer' : ''" data-test="ops-error-reason" :data-reason="r.key" @click="selectable && r.list && emit('open', r.list)">
                  <td class="max-w-[280px]">
                    <button v-if="selectable && r.list" type="button" class="gx-link text-left" :aria-label="t('ops.errorSummary.openReason', { name: r.name })" data-test="ops-error-reason-open" @click.stop="emit('open', r.list)">{{ r.name }}</button>
                    <span v-else class="text-fg" :title="selectable ? t('ops.errorSummary.notListed') : undefined">{{ r.name }}</span>
                    <div class="truncate text-caption text-fg-muted" :title="r.desc">{{ r.desc }}</div>
                  </td>
                  <td class="text-right tabular-nums text-fg">{{ formatNumber(r.stat.count) }}</td>
                  <td class="text-right tabular-nums">{{ pct(r.share) }}</td>
                  <td class="tabular-nums" :title="r.stat.codes.length ? undefined : t('ops.errorSummary.noCode')" data-test="ops-error-reason-codes">{{ r.stat.codes.join(', ') || DASH }}</td>
                  <td>
                    <span class="flex flex-col gap-0.5 text-caption">
                      <span v-for="c in r.classes" :key="c" class="inline-flex items-center gap-1.5 whitespace-nowrap" :title="t(`ops.errorClassDesc.${c}`)">
                        <span class="h-2 w-2 shrink-0 rounded-sm" :class="CLASS_BG[c]" />{{ t(`ops.errorClass.${c}`) }}
                      </span>
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </template>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { ERROR_CLASSES, type ErrorClass, type ErrorReasonStat, type ErrorSummary } from '@/api/dashboardAdmin'
import type { OpsErrorView } from '@/api/ops'
import { GxButton, GxEmpty, GxSkeleton, GxTag } from '@/components/base'
import { formatNumber } from '@/components/house'
import { DASH } from '@/views/dashboard/dashboardMetrics'
import PanelError from '@/views/dashboard/PanelError.vue'
import type { PanelView } from '@/views/dashboard/panel'
import { errorsReasonKey } from '@/views/dashboard/southMetrics'
import { CLASS_BG, classRows, columnsOf, isSla, listOf, mergeColumns, SLA_CLASSES, totalsOf, type Column, type OpsErrorOwner } from './errorCategories'

/**
 * 错误分布 of a window (GET /gatex/admin/dashboard/error-summary), on the 全平台 dashboard and the ops page: how many
 * errors, how many of them count against the SLA, by class (who they are on); a column a bucket split by
 * class; and the reasons, each with its plain name, what it means, its count, share, status codes and classes.
 * Where the error log cannot be trusted for the window the figures are a dash and the card says why.
 *
 * `selectable` (the ops page): 全部错误请求 and each reason open the error list, a reason at its status codes in
 * the view its errors are in, and at their owner when they have one (one whose errors all failed inside a started
 * stream is not in the list: no link).
 */
const props = withDefaults(
  defineProps<{
    state: PanelView<ErrorSummary>
    /** The time the data on screen is from, when the last refresh failed (the ops page). */
    stale?: string
    selectable?: boolean
    /** What the figures are narrowed to (the dashboard's model), beside the title. */
    scope?: string
  }>(),
  { stale: '', selectable: false, scope: '' }
)
const emit = defineEmits<{ (e: 'open', at: { codes: number[] | null; view?: OpsErrorView; owner?: OpsErrorOwner }): void; (e: 'retry'): void }>()
const { t, te } = useI18n()

const data = computed(() => props.state.data)
const totals = computed(() => totalsOf(data.value))
const why = computed(() => (errorsReasonKey(data.value?.errors) ? t(errorsReasonKey(data.value?.errors)) : undefined))
const figure = (n: number | null | undefined): string => (totals.value && typeof n === 'number' ? formatNumber(n) : DASH)
const pct = (share: number): string => `${(share * 100).toFixed(share > 0 && share < 0.001 ? 2 : 1)}%`

const counts = computed(() => data.value?.classes ?? null)
const groups = computed(() => {
  const c = counts.value
  const of = (list: readonly ErrorClass[]) => list.map((cls) => ({ cls, count: c ? c[cls] : 0 }))
  const notSla = ERROR_CLASSES.filter((cls) => !isSla(cls))
  return [
    { key: 'sla', label: t('ops.errorSummary.sla'), count: totals.value?.sla, classes: of(SLA_CLASSES) },
    { key: 'not-sla', label: t('ops.errorSummary.notSla'), count: totals.value ? totals.value.total - totals.value.sla : null, classes: of(notSla) }
  ]
})
const split = computed(() => classRows(counts.value))
const splitText = computed(() => split.value.map((c) => `${t(`ops.errorClass.${c.cls}`)} ${pct(c.share)}`).join(', '))

/**
 * The columns fit the chart's width, as the time bar's cells (TimeBar.vue): at least MIN_COLUMN_PX each and at most
 * MAX_COLUMNS, past that several buckets in a row are one column (a day by the minute: 1440 buckets); past
 * DENSE_AFTER columns, or below 4 pixels each, they lose their gaps.
 */
const DENSE_AFTER = 72
const MAX_COLUMNS = 180
const MIN_COLUMN_PX = 2
const chart = ref<HTMLElement | null>(null)
const width = ref(0)
useResizeObserver(chart, (entries) => {
  width.value = entries[0]?.contentRect.width ?? 0
})
const maxColumns = computed(() => (width.value > 0 ? Math.min(MAX_COLUMNS, Math.max(1, Math.floor(width.value / MIN_COLUMN_PX))) : MAX_COLUMNS))
const columns = computed<Column[]>(() => mergeColumns(columnsOf(data.value?.trend ?? [], data.value?.granularity), maxColumns.value))
const dense = computed(() => columns.value.length > DENSE_AFTER || (width.value > 0 && width.value / Math.max(1, columns.value.length) < 4))
const peak = computed(() => Math.max(1, ...columns.value.map((c) => c.total)))
/** At most six labels under the columns (four of `MM-DD HH:00`), centred on theirs; one at an edge of the chart is held inside it. */
const marks = computed(() => {
  const n = columns.value.length
  const long = columns.value.some((c) => c.label.length > 5)
  const every = Math.max(1, Math.ceil(n / (long ? 4 : 6)))
  return columns.value.flatMap((c, i) => {
    if (i % every !== 0) return []
    const at = (i + 0.5) / n
    const edge: '' | 'start' | 'end' = at < 0.1 ? 'start' : at > 0.9 ? 'end' : ''
    return [{ key: c.key, label: c.label, at, edge }]
  })
})
const linesOf = (col: Column): string[] => [`${col.end ? `${col.key} ~ ${col.end}` : col.key}: ${formatNumber(col.total)}`, ...col.parts.map((p) => `${t(`ops.errorClass.${p.cls}`)}: ${formatNumber(p.count)}`)]
const titleOf = (col: Column): string => linesOf(col).join('\n')
/** What the columns say, for a reader that does not see them: each bucket with errors and its classes. */
const chartText = computed(() => [t('ops.errorSummary.chart'), ...columns.value.filter((c) => c.total > 0).map((c) => linesOf(c).join(' '))].join('; '))

/** The name of a reason; one the page does not know is 其他 with its codes (if it has any). */
function nameOf(r: ErrorReasonStat): string {
  if (r.key !== 'other' && te(`ops.errorReason.${r.key}.name`)) return t(`ops.errorReason.${r.key}.name`)
  return r.codes.length ? t('ops.errorReason.other.name', { codes: r.codes.join('、') }) : t('ops.errorReason.other.short')
}
const descOf = (r: ErrorReasonStat): string => (r.key !== 'other' && te(`ops.errorReason.${r.key}.desc`) ? t(`ops.errorReason.${r.key}.desc`) : t('ops.errorReason.other.desc'))
const reasons = computed(() => {
  const total = totals.value?.total ?? 0
  return (data.value?.reasons ?? []).map((stat) => ({
    key: stat.key,
    stat,
    name: nameOf(stat),
    desc: descOf(stat),
    share: total > 0 ? stat.count / total : 0,
    classes: ERROR_CLASSES.filter((c) => (stat.classes?.[c] ?? 0) > 0),
    /** Where the error list opens for it; null: none of its errors is in the list. */
    list: listOf(stat)
  }))
})
</script>
