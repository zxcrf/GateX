<template>
  <!-- 已知业务: fingerprints the administrator vouched for; never reviewed again. -->
  <section class="gx-card space-y-3 p-4" data-test="audit-allowlist">
    <CardHeader :title="t('usageAudit.allowlist.title')" :subtitle="t('usageAudit.allowlist.subtitle')" class="!mb-0" />
    <PanelError v-if="error && !entries" :message="error" data-test="audit-allowlist-error" @retry="load" />
    <GxSkeleton v-else-if="!entries" height="60px" />
    <GxEmpty v-else-if="entries.length === 0" class="py-6" data-test="audit-allowlist-empty">{{ t('usageAudit.allowlist.empty') }}</GxEmpty>
    <ul v-else class="divide-y divide-border rounded-lg border border-border">
      <li v-for="e in entries" :key="e.fingerprint" class="flex flex-wrap items-center gap-3 px-4 py-2" :data-fp="e.fingerprint" data-test="audit-allow-entry">
        <code class="font-mono text-body text-fg">{{ e.fingerprint }}</code>
        <span class="min-w-0 flex-1 truncate text-body text-fg-muted">{{ e.note || t('usageAudit.allowlist.noNote') }}</span>
        <span class="tabular-nums text-caption text-fg-muted">{{ formatDateTime(e.created_at) }}</span>
        <GxButton size="sm" variant="link" danger data-test="audit-allow-remove" @click="remove(e.fingerprint)">{{ t('usageAudit.allowlist.remove') }}</GxButton>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { disallowAuditFingerprint, listAuditAllowlist, type AuditAllowEntry } from '@/api/usageAudit'
import { GxButton, GxEmpty, GxSkeleton, useToast } from '@/components/base'
import { CardHeader, formatDateTime } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'

/** The allowlist (GET / DELETE …/allowlist): read again whenever `refreshToken` changes (a mark from the result). */
const props = defineProps<{ refreshToken: number }>()
const { t } = useI18n()
const toast = useToast()

const entries = ref<AuditAllowEntry[] | null>(null)
const error = ref('')

/** Reads may overlap (a mark while the first read is on its way): only the latest one's answer is shown. */
let seq = 0
async function load(): Promise<void> {
  const mine = ++seq
  error.value = ''
  try {
    const list = await listAuditAllowlist()
    if (mine === seq) entries.value = list
  } catch (e) {
    if (mine === seq) error.value = t('usageAudit.allowlist.loadFailed', { message: errorMessage(e) })
  }
}
async function remove(fp: string): Promise<void> {
  try {
    await disallowAuditFingerprint(fp)
    entries.value = (entries.value ?? []).filter((e) => e.fingerprint !== fp)
    toast.success(t('usageAudit.result.disallowed'))
  } catch (e) {
    toast.error(t('usageAudit.result.allowFailed', { message: errorMessage(e) }))
  }
}
onMounted(load)
watch(() => props.refreshToken, load)
</script>
