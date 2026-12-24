<template>
  <span class="inline-flex max-w-[180px] items-center gap-1">
    <span v-if="name" class="truncate" :title="name" data-test="key-app-name">{{ name }}</span>
    <!-- An explicit placeholder lets a caller name the row by something else (the business board names an unnamed key by
         its key name, not by 未填写); the keys page passes none and keeps its own 未填写. -->
    <span v-else-if="placeholder" class="truncate" :title="placeholder" data-test="key-app-name">{{ placeholder }}</span>
    <span v-else class="text-fg-muted" data-test="key-app-name">{{ t('keys.app.none') }}</span>
    <button
      v-if="editable"
      type="button"
      class="gx-btn gx-btn-text h-5 w-5 min-w-0 shrink-0 p-0 text-fg-muted hover:text-brand-500"
      :title="t('keys.app.edit')"
      :aria-label="t('keys.app.edit')"
      data-test="key-app-edit"
      @click="open"
    >
      <GxIcon name="pencil" />
    </button>
  </span>
  <GxModal :show="editing" :title="t('keys.app.title', { key: keyName })" size="sm" @close="editing = false">
    <div class="space-y-2">
      <GxInput v-model="draft" :maxlength="64" :placeholder="t('keys.app.placeholder')" data-test="key-app-input" @keydown.enter.prevent="save" />
      <p class="text-caption text-fg-muted">{{ t('keys.app.help') }}</p>
    </div>
    <template #footer>
      <GxButton @click="editing = false">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="saving" data-test="key-app-save" @click="save">{{ t('common.save') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { setKeyApp } from '@/api/teamKeys'
import { GxButton, GxInput, GxModal, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * Key 应用名: the application a key belongs to, shown in a key list and edited in place (the owner for their own key,
 * an administrator for the keys in scope; the server decides). Emits the saved name.
 */
const props = defineProps<{ keyId: number; keyName: string; name: string; placeholder?: string; editable?: boolean }>()
const emit = defineEmits<{ (e: 'saved', name: string): void }>()
const { t } = useI18n()
const toast = useToast()

const editing = ref(false)
const draft = ref('')
const saving = ref(false)

function open(): void {
  draft.value = props.name
  editing.value = true
}

async function save(): Promise<void> {
  if (saving.value) return
  saving.value = true
  try {
    const r = await setKeyApp(props.keyId, draft.value)
    emit('saved', r.app_name)
    editing.value = false
    toast.success(r.app_name ? t('keys.app.saved') : t('keys.app.cleared'))
  } catch (e) {
    toast.error(errorMessage(e, t('keys.app.failed')))
  } finally {
    saving.value = false
  }
}
</script>
