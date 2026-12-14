<template>
  <GxDrawer :show="show" :title="editingId ? t('catalogAdmin.form.editTitle', { code: detail?.code ?? '' }) : t('catalogAdmin.form.createTitle')" :width="600" :close-on-click-outside="false" @close="requestClose">
    <div v-if="loading" class="space-y-3" data-test="catalog-form-loading">
      <GxSkeleton v-for="i in 6" :key="i" height="32px" />
    </div>
    <GxAlert v-else-if="loadError" type="warning" data-test="catalog-form-load-error">
      <span>{{ loadError }}</span>
      <template #action><GxButton size="sm" @click="loadDetail">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>

    <form v-else id="catalog-form" class="space-y-5" novalidate autocomplete="off" @submit.prevent="submit">
      <GxAlert v-if="conflict" type="warning" role="alert" data-test="cf-conflict">
        <span>{{ t('catalogAdmin.conflict.message') }}</span>
        <template #action><GxButton size="sm" data-test="cf-use-latest" @click="useLatest">{{ t('catalogAdmin.conflict.useLatest') }}</GxButton></template>
      </GxAlert>

      <section>
        <div class="gx-form-item grid grid-cols-1 gap-x-4 gap-y-6 sm:grid-cols-2">
          <div>
            <label for="cf-platform" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('catalogAdmin.form.platform') }}</label>
            <GxSelect id="cf-platform" :model-value="form.platform" :options="platformOptions" :disabled="locked" searchable @update:model-value="(v) => onPlatform(String(v))" />
          </div>
          <div>
            <div class="flex items-baseline justify-between gap-2">
              <label for="cf-code" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('catalogAdmin.form.code') }}</label>
              <span class="text-caption text-fg-muted" data-test="cf-code-origin">{{ t('catalogAdmin.form.codeOrigin') }}</span>
            </div>
            <GxSelect
              id="cf-code"
              :model-value="form.code || null"
              :options="codeSelectOptions"
              :disabled="locked"
              :error="!!msg('code')"
              :placeholder="codePlaceholder"
              :empty-text="t('catalogAdmin.form.codeEmpty')"
              searchable
              data-test="cf-code"
              @update:model-value="onCode"
            >
              <template #selected>{{ form.code || codePlaceholder }}</template>
            </GxSelect>
            <p v-if="msg('code')" class="gx-form-error" data-test="cf-code-error">{{ msg('code') }}</p>
            <p v-else-if="!locked && candidates.data.value !== null && !providerCodes.some((x) => !x.orphan)" class="mt-1 text-caption text-warning-600" data-test="cf-code-no-providers">
              {{ t('catalogAdmin.form.codeNoProviders') }}
            </p>
          </div>
          <GxInput id="cf-name" v-model="form.display_name" :label="t('catalogAdmin.form.displayName')" :error="msg('display_name')" maxlength="100" autocomplete="off" />
          <GxInput id="cf-vendor" v-model="form.vendor" :label="t('catalogAdmin.form.vendor')" :error="msg('vendor')" maxlength="64" autocomplete="off" />
          <div>
            <label for="cf-type" class="gx-form-label">{{ t('catalogAdmin.form.modelType') }}</label>
            <GxSelect id="cf-type" :model-value="form.model_type" :options="typeOptions" :searchable="false" @update:model-value="(v) => (form.model_type = v as ModelType)" />
          </div>
          <GxInput id="cf-context" v-model="form.context_window" :label="t('catalogAdmin.form.contextWindow')" :error="msg('context_window')" inputmode="numeric" placeholder="128000" autocomplete="off" />
        </div>
        <GxTextArea id="cf-desc" v-model="form.description" :label="t('catalogAdmin.form.description')" rows="2" />
      </section>

      <section class="space-y-3 border-t border-border pt-4" data-test="cf-prices">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-body font-medium text-fg" data-test="cf-prices-title">{{ t(form.billing_mode === 'token' ? 'catalogAdmin.form.prices.token' : 'catalogAdmin.form.prices.request') }}</span>
          <div class="flex flex-wrap items-center gap-2">
            <GxButton v-if="form.billing_mode === 'token'" size="sm" data-test="cf-cache-zero" @click="fillCacheZero">{{ t('catalogAdmin.form.fillCacheZero') }}</GxButton>
            <Segmented v-model="form.billing_mode" :label="t('catalogAdmin.form.billing')" :options="billingOptions" />
          </div>
        </div>
        <div v-if="form.billing_mode === 'token'" class="grid grid-cols-2 gap-x-3 gap-y-6">
          <GxInput v-for="k in TOKEN_PRICE_KEYS" :id="`cf-${k}`" :key="k" v-model="form.token[k]" :label="t(`catalogAdmin.form.${k}`)" :error="msg(k)" required inputmode="decimal" :placeholder="t('catalogAdmin.form.pricePlaceholder')" autocomplete="off" :data-test="`cf-${k}`" />
        </div>

        <!-- 峰谷定价: the prices above are the off-peak ones; a call within a period is billed at its multiplier. -->
        <div v-if="form.billing_mode === 'token'" class="space-y-3 rounded border border-border p-3" data-test="cf-peak">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="flex items-center gap-2">
              <GxToggle :model-value="form.peak.enabled" :aria-label="t('catalogAdmin.form.peak.title')" data-test="cf-peak-toggle" @update:model-value="setPeak" />
              <span class="text-body font-medium text-fg">{{ t('catalogAdmin.form.peak.title') }}</span>
            </span>
            <GxButton size="sm" data-test="cf-peak-deepseek" @click="form.peak = deepSeekPeak()">{{ t('catalogAdmin.form.peak.deepseek') }}</GxButton>
          </div>
          <p class="text-caption text-fg-muted">{{ t('catalogAdmin.form.peak.hint') }}</p>
          <template v-if="form.peak.enabled">
            <div class="grid grid-cols-1 gap-x-3 gap-y-3 sm:grid-cols-2">
              <div>
                <label for="cf-peak-tz" class="gx-form-label">{{ t('catalogAdmin.form.peak.timezone') }}</label>
                <GxSelect
                  id="cf-peak-tz"
                  :model-value="form.peak.timezone"
                  :options="timezoneOptions"
                  :error="!!msg('peak.timezone')"
                  searchable
                  creatable
                  data-test="cf-peak-tz"
                  @update:model-value="(v) => (form.peak.timezone = String(v ?? ''))"
                />
                <p v-if="msg('peak.timezone')" class="gx-form-error" data-test="cf-peak-tz-error">{{ msg('peak.timezone') }}</p>
              </div>
              <label class="flex items-center gap-2 self-end pb-1.5 text-body text-fg">
                <input v-model="form.peak.weekdays_only" type="checkbox" class="gx-checkbox" data-test="cf-peak-weekdays" />
                {{ t('catalogAdmin.form.peak.weekdaysOnly') }}
              </label>
            </div>
            <ul v-if="form.peak.periods.length" class="space-y-2" data-test="cf-peak-periods">
              <li v-for="(p, i) in form.peak.periods" :key="i" class="space-y-1" data-test="cf-peak-period">
                <div class="flex items-center gap-2">
                  <GxInput v-model="p.start_time" class="w-24" :aria-label="t('catalogAdmin.form.peak.start', { n: i + 1 })" placeholder="09:00" maxlength="5" autocomplete="off" data-test="cf-peak-start" />
                  <span class="text-fg-muted" aria-hidden="true">–</span>
                  <GxInput v-model="p.end_time" class="w-24" :aria-label="t('catalogAdmin.form.peak.end', { n: i + 1 })" placeholder="12:00" maxlength="5" autocomplete="off" data-test="cf-peak-end" />
                  <span class="text-fg-muted" aria-hidden="true">×</span>
                  <GxInput v-model="p.multiplier" class="w-20" :aria-label="t('catalogAdmin.form.peak.multiplier', { n: i + 1 })" inputmode="decimal" placeholder="2" autocomplete="off" data-test="cf-peak-multiplier" />
                  <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-tertiary hover:text-fg" :aria-label="t('catalogAdmin.form.peak.remove', { n: i + 1 })" data-test="cf-peak-remove" @click="form.peak.periods.splice(i, 1)">×</button>
                </div>
                <p v-if="msg(`peak.${i}`)" class="gx-form-error" data-test="cf-peak-error">{{ msg(`peak.${i}`) }}</p>
              </li>
            </ul>
            <p v-if="msg('peak.periods')" class="gx-form-error" data-test="cf-peak-periods-error">{{ msg('peak.periods') }}</p>
            <GxButton size="sm" :disabled="form.peak.periods.length >= MAX_PEAK_PERIODS" data-test="cf-peak-add" @click="addPeriod">{{ t('catalogAdmin.form.peak.add') }}</GxButton>
            <p v-if="peakRate > 1" class="text-body text-fg" data-test="cf-peak-prices">
              {{ t('catalogAdmin.form.peak.prices', { rate: peakRate }) }}
              <span v-for="k in TOKEN_PRICE_KEYS" :key="k" class="mr-3 inline-block">{{ t(`catalogAdmin.form.${k}`) }} {{ peakPriceOf(k) }}</span>
            </p>
          </template>
          <p v-if="msg('time_pricing')" class="gx-form-error" data-test="cf-peak-server-error">{{ msg('time_pricing') }}</p>
        </div>
        <GxInput v-else id="cf-per-request" v-model="form.per_request" :label="t('catalogAdmin.form.per_request_price')" :error="msg('per_request_price')" required inputmode="decimal" :placeholder="t('catalogAdmin.form.pricePlaceholder')" autocomplete="off" data-test="cf-per-request" />
      </section>

      <section class="space-y-3 border-t border-border pt-4" data-test="cf-sources">
        <div>
          <span class="block text-body font-medium text-fg">{{ t('catalogAdmin.form.primarySources') }}</span>
          <p class="mt-0.5 text-caption text-fg-muted">{{ t('catalogAdmin.form.primarySourcesHint') }}</p>
        </div>
        <GxAlert v-if="candidates.error.value" type="warning" data-test="cf-candidates-error">
          <span>{{ t('catalogAdmin.form.candidatesFailed') }}</span>
          <template #action><GxButton size="sm" @click="candidates.reload">{{ t('house.list.retry') }}</GxButton></template>
        </GxAlert>
        <GxAlert v-if="form.sources.length && !hasEnabledPrimary" type="warning" data-test="cf-no-primary-warning">
          <span>{{ t('catalogAdmin.form.noPrimaryWarning') }}</span>
        </GxAlert>
        <ul v-if="primarySources.length" class="divide-y divide-border rounded border border-border" data-test="cf-source-list">
          <li v-for="entry in primarySources" :key="entry.source.account_id" class="space-y-3 px-3 py-3" :data-account="entry.source.account_id">
            <div class="flex items-center justify-between gap-2">
              <span class="flex min-w-0 items-center gap-1.5 text-body font-medium text-fg">
                <span :class="['inline-block h-2 w-2 shrink-0 rounded-full', healthDot(healthOf(entry.source.account_id))]" :title="t(`catalogAdmin.health.${healthOf(entry.source.account_id)}`)"></span>
                <span class="truncate">{{ accountLabel(entry.source.account_id) }}</span>
              </span>
              <div class="flex shrink-0 items-center gap-2">
                <GxToggle v-model="entry.source.enabled" :aria-label="t('catalogAdmin.form.enabled')" />
                <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-tertiary hover:text-fg" :aria-label="t('catalogAdmin.form.removeSource', { name: accountLabel(entry.source.account_id) })" data-test="cf-source-remove" @click="removeSourceAt(entry.index)">×</button>
              </div>
            </div>
            <div>
              <label class="gx-form-label">{{ t('catalogAdmin.form.upstreamModel') }}</label>
              <GxSelect
                :model-value="entry.source.upstream_model"
                :options="modelOptions(entry.source.account_id, entry.source.upstream_model)"
                :placeholder="t('catalogAdmin.form.upstreamPlaceholder')"
                :empty-text="t('catalogAdmin.form.upstreamEmpty')"
                :aria-label="t('catalogAdmin.form.upstreamModel')"
                :error="!!msg(`source.${entry.index}`)"
                searchable
                @update:model-value="(v) => (entry.source.upstream_model = String(v ?? ''))"
              />
            </div>
            <p v-if="sourceMismatchMsg(entry.source)" class="text-caption text-warning-600" data-test="cf-source-mismatch">{{ sourceMismatchMsg(entry.source) }}</p>
            <p v-if="msg(`source.${entry.index}`)" class="gx-form-error" data-test="cf-source-error">{{ msg(`source.${entry.index}`) }}</p>
          </li>
        </ul>
        <p v-else class="text-body text-fg-muted" data-test="cf-no-sources">{{ t('catalogAdmin.form.noSources') }}</p>
        <GxSelect
          v-if="!candidates.error.value"
          :model-value="null"
          :options="addOptions"
          :placeholder="sourceSelectPlaceholder('addSource')"
          :disabled="!form.code.trim() || addOptions.length === 0"
          :aria-label="t('catalogAdmin.form.addSource')"
          searchable
          data-test="cf-source-add"
          @update:model-value="(v) => addSource(Number(v), 'primary')"
        />
      </section>

      <section class="space-y-3 border-t border-border pt-4" data-test="cf-fallback-section">
        <div class="flex items-start justify-between gap-3">
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <span class="text-body font-medium text-fg">{{ t('catalogAdmin.form.fallbackSection') }}</span>
              <span class="text-caption text-fg-muted" data-test="cf-fallback-status">
                {{ fallbackConfigCount > 0 ? t('catalogAdmin.form.fallbackConfigured', { n: fallbackConfigCount }) : t('catalogAdmin.form.fallbackUnconfigured') }}
              </span>
            </div>
            <p class="mt-0.5 text-caption text-fg-muted">{{ t('catalogAdmin.form.fallbackSectionHint') }}</p>
          </div>
          <button
            type="button"
            class="gx-btn gx-btn-text gx-btn-sm shrink-0"
            :aria-expanded="fallbackExpanded"
            data-test="cf-fallback-toggle"
            @click="fallbackExpanded = !fallbackExpanded"
          >
            {{ t(fallbackExpanded ? 'catalogAdmin.form.collapseFallback' : 'catalogAdmin.form.expandFallback') }}
          </button>
        </div>

        <div v-if="fallbackExpanded" class="space-y-4 rounded border border-border p-3.5" data-test="cf-fallback-body">
          <div class="space-y-3" data-test="cf-fallback-sources">
            <div>
              <span class="block text-body font-medium text-fg">{{ t('catalogAdmin.form.sameModelFallback') }}</span>
              <p class="mt-0.5 text-caption text-fg-muted">{{ t('catalogAdmin.form.sameModelFallbackHint') }}</p>
            </div>
            <ul v-if="fallbackSources.length" class="divide-y divide-border rounded border border-border" data-test="cf-fallback-source-list">
              <li v-for="entry in fallbackSources" :key="entry.source.account_id" class="space-y-3 px-3 py-3" :data-account="entry.source.account_id">
                <div class="flex items-center justify-between gap-2">
                  <span class="flex min-w-0 items-center gap-1.5 text-body font-medium text-fg">
                    <span :class="['inline-block h-2 w-2 shrink-0 rounded-full', healthDot(healthOf(entry.source.account_id))]" :title="t(`catalogAdmin.health.${healthOf(entry.source.account_id)}`)"></span>
                    <span class="truncate">{{ accountLabel(entry.source.account_id) }}</span>
                  </span>
                  <div class="flex shrink-0 items-center gap-2">
                    <GxToggle v-model="entry.source.enabled" :aria-label="t('catalogAdmin.form.enabled')" />
                    <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-tertiary hover:text-fg" :aria-label="t('catalogAdmin.form.removeSource', { name: accountLabel(entry.source.account_id) })" data-test="cf-fallback-source-remove" @click="removeSourceAt(entry.index)">×</button>
                  </div>
                </div>
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-12">
                  <div class="sm:col-span-9">
                    <label class="gx-form-label">{{ t('catalogAdmin.form.upstreamModel') }}</label>
                    <GxSelect
                      :model-value="entry.source.upstream_model"
                      :options="modelOptions(entry.source.account_id, entry.source.upstream_model)"
                      :placeholder="t('catalogAdmin.form.upstreamPlaceholder')"
                      :empty-text="t('catalogAdmin.form.upstreamEmpty')"
                      :aria-label="t('catalogAdmin.form.upstreamModel')"
                      :error="!!msg(`source.${entry.index}`)"
                      searchable
                      @update:model-value="(v) => (entry.source.upstream_model = String(v ?? ''))"
                    />
                  </div>
                  <div class="sm:col-span-3">
                    <label class="gx-form-label">{{ t('catalogAdmin.form.fallbackPriority') }}</label>
                    <GxInput
                      v-model="entry.source.fallback_priority"
                      :aria-label="t('catalogAdmin.form.fallbackPriority')"
                      :error="msg(`source.${entry.index}.priority`)"
                      placeholder="0"
                      inputmode="numeric"
                      data-test="cf-source-priority"
                    />
                    <p v-if="!msg(`source.${entry.index}.priority`)" class="mt-1 text-caption text-fg-muted">{{ t('catalogAdmin.form.fallbackPriorityHint') }}</p>
                  </div>
                </div>
                <p v-if="sourceMismatchMsg(entry.source)" class="text-caption text-warning-600" data-test="cf-source-mismatch">{{ sourceMismatchMsg(entry.source) }}</p>
                <p v-if="msg(`source.${entry.index}`)" class="gx-form-error" data-test="cf-source-error">{{ msg(`source.${entry.index}`) }}</p>
              </li>
            </ul>
            <p v-else class="text-body text-fg-muted" data-test="cf-no-fallback-sources">{{ t('catalogAdmin.form.noFallbackSources') }}</p>
            <GxSelect
              v-if="!candidates.error.value"
              :model-value="null"
              :options="addOptions"
              :placeholder="sourceSelectPlaceholder('addFallbackSource')"
              :disabled="!form.code.trim() || addOptions.length === 0"
              :aria-label="t('catalogAdmin.form.addFallbackSource')"
              searchable
              data-test="cf-fallback-source-add"
              @update:model-value="(v) => addSource(Number(v), 'fallback')"
            />
          </div>

          <div class="space-y-3 border-t border-border pt-4" data-test="cf-fallback-models">
            <div>
              <span class="block text-body font-medium text-fg">{{ t('catalogAdmin.form.fallbackModels') }}</span>
              <p class="mt-0.5 text-caption text-fg-muted">{{ t('catalogAdmin.form.fallbackModelsHint') }}</p>
            </div>
            <ul v-if="fallbackIds.length" class="divide-y divide-border rounded border border-border" data-test="cf-fallback-list">
              <li v-for="(fid, idx) in fallbackIds" :key="fid" class="flex items-center justify-between gap-2 px-3 py-2" :data-fallback-id="fid">
                <div class="flex min-w-0 items-center gap-2">
                  <span class="w-5 text-caption tabular-nums text-fg-muted">{{ idx + 1 }}.</span>
                  <span class="font-medium text-fg">{{ fallbackLabel(fid) }}</span>
                </div>
                <div class="flex items-center gap-1">
                  <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only" :disabled="idx === 0" :aria-label="t('catalogAdmin.form.moveUp', { code: fallbackLabel(fid) })" data-test="cf-fallback-up" @click="moveFallback(idx, -1)">↑</button>
                  <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only" :disabled="idx === fallbackIds.length - 1" :aria-label="t('catalogAdmin.form.moveDown', { code: fallbackLabel(fid) })" data-test="cf-fallback-down" @click="moveFallback(idx, 1)">↓</button>
                  <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-tertiary hover:text-fg" :aria-label="t('catalogAdmin.form.removeFallbackModel', { code: fallbackLabel(fid) })" data-test="cf-fallback-remove" @click="fallbackIds.splice(idx, 1)">×</button>
                </div>
              </li>
            </ul>
            <p v-else class="text-body text-fg-muted" data-test="cf-no-fallbacks">{{ t('catalogAdmin.form.noFallbackModels') }}</p>
            <GxSelect
              :model-value="null"
              :options="fallbackAddOptions"
              :placeholder="t('catalogAdmin.form.addFallbackModel')"
              :disabled="fallbackAddOptions.length === 0"
              :aria-label="t('catalogAdmin.form.addFallbackModel')"
              searchable
              data-test="cf-fallback-add"
              @update:model-value="(v) => addFallbackModel(Number(v))"
            />
          </div>
        </div>
      </section>

      <!-- 映射 are managed from the list (新建映射); here they are only shown. -->
      <section v-if="detail?.aliases?.length" class="space-y-2 border-t border-border pt-4" data-test="cf-aliases">
        <span class="block text-body font-medium text-fg">{{ t('catalogAdmin.form.aliases') }}</span>
        <div class="flex flex-wrap gap-1.5">
          <GxTag v-for="a in detail.aliases" :key="a">{{ a }}</GxTag>
        </div>
      </section>
    </form>

    <template #footer>
      <GxButton :disabled="submitting" data-test="cf-cancel" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="catalog-form" variant="primary" :loading="submitting" :disabled="submitting || loading || !!loadError" data-test="cf-save">{{ t('common.save') }}</GxButton>
    </template>
  </GxDrawer>

  <GxConfirmDialog
    :show="confirmDiscard"
    :title="t('house.form.unsavedTitle')"
    :message="t('house.form.unsavedMessage')"
    :confirm-text="t('house.form.discard')"
    :cancel-text="t('house.form.keepEditing')"
    danger
    @confirm="discard"
    @cancel="confirmDiscard = false"
  />
