<template>
  <!--
    规则表单 (platform administrator): one rule, created or edited. The fields follow GuardRuleInput and appear by
    rule_type / action; a builtin row keeps its type, detector and pattern and only exposes the tunables.
  -->
  <GxModal
    :show="show"
    :title="isEdit ? t('guard.ruleForm.editTitle') : t('guard.ruleForm.createTitle')"
    size="lg"
    @close="close"
  >
    <div class="space-y-3" data-test="guard-rule-modal">
      <GxAlert v-if="builtin" type="info" data-test="guard-rule-builtin-hint">{{ t('guard.rules.builtinHint') }}</GxAlert>
      <GxAlert v-if="error" type="error" data-test="guard-rule-error">{{ error }}</GxAlert>

      <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
        <div>
          <span class="gx-form-label">{{ t('guard.ruleForm.type') }}</span>
          <GxSelect
            :model-value="form.rule_type"
            :options="typeOptions"
            :searchable="false"
            :disabled="builtin"
            :aria-label="t('guard.ruleForm.type')"
            data-test="guard-rule-type"
            @update:model-value="(v) => onTypeChange(v as RuleType)"
          />
          <p class="gx-form-help">{{ t('guard.ruleForm.typeHint') }}</p>
        </div>

        <div>
          <GxInput
            v-model="form.category"
            :label="t('guard.ruleForm.category')"
            :hint="t('guard.ruleForm.categoryHint')"
            autocomplete="off"
            data-test="guard-rule-category"
          />
          <div class="mt-2 flex flex-wrap gap-1" data-test="guard-rule-category-shortcuts">
            <GxButton
              v-for="category in RULE_CATEGORIES"
              :key="category"
              size="sm"
              :disabled="form.category === category"
              :data-test="`guard-rule-category-${category}`"
              @click="form.category = category"
            >
              {{ t(`guard.enums.category.${category}`) }}
            </GxButton>
          </div>
        </div>

        <GxInput v-model="form.name" :label="t('guard.ruleForm.name')" autocomplete="off" data-test="guard-rule-name" />

        <div v-if="showDetector">
          <span class="gx-form-label">{{ t('guard.ruleForm.detectorCode') }}</span>
          <GxSelect
            :model-value="form.detector_code"
            :options="detectorOptions"
            :searchable="false"
            disabled
            :aria-label="t('guard.ruleForm.detectorCode')"
            data-test="guard-rule-detector"
          />
        </div>

        <div v-if="showPattern" class="md:col-span-2">
          <GxTextArea
            v-model="form.pattern"
            :label="t('guard.ruleForm.pattern')"
            :hint="t('guard.ruleForm.patternHint')"
            :rows="2"
            data-test="guard-rule-pattern"
          />
        </div>

        <div v-if="showAnchor" class="md:col-span-2">
          <GxInput
            v-model="form.anchor_prefix"
            :label="t('guard.ruleForm.anchorPrefix')"
            :hint="t('guard.rules.anchorHint')"
            autocomplete="off"
            data-test="guard-rule-anchor"
          />
        </div>

        <div v-if="showMatchMode">
          <span class="gx-form-label">{{ t('guard.ruleForm.matchMode') }}</span>
          <GxSelect
            :model-value="form.match_mode"
            :options="matchModeOptions"
            :searchable="false"
            :aria-label="t('guard.ruleForm.matchMode')"
            data-test="guard-rule-match-mode"
            @update:model-value="(v) => (form.match_mode = v as MatchMode)"
          />
        </div>

        <div>
          <span class="gx-form-label">{{ t('guard.ruleForm.action') }}</span>
          <GxSelect
            :model-value="form.action"
            :options="actionOptions"
            :searchable="false"
            :disabled="whitelist"
            :aria-label="t('guard.ruleForm.action')"
            data-test="guard-rule-action"
            @update:model-value="(v) => (form.action = v as Action)"
          />
          <p v-if="whitelist" class="gx-form-help" data-test="guard-rule-whitelist-hint">
            {{ t('guard.rules.whitelistForced') }}
          </p>
        </div>

        <div v-if="showMask">
          <span class="gx-form-label">{{ t('guard.ruleForm.maskStyle') }}</span>
          <GxSelect
            :model-value="form.mask_style"
            :options="maskStyleOptions"
            :searchable="false"
            :aria-label="t('guard.ruleForm.maskStyle')"
            data-test="guard-rule-mask-style"
            @update:model-value="(v) => (form.mask_style = v as MaskStyle)"
          />
        </div>

        <GxInput
          v-if="showMask"
          v-model="form.mask_replacement"
          :label="t('guard.ruleForm.maskReplacement')"
          :hint="t('guard.ruleForm.maskReplacementHint')"
          autocomplete="off"
          data-test="guard-rule-mask-replacement"
        />

        <div v-if="showLevel">
          <span class="gx-form-label">{{ t('guard.ruleForm.dataLevel') }}</span>
          <GxSelect
            :model-value="form.data_level"
            :options="levelOptions"
            :searchable="false"
            :aria-label="t('guard.ruleForm.dataLevel')"
            data-test="guard-rule-data-level"
            @update:model-value="(v) => (form.data_level = String(v ?? ''))"
          />
        </div>

        <!-- 内容合规类不参与定密：密级下拉的位置换成一句说明，提交时 data_level 固定 1 -->
        <div v-else-if="contentModeration && !whitelist" class="md:col-span-2" data-test="guard-rule-content-level-hint">
          <span class="gx-form-label">{{ t('guard.ruleForm.dataLevel') }}</span>
          <p class="gx-form-help">{{ t('guard.ruleForm.contentLevelHint') }}</p>
        </div>

        <GxInput
          v-if="showPriority"
          v-model="form.priority"
          type="number"
          inputmode="numeric"
          step="1"
          :label="t('guard.ruleForm.priority')"
          :hint="t('guard.ruleForm.priorityHint')"
          data-test="guard-rule-priority"
        />

        <div>
          <span class="gx-form-label">{{ t('guard.ruleForm.enabled') }}</span>
          <div class="flex min-h-ctl items-center">
            <GxToggle v-model="form.enabled" :aria-label="t('guard.ruleForm.enabled')" data-test="guard-rule-enabled" />
          </div>
        </div>

        <div class="md:col-span-2">
          <GxTextArea v-model="form.remark" :label="t('guard.ruleForm.remark')" :rows="2" data-test="guard-rule-remark" />
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <GxButton data-test="guard-rule-cancel" @click="close">{{ t('guard.common.cancel') }}</GxButton>
        <GxButton variant="primary" :loading="saving" data-test="guard-rule-save" @click="save">
          {{ t('guard.ruleForm.save') }}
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
  DETECTOR_CODES,
  EDITABLE_RULE_TYPES,
  MASK_STYLES,
  MATCH_MODES,
  RULE_TYPES,
  createRule,
  isContentModerationCategory,
  updateRule,
  type Action,
  type GuardRule,
  type GuardRuleInput,
  type MaskStyle,
  type MatchMode,
  type RuleType
} from '@/api/guard'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxInput, GxModal, GxSelect, GxTextArea, GxToggle, useToast, type SelectOption } from '@/components/base'

