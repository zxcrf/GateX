<template>
  <!--
    全局策略 (GET / PUT /gatex/admin/guard/policy)：总开关、分级阈值、附件识别与审计参数。
    表单字段与 GuardPolicyInput 一一对应；policy_version 是乐观锁，必须原样回传，否则服务端回 409。
    布局：4 项高频配置常驻可见，其余收进「高级配置」折叠区，避免 15 项全摊一屏。
  -->
  <div class="space-y-4" data-test="guard-policy-tab">
    <!-- 快速上手引导条：可关闭，关闭状态记在 localStorage，下次进来不再打扰 -->
    <div
      v-if="quickStartVisible"
      class="flex items-start justify-between gap-3 rounded-lg border border-brand-500/30 bg-brand-500/5 px-4 py-3"
      data-test="guard-policy-quick-start"
    >
      <p class="text-body text-fg">{{ t('guard.policy.quickStart') }}</p>
      <button
        type="button"
        class="shrink-0 rounded text-fg-muted transition-colors hover:text-fg"
        :aria-label="t('guard.policy.quickStartDismiss')"
        :title="t('guard.policy.quickStartDismiss')"
        data-test="guard-policy-quick-start-close"
        @click="dismissQuickStart"
      >
        ×
      </button>
    </div>

    <!-- 首次加载失败：没有可信的初值，只给重试，不渲染半张表单 -->
    <GxAlert v-if="loadError" type="warning" data-test="guard-policy-load-error">
      <span>{{ t('guard.policy.loadFailed', { message: loadError }) }}</span>
      <template #action>
        <GxButton size="sm" :loading="loading" data-test="guard-policy-retry" @click="load">{{ t('guard.common.retry') }}</GxButton>
      </template>
    </GxAlert>

    <!-- 409 版本冲突：表单基于旧版本，直接保存会覆盖他人的修改，所以只留「重新加载」这一条出路 -->
    <GxAlert v-if="conflict" type="warning" data-test="guard-policy-conflict">
      <span>{{ t('guard.policy.conflict') }}。{{ t('guard.policy.conflictHint') }}</span>
      <template #action>
        <GxButton size="sm" :loading="loading" data-test="guard-policy-reload" @click="load">{{ t('guard.policy.reload') }}</GxButton>
      </template>
    </GxAlert>

    <GxSkeleton v-if="!loaded && loading" height="320px" />

    <form v-else-if="loaded" class="space-y-4" novalidate data-test="guard-policy-form" @submit.prevent="save">
      <!-- 常用配置：默认展开，2×2 宽松网格，只放 4 个高频项 -->
      <section class="gx-card p-4" data-test="guard-policy-common">
        <CardHeader :title="t('guard.policy.common')" :subtitle="t('guard.policy.commonSubtitle')" />
        <div class="grid grid-cols-1 gap-x-6 gap-y-5 md:grid-cols-2">
          <div>
            <label for="guard-policy-enabled" class="gx-form-label">{{ t('guard.policy.enabled') }}</label>
            <div class="flex min-h-ctl items-center">
              <GxToggle
                id="guard-policy-enabled"
                v-model="draft.enabled"
                :aria-label="t('guard.policy.enabled')"
                data-test="guard-policy-enabled"
              />
            </div>
            <p class="gx-form-help">{{ t('guard.policy.enabledHint') }}</p>
          </div>
          <div>
            <label for="guard-policy-default-action" class="gx-form-label">{{ t('guard.policy.defaultAction') }}</label>
            <GxSelect
              id="guard-policy-default-action"
              :model-value="draft.sensitive_default_action"
              :options="sensitiveActionOptions"
              :searchable="false"
              :aria-label="t('guard.policy.defaultAction')"
              data-test="guard-policy-default-action"
              @update:model-value="(v) => (draft.sensitive_default_action = v as Action)"
            />
            <p class="gx-form-help">{{ t('guard.policy.defaultActionHint') }}</p>
          </div>
          <div>
            <label for="guard-policy-attachment-enabled" class="gx-form-label">{{ t('guard.policy.attachmentEnabled') }}</label>
            <div class="flex min-h-ctl items-center">
              <GxToggle
                id="guard-policy-attachment-enabled"
                v-model="draft.attachment_enabled"
                :aria-label="t('guard.policy.attachmentEnabled')"
                data-test="guard-policy-attachment-enabled"
              />
            </div>
            <p class="gx-form-help">{{ t('guard.policy.attachmentEnabledHint') }}</p>
          </div>
        </div>
        <div class="mt-5 flex flex-wrap items-center justify-end gap-3 border-t border-border pt-4">
          <p v-if="saveError" class="text-danger-600" data-test="guard-policy-save-error">{{ saveError }}</p>
          <GxButton type="submit" variant="primary" :loading="saving" :disabled="!valid" data-test="guard-policy-save">
            {{ t('guard.policy.save') }}
          </GxButton>
        </div>
      </section>

      <!-- 高级配置：默认折叠，点标题栏展开/收起；字段报错时自动展开，避免错误被折叠藏起来 -->
      <section class="gx-card p-4" data-test="guard-policy-advanced">
        <button
          type="button"
          class="flex w-full items-start justify-between gap-3 text-left"
          :aria-expanded="advancedOpen"
          :aria-label="advancedOpen ? t('guard.policy.collapse') : t('guard.policy.expand')"
          data-test="guard-policy-advanced-toggle"
          @click="advancedOpen = !advancedOpen"
        >
          <div class="min-w-0">
            <h3 class="gx-card-title">{{ t('guard.policy.advanced') }}</h3>
            <p class="gx-card-subtitle">{{ t('guard.policy.advancedSubtitle') }}</p>
          </div>
          <GxIcon :name="advancedOpen ? 'chevronUp' : 'chevronDown'" class="mt-1 shrink-0 text-icon" />
        </button>

        <div v-show="advancedOpen" class="mt-4 space-y-5" data-test="guard-policy-advanced-body">
          <!-- 分级与合规联动 -->
          <div class="space-y-3">
            <h3 class="gx-section-title">{{ t('guard.policy.grading') }}</h3>
            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <div>
                <label for="guard-policy-threshold" class="gx-form-label">{{ t('guard.policy.threshold') }}</label>
                <GxSelect
                  id="guard-policy-threshold"
                  :model-value="draft.sensitive_level_threshold"
                  :options="levelOptions"
                  :searchable="false"
                  :error="!!thresholdError"
                  :aria-label="t('guard.policy.threshold')"
                  data-test="guard-policy-threshold"
                  @update:model-value="(v) => (draft.sensitive_level_threshold = String(v ?? ''))"
                />
                <p class="gx-form-help">{{ t('guard.policy.thresholdHint') }}</p>
              </div>
              <div>
                <label for="guard-policy-recalculate" class="gx-form-label">{{ t('guard.policy.recalculate') }}</label>
                <div class="flex min-h-ctl items-center">
                  <GxToggle
                    id="guard-policy-recalculate"
                    v-model="draft.recalculate_level_after_mask"
                    :aria-label="t('guard.policy.recalculate')"
                    data-test="guard-policy-recalculate"
                  />
                </div>
                <p class="gx-form-help">{{ t('guard.policy.recalculateHint') }}</p>
              </div>
              <div>
                <label for="guard-policy-header-level-enabled" class="gx-form-label">{{ t('guard.policy.headerLevelEnabled') }}</label>
                <div class="flex min-h-ctl items-center">
                  <GxToggle
                    id="guard-policy-header-level-enabled"
                    v-model="draft.header_level_enabled"
                    :aria-label="t('guard.policy.headerLevelEnabled')"
                    data-test="guard-policy-header-level-enabled"
                  />
                </div>
                <p class="gx-form-help">{{ t('guard.policy.headerLevelEnabledHint') }}</p>
              </div>
              <!-- 请求头名称只在「信任请求头密级」开启时有意义，关掉就禁用，避免填了却不生效 -->
              <GxInput
                id="guard-policy-header-level-name"
                v-model="draft.header_level_name"
                :label="t('guard.policy.headerLevelName')"
                :disabled="!draft.header_level_enabled"
                data-test="guard-policy-header-level-name"
              />
            </div>
          </div>

          <!-- 附件识别 -->
          <div class="space-y-3 border-t border-border pt-4">
            <h3 class="gx-section-title">{{ t('guard.policy.attachment') }}</h3>
            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <div>
                <label for="guard-policy-attachment-action" class="gx-form-label">{{ t('guard.policy.attachmentAction') }}</label>
                <GxSelect
                  id="guard-policy-attachment-action"
                  :model-value="draft.attachment_config.action"
                  :options="sensitiveActionOptions"
                  :searchable="false"
                  :aria-label="t('guard.policy.attachmentAction')"
                  data-test="guard-policy-attachment-action"
                  @update:model-value="(v) => (draft.attachment_config.action = v as Action)"
                />
                <p class="gx-form-help">{{ t('guard.policy.attachmentActionHint') }}</p>
              </div>
              <div>
                <label for="guard-policy-attachment-level" class="gx-form-label">{{ t('guard.policy.attachmentLevel') }}</label>
                <GxSelect
                  id="guard-policy-attachment-level"
                  :model-value="draft.attachment_config.data_level"
                  :options="levelOptions"
                  :searchable="false"
                  :error="!!attachmentLevelError"
                  :aria-label="t('guard.policy.attachmentLevel')"
                  data-test="guard-policy-attachment-level"
                  @update:model-value="(v) => (draft.attachment_config.data_level = String(v ?? ''))"
                />
              </div>
            </div>

            <!-- 标签输入：回车添加、点 × 删除。MIME 前缀与扩展名都是自由词表，用标签比逗号分隔的文本框更不容易填错 -->
            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div>
                <label for="guard-policy-mime-input" class="gx-form-label">{{ t('guard.policy.mimePrefixes') }}</label>
                <div v-if="draft.attachment_config.mime_prefixes.length" class="mb-2 flex flex-wrap gap-1" data-test="guard-policy-mime-tags">
                  <GxTag
                    v-for="(tag, index) in draft.attachment_config.mime_prefixes"
                    :key="tag"
                    tone="neutral"
                    class="inline-flex items-center gap-1"
                  >
                    <span class="font-mono">{{ tag }}</span>
                    <button
                      type="button"
                      class="text-fg-muted hover:text-danger-600"
                      :aria-label="`${t('guard.common.delete')} ${tag}`"
                      :data-test="`guard-policy-mime-remove-${index}`"
                      @click="removeTag(draft.attachment_config.mime_prefixes, index)"
                    >
                      ×
                    </button>
                  </GxTag>
                </div>
                <GxInput
                  id="guard-policy-mime-input"
                  v-model="mimeInput"
                  :hint="t('guard.policy.mimePrefixesHint')"
                  data-test="guard-policy-mime-input"
                  @enter="addMime"
                />
              </div>
              <div>
                <label for="guard-policy-ext-input" class="gx-form-label">{{ t('guard.policy.extensions') }}</label>
                <div v-if="draft.attachment_config.extensions.length" class="mb-2 flex flex-wrap gap-1" data-test="guard-policy-ext-tags">
                  <GxTag
                    v-for="(tag, index) in draft.attachment_config.extensions"
                    :key="tag"
                    tone="neutral"
                    class="inline-flex items-center gap-1"
                  >
                    <span class="font-mono">{{ tag }}</span>
                    <button
                      type="button"
                      class="text-fg-muted hover:text-danger-600"
                      :aria-label="`${t('guard.common.delete')} ${tag}`"
                      :data-test="`guard-policy-ext-remove-${index}`"
                      @click="removeTag(draft.attachment_config.extensions, index)"
                    >
                      ×
                    </button>
                  </GxTag>
                </div>
                <GxInput
                  id="guard-policy-ext-input"
                  v-model="extInput"
                  :hint="t('guard.policy.extensionsHint')"
                  data-test="guard-policy-ext-input"
                  @enter="addExt"
                />
              </div>
            </div>
          </div>

          <!-- 阻断响应 -->
          <div class="space-y-3 border-t border-border pt-4">
            <h3 class="gx-section-title">{{ t('guard.policy.block') }}</h3>
            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <GxInput
                id="guard-policy-block-status"
                v-model="draft.block_http_status"
                type="number"
                inputmode="numeric"
                :min="BLOCK_STATUS_MIN"
                :max="BLOCK_STATUS_MAX"
                step="1"
                :label="t('guard.policy.blockStatus')"
                :hint="t('guard.policy.blockStatusHint')"
                :error="blockStatusError"
                data-test="guard-policy-block-status"
              />
              <GxInput
                id="guard-policy-block-message"
                v-model="draft.block_message"
                :label="t('guard.policy.blockMessage')"
                data-test="guard-policy-block-message"
              />
            </div>
          </div>

          <!-- 审计与保留期 -->
          <div class="space-y-3 border-t border-border pt-4">
            <h3 class="gx-section-title">{{ t('guard.policy.audit') }}</h3>
            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <GxInput
                id="guard-policy-sample-rate"
                v-model="draft.audit_sample_rate"
                type="number"
                inputmode="numeric"
                :min="SAMPLE_RATE_MIN"
                :max="SAMPLE_RATE_MAX"
                step="1"
                :label="t('guard.policy.sampleRate')"
                :hint="t('guard.policy.sampleRateHint')"
                :error="sampleRateError"
                data-test="guard-policy-sample-rate"
              />
              <GxInput
                id="guard-policy-retention-days"
                v-model="draft.audit_retention_days"
                type="number"
                inputmode="numeric"
                :min="RETENTION_MIN"
                :max="RETENTION_MAX"
                step="1"
                :label="t('guard.policy.retentionDays')"
                :hint="t('guard.policy.retentionDaysHint')"
                :error="retentionDaysError"
                data-test="guard-policy-retention-days"
              />
              <div>
                <label for="guard-policy-excerpt-mode" class="gx-form-label">{{ t('guard.policy.excerptMode') }}</label>
                <GxSelect
                  id="guard-policy-excerpt-mode"
                  :model-value="draft.audit_excerpt_mode"
                  :options="excerptModeOptions"
                  :searchable="false"
                  :error="!!excerptModeError"
                  :aria-label="t('guard.policy.excerptMode')"
                  data-test="guard-policy-excerpt-mode"
                  @update:model-value="(v) => (draft.audit_excerpt_mode = String(v ?? '') as GuardExcerptMode)"
                />
                <p class="gx-form-help" data-test="guard-policy-excerpt-mode-help">{{ excerptModeHint }}</p>
              </div>
            </div>

            <!--
              原始片段留存是默认档位，不是「危险开关」：这里只用一句话讲清代价（原文落库、管理员可展开、
              受保留天数约束），让选择变成知情选择，而不是恐吓。切到另外两档时这段提示不出现。
            -->
            <GxAlert v-if="draft.audit_excerpt_mode === 'raw_excerpt'" type="warning" data-test="guard-policy-excerpt-mode-risk">
              <span>{{ t('guard.policy.excerptModeRisk') }}</span>
            </GxAlert>
          </div>

          <!-- 展开高级参数后也要能直接保存，不必滚回上面的常用配置卡 -->
          <div class="flex flex-wrap items-center justify-end gap-3 border-t border-border pt-4">
            <p v-if="saveError" class="text-danger-600" data-test="guard-policy-save-error-advanced">{{ saveError }}</p>
            <GxButton type="submit" variant="primary" :loading="saving" :disabled="!valid" data-test="guard-policy-save-advanced">
              {{ t('guard.policy.save') }}
            </GxButton>
          </div>
        </div>
      </section>
    </form>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DATA_LEVELS,
  EXCERPT_MODES,
  SENSITIVE_ACTIONS,
  getPolicy,
  updatePolicy,
  type Action,
  type FailMode,
  type GuardExcerptMode,
  type GuardPolicy,
  type GuardPolicyInput
} from '@/api/guard'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxInput, GxSelect, GxSkeleton, GxTag, GxToggle, useToast, type SelectOption } from '@/components/base'
import { CardHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'

/**
 * 全局策略表单。服务端把「可编辑的一半」放在 GuardPolicyInput 里，policy_version 是乐观锁：
 * 表单加载时记下它，保存时原样回传，服务端据此判断这期间有没有别人改过。
 */
const emit = defineEmits<{ (e: 'saved'): void }>()

const { t } = useI18n()
const toast = useToast()

/** 服务端接受的区间（guard 包的校验常量，与后端保持一致）。 */
const LEVEL_MIN = 1
const LEVEL_MAX = 7
const BLOCK_STATUS_MIN = 400
const BLOCK_STATUS_MAX = 499
const SAMPLE_RATE_MIN = 0
const SAMPLE_RATE_MAX = 100
const RETENTION_MIN = 1
const RETENTION_MAX = 3650

/** 快速上手引导条的关闭状态：隐私模式下 localStorage 会抛异常，读写都要兜住，不能因此白屏。 */
const QUICK_START_KEY = 'gatex.guard.policy.quickStartDismissed'

function readQuickStartDismissed(): boolean {
  try {
    return window.localStorage.getItem(QUICK_START_KEY) === '1'
  } catch {
    return false
  }
}

const quickStartVisible = ref(!readQuickStartDismissed())

function dismissQuickStart(): void {
  quickStartVisible.value = false
  try {
    window.localStorage.setItem(QUICK_START_KEY, '1')
  } catch {
    // 存不下就只在本次会话里隐藏
  }
}

/**
 * 表单草稿。数字字段一律存字符串：GxInput 只回传字符串，存成 number 会在「清空重输」时
 * 把空串变成 0，用户看到的和实际提交的就不一致了。
 * `audit_excerpt_mode` 是字符串枚举，不是数字字段，按原样存。
 */
interface PolicyDraft {
  enabled: boolean
  fail_mode: FailMode
  sensitive_level_threshold: string
  sensitive_default_action: Action
  recalculate_level_after_mask: boolean
  header_level_enabled: boolean
  header_level_name: string
  pii_enabled: boolean
  attachment_enabled: boolean
  attachment_config: { mime_prefixes: string[]; extensions: string[]; action: Action; data_level: string }
  block_http_status: string
  block_message: string
  audit_sample_rate: string
  audit_retention_days: string
  audit_excerpt_mode: GuardExcerptMode
}

const draft = reactive<PolicyDraft>({
  enabled: true,
  fail_mode: 'fail_open',
  sensitive_level_threshold: '3',
  sensitive_default_action: 'warn',
  recalculate_level_after_mask: false,
  header_level_enabled: false,
  header_level_name: '',
  pii_enabled: true,
  attachment_enabled: false,
  attachment_config: { mime_prefixes: [], extensions: [], action: 'warn', data_level: '1' },
  block_http_status: '403',
  block_message: '',
  audit_sample_rate: '100',
  audit_retention_days: '90',
  audit_excerpt_mode: 'masked_context'
})

const policyVersion = ref(0)
const loaded = ref(false)
const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const saveError = ref('')
/** 409 GATEX_GUARD_VERSION_CONFLICT：表单基于旧版本，保存被拒。 */
const conflict = ref(false)

const mimeInput = ref('')
const extInput = ref('')

/** 密级下拉：完整中文说明，运维不用背 1–7 的含义。值仍是数字字符串，提交时转回数字。 */
const levelOptions = computed<SelectOption[]>(() =>
  DATA_LEVELS.map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelOptions.${level}`) }))
)

/** 敏感处置三选一：审计是固定前提，文案只区分对流量的路由与拦截动作，避免与规则表里的「放行并记录」混淆。 */
const sensitiveActionOptions = computed<SelectOption[]>(() =>
  SENSITIVE_ACTIONS.map((action) => ({ value: action, label: t(`guard.policy.sensitiveActions.${action}`) }))
)

/**
 * 审计留存模式三选一：`raw_excerpt` 是默认档位（去掉一个换一个的取舍写在文案里），
 * 选中后下方再补一句它到底存什么、代价是什么。
 */
const excerptModeOptions = computed<SelectOption[]>(() =>
  EXCERPT_MODES.map((mode) => ({ value: mode, label: t(`guard.policy.excerptModes.${mode}`) }))
)

const excerptModeHint = computed(() => t(`guard.policy.excerptModeHints.${draft.audit_excerpt_mode}`))

/** GxInput 只回传字符串：统一转成整数并校验区间，null 表示不合法。 */
function intInRange(text: string, min: number, max: number): number | null {
  const trimmed = String(text ?? '').trim()
  if (!/^\d+$/.test(trimmed)) return null
  const n = Number(trimmed)
  return n >= min && n <= max ? n : null
}

/** 提交时用：调用方已确认区间合法，这里只做字符串到数字的转换。 */
const toInt = (text: string): number => Number(String(text ?? '').trim())

// 字段错误复用各自的 hint 文案：它已经写明了合法区间，GxInput 的 error 还会把输入框描红。
const thresholdError = computed(() =>
  intInRange(draft.sensitive_level_threshold, LEVEL_MIN, LEVEL_MAX) === null ? t('guard.policy.thresholdHint') : ''
)
const attachmentLevelError = computed(() =>
  intInRange(draft.attachment_config.data_level, LEVEL_MIN, LEVEL_MAX) === null ? `${LEVEL_MIN}–${LEVEL_MAX}` : ''
)
const blockStatusError = computed(() =>
  intInRange(draft.block_http_status, BLOCK_STATUS_MIN, BLOCK_STATUS_MAX) === null ? t('guard.policy.blockStatusHint') : ''
)
const sampleRateError = computed(() =>
  intInRange(draft.audit_sample_rate, SAMPLE_RATE_MIN, SAMPLE_RATE_MAX) === null ? t('guard.policy.sampleRateHint') : ''
)
const retentionDaysError = computed(() =>
  intInRange(draft.audit_retention_days, RETENTION_MIN, RETENTION_MAX) === null ? t('guard.policy.retentionDaysHint') : ''
)
/**
 * 留存模式只可能是三选一：服务端返回了不认识的值（例如更新版本新增了模式）时拦住保存，
 * 而不是把未知值原样回传。
 */
const excerptModeError = computed(() =>
  (EXCERPT_MODES as readonly string[]).includes(draft.audit_excerpt_mode) ? '' : t('guard.policy.excerptModeInvalid')
)

const valid = computed(
  () =>
    !thresholdError.value &&
    !attachmentLevelError.value &&
    !blockStatusError.value &&
    !sampleRateError.value &&
    !retentionDaysError.value &&
    !excerptModeError.value
)

/** 高级配置默认折叠：15 项全摊一屏会淹没 4 个高频开关。 */
const advancedOpen = ref(false)

/** 高级配置里的字段级错误：存在时自动展开，避免报错被折叠藏起来。 */
const advancedInvalid = computed(
  () =>
    !!thresholdError.value ||
    !!attachmentLevelError.value ||
    !!blockStatusError.value ||
    !!sampleRateError.value ||
    !!retentionDaysError.value ||
    !!excerptModeError.value
)

watch(advancedInvalid, (invalid) => {
  if (invalid) advancedOpen.value = true
})

/** 把服务端的权威值灌进表单（首次加载、重新加载、保存成功后都用它）。 */
function fill(p: GuardPolicy): void {
  policyVersion.value = p.policy_version
  draft.enabled = p.enabled
  draft.fail_mode = p.fail_mode
  draft.sensitive_level_threshold = String(p.sensitive_level_threshold)
  draft.sensitive_default_action = p.sensitive_default_action
  draft.recalculate_level_after_mask = p.recalculate_level_after_mask
  draft.header_level_enabled = p.header_level_enabled
  draft.header_level_name = p.header_level_name
  draft.pii_enabled = p.pii_enabled
  draft.attachment_enabled = p.attachment_enabled
  // 复制一份数组：直接引用响应对象会让标签的增删改到缓存上
  draft.attachment_config.mime_prefixes = [...p.attachment_config.mime_prefixes]
  draft.attachment_config.extensions = [...p.attachment_config.extensions]
  draft.attachment_config.action = p.attachment_config.action
  draft.attachment_config.data_level = String(p.attachment_config.data_level)
  draft.block_http_status = String(p.block_http_status)
  draft.block_message = p.block_message
  draft.audit_sample_rate = String(p.audit_sample_rate)
  draft.audit_retention_days = String(p.audit_retention_days)
  draft.audit_excerpt_mode = p.audit_excerpt_mode
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const policy = await getPolicy()
    fill(policy)
    loaded.value = true
    // 重新加载后表单与最新版本对齐，冲突提示随之消失
    conflict.value = false
    saveError.value = ''
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

/** 回车添加一个标签：去空白、去重，空串忽略。返回是否真的加进去了。 */
function addTag(list: string[], raw: string): boolean {
  const value = raw.trim()
  if (!value || list.includes(value)) return false
  list.push(value)
  return true
}

function addMime(): void {
  if (addTag(draft.attachment_config.mime_prefixes, mimeInput.value)) mimeInput.value = ''
}

function addExt(): void {
  if (addTag(draft.attachment_config.extensions, extInput.value)) extInput.value = ''
}

function removeTag(list: string[], index: number): void {
  list.splice(index, 1)
}

async function save(): Promise<void> {
  if (!valid.value || saving.value) return
  saving.value = true
  saveError.value = ''
  conflict.value = false
  try {
    const payload: GuardPolicyInput = {
      policy_version: policyVersion.value,
      enabled: draft.enabled,
      fail_mode: draft.fail_mode,
      sensitive_level_threshold: toInt(draft.sensitive_level_threshold),
      sensitive_default_action: draft.sensitive_default_action,
      recalculate_level_after_mask: draft.recalculate_level_after_mask,
      header_level_enabled: draft.header_level_enabled,
      header_level_name: draft.header_level_name,
      pii_enabled: draft.pii_enabled,
      attachment_enabled: draft.attachment_enabled,
      attachment_config: {
        mime_prefixes: [...draft.attachment_config.mime_prefixes],
        extensions: [...draft.attachment_config.extensions],
        action: draft.attachment_config.action,
        data_level: toInt(draft.attachment_config.data_level)
      },
      block_http_status: toInt(draft.block_http_status),
      block_message: draft.block_message,
      audit_sample_rate: toInt(draft.audit_sample_rate),
      audit_retention_days: toInt(draft.audit_retention_days),
      audit_excerpt_mode: draft.audit_excerpt_mode
    }
    const saved = await updatePolicy(payload)
    // 服务端回传的是保存后的权威值：用它刷新表单与乐观锁，下一次保存才不会又撞 409
    fill(saved)
    toast.success(t('guard.policy.saved'))
    emit('saved')
  } catch (e) {
    if (errorKey(e) === 'GATEX_GUARD_VERSION_CONFLICT') conflict.value = true
    else saveError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>
