<template>
  <GxDrawer
    :show="show"
    :title="queue ? t('qos.keysDrawer.title', { name: queue.name }) : ''"
    :width="920"
    @close="emit('close')"
  >
    <div v-if="queue" class="space-y-4">
      <div ref="tabsRef" role="tablist" class="gx-tabs gx-tabs-sm gx-tabs-ink-mode" :aria-label="t('qos.keysDrawer.title', { name: queue.name })" data-test="qos-bindings-tabs">
        <button
          v-for="tab in tabOptions"
          :key="tab.value"
          type="button"
          role="tab"
          :aria-selected="activeTab === tab.value"
          :data-value="tab.value"
          :class="['gx-tab inline-flex items-center gap-1.5 font-medium transition-colors', activeTab === tab.value && 'is-selected']"
          @click="activeTab = tab.value"
        >
          <span>{{ tab.label }}</span>
          <span class="text-caption font-normal tabular-nums text-fg-muted">({{ tab.count }})</span>
        </button>
        <span class="gx-tabs-ink" aria-hidden="true" />
      </div>

      <GxAlert v-if="isDisabled" type="warning" data-test="qos-keys-disabled-banner">
        {{ t('qos.keysDrawer.disabledBanner') }}
      </GxAlert>
      <GxAlert v-else-if="isDefault" type="info" data-test="qos-keys-default-banner">
        {{ t('qos.keysDrawer.defaultBanner', { name: queue.name }) }}
      </GxAlert>
      <GxAlert v-else type="info" data-test="qos-keys-precedence-banner">
        {{ t('qos.keysDrawer.precedenceBanner') }}
      </GxAlert>

      <!-- ==================== TAB 1: API KEYS ==================== -->
      <template v-if="activeTab === 'keys'">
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

        <div
          class="space-y-3"
          :class="loading && items.length > 0 && 'opacity-60'"
          :aria-busy="loading"
          data-test="qos-bound-keys-table"
        >
          <div class="overflow-hidden rounded-lg border border-border bg-surface">
            <GxDataTable
            :columns="columns"
            :data="items"
            :loading="loading && items.length === 0"
            row-key="api_key_id"
            :column-settings="false"
            :sticky-actions-column="false"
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
              <div class="max-w-[170px] min-w-0 whitespace-normal">
                <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                  <span class="truncate font-medium text-fg">{{ row.key_name }}</span>
                  <GxTag v-if="row.key_is_vip" tone="brand" data-test="qos-key-vip-badge">
                    <GxIcon name="anCrown" size="12px" />
                    <span>VIP</span>
                  </GxTag>
                  <GxTag v-if="row.user_is_vip" tone="warning" data-test="qos-key-user-vip-badge">
                    {{ t('qos.keysDrawer.userVipTag') }}
                  </GxTag>
                  <GxTooltip
                    v-if="row.inherited_from_user"
                    :content="t('qos.keysDrawer.inheritedTooltip', { name: row.user_queue_name || queue.name })"
                    width-class="w-64"
                    class="!ml-0"
                  >
                    <template #trigger>
                      <GxTag tone="neutral" data-test="qos-key-inherited-badge">
                        {{ t('qos.keysDrawer.inheritedTag') }}
                      </GxTag>
                    </template>
                  </GxTooltip>
                </div>
                <p class="truncate font-mono text-caption text-fg-muted">{{ row.masked_key }}</p>
              </div>
            </template>

            <template #cell-owner="{ row }">
              <div class="max-w-[175px] min-w-0">
                <p class="truncate text-fg">{{ ownerTitle(row as QoSBindableKey) }} · {{ row.team_name }}</p>
                <p v-if="row.user_display_name && row.user_display_name !== row.user_email" class="truncate text-caption text-fg-muted">
                  {{ row.user_email }}
                </p>
              </div>
            </template>

            <template #cell-keyCap="{ row }">
              <div v-if="editingCapId === row.api_key_id" class="flex max-w-[230px] flex-wrap items-center gap-1.5 whitespace-normal">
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
              <div v-else class="max-w-[230px] space-y-0.5 whitespace-normal">
                <div class="flex flex-wrap items-center gap-1.5">
                  <GxTag v-if="row.per_key_max_override != null" tone="brand" :data-test="`qos-key-cap-tag-${row.api_key_id}`">
                    {{
                      row.per_key_max_override === 0
                        ? t('qos.keysDrawer.keyCapOverrideZero')
                        : t('qos.keysDrawer.keyCapOverrideTag', { n: row.per_key_max_override })
                    }}
                  </GxTag>
                  <span v-else class="text-caption text-fg-muted">
                    {{ keyCapInheritLabel }}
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
                <p v-if="effectiveCapText(row as QoSBindableKey)" class="text-caption tabular-nums text-fg-muted">
                  {{ effectiveCapText(row as QoSBindableKey) }}
                </p>
                <p v-if="isOverrideAboveUserCap(row as QoSBindableKey)" class="text-caption text-warning-600" :data-test="`qos-key-cap-warn-${row.api_key_id}`">
                  {{ t('qos.keysDrawer.keyCapUserWarn', { userMax: queue.per_user_max }) }}
                </p>
              </div>
            </template>

            <template #cell-vip="{ row }">
              <div class="space-y-0.5">
                <GxToggle
                  :model-value="row.key_is_vip"
                  :disabled="isDisabled || busyVipIds.has(row.api_key_id)"
                  :aria-label="t('qos.keysDrawer.vipToggleAria', { name: row.key_name })"
                  :data-test="`qos-key-vip-toggle-${row.api_key_id}`"
                  @update:model-value="(v) => toggleKeyVIP(row as QoSBindableKey, v)"
                />
                <span v-if="row.user_is_vip && !row.key_is_vip" class="block text-caption text-warning-700" data-test="qos-key-user-vip-note">
                  {{ t('qos.keysDrawer.userVipActiveNote') }}
                </span>
              </div>
            </template>

            <template v-if="!isDefault" #cell-actions="{ row }">
              <GxButton
                v-if="!row.inherited_from_user || isDisabled"
                size="sm"
                variant="text"
                danger
                :loading="busyUnbindIds.has(row.api_key_id)"
                :data-test="`qos-key-unbind-${row.api_key_id}`"
                @click="askingUnbind = row as QoSBindableKey"
              >
                {{ t('qos.keysDrawer.unbind') }}
              </GxButton>
              <span v-else class="whitespace-nowrap text-caption text-fg-muted" data-test="qos-key-inherited-action">
                {{ t('qos.keysDrawer.inheritedActionHint') }}
              </span>
            </template>

            <template #empty>
              <TableEmpty
                :error="error"
                :title="isDefault ? t('qos.keysDrawer.emptyDefault', { name: queue.name }) : t('qos.keysDrawer.empty')"
                @retry="loadBoundKeys"
              />
            </template>
          </GxDataTable>
          </div>

          <GxPagination v-if="total > pageSize" v-model:page="page" :total="total" :page-size="pageSize" @update:page="loadBoundKeys" />
        </div>
      </template>

      <!-- ==================== TAB 2: USERS ==================== -->
      <template v-else>
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="w-72 max-w-full">
            <GxSearchInput
              id="qos-users-search"
              v-model="userSearch"
              :placeholder="t('qos.keysDrawer.users.searchPlaceholder')"
              :debounce-ms="150"
              data-test="qos-users-search"
              @search="onUserSearch"
            />
          </div>
          <GxButton
            v-if="!isDefault && !isDisabled"
            variant="primary"
            data-test="qos-users-open-add"
            @click="openAddUsersModal"
          >
            <template #icon><GxIcon name="plus" /></template>
            {{ t('qos.keysDrawer.users.addUsers') }}
          </GxButton>
        </div>

        <div
          class="overflow-hidden rounded-lg border border-border bg-surface"
          :class="usersLoading && userItems.length > 0 && 'opacity-60'"
          :aria-busy="usersLoading"
          data-test="qos-bound-users-table"
        >
          <GxDataTable
            :columns="userColumns"
            :data="userItems"
            :loading="usersLoading && userItems.length === 0"
            row-key="user_id"
            :column-settings="false"
            :sticky-actions-column="false"
            dense
          >
            <template #cell-user="{ row }">
              <div class="min-w-0">
                <div class="flex items-center gap-1.5">
                  <span class="truncate font-medium text-fg">{{ row.display_name || row.email }}</span>
                  <GxTag v-if="row.is_vip" tone="warning">{{ t('qos.keysDrawer.userVipTag') }}</GxTag>
                </div>
                <p v-if="row.display_name && row.display_name !== row.email" class="truncate text-caption text-fg-muted">{{ row.email }}</p>
              </div>
            </template>

            <template #cell-teams="{ row }">
              <GxTooltip v-if="row.teams.length > 1" :content="row.teams.join('、')" width-class="w-64" class="!ml-0">
                <template #trigger>
                  <span class="cursor-help text-caption text-fg underline decoration-ink-300 decoration-dotted underline-offset-4">
                    {{ t('qos.keysDrawer.users.moreTeams', { first: row.teams[0], n: row.teams.length }) }}
                  </span>
                </template>
              </GxTooltip>
              <span v-else class="text-caption text-fg">{{ row.teams[0] || '—' }}</span>
            </template>

            <template #cell-keyCount="{ row }">
              <span class="tabular-nums text-caption text-fg">{{ t('qos.keysDrawer.users.keyCountUnit', { n: row.key_count }) }}</span>
            </template>

            <template v-if="!isDefault" #cell-actions="{ row }">
              <GxButton
                size="sm"
                variant="text"
                danger
                :loading="busyUnbindUserIds.has(row.user_id)"
                :data-test="`qos-user-unbind-${row.user_id}`"
                @click="askingUnbindUser = row as QoSBindableUser"
              >
                {{ t('qos.keysDrawer.unbind') }}
              </GxButton>
            </template>

            <template #empty>
              <TableEmpty :error="usersError" :title="t('qos.keysDrawer.users.empty')" @retry="loadBoundUsers" />
            </template>
          </GxDataTable>
        </div>

        <GxPagination v-if="usersTotal > pageSize" v-model:page="usersPage" :total="usersTotal" :page-size="pageSize" @update:page="loadBoundUsers" />
      </template>
    </div>

    <template #footer>
      <GxButton variant="primary" @click="emit('close')">{{ t('common.close') }}</GxButton>
    </template>

    <!-- Confirm unbind API Key -->
    <GxConfirmDialog
      :show="askingUnbind !== null"
      :title="t('qos.keysDrawer.unbindTitle')"
      :message="
        askingUnbind
          ? askingUnbind.user_queue_id && askingUnbind.user_queue_name && askingUnbind.user_queue_id !== queue?.id
            ? t('qos.keysDrawer.unbindMessageToUserQueue', { name: askingUnbind.key_name, userQueueName: askingUnbind.user_queue_name })
            : t('qos.keysDrawer.unbindMessage', { name: askingUnbind.key_name, defaultName: resolvedDefaultQueueName })
          : ''
      "
      danger
      data-test="qos-unbind-confirm"
      @confirm="confirmUnbind"
      @cancel="askingUnbind = null"
    />

    <!-- Confirm unbind User -->
    <GxConfirmDialog
      :show="askingUnbindUser !== null"
      :title="t('qos.keysDrawer.unbindTitle')"
      :message="askingUnbindUser ? t('qos.keysDrawer.users.unbindMessage', { name: askingUnbindUser.display_name || askingUnbindUser.email, defaultName: resolvedDefaultQueueName }) : ''"
      danger
      data-test="qos-user-unbind-confirm"
      @confirm="confirmUnbindUser"
      @cancel="askingUnbindUser = null"
    />

    <!-- Add API Keys Modal -->
    <GxModal
      :show="addOpen"
      :title="queue ? t('qos.keysDrawer.addTitle', { name: queue.name }) : ''"
      size="xl"
      @close="addOpen = false"
    >
      <div class="space-y-3" data-test="qos-add-keys-modal">
        <p class="text-caption text-fg-muted">{{ t('qos.keysDrawer.addHint') }}</p>
        <div class="flex flex-wrap items-center justify-between gap-2">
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
          <div v-if="selectedAddKeys.length > 0" class="flex items-center gap-2 text-caption text-fg-muted">
            <span class="tabular-nums">{{ t('qos.keysDrawer.selectedCount', { n: selectedAddKeys.length }) }}</span>
            <GxButton size="sm" variant="text" @click="selectedAddKeys = []">{{ t('qos.keysDrawer.clearSelected') }}</GxButton>
          </div>
        </div>

        <div class="overflow-hidden rounded-lg border border-border bg-surface">
          <GxDataTable
            v-model:selected-keys="selectedAddKeys"
            :columns="addColumns"
            :data="addItems"
            :loading="addLoading"
            row-key="api_key_id"
            selectable
            :column-settings="false"
            dense
          >
            <template #cell-key="{ row }">
              <div class="max-w-[170px] min-w-0 whitespace-normal">
                <div class="flex items-center gap-1.5">
                  <span class="truncate font-medium text-fg">{{ row.key_name }}</span>
                  <GxTag v-if="row.inherited_from_user" tone="neutral">{{ t('qos.keysDrawer.inheritedTag') }}</GxTag>
                </div>
                <span class="block truncate font-mono text-caption text-fg-muted">{{ row.masked_key }}</span>
              </div>
            </template>
            <template #cell-owner="{ row }">
              <span class="truncate text-caption text-fg">{{ ownerTitle(row as QoSBindableKey) }} · {{ row.team_name }}</span>
            </template>
            <template #cell-currentQueue="{ row }">
              <span class="text-caption text-fg-muted">{{ row.queue_name }}</span>
            </template>
            <template #empty>
              <TableEmpty :error="addError" :title="t('qos.keysDrawer.emptyAvailable')" @retry="loadAddKeys" />
            </template>
          </GxDataTable>
        </div>

        <GxPagination v-if="addTotal > addPageSize" v-model:page="addPage" :total="addTotal" :page-size="addPageSize" @update:page="loadAddKeys" />
      </div>

      <template #footer>
        <GxButton @click="addOpen = false">{{ t('common.cancel') }}</GxButton>
        <GxButton
          variant="primary"
          :disabled="selectedAddKeys.length === 0"
          :loading="adding"
          data-test="qos-add-keys-confirm"
          @click="confirmAddKeys"
        >
          {{ selectedAddKeys.length > 0 ? t('qos.keysDrawer.confirmAddCount', { n: selectedAddKeys.length }) : t('qos.keysDrawer.confirmAdd') }}
        </GxButton>
      </template>
    </GxModal>

    <!-- Add Users Modal -->
    <GxModal
      :show="addUsersOpen"
      :title="queue ? t('qos.keysDrawer.users.addTitle', { name: queue.name }) : ''"
      size="lg"
      @close="addUsersOpen = false"
    >
      <div class="space-y-3" data-test="qos-add-users-modal">
        <p class="text-caption text-fg-muted">{{ t('qos.keysDrawer.users.addHint') }}</p>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="w-72 max-w-full">
            <GxSearchInput
              id="qos-add-users-search"
              v-model="addUsersSearch"
              :placeholder="t('qos.keysDrawer.users.searchPlaceholder')"
              :debounce-ms="150"
              data-test="qos-add-users-search"
              @search="onAddUsersSearch"
            />
          </div>
          <div v-if="selectedAddUserIds.length > 0" class="flex items-center gap-2 text-caption text-fg-muted">
            <span class="tabular-nums">{{ t('qos.keysDrawer.selectedCount', { n: selectedAddUserIds.length }) }}</span>
            <GxButton size="sm" variant="text" @click="selectedAddUserIds = []">{{ t('qos.keysDrawer.clearSelected') }}</GxButton>
          </div>
        </div>

        <div class="overflow-hidden rounded-lg border border-border bg-surface">
          <GxDataTable
            v-model:selected-keys="selectedAddUserIds"
            :columns="addUserColumns"
            :data="addUserItems"
            :loading="addUsersLoading"
            row-key="user_id"
            selectable
            :column-settings="false"
            dense
          >
            <template #cell-user="{ row }">
              <div class="min-w-0">
                <div class="flex items-center gap-1.5">
                  <span class="truncate font-medium text-fg">{{ row.display_name || row.email }}</span>
                  <GxTag v-if="row.is_vip" tone="warning">{{ t('qos.keysDrawer.userVipTag') }}</GxTag>
                </div>
                <p v-if="row.display_name && row.display_name !== row.email" class="truncate text-caption text-fg-muted">{{ row.email }}</p>
              </div>
            </template>
            <template #cell-teams="{ row }">
              <span class="text-caption text-fg">{{ row.teams.length > 1 ? t('qos.keysDrawer.users.moreTeams', { first: row.teams[0], n: row.teams.length }) : row.teams[0] || '—' }}</span>
            </template>
            <template #cell-currentQueue="{ row }">
              <GxTag v-if="row.is_default" tone="neutral">{{ t('qos.keysDrawer.users.defaultQueueTag') }}</GxTag>
              <span v-else class="text-caption text-fg-muted">{{ row.queue_name }}</span>
            </template>
            <template #empty>
              <TableEmpty :error="addUsersError" :title="t('qos.keysDrawer.users.emptyAvailable')" @retry="loadAddUsers" />
            </template>
          </GxDataTable>
        </div>

        <GxPagination v-if="addUsersTotal > addPageSize" v-model:page="addUsersPage" :total="addUsersTotal" :page-size="addPageSize" @update:page="loadAddUsers" />
      </div>

      <template #footer>
        <GxButton @click="addUsersOpen = false">{{ t('common.cancel') }}</GxButton>
        <GxButton
          variant="primary"
          :disabled="selectedAddUserIds.length === 0"
          :loading="addingUsers"
          data-test="qos-add-users-confirm"
          @click="confirmAddUsers"
        >
          {{ selectedAddUserIds.length > 0 ? t('qos.keysDrawer.users.confirmAddCount', { n: selectedAddUserIds.length }) : t('qos.keysDrawer.users.confirmAdd') }}
        </GxButton>
      </template>
    </GxModal>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useTabsInk } from '@/composables/useTabsInk'
