<template>
  <div class="space-y-4" data-test="ar-diagnose-tab">
    <p class="text-caption text-fg-muted" data-test="ar-diagnose-intro">{{ t('autoRouter.sandbox.diagnose.intro') }}</p>

    <!-- 诊断条件：目标分组 / 对外入口 / 是否按草稿 / 是否启用分类服务 -->
    <section class="gx-card space-y-4 p-4" data-test="ar-diagnose-controls">
      <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
        <div>
          <label for="ar-diagnose-group" class="gx-form-label">{{ t('autoRouter.sandbox.diagnose.groupId') }}</label>
          <GxSelect
            id="ar-diagnose-group"
            :model-value="form.groupId"
            :options="groupOptions"
            :searchable="true"
            :creatable="true"
            :creatable-prefix="t('autoRouter.sandbox.dryRun.groupIdCreatable')"
            :loading="groupsLoading"
            :placeholder="groupPlaceholder"
            :aria-label="t('autoRouter.sandbox.diagnose.groupId')"
            data-test="ar-diagnose-group"
            @update:model-value="(v) => (form.groupId = String(v ?? ''))"
          />
          <p v-if="groupsFailed" class="mt-1 text-caption text-warning-700" data-test="ar-diagnose-group-fallback">
            {{ t('autoRouter.sandbox.dryRun.groupLoadFailed') }}
          </p>
          <p v-if="errors.group" class="gx-form-error" data-test="ar-diagnose-group-error">{{ errors.group }}</p>
        </div>

        <div>
          <label for="ar-diagnose-model" class="gx-form-label">{{ t('autoRouter.sandbox.diagnose.model') }}</label>
          <GxSelect
            id="ar-diagnose-model"
            :model-value="form.model"
            :options="modelOptions"
            :searchable="false"
            :aria-label="t('autoRouter.sandbox.diagnose.model')"
            data-test="ar-diagnose-model"
            @update:model-value="(v) => (form.model = String(v ?? ''))"
          />
          <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.modelHint') }}</p>
        </div>

        <div class="space-y-1 sm:col-span-2">
          <label class="gx-check-label">
            <GxToggle v-model="form.useDraft" data-test="ar-diagnose-use-draft" />
            <span>{{ t('autoRouter.sandbox.diagnose.useDraft') }}</span>
          </label>
          <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.useDraftHint') }}</p>
          <p v-if="draftAutoHint && form.useDraft" class="text-caption text-brand-600" data-test="ar-diagnose-draft-auto-hint">
            {{ t('autoRouter.sandbox.dryRun.draftAutoHint') }}
          </p>
          <p v-if="errors.draft" class="gx-form-error" data-test="ar-diagnose-draft-error">{{ errors.draft }}</p>
        </div>

        <div class="space-y-1 sm:col-span-2">
          <label class="gx-check-label">
            <GxToggle v-model="form.useClassifier" data-test="ar-diagnose-use-classifier" />
            <span>{{ t('autoRouter.sandbox.diagnose.useClassifier') }}</span>
          </label>
          <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.useClassifierHint') }}</p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <GxButton variant="primary" :disabled="running" :loading="running" data-test="ar-diagnose-submit" @click="run">
          {{ running ? t('autoRouter.sandbox.diagnose.running') : t('autoRouter.sandbox.diagnose.submit') }}
        </GxButton>
        <GxButton :disabled="running" data-test="ar-diagnose-reset" @click="reset">{{ t('autoRouter.sandbox.diagnose.reset') }}</GxButton>
      </div>
    </section>

    <section v-if="!result && !running && !error" class="gx-card px-4 py-10 text-center" data-test="ar-diagnose-idle">
      <p class="text-body text-fg-muted">{{ t('autoRouter.sandbox.diagnose.notRunYet') }}</p>
    </section>

    <div v-else-if="running" class="flex items-center justify-center gap-2 py-10" data-test="ar-diagnose-loading">
      <GxSpinner size="sm" />
      <span class="text-body text-fg-muted">{{ t('autoRouter.sandbox.diagnose.running') }}</span>
    </div>

    <GxAlert v-else-if="error" type="error" :title="t('autoRouter.sandbox.diagnose.error')" data-test="ar-diagnose-error">
      {{ error }}
    </GxAlert>

    <template v-else-if="result">
      <!-- 汇总：三档分布与成本估算先给结论，矩阵再逐格展开 -->
      <section class="gx-card space-y-4 p-4" data-test="ar-diagnose-summary">
        <CardHeader :title="t('autoRouter.sandbox.diagnose.summaryTitle')" class="!mb-0" />

        <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-diagnose-kpi-scenarios">
            <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.scenarios') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums text-fg">{{ summary?.scenarios ?? 0 }}</p>
          </div>
          <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-diagnose-kpi-calls">
            <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.calls') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums text-fg">{{ summary?.calls ?? 0 }}</p>
          </div>
          <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-diagnose-kpi-risk">
            <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.riskCount') }}</p>
            <p :class="['mt-1 text-lg font-semibold tabular-nums', riskClass]" data-test="ar-diagnose-risk">{{ riskCount }}</p>
          </div>
          <div class="rounded-lg border border-border bg-surface-2 p-3">
            <p class="text-caption text-fg-muted" data-test="ar-diagnose-risk-hint">
              {{ t('autoRouter.sandbox.diagnose.riskHint') }}
            </p>
          </div>
        </div>

        <div class="space-y-2" data-test="ar-diagnose-tier-distribution">
          <h4 class="text-body font-medium text-fg">{{ t('autoRouter.sandbox.diagnose.tierDistribution') }}</h4>
          <div v-if="tierTotal > 0" class="flex h-2 overflow-hidden rounded-full bg-surface-2" aria-hidden="true">
            <div v-for="row in tierRows" :key="row.tier" :class="row.barClass" :style="{ width: `${row.pct}%` }" />
          </div>
          <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <div v-for="row in tierRows" :key="row.tier" class="flex items-center justify-between gap-2 text-caption" data-test="ar-diagnose-tier-row">
              <span class="inline-flex min-w-0 items-center gap-1.5 text-fg-muted">
                <span :class="['h-2 w-2 shrink-0 rounded-full', row.barClass]" aria-hidden="true" />
                <span class="truncate">{{ row.label }}</span>
              </span>
              <span class="shrink-0 tabular-nums text-fg">
                {{ row.count }}<span class="ml-1 text-fg-muted">{{ row.pct }}%</span>
              </span>
            </div>
          </div>
        </div>

        <div class="space-y-1.5 rounded-lg border border-border bg-surface-2 p-3" data-test="ar-diagnose-cost">
          <h4 class="text-body font-medium text-fg">{{ t('autoRouter.sandbox.diagnose.costTitle') }}</h4>
          <dl class="grid grid-cols-1 gap-x-4 gap-y-2 sm:grid-cols-3">
            <div class="flex items-baseline justify-between gap-2 sm:flex-col sm:items-start sm:gap-0.5">
              <dt class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.costEstimated') }}</dt>
              <dd class="tabular-nums font-semibold text-fg" data-test="ar-diagnose-cost-estimated">{{ estimatedText }}</dd>
            </div>
            <div class="flex items-baseline justify-between gap-2 sm:flex-col sm:items-start sm:gap-0.5">
              <dt class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.costBaseline') }}</dt>
              <dd class="tabular-nums font-semibold text-fg" data-test="ar-diagnose-cost-baseline">{{ baselineText }}</dd>
            </div>
            <div class="flex items-baseline justify-between gap-2 sm:flex-col sm:items-start sm:gap-0.5">
              <dt class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.costSaving') }}</dt>
              <dd :class="['tabular-nums font-semibold', savingClass]" data-test="ar-diagnose-saving">{{ savingText }}</dd>
            </div>
          </dl>
          <p class="text-caption text-fg-muted">
            {{ t('autoRouter.sandbox.diagnose.costUnit') }}<span v-if="currency">（{{ currency }}）</span>
          </p>
        </div>

        <GxAlert v-if="priceIncomplete" type="warning" data-test="ar-diagnose-price-incomplete">
          {{
            t('autoRouter.sandbox.diagnose.priceIncomplete', {
              priced: cost?.priced_calls ?? 0,
              calls: summary?.calls ?? 0
            })
          }}
        </GxAlert>
      </section>

      <!-- 场景 × 协议矩阵：每格给出命中模型、档位、状态与耗时 -->
      <section class="gx-card space-y-3 p-4" data-test="ar-diagnose-matrix">
        <CardHeader :title="t('autoRouter.sandbox.diagnose.matrixTitle')" class="!mb-0" />

        <div class="overflow-x-auto">
          <table class="gx-table min-w-[720px]">
            <thead>
              <tr>
                <th class="w-[160px]">{{ t('autoRouter.sandbox.diagnose.colScenario') }}</th>
                <th v-for="p in protocolColumns" :key="p" class="w-[180px]">{{ protocolLabel(p) }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in matrixRows" :key="row.key" data-test="ar-diagnose-row">
                <td class="align-top">
                  <p class="text-caption text-fg" data-test="ar-diagnose-scenario-label">{{ row.label }}</p>
                  <p class="font-mono text-caption text-fg-muted">{{ row.key }}</p>
                </td>
                <td v-for="cell in row.cells" :key="cell.protocol" class="align-top">
                  <span v-if="!cell.present" class="text-caption text-fg-muted">—</span>
                  <div v-else :data-status="cell.status" class="space-y-1" data-test="ar-diagnose-cell">
                    <p class="break-all font-mono text-caption text-fg" data-test="ar-diagnose-cell-model">{{ cell.model || '—' }}</p>
                    <div class="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                      <GxTag :tone="cell.tone" data-test="ar-diagnose-cell-status">{{ cell.statusText }}</GxTag>
                      <span class="text-caption text-fg-muted">{{ cell.tierText }}</span>
                      <span class="tabular-nums text-caption text-fg-muted" data-test="ar-diagnose-cell-latency">{{ cell.latencyText }}</span>
                    </div>
                    <p
                      v-if="cell.problem"
                      class="line-clamp-2 text-caption text-warning-700"
                      :title="cell.problem"
                      data-test="ar-diagnose-cell-problem"
                    >
                      {{ cell.problem }}
                    </p>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <!-- 底部：确定性建议与后端配置告警 -->
      <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <section class="gx-card space-y-2 p-4" data-test="ar-diagnose-recommendations">
          <h4 class="text-body font-medium text-fg">{{ t('autoRouter.sandbox.diagnose.recommendationsTitle') }}</h4>
          <ul v-if="recommendations.length" class="space-y-1.5">
            <li v-for="(item, i) in recommendations" :key="i" class="flex gap-2 text-caption text-fg">
              <span class="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-brand-500" aria-hidden="true" />
              <span class="min-w-0">{{ item }}</span>
            </li>
          </ul>
          <p v-else class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.diagnose.noRecommendations') }}</p>
        </section>

        <section v-if="warningTexts.length" class="gx-card space-y-2 p-4" data-test="ar-diagnose-warnings">
          <h4 class="text-body font-medium text-fg">{{ t('autoRouter.sandbox.diagnose.warningsTitle') }}</h4>
          <ul class="space-y-1.5">
            <li v-for="(item, i) in warningTexts" :key="i" class="flex gap-2 text-caption text-fg">
              <span class="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-warning-500" aria-hidden="true" />
              <span class="min-w-0">{{ item }}</span>
            </li>
          </ul>
        </section>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DRY_RUN_LIMITS,
  diagnoseAutoRouter,
  type AutoRouterConfig,
  type CatalogModel,
  type DiagnoseCell,
  type DiagnoseInput,
  type DiagnoseResult,
  type DiagnoseTierCounts
} from '@/api/autoRouter'
import { errorMessage } from '@/api/errors'
import { getAvailableGroups } from '@/api/groups'
import type { Group } from '@/api/types'
import { GxAlert, GxButton, GxSelect, GxSpinner, GxTag, GxToggle } from '@/components/base'
import { CardHeader } from '@/components/house'
import { translateDegradedReason } from './dryRunReason'
import { translateWarnings } from './warnings'

