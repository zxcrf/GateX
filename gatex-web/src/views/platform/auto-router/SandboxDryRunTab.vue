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
          <label for="ar-run-group" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.groupId') }}</label>
          <GxSelect
            id="ar-run-group"
            :model-value="form.groupId"
            :options="groupOptions"
            :searchable="true"
            :creatable="true"
            :creatable-prefix="t('autoRouter.sandbox.dryRun.groupIdCreatable')"
            :loading="groupsLoading"
            :placeholder="groupPlaceholder"
            :aria-label="t('autoRouter.sandbox.dryRun.groupId')"
            data-test="ar-run-group"
            @update:model-value="(v) => (form.groupId = String(v ?? ''))"
          />
          <p v-if="groupsFailed" class="mt-1 text-caption text-warning-700" data-test="ar-run-group-fallback">
            {{ t('autoRouter.sandbox.dryRun.groupLoadFailed') }}
          </p>
          <p v-if="errors.group" class="gx-form-error" data-test="ar-run-group-error">{{ errors.group }}</p>
        </div>

        <div class="sm:col-span-2">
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

        <div class="sm:col-span-2">
          <div class="mb-2 flex flex-wrap items-center gap-1.5">
            <span class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.presetsTitle') }}</span>
            <GxButton
              v-for="preset in DRY_RUN_PRESETS"
              :key="preset.key"
              size="sm"
              :data-test="`ar-run-preset-${preset.key}`"
              @click="applyPreset(preset)"
            >
              {{ t(`autoRouter.sandbox.dryRun.presets.${preset.key}.label`) }}
            </GxButton>
          </div>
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

        <div class="space-y-1 sm:col-span-2">
          <label class="gx-check-label">
            <GxToggle v-model="form.useDraft" data-test="ar-run-use-draft" />
            <span>{{ t('autoRouter.sandbox.dryRun.useDraft') }}</span>
          </label>
          <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.useDraftHint') }}</p>
          <p v-if="draftAutoHint && form.useDraft" class="text-caption text-brand-600" data-test="ar-run-draft-auto-hint">
            {{ t('autoRouter.sandbox.dryRun.draftAutoHint') }}
          </p>
          <p v-if="errors.draft" class="gx-form-error" data-test="ar-run-draft-error">{{ errors.draft }}</p>
        </div>
      </div>

      <div>
        <button
          type="button"
          class="inline-flex items-center gap-1 text-caption text-brand-600 hover:text-brand-700"
          :aria-expanded="moreOpen"
          data-test="ar-run-more-toggle"
          @click="moreOpen = !moreOpen"
        >
          <GxIcon :name="moreOpen ? 'chevronUp' : 'chevronDown'" size="12px" />
          {{ moreOpen ? t('autoRouter.sandbox.dryRun.moreHide') : t('autoRouter.sandbox.dryRun.more') }}
        </button>

        <div v-show="moreOpen" class="mt-4 space-y-4" data-test="ar-run-more">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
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

            <div class="sm:col-span-2" data-test="ar-run-messages">
              <p class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.messagesSection') }}</p>
              <p class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.messagesHint') }}</p>
              <div v-if="form.messages.length" class="mt-2 space-y-2">
                <div v-for="(m, i) in form.messages" :key="i" class="flex items-start gap-2">
                  <GxSelect
                    :id="`ar-run-message-role-${i}`"
                    :model-value="m.role"
                    :options="roleOptions"
                    :searchable="false"
                    :aria-label="t('autoRouter.sandbox.dryRun.messageRole')"
                    class="w-28 shrink-0"
                    data-test="ar-run-message-role"
                    @update:model-value="(v) => (m.role = String(v ?? 'user'))"
                  />
                  <div class="min-w-0 flex-1">
                    <GxTextArea
                      :id="`ar-run-message-content-${i}`"
                      v-model="m.content"
                      rows="2"
                      :placeholder="t('autoRouter.sandbox.dryRun.messagePlaceholder')"
                      :aria-label="t('autoRouter.sandbox.dryRun.messageContent')"
                      data-test="ar-run-message-content"
                    />
                  </div>
                  <GxButton
                    variant="text"
                    size="sm"
                    :aria-label="t('autoRouter.sandbox.dryRun.removeMessage')"
                    data-test="ar-run-message-remove"
                    @click="removeMessage(i)"
                  >
                    <template #icon><GxIcon name="close" /></template>
                  </GxButton>
                </div>
              </div>
              <GxButton variant="text" size="sm" :disabled="messagesFull" data-test="ar-run-message-add" @click="addMessage">
                <template #icon><GxIcon name="plus" /></template>
                {{ t('autoRouter.sandbox.dryRun.addMessage') }}
              </GxButton>
              <p v-if="errors.messages" class="gx-form-error" data-test="ar-run-messages-error">{{ errors.messages }}</p>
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

            <div class="sm:col-span-2">
              <DrawerSection :title="t('autoRouter.sandbox.dryRun.toolsSection')">
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label class="gx-check-label">
                    <GxToggle v-model="form.hasTools" data-test="ar-run-has-tools" />
                    <span>{{ t('autoRouter.sandbox.dryRun.hasTools') }}</span>
                  </label>
                  <div v-if="form.hasTools" class="sm:col-span-2">
                    <label for="ar-run-tool-count" class="gx-form-label">{{ t('autoRouter.sandbox.dryRun.toolCount') }}</label>
                    <GxInput
                      id="ar-run-tool-count"
                      v-model="form.toolCount"
                      type="number"
                      min="0"
                      max="64"
                      data-test="ar-run-tool-count"
                    />
                    <p class="mt-1 text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.toolCountHint') }}</p>
                    <p v-if="errors.toolCount" class="gx-form-error" data-test="ar-run-tool-count-error">{{ errors.toolCount }}</p>
                  </div>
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
            </div>

            <div class="grid grid-cols-1 gap-3 sm:col-span-2 sm:grid-cols-2">
              <label class="gx-check-label">
                <GxToggle v-model="form.hasVision" data-test="ar-run-has-vision" />
                <span>{{ t('autoRouter.sandbox.dryRun.hasVision') }}</span>
              </label>
              <label class="gx-check-label">
                <GxToggle v-model="form.hasReasoning" data-test="ar-run-has-reasoning" />
                <span>{{ t('autoRouter.sandbox.dryRun.hasReasoning') }}</span>
              </label>
            </div>

            <div class="sm:col-span-2">
              <label class="gx-check-label">
                <GxToggle v-model="form.useClassifier" data-test="ar-run-classifier" />
                <span>{{ t('autoRouter.sandbox.dryRun.useClassifier') }}</span>
              </label>
            </div>
          </div>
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

        <!-- The conclusion card: the answer first, the three steps below explain it. -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-conclusion">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.conclusionTitle') }}</h4>

          <GxAlert v-if="result.error" type="warning" data-test="ar-run-result-error">{{ result.error }}</GxAlert>

          <template v-if="shadowActive">
            <div data-test="ar-run-shadow">
              <p class="mb-2 text-caption text-fg-muted" data-test="ar-run-shadow-kind">
                {{ shadowIsLocal ? t('autoRouter.sandbox.dryRun.shadowLocal') : t('autoRouter.sandbox.dryRun.shadowGlobal') }}
              </p>
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div class="rounded-md border border-border bg-surface p-2.5">
                  <p class="text-caption font-medium text-warning-700">{{ t('autoRouter.sandbox.dryRun.shadowActual') }}</p>
                  <p class="mt-1 break-all font-mono text-body font-semibold text-fg" data-test="ar-run-shadow-fallback">
                    {{ shadowFallbackModel || '—' }}
                  </p>
                  <div class="mt-1.5 flex flex-wrap items-center gap-1.5">
                    <GxTag :tone="shadowFallbackAllowed ? 'success' : 'danger'">
                      {{
                        shadowFallbackAllowed
                          ? t('autoRouter.sandbox.dryRun.shadowFallbackAllowed')
                          : t('autoRouter.sandbox.dryRun.shadowFallbackRejected')
                      }}
                    </GxTag>
                    <span v-if="!shadowFallbackAllowed && shadowFallbackReason" class="text-caption text-fg-muted">
                      {{ rejectLabel(shadowFallbackReason) }}
                    </span>
                  </div>
                </div>
                <div class="rounded-md border border-border bg-surface p-2.5">
                  <p class="text-caption font-medium text-brand-600">{{ t('autoRouter.sandbox.dryRun.shadowSuggestion') }}</p>
                  <p class="mt-1 break-all font-mono text-body font-semibold text-fg" data-test="ar-run-shadow-selected">
                    {{ shadowSelected || '—' }}
                  </p>
                  <p class="mt-1.5 text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.shadowSuggestionNote') }}</p>
                </div>
              </div>
            </div>
          </template>
          <template v-else>
            <div class="flex flex-wrap items-baseline gap-2">
              <span class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.finalModel') }}</span>
              <span v-if="selectedModel" class="break-all font-mono text-emphasis font-semibold text-fg" data-test="ar-run-final-model">
                {{ selectedModel }}
              </span>
              <span v-else class="text-emphasis font-semibold text-warning-700" data-test="ar-run-final-model">
                {{ t('autoRouter.sandbox.dryRun.step3None') }}
              </span>
            </div>
          </template>

          <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-caption text-fg-muted">
            <span>
              {{ t('autoRouter.sandbox.dryRun.conclusionProfile') }}：
              <span class="font-mono text-fg" data-test="ar-run-conclusion-profile">{{ result.steps.step3.profile || '—' }}</span>
            </span>
            <span>
              {{ t('autoRouter.sandbox.dryRun.conclusionTier') }}：
              <span class="text-fg" data-test="ar-run-conclusion-tier">{{ tierLabel(currentTier) }}</span>
            </span>
            <span>
              {{ t('autoRouter.sandbox.dryRun.conclusionLatency') }}：
              <span class="tabular-nums text-fg" data-test="ar-run-latency">{{ latency }}</span>
            </span>
          </div>
        </div>

        <!-- Step 1: the entry match and tier decision -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step1">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step1') }}</h4>
          <dl class="grid grid-cols-1 gap-x-4 gap-y-1.5 text-caption sm:grid-cols-2">
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Profile') }}</dt>
              <dd class="font-mono text-fg" data-test="ar-run-step1-profile">{{ result.steps.step3.profile || '—' }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Path') }}</dt>
              <dd class="text-fg" data-test="ar-run-path">{{ pathLabel }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Tier') }}</dt>
              <dd class="text-fg" data-test="ar-run-tier">{{ tierLabel(currentTier) }}</dd>
            </div>
            <div class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Reason') }}</dt>
              <dd class="text-fg" data-test="ar-run-reason">{{ reasonText || '—' }}</dd>
            </div>
            <div v-if="degradedText" class="flex gap-1.5 sm:col-span-2">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Degraded') }}</dt>
              <dd class="text-warning-700" data-test="ar-run-degraded">{{ degradedText }}</dd>
            </div>
            <div v-if="shadowPathLabel" class="flex gap-1.5">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1ShadowPath') }}</dt>
              <dd class="text-fg" data-test="ar-run-shadow-path">{{ shadowPathLabel }}</dd>
            </div>
            <div v-if="shadowReasonText" class="flex gap-1.5 sm:col-span-2">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1ShadowReason') }}</dt>
              <dd class="text-fg" data-test="ar-run-shadow-reason">{{ shadowReasonText }}</dd>
            </div>
            <div v-if="scoreItems.length" class="flex gap-1.5 sm:col-span-2">
              <dt class="shrink-0 text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step1Scores') }}</dt>
              <dd class="flex flex-wrap gap-1.5">
                <GxTag v-for="s in scoreItems" :key="s.key" tone="neutral">{{ s.key }}: {{ s.value }}</GxTag>
              </dd>
            </div>
          </dl>
        </div>

        <!-- Step 2: the candidate pool in the entry's effective pool order (the backend's order), with the selected one marked -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step2">
          <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
            <h4 class="text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step2') }}</h4>
            <span class="text-caption text-fg-muted">
              {{ t('autoRouter.sandbox.dryRun.step2Tier') }}：
              <span class="text-fg" data-test="ar-run-step2-tier">{{ tierLabel(currentTier) }}</span>
            </span>
          </div>
          <p class="mb-2 text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step2Hint') }}</p>
          <p v-if="!candidates.length" class="text-caption text-fg-muted">{{ t('autoRouter.sandbox.dryRun.step2Empty') }}</p>
          <ul v-else class="space-y-1.5">
            <li
              v-for="(c, index) in candidates"
              :key="c.code"
              :class="[
                'flex flex-wrap items-center gap-2 rounded-md border border-border bg-surface px-2 py-1.5 text-caption',
                isCandidateSelected(c) && 'ring-1 ring-brand-500'
              ]"
              data-test="ar-run-candidate"
            >
              <span class="w-5 shrink-0 tabular-nums text-fg-muted" data-test="ar-run-candidate-rank">{{ c.priority ?? index + 1 }}</span>
              <code class="font-mono text-fg" data-test="ar-run-candidate-code">{{ c.code }}</code>
              <GxTag :tone="c.allowed ? 'success' : 'danger'">
                {{ c.allowed ? t('autoRouter.sandbox.dryRun.step2Allowed') : t('autoRouter.sandbox.dryRun.step2Rejected') }}
              </GxTag>
              <GxTag v-if="c.source === 'override'" tone="brand" data-test="ar-run-candidate-source">
                {{ t('autoRouter.sandbox.dryRun.step2SourceOverride') }}
              </GxTag>
              <GxTag v-else-if="c.source === 'global'" tone="neutral" data-test="ar-run-candidate-source">
                {{ t('autoRouter.sandbox.dryRun.step2SourceGlobal') }}
              </GxTag>
              <GxTag v-if="isCandidateSelected(c)" tone="brand" data-test="ar-run-candidate-selected">
                {{ selectedCandidateLabel }}
              </GxTag>
              <GxTag v-else-if="isCandidateShadowFallback(c)" tone="warning" data-test="ar-run-candidate-shadow-fallback">
                {{ t('autoRouter.sandbox.dryRun.step2ShadowFallback') }}
              </GxTag>
              <GxTag v-else-if="c.soft_skipped && c.allowed" tone="warning" data-test="ar-run-candidate-soft-skipped">
                {{ t('autoRouter.sandbox.dryRun.step2SoftSkipped') }}
              </GxTag>
              <GxTag v-else-if="c.allowed" tone="neutral" data-test="ar-run-candidate-unused">
                {{ t('autoRouter.sandbox.dryRun.step2Unused') }}
              </GxTag>
              <span v-if="!c.allowed" class="text-fg-muted">{{ rejectLabel(c.reason) }}</span>
            </li>
          </ul>
        </div>

        <!-- Step 3: a compact landing line (the conclusion card already carries the answer) -->
        <div class="rounded-lg border border-border bg-surface-2 p-3" data-test="ar-run-step3">
          <h4 class="mb-2 text-body font-medium text-fg">{{ t('autoRouter.sandbox.dryRun.step3') }}</h4>
          <p class="flex flex-wrap items-center gap-1.5 text-caption text-fg-muted">
            <span class="font-mono text-fg" data-test="ar-run-step3-profile">{{ result.steps.step3.profile || '—' }}</span>
            <span aria-hidden="true">→</span>
            <span class="font-mono text-fg" data-test="ar-run-selected">
              {{ result.steps.step3.selected_model || t('autoRouter.sandbox.dryRun.step3None') }}
            </span>
          </p>
        </div>

        <GxAlert v-if="warningTexts.length" type="info" :title="t('autoRouter.sandbox.dryRun.warnings')" data-test="ar-run-warnings">
          <ul class="space-y-1">
            <li v-for="(w, i) in warningTexts" :key="i">{{ w }}</li>
          </ul>
        </GxAlert>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  DRY_RUN_LIMITS,
  ENDPOINTS,
  MODES,
  REJECT_REASONS,
  dryRunAutoRouter,
  effectiveProfileMode,
  type AutoRouterConfig,
  type CatalogModel,
  type DryRunInput,
  type DryRunResult,
  type Endpoint,
  type Mode,
  type RejectReason,
  type Tier
} from '@/api/autoRouter'
import { getAvailableGroups } from '@/api/groups'
import type { Group } from '@/api/types'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxInput, GxSelect, GxSpinner, GxTag, GxTextArea, GxToggle } from '@/components/base'
import { CardHeader, DrawerSection } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { translateDegradedReason, translateDryRunPath, translateDryRunReason } from './dryRunReason'
import { translateWarnings } from './warnings'

