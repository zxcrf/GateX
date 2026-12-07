<template>
  <!--
    批量导入规则 (platform administrator): a pasted word list turned into keyword / whitelist rules, or a full JSON
    array. The server validates every row before it writes any, so a 400 names the offending row.
  -->
  <GxModal :show="show" :title="t('guard.importForm.title')" size="lg" @close="close">
    <div class="space-y-3" data-test="guard-import-modal">
      <!-- 导入方式 -->
      <div>
        <span class="gx-form-label">{{ t('guard.importForm.mode') }}</span>
        <div class="flex flex-wrap gap-1 border-b border-border">
          <button
            v-for="m in MODES"
            :key="m"
            type="button"
            class="px-3 py-2 text-body"
            :class="mode === m ? 'border-b-2 border-brand-500 font-medium text-fg' : 'text-fg-muted'"
            :data-test="`guard-import-mode-${m}`"
            @click="mode = m"
          >
            {{ t(MODE_LABEL[m]) }}
          </button>
        </div>
      </div>

      <!-- 粘贴词表 -->
      <template v-if="mode === 'lines'">
        <GxTextArea
          v-model="linesText"
          :label="t('guard.importForm.lines')"
          :hint="t('guard.importForm.linesHint')"
          :rows="8"
          data-test="guard-import-lines"
        />
        <p class="text-caption text-fg-muted" data-test="guard-import-lines-count">
          {{ t('guard.importForm.linesCount', { n: lineItems.length }) }}
        </p>

        <div class="space-y-3 border-t border-border pt-3">
          <p class="gx-form-label">{{ t('guard.importForm.common') }}</p>
          <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
            <div>
              <span class="gx-form-label">{{ t('guard.ruleForm.type') }}</span>
              <GxSelect
                :model-value="common.rule_type"
                :options="lineTypeOptions"
                :searchable="false"
                :aria-label="t('guard.ruleForm.type')"
                data-test="guard-import-rule-type"
                @update:model-value="(v) => (common.rule_type = v as 'keyword' | 'whitelist')"
              />
            </div>
            <div>
              <GxInput
                v-model="common.category"
                :label="t('guard.ruleForm.category')"
                :hint="t('guard.ruleForm.categoryHint')"
                autocomplete="off"
                data-test="guard-import-category"
              />
              <div class="mt-2 flex flex-wrap gap-1" data-test="guard-import-category-shortcuts">
                <GxButton
                  v-for="category in RULE_CATEGORIES"
                  :key="category"
                  size="sm"
                  :disabled="common.category === category"
                  :data-test="`guard-import-category-${category}`"
                  @click="common.category = category"
                >
                  {{ t(`guard.enums.category.${category}`) }}
                </GxButton>
              </div>
            </div>
            <div>
              <span class="gx-form-label">{{ t('guard.ruleForm.action') }}</span>
              <GxSelect
                :model-value="common.action"
                :options="actionOptions"
                :searchable="false"
                :disabled="common.rule_type === 'whitelist'"
                :aria-label="t('guard.ruleForm.action')"
                data-test="guard-import-action"
                @update:model-value="(v) => (common.action = v as Action)"
              />
              <p v-if="common.rule_type === 'whitelist'" class="gx-form-help">{{ t('guard.rules.whitelistForced') }}</p>
            </div>
            <div v-if="!contentModeration">
              <span class="gx-form-label">{{ t('guard.ruleForm.dataLevel') }}</span>
              <GxSelect
                :model-value="common.data_level"
                :options="levelOptions"
                :searchable="false"
                :aria-label="t('guard.ruleForm.dataLevel')"
                data-test="guard-import-data-level"
                @update:model-value="(v) => (common.data_level = String(v ?? ''))"
              />
            </div>
            <!-- 内容合规类不参与定密：密级下拉的位置换成一句说明，提交时 data_level 固定 1 -->
            <div v-else data-test="guard-import-content-level-hint">
              <span class="gx-form-label">{{ t('guard.ruleForm.dataLevel') }}</span>
              <p class="gx-form-help">{{ t('guard.ruleForm.contentLevelHint') }}</p>
            </div>
            <div>
              <span class="gx-form-label">{{ t('guard.ruleForm.matchMode') }}</span>
              <GxSelect
                :model-value="common.match_mode"
                :options="matchModeOptions"
                :searchable="false"
                :aria-label="t('guard.ruleForm.matchMode')"
                data-test="guard-import-match-mode"
                @update:model-value="(v) => (common.match_mode = v as MatchMode)"
              />
            </div>
          </div>
        </div>
      </template>

      <!-- 粘贴 JSON -->
      <template v-else>
        <GxTextArea
          v-model="jsonText"
          :label="t('guard.importForm.json')"
          :hint="t('guard.importForm.jsonHint', { max: MAX_BATCH_IMPORT })"
          :error="jsonError"
          :rows="12"
          data-test="guard-import-json"
        />
      </template>

      <GxAlert v-if="tooLarge" type="warning" data-test="guard-import-too-large">
        {{ t('guard.importForm.tooLarge', { max: MAX_BATCH_IMPORT, n: items.length }) }}
      </GxAlert>

      <GxAlert v-if="error" type="error" data-test="guard-import-error">{{ error }}</GxAlert>

      <GxAlert v-if="result" type="success" data-test="guard-import-success">
        <p>{{ t('guard.importForm.success', { inserted: result.inserted, updated: result.updated }) }}</p>
        <p class="text-caption">{{ t('guard.importForm.successHint') }}</p>
      </GxAlert>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <GxButton data-test="guard-import-cancel" @click="close">{{ t('guard.common.close') }}</GxButton>
        <GxButton variant="primary" :loading="submitting" :disabled="!canSubmit" data-test="guard-import-submit" @click="submit">
          {{ t('guard.importForm.submit') }}
        </GxButton>
      </div>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DATA_LEVELS,
  RULE_CATEGORIES,
  MASK_STYLES,
  MATCH_MODES,
  MAX_BATCH_IMPORT,
  RULE_ACTIONS,
  RULE_TYPES,
  batchImportRules,
  isContentModerationCategory,
  type Action,
  type GuardBatchResult,
  type GuardRuleInput,
  type MaskStyle,
  type MatchMode,
  type RuleType
} from '@/api/guard'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxInput, GxModal, GxSelect, GxTextArea, useToast, type SelectOption } from '@/components/base'