import { errorMessage } from '@/api/errors'
import {
  bindQoSQueueKeys,
  bindQoSQueueUsers,
  listQoSKeys,
  listQoSUsers,
  setAPIKeyQoS,
  unbindQoSQueueKey,
  unbindQoSQueueUser,
  type QoSBindableKey,
  type QoSBindableUser,
  type QoSQueue
} from '@/api/qos'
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
  initialTab?: 'keys' | 'users'
  defaultQueueName?: string
}

const props = withDefaults(defineProps<Props>(), { initialTab: 'keys' })
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>()

const { t } = useI18n()
const toast = useToast()

const activeTab = ref<'keys' | 'users'>(props.initialTab)
const tabsRef = ref<HTMLElement | null>(null)
useTabsInk(tabsRef, [activeTab])
const isDefault = computed(() => Boolean(props.queue?.is_default))
const isDisabled = computed(() => Boolean(props.queue && !props.queue.enabled))
const resolvedDefaultQueueName = computed(() => props.defaultQueueName || t('qos.defaultTag'))

const tabOptions = computed<Array<{ value: 'keys' | 'users'; label: string; count: number }>>(() => [
  { value: 'keys', label: t('qos.keysDrawer.tabKeys'), count: props.queue?.bound_key_count ?? 0 },
  { value: 'users', label: t('qos.keysDrawer.tabUsers'), count: props.queue?.bound_user_count ?? 0 }
])