/**
 * Tab C · 12 场景诊断矩阵：内置 12 条典型用例 × 3 种协议逐个跑一遍候选评估，只读、无状态。
 * 「使用当前未保存草稿」把页面草稿作为 draft_config 发出去，仅对这一次诊断生效。
 */
const props = defineProps<{
  /** 页面草稿：可作为 draft_config 发送，也提供对外入口候选。 */
  config: AutoRouterConfig
  /** 已发布目录：抽屉按统一契约透传；矩阵文案全部来自后端，这里不读目录。 */
  catalog: CatalogModel[]
  /** 页面有未保存修改：打开时默认按草稿诊断。 */
  dirty: boolean
  /** 抽屉打开时应用 dirty 默认值。 */
  open: boolean
}>()

const { t, te } = useI18n()

const tr = {
  t: (key: string, named?: Record<string, unknown>) => t(key, named ?? {}),
  te: (key: string) => te(key)
}

const form = reactive({
  groupId: '',
  model: '',
  useDraft: false,
  useClassifier: false
})

const errors = reactive<{ group?: string; draft?: string }>({})
const running = ref(false)
const result = ref<DiagnoseResult | null>(null)
const error = ref('')
const draftAutoHint = ref(false)

/* ---- 目标分组：可搜索 + 可直接输入 ID ---- */