</template>

<script setup lang="ts">
import axios from 'axios'
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  BILLING_MODES,
  createCatalogModel,
  getCatalogModel,
  listSourceCandidates,
  MODEL_TYPES,
  setCatalogFallbackModels,
  updateCatalogModel,
  type CatalogCandidate,
  type CatalogDetail,
  type ModelType,
  type SourceHealth,
  type SourceRole
} from '@/api/catalog'
import { aliasErrorMessage, errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxSkeleton, GxTag, GxTextArea, GxToggle, useToast } from '@/components/base'
import { CURRENCY_SYMBOL, Segmented } from '@/components/house'
import { PLATFORMS, platformName } from '../providers/labels'
import {
  blankForm,
  createBody,
  deepSeekPeak,
  defaultUpstream,
  editedVersion,
  formFromDetail,
  isDirty,
  matchingCandidates,
  matchingUpstreamOptions,
  MAX_PEAK_PERIODS,
  PEAK_TIMEZONES,
  peakMultiplier,
  providerCodeOptions,
  scaledPrice,
  sourceMismatch,
  TOKEN_PRICE_KEYS,
  updateBody,
  validateForm,
  type CatalogForm,
  type FormErrors,
  type SourceRow,
  type TokenPriceKey
} from './catalogForm'

export interface PublishedModelChoice {
  id: number
  code: string
  display_name?: string
  platform: string
}

