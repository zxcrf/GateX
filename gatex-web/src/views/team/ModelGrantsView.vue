<template>
  <Page>
    <PageHeader>
      <template #scope>
        <div class="w-[320px] max-w-full">
          <GxSelect id="grant-model" :model-value="modelId" :options="modelOptions" :disabled="models.length === 0" :aria-label="t('modelGrants.model')" @update:model-value="onModel" />
        </div>
      </template>
      <template #actions>
        <GxButton variant="primary" :disabled="!current" data-test="grant-add" @click="addOpen = true">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('modelGrants.add') }}
        </GxButton>
      </template>
    </PageHeader>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="loading" data-focus-fallback tabindex="-1" data-test="grant-table">
      <GxDataTable :columns="columns" :data="holders" :loading="initialLoading" row-key="member_id">
        <template #cell-member="{ row }">
          <div class="flex items-center gap-2" data-test="holder">
            <div class="min-w-0">
              <p class="truncate font-medium text-fg">{{ row.display_name || row.email }}</p>
              <p v-if="showEmailUnder(row.display_name, row.email)" class="truncate text-caption text-fg-muted">{{ row.email }}</p>
            </div>
            <GxTag v-if="!(row as GrantHolder).effective" data-test="holder-ineffective">{{ t('modelGrants.ineffective') }}</GxTag>
          </div>
        </template>
        <template #cell-team="{ row }">{{ row.team_name }}</template>
        <template #cell-grantedBy="{ row }">{{ row.granted_by_name }}</template>
        <template #cell-createdAt="{ row }">
          <span class="whitespace-nowrap tabular-nums">{{ formatDateTime(row.created_at) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <GxButton v-if="removable(row as GrantHolder)" variant="text" size="sm" danger :aria-label="t('modelGrants.remove')" :title="t('modelGrants.remove')" data-test="holder-remove" @click="removing = row as GrantHolder">
              <template #icon><GxIcon name="humanSubtract" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="loadError" :title="models.length ? t('modelGrants.empty') : t('modelGrants.noModels')" @retry="reload" />
        </template>
      </GxDataTable>
    </div>

    <ModelGrantAddDialog
      :show="addOpen"
      :model="current"
      :team-id="ownTeamId"
      :holders="holders.map((h) => h.member_id)"
      :exclude-id="session.isPlatformAdmin ? 0 : selfMemberId"
      @close="addOpen = false"
      @saved="onAdded"
      @stale="onStale"
    />
    <GxConfirmDialog
      :show="!!removing"
      danger
      :title="t('modelGrants.removeTitle')"
      :message="t('modelGrants.removeMessage', { name: removing?.display_name || removing?.email || '', model: current?.display_name || current?.code || '' })"
      :confirm-text="t('modelGrants.remove')"
      @confirm="confirmRemove"
      @cancel="removing = null"
    />
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { errorKey, errorMessage } from '@/api/errors'
import { listGrantableModels, listGrantHolders, revokeModelMember, type GrantableModel, type GrantHolder } from '@/api/modelGrants'
import { GxButton, GxConfirmDialog, GxDataTable, GxSelect, GxTag, useToast, type Column } from '@/components/base'
import { formatDateTime, Page, PageHeader, showEmailUnder, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'
import ModelGrantAddDialog from './ModelGrantAddDialog.vue'

/**
 * 模型授权 (team administrators in their scope, the platform administrator everywhere): who may use a model whose
 * access is 仅授权成员. A team administrator passes on only the models granted to them. `?model=` names the model.
 */
const { t } = useI18n()
const toast = useToast()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()

/** The search scope: the own team (the root team for the platform administrator, whose row lives there). */
const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)

const models = ref<GrantableModel[]>([])
const holders = ref<GrantHolder[]>([])
const loading = ref(false)
const loadError = ref('')
const addOpen = ref(false)
const removing = ref<GrantHolder | null>(null)
let seq = 0

const modelLabel = (m: GrantableModel): string => (m.display_name && m.display_name !== m.code ? `${m.display_name}（${m.code}）` : m.code)
const modelOptions = computed(() => models.value.map((m) => ({ value: m.id, label: modelLabel(m) })))
/** The model of `?model=` when the actor may grant it, else the first one. */
const modelId = computed<number | null>(() => {
  const wanted = Number(route.query.model)
  return models.value.some((m) => m.id === wanted) ? wanted : (models.value[0]?.id ?? null)
})
const current = computed(() => models.value.find((m) => m.id === modelId.value) ?? null)

const initialLoading = computed(() => loading.value && holders.value.length === 0)
const refreshing = computed(() => loading.value && holders.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'member', label: t('modelGrants.col.member') },
  { key: 'team', label: t('modelGrants.col.team') },
  { key: 'grantedBy', label: t('modelGrants.col.grantedBy') },
  { key: 'createdAt', label: t('modelGrants.col.createdAt') },
  { key: 'actions', label: t('modelGrants.col.actions'), width: 80 }
])

/** A team administrator's own grant comes from above (403 GATEX_SELF_TARGET): no action on that row. */
const removable = (h: GrantHolder): boolean => session.isPlatformAdmin || h.member_id !== selfMemberId.value

async function loadHolders(): Promise<void> {
  const id = modelId.value
  const mine = ++seq
  if (id === null) {
    holders.value = []
    loading.value = false
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    const rows = await listGrantHolders(id)
    if (mine === seq) holders.value = rows
  } catch (e) {
    if (mine === seq) {
      holders.value = []
      loadError.value = errorMessage(e)
    }
  } finally {
    if (mine === seq) loading.value = false
  }
}

/** The models first (their arrival selects one, which loads its holders); with models, the holders again. */
async function reload(): Promise<void> {
  if (models.value.length > 0) return loadHolders()
  loading.value = true
  loadError.value = ''
  try {
    models.value = await listGrantableModels()
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    if (models.value.length === 0) loading.value = false
  }
}

onMounted(reload)
watch(modelId, () => void loadHolders())

function onModel(v: string | number | boolean | null): void {
  if (typeof v !== 'number') return
  void router.replace({ query: { ...route.query, model: String(v) } })
}

async function onAdded(added: number): Promise<void> {
  addOpen.value = false
  toast.success(added > 0 ? t('modelGrants.toast.added', { n: added }) : t('modelGrants.toast.unchanged'))
  await loadHolders()
}

function onStale(): void {
  void refreshModels()
}

/** The model is gone from what the actor may grant (access changed, grant lost): read the list again. */
const STALE_MODEL = new Set(['GATEX_GRANT_MODEL_NOT_FOUND', 'GATEX_GRANT_MODEL_OPEN'])

async function refreshModels(): Promise<void> {
  try {
    models.value = await listGrantableModels()
  } catch (e) {
    toast.error(errorMessage(e))
  }
  await loadHolders()
}

async function confirmRemove(): Promise<void> {
  const h = removing.value
  const model = current.value
  removing.value = null
  if (!h || !model) return
  try {
    await revokeModelMember(model.id, h.member_id)
    toast.success(t('modelGrants.toast.removed'))
  } catch (e) {
    toast.error(errorMessage(e))
    if (STALE_MODEL.has(errorKey(e))) return refreshModels()
  }
  await loadHolders()
}
</script>
