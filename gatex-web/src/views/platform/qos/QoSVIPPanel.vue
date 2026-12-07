<template>
  <div class="space-y-6">
    <!-- Section 1: Natural-person VIP Users -->
    <section class="space-y-3" data-test="vip-users-section">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 class="text-body font-medium text-fg">{{ t('qos.vip.usersTitle') }}</h3>
          <p class="text-caption text-fg-muted">{{ t('qos.vip.usersHint') }}</p>
        </div>
        <div class="flex items-center gap-2">
          <div class="w-64">
            <GxSelect
              v-model="selectedUserId"
              :options="userCandidates"
              :placeholder="t('qos.vip.addUserPlaceholder')"
              searchable
              clearable
              data-test="vip-user-select"
            />
          </div>
          <GxButton
            variant="primary"
            :disabled="!selectedUserId"
            :loading="busyUserGrant"
            data-test="vip-grant-user"
            @click="grantUserVIP"
          >
            {{ t('qos.vip.grantUser') }}
          </GxButton>
        </div>
      </div>

      <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="vip-users-table">
        <GxDataTable :columns="userColumns" :data="vips?.users ?? []" :loading="loading && !vips" row-key="user_id">
          <template #cell-user="{ row }">
            <div class="flex items-center gap-2">
              <span class="font-medium text-fg">{{ row.display_name || row.email }}</span>
              <GxTag tone="brand"><GxIcon name="anCrown" size="12px" /> {{ t('platform.users.vipTag') }}</GxTag>
            </div>
            <span class="block text-caption text-fg-muted">{{ row.email }}</span>
          </template>
          <template #cell-teams="{ row }">
            <div v-if="(row.teams as string[])?.length" class="flex flex-wrap gap-1">
              <GxTag v-for="team in (row.teams as string[])" :key="team" tone="neutral">{{ team }}</GxTag>
            </div>
            <span v-else class="text-caption text-fg-muted">—</span>
          </template>
          <template #cell-granted_at="{ row }">
            <span class="tabular-nums text-fg-muted">{{ row.vip_granted_at ? formatDateTime(row.vip_granted_at) : '—' }}</span>
          </template>
          <template #cell-actions="{ row }">
            <GxButton
              size="sm"
              :loading="busyUserIds.has(row.user_id)"
              data-test="vip-revoke-user"
              @click="revokeUserVIP(row as QoSVIPUser)"
            >
              {{ t('qos.vip.revoke') }}
            </GxButton>
          </template>
          <template #empty>
            <TableEmpty :error="error" :title="t('qos.vip.emptyUsers')" @retry="reloadAll" />
          </template>
        </GxDataTable>
      </div>
    </section>

    <!-- Section 2: Per-key VIP API Keys -->
    <section class="space-y-3" data-test="vip-keys-section">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 class="text-body font-medium text-fg">{{ t('qos.vip.keysTitle') }}</h3>
          <p class="text-caption text-fg-muted">{{ t('qos.vip.keysHint') }}</p>
        </div>
        <div class="flex items-center gap-2">
          <div class="w-72">
            <GxSelect
              v-model="selectedKeyId"
              :options="keyCandidates"
              :placeholder="t('qos.vip.addKeyPlaceholder')"
              searchable
              clearable
              data-test="vip-key-select"
            />
          </div>
          <GxButton
            variant="primary"
            :disabled="!selectedKeyId"
            :loading="busyKeyGrant"
            data-test="vip-grant-key"
            @click="grantKeyVIP"
          >
            {{ t('qos.vip.grantKey') }}
          </GxButton>
        </div>
      </div>

      <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="vip-keys-table">
        <GxDataTable :columns="keyColumns" :data="vips?.keys ?? []" :loading="loading && !vips" row-key="api_key_id">
          <template #cell-key="{ row }">
            <div class="flex items-center gap-2">
              <span class="font-medium text-fg">{{ row.key_name }}</span>
              <GxTag tone="brand"><GxIcon name="anCrown" size="12px" /> {{ t('platform.users.vipTag') }}</GxTag>
            </div>
            <span class="block font-mono text-caption text-fg-muted">{{ row.masked_key }} · {{ row.user_email }}</span>
          </template>
          <template #cell-team="{ row }">
            <span class="text-fg">{{ row.team_name }}</span>
          </template>
          <template #cell-queue="{ row }">
            <GxTag tone="neutral">{{ row.queue_name || 'default' }}</GxTag>
          </template>
          <template #cell-granted_at="{ row }">
            <span class="tabular-nums text-fg-muted">{{ row.vip_granted_at ? formatDateTime(row.vip_granted_at) : '—' }}</span>
          </template>
          <template #cell-actions="{ row }">
            <GxButton
              size="sm"
              :loading="busyKeyIds.has(row.api_key_id)"
              data-test="vip-revoke-key"
              @click="revokeKeyVIP(row as QoSVIPKey)"
            >
              {{ t('qos.vip.revoke') }}
            </GxButton>
          </template>
          <template #empty>
            <TableEmpty :error="error" :title="t('qos.vip.emptyKeys')" @retry="reloadAll" />
          </template>
        </GxDataTable>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { listUsers, setUserVIP } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { listQoSKeys, setAPIKeyQoS, type QoSBindableKey, type QoSVIPKey, type QoSVIPList, type QoSVIPUser } from '@/api/qos'