/** Create a draft model, or edit the draft of one (a published model's edit becomes its next draft). */
const props = defineProps<{ show: boolean; editingId: number | null; publishedModels?: PublishedModelChoice[] }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', detail: CatalogDetail): void }>()

const { t } = useI18n()
const toast = useToast()

const form = reactive<CatalogForm>(blankForm())
let initial: CatalogForm = blankForm()
const detail = ref<CatalogDetail | null>(null)
const loading = ref(false)
const loadError = ref('')
const submitting = ref(false)
const errors = ref<FormErrors>({})
const confirmDiscard = ref(false)
/** Someone else saved while this form was open: `detail` holds their version, the form still holds ours. */
const conflict = ref(false)
let loadSeq = 0

/** The API key accounts of the form's platform that can be sources: read when the drawer opens or the platform changes. */
const candidates = {
  data: ref<CatalogCandidate[] | null>(null),
  error: ref<string | null>(null),
  reload: loadCandidates
}
let candidateSeq = 0
let candidateAbort: AbortController | null = null

function stopCandidates(): void {
  candidateSeq++
  candidateAbort?.abort()
}

async function loadCandidates(): Promise<void> {
  stopCandidates()
  const seq = candidateSeq
  const platform = form.platform
  candidateAbort = new AbortController()
  candidates.error.value = null
  candidates.data.value = null
  try {
    const res = await listSourceCandidates(platform, candidateAbort.signal)
    if (seq === candidateSeq) candidates.data.value = res
  } catch (e) {
    if (seq !== candidateSeq || axios.isCancel(e) || (e as { code?: string } | null)?.code === 'ERR_CANCELED') return
    candidates.error.value = errorMessage(e)
  }
}