const groups = ref<Group[]>([])
const groupsLoading = ref(false)
const groupsFailed = ref(false)
const groupOptions = computed(() => groups.value.map((g) => ({ value: String(g.id), label: `${g.name} (#${g.id})` })))
const groupPlaceholder = computed(() =>
  groupsFailed.value
    ? t('autoRouter.sandbox.dryRun.groupIdPlaceholderFallback')
    : t('autoRouter.sandbox.dryRun.groupIdPlaceholder')
)

async function loadGroups(): Promise<void> {
  groupsLoading.value = true
  groupsFailed.value = false
  try {
    const list = await getAvailableGroups()
    groups.value = list
    // 只在还没填过分组时落到第一个，避免覆盖操作员手输的 ID。
    if (!form.groupId.trim() && list.length) form.groupId = String(list[0].id)
  } catch {
    // 选择器仍可创建：手输数字 ID 照样能诊断。
    groupsFailed.value = true
  } finally {
    groupsLoading.value = false
  }
}

onMounted(() => {
  void loadGroups()
})

/* ---- 对外入口 ---- */

const modelOptions = computed(() =>
  props.config.profiles.filter((p) => p.enabled).map((p) => ({ value: p.model_name, label: `${p.label} · ${p.model_name}` }))
)

watch(
  modelOptions,
  (opts) => {
    if (!opts.some((o) => o.value === form.model)) form.model = String(opts[0]?.value ?? '')
  },
  { immediate: true }
)

