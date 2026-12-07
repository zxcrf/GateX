<template>
  <!--
    豁免与合规 (platform administrator): 上半是 API Key 的默认密级与豁免模式，下半是供应商账号的合规属性
    （最高密级 + 是否内网合规账号）。两者都只影响网关的路由与处置，不改上游账号本身。
  -->
  <div class="space-y-4" data-test="guard-compliance">
    <!-- 1. API Key 豁免 -->
    <section class="gx-card space-y-3 p-4" data-test="guard-compliance-key-policies">
      <CardHeader :title="t('guard.compliance.keyPolicies')" :subtitle="t('guard.compliance.keyPoliciesHint')" class="!mb-0">
        <template #action>
          <GxButton variant="primary" size="sm" data-test="guard-compliance-key-create" @click="openKeyForm(null)">
            {{ t('guard.compliance.addKeyPolicy') }}
          </GxButton>
        </template>
      </CardHeader>

      <GxAlert v-if="keyError" type="error" data-test="guard-compliance-key-error">
        {{ t('guard.compliance.loadFailed', { message: keyError }) }}
        <template #action>
          <GxButton size="sm" @click="loadKeyPolicies">{{ t('guard.common.retry') }}</GxButton>
        </template>
      </GxAlert>

      <div class="overflow-hidden rounded-lg border border-border bg-surface">
        <GxDataTable
          :columns="keyColumns"
          :data="keyRows"
          :loading="keyLoading"
          row-key="api_key_id"
          data-test="guard-compliance-key-table"
        >
          <template #cell-api_key_id="{ row }"><span class="tabular-nums">{{ row.api_key_id }}</span></template>
          <template #cell-default_data_level="{ row }">
            {{ t('guard.common.level', { level: row.default_data_level }) }}
          </template>
          <template #cell-exempt_mode="{ row }">
            <GxTag :tone="row.exempt_mode === 'none' ? 'neutral' : 'brand'">
              {{ t(`guard.compliance.exemptModes.${row.exempt_mode}`) }}
            </GxTag>
          </template>
          <template #cell-exempt_categories="{ row }">
            <span v-if="row.exempt_categories.length === 0" class="text-fg-muted">{{ t('guard.common.none') }}</span>
            <span v-else class="flex flex-wrap justify-end gap-1">
              <GxTag v-for="category in row.exempt_categories" :key="category" tone="neutral">{{ categoryLabel(category) }}</GxTag>
            </span>
          </template>
          <template #cell-remark="{ row }">
            <span class="text-fg-muted">{{ row.remark || t('guard.common.none') }}</span>
          </template>
          <template #cell-updated_at="{ row }">
            <span class="tabular-nums">{{ formatDateTime(row.updated_at) }}</span>
          </template>
          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <GxButton variant="link" size="sm" data-test="guard-compliance-key-edit" @click="openKeyForm(row as GuardKeyPolicy)">
                {{ t('guard.common.edit') }}
              </GxButton>
              <GxButton variant="link" size="sm" danger data-test="guard-compliance-key-delete" @click="askDeleteKey(row as GuardKeyPolicy)">
                {{ t('guard.common.delete') }}
              </GxButton>
            </div>
          </template>
          <template #empty><GxEmptyState /></template>
        </GxDataTable>
        <GxPagination
          v-if="keyTotal > 0"
          :total="keyTotal"
          :page="keyPage"
          :page-size="keyPageSize"
          @update:page="onKeyPage"
          @update:page-size="onKeyPageSize"
        />
      </div>
    </section>

    <!-- 2. 供应商账号合规属性 -->
    <section class="gx-card space-y-3 p-4" data-test="guard-compliance-accounts">
      <CardHeader :title="t('guard.compliance.accounts')" :subtitle="t('guard.compliance.accountsHint')" class="!mb-0" />

      <GxAlert v-if="accountUnavailable" type="warning" data-test="guard-compliance-unavailable">
        {{ t('guard.compliance.accountForm.unavailable') }}
      </GxAlert>
      <GxAlert v-if="accountError" type="error" data-test="guard-compliance-account-error">
        {{ t('guard.compliance.loadFailed', { message: accountError }) }}
        <template #action>
          <GxButton size="sm" @click="loadAccounts">{{ t('guard.common.retry') }}</GxButton>
        </template>
      </GxAlert>

      <div class="max-w-xs">
        <GxSearchInput
          v-model="accountSearch"
          :placeholder="t('guard.compliance.accountSearch')"
          data-test="guard-compliance-account-search"
          @search="onAccountSearch"
        />
      </div>

      <div class="overflow-hidden rounded-lg border border-border bg-surface">
        <GxDataTable
          :columns="accountColumns"
          :data="accountRows"
          :loading="accountLoading"
          row-key="id"
          data-test="guard-compliance-account-table"
        >
          <template #cell-name="{ row }"><span class="font-medium text-fg">{{ row.name }}</span></template>
          <template #cell-platform="{ row }">{{ row.platform }}</template>
          <template #cell-id="{ row }"><span class="tabular-nums">{{ row.id }}</span></template>
          <template #cell-max_level="{ row }">
            <span v-if="complianceOf(row.id) === 'loading'" class="text-fg-muted" :data-test="`guard-compliance-account-level-${row.id}`">
              {{ t('guard.compliance.accountColumns.loading') }}
            </span>
            <span v-else-if="complianceOf(row.id) === 'error'" class="text-fg-muted" :data-test="`guard-compliance-account-level-${row.id}`">
              {{ t('guard.common.none') }}
            </span>
            <span
              v-else
              class="tabular-nums"
              :title="t(`guard.enums.dataLevelOptions.${(complianceOf(row.id) as GuardAccountCompliance).max_data_level || 1}`)"
              :data-test="`guard-compliance-account-level-${row.id}`"
            >
              {{ t('guard.common.level', { level: (complianceOf(row.id) as GuardAccountCompliance).max_data_level || 1 }) }}
            </span>
          </template>
          <template #cell-internal="{ row }">
            <span :data-test="`guard-compliance-account-internal-${row.id}`">
              <template v-if="complianceOf(row.id) === 'loading'">{{ t('guard.compliance.accountColumns.loading') }}</template>
              <template v-else-if="complianceOf(row.id) === 'error'">{{ t('guard.common.none') }}</template>
              <template v-else>{{ (complianceOf(row.id) as GuardAccountCompliance).is_internal === true ? t('guard.common.yes') : t('guard.common.no') }}</template>
            </span>
          </template>
          <template #cell-actions="{ row }">
            <GxButton
              variant="link"
              size="sm"
              :disabled="accountUnavailable"
              data-test="guard-compliance-account-configure"
              @click="openAccountForm(row as ProviderAccount)"
            >
              {{ t('guard.compliance.configure') }}
            </GxButton>
          </template>
          <template #empty><GxEmptyState /></template>
        </GxDataTable>
        <GxPagination
          v-if="accountTotal > 0"
          :total="accountTotal"
          :page="accountPage"
          :page-size="accountPageSize"
          @update:page="onAccountPage"
          @update:page-size="onAccountPageSize"
        />
      </div>
    </section>

    <!-- Key 例外的新建 / 编辑 -->
    <GxModal
      :show="keyForm.open"
      :title="keyForm.editing ? t('guard.compliance.keyForm.editTitle') : t('guard.compliance.keyForm.createTitle')"
      size="md"
      @close="closeKeyForm"
    >
      <div class="space-y-3" data-test="guard-compliance-key-modal">
        <GxInput
          v-model="keyForm.apiKeyID"
          type="number"
          inputmode="numeric"
          min="1"
          step="1"
          :label="t('guard.compliance.keyForm.apiKeyID')"
          :hint="keyForm.editing ? t('guard.compliance.keyForm.apiKeyIDHint') : undefined"
          :readonly="keyForm.editing"
          :disabled="keyForm.editing"
          data-test="guard-compliance-key-form-id"
        />
        <div>
          <span class="gx-form-label">{{ t('guard.compliance.keyForm.defaultLevel') }}</span>
          <GxSelect
            :model-value="keyForm.defaultLevel"
            :options="levelOptions"
            :searchable="false"
            :aria-label="t('guard.compliance.keyForm.defaultLevel')"
            data-test="guard-compliance-key-form-level"
            @update:model-value="(v) => (keyForm.defaultLevel = String(v ?? ''))"
          />
          <p class="gx-form-help">{{ t('guard.compliance.keyForm.defaultLevelHint') }}</p>
        </div>
        <div>
          <span class="gx-form-label">{{ t('guard.compliance.keyForm.exemptMode') }}</span>
          <GxSelect
            :model-value="keyForm.exemptMode"
            :options="exemptModeOptions"
            :searchable="false"
            :aria-label="t('guard.compliance.keyForm.exemptMode')"
            data-test="guard-compliance-key-form-mode"
            @update:model-value="(value) => (keyForm.exemptMode = String(value ?? 'none') as ExemptMode)"
          />
        </div>

        <!-- 豁免分类是规则的 category（不是 rule_type）：快捷按钮 + 回车自由输入。
             只有「按分类豁免」才用得上，其余模式展示它只会让人以为要填。 -->
        <div v-if="keyForm.exemptMode === 'category_exempt'" class="space-y-2" data-test="guard-compliance-key-form-categories">
          <span class="gx-form-label">{{ t('guard.compliance.keyForm.categories') }}</span>
          <div v-if="keyForm.categories.length > 0" class="flex flex-wrap gap-1">
            <GxTag v-for="category in keyForm.categories" :key="category" tone="brand">
              <span>{{ categoryLabel(category) }}</span>
              <button
                type="button"
                class="ml-1 text-caption"
                :aria-label="`${t('guard.common.delete')} ${category}`"
                @click="removeCategory(category)"
              >
                ×
              </button>
            </GxTag>
          </div>
          <GxInput
            v-model="categoryDraft"
            :placeholder="t('guard.compliance.keyForm.categoriesPlaceholder')"
            :hint="t('guard.compliance.keyForm.categoriesHint')"
            data-test="guard-compliance-key-form-category-input"
            @enter="addCategoryDraft"
          />
          <div class="flex flex-wrap gap-1">
            <GxButton
              v-for="category in KNOWN_CATEGORIES"
              :key="category"
              size="sm"
              :disabled="keyForm.categories.includes(category)"
              :data-test="`guard-compliance-key-form-category-${category}`"
              @click="addCategory(category)"
            >
              {{ categoryLabel(category) }}
            </GxButton>
          </div>
          <p v-if="categoriesError" class="gx-form-error" data-test="guard-compliance-key-form-categories-error">
            {{ categoriesError }}
          </p>
        </div>

        <GxInput
          v-model="keyForm.remark"
          :label="t('guard.compliance.keyForm.remark')"
          data-test="guard-compliance-key-form-remark"
        />
        <p v-if="keyForm.error" class="text-danger-600" data-test="guard-compliance-key-form-error">{{ keyForm.error }}</p>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <GxButton data-test="guard-compliance-key-form-cancel" @click="closeKeyForm">
            {{ t('guard.common.cancel') }}
          </GxButton>
          <GxButton
            variant="primary"
            :loading="keyForm.saving"
            :disabled="!!categoriesError || !keyForm.apiKeyID || !keyForm.defaultLevel"
            data-test="guard-compliance-key-form-save"
            @click="saveKeyForm"
          >
            {{ t('guard.compliance.keyForm.save') }}
          </GxButton>
        </div>
      </template>
    </GxModal>

    <GxConfirmDialog
      :show="keyDelete.open"
      :title="t('guard.compliance.deleteKeyPolicy')"
      :message="t('guard.compliance.deleteKeyPolicyBody')"
      :confirm-text="t('guard.common.delete')"
      :cancel-text="t('guard.common.cancel')"
      danger
      @confirm="confirmDeleteKey"
      @cancel="keyDelete.open = false"
    />

    <!-- 账号合规属性：先读一次，缺省按 1 级 / 非内网 -->
    <GxModal
      :show="accountForm.open"
      :title="t('guard.compliance.accountForm.title')"
      size="md"
      @close="closeAccountForm"
    >
      <div class="space-y-3" data-test="guard-compliance-account-modal">
        <p class="text-body text-fg">
          {{ accountForm.account?.name }}
          <span class="ml-1 font-mono text-caption text-fg-muted">#{{ accountForm.account?.id }}</span>
        </p>
        <GxSkeleton v-if="accountForm.loading" height="72px" />
        <template v-else>
          <div>
            <span class="gx-form-label">{{ t('guard.compliance.accountForm.maxLevel') }}</span>
            <GxSelect
              :model-value="accountForm.maxLevel"
              :options="levelOptions"
              :searchable="false"
              :aria-label="t('guard.compliance.accountForm.maxLevel')"
              data-test="guard-compliance-account-form-level"
              @update:model-value="(v) => (accountForm.maxLevel = String(v ?? ''))"
            />
            <p class="gx-form-help">{{ t('guard.compliance.accountForm.maxLevelHint') }}</p>
          </div>
          <div class="flex items-center gap-2">
            <GxToggle
              v-model="accountForm.isInternal"
              :aria-label="t('guard.compliance.accountForm.isInternal')"
              data-test="guard-compliance-account-form-internal"
            />
            <span class="text-body text-fg">{{ t('guard.compliance.accountForm.isInternal') }}</span>
          </div>
          <p class="text-caption text-fg-muted">{{ t('guard.compliance.accountForm.isInternalHint') }}</p>
          <p class="text-caption text-fg-muted" data-test="guard-compliance-account-form-configured">
            {{ accountForm.configured ? t('guard.compliance.accountForm.configured') : t('guard.compliance.accountForm.notConfigured') }}
          </p>
          <p v-if="accountForm.error" class="text-danger-600" data-test="guard-compliance-account-form-error">
            {{ accountForm.error }}
          </p>
        </template>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <GxButton data-test="guard-compliance-account-form-cancel" @click="closeAccountForm">
            {{ t('guard.common.cancel') }}
          </GxButton>
          <GxButton
            variant="primary"
            :loading="accountForm.saving"
            :disabled="accountUnavailable || accountForm.loading || !accountForm.maxLevel"
            data-test="guard-compliance-account-form-save"
            @click="saveAccountForm"
          >
            {{ t('guard.compliance.accountForm.save') }}
          </GxButton>
        </div>
      </template>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DATA_LEVELS,
  EXEMPT_MODES,
  KNOWN_CATEGORIES,
  deleteKeyPolicy,
  getAccountCompliance,
  listKeyPolicies,
  updateAccountCompliance,
  upsertKeyPolicy,
  type ExemptMode,
  type GuardAccountCompliance,
  type GuardKeyPolicy,
  type GuardKeyPolicyInput
} from '@/api/guard'
import { listAccounts, type ProviderAccount } from '@/api/accounts'
import { errorKey, errorMessage } from '@/api/errors'
import {
  DEFAULT_TABLE_PAGE_SIZE,
  GxAlert,
  GxButton,
  GxConfirmDialog,
  GxDataTable,
  GxEmptyState,
  GxInput,
  GxModal,
  GxPagination,
  GxSearchInput,
  GxSelect,
  GxSkeleton,
  GxTag,
  GxToggle,
  useToast,
  type Column,
  type SelectOption
} from '@/components/base'
import { CardHeader, formatDateTime } from '@/components/house'