/**
 * Tab A · 确定性试跑：与网关同一条路由与候选评估，只读、无副作用。
 * 「使用当前未保存草稿」把页面草稿作为 draft_config 发给服务端，仅对这一次模拟生效。
 */
const props = defineProps<{
  config: AutoRouterConfig
  serverMode: Mode
  /** The published catalog, forwarded by the drawer; the dry-run warning list no longer filters on it. */
  catalog: CatalogModel[]
  /** The page has unsaved edits: opening the drawer defaults to simulating the draft. */
  dirty: boolean
  /** The drawer is open; used to apply the dirty-draft default on each open. */
  open: boolean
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
  messages: [] as Array<{ role: string; content: string }>,
  hasTools: false,
  toolCount: '',
  hasVision: false,
  hasReasoning: false,
  isToolTurn: false,
  hasToolError: false,
  useClassifier: true,
  modeOverride: '' as Mode | '',
  useDraft: false
})

const errors = reactive<{ group?: string; user?: string; prompt?: string; system?: string; messages?: string; toolCount?: string; draft?: string }>({})
const running = ref(false)
const result = ref<DryRunResult | null>(null)
const error = ref('')
const moreOpen = ref(false)
const draftAutoHint = ref(false)

const groups = ref<Group[]>([])
const groupsLoading = ref(false)
const groupsFailed = ref(false)

