<template>
  <!--
    The dock of the report (§6.2): where it looks (the platform or one team, and a team's subtree), the period (本月至今 /
    上月 / 本周至今 / 自定义 days), and the actions of the page (刷新, 复制速览, 导出运营报表). A team administrator is on
    their own team: no scope switch, no picker — the team is written out as text instead.

    Two semantic lines (issue 208): 范围 + 页面操作 above, 周期 + 更新水位 below. A dock that keeps its height and its two
    ends on one line in both states (全平台 / 团队) — no control drifts to a line of its own at 1280. The two ends of a custom
    window sit in a popover behind the period switch and the window pill, so the KPI cards and the trend row stay in the
    first screen. The full window sentence is the pill's tooltip.
  -->
  <section class="flex flex-col gap-2 rounded-lg border border-border bg-surface px-3 py-2" data-test="board-filter">
    <!-- 第 1 行：范围 + 页面操作（min-h 让全平台 / 团队切换时这一行等高，切换不跳） -->
    <div class="flex min-h-8 flex-wrap items-center justify-between gap-x-3 gap-y-2">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.scope.label') }}</span>
        <template v-if="platform">
          <Segmented :model-value="state.scope" :options="scopeOptions" :label="t('businessBoard.scope.label')" data-test="board-scope" @update:model-value="emit('scope', $event)" />
          <div v-if="state.scope === 'team'" class="w-56 max-w-full">
            <TeamPicker id="board-team" :model-value="state.team || null" :teams="teams" :aria-label="t('businessBoard.scope.team')" @update:model-value="emit('team', $event)" />
          </div>
          <!-- 含下级团队: a team's own row only when switched off (the server's `subtree=0`) -->
          <label v-if="state.scope === 'team'" class="gx-check-label" :title="t('businessBoard.scope.subtree')">
            <input type="checkbox" class="gx-checkbox" :checked="state.subtree" data-test="board-subtree" @change="emit('subtree', ($event.target as HTMLInputElement).checked)" />
            {{ t('businessBoard.scope.subtree') }}
          </label>
        </template>
        <!-- 团队管理员：锁定本团队 -->
        <span v-else class="flex items-center gap-2 text-body text-fg" data-test="board-own-team">
          <span class="text-fg-muted">{{ t('businessBoard.scope.team') }}</span>
          <span class="font-medium">{{ ownTeamName || '—' }}</span>
        </span>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <GxButton size="sm" :loading="busy" data-test="board-refresh" @click="emit('refresh')">
          <template #icon><GxIcon name="refresh" /></template>
          {{ t('businessBoard.actions.refresh') }}
        </GxButton>
        <GxButton size="sm" :title="t('businessBoard.actions.copyBrief')" data-test="board-copy" @click="emit('copy')">
          <template #icon><GxIcon name="copy" /></template>
          {{ t('businessBoard.actions.copyBrief') }}
        </GxButton>
        <!-- 导出运营报表: the server streams the whole window as one .zip (all six dimensions). -->
        <GxButton size="sm" variant="primary" :disabled="!exportable" :loading="exporting" :title="t('businessBoard.actions.export')" data-test="board-export" @click="emit('export')">
          <template #icon><GxIcon name="download" /></template>
          {{ exporting ? t('businessBoard.actions.exporting') : t('businessBoard.actions.export') }}
        </GxButton>
      </div>
    </div>

    <!-- 第 2 行：周期 + 更新水位 -->
    <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-t border-border pt-2">
      <div ref="anchorRef" class="flex min-w-0 flex-wrap items-center gap-2">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.period.label') }}</span>
        <Segmented :model-value="activePreset" :options="presetOptions" :label="t('businessBoard.period.label')" data-test="board-period" @update:model-value="pickPreset" />
        <GxButton
          v-if="pillShort"
          size="sm"
          :danger="!!issue"
          :title="pillTitle"
          :aria-label="`${pillShort}，${t('businessBoard.period.edit')}`"
          aria-haspopup="dialog"
          :aria-expanded="datesOpen"
          :aria-controls="datesOpen ? panelId : undefined"
          data-test="board-window"
          @click="toggleDates"
        >
          <template #icon><GxIcon name="calendar" size="14px" /></template>
          <span class="max-w-[13rem] truncate">{{ pillShort }}</span>
        </GxButton>
      </div>
      <!-- 每小时更新 · HH:00 (issue 197): the window ends at the closed-hour watermark, not at "now". Its own end of the
           period line; the full 截止至 MM-DD HH:00 is the tooltip. -->
      <span v-if="watermark" class="shrink-0 whitespace-nowrap text-caption text-fg-muted" :title="watermarkTitle" data-test="board-watermark">{{ watermark }}</span>
    </div>

    <!-- 自定义周期：两天（都包含），服务端读作 [开始, 结束 + 1 天)；说不通的窗口先在浮层里说清楚，不发请求。 -->
    <Teleport to="body">
      <div
        v-if="datesOpen"
        :id="panelId"
        ref="panelRef"
        role="dialog"
        tabindex="-1"
        :aria-label="t('businessBoard.period.edit')"
        class="gx-popover fixed z-[99999] w-[320px] p-3 text-body text-fg outline-none"
        :style="panelStyle"
        data-test="board-custom"
      >
        <button type="button" class="overlay-close absolute right-1.5 top-1.5" :aria-label="t('common.close')" data-test="board-custom-close" @click="closeDates(true)">
          <GxIcon name="close" size="14px" />
        </button>
        <div class="flex items-end gap-2 pr-4">
          <div class="w-36">
            <GxInput :model-value="state.start" type="date" :aria-label="t('businessBoard.period.start')" data-test="board-start" @update:model-value="emit('start', $event)" />
          </div>
          <span class="pb-1.5 text-fg-muted" aria-hidden="true">—</span>
          <div class="w-36">
            <GxInput :model-value="state.end" type="date" :aria-label="t('businessBoard.period.end')" data-test="board-end" @update:model-value="emit('end', $event)" />
          </div>
        </div>
        <p v-if="issue" class="mt-2 text-caption text-danger-500" data-test="board-custom-error">
          {{ t(`businessBoard.customError.${issue}`) }}
        </p>
      </div>
    </Teleport>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TeamListItem } from '@/api/types'
