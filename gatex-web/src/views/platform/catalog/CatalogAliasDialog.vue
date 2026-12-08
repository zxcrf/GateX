<template>
  <GxModal :show="show" :title="editing ? t('catalogAdmin.alias.editTitle', { alias: editing.alias }) : t('catalogAdmin.alias.createTitle')" size="md" @close="emit('close')">
    <form id="catalog-alias-form" novalidate autocomplete="off" @submit.prevent="submit">
      <div class="gx-form-item">
        <label for="ca-target" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('catalogAdmin.alias.target') }}</label>
        <GxSelect
          id="ca-target"
          :model-value="target"
          :options="options"
          :placeholder="t('catalogAdmin.alias.targetPlaceholder')"
          :loading="state.loading"
          :error="!!errors.target"
          remote
          data-test="ca-target"
          @search="search"
          @update:model-value="(v) => (target = typeof v === 'number' ? v : null)"
        />
        <p v-if="errors.target" class="gx-form-error" data-test="ca-target-error">{{ errors.target }}</p>
      </div>
      <GxTextArea
        v-if="!editing"
        id="ca-names"
        v-model="names"
        class="gx-form-item"
        :label="t('catalogAdmin.alias.names')"
        :placeholder="t('catalogAdmin.alias.namesPlaceholder')"
        :error="errors.names"
        :hint="t('catalogAdmin.alias.namesHint')"
        rows="4"
        required
        data-test="ca-names"
      />
      <p v-if="errors.form" class="gx-form-error" data-test="ca-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="catalog-alias-form" variant="primary" :loading="submitting" data-test="ca-save">{{ t('common.save') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createCatalogAliases, listCatalogModels, updateCatalogAlias, type CatalogAliasRow, type CatalogListItem } from '@/api/catalog'
import { aliasErrorMessage, errorKey, errorMessage } from '@/api/errors'
import { GxButton, GxModal, GxSelect, GxTextArea } from '@/components/base'
import { platformName } from '../providers/labels'

/**
 * 新建映射 / 修改指向: old gateway names for one standard model (several at once, all or none), or the model an
 * existing alias names. The names keep their case; the server checks them against every code and alias without
 * regard to case. A served model reconciles at once; when that fails the change is kept (`pending`).
 */
const props = defineProps<{
  show: boolean
  /** Set: change where this alias points. */
  editing: CatalogAliasRow | null
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', res: { count: number; pending: boolean }): void }>()
const { t } = useI18n()

const target = ref<number | null>(null)
const names = ref('')
const errors = reactive<{ target?: string; names?: string; form?: string }>({})
const submitting = ref(false)

const state = reactive<{ loading: boolean; rows: Array<{ value: number; label: string }> }>({ loading: false, rows: [] })
/** Every model label seen so far, by id: the chosen one stays named when a search does not hold it. */
const labels = reactive<Record<number, string>>({})
let controller: AbortController | null = null

const label = (m: { code: string; platform: string; status?: string }): string =>
  `${m.code}（${platformName(m.platform)}${m.status && m.status !== 'published' ? ` · ${t(`catalogAdmin.status.${m.status}`)}` : ''}）`

async function search(q: string): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  state.loading = true
  try {
    const res = await listCatalogModels({ page: 1, page_size: 20, kind: 'standard', search: q.trim() }, mine.signal)
    if (mine.signal.aborted) return
    state.rows = (res.items as CatalogListItem[]).map((m) => ({ value: m.id, label: label(m) }))
    for (const r of state.rows) labels[r.value] = r.label
  } catch {
    if (!mine.signal.aborted) state.rows = []
  } finally {
    if (!mine.signal.aborted) state.loading = false
  }
}
onBeforeUnmount(() => controller?.abort())

const options = computed(() => {
  const picked = target.value
  if (picked === null || state.rows.some((m) => m.value === picked)) return state.rows
  return [{ value: picked, label: labels[picked] ?? `#${picked}` }, ...state.rows]
})

watch(
  () => props.show,
  (open) => {
    if (!open) return
    names.value = ''
    delete errors.target
    delete errors.names
    delete errors.form
    const m = props.editing?.target
    target.value = m?.id ?? null
    if (m) labels[m.id] = label(m)
    void search('')
  },
  { immediate: true }
)

/** One name per line; commas and blanks also separate (a name has none). */
const parsed = (): string[] => names.value.split(/[\s,，]+/).filter(Boolean)

async function submit(): Promise<void> {
  if (submitting.value) return
  delete errors.target
  delete errors.names
  delete errors.form
  if (target.value === null) errors.target = t('catalogAdmin.alias.error.targetRequired')
  const list = parsed()
  if (!props.editing && list.length === 0) errors.names = t('catalogAdmin.alias.error.namesRequired')
  if (errors.target || errors.names) return
  submitting.value = true
  try {
    if (props.editing) {
      await updateCatalogAlias(props.editing.id, props.editing.row_version, target.value!)
      emit('saved', { count: 1, pending: false })
    } else {
      const rows = await createCatalogAliases(target.value!, list)
      emit('saved', { count: rows.length, pending: false })
    }
  } catch (e) {
    // The write is kept; only the gateway waits for 重新对账.
    if (errorKey(e) === 'GATEX_MODEL_PUBLISH_FAILED') {
      emit('saved', { count: props.editing ? 1 : list.length, pending: true })
      return
    }
    const named = aliasErrorMessage(e)
    if (named && props.editing) errors.form = named
    else if (named) errors.names = named
    else if (errorKey(e) === 'GATEX_ALIAS_TARGET_INVALID') errors.target = errorMessage(e)
    else errors.form = errorMessage(e)
  } finally {
    submitting.value = false
  }
}
</script>