const ownerTitle = (row: QoSBindableKey): string => row.user_display_name || row.user_email

const keyCapInheritLabel = computed(() => {
  const pk = props.queue?.per_key_max ?? 0
  const pu = props.queue?.per_user_max ?? 0
  if (pk > 0) return t('qos.keysDrawer.keyCapInherit', { n: pk })
  if (pu > 0) return t('qos.keysDrawer.keyCapInheritUser', { n: pu })
  return t('qos.keysDrawer.keyCapUnlimited')
})

function effectiveCapText(row: QoSBindableKey): string {
  const pu = props.queue?.per_user_max ?? 0
  const pk = row.per_key_max_override != null ? row.per_key_max_override : props.queue?.per_key_max ?? 0
  if (pk > 0 && pu > 0) {
    return t('qos.keysDrawer.keyCapEffectiveHint', { key: pk, user: pu, eff: Math.min(pk, pu) })
  }
  return ''
}

/* ---- Add keys modal ---- */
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

/* ---- Bound users table ---- */
const userSearch = ref('')
const userAppliedSearch = ref('')
const userItems = ref<QoSBindableUser[]>([])
const usersTotal = ref(0)
const usersPage = ref(1)
const usersLoading = ref(false)
const usersError = ref<string | null>(null)
const askingUnbindUser = ref<QoSBindableUser | null>(null)
const busyUnbindUserIds = reactive(new Set<number>())
let usersSeq = 0