const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{ 'update:show': [show: boolean]; imported: [] }>()

const { t } = useI18n()
const toast = useToast()

const MODES = ['lines', 'json'] as const
type Mode = (typeof MODES)[number]
const MODE_LABEL: Record<Mode, string> = {
  lines: 'guard.importForm.modeLines',
  json: 'guard.importForm.modeJSON'
}

/** 词表模式能生成的两种规则：白名单与关键词。 */
const LINE_TYPES = ['keyword', 'whitelist'] as const

const mode = ref<Mode>('lines')
const linesText = ref('')
const jsonText = ref('')
const submitting = ref(false)
const error = ref('')
const result = ref<GuardBatchResult | null>(null)

/** 词表模式的公共字段。 */
const common = reactive<{
  rule_type: 'keyword' | 'whitelist'
  category: string
  action: Action
  data_level: string
  match_mode: MatchMode
}>({ rule_type: 'keyword', category: '', action: 'warn', data_level: '1', match_mode: 'auto' })

const lineTypeOptions = computed(() =>
  LINE_TYPES.map((type) => ({ value: type, label: t(`guard.enums.ruleType.${type}`) }))
)
/** 与规则表单同一套约束：白名单只有「放行」，其余类型只给阻断 / 遮挡 / 放行并记录。 */
const NON_WHITELIST_ACTIONS: readonly Action[] = ['block', 'mask', 'warn']

const actionOptions = computed(() => {
  const actions = common.rule_type === 'whitelist' ? (['allow'] as readonly Action[]) : NON_WHITELIST_ACTIONS
  return actions.map((action) => ({ value: action, label: t(`guard.enums.action.${action}`) }))
})
/** 切换规则类型时把 action 拉回合法值，否则白名单下会显示一个不在选项里的动作。 */
watch(
  () => common.rule_type,
  (type) => {
    if (type === 'whitelist') common.action = 'allow'
    else if (common.action === 'allow') common.action = 'warn'
  }
)

const matchModeOptions = computed(() =>
  MATCH_MODES.map((m) => ({
    value: m,
    // auto 有更具体的说明（纯英文按词边界、含中文按子串），其余走通用枚举名
    label: m === 'auto' ? t('guard.ruleForm.matchModeAuto') : t(`guard.enums.matchMode.${m}`)
  }))
)

