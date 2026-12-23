<template>
  <!--
    The dock of the board (§6.2): where it looks (the platform or one team, and a team's subtree), the period (本月至今 /
    上月 / 本周至今 / 自定义 days), 姓名脱敏, and the three actions of the page (刷新, 复制速览, 导出汇总数据). A team
    administrator is on their own team: no scope switch, no picker — the team is written out as text instead.
  -->
  <section class="flex flex-col gap-3 rounded-lg border border-border bg-surface p-4" data-test="board-filter">
    <div class="flex flex-wrap items-center gap-3">
      <template v-if="platform">
        <Segmented :model-value="state.scope" :options="scopeOptions" :label="t('businessBoard.scope.label')" data-test="board-scope" @update:model-value="emit('scope', $event)" />
        <div v-if="state.scope === 'team'" class="w-56 max-w-full">
          <TeamPicker id="board-team" :model-value="state.team || null" :teams="teams" :aria-label="t('businessBoard.scope.team')" @update:model-value="emit('team', $event)" />
        </div>
      </template>
      <!-- 团队管理员：锁定本团队 -->
      <span v-else class="flex items-center gap-2 text-body text-fg" data-test="board-own-team">
        <span class="text-fg-muted">{{ t('businessBoard.scope.team') }}</span>
        <span class="font-medium">{{ ownTeamName || '—' }}</span>
      </span>

      <!-- 含下级团队: a team's own row only when switched off (the server's `subtree=0`) -->
      <label v-if="state.scope === 'team'" class="gx-check-label h-ctl">
        <input type="checkbox" class="gx-checkbox" :checked="state.subtree" data-test="board-subtree" @change="emit('subtree', ($event.target as HTMLInputElement).checked)" />
        {{ t('businessBoard.scope.subtree') }}
      </label>

      <span class="text-ink-300" aria-hidden="true">·</span>

      <Segmented :model-value="activePreset" :options="presetOptions" :label="t('businessBoard.period.label')" data-test="board-period" @update:model-value="emit('preset', $event)" />
    </div>

    <!-- 统计窗口：摘要按服务端的截断给出（进行中的周期只到快照那一刻），说不通的自定义窗口由上面一行说清 -->
    <p v-if="windowText" class="text-caption text-fg-muted" data-test="board-window">{{ windowText }}</p>

    <!-- 自定义周期：两天（都包含），服务端读作 [开始, 结束 + 1 天)；说不通的窗口先在页面上说清楚，不发请求。 -->
    <div v-if="state.period === 'custom'" class="flex flex-wrap items-center gap-2" data-test="board-custom">
      <div class="w-40">
        <GxInput :model-value="state.start" type="date" :aria-label="t('businessBoard.period.start')" data-test="board-start" @update:model-value="emit('start', $event)" />
      </div>
      <span class="text-fg-muted" aria-hidden="true">—</span>
      <div class="w-40">
        <GxInput :model-value="state.end" type="date" :aria-label="t('businessBoard.period.end')" data-test="board-end" @update:model-value="emit('end', $event)" />
      </div>
      <span v-if="issue" class="text-caption text-danger-500" data-test="board-custom-error">
        {{ t(`businessBoard.customError.${issue}`) }}
      </span>
    </div>

    <div class="flex flex-wrap items-center justify-between gap-2">
      <label class="gx-check-label h-ctl" :title="t('businessBoard.mask.hint')">
        <input type="checkbox" class="gx-checkbox" :checked="state.mask" data-test="board-mask" @change="emit('mask', ($event.target as HTMLInputElement).checked)" />
        {{ state.mask ? t('businessBoard.mask.on') : t('businessBoard.mask.off') }}
      </label>
      <div class="flex flex-wrap items-center gap-2">
        <GxButton size="sm" :loading="busy" data-test="board-refresh" @click="emit('refresh')">
          <template #icon><GxIcon name="refresh" /></template>
          {{ t('businessBoard.actions.refresh') }}
        </GxButton>
        <GxButton size="sm" data-test="board-copy" @click="emit('copy')">
          <template #icon><GxIcon name="copy" /></template>
          {{ t('businessBoard.actions.copyBrief') }}
        </GxButton>
        <GxButton size="sm" :disabled="!exportable" data-test="board-export" @click="emit('export')">
          <template #icon><GxIcon name="download" /></template>
          {{ t('businessBoard.actions.export') }}
        </GxButton>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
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
  /** The window as the server reports it (its truncated end while the period runs), in words. */
  windowText: string
  /** Both source panels have answered: the file can be written. */
  exportable: boolean
}>()

const emit = defineEmits<{
  (e: 'scope', value: BoardScope): void
  (e: 'team', value: number | null): void
  (e: 'subtree', value: boolean): void
  (e: 'preset', value: BoardPreset): void
  (e: 'start', value: string): void
  (e: 'end', value: string): void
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
const presetOptions = computed<Array<{ value: BoardPreset; label: string }>>(() =>
  (['mtd', 'lastMonth', 'wtd', 'custom'] as BoardPreset[]).map((p) => ({ value: p, label: t(`businessBoard.period.${p}`) }))
)
/** A month or week that is not this one or the last: no preset is highlighted ('' is no option's value). */
const activePreset = computed(() => props.preset ?? ('' as BoardPreset))
</script>