import type { PersonListItem } from '@/api/types'
import { GxButton, GxDataTable, GxSelect, GxTag, useToast, type Column } from '@/components/base'
import { formatDateTime, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'

interface Props {
  vips: QoSVIPList | null
  loading: boolean
  error: string | null
}

const props = defineProps<Props>()
const emit = defineEmits<{ (e: 'reload'): void }>()

const { t } = useI18n()
const toast = useToast()

const allUsers = ref<PersonListItem[]>([])
const allKeys = ref<QoSBindableKey[]>([])
const selectedUserId = ref<number | null>(null)
const selectedKeyId = ref<number | null>(null)
const busyUserGrant = ref(false)
const busyKeyGrant = ref(false)
const busyUserIds = reactive(new Set<number>())
const busyKeyIds = reactive(new Set<number>())

const userColumns = computed<Column[]>(() => [
  { key: 'user', label: t('qos.vip.userCol') },
  { key: 'teams', label: t('qos.vip.teamsCol') },
  { key: 'granted_at', label: t('qos.vip.grantedAt') },
  { key: 'actions', label: t('qos.col.actions') }
])

const keyColumns = computed<Column[]>(() => [
  { key: 'key', label: t('qos.vip.keyCol') },
  { key: 'team', label: t('qos.vip.teamCol') },
  { key: 'queue', label: t('qos.vip.queueCol') },
  { key: 'granted_at', label: t('qos.vip.grantedAt') },
  { key: 'actions', label: t('qos.col.actions') }
])

const vipUserIdSet = computed(() => new Set((props.vips?.users ?? []).map((u) => u.user_id)))
const vipKeyIdSet = computed(() => new Set((props.vips?.keys ?? []).map((k) => k.api_key_id)))

const userCandidates = computed(() =>
  allUsers.value
    .filter((u) => !vipUserIdSet.value.has(u.id))
    .map((u) => ({ value: u.id, label: u.display_name ? `${u.display_name} (${u.email})` : u.email }))
)

const keyCandidates = computed(() =>
  allKeys.value
    .filter((k) => !vipKeyIdSet.value.has(k.api_key_id))
    .map((k) => ({ value: k.api_key_id, label: `${k.key_name} (${k.masked_key} · ${k.team_name})` }))
)

async function loadCandidates(): Promise<void> {
  try {
    const [uRes, kRes] = await Promise.all([
      listUsers({ page: 1, page_size: 100 }),
      listQoSKeys({ page: 1, page_size: 100 })
    ])
    allUsers.value = uRes.items
    allKeys.value = kRes.items
  } catch {
    // Non-fatal: VIP tables still render; candidate dropdown stays empty until retry.
  }
}

onMounted(loadCandidates)

function reloadAll(): void {
  emit('reload')
  void loadCandidates()
}

async function grantUserVIP(): Promise<void> {
  if (!selectedUserId.value || busyUserGrant.value) return
  busyUserGrant.value = true
  try {
    await setUserVIP(selectedUserId.value, true)
    selectedUserId.value = null
    toast.success(t('qos.toast.vipUpdated'))
    reloadAll()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyUserGrant.value = false
  }
}

async function revokeUserVIP(row: QoSVIPUser): Promise<void> {
  if (busyUserIds.has(row.user_id)) return
  busyUserIds.add(row.user_id)
  try {
    await setUserVIP(row.user_id, false)
    toast.success(t('qos.toast.vipUpdated'))
    reloadAll()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyUserIds.delete(row.user_id)
  }
}

async function grantKeyVIP(): Promise<void> {
  if (!selectedKeyId.value || busyKeyGrant.value) return
  busyKeyGrant.value = true
  try {
    await setAPIKeyQoS(selectedKeyId.value, { is_vip: true })
    selectedKeyId.value = null
    toast.success(t('qos.toast.vipUpdated'))
    reloadAll()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyKeyGrant.value = false
  }
}

async function revokeKeyVIP(row: QoSVIPKey): Promise<void> {
  if (busyKeyIds.has(row.api_key_id)) return
  busyKeyIds.add(row.api_key_id)
  try {
    await setAPIKeyQoS(row.api_key_id, { is_vip: false })
    toast.success(t('qos.toast.vipUpdated'))
    reloadAll()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyKeyIds.delete(row.api_key_id)
  }
}
</script>