/** 密级下拉：完整中文说明，值仍是数字字符串。 */
const levelOptions = computed<SelectOption[]>(() =>
  DATA_LEVELS.map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelOptions.${level}`) }))
)

/** 密级 1–7：输入框里可能是空串或小数。 */
function toLevel(raw: string): number {
  const n = Math.trunc(Number(raw))
  if (!Number.isFinite(n)) return 1
  return Math.min(7, Math.max(1, n))
}

/**
 * 内容合规类分类（`content_*` / `prompt_injection`）不参与 L1–L7 定密：
 * 词表模式下密级下拉隐藏，每条的 data_level 固定 1。JSON 模式不受影响——
 * 那是管理员手写的完整规则，data_level 原样透传，由后端归一化。
 */
const contentModeration = computed(() => isContentModerationCategory(common.category.trim()))

/** 每行一个词，空行忽略；公共字段套到每一条上。 */
const lineItems = computed<GuardRuleInput[]>(() => {
  const words = linesText.value
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line.length > 0)
  const level = contentModeration.value ? 1 : toLevel(common.data_level)
  return words.map((word) => ({
    rule_type: common.rule_type,
    category: common.category.trim(),
    name: word,
    pattern: word,
    detector_code: '',
    anchor_prefix: '',
    match_mode: common.match_mode,
    action: common.rule_type === 'whitelist' ? 'allow' : common.action,
    mask_style: 'replace' as MaskStyle,
    mask_replacement: '',
    data_level: level,
    priority: 100,
    enabled: true,
    remark: ''
  }))
})

/** 把 JSON 里的一条补成完整的 GuardRuleInput：缺字段按默认值，非法枚举回落到默认值。 */
function toInput(raw: unknown): GuardRuleInput {
  const r = (raw ?? {}) as Partial<GuardRuleInput>
  const pick = <T extends string>(value: unknown, allowed: readonly T[], fallback: T): T =>
    (allowed as readonly string[]).includes(String(value)) ? (value as T) : fallback
  return {
    rule_type: pick<RuleType>(r.rule_type, RULE_TYPES, 'keyword'),
    category: typeof r.category === 'string' ? r.category : '',
    name: typeof r.name === 'string' ? r.name : '',
    pattern: typeof r.pattern === 'string' ? r.pattern : '',
    detector_code: typeof r.detector_code === 'string' ? r.detector_code : '',
    anchor_prefix: typeof r.anchor_prefix === 'string' ? r.anchor_prefix : '',
    match_mode: pick<MatchMode>(r.match_mode, MATCH_MODES, 'auto'),
    action: pick<Action>(r.action, RULE_ACTIONS, 'warn'),
    mask_style: pick<MaskStyle>(r.mask_style, MASK_STYLES, 'replace'),
    mask_replacement: typeof r.mask_replacement === 'string' ? r.mask_replacement : '',
    data_level: typeof r.data_level === 'number' ? r.data_level : 1,
    priority: typeof r.priority === 'number' ? r.priority : 0,
    enabled: typeof r.enabled === 'boolean' ? r.enabled : true,
    remark: typeof r.remark === 'string' ? r.remark : ''
  }
}

const parsedJSON = computed<{ items: GuardRuleInput[]; error: string }>(() => {
  const text = jsonText.value.trim()
  if (!text) return { items: [], error: '' }
  try {
    const raw = JSON.parse(text) as unknown
    if (!Array.isArray(raw)) return { items: [], error: t('guard.importForm.invalidJSON') }
    return { items: raw.map(toInput), error: '' }
  } catch {
    return { items: [], error: t('guard.importForm.invalidJSON') }
  }
})

const jsonError = computed(() => (mode.value === 'json' ? parsedJSON.value.error : ''))
const items = computed<GuardRuleInput[]>(() => (mode.value === 'lines' ? lineItems.value : parsedJSON.value.items))
const tooLarge = computed(() => items.value.length > MAX_BATCH_IMPORT)
const canSubmit = computed(
  () => !submitting.value && items.value.length > 0 && !tooLarge.value && !jsonError.value
)

function close(): void {
  emit('update:show', false)
}

/** 每次打开都从空白开始，避免上一次的输入与结果留在表单里。 */
watch(
  () => props.show,
  (open) => {
    if (!open) return
    mode.value = 'lines'
    linesText.value = ''
    jsonText.value = ''
    error.value = ''
    result.value = null
    Object.assign(common, { rule_type: 'keyword', category: '', action: 'warn', data_level: '1', match_mode: 'auto' })
  }
)

async function submit(): Promise<void> {
  if (!canSubmit.value) return
  submitting.value = true
  error.value = ''
  result.value = null
  try {
    const res = await batchImportRules(items.value)
    result.value = res
    toast.success(t('guard.importForm.success', { inserted: res.inserted, updated: res.updated }))
    emit('imported')
  } catch (e) {
    // 400 GATEX_GUARD_INVALID_INPUT 的 message 带 `row N: ...` 行号，原样展示，不翻译成通用文案。
    if (errorKey(e) === 'GATEX_GUARD_INVALID_INPUT') {
      const raw = (e as { message?: string }).message
      error.value = raw && raw.trim() ? raw : errorMessage(e)
    } else {
      error.value = t('guard.importForm.failed', { message: errorMessage(e) })
    }
  } finally {
    submitting.value = false
  }
}
</script>