onBeforeUnmount(stopCandidates)

const locked = computed(() => !!detail.value?.code_locked)
const platformOptions = computed(() => {
  const list: string[] = [...PLATFORMS]
  if (form.platform && !list.includes(form.platform)) list.push(form.platform)
  return list.map((p) => ({ value: p, label: platformName(p) }))
})
const typeOptions = computed(() => MODEL_TYPES.map((m) => ({ value: m, label: t(`catalogAdmin.modelType.${m}`) })))
const billingOptions = computed(() => BILLING_MODES.map((b) => ({ value: b, label: t(`catalogAdmin.billing.${b}`) })))
const primarySources = computed(() =>
  form.sources.map((source, index) => ({ source, index })).filter((entry) => entry.source.source_role !== 'fallback')
)
const fallbackSources = computed(() =>
  form.sources.map((source, index) => ({ source, index })).filter((entry) => entry.source.source_role === 'fallback')
)
const hasEnabledPrimary = computed(() => primarySources.value.some((entry) => entry.source.enabled))
const fallbackExpanded = ref(false)
const fallbackConfigCount = computed(() => fallbackSources.value.length + fallbackIds.value.length)

const fallbackIds = ref<number[]>([])
const initialFallbackIds = ref<number[]>([])

const fallbackAddOptions = computed(() => {
  const selfId = detail.value?.id ?? 0
  return (props.publishedModels ?? [])
    .filter((m) => m.id !== selfId && !fallbackIds.value.includes(m.id))
    .map((m) => ({ value: m.id, label: m.display_name && m.display_name !== m.code ? `${m.code} (${m.display_name})` : m.code }))
})

