<template>
  <Page>
    <PanelError v-if="loadError && !state" :message="loadError" data-test="audit-load-error" @retry="load" />
    <GxSkeleton v-else-if="!state" height="160px" />
    <template v-else>
      <GxAlert v-if="!state.available" type="warning" data-test="audit-unavailable">{{ t('usageAudit.unavailable') }}</GxAlert>
      <AuditRunsCard ref="runsCard" :available="state.available" :reviewable="state.settings.reviewable" @open="(r) => (opened = r)" />
      <AuditSettingsCard :current="state.settings" @saved="(s) => (state = s)" />
      <AuditAllowlistCard :refresh-token="allowToken" />
      <AuditRunDrawer :run="opened" :can-review="state.available && state.settings.reviewable" @close="opened = null" @changed="onChanged" />
    </template>
  </Page>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { getUsageAudit, type AuditRun, type UsageAuditState } from '@/api/usageAudit'
import { GxAlert, GxSkeleton } from '@/components/base'
import { Page } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import AuditAllowlistCard from './audit/AuditAllowlistCard.vue'
import AuditRunDrawer from './audit/AuditRunDrawer.vue'
import AuditRunsCard from './audit/AuditRunsCard.vue'
import AuditSettingsCard from './audit/AuditSettingsCard.vue'

/**
 * 用量审计 (platform administrator): the token-farming audit, operated from here (docs/gatex/audit-tokenmaxxing.md).
 * Runs read the request log (Elasticsearch), so without it only the settings, past runs and the allowlist are shown.
 * The audit groups requests by a content fingerprint, not by user: one API key may carry a whole company.
 */
const { t } = useI18n()
const state = ref<UsageAuditState | null>(null)
const loadError = ref('')
const opened = ref<AuditRun | null>(null)
const allowToken = ref(0)
const runsCard = ref<InstanceType<typeof AuditRunsCard> | null>(null)

async function load(): Promise<void> {
  loadError.value = ''
  try {
    state.value = await getUsageAudit()
  } catch (e) {
    loadError.value = t('usageAudit.loadFailed', { message: errorMessage(e) })
  }
}
/** A review or a mark in the result: the counts of the runs and the allowlist move. */
function onChanged(): void {
  allowToken.value++
  void runsCard.value?.reload()
}
onMounted(load)
</script>