const props = defineProps<{
  show: boolean
  rule?: GuardRule | null
  /** 新建时的预填值（「加白名单」快捷入口）；编辑时忽略。 */
  prefill?: Partial<GuardRuleInput> | null
}>()
const emit = defineEmits<{ 'update:show': [show: boolean]; saved: [] }>()

const { t, te } = useI18n()
const toast = useToast()

/** 表单里的数字字段按输入框的字符串保存，提交时再转成数字。 */
interface FormState {
  rule_type: RuleType
  category: string
  name: string
  pattern: string
  detector_code: string
  anchor_prefix: string
  match_mode: MatchMode
  action: Action
  mask_style: MaskStyle
  mask_replacement: string
  data_level: string
  priority: string
  enabled: boolean
  remark: string
}

const form = reactive<FormState>({
  rule_type: 'keyword',
  category: 'general',
  name: '',
  pattern: '',
  detector_code: '',
  anchor_prefix: '',
  match_mode: 'auto',
  action: 'warn',
  mask_style: 'replace',
  mask_replacement: '',
  data_level: '1',
  priority: '100',
  enabled: true,
  remark: ''
})

const saving = ref(false)
const error = ref('')

const isEdit = computed(() => !!props.rule)
const builtin = computed(() => props.rule?.rule_type === 'builtin')
const whitelist = computed(() => form.rule_type === 'whitelist')
const showDetector = computed(() => form.rule_type === 'builtin')
const showAnchor = computed(() => form.rule_type === 'regex')
const showMask = computed(() => form.action === 'mask')
/** 内置识别器没有内容（pattern 恒为空），匹配方式也不参与它的判定。 */
const showPattern = computed(() => !builtin.value)
const showMatchMode = computed(() => !builtin.value)
/**
 * 内容合规类分类（`content_*` / `prompt_injection`）不参与 L1–L7 定密。
 * 分类是自由文本输入 + 快捷按钮，所以这里必须是 computed：`form.category` 一变，
 * `showLevel` 与提交时的固定值都跟着变，不需要额外的 watch。
 */
const contentModeration = computed(() => isContentModerationCategory(form.category.trim()))
/** 白名单只表达「放行」，密级与优先级对它没有意义，提交时固定为 1 / 100。 */
const showLevel = computed(() => !whitelist.value && !contentModeration.value)
const showPriority = computed(() => !whitelist.value)

/** 新建时只能选可创建的类型；内置规则由迁移预置。 */
const typeOptions = computed(() =>
  (builtin.value ? RULE_TYPES : EDITABLE_RULE_TYPES).map((type) => ({ value: type, label: t(`guard.enums.ruleType.${type}`) }))
)
/** 识别器显示中文名；后端新增的未知 code 回退为原始 code。 */
const detectorOptions = computed(() =>
  DETECTOR_CODES.map((code) => {
    const key = `guard.enums.detectorNames.${code}`
    return { value: code, label: te(key) ? t(key) : code }
  })
)
/**
 * 非白名单只给三种处置。allow 后端会拒绝（chk_guard_non_whitelist_action 是
 * `rule_type = 'whitelist' OR action <> 'allow'`）；shadow 是灰度观察用的，
 * 混在常规选项里容易被当成「告警」误选，所以默认不列。
 */