function fallbackLabel(id: number): string {
  const fromDetail = detail.value?.fallback_models?.find((m) => m.model_id === id)
  if (fromDetail) return fromDetail.code
  const fromList = props.publishedModels?.find((m) => m.id === id)
  return fromList ? fromList.code : `#${id}`
}

function addFallbackModel(id: number): void {
  if (!id || fallbackIds.value.includes(id)) return
  fallbackIds.value.push(id)
}

function moveFallback(idx: number, delta: number): void {
  const next = idx + delta
  if (next < 0 || next >= fallbackIds.value.length) return
  const arr = [...fallbackIds.value]
  ;[arr[idx], arr[next]] = [arr[next], arr[idx]]
  fallbackIds.value = arr
}

/** 峰谷定价 */
const timezoneOptions = computed(() => {
  const list: string[] = [...PEAK_TIMEZONES]
  if (form.peak.timezone && !list.includes(form.peak.timezone)) list.push(form.peak.timezone)
  return list.map((z) => ({ value: z, label: z === 'Asia/Shanghai' ? t('catalogAdmin.form.peak.beijing') : z }))
})
const peakRate = computed(() => peakMultiplier(form.peak))
const peakPriceOf = (k: TokenPriceKey): string => {
  const v = scaledPrice(form.token[k], peakRate.value)
  return v ? `${CURRENCY_SYMBOL}${v}` : '-'
}