// 抽屉每次打开都按「页面是否脏」重置草稿开关；关闭时不改动（诊断不写任何状态）。
watch(
  () => [props.open, props.dirty] as const,
  ([open, dirty]) => {
    if (!open) return
    form.useDraft = dirty
    draftAutoHint.value = dirty
  },
  { immediate: true }
)

watch(
  () => form.useDraft,
  (v) => {
    if (!v) draftAutoHint.value = false
  }
)

/* ---- 请求 ---- */

/** 后端按字节限制草稿体积：中文按 UTF-8 字节算，不能用字符数。 */
function byteLen(s: string): number {
  return new TextEncoder().encode(s).length
}

function validate(): boolean {
  errors.group = undefined
  errors.draft = undefined
  const group = Number(form.groupId)
  if (!form.groupId.trim() || !Number.isInteger(group) || group < 1) {
    errors.group = t('autoRouter.sandbox.dryRun.groupRequired')
  }
  if (form.useDraft && byteLen(JSON.stringify(props.config)) > DRY_RUN_LIMITS.draftConfig) {
    errors.draft = t('autoRouter.sandbox.dryRun.draftTooLarge', { max: DRY_RUN_LIMITS.draftConfig })
  }
  return !errors.group && !errors.draft
}

function payload(): DiagnoseInput {
  const body: DiagnoseInput = {
    group_id: Number(form.groupId),
    // 显式下发：默认关闭保证秒级确定性结果。
    use_classifier: form.useClassifier
  }
  if (form.model) body.model = form.model
  if (form.useDraft) body.draft_config = props.config
  return body
}

