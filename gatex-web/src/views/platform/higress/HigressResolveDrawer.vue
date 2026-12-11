<template>
  <GxDrawer :show="show" :title="title" size="lg" @close="emit('close')">
    <div v-if="target" class="space-y-4" data-test="hg-drawer">
      <!-- Why it waits or failed, and what to do about it. -->
      <GxAlert v-for="i in target.issues" :key="i" :type="HIGRESS_INFORMATIONAL.includes(i) ? 'info' : 'warning'" :title="t(`higress.issue.${i}`)" :data-test="`hg-fix-${i}`">{{ t(`higress.fix.${i}`) }}</GxAlert>
      <GxAlert v-if="target.status === 'failed' && target.error" type="error" :title="t('higress.drawer.lastError')" data-test="hg-fix-failed">
        <p class="break-all font-mono text-caption">{{ target.error }}</p>
        <p class="mt-1">{{ t(`higress.failure.${failureKind(target.error)}`) }}</p>
      </GxAlert>
      <GxAlert v-if="target.warning" type="info" data-test="hg-warning">
        <p v-for="w in warningParts(target.warning)" :key="w.raw">{{ w.key ? t(`higress.list.${w.key}`, { models: w.models }) : w.raw }}</p>
      </GxAlert>

      <form id="hg-resolve-form" class="space-y-4" novalidate @submit.prevent="submit('ready')">
        <GxInput id="hg-key-name" v-model="form.key_name" :label="t('higress.drawer.keyName')" :error="errors.key_name" :disabled="closed" maxlength="100" autocomplete="off" />
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <GxInput id="hg-email" v-model="form.email" :label="t('higress.drawer.email')" :hint="t('higress.drawer.emailHint')" :error="errors.email" :disabled="closed" autocomplete="off" />
          <GxInput id="hg-display-name" v-model="form.display_name" :label="t('higress.drawer.displayName')" :error="errors.display_name" :disabled="closed" autocomplete="off" />
        </div>
        <GxTextArea id="hg-models" v-model="form.models" :rows="4" :label="t('higress.drawer.models')" :hint="t('higress.drawer.modelsHint')" :disabled="closed" spellcheck="false" />
        <GxInput id="hg-note" v-model="form.decision" :label="t('higress.drawer.note')" :placeholder="t('higress.drawer.notePlaceholder')" :disabled="closed" maxlength="500" autocomplete="off" />
        <p v-if="errors.form" class="gx-form-error" data-test="hg-resolve-error">{{ errors.form }}</p>
      </form>

      <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-lg border border-border p-3 text-body" data-test="hg-source">
        <dt class="text-fg-muted">{{ t('higress.drawer.userName') }}</dt>
        <dd>{{ target.user_name || '—' }}</dd>
        <dt class="text-fg-muted">{{ t('higress.drawer.phone') }}</dt>
        <dd class="tabular-nums">{{ target.phone_number || '—' }}</dd>
        <dt class="text-fg-muted">{{ t('higress.drawer.consumer') }}</dt>
        <dd class="break-all">{{ target.consumer_name || '—' }}</dd>
        <dt class="text-fg-muted">{{ t('higress.drawer.app') }}</dt>
        <dd class="break-all">{{ target.app_name || '—' }}</dd>
        <dt class="text-fg-muted">{{ t('higress.drawer.creator') }}</dt>
        <dd>{{ target.creator || '—' }}</dd>
        <template v-if="target.status === 'done'">
          <dt class="text-fg-muted">{{ t('higress.drawer.memberId') }}</dt>
          <dd class="tabular-nums">{{ target.member_id }}</dd>
          <dt class="text-fg-muted">{{ t('higress.drawer.keyId') }}</dt>
          <dd class="tabular-nums">{{ target.key_id }}</dd>
        </template>
      </dl>
    </div>
    <template v-if="target && !closed" #footer>
      <GxButton :disabled="!!saving" data-test="hg-hold" @click="submit('hold')">{{ t('higress.drawer.hold') }}</GxButton>
      <GxButton :loading="saving === 'skip'" :disabled="!!saving" data-test="hg-skip" @click="submit('skip')">{{ t('higress.drawer.skip') }}</GxButton>
      <GxButton type="submit" form="hg-resolve-form" variant="primary" :loading="saving === 'ready'" :disabled="!!saving || blocked" data-test="hg-migrate">{{ t('higress.drawer.migrate') }}</GxButton>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { HIGRESS_INFORMATIONAL, resolveHigressKey, type HigressDecision, type HigressKey } from '@/api/higressImport'
import { GxAlert, GxButton, GxDrawer, GxInput, GxTextArea, useToast } from '@/components/base'
import { failureKind, warningParts } from './failure'

/**
 * One staged key: why it waits (or failed) with what to do about it, the fields a sync uses (key name, the
 * member's email and display name, the models) and the decision: 迁移 (ready), 不迁移 (skip) or 暂不处理 (hold).
 * A key that was carried over is shown read-only. A key whose value GateX refuses can only be skipped.
 */
const props = defineProps<{ show: boolean; target: HigressKey | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', row: HigressKey): void }>()
const { t } = useI18n()
const toast = useToast()

const form = reactive({ key_name: '', email: '', display_name: '', models: '', decision: '' })
const errors = reactive<Record<string, string>>({})
const saving = ref<'' | HigressDecision['status']>('')
const closed = computed(() => props.target?.status === 'done')
const blocked = computed(() => props.target?.issues.includes('bad_key') === true)
const title = computed(() => t(closed.value ? 'higress.drawer.doneTitle' : 'higress.drawer.title', { key: props.target?.key_masked ?? '' }))

watch(
  () => [props.show, props.target] as const,
  ([open, k]) => {
    if (!open || !k) return
    for (const key of Object.keys(errors)) delete errors[key]
    Object.assign(form, { key_name: k.key_name, email: k.email, display_name: k.display_name, models: k.models.join('\n'), decision: k.decision })
  },
  { immediate: true }
)

function validate(): boolean {
  if (!form.key_name.trim() || [...form.key_name.trim()].length > 100) errors.key_name = t('higress.drawer.keyNameRequired')
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(form.email.trim())) errors.email = t('higress.drawer.emailInvalid')
  if (!form.display_name.trim()) errors.display_name = t('higress.drawer.displayNameRequired')
  return Object.keys(errors).length === 0
}

async function submit(status: HigressDecision['status']): Promise<void> {
  if (saving.value || !props.target || closed.value) return
  for (const key of Object.keys(errors)) delete errors[key]
  if (status === 'ready' && (blocked.value || !validate())) return
  saving.value = status
  try {
    const row = await resolveHigressKey(props.target.id, {
      status,
      key_name: form.key_name.trim(),
      email: form.email.trim(),
      display_name: form.display_name.trim(),
      models: form.models.split('\n').map((m) => m.trim()).filter(Boolean),
      decision: form.decision.trim()
    })
    toast.success(t('higress.drawer.saved'))
    emit('saved', row)
  } catch (e) {
    const field = ((e as { data?: { field?: string } } | null)?.data ?? {}).field
    const message = errorMessage(e)
    if (errorKey(e) === 'GATEX_HIGRESS_IMPORT_INVALID' && field && field in form) errors[field] = message.replace(new RegExp(`^${field}: `), '')
    else errors.form = t('higress.drawer.saveFailed', { message })
  } finally {
    saving.value = ''
  }
}
</script>
