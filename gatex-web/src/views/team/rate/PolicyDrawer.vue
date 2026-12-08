<template>
  <GxDrawer :show="show" :title="policy?.name ?? ''" size="lg" @close="emit('close')">
    <div v-if="policy" class="space-y-4" data-test="rate-detail">
      <section class="space-y-3 border-b border-border pb-4">
        <div class="flex min-w-0 flex-wrap items-center gap-2">
          <GxTag v-if="policy.is_default" tone="brand">{{ t('rate.defaultTag') }}</GxTag>
          <p v-if="policy.description" class="break-all text-body text-fg-muted" data-test="rate-detail-desc">{{ policy.description }}</p>
        </div>
        <div v-if="policy.schedules.length" class="flex flex-wrap items-center gap-2" data-test="rate-detail-base">
          <span class="text-body font-medium text-fg">{{ t('rate.schedule.base') }}</span>
          <span class="text-caption text-fg-muted">{{ t('rate.schedule.baseHint') }}</span>
          <GxTag v-if="policy.active_schedule === null" tone="success">{{ t('rate.schedule.active') }}</GxTag>
        </div>
        <div class="grid gap-3 text-body sm:grid-cols-2">
          <div>
            <p class="mb-1 text-caption text-fg-muted">{{ t('rate.col.request') }}</p>
            <RuleList :rules="policy.request_rules" kind="request" />
          </div>
          <div>
            <p class="mb-1 text-caption text-fg-muted">{{ t('rate.col.token') }}</p>
            <RuleList :rules="policy.token_rules" kind="token" />
          </div>
        </div>
      </section>

      <section v-if="policy.schedules.length" class="space-y-3 border-b border-border pb-4" data-test="rate-detail-schedules">
        <div class="flex flex-wrap items-baseline gap-2">
          <h4 class="gx-card-title">{{ t('rate.schedule.title') }}</h4>
          <span class="text-caption text-fg-muted">{{ t('rate.schedule.inZone', { zone: policy.timezone }) }}</span>
        </div>
        <div v-for="(s, i) in policy.schedules" :key="i" class="space-y-2 rounded border border-border p-3" data-test="rate-detail-schedule">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-body font-medium text-fg">{{ scheduleText(t, s) }}</span>
            <GxTag v-if="policy.active_schedule === i" tone="success">{{ t('rate.schedule.active') }}</GxTag>
          </div>
          <div class="grid gap-3 text-body sm:grid-cols-2">
            <div>
              <p class="mb-1 text-caption text-fg-muted">{{ t('rate.col.request') }}</p>
              <RuleList :rules="s.request_rules" kind="request" />
            </div>
            <div>
              <p class="mb-1 text-caption text-fg-muted">{{ t('rate.col.token') }}</p>
              <RuleList :rules="s.token_rules" kind="token" />
            </div>
          </div>
        </div>
      </section>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <Segmented v-model="tab" :options="tabOptions" :label="t('rate.col.type')" />
        <div class="flex items-center gap-2">
          <div class="w-56 max-w-full">
            <GxSearchInput v-model="search" :placeholder="t('rate.searchHint')" @search="onSearch" />
          </div>
          <GxButton data-test="rate-detail-bind" @click="emit('bind', tab)">
            <template #icon><GxIcon name="link" /></template>
            {{ tab === 'member' ? t('rate.bindMember') : t('rate.bindKey') }}
          </GxButton>
        </div>
      </div>

      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="loading && items.length > 0 && 'opacity-60'" :aria-busy="loading" data-test="rate-bindings">
        <GxDataTable :columns="columns" :data="items" :loading="loading && items.length === 0" row-key="id">
          <template #cell-target="{ row }">
            <div class="flex min-w-0 items-center gap-2">
              <div class="min-w-0">
                <p class="truncate font-medium text-fg">{{ targetName(row as RateBinding) }}</p>
                <p v-if="subline(row as RateBinding)" class="truncate text-caption text-fg-muted">{{ subline(row as RateBinding) }}</p>
              </div>
              <GxTag v-if="row.gone" tone="danger" data-test="rate-gone">{{ t('rate.gone') }}</GxTag>
            </div>
          </template>
          <template #cell-team="{ row }">{{ row.team_name }}</template>
          <template #cell-updated_at="{ row }"><span class="whitespace-nowrap tabular-nums">{{ formatDateTime(row.updated_at) }}</span></template>
          <template #cell-actions="{ row }">
            <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
            <div class="flex items-center justify-start gap-1">
              <GxButton variant="text" size="sm" danger :aria-label="t('rate.unbind')" :title="t('rate.unbind')" data-test="rate-unbind" @click="asking = row as RateBinding">
                <template #icon><GxIcon name="chainOff" /></template>
              </GxButton>
            </div>
          </template>
          <template #empty>
            <TableEmpty :error="error" :filtered="!!applied" :title="tab === 'member' ? t('rate.emptyMembers') : t('rate.emptyKeys')" @retry="load" @reset="resetSearch" />
          </template>
        </GxDataTable>
        <GxPagination v-if="total > 0" :total="total" :page="page" :page-size="pageSize" :show-page-size-selector="false" @update:page="(p) => ((page = p), load())" />
      </div>
    </div>
  </GxDrawer>

  <GxConfirmDialog
    :show="!!asking"
    :title="t('rate.unbindTitle')"
    :message="asking ? unbindMessage(asking) : ''"
    danger
    :confirm-text="t('rate.unbind')"
    :cancel-text="t('common.cancel')"
    @confirm="doUnbind"
    @cancel="asking = null"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { deleteRateBinding, listRateBindings, type RateBinding, type RatePolicy, type RateTargetType } from '@/api/ratePolicies'