interface DryRunPreset {
  key: 'greeting' | 'goCode' | 'stacktrace' | 'toolCall'
  hasTools: boolean
  toolCount: string
  isToolTurn: boolean
}

const DRY_RUN_PRESETS: DryRunPreset[] = [
  { key: 'greeting', hasTools: false, toolCount: '', isToolTurn: false },
  { key: 'goCode', hasTools: false, toolCount: '', isToolTurn: false },
  { key: 'stacktrace', hasTools: false, toolCount: '', isToolTurn: false },
  { key: 'toolCall', hasTools: true, toolCount: '2', isToolTurn: true }
]

function applyPreset(preset: DryRunPreset): void {
  form.prompt = t(`autoRouter.sandbox.dryRun.presets.${preset.key}.prompt`)
  form.hasTools = preset.hasTools
  form.toolCount = preset.toolCount
  form.isToolTurn = preset.isToolTurn
  form.hasToolError = false
  errors.prompt = undefined
  errors.toolCount = undefined
}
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
    // Default to the first group once, unless the operator already typed an id.
    if (!form.groupId.trim() && list.length) form.groupId = String(list[0].id)
  } catch {
    // The selector stays creatable: a numeric id can still be typed by hand.
    groupsFailed.value = true
  } finally {
    groupsLoading.value = false
  }
}