import { GxButton, GxInput } from '@/components/base'
import { Segmented, TeamPicker } from '@/components/house'
import { GxIcon } from '@/components/icons'
import type { BoardPreset, BoardScope, BoardState, BoardWindowIssue } from '../businessBoardState'

const props = defineProps<{
  state: BoardState
  /** The actor may look at the whole platform (a team administrator is always on their own team). */
  platform: boolean
  ownTeamName: string
  /** The teams the actor can pick (GET /gatex/team/teams), and the one they are on. */
  teams: TeamListItem[]
  /** Which 本月至今 / 上月 / 本周至今 / 自定义 the window is, or null for a month or week of its own. */
  preset: BoardPreset | null
  /** What is wrong with a custom window, before it is asked ('' when it can be). */
  issue: BoardWindowIssue
  busy: boolean
  /** The server export of the window is streaming. */
  exporting: boolean
  /** The window as the server reports it (its truncated end while the period runs), in words. */
  windowText: string
  /** The same window on a compact clock (`12-01 ~ 12-29 · 已过 29 天`), for the one-line pill. */
  windowShort: string
  /** 每小时更新 · 截止至 11-16 10:00, or '' when the window is not an hourly rollup cut (#197). */
  watermark: string
  /** The same watermark as the span's tooltip (full `截止至 MM-DD HH:00`), kept off the one line. */
  watermarkTitle: string
  /** The page can read the window: the export can be streamed. */
  exportable: boolean
}>()

