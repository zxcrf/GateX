<template>
  <!--
    The dock of the board (§6.2): where it looks (the platform or one team, and a team's subtree), the period (本月至今 /
    上月 / 本周至今 / 自定义 days), 姓名脱敏, and the three actions of the page (刷新, 复制速览, 导出汇总数据). A team
    administrator is on their own team: no scope switch, no picker — the team is written out as text instead.

    The period is an antd RangePicker + presets (GxDateRangePicker): the quick presets 本月至今 / 上月 / 本周至今, a custom
    window picked in its panel, at most BOARD_MAX_DAYS (the picker blocks a longer Apply).
  -->
  <section class="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-border bg-surface px-3 py-2" data-test="board-filter">
    <template v-if="platform">
      <Segmented size="md" :model-value="state.scope" :options="scopeOptions" :label="t('businessBoard.scope.label')" data-test="board-scope" @update:model-value="emit('scope', $event)" />
      <div v-if="state.scope === 'team'" class="w-44 max-w-full">
        <TeamPicker id="board-team" :model-value="state.team || null" :teams="teams" :aria-label="t('businessBoard.scope.team')" @update:model-value="emit('team', $event)" />
      </div>
    </template>
    <!-- 团队管理员：锁定本团队 -->
    <span v-else class="flex items-center gap-2 text-body text-fg" data-test="board-own-team">
      <span class="text-fg-muted">{{ t('businessBoard.scope.team') }}</span>
      <span class="font-medium">{{ ownTeamName || '—' }}</span>
    </span>

    <!-- 含下级团队: a team's own row only when switched off (the server's `subtree=0`) -->
    <label v-if="state.scope === 'team'" class="gx-check-label" :title="t('businessBoard.scope.subtree')">
      <input type="checkbox" class="gx-checkbox" :checked="state.subtree" data-test="board-subtree" @change="emit('subtree', ($event.target as HTMLInputElement).checked)" />
      {{ t('businessBoard.scope.subtree') }}
    </label>

    <span class="text-ink-300" aria-hidden="true">·</span>

    <!-- 周期: antd RangePicker + presets,自定义窗口在面板里选,最长 BOARD_MAX_DAYS 天 -->
    <GxDateRangePicker
      :start-date="window.start"
      :end-date="window.end"
      :presets="datePresets"
      :max-range-days="BOARD_MAX_DAYS"
      data-test="board-period"
      @change="onRangeChange"
    />

    <div class="ml-auto flex flex-wrap items-center gap-2">
      <label class="gx-check-label" :title="t('businessBoard.mask.hint')">
        <input type="checkbox" class="gx-checkbox" :checked="state.mask" data-test="board-mask" @change="emit('mask', ($event.target as HTMLInputElement).checked)" />
        {{ state.mask ? t('businessBoard.mask.onShort') : t('businessBoard.mask.off') }}
      </label>
      <GxButton size="md" :loading="busy" data-test="board-refresh" @click="emit('refresh')">
        <template #icon><GxIcon name="refresh" /></template>
        {{ t('businessBoard.actions.refresh') }}
      </GxButton>
      <GxButton size="md" :title="t('businessBoard.actions.copyBrief')" data-test="board-copy" @click="emit('copy')">
        <template #icon><GxIcon name="copy" /></template>
        {{ t('businessBoard.actions.copyShort') }}
      </GxButton>
      <GxButton size="md" :disabled="!exportable" :title="t('businessBoard.actions.export')" data-test="board-export" @click="emit('export')">
        <template #icon><GxIcon name="download" /></template>
        {{ t('businessBoard.actions.exportShort') }}
      </GxButton>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TeamListItem } from '@/api/types'
import { GxButton, GxDateRangePicker, type DatePreset } from '@/components/base'
import { Segmented, TeamPicker } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { BOARD_MAX_DAYS, presetRange, windowOf, type BoardPreset, type BoardScope, type BoardState } from '../businessBoardState'

const props = defineProps<{
  state: BoardState
  /** The actor may look at the whole platform (a team administrator is always on their own team). */
  platform: boolean
  ownTeamName: string
  /** The teams the actor can pick (GET /gatex/team/teams), and the one they are on. */
  teams: TeamListItem[]
  /** The server's day (the board's zone), anchoring the 至今 presets. */
  today: string
  busy: boolean
  /** Both source panels have answered: the file can be written. */
  exportable: boolean
}>()

const emit = defineEmits<{
  (e: 'scope', value: BoardScope): void
  (e: 'team', value: number | null): void
  (e: 'subtree', value: boolean): void
  /** A quick preset, or a custom window (preset null) the picker has applied. */
  (e: 'periodChange', value: { startDate: string; endDate: string; preset: BoardPreset | null }): void
  (e: 'mask', value: boolean): void
  (e: 'refresh'): void
  (e: 'copy'): void
  (e: 'export'): void
}>()

const { t } = useI18n()

const scopeOptions = computed<Array<{ value: BoardScope; label: string }>>(() => [
  { value: 'platform', label: t('businessBoard.scope.platform') },
  { value: 'team', label: t('businessBoard.scope.team') }
])

/** The concrete days the current window covers, for the picker's trigger and panel. */
const window = computed(() => windowOf(props.state, props.today))
/** 本月至今 / 上月 / 本周至今: the quick presets (自定义 is the panel's own two date fields). */
const datePresets = computed<DatePreset[]>(() =>
  (['mtd', 'lastMonth', 'wtd'] as const).map((p) => ({
    labelKey: `businessBoard.period.${p}`,
    value: p,
    getRange: () => presetRange(p, props.today)
  }))
)

function onRangeChange(r: { startDate: string; endDate: string; preset: string | null }): void {
  emit('periodChange', { startDate: r.startDate, endDate: r.endDate, preset: (r.preset ?? null) as BoardPreset | null })
}
</script>