async function run(): Promise<void> {
  if (running.value || !validate()) return
  running.value = true
  error.value = ''
  result.value = null
  try {
    result.value = await diagnoseAutoRouter(payload())
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    running.value = false
  }
}

function reset(): void {
  form.groupId = String(groups.value[0]?.id ?? '')
  form.model = String(modelOptions.value[0]?.value ?? '')
  form.useDraft = false
  form.useClassifier = false
  draftAutoHint.value = false
  errors.group = undefined
  errors.draft = undefined
  result.value = null
  error.value = ''
}

/* ---- 汇总 ---- */

const summary = computed(() => result.value?.summary)
const cost = computed(() => summary.value?.cost)
const riskCount = computed(() => summary.value?.risk_count ?? 0)
const riskClass = computed(() => (riskCount.value > 0 ? 'text-warning-700' : 'text-fg'))
const currency = computed(() => cost.value?.currency ?? '')
const priceIncomplete = computed(() => cost.value?.price_incomplete === true)

const TIER_KEYS = ['eco', 'balanced', 'quality', 'none'] as const

const TIER_LABEL_KEYS: Record<string, string> = {
  eco: 'autoRouter.step1.tier.eco',
  balanced: 'autoRouter.step1.tier.balanced',
  quality: 'autoRouter.step1.tier.quality',
  // 没有落到任何档位的格子（无可用模型/模拟失败）：独立文案，避免裸英文 none。
  none: 'autoRouter.sandbox.diagnose.tierNone'
}

const TIER_BAR_CLASS: Record<string, string> = {
  eco: 'bg-brand-500',
  balanced: 'bg-brand-400',
  quality: 'bg-brand-300',
  none: 'bg-warning-400'
}

/** tier_counts 的四个桶：三档 + 没有落到任何档位的格子。 */
const tierCounts = computed<DiagnoseTierCounts>(() => summary.value?.tier_counts ?? { eco: 0, balanced: 0, quality: 0, none: 0 })

const tierTotal = computed(() => {
  const counts = tierCounts.value
  return TIER_KEYS.reduce((sum, tier) => sum + (counts[tier] ?? 0), 0)
})

const tierRows = computed(() => {
  const counts = tierCounts.value
  return TIER_KEYS.map((tier) => {
    const count = counts[tier] ?? 0
    return {
      tier,
      count,
      label: te(TIER_LABEL_KEYS[tier]) ? t(TIER_LABEL_KEYS[tier]) : '—',
      pct: tierTotal.value > 0 ? Math.round((count / tierTotal.value) * 100) : 0,
      barClass: TIER_BAR_CLASS[tier]
    }
  })
})

function money(value?: number): string {
  return (value ?? 0).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })
}

const estimatedText = computed(() => money(cost.value?.estimated_cost))
const baselineText = computed(() => money(cost.value?.baseline_cost))

/** 定价不完整时降本比例不可信：只给「—」，精确值交给价格补全后再看。 */
const savingText = computed(() => {
  if (priceIncomplete.value) return '—'
  const ratio = cost.value?.saving_ratio
  return ratio === undefined || ratio === null ? '—' : `${(ratio * 100).toFixed(1)}%`
})