/** On with no periods yet: DeepSeek's official ones, the usual reason to turn it on. */
function setPeak(on: boolean): void {
  if (on && form.peak.periods.length === 0) form.peak = deepSeekPeak()
  else form.peak.enabled = on
}

function addPeriod(): void {
  if (form.peak.periods.length >= MAX_PEAK_PERIODS) return
  form.peak.periods.push({ start_time: '', end_time: '', multiplier: '2' })
}

const candidateOf = (accountId: number) => candidates.data.value?.find((x) => x.account_id === accountId)
const providerCodes = computed(() => providerCodeOptions(candidates.data.value, detail.value ? form.code : ''))
const codeSelectOptions = computed(() =>
  providerCodes.value.map((x) => ({
    value: x.value,
    label: x.orphan ? t('catalogAdmin.form.codeOptionOrphan', { code: x.value }) : t('catalogAdmin.form.codeOptionCount', { code: x.value, n: x.count })
  }))
)
const codePlaceholder = computed(() =>
  candidates.data.value === null && !candidates.error.value ? t('catalogAdmin.form.codeLoading') : t('catalogAdmin.form.codePlaceholder')
)
const addOptions = computed(() =>
  matchingCandidates(candidates.data.value, form.code)
    .filter((c) => !form.sources.some((s) => s.account_id === c.account_id))
    .map((c) => ({ value: c.account_id, label: c.name }))
)