/**
 * 豁免与合规：GET/PUT/DELETE /guard/key-policies 与 GET/PUT /guard/accounts/:id/compliance。
 * 两个 404 / 503 有专门的文案：Key 不存在（GATEX_GUARD_API_KEY_NOT_FOUND）与账号服务未接入
 * （GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE，此时整张账号卡片的保存按钮禁用）。
 */
const { t, te } = useI18n()
const toast = useToast()

const KEY_NOT_FOUND = 'GATEX_GUARD_API_KEY_NOT_FOUND'
const ACCOUNT_STORE_UNAVAILABLE = 'GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE'

/** 分类是自由文本（词表导入写 content_* 系列），未知分类回退显示原值。 */
function categoryLabel(category: string): string {
  const key = `guard.enums.category.${category}`
  return te(key) ? t(key) : category
}

/* ---- 1. API Key 豁免 ---- */

const keyRows = ref<GuardKeyPolicy[]>([])
const keyTotal = ref(0)
const keyPage = ref(1)
const keyPageSize = ref(DEFAULT_TABLE_PAGE_SIZE)
const keyLoading = ref(false)
const keyError = ref('')
/** 只有最新一次请求可以写状态。 */
let keySeq = 0

const keyColumns = computed<Column[]>(() => [
  { key: 'api_key_id', label: t('guard.compliance.columns.apiKeyID') },
  { key: 'default_data_level', label: t('guard.compliance.columns.defaultLevel') },
  { key: 'exempt_mode', label: t('guard.compliance.columns.exemptMode') },
  { key: 'exempt_categories', label: t('guard.compliance.columns.categories') },
  { key: 'remark', label: t('guard.compliance.columns.remark') },
  { key: 'updated_at', label: t('guard.compliance.columns.updatedAt') },
  { key: 'actions', label: t('common.actions') }
])