const savingClass = computed(() =>
  priceIncomplete.value ? 'text-fg-muted' : (cost.value?.saving_ratio ?? 0) >= 0 ? 'text-success-700' : 'text-danger-500'
)

/* ---- 场景 × 协议矩阵 ---- */

const PROTOCOL_KEYS = ['chat', 'responses', 'messages'] as const

const protocolColumns = computed<string[]>(() => {
  const known: readonly string[] = PROTOCOL_KEYS
  const listed = (result.value?.protocols ?? []).filter((p) => known.includes(p))
  return listed.length ? listed : [...PROTOCOL_KEYS]
})

function protocolLabel(protocol: string): string {
  const key = `autoRouter.sandbox.diagnose.protocol.${protocol}`
  return te(key) ? t(key) : protocol
}

const STATUS_TONE: Record<string, 'success' | 'warning' | 'danger' | 'neutral'> = {
  ok: 'success',
  no_candidate: 'warning',
  error: 'danger',
  skipped: 'neutral'
}

function statusTone(status: string): 'success' | 'warning' | 'danger' | 'neutral' {
  return STATUS_TONE[status] ?? 'neutral'
}

/** 未知状态一律显示「模拟失败」，绝不把内部状态码漏到界面上。 */
function statusText(status: string): string {
  const key = `autoRouter.sandbox.diagnose.status.${status}`
  return te(key) ? t(key) : t('autoRouter.sandbox.diagnose.status.error')
}

function tierLabel(tier?: string): string {
  if (!tier) return '—'
  const key = `autoRouter.step1.tier.${tier}`
  return te(key) ? t(key) : '—'
}

function latencyText(latency?: number): string {
  return `${(latency ?? 0).toFixed(1)} ms`
}

/** 降级原因只显示已翻译的句子：未映射的代码宁可隐藏，也不把英文枚举漏出去。 */
function cellProblem(cell: DiagnoseCell): string {
  const raw = (cell.degraded_reason ?? '').trim()
  const degraded = raw ? translateDegradedReason(raw, tr) : ''
  return [degraded === raw ? '' : degraded, (cell.error ?? '').trim()].filter(Boolean).join(' · ')
}

/** 一格渲染所需的全部文案：翻译只在 script 里做一次，模板只读结果。 */
interface MatrixCellView {
  protocol: string
  present: boolean
  status: string
  tone: 'success' | 'warning' | 'danger' | 'neutral'
  statusText: string
  model: string
  tierText: string
  latencyText: string
  problem: string
}

const matrixRows = computed(() =>
  (result.value?.matrix ?? []).map((row) => ({
    key: row.key,
    label: row.label,
    cells: protocolColumns.value.map((protocol): MatrixCellView => {
      const cell = row.cells.find((c) => c.protocol === protocol)
      if (!cell) {
        return { protocol, present: false, status: 'skipped', tone: 'neutral', statusText: '', model: '', tierText: '', latencyText: '', problem: '' }
      }
      return {
        protocol,
        present: true,
        status: cell.status,
        tone: statusTone(cell.status),
        statusText: statusText(cell.status),
        model: cell.selected_model ?? '',
        tierText: tierLabel(cell.tier),
        latencyText: latencyText(cell.latency_ms),
        problem: cellProblem(cell)
      }
    })
  }))
)

/* ---- 建议与告警 ---- */

const recommendations = computed(() => result.value?.recommendations ?? [])

/**
 * 后端 warnings 是 `pool_empty:eco` 这类代码：交给共享翻译器转中文，
 * 这里不做自己的映射（签名由 lane-contract 收敛为 (warnings, { t, te })）。
 */
const warningTexts = computed(() => {
  const warnings = result.value?.warnings ?? []
  if (!warnings.length) return []
  return translateWarnings(warnings, tr)
})
</script>
