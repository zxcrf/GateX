<template>
  <!--
    在线演练 (platform administrator): 用当前生效的快照试跑一段文本或附件，不写审计日志。
    结果里同时给出 ignore_enabled 与 policy_enabled 两个开关，避免把「演练强制检测」误读成线上已开启。
  -->
  <div class="space-y-4" data-test="guard-dry-run">
    <p class="text-caption text-fg-muted">{{ t('guard.dryRun.subtitle') }}</p>

    <form class="space-y-4" novalidate data-test="guard-dry-run-form" @submit.prevent="submit">
      <GxTextArea
        v-model="textModel"
        :label="t('guard.dryRun.text')"
        :hint="t('guard.dryRun.textHint')"
        :rows="6"
        :disabled="submitting"
        data-test="guard-dry-run-text"
      />

      <!-- 附件：动态增删，最多 MAX_DRY_RUN_ATTACHMENTS 条 -->
      <div class="space-y-2">
        <div class="flex items-center justify-between gap-2">
          <span class="gx-form-label !mb-0">{{ t('guard.dryRun.attachments') }}</span>
          <GxButton
            size="sm"
            :disabled="submitting || attachments.length >= MAX_DRY_RUN_ATTACHMENTS"
            data-test="guard-dry-run-add-attachment"
            @click="addAttachment"
          >
            {{ t('guard.dryRun.addAttachment') }}
          </GxButton>
        </div>
        <div v-for="(item, index) in attachments" :key="index" class="flex items-end gap-2">
          <GxInput
            v-model="item.filename"
            :label="t('guard.dryRun.filename')"
            :placeholder="t('guard.dryRun.filenamePlaceholder')"
            :disabled="submitting"
            :data-test="`guard-dry-run-attachment-filename-${index}`"
          />
          <GxInput
            v-model="item.mime_type"
            :label="t('guard.dryRun.mimeType')"
            :placeholder="t('guard.dryRun.mimeTypePlaceholder')"
            :disabled="submitting"
            :data-test="`guard-dry-run-attachment-mime-${index}`"
          />
          <GxButton
            size="sm"
            variant="text"
            :disabled="submitting"
            :aria-label="t('guard.common.delete')"
            :data-test="`guard-dry-run-attachment-remove-${index}`"
            @click="removeAttachment(index)"
          >
            {{ t('guard.common.delete') }}
          </GxButton>
        </div>
      </div>

      <!-- 高级参数：api_key_id 决定按哪个 Key 的豁免策略演练，header_level 是请求头密级 -->
      <div class="space-y-2">
        <p class="gx-form-label !mb-0">{{ t('guard.dryRun.advanced') }}</p>
        <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
          <GxInput
            v-model="apiKeyIDModel"
            type="number"
            inputmode="numeric"
            min="1"
            step="1"
            :label="t('guard.dryRun.apiKeyID')"
            :hint="t('guard.dryRun.apiKeyIDHint')"
            :disabled="submitting"
            data-test="guard-dry-run-api-key"
          />
          <div>
            <span class="gx-form-label">{{ t('guard.dryRun.headerLevel') }}</span>
            <GxSelect
              :model-value="headerLevel"
              :options="headerLevelOptions"
              :searchable="false"
              :disabled="submitting"
              :aria-label="t('guard.dryRun.headerLevel')"
              data-test="guard-dry-run-header-level"
              @update:model-value="(v) => (headerLevel = String(v ?? '0'))"
            />
            <p class="gx-form-help">{{ t('guard.dryRun.headerLevelHint') }}</p>
          </div>
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-end gap-2">
        <span v-if="empty" class="text-caption text-fg-muted" data-test="guard-dry-run-empty">
          {{ t('guard.dryRun.emptyInput') }}
        </span>
        <GxButton
          type="submit"
          variant="primary"
          :loading="submitting"
          :disabled="empty"
          data-test="guard-dry-run-submit"
        >
          {{ t('guard.dryRun.submit') }}
        </GxButton>
      </div>
      <p v-if="error" class="text-danger-600" data-test="guard-dry-run-error">{{ error }}</p>
    </form>

    <div v-if="result" class="space-y-3 border-t border-border pt-4" data-test="guard-dry-run-result">
      <GxAlert v-if="result.policy_enabled === false" type="warning" data-test="guard-dry-run-policy-disabled">
        {{ t('guard.dryRun.policyDisabled') }}
      </GxAlert>

      <!-- 两个开关一起看：演练忽略总开关，但线上是否开启要单独读 -->
      <div class="flex flex-wrap items-center gap-2">
        <GxTag :tone="result.ignore_enabled ? 'brand' : 'neutral'" data-test="guard-dry-run-ignore-enabled">
          {{ t('guard.dryRun.ignoreEnabled') }}: {{ result.ignore_enabled ? t('guard.common.yes') : t('guard.common.no') }}
        </GxTag>
        <GxTag :tone="result.policy_enabled ? 'success' : 'warning'" data-test="guard-dry-run-policy-enabled">
          {{ t('guard.policy.enabled') }}: {{ result.policy_enabled ? t('guard.common.yes') : t('guard.common.no') }}
        </GxTag>
      </div>

      <div class="grid grid-cols-2 gap-3 md:grid-cols-4">
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.finalAction') }}</p>
          <GxTag :tone="actionTone(result.final_action)" data-test="guard-dry-run-final-action">
            {{ t(`guard.enums.action.${result.final_action}`) }}
          </GxTag>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.dataLevel') }}</p>
          <p class="text-body text-fg" data-test="guard-dry-run-data-level">
            {{ t('guard.common.level', { level: result.data_level }) }}
          </p>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.sensitive') }}</p>
          <p class="text-body text-fg">{{ result.sensitive_content ? t('guard.common.yes') : t('guard.common.no') }}</p>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.attachmentHit') }}</p>
          <p class="text-body text-fg">{{ result.attachment_hit ? t('guard.common.yes') : t('guard.common.no') }}</p>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.exempt') }}</p>
          <p class="text-body text-fg">{{ exemptLabel }}</p>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.latency') }}</p>
          <p class="text-body tabular-nums text-fg">{{ formatNumber(result.latency_us) }} µs</p>
        </div>
        <div>
          <p class="gx-form-label">{{ t('guard.dryRun.snapshotVersion') }}</p>
          <p class="text-body tabular-nums text-fg">v{{ result.snapshot_version }}</p>
        </div>
      </div>

      <!-- 遮挡后的文本只读展示，复制按钮走剪贴板 -->
      <div v-if="result.masked === true" class="space-y-2" data-test="guard-dry-run-masked">
        <div class="flex items-center justify-between gap-2">
          <span class="gx-form-label !mb-0">{{ t('guard.dryRun.maskedText') }}</span>
          <GxButton size="sm" data-test="guard-dry-run-copy-masked" @click="copyMasked">
            {{ t('guard.dryRun.copyMasked') }}
          </GxButton>
        </div>
        <GxTextArea :model-value="maskedText" readonly :rows="6" />
      </div>

      <div class="space-y-2">
        <p class="gx-form-label !mb-0">{{ t('guard.dryRun.hits') }}</p>
        <div class="overflow-hidden rounded-lg border border-border bg-surface">
          <GxDataTable :columns="hitColumns" :data="hits" :column-settings="false">
            <template #cell-rule="{ row }">{{ row.rule_name }}</template>
            <template #cell-type="{ row }">{{ t(`guard.enums.ruleType.${row.rule_type}`) }}</template>
            <template #cell-category="{ row }">{{ categoryLabel(row.category) }}</template>
            <template #cell-action="{ row }">
              <GxTag :tone="actionTone(row.action)">{{ t(`guard.enums.action.${row.action}`) }}</GxTag>
            </template>
            <template #cell-level="{ row }">
              <!-- 单条规则的密级：内容合规类不参与定密，显示 —；演练结论的密级照常显示 -->
              <span
                v-if="isContentModerationCategory(row.category)"
                :title="t('guard.common.levelNotApplicable')"
                data-test="guard-dry-run-hit-level"
              >{{ t('guard.common.none') }}</span>
              <span v-else :title="t(`guard.enums.dataLevelOptions.${row.data_level}`)" data-test="guard-dry-run-hit-level">{{ t('guard.common.level', { level: row.data_level }) }}</span>
            </template>
            <template #cell-range="{ row }">
              <span class="tabular-nums">{{ row.offset }} + {{ row.length }}</span>
            </template>
            <template #cell-preview="{ row }">
              <code class="font-mono text-caption text-fg-muted">{{ row.preview }}</code>
            </template>
            <template #empty>
              <GxEmptyState :title="t('guard.dryRun.noHits')" />
            </template>
          </GxDataTable>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DATA_LEVELS,
  MAX_DRY_RUN_ATTACHMENTS,
  MAX_DRY_RUN_TEXT,
  dryRun,
  isContentModerationCategory,
  type Action,
  type GuardAttachmentMeta,
  type GuardDryRunResult
} from '@/api/guard'
import { errorMessage } from '@/api/errors'
import {
  GxAlert,
  GxButton,
  GxDataTable,
  GxEmptyState,
  GxInput,
  GxSelect,
  GxTag,
  GxTextArea,
  useToast,
  type Column,
  type SelectOption
} from '@/components/base'
import { copyText, formatNumber } from '@/components/house'

