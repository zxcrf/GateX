<template>
  <div class="space-y-6">
    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="qos-templates-table">
        <GxDataTable :columns="columns" :data="templates" :loading="loading && templates.length === 0" row-key="id">
          <template #cell-template="{ row }">
            <div class="flex min-w-0 items-center gap-2">
              <button type="button" class="truncate font-medium text-fg hover:text-brand-600" data-test="tpl-open" @click="openForm(row as QoSTemplate)">{{ row.name }}</button>
              <GxTag v-if="row.is_builtin" tone="neutral" data-test="tpl-builtin-tag">{{ t('qos.templates.builtinTag') }}</GxTag>
            </div>
            <span class="block font-mono text-caption text-fg-muted">{{ row.code }}</span>
          </template>

          <template #cell-defaults="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <GxTag tone="brand">{{ t('qos.priorityLabel', { n: row.default_priority }) }}</GxTag>
              <span v-if="row.default_overflow_mode !== 'fail_fast'" class="tabular-nums text-fg">{{ t('qos.waitSecondsUnit', { n: row.default_max_wait_seconds }) }}</span>
              <GxTag tone="neutral">{{ t(`qos.overflow.${row.default_overflow_mode}`) }}</GxTag>
              <span v-if="(row.default_per_user_max ?? 0) > 0" class="text-caption tabular-nums text-fg-muted">{{ t('qos.perUserCap', { n: row.default_per_user_max }) }}</span>
            </div>
          </template>

          <template #cell-quota="{ row }">
            <span class="tabular-nums text-fg">{{ row.default_min_pct }}% ~ {{ row.default_max_pct }}%</span>
          </template>

          <template #cell-profile="{ row }">
            <span class="text-caption text-fg-muted">{{
              t('qos.templates.profileFmt', {
                isl: row.default_profile_isl,
                osl: row.default_profile_osl,
                cache: row.default_profile_cache_hit_pct
              })
            }}</span>
          </template>

          <template #cell-policy="{ row }">
            <span class="text-fg">{{ policyLabel(row as QoSTemplate) }}</span>
          </template>

          <template #cell-actions="{ row }">
            <RowActions
              :inline="{ key: 'edit', label: t('qos.edit'), icon: 'pencil' }"
              :items="menuItems(row as QoSTemplate)"
              :handler="(k) => onAction(k, row as QoSTemplate)"
            />
          </template>

          <template #empty>
            <TableEmpty :error="error" :title="t('qos.templates.empty')" @retry="emit('reload')" />
          </template>
        </GxDataTable>
      </div>
    </RowActionsProvider>

    <section class="space-y-3" data-test="qos-rules-cards">
      <h3 class="text-body font-medium text-fg">{{ t('qos.templates.rulesTitle') }}</h3>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <article v-for="n in [1, 2, 3, 4]" :key="n" class="gx-card space-y-1.5 p-4">
          <h4 class="font-medium text-fg">{{ t(`qos.templates.rule${n}Title`) }}</h4>
          <p class="text-caption leading-relaxed text-fg-muted">{{ t(`qos.templates.rule${n}Desc`, { defaultName: resolvedDefaultQueueName }) }}</p>
        </article>
      </div>
    </section>

    <QoSTemplateDrawer :show="drawer.open" :editing="drawer.target" :policies="policies" @close="drawer.open = false" @saved="onSaved" />
  </div>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { deleteQoSTemplate, type QoSTemplate } from '@/api/qos'
import type { RoutingPolicy } from '@/api/routingPolicies'
import { GxDataTable, GxTag, useToast, type Column } from '@/components/base'
import { RowActions, RowActionsProvider, TableEmpty, type RowMenuItem } from '@/components/house'
import QoSTemplateDrawer from './QoSTemplateDrawer.vue'

interface Props {
  templates: QoSTemplate[]
  policies: RoutingPolicy[]
  defaultQueueName?: string
  loading: boolean
  error: string | null
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'reload'): void }>()

const { t } = useI18n()
const toast = useToast()
const resolvedDefaultQueueName = computed(() => props.defaultQueueName || t('qos.defaultTag'))

const columns = computed<Column[]>(() => [
  { key: 'template', label: t('qos.templates.col.template') },
  { key: 'defaults', label: t('qos.templates.col.defaults') },
  { key: 'quota', label: t('qos.templates.col.quota') },
  { key: 'profile', label: t('qos.templates.col.profile') },
  { key: 'policy', label: t('qos.templates.col.policy') },
  { key: 'actions', label: t('qos.templates.col.actions') }
])

const drawer = reactive<{ open: boolean; target: QoSTemplate | null }>({ open: false, target: null })

function openForm(tpl: QoSTemplate | null): void {
  drawer.target = tpl
  drawer.open = true
}

function policyLabel(tpl: QoSTemplate): string {
  if (tpl.default_routing_policy_name) return tpl.default_routing_policy_name
  if (tpl.default_routing_policy_id != null) {
    const found = props.policies.find((p) => p.id === tpl.default_routing_policy_id)
    if (found) return found.name
  }
  return t('qos.noPolicy')
}

function menuItems(tpl: QoSTemplate): RowMenuItem[] {
  return [
    {
      key: 'delete',
      label: t('qos.delete'),
      icon: 'trash',
      danger: true,
      confirm: { title: t('qos.delete'), message: t('qos.templates.deleteMessage', { name: tpl.name }) }
    }
  ]
}

async function onAction(key: string, tpl: QoSTemplate): Promise<void> {
  if (key === 'edit') {
    openForm(tpl)
    return
  }
  if (key !== 'delete') return
  try {
    await deleteQoSTemplate(tpl.id)
    toast.success(t('qos.toast.templateDeleted'))
    emit('reload')
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

function onSaved(): void {
  drawer.open = false
  emit('reload')
}

// The create button lives in the parent's tab header row (same position as the queue one).
function openCreate(): void {
  openForm(null)
}

defineExpose({ openCreate })
</script>
