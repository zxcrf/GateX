<template>
  <Page>
    <QueryFilter @search="applyFilter" @reset="resetFilter">
      <QueryField :label="t('routingPolicies.filter.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="keyword" :placeholder="t('routingPolicies.filter.keywordPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <template #extra>
        <GxButton variant="primary" data-test="rp-create" @click="openForm(null)">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('routingPolicies.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" :aria-busy="policies.loading.value" data-focus-fallback tabindex="-1" data-test="routing-policies-table">
        <GxDataTable :columns="columns" :data="rows" :loading="policies.loading.value && rows.length === 0" row-key="id">
          <template #cell-policy="{ row }">
            <div class="flex min-w-0 items-center gap-2">
              <GxTooltip v-if="row.description" width-class="w-64" class="!ml-0 min-w-0" data-test="rp-desc-tip">
                <template #trigger>
                  <button type="button" class="cursor-help truncate font-medium text-fg underline decoration-ink-300 decoration-dotted underline-offset-4 hover:text-brand-600" data-test="rp-open" @click="openForm(row as RoutingPolicy)">{{ row.name }}</button>
                </template>
                {{ row.description }}
              </GxTooltip>
              <button v-else type="button" class="truncate font-medium text-fg hover:text-brand-600" data-test="rp-open" @click="openForm(row as RoutingPolicy)">{{ row.name }}</button>
              <GxTag v-if="row.is_default" tone="brand" data-test="rp-default-tag">{{ t('routingPolicies.defaultTag') }}</GxTag>
              <GxTag v-if="row.is_builtin" data-test="rp-builtin-tag">{{ t('routingPolicies.builtinTag') }}</GxTag>
            </div>
            <span class="block font-mono text-caption text-fg-muted" data-test="rp-row-code">{{ row.code }}</span>
          </template>

          <template #cell-mode="{ row }">
            <GxTag tone="neutral" data-test="rp-row-mode">{{ t(`routingPolicies.mode.${row.selection_mode}.short`) }}</GxTag>
            <span class="ml-1.5 text-fg-muted">{{ t(`routingPolicies.mode.${row.selection_mode}.title`) }}</span>
          </template>

          <template #cell-protections="{ row }">
            <div v-if="badgesOf(row as RoutingPolicy).length" class="flex flex-wrap gap-1" data-test="rp-row-protections">
              <GxTag v-for="b in badgesOf(row as RoutingPolicy)" :key="b.key" :tone="b.tone">{{ b.label }}</GxTag>
            </div>
            <span v-else class="text-caption text-fg-muted" data-test="rp-row-protections">{{ t('routingPolicies.badge.none') }}</span>
          </template>

          <template #cell-refs="{ row }">
            <div v-if="(row as RoutingPolicy).refs.length" class="flex flex-wrap gap-1" data-test="rp-row-refs">
              <GxTag v-for="r in (row as RoutingPolicy).refs" :key="`${r.kind}-${r.id}`">{{ refLabel(r) }}</GxTag>
            </div>
            <span v-else class="text-caption text-fg-muted" data-test="rp-row-refs">{{ t('routingPolicies.noRefs') }}</span>
          </template>

          <template #cell-enabled="{ row }">
            <GxToggle
              :model-value="row.enabled"
              :disabled="row.is_default || busy.has(row.id)"
              :title="row.is_default ? t('routingPolicies.disableBlockedDefault') : undefined"
              :aria-label="t('routingPolicies.statusOf', { name: row.name })"
              data-test="rp-enabled"
              @update:model-value="(v) => toggleEnabled(row as RoutingPolicy, v)"
            />
          </template>

          <template #cell-updated_at="{ row }">
            <span class="whitespace-nowrap tabular-nums">{{ formatDateTime(row.updated_at) }}</span>
          </template>

          <template #cell-actions="{ row }">
            <RowActions :inline="{ key: 'edit', label: t('routingPolicies.edit'), icon: 'pencil' }" :items="menuItems(row as RoutingPolicy)" :handler="(k) => onAction(k, row as RoutingPolicy)" />
          </template>

          <template #empty>
            <TableEmpty :error="policies.error.value" :filtered="filtered" :title="t('routingPolicies.empty')" @retry="policies.reload" @reset="resetFilter" />
          </template>
        </GxDataTable>
      </div>
    </RowActionsProvider>

    <RoutingPolicyDrawer :show="drawer.open" :editing="drawer.target" @close="drawer.open = false" @saved="onSaved" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import {
  deleteRoutingPolicy,
  listRoutingPolicies,
  setRoutingPolicyDefault,
  setRoutingPolicyEnabled,
  type RoutingPolicy,
  type RoutingPolicyRef
} from '@/api/routingPolicies'
import type { ApiError } from '@/api/types'
import { GxButton, GxDataTable, GxInput, GxTag, GxToggle, GxTooltip, useToast, type Column } from '@/components/base'
import { formatDateTime, Page, QueryField, QueryFilter, RowActions, RowActionsProvider, TableEmpty, type RowMenuItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import RoutingPolicyDrawer from './routing-policies/RoutingPolicyDrawer.vue'

/**
 * 调度策略 (platform administrator): machine-selection policy templates (Default / TTFT / TPOT / Weight),
 * TTFT P99 overflow, fallback, VIP fast-tier, and sensitive-data internal isolation.
 */
const { t } = useI18n()
const toast = useToast()

const policies = useAsyncResource((signal) => listRoutingPolicies(signal))
const keyword = ref('')
const applied = ref('')
const rows = computed<RoutingPolicy[]>(() => {
  const q = applied.value.trim().toLowerCase()
  const all = policies.data.value ?? []
  if (!q) return all
  return all.filter((p) => p.name.toLowerCase().includes(q) || p.code.toLowerCase().includes(q) || p.description.toLowerCase().includes(q))
})
const filtered = computed(() => applied.value.trim() !== '')
function applyFilter(): void {
  applied.value = keyword.value
}
function resetFilter(): void {
  keyword.value = ''
  applied.value = ''
}
const busy = reactive(new Set<number>())

const columns = computed<Column[]>(() => [
  { key: 'policy', label: t('routingPolicies.col.policy') },
  { key: 'mode', label: t('routingPolicies.col.mode') },
  { key: 'protections', label: t('routingPolicies.col.protections') },
  { key: 'refs', label: t('routingPolicies.col.refs') },
  { key: 'enabled', label: t('routingPolicies.col.enabled') },
  { key: 'updated_at', label: t('routingPolicies.col.updated') },
  { key: 'actions', label: t('routingPolicies.col.actions'), width: 80 }
])

function refLabel(r: RoutingPolicyRef): string {
  const kind = r.kind === 'queue' || r.kind === 'template' ? t(`routingPolicies.refKind.${r.kind}`) : r.kind
  return `${kind}: ${r.name || r.code}`
}

function badgesOf(p: RoutingPolicy): Array<{ key: string; label: string; tone: 'neutral' | 'brand' | 'success' | 'warning' | 'danger' }> {
  const out: Array<{ key: string; label: string; tone: 'neutral' | 'brand' | 'success' | 'warning' | 'danger' }> = []
  if (p.sensitive_hard_filter_enabled) out.push({ key: 'sec', label: t('routingPolicies.badge.sensitiveHard'), tone: 'danger' })
  if (p.vip_fast_tier_enabled) {
    const hard = p.strategy_params?.vip_fast_tier_action === 'hard_filter'
    out.push({ key: 'vip', label: t(hard ? 'routingPolicies.badge.vipFastHard' : 'routingPolicies.badge.vipFastPrefer'), tone: 'brand' })
  }
  if (p.ttft_p99_fallback_enabled) out.push({ key: 'p99', label: t('routingPolicies.badge.ttftP99'), tone: 'warning' })
  if (p.model_fallback_enabled) out.push({ key: 'fb', label: t('routingPolicies.badge.modelFallback'), tone: 'success' })
  return out
}

function deleteReason(p: RoutingPolicy): string | undefined {
  if (p.is_builtin) return t('routingPolicies.deleteBlockedBuiltin')
  if (p.is_default) return t('routingPolicies.deleteBlockedDefault')
  if (p.refs.length > 0) return t('routingPolicies.deleteBlockedInUse')
  return undefined
}

function menuItems(p: RoutingPolicy): RowMenuItem[] {
  const blocked = deleteReason(p)
  const items: RowMenuItem[] = []
  if (!p.is_default) {
    items.push({
      key: 'default',
      label: t('routingPolicies.setDefault'),
      icon: 'star',
      confirm: {
        title: t('routingPolicies.setDefaultTitle'),
        message: t('routingPolicies.setDefaultMessage', { name: p.name })
      }
    })
  }
  if (items.length) items.push({ key: 'sep', label: '', divider: true })
  items.push({
    key: 'delete',
    label: t('routingPolicies.delete'),
    icon: 'trash',
    danger: true,
    disabled: !!blocked,
    title: blocked,
    confirm: {
      title: t('routingPolicies.deleteTitle'),
      message: t('routingPolicies.deleteMessage', { name: p.name })
    }
  })
  return items
}

function formatInUseError(e: unknown): string {
  if (errorKey(e) === 'GATEX_ROUTING_POLICY_IN_USE') {
    const refs = ((e as ApiError).data as { refs?: RoutingPolicyRef[] } | undefined)?.refs ?? []
    if (refs.length > 0) {
      return t('routingPolicies.inUseDetail', { refs: refs.map(refLabel).join('、') })
    }
  }
  return errorMessage(e)
}

const drawer = reactive<{ open: boolean; target: RoutingPolicy | null }>({ open: false, target: null })

function openForm(target: RoutingPolicy | null): void {
  drawer.target = target
  drawer.open = true
}

function onSaved(): void {
  drawer.open = false
  void policies.reload()
}

async function toggleEnabled(row: RoutingPolicy, next: boolean): Promise<void> {
  if (busy.has(row.id)) return
  busy.add(row.id)
  try {
    await setRoutingPolicyEnabled(row.id, next)
    toast.success(t(next ? 'routingPolicies.toast.enabled' : 'routingPolicies.toast.disabled'))
  } catch (e) {
    toast.error(formatInUseError(e))
  } finally {
    busy.delete(row.id)
    await policies.reload()
  }
}

async function onAction(key: string, row: RoutingPolicy): Promise<void> {
  if (key === 'edit') {
    openForm(row)
    return
  }
  try {
    if (key === 'default') {
      await setRoutingPolicyDefault(row.id)
      toast.success(t('routingPolicies.toast.setDefault'))
    } else if (key === 'delete') {
      await deleteRoutingPolicy(row.id)
      toast.success(t('routingPolicies.toast.deleted'))
    }
  } catch (e) {
    toast.error(formatInUseError(e))
  }
  await policies.reload()
}
</script>