import { errorMessage } from '@/api/errors'
import { GxButton, GxConfirmDialog, GxDataTable, GxDrawer, GxPagination, GxSearchInput, GxTag, useToast, type Column } from '@/components/base'
import { formatDateTime, Segmented, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import RuleList from './RuleList.vue'
import { scheduleText } from './schedules'
import { targetName } from './target'

/**
 * A policy's detail: its base rules, its scheduled periods (the one in force now marked), and the members and API
 * keys bound to it, one tab each, with 解绑. `changed` is
 * emitted after an unbind so the page reads the counts again; the page calls `reload` after a bind.
 */
const props = defineProps<{ show: boolean; policy: RatePolicy | null; defaultPolicy: RatePolicy | null; initialTab: RateTargetType }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'bind', type: RateTargetType): void; (e: 'changed'): void }>()
const { t } = useI18n()
const toast = useToast()

const tab = ref<RateTargetType>('member')
const search = ref('')
const applied = ref('')
const items = ref<RateBinding[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 10
const loading = ref(false)
const error = ref<string | null>(null)
const asking = ref<RateBinding | null>(null)
let seq = 0

const tabOptions = computed(() => [
  { value: 'member' as const, label: t('rate.target.member'), count: props.policy?.member_count ?? 0 },
  { value: 'api_key' as const, label: t('rate.target.api_key'), count: props.policy?.key_count ?? 0 }
])
const columns = computed<Column[]>(() => [
  { key: 'target', label: t('rate.col.target') },
  { key: 'team', label: t('rate.col.team') },
  { key: 'updated_at', label: t('rate.col.updated') },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

/** A member: its e-mail under the name. A key: its owner. */
function subline(b: RateBinding): string {
  if (b.target_type === 'api_key') return b.display_name || b.email
  return b.display_name && b.email !== b.display_name ? b.email : ''
}

async function load(): Promise<void> {
  if (!props.policy) return
  const mine = ++seq
  loading.value = true
  error.value = null
  try {
    const res = await listRateBindings({ policy_id: props.policy.id, target_type: tab.value, search: applied.value, page: page.value, page_size: pageSize })
    if (mine !== seq) return
    items.value = res.items
    total.value = res.total
  } catch (e) {
    if (mine !== seq) return
    items.value = []
    total.value = 0
    error.value = errorMessage(e)
  } finally {
    if (mine === seq) loading.value = false
  }
}

function onSearch(v: string): void {
  applied.value = v.trim()
  page.value = 1
  void load()
}
function resetSearch(): void {
  search.value = ''
  onSearch('')
}

watch(
  () => [props.show, props.policy?.id, props.initialTab] as const,
  ([open]) => {
    if (!open) return
    tab.value = props.initialTab
    search.value = applied.value = ''
    page.value = 1
    items.value = []
    total.value = 0
    void load()
  },
  { immediate: true }
)
watch(tab, () => {
  search.value = applied.value = ''
  page.value = 1
  items.value = []
  void load()
})
defineExpose({ reload: load })

/** Members without a binding fall back to the default policy; keys do not. */
function unbindMessage(b: RateBinding): string {
  const name = targetName(b)
  const def = b.target_type === 'member' ? props.defaultPolicy : null
  return def && def.id !== b.policy_id ? t('rate.unbindDefault', { name, policy: def.name }) : t('rate.unbindNone', { name })
}

async function doUnbind(): Promise<void> {
  const b = asking.value
  asking.value = null
  if (!b) return
  try {
    await deleteRateBinding(b.id)
    toast.success(t('rate.unbound'))
  } catch (e) {
    toast.error(errorMessage(e))
  }
  emit('changed')
  await load()
}
</script>
