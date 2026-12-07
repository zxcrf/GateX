<template>
  <!--
    检测规则 (platform administrator): the rule store is a draft — nothing here reaches the gateway until a snapshot is
    published, so the tab says so first. A segmented switch picks the rule type (the four kinds read very differently),
    then the filter row, the table with row selection, and the two modals that write.
  -->
  <div class="space-y-3" data-test="guard-rules-tab">
    <GxAlert type="info" data-test="guard-rules-draft-hint">{{ t('guard.rules.draftHint') }}</GxAlert>

    <!-- 分段：规则类型独占这里，筛选栏里不再有类型下拉 -->
    <Segmented
      v-model="segment"
      :options="segmentOptions"
      :label="t('guard.rules.segmentLabel')"
      data-test="guard-rules-segments"
    />

    <!-- 词表分类卡：只在敏感词表分段出现，点一下按分类筛选，再点取消 -->
    <div v-if="segment === 'keyword'" class="space-y-2" data-test="guard-rules-category-cards">
      <p class="text-caption text-fg-muted">{{ t('guard.rules.categoryCardsHint') }}</p>
      <div class="flex flex-wrap gap-2">
        <button
          v-for="item in summary?.keyword_categories ?? []"
          :key="item.category"
          type="button"
          class="rounded-lg border px-3 py-2 text-left transition-colors"
          :class="filters.category === item.category
            ? 'border-brand-500 bg-brand-500/5'
            : 'border-border bg-surface hover:border-brand-500/40'"
          :aria-pressed="filters.category === item.category"
          :data-test="`guard-rules-category-${item.category}`"
          @click="toggleCategory(item.category)"
        >
          <span class="block text-body text-fg">{{ categoryLabel(item.category) }}</span>
          <span class="block text-caption tabular-nums text-fg-muted">{{ item.total }}</span>
        </button>
      </div>
    </div>

    <!-- 筛选栏：显式搜索，不再边打边查 -->
    <QueryFilter @search="search" @reset="reset">
      <QueryField :label="segment === 'keyword' ? t('guard.rules.searchWordlist') : t('guard.rules.filter.keyword')">
        <template #default="{ id }">
          <GxInput
            :id="id"
            v-model="filters.keyword"
            :placeholder="segment === 'keyword' ? t('guard.rules.searchWordlist') : t('guard.rules.filter.keyword')"
            :maxlength="MAX_RULE_KEYWORD"
            autocomplete="off"
            data-test="guard-rules-filter-keyword"
          />
        </template>
      </QueryField>
      <QueryField :label="t('guard.rules.filter.action')">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="filters.action"
            :options="actionOptions"
            :searchable="false"
            :aria-label="t('guard.rules.filter.action')"
            data-test="guard-rules-filter-action"
            @update:model-value="(v) => (filters.action = v as Action | '')"
          />
        </template>
      </QueryField>
      <QueryField :label="t('guard.rules.filter.enabled')">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="filters.enabled"
            :options="enabledOptions"
            :searchable="false"
            :aria-label="t('guard.rules.filter.enabled')"
            data-test="guard-rules-filter-enabled"
            @update:model-value="(v) => (filters.enabled = v as boolean | '')"
          />
        </template>
      </QueryField>
      <QueryField :label="t('guard.rules.filter.dataLevel')" :active="filters.data_level !== ''">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="filters.data_level"
            :options="levelOptions"
            :searchable="false"
            :aria-label="t('guard.rules.filter.dataLevel')"
            data-test="guard-rules-filter-data-level"
            @update:model-value="(v) => (filters.data_level = v as number | '')"
          />
        </template>
      </QueryField>
      <template #more>
        <QueryField v-if="segment !== 'keyword'" :label="t('guard.rules.categoryFilter')" :active="!!filters.category">
          <template #default="{ id }">
            <GxSelect
              :id="id"
              :model-value="filters.category"
              :options="categoryFilterOptions"
              :searchable="false"
              :aria-label="t('guard.rules.categoryFilter')"
              data-test="guard-rules-filter-category"
              @update:model-value="(v) => (filters.category = String(v ?? ''))"
            />
          </template>
        </QueryField>
      </template>
      <template #extra>
        <GxButton data-test="guard-rules-import" @click="importOpen = true">{{ t('guard.rules.import') }}</GxButton>
        <GxButton variant="primary" data-test="guard-rules-create" @click="openCreate">{{ createLabel }}</GxButton>
      </template>
    </QueryFilter>

    <!-- 工具栏：选中后出现批量删除；词表分段选中分类后出现按分类启停 -->
    <div v-if="selectedKeys.length > 0 || showCategoryToggle" class="flex flex-wrap items-center gap-2">
      <template v-if="selectedKeys.length > 0">
        <span class="text-caption text-fg-muted" data-test="guard-rules-selected">
          {{ t('guard.rules.selected', { n: selectedKeys.length }) }}
        </span>
        <GxButton
          danger
          :disabled="!canBatchDelete"
          :title="batchDeleteBlockedReason || undefined"
          data-test="guard-rules-batch-delete"
          @click="openBatchDelete"
        >
          {{ t('guard.rules.batchDelete') }}
        </GxButton>
        <span v-if="batchDeleteBlockedReason" class="text-caption text-danger-600" data-test="guard-rules-batch-delete-hint">
          {{ batchDeleteBlockedReason }}
        </span>
      </template>
      <template v-if="showCategoryToggle">
        <span class="text-caption text-fg-muted" data-test="guard-rules-category-toggle-label">
          {{ t('guard.rules.categoryToggle.label', { category: categoryLabel(filters.category) }) }}
        </span>
        <GxButton :loading="categoryToggling" data-test="guard-rules-category-toggle" @click="askCategoryToggle">
          {{ categoryAllEnabled ? t('guard.rules.categoryToggle.disable') : t('guard.rules.categoryToggle.enable') }}
        </GxButton>
      </template>
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="guard-rules-table">
      <GxDataTable
        v-model:selected-keys="selectedKeys"
        :columns="columns"
        :data="items"
        :loading="loading"
        row-key="id"
        selectable
      >
        <!-- 内置识别器：中文名 + 一句话说明；正则规则：名称 + 锚点标签 + 正则预览 -->
        <template #cell-name="{ row }">
          <div v-if="segment === 'builtin'" class="min-w-0">
            <p class="font-medium text-fg">{{ detectorName(row as GuardRule) }}</p>
            <p class="text-caption text-fg-muted">{{ detectorDesc(row as GuardRule) }}</p>
          </div>
          <div v-else class="min-w-0">
            <p class="font-medium text-fg">{{ row.name }}</p>
            <div class="mt-1 flex flex-wrap items-center gap-1">
              <GxTag v-if="row.anchor_prefix" tone="brand">{{ row.anchor_prefix }}</GxTag>
              <code class="font-mono text-caption text-fg-muted" :title="row.pattern">{{ preview(row.pattern) }}</code>
            </div>
          </div>
        </template>
        <template #cell-category="{ row }">{{ row.category ? categoryLabel(row.category) : t('guard.common.none') }}</template>
        <template #cell-pattern="{ row }">
          <span :title="row.pattern" data-test="guard-rules-pattern">{{ preview(row.pattern) }}</span>
        </template>
        <template #cell-action="{ row }">{{ t(`guard.enums.action.${row.action}`) }}</template>
        <template #cell-data_level="{ row }">
          <!-- 内容合规类规则不参与定密：显示 — 并说明原因，不显示一个恒为 1 的假密级 -->
          <span
            v-if="isContentModerationCategory(row.category)"
            :title="t('guard.common.levelNotApplicable')"
            data-test="guard-rules-level"
          >{{ t('guard.common.none') }}</span>
          <span v-else :title="t(`guard.enums.dataLevelOptions.${row.data_level}`)" data-test="guard-rules-level">{{ t('guard.common.level', { level: row.data_level }) }}</span>
        </template>
        <template #cell-priority="{ row }"><span class="tabular-nums">{{ row.priority }}</span></template>
        <template #cell-remark="{ row }">{{ row.remark || t('guard.common.none') }}</template>
        <template #cell-enabled="{ row }">
          <GxToggle
            :model-value="row.enabled"
            :disabled="toggling.has(row.id)"
            :aria-label="row.enabled ? t('guard.rules.filter.enabledOnly') : t('guard.rules.filter.disabledOnly')"
            :data-test="`guard-rules-toggle-${row.id}`"
            @update:model-value="(v) => toggleEnabled(row as GuardRule, v)"
          />
        </template>
        <template #cell-updated_at="{ row }">
          <span class="tabular-nums">{{ formatDateTime(row.updated_at) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <div class="flex items-center justify-end gap-1">
            <GxButton variant="text" size="sm" :data-test="`guard-rules-edit-${row.id}`" @click="openEdit(row as GuardRule)">
              {{ t('guard.common.edit') }}
            </GxButton>
            <GxButton
              v-if="segment === 'keyword'"
              variant="text"
              size="sm"
              :data-test="`guard-rules-whitelist-${row.id}`"
              @click="addWhitelist(row as GuardRule)"
            >
              {{ t('guard.rules.addWhitelist') }}
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              danger
              :disabled="row.rule_type === 'builtin'"
              :title="row.rule_type === 'builtin' ? t('guard.rules.builtinProtected') : undefined"
              :data-test="`guard-rules-delete-${row.id}`"
              @click="askDelete(row as GuardRule)"
            >
              {{ t('guard.common.delete') }}
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty
            :error="error"
            :filtered="filtered"
            :title="segment === 'keyword' ? t('guard.rules.wordlistEmpty') : t('guard.rules.empty')"
            @retry="load"
            @reset="reset"
          />
        </template>
      </GxDataTable>
      <GxPagination
        v-if="total > 0"
        :total="total"
        :page="page"
        :page-size="pageSize"
        @update:page="onPage"
        @update:page-size="onPageSize"
      />
    </div>

    <GuardRuleModal v-model:show="ruleModalOpen" :rule="editing" :prefill="prefill" @saved="onSaved" />
    <GuardBatchImportModal v-model:show="importOpen" @imported="onImported" />

    <!-- 单条删除 -->
    <GxConfirmDialog
      :show="!!deleteTarget"
      danger
      :title="t('guard.rules.deleteConfirm')"
      :message="t('guard.rules.deleteConfirmBody')"
      :confirm-text="t('guard.common.delete')"
      :cancel-text="t('guard.common.cancel')"
      @confirm="confirmDelete"
      @cancel="deleteTarget = null"
    />

    <!-- 按分类启停：只改草稿，正文必须说清「还要点发布生效」 -->
    <GxConfirmDialog
      :show="categoryConfirmOpen"
      :title="categoryAllEnabled ? t('guard.rules.categoryToggle.confirmTitleDisable') : t('guard.rules.categoryToggle.confirmTitleEnable')"
      :message="categoryConfirmMessage"
      :confirm-text="categoryAllEnabled ? t('guard.rules.categoryToggle.disable') : t('guard.rules.categoryToggle.enable')"
      :cancel-text="t('guard.common.cancel')"
      @confirm="confirmCategoryToggle"
      @cancel="categoryConfirmOpen = false"
    />

    <!-- 批量删除：正文按是否排除了内置规则切换 -->
    <GxConfirmDialog
      :show="batchConfirmOpen"
      danger
      :title="t('guard.rules.batchDeleteConfirm')"
      :message="batchMessage"
      :confirm-text="t('guard.common.delete')"
      :cancel-text="t('guard.common.cancel')"
      @confirm="confirmBatchDelete"
      @cancel="batchConfirmOpen = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import {
  DATA_LEVELS,
  RULE_FILTER_CATEGORIES,
  MAX_BATCH_DELETE,
  MAX_RULE_KEYWORD,
  RULE_ACTIONS,
  batchDeleteRules,
  deleteRule,
  getRulesSummary,
  isContentModerationCategory,
  listRules,
  updateRule,
  updateRuleCategoryStatus,
  type Action,
  type GuardRule,
  type GuardRuleInput,
  type GuardRulesSummary,
  type RuleType
} from '@/api/guard'
import { errorMessage } from '@/api/errors'
import {
  GxAlert,
  GxButton,
  GxConfirmDialog,
  GxDataTable,
  GxInput,
  GxPagination,
  GxSelect,
  GxTag,
  GxToggle,
  useToast,
  type Column
} from '@/components/base'
import { QueryField, QueryFilter, Segmented, TableEmpty, formatDateTime } from '@/components/house'
import GuardRuleModal from './GuardRuleModal.vue'
import GuardBatchImportModal from './GuardBatchImportModal.vue'

const emit = defineEmits<{ (e: 'dirty'): void }>()

const { t, te } = useI18n()
const toast = useToast()

/** 内容列截断长度：表格里只给一眼能认出的前缀，完整内容在 title 里。 */
const PATTERN_PREVIEW = 40


/** 分段：规则类型。四类规则读法差别太大，用分段而不是一个下拉。 */
const segment = ref<RuleType>('builtin')

const filters = reactive<{
  rule_type: RuleType | ''
  category: string
  action: Action | ''
  data_level: number | ''
  enabled: boolean | ''
  keyword: string
}>({ rule_type: 'builtin', category: '', action: '', data_level: '', enabled: '', keyword: '' })

const items = ref<GuardRule[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const error = ref('')
const selectedKeys = ref<Array<string | number>>([])

/** 分段计数与词表分类卡的数据；读失败只是没有计数，不影响列表。 */
const summary = ref<GuardRulesSummary | null>(null)

/** 正在切换的行 id：防重复点击。 */
const toggling = ref(new Set<number>())

const ruleModalOpen = ref(false)
const editing = ref<GuardRule | null>(null)
/** 「加白名单」预填：新建时覆盖表单初值。 */
const prefill = ref<Partial<GuardRuleInput> | null>(null)
const importOpen = ref(false)
const deleteTarget = ref<GuardRule | null>(null)
const batchConfirmOpen = ref(false)
const categoryConfirmOpen = ref(false)
/** 正在按分类启停：防重复点击。 */
const categoryToggling = ref(false)

const segmentOptions = computed(() => [
  { value: 'builtin' as RuleType, label: t('guard.rules.segments.builtin'), count: summary.value?.by_type.builtin.total },
  { value: 'regex' as RuleType, label: t('guard.rules.segments.regex'), count: summary.value?.by_type.regex.total },
  { value: 'keyword' as RuleType, label: t('guard.rules.segments.keyword'), count: summary.value?.by_type.keyword.total },
  { value: 'whitelist' as RuleType, label: t('guard.rules.segments.whitelist'), count: summary.value?.by_type.whitelist.total }
])

const createLabel = computed(() => (segment.value === 'keyword' ? t('guard.rules.addWord') : t('guard.rules.create')))

const actionOptions = computed(() => [
  { value: '', label: t('guard.rules.filter.all') },
  ...RULE_ACTIONS.map((action) => ({ value: action, label: t(`guard.enums.action.${action}`) }))
])
/** 分类筛选：只列运维会手选的那几类，全部有中文名。 */
const categoryFilterOptions = computed(() => [
  { value: '', label: t('guard.rules.filter.all') },
  ...RULE_FILTER_CATEGORIES.map((category) => ({ value: category, label: t(`guard.enums.category.${category}`) }))
])
const levelOptions = computed(() => [
  { value: '', label: t('guard.rules.filter.all') },
  ...DATA_LEVELS.map((level) => ({ value: level, label: t(`guard.enums.dataLevelShort.${level}`) }))
])
const enabledOptions = computed(() => [
  { value: '', label: t('guard.rules.filter.all') },
  { value: true, label: t('guard.rules.filter.enabledOnly') },
  { value: false, label: t('guard.rules.filter.disabledOnly') }
])

/** 四类规则各有各的列：内置看识别器，词表看词条，白名单看备注。 */
const columns = computed<Column[]>(() => {
  const category: Column = { key: 'category', label: t('guard.rules.columns.category'), width: 110 }
  const action: Column = { key: 'action', label: t('guard.rules.columns.action'), width: 96 }
  const level: Column = { key: 'data_level', label: t('guard.rules.columns.level'), width: 80 }
  const priority: Column = { key: 'priority', label: t('guard.rules.columns.priority'), width: 88 }
  const enabled: Column = { key: 'enabled', label: t('guard.rules.columns.enabled'), width: 88 }
  const updatedAt: Column = { key: 'updated_at', label: t('guard.rules.columns.updatedAt'), width: 168 }
  const actions: Column = { key: 'actions', label: t('guard.rules.columns.actions') }

  if (segment.value === 'builtin') {
    return [
      { key: 'name', label: t('guard.rules.detectorColumn') },
      category,
      action,
      level,
      priority,
      enabled,
      updatedAt,
      actions
    ]
  }
  if (segment.value === 'regex') {
    return [{ key: 'name', label: t('guard.rules.columns.name') }, category, action, level, priority, enabled, updatedAt, actions]
  }
  if (segment.value === 'keyword') {
    return [
      { key: 'pattern', label: t('guard.rules.columns.wordlist') },
      category,
      action,
      level,
      enabled,
      updatedAt,
      actions
    ]
  }
  return [
    { key: 'pattern', label: t('guard.rules.columns.wordlist') },
    category,
    { key: 'remark', label: t('guard.rules.columns.remark') },
    enabled,
    updatedAt,
    actions
  ]
})

/** 当前页里的内置规则 id：批量删除前必须把它们排除掉。 */
const builtinIds = computed(() => new Set(items.value.filter((r) => r.rule_type === 'builtin').map((r) => r.id)))
const deletable = computed(() => selectedKeys.value.filter((id) => !builtinIds.value.has(Number(id))))
const canBatchDelete = computed(() => deletable.value.length > 0 && deletable.value.length <= MAX_BATCH_DELETE)
/** 不能批量删除时给出的原因（全部是内置规则）。 */
const batchDeleteBlockedReason = computed(() => {
  if (selectedKeys.value.length === 0) return ''
  if (deletable.value.length === 0) return t('guard.rules.batchDeleteAllBuiltin')
  if (deletable.value.length > MAX_BATCH_DELETE) {
    return t('guard.rules.batchDeleteTooMany', { max: MAX_BATCH_DELETE, n: deletable.value.length })
  }
  return ''
})
const batchMessage = computed(() => {
  const excluded = selectedKeys.value.length - deletable.value.length
  return excluded > 0
    ? t('guard.rules.batchDeleteExcluded', { n: excluded, m: deletable.value.length })
    : t('guard.rules.batchDeleteBody', { n: deletable.value.length })
})

/**
 * 词表分类卡选中后出现的按分类启停按钮：只在词表分段、且选中了某个分类时出现。
 * 状态取自 summary.keyword_categories —— 该分类下全部启用时按钮是「停用本分类」，
 * 否则（含计数读不到）是「启用本分类」。
 */
const showCategoryToggle = computed(() => segment.value === 'keyword' && !!filters.category)
const categorySummary = computed(
  () => summary.value?.keyword_categories.find((item) => item.category === filters.category) ?? null
)
const categoryAllEnabled = computed(
  () =>
    !!categorySummary.value &&
    categorySummary.value.total > 0 &&
    categorySummary.value.enabled >= categorySummary.value.total
)
const categoryConfirmMessage = computed(() =>
  categoryAllEnabled.value
    ? t('guard.rules.categoryToggle.confirmBodyDisable', { category: categoryLabel(filters.category) })
    : t('guard.rules.categoryToggle.confirmBodyEnable', { category: categoryLabel(filters.category) })
)

/** 有筛选条件时空态说「没有符合条件的」，而不是「还没有规则」。 */
const filtered = computed(
  () =>
    !!filters.keyword ||
    filters.action !== '' ||
    filters.enabled !== '' ||
    filters.data_level !== '' ||
    !!filters.category
)

function preview(pattern: string): string {
  if (!pattern) return t('guard.common.none')
  return pattern.length > PATTERN_PREVIEW ? `${pattern.slice(0, PATTERN_PREVIEW)}…` : pattern
}

/** 分类是自由文本（词表导入写 content_* 系列），未知分类回退显示原值。 */
function categoryLabel(category: string): string {
  const key = `guard.enums.category.${category}`
  return te(key) ? t(key) : category
}

/** 识别器显示中文名；后端新增的未知 code 回退为规则名。 */
function detectorName(rule: GuardRule): string {
  const key = `guard.enums.detectorNames.${rule.detector_code}`
  return te(key) ? t(key) : rule.name
}

function detectorDesc(rule: GuardRule): string {
  const key = `guard.enums.detectorDesc.${rule.detector_code}`
  return te(key) ? t(key) : ''
}

let controller: AbortController | null = null

/** 读一页规则；只有最新一次请求能写状态，旧请求被中止。 */
async function load(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  loading.value = true
  error.value = ''
  selectedKeys.value = []
  try {
    const res = await listRules(
      {
        page: page.value,
        page_size: pageSize.value,
        rule_type: filters.rule_type,
        category: filters.category.trim(),
        action: filters.action,
        data_level: filters.data_level,
        enabled: filters.enabled,
        keyword: filters.keyword.trim()
      },
      mine.signal
    )
    if (mine.signal.aborted) return
    items.value = res.items
    total.value = res.total
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    items.value = []
    total.value = 0
    error.value = errorMessage(e)
  } finally {
    if (controller === mine) {
      controller = null
      loading.value = false
    }
  }
}

/** 分段计数与词表分类卡：辅助信息，读失败不打断列表。 */
async function loadSummary(): Promise<void> {
  try {
    summary.value = await getRulesSummary()
  } catch {
    // 计数读不到就只显示分段名，不弹错
  }
}

/** 显式搜索：页码回到 1 再查。 */
function search(): void {
  page.value = 1
  void load()
}

/** 重置筛选：类型归分段管，这里不动它。 */
function reset(): void {
  filters.keyword = ''
  filters.action = ''
  filters.enabled = ''
  filters.data_level = ''
  filters.category = ''
  page.value = 1
  void load()
}

/** 点分类卡筛选，再点一次取消。 */
function toggleCategory(category: string): void {
  filters.category = filters.category === category ? '' : category
  page.value = 1
  void load()
}

// 切分段：类型跟着走，分类清空（词表分类与其它分段无关），页码回到 1。
watch(segment, (next) => {
  filters.rule_type = next
  filters.category = ''
  page.value = 1
  void load()
})

function onPage(next: number): void {
  page.value = next
  void load()
}

function onPageSize(next: number): void {
  pageSize.value = next
  page.value = 1
  void load()
}

function openCreate(): void {
  editing.value = null
  prefill.value = null
  ruleModalOpen.value = true
}

function openEdit(rule: GuardRule): void {
  editing.value = rule
  prefill.value = null
  ruleModalOpen.value = true
}

/** 一键消误报：把当前词条预填成一条白名单规则。 */
function addWhitelist(rule: GuardRule): void {
  editing.value = null
  prefill.value = {
    rule_type: 'whitelist',
    pattern: rule.pattern,
    name: t('guard.rules.whitelistName', { pattern: rule.pattern }),
    action: 'allow'
  }
  ruleModalOpen.value = true
}

/** 把一条规则还原成 GuardRuleInput（PUT 需要完整字段 + version 乐观锁）。 */
function toRuleInput(rule: GuardRule): GuardRuleInput {
  return {
    rule_type: rule.rule_type,
    category: rule.category,
    name: rule.name,
    pattern: rule.pattern,
    detector_code: rule.detector_code,
    anchor_prefix: rule.anchor_prefix,
    match_mode: rule.match_mode,
    action: rule.action,
    mask_style: rule.mask_style,
    mask_replacement: rule.mask_replacement,
    data_level: rule.data_level,
    priority: rule.priority,
    enabled: rule.enabled,
    remark: rule.remark,
    version: rule.version
  }
}

async function toggleEnabled(rule: GuardRule, next: boolean): Promise<void> {
  if (toggling.value.has(rule.id)) return
  toggling.value.add(rule.id)
  const before = rule.enabled
  rule.enabled = next
  try {
    const saved = await updateRule(rule.id, { ...toRuleInput(rule), enabled: next })
    // 服务端回传的是权威值：用它刷新 version，下一次切换才不会撞 409
    Object.assign(rule, saved)
    toast.success(t('guard.rules.toggleSaved'))
    emit('dirty')
    await loadSummary()
  } catch (e) {
    rule.enabled = before
    toast.error(t('guard.rules.toggleFailed', { message: errorMessage(e) }))
  } finally {
    toggling.value.delete(rule.id)
  }
}

/** 增删改之后：列表、计数都要重读，并告诉外层「有未发布变更」。 */
async function afterWrite(): Promise<void> {
  await load()
  await loadSummary()
  emit('dirty')
}

function onSaved(): void {
  void afterWrite()
}

function onImported(): void {
  void afterWrite()
}

function askDelete(rule: GuardRule): void {
  if (rule.rule_type === 'builtin') return
  deleteTarget.value = rule
}

async function confirmDelete(): Promise<void> {
  const target = deleteTarget.value
  deleteTarget.value = null
  if (!target) return
  try {
    await deleteRule(target.id)
    toast.success(t('guard.rules.deleted', { n: 1 }))
  } catch (e) {
    toast.error(errorMessage(e))
  }
  await afterWrite()
}

function openBatchDelete(): void {
  if (!canBatchDelete.value) return
  batchConfirmOpen.value = true
}

async function confirmBatchDelete(): Promise<void> {
  const ids = deletable.value.map(Number)
  batchConfirmOpen.value = false
  if (ids.length === 0) return
  try {
    const deleted = await batchDeleteRules(ids)
    toast.success(t('guard.rules.deleted', { n: deleted }))
  } catch (e) {
    toast.error(errorMessage(e))
  }
  await afterWrite()
}

/**
 * 按分类一键启停：只改草稿里该分类词表的 enabled，后端不自动发布，
 * 所以成功提示必须带「请点击右上角『发布生效』」，并刷新列表与统计卡。
 */
function askCategoryToggle(): void {
  if (!filters.category) return
  categoryConfirmOpen.value = true
}

async function confirmCategoryToggle(): Promise<void> {
  const category = filters.category
  const enabled = !categoryAllEnabled.value
  categoryConfirmOpen.value = false
  if (!category || categoryToggling.value) return
  categoryToggling.value = true
  try {
    const res = await updateRuleCategoryStatus(category, enabled)
    toast.success(
      enabled
        ? t('guard.rules.categoryToggle.doneEnabled', { category: categoryLabel(category), n: res.updated })
        : t('guard.rules.categoryToggle.doneDisabled', { category: categoryLabel(category), n: res.updated })
    )
    await afterWrite()
  } catch (e) {
    // 失败不静默：给出服务端原因，也不刷新（列表还是旧状态，刷新会掩盖失败）
    toast.error(t('guard.rules.categoryToggle.failed', { message: errorMessage(e) }))
  } finally {
    categoryToggling.value = false
  }
}

onMounted(() => {
  void load()
  void loadSummary()
})

onBeforeUnmount(() => {
  controller?.abort()
  controller = null
})
</script>