async function loadKeyPolicies(): Promise<void> {
  const id = ++keySeq
  keyLoading.value = true
  keyError.value = ''
  try {
    const res = await listKeyPolicies(keyPage.value, keyPageSize.value)
    if (id !== keySeq) return
    keyRows.value = res.items
    keyTotal.value = res.total
  } catch (e) {
    if (id !== keySeq) return
    keyError.value = errorMessage(e)
  } finally {
    if (id === keySeq) keyLoading.value = false
  }
}

function onKeyPage(page: number): void {
  keyPage.value = page
  void loadKeyPolicies()
}
function onKeyPageSize(size: number): void {
  keyPageSize.value = size
  keyPage.value = 1
  void loadKeyPolicies()
}

const keyForm = reactive({
  open: false,
  editing: false,
  apiKeyID: '',
  defaultLevel: '1',
  exemptMode: 'none' as ExemptMode,
  categories: [] as string[],
  remark: '',
  saving: false,
  error: ''
})
const categoryDraft = ref('')

const exemptModeOptions = computed(() =>
  EXEMPT_MODES.map((mode) => ({ value: mode, label: t(`guard.compliance.exemptModes.${mode}`) }))
)

/** 密级下拉：完整中文说明，值仍是数字字符串。 */
const levelOptions = computed<SelectOption[]>(() =>
  DATA_LEVELS.map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelOptions.${level}`) }))
)

/** 按分类豁免时至少要有一个分类，否则保存按钮禁用。 */
const categoriesError = computed(() =>
  keyForm.exemptMode === 'category_exempt' && keyForm.categories.length === 0
    ? t('guard.compliance.keyForm.categoriesRequired')
    : ''
)

function openKeyForm(target: GuardKeyPolicy | null): void {
  keyForm.open = true
  keyForm.editing = target !== null
  keyForm.apiKeyID = target ? String(target.api_key_id) : ''
  keyForm.defaultLevel = String(target?.default_data_level ?? 1)
  keyForm.exemptMode = target?.exempt_mode ?? 'none'
  keyForm.categories = target ? [...target.exempt_categories] : []
  keyForm.remark = target?.remark ?? ''
  keyForm.error = ''
  categoryDraft.value = ''
}

function closeKeyForm(): void {
  keyForm.open = false
}

function addCategory(category: string): void {
  const value = category.trim()
  if (!value || keyForm.categories.includes(value)) return
  keyForm.categories.push(value)
}

function addCategoryDraft(): void {
  addCategory(categoryDraft.value)
  categoryDraft.value = ''
}

function removeCategory(category: string): void {
  keyForm.categories = keyForm.categories.filter((item) => item !== category)
}

async function saveKeyForm(): Promise<void> {
  if (keyForm.saving || categoriesError.value) return
  const apiKeyID = Number(keyForm.apiKeyID)
  const level = Number(keyForm.defaultLevel)
  if (!Number.isInteger(apiKeyID) || apiKeyID <= 0) return
  if (!Number.isInteger(level) || level < 1 || level > 7) return
  keyForm.saving = true
  keyForm.error = ''
  try {
    const input: GuardKeyPolicyInput = {
      default_data_level: level,
      exempt_mode: keyForm.exemptMode,
      exempt_categories: [...keyForm.categories],
      remark: keyForm.remark
    }
    await upsertKeyPolicy(apiKeyID, input)
    toast.success(t('guard.compliance.keyForm.saved'))
    keyForm.open = false
    await loadKeyPolicies()
  } catch (e) {
    keyForm.error = errorKey(e) === KEY_NOT_FOUND ? t('guard.compliance.keyForm.keyNotFound') : errorMessage(e)
  } finally {
    keyForm.saving = false
  }
}

const keyDelete = reactive({ open: false, target: null as GuardKeyPolicy | null })

function askDeleteKey(target: GuardKeyPolicy): void {
  keyDelete.target = target
  keyDelete.open = true
}

async function confirmDeleteKey(): Promise<void> {
  const target = keyDelete.target
  keyDelete.open = false
  if (!target) return
  try {
    await deleteKeyPolicy(target.api_key_id)
    // 没有专门的「已删除」文案：列表刷新本身就是反馈。
    await loadKeyPolicies()
  } catch (e) {
    keyError.value = errorMessage(e)
  }
}

/* ---- 2. 供应商账号合规属性 ---- */

const accountRows = ref<ProviderAccount[]>([])
const accountTotal = ref(0)
const accountPage = ref(1)
const accountPageSize = ref(DEFAULT_TABLE_PAGE_SIZE)
const accountSearch = ref('')
const accountLoading = ref(false)
const accountError = ref('')
/** 503 GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE：账号服务未接入，整张卡片只读。 */
const accountUnavailable = ref(false)
let accountSeq = 0

const accountColumns = computed<Column[]>(() => [
  { key: 'name', label: t('guard.compliance.accountColumns.account') },
  { key: 'platform', label: t('guard.compliance.accountColumns.platform') },
  { key: 'id', label: t('guard.compliance.accountColumns.id') },
  { key: 'max_level', label: t('guard.compliance.accountColumns.maxLevel') },
  { key: 'internal', label: t('guard.compliance.accountColumns.internal') },
  { key: 'actions', label: t('guard.compliance.accountColumns.actions') }
])

/** 当前页账号的合规属性：'loading' / 'error' 是占位态，读到后换成真实值。 */
const compliance = ref<Record<number, GuardAccountCompliance | 'loading' | 'error'>>({})

function complianceOf(id: number): GuardAccountCompliance | 'loading' | 'error' | undefined {
  return compliance.value[id]
}

/** 并发读当前页每个账号的合规属性；离开当前页的缓存顺手清掉。 */
async function loadCompliance(rows: ProviderAccount[]): Promise<void> {
  const ids = new Set(rows.map((row) => row.id))
  for (const key of Object.keys(compliance.value)) {
    if (!ids.has(Number(key))) delete compliance.value[Number(key)]
  }
  await Promise.all(
    rows.map(async (row) => {
      compliance.value[row.id] = 'loading'
      try {
        compliance.value[row.id] = await getAccountCompliance(row.id)
      } catch (e) {
        // 503 账号服务未接入：整张卡片转只读，与弹窗里的处理保持一致
        if (errorKey(e) === ACCOUNT_STORE_UNAVAILABLE) accountUnavailable.value = true
        compliance.value[row.id] = 'error'
      }
    })
  )
}

async function loadAccounts(): Promise<void> {
  const id = ++accountSeq
  accountLoading.value = true
  accountError.value = ''
  try {
    const res = await listAccounts({
      page: accountPage.value,
      page_size: accountPageSize.value,
      search: accountSearch.value.trim()
    })
    if (id !== accountSeq) return
    accountRows.value = res.items
    accountTotal.value = res.total
    void loadCompliance(res.items)
  } catch (e) {
    if (id !== accountSeq) return
    accountError.value = errorMessage(e)
  } finally {
    if (id === accountSeq) accountLoading.value = false
  }
}

function onAccountSearch(): void {
  accountPage.value = 1
  void loadAccounts()
}
function onAccountPage(page: number): void {
  accountPage.value = page
  void loadAccounts()
}
function onAccountPageSize(size: number): void {
  accountPageSize.value = size
  accountPage.value = 1
  void loadAccounts()
}

const accountForm = reactive({
  open: false,
  account: null as ProviderAccount | null,
  maxLevel: '1',
  isInternal: false,
  configured: false,
  loading: false,
  saving: false,
  error: ''
})

/** 503 统一处理：置卡片级告警并禁用保存。 */
function noteAccountError(e: unknown): void {
  if (errorKey(e) === ACCOUNT_STORE_UNAVAILABLE) {
    accountUnavailable.value = true
    accountForm.error = t('guard.compliance.accountForm.unavailable')
    return
  }
  accountForm.error = errorMessage(e)
}

async function openAccountForm(account: ProviderAccount): Promise<void> {
  accountForm.open = true
  accountForm.account = account
  accountForm.maxLevel = '1'
  accountForm.isInternal = false
  accountForm.configured = false
  accountForm.error = ''
  accountForm.loading = true
  try {
    const compliance = await getAccountCompliance(account.id)
    accountForm.maxLevel = String(compliance.max_data_level || 1)
    accountForm.isInternal = compliance.is_internal === true
    accountForm.configured = compliance.configured === true
  } catch (e) {
    noteAccountError(e)
  } finally {
    accountForm.loading = false
  }
}

function closeAccountForm(): void {
  accountForm.open = false
}

async function saveAccountForm(): Promise<void> {
  const account = accountForm.account
  if (!account || accountForm.saving || accountUnavailable.value) return
  const level = Number(accountForm.maxLevel)
  if (!Number.isInteger(level) || level < 1 || level > 7) return
  accountForm.saving = true
  accountForm.error = ''
  try {
    const savedCompliance = await updateAccountCompliance(account.id, level, accountForm.isInternal)
    accountForm.maxLevel = String(savedCompliance.max_data_level || 1)
    accountForm.isInternal = savedCompliance.is_internal === true
    accountForm.configured = savedCompliance.configured === true
    // 返回值就是权威值：直接写回表格缓存，不再多发一次 GET。
    compliance.value[account.id] = savedCompliance
    toast.success(t('guard.compliance.accountForm.saved'))
    accountForm.open = false
  } catch (e) {
    noteAccountError(e)
  } finally {
    accountForm.saving = false
  }
}

onMounted(() => {
  void loadKeyPolicies()
  void loadAccounts()
})
</script>