/* ---- Add users modal ---- */
const addUsersOpen = ref(false)
const addUsersSearch = ref('')
const addUsersAppliedSearch = ref('')
const addUserItems = ref<QoSBindableUser[]>([])
const addUsersTotal = ref(0)
const addUsersPage = ref(1)
const addUsersLoading = ref(false)
const addUsersError = ref<string | null>(null)
const selectedAddUserIds = ref<Array<string | number>>([])
const addingUsers = ref(false)
let addUsersSeq = 0

const columns = computed<Column[]>(() => {
  const cols: Column[] = [
    { key: 'key', label: t('qos.keysDrawer.colKey') },
    { key: 'owner', label: t('qos.keysDrawer.colOwner') },
    { key: 'keyCap', label: t('qos.keysDrawer.colKeyCap'), width: 210 },
    { key: 'vip', label: t('qos.keysDrawer.colVip'), width: 104 }
  ]
  if (!isDefault.value) cols.push({ key: 'actions', label: t('qos.keysDrawer.colActions'), width: 96 })
  return cols
})

const addColumns = computed<Column[]>(() => [
  { key: 'key', label: t('qos.keysDrawer.colKey') },
  { key: 'owner', label: t('qos.keysDrawer.colOwner') },
  { key: 'currentQueue', label: t('qos.keysDrawer.users.colCurrentQueue'), width: 140 }
])

