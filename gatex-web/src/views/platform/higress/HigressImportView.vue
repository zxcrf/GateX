<template>
  <Page>
    <GxAlert v-if="!view && loadError" type="warning" data-test="hg-load-error">
      <span>{{ t('higress.conn.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!view" height="240px" />
    <template v-else>
      <HigressConnectionCard :config="view.config" @saved="onConfigSaved" />

      <!-- Where the migration stands, and the two actions that move it. -->
      <section class="gx-card flex flex-wrap items-center gap-x-6 gap-y-3 p-4" data-test="hg-summary">
        <div v-for="s in HIGRESS_STATUSES" :key="s" :data-test="`hg-count-${s}`">
          <p class="text-caption text-fg-muted">{{ t(`higress.status.${s}`) }}</p>
          <p class="text-title tabular-nums" :class="countTone(s)">{{ formatNumber(view.summary.by_status[s] ?? 0) }}</p>
        </div>
        <span class="text-caption text-fg-muted" data-test="hg-last-extract">{{ view.summary.last_extract_at ? t('higress.summary.lastExtract', { time: formatDateTime(view.summary.last_extract_at) }) : t('higress.summary.never') }}</span>
        <div class="ml-auto flex flex-wrap items-center gap-2">
          <span v-if="!view.config.configured" class="text-caption text-fg-muted" data-test="hg-not-configured">{{ t('higress.summary.notConfigured') }}</span>
          <GxButton v-if="failedCount > 0" :loading="retrying" :disabled="busy" data-test="hg-retry" @click="retryAll">{{ t('higress.summary.retry') }}</GxButton>
          <GxButton :loading="extracting" :disabled="busy || !view.config.configured" data-test="hg-extract" @click="extract">{{ t('higress.summary.extract') }}</GxButton>
          <!-- Thousands of keys take minutes: the sync can be stopped between two rounds and picked up again later. -->
          <GxButton v-if="syncing" :disabled="stopRequested" data-test="hg-stop" @click="stopRequested = true">{{ t(stopRequested ? 'higress.summary.stopping' : 'higress.summary.stop') }}</GxButton>
          <GxButton variant="primary" :loading="syncing" :disabled="busy || readyCount === 0" data-test="hg-sync" @click="askSync = true">
            {{ syncing ? t('higress.summary.syncing', { n: formatNumber(syncLeft) }) : t('higress.summary.sync') }}
          </GxButton>
        </div>
      </section>

      <!-- The states are the work queue: one press each, on their own line above the search. -->
      <Segmented :model-value="list.filters.status" :options="statusOptions" :label="t('higress.list.state')" size="md" data-test="hg-status-filter" @update:model-value="(v) => list.apply({ status: v })" />

      <QueryFilter @search="list.search" @reset="list.reset(['status'])">
        <QueryField :label="t('higress.list.issueFilter')">
          <template #default="{ id }">
            <GxSelect :id="id" :aria-label="t('higress.list.issueFilter')" :model-value="list.filters.issue" :options="issueOptions" :searchable="false" @update:model-value="(v) => list.apply({ issue: v as HigressIssue | '' })" />
          </template>
        </QueryField>
        <QueryField :label="t('platform.users.keyword')">
          <template #default="{ id }">
            <GxInput :id="id" v-model="list.filters.q" :placeholder="t('higress.list.search')" autocomplete="off">
              <template #prefix><GxIcon name="magnifier" /></template>
            </GxInput>
          </template>
        </QueryField>
        <!-- With an issue picked, every key waiting with it can be decided at once. -->
        <template v-if="bulkIssue && bulkCount > 0" #extra>
          <GxButton :disabled="busy" data-test="hg-bulk-skip" @click="bulk.ask = 'skip'">{{ t('higress.bulk.skip', { n: formatNumber(bulkCount) }) }}</GxButton>
          <GxButton v-if="HIGRESS_BULK_ACCEPTABLE.includes(bulkIssue)" variant="primary" :disabled="busy" data-test="hg-bulk-migrate" @click="bulk.ask = 'ready'">{{ t('higress.bulk.migrate', { n: formatNumber(bulkCount) }) }}</GxButton>
        </template>
      </QueryFilter>

      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="hg-table">
        <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
          <template #cell-key="{ row }">
            <p class="font-medium text-fg">{{ row.key_name || '—' }}</p>
            <code class="font-mono text-caption text-fg-muted">{{ row.key_masked }}</code>
          </template>
          <template #cell-owner="{ row }">
            <template v-if="row.email">
              <p class="text-fg">{{ row.display_name || row.email }}</p>
              <p class="text-caption text-fg-muted">{{ row.email }}</p>
            </template>
            <span v-else class="text-fg-muted">{{ t('higress.list.noOwner') }}</span>
          </template>
          <template #cell-models="{ row }">
            <span class="flex flex-wrap gap-1">
              <GxTag v-for="m in (row as HigressKey).models.slice(0, 3)" :key="m" tone="neutral">{{ m }}</GxTag>
              <span v-if="(row as HigressKey).models.length > 3" class="text-caption text-fg-muted">+{{ (row as HigressKey).models.length - 3 }}</span>
            </span>
          </template>
          <template #cell-status="{ row }">
            <div class="space-y-1" :data-test="`hg-row-${row.id}`">
              <span class="flex flex-wrap items-center gap-1">
                <GxTag :tone="STATUS_TONE[(row as HigressKey).status]" data-test="hg-row-status">{{ t(`higress.status.${row.status}`) }}</GxTag>
                <!-- Once carried over, what was wrong with it is settled. -->
                <template v-if="row.status !== 'done'">
                  <!-- A hint (模型范围不一致) holds nothing back: neutral, not a warning. -->
                  <GxTag v-for="i in (row as HigressKey).issues" :key="i" :tone="HIGRESS_INFORMATIONAL.includes(i) ? 'neutral' : 'warning'" data-test="hg-row-issue">{{ t(`higress.issue.${i}`) }}</GxTag>
                </template>
              </span>
              <!-- A failure says what happened and what to do, where it is seen. -->
              <template v-if="row.status === 'failed' && row.error">
                <p class="break-all text-caption text-danger-600" data-test="hg-row-error">{{ row.error }}</p>
                <p class="text-caption text-fg-muted" data-test="hg-row-fix">{{ t(`higress.failure.${failureKind(row.error)}`) }}</p>
              </template>
              <template v-else-if="row.warning">
                <p v-for="w in warningParts(row.warning)" :key="w.raw" class="text-caption text-fg-muted" data-test="hg-row-warning">{{ w.key ? t(`higress.list.${w.key}`, { models: w.models }) : w.raw }}</p>
              </template>
            </div>
          </template>
          <template #cell-source="{ row }">
            <p class="text-fg">{{ row.user_name || '—' }}<span v-if="row.phone_number" class="ml-2 tabular-nums text-fg-muted">{{ row.phone_number }}</span></p>
            <p class="break-all text-caption text-fg-muted">{{ t('higress.list.consumer', { name: row.consumer_name || '—' }) }}</p>
          </template>
          <template #cell-actions="{ row }">
            <GxButton size="sm" variant="link" :data-test="`hg-open-${row.id}`" @click="open(row as HigressKey)">{{ t(row.status === 'done' ? 'higress.list.view' : 'higress.list.resolve') }}</GxButton>
          </template>
          <template #empty>
            <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('higress.list.empty')" @retry="list.reload" @reset="list.reset()" />
          </template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
    </template>

    <HigressResolveDrawer :show="drawer.open" :target="drawer.target" @close="drawer.open = false" @saved="onResolved" />

    <GxConfirmDialog
      :show="askSync"
      :title="t('higress.summary.confirmSyncTitle')"
      :message="t('higress.summary.confirmSyncMessage', { n: formatNumber(readyCount) })"
      :confirm-text="t('higress.summary.confirmSync')"
      @confirm="sync"
      @cancel="askSync = false"
    />

    <GxConfirmDialog
      :show="bulk.ask !== ''"
      :title="t(bulk.ask === 'ready' ? 'higress.bulk.confirmMigrateTitle' : 'higress.bulk.confirmSkipTitle', { issue: bulkIssueLabel })"
      :message="t(bulk.ask === 'ready' ? 'higress.bulk.confirmMigrateMessage' : 'higress.bulk.confirmSkipMessage', { issue: bulkIssueLabel, n: formatNumber(bulkCount) })"
      :confirm-text="t('higress.bulk.confirm')"
      @confirm="runBulk"
      @cancel="bulk.ask = ''"
    />

    <!-- The temporary passwords exist only in the sync answers: shown once, kept by the administrator. -->
    <GxModal :show="passwords.length > 0" :title="t('higress.passwords.title')" size="lg" :close-on-escape="false" :show-close-button="false" @close="askClose = true">
      <div class="space-y-3" data-test="hg-passwords">
        <GxAlert type="warning">{{ t('higress.passwords.notice') }}</GxAlert>
        <p v-if="passwords.length > shownPasswords.length" class="text-body text-fg" data-test="hg-passwords-more">{{ t('higress.passwords.more', { n: formatNumber(passwords.length), shown: shownPasswords.length }) }}</p>
        <div class="max-h-80 overflow-auto rounded-lg border border-border">
          <GxDataTable :columns="passwordColumns" :data="shownPasswords" row-key="email">
            <template #cell-temp_password="{ row }"><code class="font-mono" data-test="hg-password">{{ row.temp_password }}</code></template>
          </GxDataTable>
        </div>
      </div>
      <template #footer>
        <CopyButton :value="passwordsCsv" :label="t('higress.passwords.copyAll')" data-test="hg-passwords-copy" />
        <GxButton data-test="hg-passwords-download" @click="downloadPasswords">{{ t('higress.passwords.download') }}</GxButton>
        <GxButton variant="primary" data-test="hg-passwords-close" @click="askClose = true">{{ t('higress.passwords.close') }}</GxButton>
      </template>
    </GxModal>
    <GxConfirmDialog
      :show="askClose"
      :title="t('higress.passwords.confirmCloseTitle')"
      :message="t('higress.passwords.confirmCloseMessage', { n: passwords.length })"
      :confirm-text="t('higress.passwords.confirmClose')"
      @confirm="closePasswords"
      @cancel="askClose = false"
    />
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import {
  extractHigress,
  getHigressImport,
  HIGRESS_BULK_ACCEPTABLE,
  HIGRESS_INFORMATIONAL,
  HIGRESS_ISSUES,
  HIGRESS_STATUSES,
  listHigressKeys,
  resolveHigressBulk,
  retryHigressFailed,
  syncHigress,
  type HigressConfig,
  type HigressIssue,
  type HigressKey,
  type HigressKeyStatus,
  type HigressNewPassword,
  type HigressView
} from '@/api/higressImport'
import { GxAlert, GxButton, GxConfirmDialog, GxDataTable, GxInput, GxModal, GxPagination, GxSelect, GxSkeleton, GxTag, useToast, type Column } from '@/components/base'
import { CopyButton, formatDateTime, formatNumber, Page, QueryField, QueryFilter, Segmented, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { failureKind, warningParts } from './failure'
import HigressConnectionCard from './HigressConnectionCard.vue'
import HigressResolveDrawer from './HigressResolveDrawer.vue'

/**
 * Higress 迁移 (platform administrator). Top to bottom, the order of the work: where the data comes from and where
 * it goes; how many keys are in each state with 抽取 (read Higress again) and 同步 (carry the ready keys over); the
 * staged keys, each with its state, what is wrong with it and what to do. 同步 runs round after round until no
 * key is ready; the temporary passwords of the people it created are collected and shown once at the end.
 */
const { t } = useI18n()
const toast = useToast()

const view = ref<HigressView | null>(null)
const loadError = ref('')
async function load(): Promise<void> {
  loadError.value = ''
  try {
    view.value = await getHigressImport()
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
/** The counts follow every action; a failure keeps what is shown. */
async function refreshSummary(): Promise<void> {
  try {
    const v = await getHigressImport()
    if (view.value) view.value = { ...view.value, summary: v.summary }
  } catch {
    // the list still shows the truth
  }
}
onMounted(load)

function onConfigSaved(config: HigressConfig): void {
  if (view.value) view.value = { ...view.value, config }
}

const list = useListPage({
  fields: { status: enumField(HIGRESS_STATUSES), issue: enumField(HIGRESS_ISSUES), q: textField('', { maxLength: 100 }) },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listHigressKeys({ page, page_size: pageSize, status: filters.status, issue: filters.issue, q: filters.q.trim() }, signal)
    return { items: res.items, total: res.total }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const count = (s: HigressKeyStatus): number => view.value?.summary.by_status[s] ?? 0
const readyCount = computed(() => count('ready'))
const failedCount = computed(() => count('failed'))
const statusOptions = computed(() => [
  { value: '' as HigressKeyStatus | '', label: t('higress.list.all'), count: view.value?.summary.total || undefined },
  ...HIGRESS_STATUSES.map((s) => ({ value: s as HigressKeyStatus | '', label: t(`higress.status.${s}`), count: count(s) || undefined }))
])
const issueOptions = computed(() => [{ value: '', label: t('higress.list.all') }, ...HIGRESS_ISSUES.map((i) => ({ value: i, label: t(`higress.issue.${i}`) }))])

const STATUS_TONE: Record<HigressKeyStatus, 'warning' | 'brand' | 'danger' | 'success' | 'neutral'> = { hold: 'warning', ready: 'brand', failed: 'danger', done: 'success', skip: 'neutral' }
const countTone = (s: HigressKeyStatus): string => (count(s) === 0 ? 'text-fg-muted' : s === 'failed' ? 'text-danger-600' : s === 'hold' ? 'text-warning-600' : s === 'done' ? 'text-success-600' : 'text-fg')

const columns = computed<Column[]>(() => [
  { key: 'key', label: t('higress.list.key') },
  { key: 'owner', label: t('higress.list.owner') },
  { key: 'models', label: t('higress.list.models') },
  { key: 'status', label: t('higress.list.state') },
  { key: 'source', label: t('higress.list.source') },
  { key: 'actions', label: t('higress.list.actions') }
])

const extracting = ref(false)
const syncing = ref(false)
const retrying = ref(false)
const syncLeft = ref(0)
const busy = computed(() => extracting.value || syncing.value || retrying.value || bulk.running)
const askSync = ref(false)

async function refreshAll(): Promise<void> {
  await Promise.all([refreshSummary(), list.reload()])
}

async function extract(): Promise<void> {
  if (busy.value) return
  extracting.value = true
  try {
    const r = await extractHigress()
    toast.success(t('higress.summary.extractDone', { rows: formatNumber(r.rows), keys: formatNumber(r.keys), new: formatNumber(r.new), refreshed: formatNumber(r.refreshed), kept: formatNumber(r.kept) }))
  } catch (e) {
    toast.error(t('higress.summary.extractFailed', { message: errorMessage(e) }))
  } finally {
    extracting.value = false
    await refreshAll()
  }
}

async function retryAll(): Promise<void> {
  if (busy.value) return
  retrying.value = true
  try {
    const r = await retryHigressFailed()
    toast.success(t('higress.summary.retried', { n: formatNumber(r.retried) }))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    retrying.value = false
    await refreshAll()
  }
}

/** The passwords of every round of the running sync; emptied when the administrator confirms they are kept. */
const passwords = ref<HigressNewPassword[]>([])
const askClose = ref(false)
/** A sync is bounded even if the server kept answering "more": 20 people a round. */
const MAX_ROUNDS = 5000
/** The dialog lists this many; the CSV holds all of them. */
const PASSWORDS_SHOWN = 200
const shownPasswords = computed(() => passwords.value.slice(0, PASSWORDS_SHOWN))
/** Set by 停止: the loop ends after the round that is running. */
const stopRequested = ref(false)

/* ---- one decision for every key waiting with the picked issue ---- */
const bulkIssue = computed<HigressIssue | ''>(() => list.applied.value.issue)
const bulkCount = computed(() => (bulkIssue.value ? view.value?.summary.by_issue[bulkIssue.value] ?? 0 : 0))
const bulkIssueLabel = computed(() => (bulkIssue.value ? t(`higress.issue.${bulkIssue.value}`) : ''))
const bulk = reactive<{ ask: '' | 'ready' | 'skip'; running: boolean }>({ ask: '', running: false })
async function runBulk(): Promise<void> {
  const status = bulk.ask
  bulk.ask = ''
  if (!status || !bulkIssue.value || busy.value) return
  bulk.running = true
  try {
    const r = await resolveHigressBulk({ issue: bulkIssue.value, status, decision: t(status === 'ready' ? 'higress.drawer.migrate' : 'higress.drawer.skip') })
    if (r.updated > 0) toast.success(t('higress.bulk.done', { n: formatNumber(r.updated) }))
    else toast.info(t('higress.bulk.none'))
  } catch (e) {
    toast.error(t('higress.bulk.failed', { message: errorMessage(e) }))
  } finally {
    bulk.running = false
    await refreshAll()
  }
}

/** Leaving while a sync runs, or before the passwords are kept, loses the passwords: the browser asks first. */
function guardLeave(e: BeforeUnloadEvent): void {
  if (!syncing.value && passwords.value.length === 0) return
  e.preventDefault()
  e.returnValue = t('higress.summary.leaveWarning')
}
onMounted(() => window.addEventListener('beforeunload', guardLeave))
onBeforeUnmount(() => window.removeEventListener('beforeunload', guardLeave))

async function sync(): Promise<void> {
  askSync.value = false
  if (busy.value) return
  syncing.value = true
  stopRequested.value = false
  syncLeft.value = readyCount.value
  const total = { members: 0, keys: 0, existing: 0, failed: 0 }
  const collected: HigressNewPassword[] = []
  try {
    for (let round = 0; round < MAX_ROUNDS; round++) {
      const r = await syncHigress()
      total.members += r.members_created
      total.keys += r.keys_created
      total.existing += r.keys_existing
      total.failed += r.keys_failed
      collected.push(...r.passwords)
      syncLeft.value = r.remaining
      if (r.remaining === 0 || r.people === 0 || stopRequested.value) break
    }
    const did = total.keys + total.existing + total.failed
    const figures = { members: formatNumber(total.members), keys: formatNumber(total.keys), existing: formatNumber(total.existing), failed: formatNumber(total.failed) }
    if (stopRequested.value && syncLeft.value > 0) toast.warning(t('higress.summary.syncStopped', { ...figures, left: formatNumber(syncLeft.value) }))
    else if (did === 0) toast.info(t('higress.summary.syncNothing'))
    else {
      const text = t('higress.summary.syncDone', figures)
      if (total.failed > 0) toast.warning(text)
      else toast.success(text)
    }
  } catch (e) {
    toast.error(t('higress.summary.syncFailed', { message: errorMessage(e) }))
  } finally {
    // Whatever stopped the loop, the passwords already answered must reach the administrator.
    if (collected.length > 0) passwords.value = [...passwords.value, ...collected]
    syncing.value = false
    await refreshAll()
  }
}

const passwordColumns = computed<Column[]>(() => [
  { key: 'email', label: t('higress.passwords.email') },
  { key: 'display_name', label: t('higress.passwords.name') },
  { key: 'temp_password', label: t('higress.passwords.password') }
])
const csvCell = (v: string): string => (/[",\n]/.test(v) ? `"${v.replace(/"/g, '""')}"` : v)
const passwordsCsv = computed(() => [['email', 'display_name', 'temp_password'], ...passwords.value.map((p) => [p.email, p.display_name, p.temp_password])].map((r) => r.map(csvCell).join(',')).join('\n'))
function downloadPasswords(): void {
  const url = URL.createObjectURL(new Blob(['﻿' + passwordsCsv.value], { type: 'text/csv;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = 'higress-temp-passwords.csv'
  a.click()
  URL.revokeObjectURL(url)
}
function closePasswords(): void {
  askClose.value = false
  passwords.value = []
}

const drawer = reactive<{ open: boolean; target: HigressKey | null }>({ open: false, target: null })
function open(row: HigressKey): void {
  drawer.target = row
  drawer.open = true
}
async function onResolved(): Promise<void> {
  drawer.open = false
  await refreshAll()
}
</script>