onMounted(() => {
  void loadGroups()
})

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
  (v) => {
    emit('draft-changed', v)
    if (!v) draftAutoHint.value = false
  }
)

// Opening the drawer with unsaved page edits defaults to simulating the draft.
watch(
  () => [props.open, props.dirty] as const,
  ([open, dirty]) => {
    if (!open) return
    form.useDraft = dirty
    draftAutoHint.value = dirty
  },
  { immediate: true }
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
  ENDPOINTS.map((e) => ({ value: e, label: t(`autoRouter.sandbox.dryRun.endpointLabel.${e}`) }))
)
const modeOptions = computed(() => [
  {
    value: '',
    label: t('autoRouter.sandbox.dryRun.modeOverrideInherit', {
      mode: t(`autoRouter.sandbox.dryRun.modeLabel.${props.serverMode}`)
    })
  },
  ...MODES.map((m) => ({ value: m, label: t(`autoRouter.sandbox.dryRun.modeLabel.${m}`) }))
])

function setModeOverride(value: string | number | boolean | null): void {
  form.modeOverride = MODES.find((m) => m === value) ?? ''
}

function endpointOf(value: string | number | boolean | null): Endpoint {
  return ENDPOINTS.find((e) => e === value) ?? 'chat'
}

/** A history turn's role: the gateway's own role names, labelled in the operator's language. */
const ROLE_KEYS: Record<string, string> = {
  user: 'autoRouter.sandbox.dryRun.roleUser',
  assistant: 'autoRouter.sandbox.dryRun.roleAssistant',
  system: 'autoRouter.sandbox.dryRun.roleSystem',
  developer: 'autoRouter.sandbox.dryRun.roleDeveloper'
}
const roleOptions = computed(() => Object.entries(ROLE_KEYS).map(([value, key]) => ({ value, label: t(key) })))

