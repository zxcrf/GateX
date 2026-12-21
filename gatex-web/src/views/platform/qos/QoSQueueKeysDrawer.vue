<template>
  <GxDrawer
    :show="show"
    :title="queue ? t('qos.keysDrawer.title', { name: queue.name }) : ''"
    :width="820"
    @close="emit('close')"
  >
    <div v-if="queue" class="space-y-4">
      <GxAlert v-if="isDisabled" type="warning" data-test="qos-keys-disabled-banner">
        {{ t('qos.keysDrawer.disabledBanner') }}
      </GxAlert>
      <GxAlert v-else-if="isDefault" type="info" data-test="qos-keys-default-banner">
        {{ t('qos.keysDrawer.defaultBanner', { name: queue.name }) }}
      </GxAlert>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="w-72 max-w-full">
          <GxSearchInput
            id="qos-keys-search"
            v-model="search"
            :placeholder="t('qos.keysDrawer.searchPlaceholder')"
            :debounce-ms="150"
            data-test="qos-keys-search"
            @search="onSearch"
          />
        </div>
        <GxButton
          v-if="!isDefault && !isDisabled"
          variant="primary"
          data-test="qos-keys-open-add"
          @click="openAddModal"
        >
          <template #icon><GxIcon name="plus" /></template>
          {{ t('qos.keysDrawer.addKeys') }}
        </GxButton>
      </div>

      <p class="text-caption text-fg-muted" data-test="qos-keys-vip-note">
        {{ t('qos.keysDrawer.vipNote') }}
      </p>

      <div
        class="overflow-hidden rounded-lg border border-border bg-surface"
        :class="loading && items.length > 0 && 'opacity-60'"
        :aria-busy="loading"
        data-test="qos-bound-keys-table"
      >
        <GxDataTable
          :columns="columns"
          :data="items"
          :loading="loading && items.length === 0"
          row-key="api_key_id"
          :column-settings="false"
          dense
        >
          <template #header-vip="{ column }">
            <span class="inline-flex items-center whitespace-nowrap">
              <span>{{ column.label }}</span>
              <GxTooltip :content="t('qos.keysDrawer.vipHelp')" width-class="w-72" data-test="qos-keys-vip-help">
                <template #trigger>
                  <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                </template>
              </GxTooltip>
            </span>
          </template>

          <template #cell-key="{ row }">
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-1.5">
                <span class="truncate font-medium text-fg">{{ row.key_name }}</span>
                <GxTag v-if="row.key_is_vip" tone="brand" data-test="qos-key-vip-badge">
                  <GxIcon name="anCrown" size="12px" />
                  <span>VIP</span>
                </GxTag>
              </div>
              <p class="truncate font-mono text-caption text-fg-muted">{{ row.masked_key }}</p>
            </div>
          </template>

          <template #cell-owner="{ row }">
            <div class="min-w-0">
              <p class="truncate text-fg">{{ ownerTitle(row as QoSBindableKey) }} · {{ row.team_name }}</p>
              <p v-if="row.user_display_name && row.user_display_name !== row.user_email" class="truncate text-caption text-fg-muted">
                {{ row.user_email }}
              </p>
            </div>
          </template>

          <template #cell-keyCap="{ row }">
            <div v-if="editingCapId === row.api_key_id" class="flex flex-wrap items-center gap-1.5">
              <div class="w-24">
                <GxInput
                  v-model="editingCapVal"
                  inputmode="numeric"
                  :placeholder="t('qos.keysDrawer.keyCapPlaceholder')"
                  :data-test="`qos-key-cap-input-${row.api_key_id}`"
                />
              </div>
              <GxButton
                size="sm"
                variant="primary"
                :loading="busyCapIds.has(row.api_key_id)"
                :data-test="`qos-key-cap-save-${row.api_key_id}`"
                @click="saveKeyCap(row as QoSBindableKey)"
              >
                {{ t('qos.keysDrawer.keyCapSave') }}
              </GxButton>
              <GxButton
                v-if="row.per_key_max_override != null"
                size="sm"
                variant="text"
                :disabled="busyCapIds.has(row.api_key_id)"
                :data-test="`qos-key-cap-clear-${row.api_key_id}`"
                @click="clearKeyCap(row as QoSBindableKey)"
              >
                {{ t('qos.keysDrawer.keyCapClear') }}
              </GxButton>
              <GxButton size="sm" variant="text" @click="editingCapId = null">
                {{ t('common.cancel') }}
              </GxButton>
            </div>
            <div v-else class="space-y-0.5">
              <div class="flex flex-wrap items-center gap-1.5">
                <GxTag v-if="row.per_key_max_override != null" tone="brand" :data-test="`qos-key-cap-badge-${row.api_key_id}`">
                  {{
                    row.per_key_max_override > 0
                      ? t('qos.keysDrawer.keyCapOverrideTag', { n: row.per_key_max_override })
                      : t('qos.keysDrawer.keyCapOverrideZero')
                  }}
                </GxTag>
                <span v-else class="text-caption tabular-nums text-fg-muted">
                  {{
                    queue.per_key_max > 0
                      ? t('qos.keysDrawer.keyCapInherit', { n: queue.per_key_max })
                      : t('qos.keysDrawer.keyCapUnlimited')
                  }}
                </span>
                <GxButton
                  v-if="!isDisabled"
                  size="sm"
                  variant="text"
                  :data-test="`qos-key-cap-edit-${row.api_key_id}`"
                  @click="startEditKeyCap(row as QoSBindableKey)"
                >
                  {{ t('qos.keysDrawer.keyCapEdit') }}
                </GxButton>
              </div>
              <p
                v-if="isOverrideAboveUserCap(row as QoSBindableKey)"
                class="text-caption text-warning-700"
                :data-test="`qos-key-override-user-warn-${row.api_key_id}`"
              >
                {{ t('qos.keysDrawer.keyCapUserWarn', { userMax: queue.per_user_max }) }}
              </p>
            </div>
          </template>

          <template #cell-vip="{ row }">
            <GxToggle
              :model-value="Boolean(row.key_is_vip)"
              :disabled="isDisabled || busyVipIds.has(row.api_key_id)"
              :aria-label="t('qos.keysDrawer.vipToggleAria', { name: row.key_name })"
              :data-test="`qos-key-vip-${row.api_key_id}`"
              @update:model-value="(v) => onToggleVip(row as QoSBindableKey, v)"
            />
          </template>

          <template v-if="!isDefault" #cell-actions="{ row }">
            <div class="flex items-center justify-start gap-1">
              <GxButton
                variant="text"
                size="sm"
                danger
                :disabled="busyUnbindIds.has(row.api_key_id)"
                :aria-label="t('qos.keysDrawer.unbind')"
                :title="t('qos.keysDrawer.unbind')"
                :data-test="`qos-key-unbind-${row.api_key_id}`"
                @click="askingUnbind = row as QoSBindableKey"
              >
                <template #icon><GxIcon name="chainOff" /></template>
              </GxButton>
            </div>
          </template>

          <template #empty>
            <TableEmpty
              :error="error"
              :filtered="!!appliedSearch"
              :title="isDefault ? t('qos.keysDrawer.emptyDefault', { name: queue.name }) : t('qos.keysDrawer.empty')"
              @retry="loadBound"
              @reset="resetSearch"
            />
          </template>
        </GxDataTable>
        <GxPagination
          v-if="total > 0"
          :total="total"
          :page="page"
          :page-size="pageSize"
          :show-page-size-selector="false"
          @update:page="(p) => ((page = p), loadBound())"
        />
      </div>
    </div>
  </GxDrawer>

  <GxConfirmDialog
    :show="!!askingUnbind"
    :title="t('qos.keysDrawer.unbindTitle')"
    :message="askingUnbind ? t('qos.keysDrawer.unbindMessage', { name: askingUnbind.key_name, defaultName: resolvedDefaultQueueName }) : ''"
    danger
    :confirm-text="t('qos.keysDrawer.unbind')"
    :cancel-text="t('common.cancel')"
    @confirm="confirmUnbind"
    @cancel="askingUnbind = null"
  />

  <GxModal
    :show="addOpen"
    :title="queue ? t('qos.keysDrawer.addTitle', { name: queue.name }) : ''"
    size="lg"
    @close="closeAddModal"
  >
    <div class="space-y-3">
      <p class="text-caption text-fg-muted" data-test="qos-add-keys-hint">{{ t('qos.keysDrawer.addHint') }}</p>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="w-72 max-w-full">
          <GxSearchInput
            id="qos-add-keys-search"
            v-model="addSearch"
            :placeholder="t('qos.keysDrawer.searchPlaceholder')"
            :debounce-ms="150"
            data-test="qos-add-keys-search"
            @search="onAddSearch"
          />
        </div>
        <div class="flex items-center gap-2 text-caption text-fg-muted">
          <span class="tabular-nums font-medium text-fg" data-test="qos-add-selected-count">
            {{ t('qos.keysDrawer.selectedCount', { n: selectedAddKeys.length }) }}
          </span>
          <GxButton
            v-if="selectedAddKeys.length > 0"
            size="sm"
            variant="text"
            data-test="qos-add-clear"
            @click="selectedAddKeys = []"
          >
            {{ t('qos.keysDrawer.clearSelected') }}
          </GxButton>
        </div>
      </div>

      <div
        class="overflow-hidden rounded-lg border border-border bg-surface"
        :class="addLoading && addItems.length > 0 && 'opacity-60'"
        :aria-busy="addLoading"
        data-test="qos-add-keys-table"
      >
        <GxDataTable
          :columns="addColumns"
          :data="addItems"
          :loading="addLoading && addItems.length === 0"
          row-key="api_key_id"
          selectable
          v-model:selected-keys="selectedAddKeys"
          :column-settings="false"
          dense
        >
          <template #cell-key="{ row }">
            <div class="min-w-0">
              <span class="block truncate font-medium text-fg">{{ row.key_name }}</span>
              <p class="truncate font-mono text-caption text-fg-muted">{{ row.masked_key }}</p>
            </div>
          </template>
          <template #cell-owner="{ row }">
            <div class="min-w-0">
              <p class="truncate text-fg">{{ ownerTitle(row as QoSBindableKey) }} · {{ row.team_name }}</p>
              <p v-if="row.user_display_name && row.user_display_name !== row.user_email" class="truncate text-caption text-fg-muted">
                {{ row.user_email }}
              </p>
            </div>
          </template>
          <template #empty>
            <TableEmpty
              :error="addError"
              :filtered="!!addAppliedSearch"
              :title="t('qos.keysDrawer.emptyAvailable')"
              @retry="loadAddCandidates"
              @reset="resetAddSearch"
            />
          </template>
        </GxDataTable>
        <GxPagination
          v-if="addTotal > 0"
          :total="addTotal"
          :page="addPage"
          :page-size="addPageSize"
          :show-page-size-selector="false"
          @update:page="(p) => ((addPage = p), loadAddCandidates())"
        />
      </div>
    </div>

    <template #footer>
      <GxButton :disabled="adding" @click="closeAddModal">{{ t('common.cancel') }}</GxButton>
      <GxButton
        variant="primary"
        :loading="adding"
        :disabled="selectedAddKeys.length === 0 || adding"
        data-test="qos-add-keys-confirm"
        @click="confirmAdd"
      >
        {{ selectedAddKeys.length > 0 ? t('qos.keysDrawer.confirmAddCount', { n: selectedAddKeys.length }) : t('qos.keysDrawer.confirmAdd') }}
      </GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { bindQoSQueueKeys, listQoSKeys, setAPIKeyQoS, unbindQoSQueueKey, type QoSBindableKey, type QoSQueue } from '@/api/qos'