/**
 * 在线演练：POST /guard/dry-run 用当前生效的快照评估一段文本与附件，不写审计行。
 * 输入上限与后端一致（MAX_DRY_RUN_TEXT / MAX_DRY_RUN_ATTACHMENTS），超限在本地就截断，不发请求。
 */
const { t, te } = useI18n()
const toast = useToast()

/** 动作的语义色：放行绿、影子灰、告警黄、遮挡品牌色、硬过滤与阻断红。 */
const ACTION_TONES: Record<Action, 'neutral' | 'brand' | 'success' | 'warning' | 'danger'> = {
  allow: 'success',
  shadow: 'neutral',
  warn: 'warning',
  mask: 'brand',
  hard_filter: 'danger',
  block: 'danger'
}
const actionTone = (action: Action) => ACTION_TONES[action] ?? 'neutral'

/** 分类是自由文本（词表导入写 content_* 系列），未知分类回退显示原值。 */
function categoryLabel(category: string): string {
  const key = `guard.enums.category.${category}`
  return te(key) ? t(key) : category
}

/** 只保留数字：数字输入框可能被粘贴或输入法带出非数字字符。 */
const digitsOnly = (value: string): string => value.replace(/\D/g, '')

const text = ref('')
/** 文本上限按字符截断（GxTextArea 不转发 maxlength，只能在这里兜住）。 */
const textModel = computed({
  get: () => text.value,
  set: (value: string) => {
    text.value = value.slice(0, MAX_DRY_RUN_TEXT)
  }
})