const messagesFull = computed(() => form.messages.length >= DRY_RUN_LIMITS.messages)

function addMessage(): void {
  if (messagesFull.value) return
  form.messages.push({ role: 'user', content: '' })
}

function removeMessage(index: number): void {
  form.messages.splice(index, 1)
}

const tr = { t: (key: string, named?: Record<string, unknown>) => t(key, named ?? {}), te: (key: string) => te(key) }

const pathLabel = computed(() => translateDryRunPath(result.value?.steps.step1.path, tr) || '—')
/** The pre-shadow path and reason: only present when the decision was recorded in shadow. */
const shadowPathLabel = computed(() => translateDryRunPath(result.value?.steps.step1.shadow_path, tr))
const shadowReasonText = computed(() => translateDryRunReason(result.value?.steps.step1.shadow_reason, tr))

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

/** The same translation the page uses for its warning list (merged Anthropic hint, unknown codes as written). */
const warningTexts = computed(() => translateWarnings(result.value?.warnings, tr))

const reasonText = computed(() => translateDryRunReason(result.value?.steps.step1.reason, tr))

const degradedText = computed(() => translateDegradedReason(result.value?.steps.step1.degraded_reason, tr))

/** The mode the tested entry actually ran under (its own override over the simulated global mode). */
const effectiveModeLabel = computed(() => {
  if (!result.value) return ''
  const p = props.config.profiles.find((x) => x.model_name === form.model)
  const eff = effectiveProfileMode({ mode: result.value.simulated_mode }, p ?? { mode: '' })
  return t(`autoRouter.sandbox.dryRun.modeLabel.${eff}`)
})