const userColumns = computed<Column[]>(() => {
  const cols: Column[] = [
    { key: 'user', label: t('qos.keysDrawer.users.colUser') },
    { key: 'teams', label: t('qos.keysDrawer.users.colTeams'), width: 180 },
    { key: 'keyCount', label: t('qos.keysDrawer.users.colKeyCount'), width: 110 }
  ]
  if (!isDefault.value) cols.push({ key: 'actions', label: t('qos.keysDrawer.colActions'), width: 84 })
  return cols
})

const addUserColumns = computed<Column[]>(() => [
  { key: 'user', label: t('qos.keysDrawer.users.colUser') },
  { key: 'teams', label: t('qos.keysDrawer.users.colTeams'), width: 160 },
  { key: 'currentQueue', label: t('qos.keysDrawer.users.colCurrentQueue'), width: 140 }
])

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

async function loadBoundKeys(): Promise<void> {
  if (!props.queue) return
  const seq = ++boundSeq
  loading.value = true
  error.value = null
  try {
    const res = await listQoSKeys({
      ...(isDefault.value ? { unbound: true } : { queue_id: props.queue.id }),
      search: appliedSearch.value || undefined,
      page: page.value,
      page_size: pageSize
    })
    if (seq !== boundSeq) return
    items.value = res.items ?? []
    total.value = res.total ?? 0
  } catch (err) {
    if (seq !== boundSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === boundSeq) loading.value = false
  }
}

