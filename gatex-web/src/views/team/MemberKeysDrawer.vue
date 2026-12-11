<template>
  <GxDrawer :show="show" :title="t('team.keys.title', { name: label })" :width="920" @close="emit('close')">
    <div class="space-y-3">
      <!-- The platform administrator manages a member's keys here (create, edit, delete); everybody else only looks. -->
      <div v-if="manage" class="flex justify-end">
        <GxButton variant="primary" :loading="editor.busy.value" data-test="member-key-create" @click="createKey">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('keys.create') }}
        </GxButton>
      </div>
      <GxDataTable :columns="columns" :data="rows" :loading="loading && rows.length === 0" row-key="id">
        <template #cell-masked_key="{ row }"><code class="font-mono text-body">{{ row.masked_key }}</code></template>
        <template #cell-status="{ row }"><GxStatusBadge :status="row.status === 'active' ? 'active' : row.status === 'inactive' ? 'inactive' : 'warning'" :label="t(`keys.status.${row.status}`)" /></template>
        <template #cell-ip="{ row }">
          <span v-if="(row.ip_whitelist?.length ?? 0) > 0 || (row.ip_blacklist?.length ?? 0) > 0" class="tabular-nums" :title="ipTitle(row as MemberKey)" data-test="key-ip">{{ ipSummary(row as MemberKey) }}</span>
          <span v-else class="text-fg-muted">{{ t('adminKeys.ipNone') }}</span>
        </template>
        <template #cell-models="{ row }">
          <span :class="modelsOf(row as MemberKey).scoped ? 'text-fg' : 'text-fg-muted'" :title="modelsOf(row as MemberKey).title" data-test="key-models-cell">{{ modelsOf(row as MemberKey).text }}</span>
        </template>
        <template #cell-usage="{ row }"><span class="tabular-nums">{{ row.quota > 0 ? formatMoney(row.quota_used) : t('keys.notCounted') }} / {{ row.quota > 0 ? formatMoney(row.quota) : t('keys.unlimited') }}</span></template>
        <template #cell-last_used_at="{ row }">{{ row.last_used_at ? formatDateTime(row.last_used_at) : t('keys.neverUsed') }}</template>
        <template #cell-expires_at="{ row }">{{ row.expires_at ? formatDay(row.expires_at) : t('keys.neverExpires') }}</template>
        <template #cell-actions="{ row }">
          <div class="flex items-center gap-1">
            <GxButton variant="text" size="sm" :aria-label="t('keys.action.edit')" :title="t('keys.action.edit')" data-test="member-key-edit" @click="editKey(row as MemberKey)">
              <template #icon><GxIcon name="edit" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :aria-label="t('keys.action.delete')" :title="t('keys.action.delete')" data-test="member-key-delete" @click="editor.askDelete(row as MemberKey, label)">
              <template #icon><GxIcon name="trash" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="error" :title="t('team.keys.empty')" @retry="load" />
        </template>
      </GxDataTable>
      <GxPagination v-if="total > 0" :total="total" :page="page" :page-size="pageSize" :show-page-size-selector="false" @update:page="(p) => ((page = p), load())" />
    </div>
  </GxDrawer>

  <template v-if="manage">
    <KeyFormDrawer
      admin
      :show="editor.form.open"
      :editing="editor.form.editing"
      :groups="editor.form.groups"
      :member-id="editor.form.memberId"
      :model-options="editor.form.models"
      @close="editor.form.open = false"
      @admin-saved="editor.onSaved"
    />
    <OneTimeSecretDialog
      :show="!!editor.secret.value"
      :title="t('keys.created.title')"
      :warning="t('adminKeys.createdWarning')"
      :value="editor.secret.value?.value ?? ''"
      :copy-label="t('keys.created.copy')"
      :items="editor.secret.value?.items"
      @done="editor.secret.value = null"
    />
    <GxConfirmDialog
      :show="!!editor.removing.value"
      danger
      :title="t('keys.deleteTitle')"
      :message="editor.removing.value ? t('adminKeys.deleteMessage', { name: editor.removing.value.name, member: editor.removing.value.member }) : ''"
      :confirm-text="t('keys.action.delete')"
      :cancel-text="t('common.cancel')"
      @confirm="editor.confirmDelete"
      @cancel="editor.removing.value = null"
    />
  </template>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { memberKeys } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { MemberKey } from '@/api/types'