/** Whether the tested entry is in local shadow (its own mode) or follows the global shadow. */
const shadowIsLocal = computed(() => {
  const p = props.config.profiles.find((x) => x.model_name === form.model)
  return p?.mode === 'shadow'
})

const shadow = computed(() => result.value?.steps.step3.shadow)
const shadowActive = computed(() => !!shadow.value?.active)
const shadowFallbackModel = computed(() => shadow.value?.shadow_fallback_model ?? '')
const shadowSelected = computed(() => shadow.value?.shadow_selected ?? '')
const shadowFallbackAllowed = computed(() => !!shadow.value?.fallback_allowed)
const shadowFallbackReason = computed(() => shadow.value?.fallback_reason)
const selectedModel = computed(() => result.value?.steps.step3.selected_model ?? '')

/** The tier whose pool is being screened: the decision's final tier. */
const currentTier = computed<Tier | undefined>(() => result.value?.steps.step1.tier || result.value?.steps.step3.tier)

/** The screened candidates as the backend returned them: already the entry's effective pool order. */
const candidates = computed(() => result.value?.steps.step2 ?? [])

/** In shadow mode the rules' pick is the suggestion; otherwise the selected model is the hit. */
const selectedCandidateCode = computed(() => (shadowActive.value ? shadowSelected.value : selectedModel.value))
const selectedCandidateLabel = computed(() =>
  shadowActive.value
    ? t('autoRouter.sandbox.dryRun.step2ShadowSelected')
    : t('autoRouter.sandbox.dryRun.step2Selected')
)

function isSelectedCandidate(c: { code: string }): boolean {
  return !!selectedCandidateCode.value && c.code === selectedCandidateCode.value
}

/**
 * Whether this row carries the hit badge.
 *
 * In shadow the backend's own flag points at the real forward (the fallback), not at the rules' pick,
 * so it cannot answer "which row is the suggestion": compare with the suggested model instead.
 * Otherwise the backend's flag wins, and an older response without it falls back to the model comparison.
 */