const emit = defineEmits<{
  (e: 'scope', value: BoardScope): void
  (e: 'team', value: number | null): void
  (e: 'subtree', value: boolean): void
  (e: 'preset', value: BoardPreset): void
  (e: 'start', value: string): void
  (e: 'end', value: string): void
  (e: 'refresh'): void
  (e: 'copy'): void
  (e: 'export'): void
}>()

const { t } = useI18n()

const scopeOptions = computed<Array<{ value: BoardScope; label: string }>>(() => [
  { value: 'platform', label: t('businessBoard.scope.platform') },
  { value: 'team', label: t('businessBoard.scope.team') }
])
const presetOptions = computed<Array<{ value: BoardPreset; label: string }>>(() =>
  (['mtd', 'lastMonth', 'wtd', 'custom'] as BoardPreset[]).map((p) => ({ value: p, label: t(`businessBoard.period.${p}`) }))
)
/** A month or week that is not this one or the last: no preset is highlighted ('' is no option's value). */
const activePreset = computed(() => props.preset ?? ('' as BoardPreset))

/** The pill's one line: the server's window, or the two ends picked before it has answered. */
const pillShort = computed(() => {
  if (props.windowShort) return props.windowShort
  if (props.state.period !== 'custom') return ''
  return t('businessBoard.window.shortRange', { start: props.state.start.slice(5), end: props.state.end.slice(5) })
})
/** The whole sentence in the tooltip; a window that cannot be asked says why instead. */
const pillTitle = computed(() => (props.issue ? t(`businessBoard.customError.${props.issue}`) : props.windowText || pillShort.value || t('businessBoard.period.edit')))

/* ---- 自定义日期浮层: behind the period switch and the pill, closed by Escape and a click outside ---- */

const panelId = `board-dates-${useId()}`
const MARGIN = 8
const WIDTH = 320

const datesOpen = ref(false)
const anchorRef = ref<HTMLElement | null>(null)
const panelRef = ref<HTMLElement | null>(null)
const panelStyle = ref<Record<string, string>>({ top: '0px', left: '0px' })

/** Below the period row, inside the viewport; measured on open and while the window changes. */
function place(): void {
  const r = anchorRef.value?.getBoundingClientRect()
  if (!r) return
  const left = Math.min(Math.max(r.left, MARGIN), Math.max(MARGIN, window.innerWidth - MARGIN - WIDTH))
  panelStyle.value = { top: `${r.bottom + 6}px`, left: `${left}px` }
}

function openDates(): void {
  if (!datesOpen.value) datesOpen.value = true
}
function toggleDates(): void {
  if (datesOpen.value) closeDates(true)
  else openDates()
}
function closeDates(returnFocus: boolean): void {
  if (!datesOpen.value) return
  datesOpen.value = false
  if (returnFocus) void nextTick(() => anchorRef.value?.querySelector<HTMLElement>('[data-test=board-window]')?.focus())
}

/** 自定义: the switch itself opens the two ends (the pill opens them too, from any period). */
function pickPreset(value: BoardPreset): void {
  emit('preset', value)
  if (value === 'custom') openDates()
}

const onOutside = (e: MouseEvent): void => {
  const target = e.target as Node | null
  if (!target || anchorRef.value?.contains(target) || panelRef.value?.contains(target)) return
  closeDates(false)
}
const onKey = (e: KeyboardEvent): void => {
  if (e.key !== 'Escape') return
  e.stopPropagation()
  closeDates(true)
}

watch(datesOpen, async (isOpen) => {
  if (isOpen) {
    document.addEventListener('keydown', onKey, true)
    document.addEventListener('click', onOutside, true)
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    await nextTick()
    place()
    panelRef.value?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true })
  } else {
    document.removeEventListener('keydown', onKey, true)
    document.removeEventListener('click', onOutside, true)
    window.removeEventListener('resize', place)
    window.removeEventListener('scroll', place, true)
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey, true)
  document.removeEventListener('click', onOutside, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('scroll', place, true)
})
</script>
