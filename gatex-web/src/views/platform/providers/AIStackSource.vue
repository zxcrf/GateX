<template>
  <div v-if="connections.length" class="grid grid-cols-1 gap-x-4 gap-y-6 sm:grid-cols-2" data-test="aistack-source">
    <div>
      <label for="as-connection" class="gx-form-label">{{ t('platform.providers.onboard.aistackConnection') }}</label>
      <GxSelect id="as-connection" :model-value="connectionId" :options="connectionOptions" :searchable="false" data-test="as-connection" @update:model-value="onConnection" />
    </div>
    <div>
      <label for="as-deployment" class="gx-form-label">{{ t('platform.providers.onboard.aistackDeployment') }}</label>
      <GxSelect
        id="as-deployment"
        :model-value="deploymentKey"
        :options="deploymentOptions"
        :loading="loading"
        :empty-text="t('platform.providers.onboard.aistackEmpty')"
        remote
        data-test="as-deployment"
        @search="loadDeployments"
        @update:model-value="onDeployment"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { listAIStackConnections, listAIStackDeployments, type AIStackConnection, type AIStackDeployment } from '@/api/aistack'
import { errorKey, errorMessage } from '@/api/errors'
import { GxSelect, useToast } from '@/components/base'

/**
 * 私有化部署的来源: a ready GPUStack deployment in AIStack, or 手动填写. Shown only when this server reaches an
 * AIStack (GATEX_AISTACK_NOT_CONFIGURED hides it). A pick names the deployment; the server reads its address and key.
 */
const emit = defineEmits<{ (e: 'pick', d: AIStackDeployment | null): void }>()
const { t } = useI18n()
const toast = useToast()

const connections = ref<AIStackConnection[]>([])
const connectionId = ref('')
const deployments = ref<AIStackDeployment[]>([])
const deploymentKey = ref('')
const loading = ref(false)
let ctrl: AbortController | null = null

const keyOf = (d: AIStackDeployment): string => `${d.connection_id}:${d.model_id}`
const connectionOptions = computed(() => connections.value.map((c) => ({ value: c.id, label: c.name })))
const deploymentOptions = computed(() => [
  { value: '', label: t('platform.providers.onboard.aistackManual') },
  ...deployments.value.map((d) => ({ value: keyOf(d), label: d.call_name === d.name ? d.name : `${d.name} (${d.call_name})` }))
])

onMounted(async () => {
  try {
    connections.value = (await listAIStackConnections()).filter((c) => c.enabled)
  } catch (err) {
    if (errorKey(err) !== 'GATEX_AISTACK_NOT_CONFIGURED') toast.error(errorMessage(err))
    return
  }
  if (connections.value.length) {
    connectionId.value = connections.value[0].id
    await loadDeployments('')
  }
})

onBeforeUnmount(() => ctrl?.abort())

async function loadDeployments(search: string): Promise<void> {
  if (!connectionId.value) return
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal
  loading.value = true
  try {
    deployments.value = (await listAIStackDeployments(connectionId.value, search, signal)).items
  } catch (err) {
    if (!signal.aborted) toast.error(errorMessage(err))
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

function onConnection(v: unknown): void {
  const id = String(v ?? '')
  if (!id || id === connectionId.value) return
  connectionId.value = id
  deployments.value = []
  onDeployment('')
  void loadDeployments('')
}

function onDeployment(v: unknown): void {
  deploymentKey.value = String(v ?? '')
  emit('pick', deployments.value.find((d) => keyOf(d) === deploymentKey.value) ?? null)
}
</script>