function sourceSelectPlaceholder(emptyKey: 'addSource' | 'addFallbackSource'): string {
  if (!form.code.trim()) return t('catalogAdmin.form.pickCodeFirst')
  const list = candidates.data.value
  if (list?.length === 0) return t('catalogAdmin.form.noCandidates', { platform: platformName(form.platform) })
  if (list && matchingCandidates(list, form.code).length === 0) {
    return t('catalogAdmin.form.noMatchingCandidates', { code: form.code })
  }
  return t(`catalogAdmin.form.${emptyKey}`)
}

function sourceMismatchMsg(source: SourceRow): string | null {
  const mm = sourceMismatch(candidateOf(source.account_id), form.code, source.upstream_model)
  if (!mm) return null
  if (mm.mappedCodes.length === 0) return t('catalogAdmin.form.sourceNoMapping')
  return t('catalogAdmin.form.sourceMismatch', { codes: mm.mappedCodes.join('、'), code: form.code })
}

function fillCacheZero(): void {
  form.token.cache_write_price = '0'
  form.token.cache_read_price = '0'
}

/** What the server last said about a source's account; candidates are fresher for accounts still listed. */
const knownSources = computed(() => new Map((detail.value ? editedVersion(detail.value)?.sources ?? [] : []).map((s) => [s.account_id, s])))

function healthOf(accountId: number): SourceHealth {
  const c = candidateOf(accountId)
  if (c) return c.health
  return knownSources.value.get(accountId)?.health ?? 'missing'
}

function accountLabel(accountId: number): string {
  const name = candidateOf(accountId)?.name || knownSources.value.get(accountId)?.account_name
  return name || t('catalogAdmin.form.accountMissing', { id: accountId })
}

function healthDot(h: SourceHealth): string {
  return { healthy: 'bg-success-500', unschedulable: 'bg-warning-500', disabled: 'bg-warning-500', error: 'bg-danger-500', missing: 'bg-ink-400' }[h]
}

/** One option per upstream model the account offers for the chosen code, plus the current value when typed by hand. */
function modelOptions(accountId: number, current: string) {
  const opts = matchingUpstreamOptions(candidateOf(accountId), form.code)
  if (current && !opts.some((o) => o.value === current)) opts.unshift({ value: current, label: current })
  return opts
}

function addSource(accountId: number, role: SourceRole = 'primary'): void {
  if (!accountId || form.sources.some((s) => s.account_id === accountId)) return
  const cand = candidateOf(accountId)
  const opts = matchingUpstreamOptions(cand, form.code)
  const def = defaultUpstream(cand, form.code.trim().toLowerCase())
  const upstreamModel = opts.some((o) => o.value === def) ? def : ''
  form.sources.push({
    account_id: accountId,
    upstream_model: upstreamModel,
    enabled: true,
    source_role: role,
    fallback_priority: ''
  })
  if (role === 'fallback') fallbackExpanded.value = true
}

function removeSourceAt(index: number): void {
  if (index < 0 || index >= form.sources.length) return
  form.sources.splice(index, 1)
}

function hasFallbackSourceError(errs: FormErrors): boolean {
  return fallbackSources.value.some(({ index }) => Boolean(errs[`source.${index}`] || errs[`source.${index}.priority`]))
}

/** Sources are accounts of the model's platform: a new platform starts without them and lists its own accounts. */
function onPlatform(p: string): void {
  if (p === form.platform) return
  form.platform = p
  form.code = ''
  form.sources = []
  void loadCandidates()
}

function onCode(v: unknown): void {
  const next = String(v ?? '').trim().toLowerCase()
  form.code = next
  if (!next) return
  for (const s of form.sources) {
    const cand = candidateOf(s.account_id)
    const match = cand?.models.find((m) => m.name.trim().toLowerCase() === next)
    if (match) s.upstream_model = match.upstream
  }
}

/** The existing code a GATEX_MODEL_CODE_TAKEN names (data.conflict_code), for `codeTakenKey`. */
const takenBy = ref('')

const msg = (field: string): string | undefined => {
  const key = errors.value[field]
  return key ? t(`catalogAdmin.error.${key}`, { code: takenBy.value }) : undefined
}

function reset(next: CatalogForm, fbIds: number[] = []): void {
  Object.assign(form, next)
  initial = JSON.parse(JSON.stringify(next)) as CatalogForm
  fallbackIds.value = [...fbIds]
  initialFallbackIds.value = [...fbIds]
  fallbackExpanded.value = next.sources.some((s) => s.source_role === 'fallback') || fbIds.length > 0
  errors.value = {}
  confirmDiscard.value = false
  conflict.value = false
}

