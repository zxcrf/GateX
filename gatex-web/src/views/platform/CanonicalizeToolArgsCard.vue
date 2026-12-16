<template>
  <section class="gx-card space-y-4 p-4" data-test="canonicalize-settings-card">
    <CardHeader :title="t('canonicalize.title')" :subtitle="t('canonicalize.subtitle')" class="!mb-0" />

    <GxAlert v-if="!current && loadError" type="warning" data-test="canonicalize-load-error">
      <span>{{ t('canonicalize.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!current" height="120px" />

    <template v-else>
      <div role="radiogroup" :aria-label="t('canonicalize.title')" class="grid grid-cols-1 gap-3 md:grid-cols-3" data-test="canonicalize-modes">
        <button
          v-for="item in MODES"
          :key="item.value"
          type="button"
          role="radio"
          :aria-checked="draftMode === item.value"
          :disabled="saving"
          :data-test="`canonicalize-mode-${item.value}`"
          class="flex flex-col items-start gap-1.5 rounded-lg border p-3 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-60"
          :class="draftMode === item.value ? 'canon-mode-active' : 'border-border bg-surface hover:border-border-strong'"
          @click="draftMode = item.value"
        >
          <span class="inline-flex items-center gap-2 text-body font-medium text-fg">
            <span
              class="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full border"
              :class="draftMode === item.value ? 'border-brand-500' : 'border-border-strong'"
            >
              <span v-if="draftMode === item.value" class="h-2 w-2 rounded-full bg-brand-500" />
            </span>
            {{ item.label }}
          </span>
          <p class="pl-6 text-caption leading-relaxed text-fg-muted">{{ item.desc }}</p>
        </button>
      </div>

      <div v-if="draftMode === 'allowlist'" class="space-y-2 border-t border-border pt-3" data-test="canonicalize-allowlist-section">
        <div class="flex flex-col gap-2 sm:flex-row sm:items-end">
          <div class="flex-1">
            <label for="canonicalize-key-input" class="gx-form-label">{{ t('canonicalize.allowlistLabel') }}</label>
            <GxInput
              id="canonicalize-key-input"
              v-model="idInput"
              :placeholder="t('canonicalize.allowlistPlaceholder')"
              :error="idInputError"
              :disabled="saving"
              autocomplete="off"
              data-test="canonicalize-id-input"
              @keydown.enter.prevent="addIDs"
            />
          </div>
          <GxButton :disabled="saving || !idInput.trim()" :loading="searching" data-test="canonicalize-add-id" @click="addIDs">
            {{ t('canonicalize.addIds') }}
          </GxButton>
        </div>
        <p class="gx-form-help">{{ t('canonicalize.allowlistHint') }}</p>

        <div v-if="searchDone" class="rounded-lg border border-border" data-test="canonicalize-search-results">
          <p v-if="searchResults.length === 0" class="p-2 text-caption text-fg-muted" data-test="canonicalize-search-empty">
            {{ t('canonicalize.searchEmpty') }}
          </p>
          <button
            v-for="k in searchResults"
            :key="k.id"
            type="button"
            class="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-body hover:bg-surface-muted disabled:opacity-60"
            :disabled="saving || draftIDs.includes(k.id)"
            :data-test="`canonicalize-search-result-${k.id}`"
            @click="pickKey(k)"
          >
            <span class="truncate text-fg">{{ k.name }}</span>
            <span class="shrink-0 tabular-nums text-caption text-fg-muted">#{{ k.id }} · {{ t('canonicalize.searchUser', { id: k.user_id }) }}</span>
          </button>
        </div>

        <div class="flex flex-wrap items-center gap-2" data-test="canonicalize-id-chips">
          <span v-if="draftIDs.length === 0" class="text-caption text-fg-muted" data-test="canonicalize-empty-ids">
            {{ t('canonicalize.emptyAllowlist') }}
          </span>
          <GxTag v-for="id in draftIDs" :key="id" tone="brand" :data-test="`canonicalize-chip-${id}`">
            <span class="inline-flex items-center gap-1.5 tabular-nums">
              <span>#{{ id }}<template v-if="names.get(id)"> {{ names.get(id) }}</template></span>
              <button
                type="button"
                class="text-caption opacity-70 hover:opacity-100 disabled:cursor-not-allowed"
                :aria-label="t('canonicalize.removeId', { id })"
                :disabled="saving"
                :data-test="`canonicalize-remove-${id}`"
                @click="removeID(id)"
              >
                ×
              </button>
            </span>
          </GxTag>
        </div>

        <GxAlert v-if="scopedEmpty" type="warning" data-test="canonicalize-scoped-empty-warn">
          {{ t('canonicalize.scopedEmptyWarn') }}
        </GxAlert>
      </div>

      <div class="flex flex-wrap items-center gap-3 border-t border-border pt-3">
        <GxButton variant="primary" :loading="saving" :disabled="saving || !dirty || scopedEmpty" data-test="canonicalize-save" @click="save">
          {{ t('canonicalize.save') }}
        </GxButton>
        <span class="text-caption text-fg-muted">{{ t('canonicalize.propagationHint') }}</span>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getCanonicalizeSettings, updateCanonicalizeSettings, type CanonicalizeMode, type CanonicalizeSettings } from '@/api/canonicalize'
import { errorMessage } from '@/api/errors'
import { searchUsageApiKeys } from '@/api/usageRecords'
import { GxAlert, GxButton, GxInput, GxSkeleton, GxTag, useToast } from '@/components/base'
import { CardHeader, decodeEntities } from '@/components/house'

const { t } = useI18n()
const toast = useToast()

const current = ref<CanonicalizeSettings | null>(null)
const loadError = ref('')
const saving = ref(false)

const draftMode = ref<CanonicalizeMode>('off')
const draftIDs = ref<number[]>([])
const idInput = ref('')
const idInputError = ref('')
let controller: AbortController | null = null

interface KeyHit {
  id: number
  name: string
  user_id: number
}
const names = ref(new Map<number, string>())
const searchResults = ref<KeyHit[]>([])
const searchDone = ref(false)
const searching = ref(false)
let searchController: AbortController | null = null

const MODES = computed<Array<{ value: CanonicalizeMode; label: string; desc: string }>>(() => [
  { value: 'off', label: t('canonicalize.modes.off.label'), desc: t('canonicalize.modes.off.desc') },
  { value: 'allowlist', label: t('canonicalize.modes.allowlist.label'), desc: t('canonicalize.modes.allowlist.desc') },
  { value: 'all', label: t('canonicalize.modes.all.label'), desc: t('canonicalize.modes.all.desc') }
])

const scopedEmpty = computed(() => draftMode.value === 'allowlist' && draftIDs.value.length === 0)

const dirty = computed(() => {
  if (!current.value) return false
  if (draftMode.value !== current.value.mode) return true
  if (draftIDs.value.length !== current.value.api_key_ids.length) return true
  return draftIDs.value.some((id, idx) => id !== current.value!.api_key_ids[idx])
})

function syncDraft(res: CanonicalizeSettings): void {
  const sorted = [...(res.api_key_ids ?? [])].sort((a, b) => a - b)
  current.value = { mode: res.mode, api_key_ids: sorted }
  draftMode.value = res.mode
  draftIDs.value = [...sorted]
}

async function searchKeys(q: string): Promise<void> {
  searchController?.abort()
  const mine = (searchController = new AbortController())
  searching.value = true
  try {
    const hits = await searchUsageApiKeys(null, q, mine.signal)
    if (mine.signal.aborted) return
    searchResults.value = (hits ?? []).map((k) => ({ id: k.id, name: decodeEntities(k.name), user_id: k.user_id }))
    searchDone.value = true
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    idInputError.value = t('canonicalize.searchFailed', { message: errorMessage(e) })
  } finally {
    if (searchController === mine) {
      searchController = null
      searching.value = false
    }
  }
}

function pickKey(k: KeyHit): void {
  names.value.set(k.id, k.name)
  draftIDs.value = Array.from(new Set([...draftIDs.value, k.id])).sort((a, b) => a - b)
  searchResults.value = []
  searchDone.value = false
  idInput.value = ''
}

function addIDs(): void {
  idInputError.value = ''
  searchDone.value = false
  const tokens = idInput.value
    .split(/[\s,，]+/)
    .map((x) => x.trim())
    .filter(Boolean)
  if (tokens.length === 0) return
  // Anything that is not a list of numbers is a key name to search for.
  if (!tokens.every((tok) => /^\d+$/.test(tok))) {
    void searchKeys(idInput.value.trim())
    return
  }
  const parsed: number[] = []
  for (const tok of tokens) {
    const n = Number(tok)
    if (!/^\d+$/.test(tok) || !Number.isSafeInteger(n) || n <= 0) {
      idInputError.value = t('canonicalize.invalidIdError')
      return
    }
    parsed.push(n)
  }
  draftIDs.value = Array.from(new Set([...draftIDs.value, ...parsed])).sort((a, b) => a - b)
  idInput.value = ''
}

function removeID(id: number): void {
  draftIDs.value = draftIDs.value.filter((x) => x !== id)
}

async function load(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  loadError.value = ''
  try {
    const res = await getCanonicalizeSettings(mine.signal)
    if (mine.signal.aborted) return
    syncDraft(res)
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    loadError.value = errorMessage(e)
  } finally {
    if (controller === mine) controller = null
  }
}

async function save(): Promise<void> {
  if (!current.value || saving.value || scopedEmpty.value) return
  saving.value = true
  try {
    syncDraft(await updateCanonicalizeSettings({ mode: draftMode.value, api_key_ids: draftIDs.value }))
    toast.success(t('canonicalize.saved'))
  } catch (e) {
    toast.error(t('canonicalize.saveFailed', { message: errorMessage(e) }))
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void load()
})

onBeforeUnmount(() => {
  controller?.abort()
  controller = null
  searchController?.abort()
  searchController = null
})
</script>

<style scoped>
.canon-mode-active {
  border-color: var(--color-primary);
  background: var(--color-primary-bg);
}
</style>