import { GxButton, GxConfirmDialog, GxDataTable, GxDrawer, GxPagination, GxStatusBadge, type Column } from '@/components/base'
import { formatDateTime, formatDay, formatMoney, OneTimeSecretDialog, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'
import { useAdminKeyEditor } from '@/views/keys/adminKeyEditor'
import KeyFormDrawer from '@/views/keys/KeyFormDrawer.vue'
import { keyModelsLabel } from '@/views/keys/keyModels'

/**
 * A member's keys (values masked by the server), each with the models it is limited to. The platform administrator
 * also creates keys for the member (a generated value is shown once), edits them (name, billing, quota, expiry, IP
 * whitelist / blacklist, rate limits, model scope) and deletes them; `teamId` is the member's team, whose group
 * grants the key form offers.
 */
const props = defineProps<{ show: boolean; memberId: number | null; label: string; teamId?: number | null }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const session = useSessionStore()

const rows = ref<MemberKey[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const error = ref<string | null>(null)
let seq = 0

const manage = computed(() => session.isPlatformAdmin && !!props.teamId)
const editor = useAdminKeyEditor(() => load())

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('keys.col.name') },
  { key: 'masked_key', label: t('keys.col.key') },
  { key: 'status', label: t('keys.col.status') },
  { key: 'ip', label: t('adminKeys.col.ip') },
  { key: 'models', label: t('adminKeys.models.label') },
  { key: 'usage', label: t('keys.col.usage') },
  { key: 'last_used_at', label: t('keys.col.lastUsedAt') },
  { key: 'expires_at', label: t('keys.col.expiresAt') },
  ...(manage.value ? [{ key: 'actions', label: t('keys.col.actions') }] : [])
])

/** 白名单 N 条 · 黑名单 M 条; the entries themselves in the tooltip. */
function ipSummary(k: MemberKey): string {
  const parts: string[] = []
  if (k.ip_whitelist?.length) parts.push(t('adminKeys.ipWhite', { n: k.ip_whitelist.length }))
  if (k.ip_blacklist?.length) parts.push(t('adminKeys.ipBlack', { n: k.ip_blacklist.length }))
  return parts.join(' · ')
}
function ipTitle(k: MemberKey): string {
  const parts: string[] = []
  if (k.ip_whitelist?.length) parts.push(`${t('keys.form.ipWhitelist')}：${k.ip_whitelist.join(', ')}`)
  if (k.ip_blacklist?.length) parts.push(`${t('keys.form.ipBlacklist')}：${k.ip_blacklist.join(', ')}`)
  return parts.join('\n')
}

const modelsOf = (k: MemberKey) => keyModelsLabel(k.models, t)

function createKey(): void {
  if (props.memberId !== null && props.teamId) void editor.openCreate(props.memberId, props.teamId)
}
function editKey(k: MemberKey): void {
  if (props.memberId !== null && props.teamId) void editor.openEdit(k, props.teamId, props.memberId)
}

async function load() {
  if (props.memberId === null) return
  const id = ++seq
  loading.value = true
  error.value = null
  try {
    const res = await memberKeys(props.memberId, { page: page.value, page_size: pageSize })
    if (id !== seq) return
    rows.value = res.items
    total.value = res.total
  } catch (e) {
    if (id !== seq) return
    rows.value = []
    total.value = 0
    error.value = errorMessage(e)
  } finally {
    if (id === seq) loading.value = false
  }
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    rows.value = []
    total.value = 0
    page.value = 1
    void load()
  },
  { immediate: true }
)
</script>