const attachments = reactive<GuardAttachmentMeta[]>([])
function addAttachment(): void {
  if (attachments.length >= MAX_DRY_RUN_ATTACHMENTS) return
  attachments.push({ filename: '', mime_type: '' })
}
function removeAttachment(index: number): void {
  attachments.splice(index, 1)
}

const apiKeyID = ref('')
const apiKeyIDModel = computed({
  get: () => apiKeyID.value,
  set: (value: string) => {
    apiKeyID.value = digitsOnly(value)
  }
})

/** 0–7：0 表示不提供请求头密级。下拉只有这 8 个值，不需要再夹取。 */
const headerLevel = ref('0')
const headerLevelOptions = computed<SelectOption[]>(() =>
  [0, ...DATA_LEVELS].map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelOptions.${level}`) }))
)

const submitting = ref(false)
const error = ref('')
const result = ref<GuardDryRunResult | null>(null)

const empty = computed(() => text.value === '' && attachments.length === 0)
const hits = computed(() => result.value?.hits ?? [])
const maskedText = computed(() => result.value?.masked_text ?? '')
const exemptLabel = computed(() => {
  const mode = result.value?.exempt_applied
  return mode ? t(`guard.compliance.exemptModes.${mode}`) : t('guard.common.none')
})

const hitColumns = computed<Column[]>(() => [
  { key: 'rule', label: t('guard.dryRun.columns.rule') },
  { key: 'type', label: t('guard.dryRun.columns.type') },
  { key: 'category', label: t('guard.dryRun.columns.category') },
  { key: 'action', label: t('guard.dryRun.columns.action') },
  { key: 'level', label: t('guard.dryRun.columns.level') },
  { key: 'range', label: t('guard.dryRun.columns.range') },
  { key: 'preview', label: t('guard.dryRun.columns.preview') }
])

async function submit(): Promise<void> {
  if (empty.value || submitting.value) return
  submitting.value = true
  error.value = ''
  try {
    result.value = await dryRun({
      text: text.value,
      attachments: attachments.map((item) => ({ filename: item.filename, mime_type: item.mime_type })),
      api_key_id: apiKeyID.value === '' ? 0 : Number(apiKeyID.value),
      header_level: Number(headerLevel.value)
    })
  } catch (e) {
    result.value = null
    error.value = t('guard.dryRun.failed', { message: errorMessage(e) })
  } finally {
    submitting.value = false
  }
}

async function copyMasked(): Promise<void> {
  if (await copyText(maskedText.value)) toast.success(t('house.copy.copied'))
  else toast.error(t('house.copy.failed'))
}
</script>