function isCandidateSelected(c: { code: string; selected?: boolean }): boolean {
  if (shadowActive.value) return isSelectedCandidate(c)
  return typeof c.selected === 'boolean' ? c.selected : isSelectedCandidate(c)
}

/** The row the online traffic actually went to (the fallback), when it differs from the suggestion. */
function isCandidateShadowFallback(c: { code: string }): boolean {
  if (!shadowActive.value || !shadowFallbackModel.value) return false
  return c.code === shadowFallbackModel.value && !isSelectedCandidate(c)
}

const scoreItems = computed(() =>
  Object.entries(result.value?.steps.step1.scores ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => ({ key, value: value.toFixed(2) }))
)

/** The backend caps bytes, not UTF-16 code units: a long Chinese prompt must be refused here too. */
function byteLen(s: string): number {
  return new TextEncoder().encode(s).length
}

/** The tool count is only meaningful with tools; absent is fine (the backend walks one tool). */
const TOOL_COUNT_MIN = 0
const TOOL_COUNT_MAX = 64

function messagesError(): string | undefined {
  if (form.messages.length > DRY_RUN_LIMITS.messages) {
    return t('autoRouter.sandbox.dryRun.messagesTooMany', { max: DRY_RUN_LIMITS.messages })
  }
  for (const m of form.messages) {
    // An empty turn has no meaning to the router: every added row must carry something.
    if (!m.content.trim()) return t('autoRouter.sandbox.dryRun.messageEmpty')
    if (byteLen(m.content) > DRY_RUN_LIMITS.messageBytes) {
      return t('autoRouter.sandbox.dryRun.messageTooLarge', { max: DRY_RUN_LIMITS.messageBytes })
    }
  }
  return undefined
}

function toolCountError(): string | undefined {
  if (!form.hasTools || !form.toolCount.trim()) return undefined
  const n = Number(form.toolCount)
  if (!Number.isInteger(n) || n < TOOL_COUNT_MIN || n > TOOL_COUNT_MAX) {
    return t('autoRouter.advanced.rangeError', { min: TOOL_COUNT_MIN, max: TOOL_COUNT_MAX })
  }
  return undefined
}

function validate(): boolean {
  errors.group = undefined
  errors.user = undefined
  errors.prompt = undefined
  errors.system = undefined
  errors.messages = undefined
  errors.toolCount = undefined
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
  errors.messages = messagesError()
  errors.toolCount = toolCountError()
  if (byteLen(form.systemPrompt) > DRY_RUN_LIMITS.systemPrompt) {
    errors.system = t('autoRouter.sandbox.dryRun.systemTooLarge', { max: DRY_RUN_LIMITS.systemPrompt })
  }
  if (form.useDraft && byteLen(JSON.stringify(props.config)) > DRY_RUN_LIMITS.draftConfig) {
    errors.draft = t('autoRouter.sandbox.dryRun.draftTooLarge', { max: DRY_RUN_LIMITS.draftConfig })
  }
  return !errors.group && !errors.user && !errors.prompt && !errors.system && !errors.messages && !errors.toolCount && !errors.draft
}

function payload(): DryRunInput {
  const body: DryRunInput = {
    model: form.model,
    group_id: Number(form.groupId),
    endpoint: form.endpoint,
    prompt: form.prompt,
    use_classifier: form.useClassifier
  }
  // The history turns are placed, in order, before the current prompt by the gateway.
  if (form.messages.length) body.messages = form.messages.map((m) => ({ role: m.role || 'user', content: m.content }))
  if (form.systemPrompt.trim()) body.system_prompt = form.systemPrompt
  if (form.userId.trim()) body.user_id = Number(form.userId)
  // Only the flags the operator turned on: an unset field means "not a tool turn".
  if (form.hasTools) body.has_tools = true
  if (form.hasTools && form.toolCount.trim()) body.tool_count = Number(form.toolCount)
  if (form.hasVision) body.has_vision = true
  if (form.hasReasoning) body.has_reasoning = true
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
  form.messages = []
  form.hasTools = false
  form.toolCount = ''
  form.hasVision = false
  form.hasReasoning = false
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
  errors.messages = undefined
  errors.toolCount = undefined
  errors.draft = undefined
}

// Keep the reject-label helper honest about the backend's enum.
void REJECT_REASONS
</script>