import {
  GxAlert,
  GxButton,
  GxConfirmDialog,
  GxDataTable,
  GxDrawer,
  GxInput,
  GxModal,
  GxPagination,
  GxSearchInput,
  GxTag,
  GxToggle,
  GxTooltip,
  useToast,
  type Column
} from '@/components/base'
import { TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'

interface Props {
  show: boolean
  queue: QoSQueue | null
  defaultQueueName?: string
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>()

const { t } = useI18n()
const toast = useToast()

const isDefault = computed(() => Boolean(props.queue?.is_default))
const isDisabled = computed(() => Boolean(props.queue && !props.queue.enabled))
const resolvedDefaultQueueName = computed(() => props.defaultQueueName || t('qos.defaultTag'))

const ownerTitle = (row: QoSBindableKey): string => row.user_display_name || row.user_email

/* ---- Add unbound keys modal ---- */
const addOpen = ref(false)
const addSearch = ref('')
const addAppliedSearch = ref('')
const addItems = ref<QoSBindableKey[]>([])
const addTotal = ref(0)
const addPage = ref(1)
const addPageSize = 8
const addLoading = ref(false)
const addError = ref<string | null>(null)
const selectedAddKeys = ref<Array<string | number>>([])
const adding = ref(false)
let addSeq = 0

/* ---- Bound keys table ---- */
const search = ref('')
const appliedSearch = ref('')
const items = ref<QoSBindableKey[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 10
const loading = ref(false)
const error = ref<string | null>(null)
const askingUnbind = ref<QoSBindableKey | null>(null)
const busyVipIds = reactive(new Set<number>())
const busyUnbindIds = reactive(new Set<number>())
const busyCapIds = reactive(new Set<number>())
const editingCapId = ref<number | null>(null)
const editingCapVal = ref('')
let boundSeq = 0

const columns = computed<Column[]>(() => {
  const cols: Column[] = [
    { key: 'key', label: t('qos.keysDrawer.colKey') },
    { key: 'owner', label: t('qos.keysDrawer.colOwner') },
    { key: 'keyCap', label: t('qos.keysDrawer.colKeyCap'), width: 220 },
    { key: 'vip', label: t('qos.keysDrawer.colVip'), width: 120 }
  ]
  if (!isDefault.value) {
    cols.push({ key: 'actions', label: t('qos.keysDrawer.colActions'), width: 72 })
  }
  return cols
})

function isOverrideAboveUserCap(row: QoSBindableKey): boolean {
  const userMax = props.queue?.per_user_max ?? 0
  if (userMax <= 0) return false
  return row.per_key_max_override != null && (row.per_key_max_override === 0 || row.per_key_max_override > userMax)
}

function startEditKeyCap(row: QoSBindableKey): void {
  editingCapId.value = row.api_key_id
  editingCapVal.value = row.per_key_max_override != null ? String(row.per_key_max_override) : String(props.queue?.per_key_max ?? 0)
}

async function saveKeyCap(row: QoSBindableKey): Promise<void> {
  const raw = editingCapVal.value.trim()
  if (!/^\d+$/.test(raw)) {
    toast.error(t('qos.error.nonNegInt'))
    return
  }
  const n = Number(raw)
  if (busyCapIds.has(row.api_key_id)) return
  busyCapIds.add(row.api_key_id)
  try {
    const updated = await setAPIKeyQoS(row.api_key_id, { per_key_max_override: n })
    row.per_key_max_override = updated.per_key_max_override ?? n
    editingCapId.value = null
    toast.success(t('qos.keysDrawer.keyCapSaved'))
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyCapIds.delete(row.api_key_id)
  }
}

async function clearKeyCap(row: QoSBindableKey): Promise<void> {
  if (busyCapIds.has(row.api_key_id)) return
  busyCapIds.add(row.api_key_id)
  try {
    await setAPIKeyQoS(row.api_key_id, { clear_per_key_max: true })
    row.per_key_max_override = null
    editingCapId.value = null
    toast.success(t('qos.keysDrawer.keyCapCleared'))
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyCapIds.delete(row.api_key_id)
  }
}

async function loadBound(): Promise<void> {
  const q = props.queue
  if (!q) return
  const mine = ++boundSeq
  loading.value = true
  error.value = null
  try {
    const res = await listQoSKeys({
      ...(q.is_default ? { unbound: true } : { queue_id: q.id }),
      search: appliedSearch.value,
      page: page.value,
      page_size: pageSize
    })
    if (mine !== boundSeq) return
    items.value = res.items
    total.value = res.total
  } catch (err) {
    if (mine !== boundSeq) return
    items.value = []
    total.value = 0
    error.value = errorMessage(err)
  } finally {
    if (mine === boundSeq) loading.value = false
  }
}

function onSearch(v: string): void {
  appliedSearch.value = v.trim()
  page.value = 1
  void loadBound()
}

function resetSearch(): void {
  search.value = ''
  onSearch('')
}

watch(
  () => [props.show, props.queue?.id] as const,
  ([open]) => {
    if (!open) {
      addOpen.value = false
      askingUnbind.value = null
      editingCapId.value = null
      return
    }
    search.value = ''
    appliedSearch.value = ''
    page.value = 1
    askingUnbind.value = null
    editingCapId.value = null
    addOpen.value = false
    void loadBound()
  },
  { immediate: true }
)

async function onToggleVip(row: QoSBindableKey, next: boolean): Promise<void> {
  if (isDisabled.value || busyVipIds.has(row.api_key_id)) return
  busyVipIds.add(row.api_key_id)
  try {
    const updated = await setAPIKeyQoS(row.api_key_id, { is_vip: next })
    row.key_is_vip = Boolean(updated.key_is_vip)
    toast.success(t(row.key_is_vip ? 'qos.toast.vipEnabled' : 'qos.toast.vipDisabled'))
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyVipIds.delete(row.api_key_id)
  }
}

async function confirmUnbind(): Promise<void> {
  const q = props.queue
  const target = askingUnbind.value
  askingUnbind.value = null
  if (!q || !target || busyUnbindIds.has(target.api_key_id)) return
  busyUnbindIds.add(target.api_key_id)
  try {
    await unbindQoSQueueKey(q.id, target.api_key_id)
    toast.success(t('qos.toast.keyUnbound'))
    if (items.value.length === 1 && page.value > 1) page.value--
    await loadBound()
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyUnbindIds.delete(target.api_key_id)
  }
}

const addColumns = computed<Column[]>(() => [
  { key: 'key', label: t('qos.keysDrawer.colKey') },
  { key: 'owner', label: t('qos.keysDrawer.colOwner') }
])

async function loadAddCandidates(): Promise<void> {
  if (!addOpen.value) return
  const mine = ++addSeq
  addLoading.value = true
  addError.value = null
  try {
    const res = await listQoSKeys({
      unbound: true,
      search: addAppliedSearch.value,
      page: addPage.value,
      page_size: addPageSize
    })
    if (mine !== addSeq) return
    addItems.value = res.items
    addTotal.value = res.total
  } catch (err) {
    if (mine !== addSeq) return
    addItems.value = []
    addTotal.value = 0
    addError.value = errorMessage(err)
  } finally {
    if (mine === addSeq) addLoading.value = false
  }
}

function openAddModal(): void {
  addSearch.value = ''
  addAppliedSearch.value = ''
  addPage.value = 1
  selectedAddKeys.value = []
  addOpen.value = true
  void loadAddCandidates()
}

function closeAddModal(): void {
  if (adding.value) return
  addOpen.value = false
}

function onAddSearch(v: string): void {
  addAppliedSearch.value = v.trim()
  addPage.value = 1
  void loadAddCandidates()
}

function resetAddSearch(): void {
  addSearch.value = ''
  onAddSearch('')
}

async function confirmAdd(): Promise<void> {
  const q = props.queue
  const ids = selectedAddKeys.value.map(Number).filter((n) => n > 0)
  if (!q || ids.length === 0 || adding.value) return
  adding.value = true
  try {
    await bindQoSQueueKeys(q.id, ids, 'add')
    toast.success(t('qos.toast.keysAdded', { n: ids.length }))
    addOpen.value = false
    page.value = 1
    await loadBound()
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    adding.value = false
  }
}
</script>