async function loadDetail(): Promise<void> {
  if (!props.editingId) return
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const d = await getCatalogModel(props.editingId)
    if (seq !== loadSeq) return
    const platformChanged = d.platform !== form.platform
    detail.value = d
    reset(
      formFromDetail(d),
      (d.fallback_models ?? []).map((f) => f.model_id)
    )
    if (platformChanged || !candidates.data.value) void loadCandidates()
  } catch (e) {
    if (seq === loadSeq) loadError.value = errorMessage(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => props.show,
  (open) => {
    if (!open) {
      loadSeq++
      stopCandidates()
      return
    }
    if (props.editingId) {
      form.platform = ''
      candidates.data.value = null
      void loadDetail()
    } else {
      loadSeq++
      loading.value = false
      loadError.value = ''
      detail.value = null
      reset(blankForm())
      void loadCandidates()
    }
  },
  { immediate: true }
)

// A field's message goes away once the form changes.
watch(
  () => JSON.stringify(form),
  () => {
    if (Object.keys(errors.value).length) errors.value = validateForm(form)
  }
)

/** Server errors that belong to a field or a source row: shown there, not as a toast. */
const SOURCE_ERRORS: Record<string, string> = {
  GATEX_MODEL_ACCOUNT_NOT_FOUND: 'accountNotFound',
  GATEX_MODEL_ACCOUNT_UNSUPPORTED: 'accountUnsupported',
  GATEX_MODEL_PLATFORM_MISMATCH: 'platformMismatch',
  GATEX_MODEL_SOURCE_EXISTS: 'sourceDuplicate',
  GATEX_MODEL_INVALID: 'upstreamInvalid'
}

function fieldError(e: unknown): FormErrors | null {
  const reason = errorKey(e)
  const data = (e as { data?: { field?: string; account_id?: number; conflict_code?: string } }).data ?? {}
  if (reason === 'GATEX_MODEL_CODE_TAKEN') {
    // Another spelling of an existing code (claude-*: '.' and '-' are one name upstream).
    takenBy.value = data.conflict_code ?? ''
    return { code: data.conflict_code ? 'codeTakenKey' : 'codeTaken' }
  }
  if (data.account_id && reason && SOURCE_ERRORS[reason]) {
    const i = form.sources.findIndex((s) => s.account_id === data.account_id)
    if (i >= 0) return { [`source.${i}`]: SOURCE_ERRORS[reason] }
  }
  if (reason === 'GATEX_MODEL_INVALID' && data.field === 'code') return { code: 'codeInvalid' }
  if (reason === 'GATEX_MODEL_INVALID' && data.field?.startsWith('prices.time_pricing')) return { time_pricing: 'peakInvalid' }
  if (reason === 'GATEX_MODEL_INVALID' && data.field?.startsWith('prices.')) {
    const k = data.field.slice('prices.'.length)
    return { [form.billing_mode === 'token' ? k : 'per_request_price']: 'priceInvalid' }
  }
  return null
}

/** The other writer's version is in `detail` now; the form keeps ours, and the next save is based on theirs. */
async function loadConflict(): Promise<void> {
  if (!detail.value) return
  try {
    detail.value = await getCatalogModel(detail.value.id)
  } catch (e) {
    toast.error(errorMessage(e))
    return
  }
  conflict.value = true
}

/** Drop our changes for what the other writer saved. */
function useLatest(): void {
  if (detail.value) {
    reset(
      formFromDetail(detail.value),
      (detail.value.fallback_models ?? []).map((f) => f.model_id)
    )
  }
}

async function submit(): Promise<void> {
  if (submitting.value) return
  errors.value = validateForm(form)
  if (Object.keys(errors.value).length) {
    if (hasFallbackSourceError(errors.value)) fallbackExpanded.value = true
    return
  }
  submitting.value = true
  const isEdit = Boolean(detail.value)
  try {
    let saved = detail.value ? await updateCatalogModel(detail.value.id, updateBody(form, detail.value.row_version)) : await createCatalogModel(createBody(form))
    if (JSON.stringify(fallbackIds.value) !== JSON.stringify(initialFallbackIds.value)) {
      detail.value = saved
      saved = await setCatalogFallbackModels(saved.id, saved.row_version, fallbackIds.value)
    }
    toast.success(t(isEdit ? 'catalogAdmin.toast.saved' : 'catalogAdmin.toast.created'))
    conflict.value = false
    emit('saved', saved)
  } catch (e) {
    if (errorKey(e) === 'GATEX_MODEL_CHANGED' || errorKey(e) === 'GATEX_MODEL_VERSION_FROZEN') {
      await loadConflict()
      return
    }
    const fe = fieldError(e)
    if (fe) {
      errors.value = { ...errors.value, ...fe }
      if (hasFallbackSourceError(fe)) fallbackExpanded.value = true
    } else toast.error(aliasErrorMessage(e) ?? errorMessage(e))
  } finally {
    submitting.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  const fallbackDirty = JSON.stringify(fallbackIds.value) !== JSON.stringify(initialFallbackIds.value)
  if (!loading.value && !loadError.value && (isDirty(form, initial) || fallbackDirty)) {
    confirmDiscard.value = true
    return
  }
  emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
