<template>
  <div class="grid grid-cols-1 gap-4 lg:grid-cols-3" data-test="dash-task-drill">
    <section v-for="c in cards" :key="c.by" class="gx-card min-w-0 p-4" :data-test="`dash-task-drill-${c.by}`">
      <CardHeader :title="c.title" :subtitle="c.subtitle">
        <template v-if="c.by === 'team'" #action>
          <Segmented v-model="level" :options="levelOptions" :label="t('dash.tasks.byTeam')" size="sm" data-test="dash-task-drill-level" />
        </template>
      </CardHeader>
      <GxSkeleton v-if="c.state.loading && !c.state.data" height="160px" />
      <PanelError v-else-if="c.state.error" :message="c.state.error" @retry="load(c.by)" />
      <template v-else-if="c.state.data">
        <GxEmpty v-if="c.state.data.groups.length === 0" style="height: 120px">{{ t('dash.tasks.drillEmpty') }}</GxEmpty>
        <table v-else class="gx-table gx-table-compact gx-table-plain table-fixed">
          <tbody>
            <tr v-for="g in c.state.data.groups" :key="g.key" data-test="dash-task-drill-row">
              <td class="truncate" :title="label(c.by, g)">
                <button
                  v-if="c.by !== 'team'"
                  type="button"
                  class="gx-btn gx-btn-text h-auto min-w-0 max-w-full truncate p-0 text-left font-normal text-text-primary hover:text-brand-500"
                  :title="c.by === 'model' ? t('dash.tasks.openModel') : t('dash.tasks.openUser')"
                  data-test="dash-task-drill-open"
                  @click="open(c.by, g)"
                >
                  {{ label(c.by, g) }}
                </button>
                <span v-else :class="{ 'text-tertiary': g.key === '0' }">{{ label(c.by, g) }}</span>
                <span v-if="c.by === 'user' && g.team" class="text-caption text-tertiary"> · {{ g.team }}</span>
              </td>
              <td class="w-[38%] text-right tabular-nums">
                <span class="mr-1.5 inline-block h-1.5 rounded-full bg-brand-500 align-middle" :style="{ width: `${bar(g.actual_cost, c.state.data.total.actual_cost)}px` }" />
                {{ pct(share(g.actual_cost, c.state.data.total.actual_cost)) }}
              </td>
              <td class="w-20 text-right tabular-nums">{{ formatMoney(g.actual_cost) }}</td>
            </tr>
            <tr v-if="c.state.data.other_groups > 0" class="text-tertiary" data-test="dash-task-drill-others">
              <td>{{ t('dash.tasks.others', { n: c.state.data.other_groups }) }}</td>
              <td class="text-right tabular-nums">{{ pct(share(c.state.data.others.actual_cost, c.state.data.total.actual_cost)) }}</td>
              <td class="text-right tabular-nums">{{ formatMoney(c.state.data.others.actual_cost) }}</td>
            </tr>
          </tbody>
        </table>
      </template>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getTaskBreakdown, type DashboardFilter, type DashboardWindow, type TaskBreakdown, type TaskBreakdownBy, type TaskGroup } from '@/api/dashboardAdmin'
import { GxEmpty, GxSkeleton } from '@/components/base'
import { CardHeader, formatMoney, Segmented } from '@/components/house'
import { loaded } from '@/views/platform/ops/loaded'
import { runPanel } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 任务下钻: the task picked on the treemap split three ways (usage.TaskBreakdown): the models that serve it, the callers
 * (each opens its user page) and the callers' current teams, either their own team or rolled up to the teams right
 * under the root. Each split reads and fails on its own; a new task, window or scope reads all three again.
 */
const props = defineProps<{ tag: string; params: DashboardWindow & DashboardFilter; taskName: string }>()
const emit = defineEmits<{ (e: 'open-model', model: string): void; (e: 'open-user', id: string): void }>()
const { t } = useI18n()

const level = ref<'0' | '1'>('0')
const levelOptions = computed(() => [
  { label: t('dash.tasks.teamDirect'), value: '0' as const },
  { label: t('dash.tasks.teamTop'), value: '1' as const }
])
const states = {
  model: reactive(loaded<TaskBreakdown>()),
  user: reactive(loaded<TaskBreakdown>()),
  team: reactive(loaded<TaskBreakdown>())
}
const failed = (): string => t('house.list.loadFailed')
const load = (by: TaskBreakdownBy) =>
  runPanel(states[by], (s) => getTaskBreakdown({ ...props.params, tag: props.tag, by, ...(by === 'team' ? { level: Number(level.value) } : {}) }, s), failed())

watch(
  () => [props.tag, JSON.stringify(props.params)],
  () => {
    void load('model')
    void load('user')
    void load('team')
  },
  { immediate: true }
)
watch(level, () => void load('team'))

const cards = computed(() => [
  { by: 'model' as const, title: t('dash.tasks.byModel'), subtitle: t('dash.tasks.byModelSub', { task: props.taskName }), state: states.model },
  { by: 'user' as const, title: t('dash.tasks.byUser'), subtitle: t('dash.tasks.byUserSub', { task: props.taskName }), state: states.user },
  { by: 'team' as const, title: t('dash.tasks.byTeam'), subtitle: t('dash.tasks.byTeamSub'), state: states.team }
])

const share = (part: number, whole: number): number | null => (whole > 0 ? part / whole : null)
const pct = (v: number | null): string => (v === null ? '-' : `${(v * 100).toFixed(1)}%`)
/** The bar of a share, at most 72 px. */
const bar = (part: number, whole: number): number => Math.max(2, Math.round((share(part, whole) ?? 0) * 72))
const label = (by: TaskBreakdownBy, g: TaskGroup): string => {
  if (by === 'team') return g.key === '0' ? t('dash.tasks.noTeam') : g.name
  if (by === 'user') return g.name || g.detail || t('dash.tasks.noName')
  return g.name
}
const open = (by: TaskBreakdownBy, g: TaskGroup): void => {
  if (by === 'model') emit('open-model', g.key)
  else emit('open-user', g.key)
}
</script>
