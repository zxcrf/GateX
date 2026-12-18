<template>
  <div class="grid grid-cols-1 gap-4 lg:grid-cols-2" data-test="ar-run-tab">
    <section class="gx-card space-y-4 p-4">
      <CardHeader :title="t('autoRouter.sandbox.dryRun.formTitle')" class="!mb-0" />

      <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
        <div>
          <label for="ar-run-model" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.model') }}</label>
          <GxSelect
            id="ar-run-model"
            :model-value="form.model"
            :options="modelOptions"
            :searchable="false"
            :aria-label="t('autoRouter.sandbox.dryRun.model')"
            data-test="ar-run-model"
            @update:model-value="(v) => (form.model = String(v ?? ''))"
          />
          <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.modelHint') }}</p>
        </div>

        <div>
          <label for="ar-run-endpoint" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.endpoint') }}</label>
          <GxSelect
            id="ar-run-endpoint"
            :model-value="form.endpoint"
            :options="endpointOptions"
            :searchable="false"
            :aria-label="t('autoRouter.sandbox.dryRun.endpoint')"
            data-test="ar-run-endpoint"
            @update:model-value="(v) => (form.endpoint = endpointOf(v))"
          />
        </div>

        <div>
          <label for="ar-run-group" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.groupId') }}</label>
          <GxInput
            id="ar-run-group"
            v-model="form.groupId"
            type="number"
            :placeholder="t('autoRouter.sandbox.dryRun.groupIdPlaceholder')"
            data-test="ar-run-group"
          />
          <p v-if="errors.group" class="gx-form-error" data-test="ar-run-group-error">{{ errors.group }}</p>
        </div>

        <div>
          <label for="ar-run-user" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.userId') }}</label>
          <GxInput
            id="ar-run-user"
            v-model="form.userId"
            type="number"
            :placeholder="t('autoRouter.sandbox.dryRun.userIdPlaceholder')"
            data-test="ar-run-user"
          />
          <p v-if="errors.user" class="gx-form-error" data-test="ar-run-user-error">{{ errors.user }}</p>
        </div>

        <div class="sm:col-span-2">
          <GxTextArea
            id="ar-run-prompt"
            v-model="form.prompt"
            :label="t('autoRouter.sandbox.dryRun.prompt')"
            :placeholder="t('autoRouter.sandbox.dryRun.promptPlaceholder')"
            rows="3"
            data-test="ar-run-prompt"
          />
          <p v-if="errors.prompt" class="gx-form-error" data-test="ar-run-prompt-error">{{ errors.prompt }}</p>
        </div>

        <div class="sm:col-span-2">
          <GxTextArea
            id="ar-run-system"
            v-model="form.systemPrompt"
            :label="t('autoRouter.sandbox.dryRun.systemPrompt')"
            rows="2"
            data-test="ar-run-system"
          />
          <p v-if="errors.system" class="gx-form-error" data-test="ar-run-system-error">{{ errors.system }}</p>
        </div>
      </div>

      <DrawerSection :title="t('autoRouter.sandbox.dryRun.toolsSection')">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label class="gx-check-label">
            <GxToggle v-model="form.hasTools" data-test="ar-run-has-tools" />
            <span>{{ t('autoRouter.sandbox.dryRun.hasTools') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle v-model="form.isToolTurn" data-test="ar-run-is-tool-turn" />
            <span>{{ t('autoRouter.sandbox.dryRun.isToolTurn') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle v-model="form.hasToolError" data-test="ar-run-has-tool-error" />
            <span>{{ t('autoRouter.sandbox.dryRun.hasToolError') }}</span>
          </label>
        </div>
      </DrawerSection>

      <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
        <div>
          <label for="ar-run-mode-override" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.modeOverride') }}</label>
          <GxSelect
            id="ar-run-mode-override"
            :model-value="form.modeOverride"
            :options="modeOptions"
            :searchable="false"
            :aria-label="t('autoRouter.sandbox.dryRun.modeOverride')"
            data-test="ar-run-mode-override"
            @update:model-value="setModeOverride"
          />
        </div>
        <div class="space-y-2">
          <label class="gx-check-label">
            <GxToggle v-model="form.useClassifier" data-test="ar-run-classifier" />
            <span>{{ t('autoRouter.sandbox.dryRun.useClassifier') }}</span>
          </label>
          <label class="gx-check-label">
            <GxToggle v-model="form.useDraft" data-test="ar-run-use-draft" />
            <span>{{ t('autoRouter.sandbox.dryRun.useDraft') }}</span>
          </label>
          <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.useDraftHint') }}</p>
          <p v-if="errors.draft" class="gx-form-error" data-test="ar-run-draft-error">{{ errors.draft }}</p>
        </div>
      </div>

      <div class="flex items-center gap-2">
        <GxButton variant="primary" :disabled="running" :loading="running" data-test="ar-run-submit" @click="run">
          {{ running ? t('autoRouter.sandbox.dryRun.running') : t('autoRouter.sandbox.dryRun.submit') }}
        </GxButton>
        <GxButton :disabled="running" data-test="ar-run-reset" @click="reset">{{ t('autoRouter.sandbox.dryRun.reset') }}</GxButton>
      </div>
    </section>

    <section class="gx-card space-y-4 p-4" data-test="ar-run-result-panel">
      <CardHeader :title="t('autoRouter.sandbox.dryRun.resultTitle')" class="!mb-0" />

      <p v-if="!result && !running && !error" class="py-8 text-center text-body text-fg-muted" data-test="ar-run-idle">
        {{ t('autoRouter.sandbox.dryRun.notRunYet') }}
      </p>

      <div v-else-if="running" class="flex items-center justify-center gap-2 py-8" data-test="ar-run-loading">
        <GxSpinner size="sm" />
        <span class="text-body text-fg-muted">{{ t('autoRouter.sandbox.dryRun.running') }}</span>
      </div>

      <GxAlert v-else-if="error" type="error" :title="t('autoRouter.sandbox.dryRun.error')" data-test="ar-run-error">
        {{ error }}
      </GxAlert>

      <div v-else-if="result" class="space-y-4" data-test="ar-run-result">
        <div class="flex flex-wrap items-center gap-2">
          <GxTag v-if="result.draft" tone="brand" data-test="ar-run-draft-used">{{ t('autoRouter.sandbox.dryRun.draftUsed') }}</GxTag>
          <GxTag v-if="result.public_group_projected" tone="neutral" data-test="ar-run-projected">
            {{ t('autoRouter.sandbox.dryRun.projected') }}
          </GxTag>
          <GxTag tone="neutral" data-test="ar-run-simulated-mode">{{ effectiveModeLabel }}</GxTag>
        </div>

        <GxAlert v-if="result.error" type="warning" data-test="ar-run-result-error">{{ result.error }}</GxAlert>

        <!-- Step 1: the tier decision -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step1">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step1') }}</h4>
          <dl class="grid grid-cols-1 gap-x-4 gap-y-1.5 text-caption sm:grid-cols-2">
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Path') }}</dt>
              <dd class="text-fg" data-test="ar-run-path">{{ pathLabel }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Tier') }}</dt>
              <dd class="text-fg" data-test="ar-run-tier">{{ tierLabel(result.steps.step1.tier) }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Reason') }}</dt>
              <dd class="text-fg">{{ result.steps.step1.reason || '—' }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Latency') }}</dt>
              <dd class="tabular-nums text-fg" data-test="ar-run-latency">{{ latency }}</dd>
            </div>
            <div v-if="result.steps.step1.degraded_reason" class="flex gap-1.5 sm:col-span-2">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Degraded') }}</dt>
              <dd class="text-warning-700">{{ result.steps.step1.degraded_reason }}</dd>
            </div>
            <div v-if="scoreItems.length" class="flex gap-1.5 sm:col-span-2">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Scores') }}</dt>
              <dd class="flex flex-wrap gap-1.5">
                <GxTag v-for="s in scoreItems" :key="s.key" tone="neutral">{{ s.key }}: {{ s.value }}</GxTag>
              </dd>
            </div>
          </dl>
        </div>

        <!-- Step 2: the candidate evaluation -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step2">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step2') }}</h4>
          <p v-if="!result.steps.step2.length" class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step2Empty') }}</p>
          <ul v-else class="space-y-1.5">
            <li
              v-for="c in result.steps.step2"
              :key="c.code"
              class="flex flex-wrap items-center gap-2 text-caption"
              data-test="ar-run-candidate"
            >
              <code class="font-mono text-fg" data-test="ar-run-candidate-code">{{ c.code }}</code>
              <GxTag :tone="c.allowed ? 'success' : 'danger'">
                {{ c.allowed ? t('autoRouter.sandbox.dryRun.step2Allowed') : t('autoRouter.sandbox.dryRun.step2Rejected') }}
              </GxTag>
              <span class="text-fg-muted">{{ rejectLabel(c.reason) }}</span>
            </li>
          </ul>
        </div>

        <!-- Step 3: the landing model -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step3">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step3') }}</h4>
          <dl class="grid grid-cols-1 gap-x-4 gap-y-1.5 text-caption sm:grid-cols-2">
            <div v-if="result.steps.step3.profile" class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step3Profile') }}</dt>
              <dd class="font-mono text-fg">{{ result.steps.step3.profile }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step3Model') }}</dt>
              <dd class="font-mono text-fg" data-test="ar-run-selected">
                {{ result.steps.step3.selected_model || t('autoRouter.sandbox.dryRun.step3None') }}
              </dd>
            </div>
          </dl>
        </div>

        <!-- Shadow mode: the rules' pick next to what actually served -->
        <div
          v-if="result.steps.step3.shadow?.active"
          class="rounded-lg border border-border bg-surface-2 p-3"
          data-test="ar-run-shadow"
        >
          <h4 class="mb-2 text-body font-medium text-fg" data-test="ar-run-shadow-kind">
            {{ shadowIsLocal ? t('autoRouter.sandbox.dryRun.shadowLocal') : t('autoRouter.sandbox.dryRun.shadowGlobal') }}
          </h4>
          <dl class="grid grid-cols-1 gap-x-4 gap-y-1.5 text-caption sm:grid-cols-2">
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.shadowSelected') }}</dt>
              <dd class="font-mono text-fg">{{ result.steps.step3.shadow.shadow_selected || '—' }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.shadowFallback') }}</dt>
              <dd class="font-mono text-fg">{{ result.steps.step3.shadow.shadow_fallback_model || '—' }}</dd>
            </div>
            <div class="flex items-center gap-1.5 sm:col-span-2">
              <GxTag :tone="result.steps.step3.shadow.fallback_allowed ? 'success' : 'danger'">
                {{
                  result.steps.step3.shadow.fallback_allowed
                    ? t('autoRouter.sandbox.dryRun.shadowFallbackAllowed')
                    : t('autoRouter.sandbox.dryRun.shadowFallbackRejected')
                }}
              </GxTag>
              <span v-if="result.steps.step3.shadow.fallback_reason" class="text-fg-muted">
                {{ rejectLabel(result.steps.step3.shadow.fallback_reason) }}
              </span>
            </div>
          </dl>
        </div>

        <GxAlert v-if="result.warnings?.length" type="info" :title="t('autoRouter.sandbox.dryRun.warnings')" data-test="ar-run-warnings">
          <ul class="space-y-1">
            <li v-for="(w, i) in warningTexts" :key="i">{{ w }}</li>
          </ul>
        </GxAlert>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DRY_RUN_LIMITS,
  ENDPOINTS,
  MODES,
  REJECT_REASONS,
  dryRunAutoRouter,
  effectiveProfileMode,
  parseWarning,
  type AutoRouterConfig,
  type DryRunInput,
  type DryRunResult,
  type Endpoint,
  type Mode,
  type RejectReason,
  type Tier
} from '@/api/autoRouter'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxInput, GxSelect, GxSpinner, GxTag, GxTextArea, GxToggle } from '@/components/base'
import { CardHeader, DrawerSection } from '@/components/house'

/**
 * Tab A · 确定性试跑：与网关同一条路由与候选评估，只读、无副作用。
 * 「使用当前未保存草稿」把页面草稿作为 draft_config 发给服务端，仅对这一次模拟生效。
 */
const props = defineProps<{
  config: AutoRouterConfig
  serverMode: Mode
}>()

const emit = defineEmits<{
  (e: 'draft-changed', used: boolean): void
  (e: 'selection', sel: { group_id?: number; model?: string }): void
}>()

const { t, te } = useI18n()

const form = reactive({
  model: '',
  endpoint: 'chat' as Endpoint,
  groupId: '',
  userId: '',
  prompt: '',
  systemPrompt: '',
  hasTools: false,
  isToolTurn: false,
  hasToolError: false,
  useClassifier: true,
  modeOverride: '' as Mode | '',
  useDraft: false
})

const errors = reactive<{ group?: string; user?: string; prompt?: string; system?: string; draft?: string }>({})
const running = ref(false)
const result = ref<DryRunResult | null>(null)
const error = ref('')

const modelOptions = computed(() =>
  props.config.profiles.filter((p) => p.enabled).map((p) => ({ value: p.model_name, label: `${p.label} · ${p.model_name}` }))
)

// The first profile is the default; a deleted one falls back to the head of the list.
watch(
  modelOptions,
  (opts) => {
    if (!opts.some((o) => o.value === form.model)) form.model = String(opts[0]?.value ?? '')
  },
  { immediate: true }
)

watch(
  () => form.useDraft,
  (v) => emit('draft-changed', v)
)

// The assistant's summary follows the dry-run form: only the chosen group and model.
watch(
  [() => form.groupId, () => form.model],
  () => {
    const g = Number(form.groupId)
    emit('selection', {
      group_id: Number.isInteger(g) && g > 0 ? g : undefined,
      model: form.model || undefined
    })
  },
  { immediate: true }
)

const endpointOptions = computed(() =>
  ENDPOINTS.map((e) => ({ value: e, label: e }))
)
const modeOptions = computed(() => [
  { value: '', label: t('autoRouter.sandbox.dryRun.modeOverrideInherit', { mode: props.serverMode }) },
  ...MODES.map((m) => ({ value: m, label: m }))
])

function setModeOverride(value: string | number | boolean | null): void {
  form.modeOverride = MODES.find((m) => m === value) ?? ''
}

function endpointOf(value: string | number | boolean | null): Endpoint {
  return ENDPOINTS.find((e) => e === value) ?? 'chat'
}

const pathLabel = computed(() => {
  const path = result.value?.steps.step1.path ?? ''
  if (!path) return '—'
  const key = `autoRouter.sandbox.dryRun.path.${path}`
  return te(key) ? t(key) : path
})

function tierLabel(tier?: Tier): string {
  if (!tier) return '—'
  const key = `autoRouter.step1.tier.${tier}`
  return te(key) ? t(key) : tier
}

function rejectLabel(reason?: RejectReason): string {
  if (!reason) return ''
  const key = `autoRouter.sandbox.dryRun.reject.${reason}`
  return te(key) ? t(key) : reason
}

const latency = computed(() => `${(result.value?.steps.step1.latency_ms ?? 0).toFixed(1)} ms`)

/** The same translation the page uses for its warning list; an unknown code shows as written. */
const warningTexts = computed(() => {
  const out: string[] = []
  for (const w of result.value?.warnings ?? []) {
    const { code, arg } = parseWarning(w)
    if (code === 'db_config_corrupt' || code === 'force_off_active') continue
    const key = `autoRouter.alert.warning.${code}`
    if (!te(key)) {
      out.push(t('autoRouter.alert.warning.unknown', { warning: w }))
      continue
    }
    const tierKey = `autoRouter.step1.tier.${arg}`
    out.push(t(key, { tier: te(tierKey) ? t(tierKey) : arg }))
  }
  return out
})

/** The mode the tested entry actually ran under (its own override over the simulated global mode). */
const effectiveModeLabel = computed(() => {
  if (!result.value) return ''
  const p = props.config.profiles.find((x) => x.model_name === form.model)
  return effectiveProfileMode({ mode: result.value.simulated_mode }, p ?? { mode: '' })
})

/** Whether the tested entry is in local shadow (its own mode) or follows the global shadow. */
const shadowIsLocal = computed(() => {
  const p = props.config.profiles.find((x) => x.model_name === form.model)
  return p?.mode === 'shadow'
})

const scoreItems = computed(() =>
  Object.entries(result.value?.steps.step1.scores ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => ({ key, value: value.toFixed(2) }))
)

/** The backend caps bytes, not UTF-16 code units: a long Chinese prompt must be refused here too. */
function byteLen(s: string): number {
  return new TextEncoder().encode(s).length
}

function validate(): boolean {
  errors.group = undefined
  errors.user = undefined
  errors.prompt = undefined
  errors.system = undefined
  errors.draft = undefined
  const group = Number(form.groupId)
  if (!form.groupId.trim() || !Number.isInteger(group) || group < 1) errors.group = t('autoRouter.sandbox.dryRun.groupRequired')
  if (form.userId.trim()) {
    const user = Number(form.userId)
    if (!Number.isInteger(user) || user < 1) errors.user = t('autoRouter.sandbox.dryRun.userInvalid')
  }
  if (!form.prompt.trim()) errors.prompt = t('autoRouter.sandbox.dryRun.promptRequired')
  else if (byteLen(form.prompt) > DRY_RUN_LIMITS.prompt) {
    errors.prompt = t('autoRouter.sandbox.dryRun.promptTooLarge', { max: DRY_RUN_LIMITS.prompt })
  }
  if (byteLen(form.systemPrompt) > DRY_RUN_LIMITS.systemPrompt) {
    errors.system = t('autoRouter.sandbox.dryRun.systemTooLarge', { max: DRY_RUN_LIMITS.systemPrompt })
  }
  if (form.useDraft && byteLen(JSON.stringify(props.config)) > DRY_RUN_LIMITS.draftConfig) {
    errors.draft = t('autoRouter.sandbox.dryRun.draftTooLarge', { max: DRY_RUN_LIMITS.draftConfig })
  }
  return !errors.group && !errors.user && !errors.prompt && !errors.system && !errors.draft
}

function payload(): DryRunInput {
  const body: DryRunInput = {
    model: form.model,
    group_id: Number(form.groupId),
    endpoint: form.endpoint,
    prompt: form.prompt,
    use_classifier: form.useClassifier
  }
  if (form.systemPrompt.trim()) body.system_prompt = form.systemPrompt
  if (form.userId.trim()) body.user_id = Number(form.userId)
  // Only the flags the operator turned on: an unset field means "not a tool turn".
  if (form.hasTools) body.has_tools = true
  if (form.isToolTurn) body.is_tool_turn = true
  if (form.hasToolError) body.has_tool_error = true
  if (form.modeOverride) body.mode_override = form.modeOverride
  if (form.useDraft) body.draft_config = props.config
  return body
}

async function run(): Promise<void> {
  if (running.value || !validate()) return
  running.value = true
  error.value = ''
  result.value = null
  try {
    result.value = await dryRunAutoRouter(payload())
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    running.value = false
  }
}

function reset(): void {
  form.prompt = ''
  form.systemPrompt = ''
  form.groupId = ''
  form.userId = ''
  form.hasTools = false
  form.isToolTurn = false
  form.hasToolError = false
  form.useDraft = false
  form.modeOverride = ''
  form.useClassifier = true
  result.value = null
  error.value = ''
  errors.group = undefined
  errors.user = undefined
  errors.prompt = undefined
  errors.system = undefined
  errors.draft = undefined
}

// Keep the reject-label helper honest about the backend's enum.
void REJECT_REASONS
</script>