function onSearch(v: string): void {
  appliedSearch.value = v.trim()
  page.value = 1
  void loadBoundKeys()
}

async function toggleKeyVIP(row: QoSBindableKey, next: boolean): Promise<void> {
  if (isDisabled.value || busyVipIds.has(row.api_key_id)) return
  busyVipIds.add(row.api_key_id)
  try {
    const updated = await setAPIKeyQoS(row.api_key_id, { is_vip: next })
    row.key_is_vip = updated.key_is_vip
    toast.success(t(next ? 'qos.toast.vipEnabled' : 'qos.toast.vipDisabled'))
    emit('changed')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyVipIds.delete(row.api_key_id)
  }
}

async function confirmUnbind(): Promise<void> {
  const row = askingUnbind.value
  askingUnbind.value = null
  if (!row || !props.queue) return
  busyUnbindIds.add(row.api_key_id)
  try {
    await unbindQoSQueueKey(props.queue.id, row.api_key_id)
    toast.success(t('qos.toast.keyUnbound'))
    emit('changed')
    await loadBoundKeys()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyUnbindIds.delete(row.api_key_id)
  }
}

function openAddModal(): void {
  addSearch.value = ''
  addAppliedSearch.value = ''
  addPage.value = 1
  selectedAddKeys.value = []
  addOpen.value = true
  void loadAddKeys()
}

async function loadAddKeys(): Promise<void> {
  if (!props.queue) return
  const seq = ++addSeq
  addLoading.value = true
  addError.value = null
  try {
    const res = await listQoSKeys({
      unbound: true,
      assignable_for_queue_id: props.queue.id,
      search: addAppliedSearch.value || undefined,
      page: addPage.value,
      page_size: addPageSize
    })
    if (seq !== addSeq) return
    addItems.value = res.items ?? []
    addTotal.value = res.total ?? 0
  } catch (err) {
    if (seq !== addSeq) return
    addError.value = errorMessage(err)
  } finally {
    if (seq === addSeq) addLoading.value = false
  }
}