const NON_WHITELIST_ACTIONS: readonly Action[] = ['block', 'mask', 'warn']

const actionOptions = computed(() => {
  if (whitelist.value) {
    return [{ value: 'allow' as Action, label: t('guard.enums.action.allow') }]
  }
  const actions = [...NON_WHITELIST_ACTIONS]
  // 编辑一条已有的 shadow 规则时保留该项，否则它会被静默改成别的动作
  if (props.rule?.action === 'shadow') actions.push('shadow')
  return actions.map((action) => ({ value: action, label: t(`guard.enums.action.${action}`) }))
})
/** 密级下拉：完整中文说明，值仍是数字字符串。 */
const levelOptions = computed<SelectOption[]>(() =>
  DATA_LEVELS.map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelOptions.${level}`) }))
)
const maskStyleOptions = computed(() => MASK_STYLES.map((style) => ({ value: style, label: t(`guard.enums.maskStyle.${style}`) })))
const matchModeOptions = computed(() =>
  MATCH_MODES.map((mode) => ({
    value: mode,
    label: t(`guard.enums.matchMode.${mode}`)
  }))
)

/** 打开时用目标规则（或新建默认值）填表。 */
function fill(): void {
  const r = props.rule
  form.rule_type = r?.rule_type ?? 'keyword'
  form.category = r?.category ?? 'general'
  form.name = r?.name ?? ''
  form.pattern = r?.pattern ?? ''
  form.detector_code = r?.detector_code ?? ''
  form.anchor_prefix = r?.anchor_prefix ?? ''
  form.match_mode = r?.match_mode ?? 'auto'
  form.action = r?.action ?? 'warn'
  form.mask_style = r?.mask_style ?? 'replace'
  form.mask_replacement = r?.mask_replacement ?? ''
  form.data_level = String(r?.data_level ?? 1)
  form.priority = String(r?.priority ?? 100)
  form.enabled = r?.enabled ?? true
  form.remark = r?.remark ?? ''

  // 新建时的预填（「加白名单」）：只覆盖给了值的字段，其余保持默认。
  const p = props.rule ? null : props.prefill
  if (p) {
    if (p.rule_type !== undefined) form.rule_type = p.rule_type
    if (p.pattern !== undefined) form.pattern = p.pattern
    if (p.name !== undefined) form.name = p.name
    if (p.action !== undefined) form.action = p.action
    if (p.category !== undefined) form.category = p.category
  }

  error.value = ''
}

watch(
  () => props.show,
  (open) => {
    if (open) fill()
  },
  { immediate: true }
)

/** 白名单规则的处置固定为放行。 */
function onTypeChange(type: RuleType): void {
  form.rule_type = type
  if (type === 'whitelist') {
    form.action = 'allow'
  } else if (form.action === 'allow') {
    // 从白名单切回关键词/正则：allow 不再是合法动作，复位成默认的「放行并记录」
    form.action = 'warn'
  }
}

function close(): void {
  emit('update:show', false)
}

/** 密级 1–7、优先级取整：输入框里可能是空串或小数。 */
function toLevel(raw: string): number {
  const n = Math.trunc(Number(raw))
  if (!Number.isFinite(n)) return 1
  return Math.min(7, Math.max(1, n))
}

function toPriority(raw: string): number {
  const n = Math.trunc(Number(raw))
  return Number.isFinite(n) ? n : 0
}

function buildInput(): GuardRuleInput {
  return {
    rule_type: form.rule_type,
    category: form.category.trim(),
    name: form.name.trim(),
    pattern: form.pattern,
    detector_code: form.detector_code,
    anchor_prefix: form.anchor_prefix.trim(),
    match_mode: form.match_mode,
    action: whitelist.value ? 'allow' : form.action,
    mask_style: form.mask_style,
    mask_replacement: form.mask_replacement,
    // 白名单的密级与优先级在表单里是隐藏的，提交时钉死，避免沿用上一次编辑的残留值；
    // 内容合规类同理：不参与定密，data_level 恒为 1，不读隐藏字段的残留值。
    data_level: whitelist.value || contentModeration.value ? 1 : toLevel(form.data_level),
    priority: whitelist.value ? 100 : toPriority(form.priority),
    enabled: form.enabled,
    remark: form.remark
  }
}

async function save(): Promise<void> {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const input = buildInput()
    if (props.rule) await updateRule(props.rule.id, { ...input, version: props.rule.version })
    else await createRule(input)
    toast.success(t('guard.ruleForm.saved'))
    emit('saved')
    emit('update:show', false)
  } catch (e) {
    // 乐观锁冲突与正则编译失败各有专门文案，其余按错误码翻译。
    const key = errorKey(e)
    if (key === 'GATEX_GUARD_VERSION_CONFLICT') error.value = t('guard.ruleForm.versionConflict')
    else if (key === 'GATEX_GUARD_INVALID_REGEX') error.value = t('guard.ruleForm.invalidRegex')
    else error.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}
</script>
