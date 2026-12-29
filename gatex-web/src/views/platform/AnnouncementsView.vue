<template>
  <Page>
    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('platform.users.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('announce.admin.searchHint')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('announce.admin.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('announce.admin.status')" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <template #extra>
        <GxButton variant="primary" data-test="ann-create" @click="openForm(null)">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('announce.admin.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="ann-table">
        <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
          <template #cell-title="{ row }"><span class="font-medium text-fg">{{ row.title }}</span></template>
          <template #cell-status="{ row }"><GxTag :tone="row.status === 'active' ? 'success' : row.status === 'draft' ? 'warning' : 'neutral'" data-test="ann-status">{{ t(`announce.status.${row.status}`) }}</GxTag></template>
          <template #cell-notify="{ row }">{{ t(`announce.notify.${row.notify_mode}`) }}</template>
          <template #cell-window="{ row }"><span class="tabular-nums">{{ windowText(row as Announcement) }}</span></template>
          <template #cell-updated_at="{ row }"><span class="tabular-nums">{{ formatDateTime(row.updated_at) }}</span></template>
          <template #cell-actions="{ row }">
            <RowActions :inline="{ key: 'edit', label: t('announce.admin.edit'), icon: 'pencil' }" :items="menuItems(row as Announcement)" :handler="(k) => onAction(k, row as Announcement)" />
          </template>
          <template #empty>
            <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('announce.admin.empty')" @retry="list.reload" @reset="list.reset()" />
          </template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
    </RowActionsProvider>

    <AnnouncementFormDialog :show="form.open" :target="form.target" @close="form.open = false" @saved="onSaved" />

    <GxDrawer :show="reads.open" :title="t('announce.admin.readsTitle', { title: reads.target?.title ?? '' })" size="lg" @close="reads.open = false">
      <div data-test="ann-reads">
        <!-- Readers are upstream rows, one per team membership: each is shown as the person and team behind it. -->
        <p v-if="reads.unresolved" class="mb-2 text-caption text-fg-muted" data-test="readers-unresolved">{{ t('platform.users.resolveFailed') }}</p>
        <GxDataTable :columns="readColumns" :data="reads.items" :loading="reads.loading" row-key="user_id">
          <template #cell-email="{ row }">
            <div v-if="(row as ReadRow).who" data-test="reader-who">
              <p class="text-fg">{{ resolvedName((row as ReadRow).who!) }}<code class="ml-2 font-mono text-caption text-fg-muted">{{ (row as ReadRow).who!.team.code }}</code></p>
              <p v-if="showEmailUnder((row as ReadRow).who!.person.display_name, (row as ReadRow).who!.person.email)" class="text-caption text-fg-muted">{{ (row as ReadRow).who!.person.email }}</p>
            </div>
            <div v-else class="flex items-center gap-2" data-test="reader-upstream">
              <span class="text-fg">{{ row.email || `#${row.user_id}` }}</span>
              <GxTag tone="neutral">{{ t('usage.upstreamUser') }}</GxTag>
            </div>
          </template>
          <template #cell-eligible="{ row }">{{ row.eligible ? t('announce.admin.eligible') : t('announce.admin.notEligible') }}</template>
          <template #cell-read_at="{ row }">
            <span v-if="row.read_at" class="tabular-nums">{{ formatDateTime(row.read_at) }}</span>
            <span v-else class="text-fg-muted">{{ t('announce.admin.unread') }}</span>
          </template>
          <template #empty><TableEmpty :error="reads.error" :title="t('announce.admin.noReaders')" @retry="loadReads" /></template>
        </GxDataTable>
        <GxPagination v-if="reads.total > 0" :total="reads.total" :page="reads.page" :page-size="reads.pageSize" @update:page="(p) => ((reads.page = p), loadReads())" @update:page-size="(s) => ((reads.pageSize = s), (reads.page = 1), loadReads())" />
      </div>
    </GxDrawer>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { deleteAnnouncement, listAdminAnnouncements, listAnnouncementReadStatus, type Announcement, type AnnouncementReadRow } from '@/api/announcements'
import type { ResolvedNativeUser } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { createNativeResolver, resolvedName } from '@/composables/nativeUsers'
import { GxButton, GxDataTable, GxDrawer, GxInput, GxPagination, GxSelect, GxTag, useToast, type Column } from '@/components/base'
import { formatDateTime, Page, QueryField, QueryFilter, RowActions, RowActionsProvider, showEmailUnder, TableEmpty, type RowMenuItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import AnnouncementFormDialog from './AnnouncementFormDialog.vue'

/** 公告管理 (platform administrator): upstream's announcements, listed, created, edited, deleted, and who has read one. */
const { t } = useI18n()
const toast = useToast()

const STATUSES = ['draft', 'active', 'archived'] as const
type StatusFilter = (typeof STATUSES)[number] | ''

const list = useListPage({
  fields: { search: textField('', { maxLength: 100 }), status: enumField(STATUSES) },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listAdminAnnouncements({ page, page_size: pageSize, search: filters.search.trim(), status: filters.status }, signal)
    return { items: res.items, total: res.total }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)
const statusOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...STATUSES.map((s) => ({ value: s, label: t(`announce.status.${s}`) }))])

const columns = computed<Column[]>(() => [
  { key: 'title', label: t('announce.admin.titleField') },
  { key: 'status', label: t('announce.admin.status') },
  { key: 'notify', label: t('announce.admin.notify') },
  { key: 'window', label: t('announce.admin.window') },
  { key: 'updated_at', label: t('announce.admin.updatedAt') },
  { key: 'actions', label: t('usage.col.actions'), width: 80 }
])
/** `立即 至 长期`, or the bounds that are set. */
const windowText = (a: Announcement): string => `${a.starts_at ? formatDateTime(a.starts_at) : t('announce.admin.fromNow')} ${t('announce.admin.to')} ${a.ends_at ? formatDateTime(a.ends_at) : t('announce.admin.forever')}`

const menuItems = (a: Announcement): RowMenuItem[] => [
  { key: 'reads', label: t('announce.admin.reads'), icon: 'eye' },
  { key: 'delete', label: t('announce.admin.delete'), icon: 'trash', danger: true, confirm: { title: t('announce.admin.delete'), message: t('announce.admin.deleteMessage', { title: a.title }) } }
]

const form = reactive<{ open: boolean; target: Announcement | null }>({ open: false, target: null })
function openForm(target: Announcement | null): void {
  form.target = target
  form.open = true
}
function onSaved(): void {
  form.open = false
  void list.reload()
}

async function onAction(key: string, a: Announcement): Promise<void> {
  if (key === 'edit') return openForm(a)
  if (key === 'reads') return openReads(a)
  if (key !== 'delete') return
  try {
    await deleteAnnouncement(a.id)
    toast.success(t('announce.admin.deleted'))
  } catch (e) {
    toast.error(errorMessage(e))
  }
  await list.reload()
}

/* ---- who has read it ---- */
/** A reader with the person and team behind the upstream user (null: GateX does not know that user). */
type ReadRow = AnnouncementReadRow & { who: ResolvedNativeUser | null }
const resolver = createNativeResolver()
const reads = reactive<{ open: boolean; target: Announcement | null; items: ReadRow[]; total: number; page: number; pageSize: number; loading: boolean; error: string; unresolved: boolean }>({
  unresolved: false,
  open: false,
  target: null,
  items: [],
  total: 0,
  page: 1,
  pageSize: 20,
  loading: false,
  error: ''
})
let readsController: AbortController | null = null
async function loadReads(): Promise<void> {
  if (!reads.target) return
  readsController?.abort()
  const mine = (readsController = new AbortController())
  reads.loading = true
  reads.error = ''
  try {
    const res = await listAnnouncementReadStatus(reads.target.id, { page: reads.page, page_size: reads.pageSize }, mine.signal)
    if (mine.signal.aborted) return
    // One resolve request for the page's readers; if it fails the upstream addresses are shown.
    let people = new Map<number, ResolvedNativeUser | null>()
    let failed = false
    try {
      people = await resolver.resolve(res.items.map((r) => r.user_id), mine.signal)
    } catch {
      failed = res.items.length > 0 // shown with the upstream addresses, and said
    }
    if (!mine.signal.aborted) reads.unresolved = failed
    if (mine.signal.aborted) return
    reads.items = res.items.map((r) => ({ ...r, who: people.get(r.user_id) ?? null }))
    reads.total = res.total
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    reads.items = []
    reads.total = 0
    reads.error = errorMessage(e)
  }
  if (!mine.signal.aborted) reads.loading = false
}
function openReads(a: Announcement): void {
  Object.assign(reads, { open: true, target: a, items: [], total: 0, page: 1, unresolved: false })
  void loadReads()
}
onBeforeUnmount(() => readsController?.abort())
const readColumns = computed<Column[]>(() => [
  { key: 'email', label: t('usage.col.user') },
  { key: 'eligible', label: t('announce.admin.audience') },
  { key: 'read_at', label: t('announce.admin.readAt') }
])
</script>