function onAddSearch(v: string): void {
  addAppliedSearch.value = v.trim()
  addPage.value = 1
  void loadAddKeys()
}

async function confirmAddKeys(): Promise<void> {
  if (!props.queue || selectedAddKeys.value.length === 0 || adding.value) return
  const ids = selectedAddKeys.value.map(Number)
  adding.value = true
  try {
    await bindQoSQueueKeys(props.queue.id, ids, 'add')
    toast.success(t('qos.toast.keysAdded', { n: ids.length }))
    addOpen.value = false
    emit('changed')
    await loadBoundKeys()
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    adding.value = false
  }
}

/* ---- Users tab handlers ---- */
async function loadBoundUsers(): Promise<void> {
  if (!props.queue) return
  const seq = ++usersSeq
  usersLoading.value = true
  usersError.value = null
  try {
    const res = await listQoSUsers({
      ...(isDefault.value ? { unbound: true } : { queue_id: props.queue.id }),
      search: userAppliedSearch.value || undefined,
      page: usersPage.value,
      page_size: pageSize
    })
    if (seq !== usersSeq) return
    userItems.value = res.items ?? []
    usersTotal.value = res.total ?? 0
  } catch (err) {
    if (seq !== usersSeq) return
    usersError.value = errorMessage(err)
  } finally {
    if (seq === usersSeq) usersLoading.value = false
  }
}

function onUserSearch(v: string): void {
  userAppliedSearch.value = v.trim()
  usersPage.value = 1
  void loadBoundUsers()
}

async function confirmUnbindUser(): Promise<void> {
  const row = askingUnbindUser.value
  askingUnbindUser.value = null
  if (!row || !props.queue) return
  busyUnbindUserIds.add(row.user_id)
  try {
    await unbindQoSQueueUser(props.queue.id, row.user_id)
    toast.success(t('qos.toast.userUnbound'))
    emit('changed')
    await Promise.all([loadBoundUsers(), loadBoundKeys()])
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    busyUnbindUserIds.delete(row.user_id)
  }
}

function openAddUsersModal(): void {
  addUsersSearch.value = ''
  addUsersAppliedSearch.value = ''
  addUsersPage.value = 1
  selectedAddUserIds.value = []
  addUsersOpen.value = true
  void loadAddUsers()
}

async function loadAddUsers(): Promise<void> {
  if (!props.queue) return
  const seq = ++addUsersSeq
  addUsersLoading.value = true
  addUsersError.value = null
  try {
    const res = await listQoSUsers({
      assignable_for_queue_id: props.queue.id,
      search: addUsersAppliedSearch.value || undefined,
      page: addUsersPage.value,
      page_size: addPageSize
    })
    if (seq !== addUsersSeq) return
    addUserItems.value = res.items ?? []
    addUsersTotal.value = res.total ?? 0
  } catch (err) {
    if (seq !== addUsersSeq) return
    addUsersError.value = errorMessage(err)
  } finally {
    if (seq === addUsersSeq) addUsersLoading.value = false
  }
}

function onAddUsersSearch(v: string): void {
  addUsersAppliedSearch.value = v.trim()
  addUsersPage.value = 1
  void loadAddUsers()
}

async function confirmAddUsers(): Promise<void> {
  if (!props.queue || selectedAddUserIds.value.length === 0 || addingUsers.value) return
  const ids = selectedAddUserIds.value.map(Number)
  addingUsers.value = true
  try {
    await bindQoSQueueUsers(props.queue.id, ids, 'add')
    toast.success(t('qos.toast.usersAdded', { n: ids.length }))
    addUsersOpen.value = false
    emit('changed')
    await Promise.all([loadBoundUsers(), loadBoundKeys()])
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    addingUsers.value = false
  }
}

watch(
  [() => props.show, () => props.queue?.id, () => props.initialTab] as const,
  ([open]) => {
    if (!open || !props.queue) return
    activeTab.value = props.initialTab
    search.value = ''
    appliedSearch.value = ''
    page.value = 1
    userSearch.value = ''
    userAppliedSearch.value = ''
    usersPage.value = 1
    editingCapId.value = null
    if (activeTab.value === 'users') void loadBoundUsers()
    else void loadBoundKeys()
  },
  { immediate: true }
)

watch(activeTab, (tab) => {
  if (!props.show || !props.queue) return
  if (tab === 'users') void loadBoundUsers()
  else void loadBoundKeys()
})
</script>
