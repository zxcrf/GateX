<template>
  <section class="gx-card space-y-3 p-4" data-test="higress-conn">
    <CardHeader :title="t('higress.conn.title')" :subtitle="t('higress.conn.subtitle')" class="!mb-0" />
    <form class="space-y-4" novalidate data-test="higress-conn-form" @submit.prevent="save">
      <div class="grid grid-cols-1 gap-4 md:grid-cols-4">
        <GxInput id="hg-host" v-model="draft.host" class="md:col-span-2" :label="t('higress.conn.host')" :error="errors.host" placeholder="10.0.0.8" autocomplete="off" required />
        <GxInput id="hg-port" v-model="draft.port" :label="t('higress.conn.port')" :error="errors.port" inputmode="numeric" autocomplete="off" required />
        <GxInput id="hg-database" v-model="draft.database" :label="t('higress.conn.database')" :error="errors.database" autocomplete="off" required />
        <GxInput id="hg-username" v-model="draft.username" class="md:col-span-2" :label="t('higress.conn.username')" :error="errors.username" autocomplete="off" required />
        <GxInput
          id="hg-password"
          v-model="draft.password"
          class="md:col-span-2"
          type="password"
          :label="t('higress.conn.password')"
          :placeholder="config.has_password ? t('higress.conn.passwordKeep') : ''"
          :error="errors.password"
          autocomplete="new-password"
          :required="!config.has_password"
        />
      </div>

      <div class="grid grid-cols-1 gap-4 md:grid-cols-4">
        <div class="md:col-span-2">
          <label for="hg-team" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('higress.conn.team') }}</label>
          <GxSelect id="hg-team" v-model="draft.team_id" :options="teamOptions" :placeholder="t('higress.conn.teamPlaceholder')" :aria-label="t('higress.conn.team')" data-test="hg-team" />
          <p v-if="errors.team_id" class="gx-form-error" data-test="hg-team-error">{{ errors.team_id }}</p>
        </div>
        <div>
          <label for="hg-group" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('higress.conn.group') }}</label>
          <GxSelect id="hg-group" v-model="draft.group_id" :options="groupOptions" :placeholder="t('higress.conn.groupPlaceholder')" :aria-label="t('higress.conn.group')" data-test="hg-group" />
          <p v-if="errors.group_id" class="gx-form-error" data-test="hg-group-error">{{ errors.group_id }}</p>
        </div>
        <GxInput id="hg-domain" v-model="draft.email_domain" :label="t('higress.conn.emailDomain')" :hint="t('higress.conn.emailDomainHint', { at: '@' })" :error="errors.email_domain" placeholder="139.com" autocomplete="off" />
      </div>

      <GxTextArea id="hg-model-map" v-model="draft.model_map" :rows="3" :label="t('higress.conn.modelMap')" :hint="t('higress.conn.modelMapHint')" :placeholder="t('higress.conn.modelMapPlaceholder')" :error="errors.model_map" />

      <details class="rounded-lg border border-border p-3" :open="!!errors.query" data-test="hg-advanced">
        <summary class="cursor-pointer text-body text-fg">{{ t('higress.conn.advanced') }}</summary>
        <GxTextArea id="hg-query" v-model="draft.query" class="mt-3 font-mono" :rows="12" :aria-label="t('higress.conn.query')" :hint="t('higress.conn.queryHint')" :error="errors.query" spellcheck="false" />
      </details>

      <div class="flex flex-wrap justify-end gap-2">
        <GxButton :loading="testing" :disabled="busy" data-test="hg-test" @click="runTest">{{ t('higress.conn.test') }}</GxButton>
        <GxButton type="submit" variant="primary" :loading="saving" :disabled="busy" data-test="hg-save">{{ t('higress.conn.save') }}</GxButton>
      </div>
    </form>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { setHigressConfig, testHigressConnection, type HigressConfig, type HigressConfigInput } from '@/api/higressImport'
import { listAllGroups, listTeams } from '@/api/team'
import { GxButton, GxInput, GxSelect, GxTextArea, useToast } from '@/components/base'
import { CardHeader } from '@/components/house'
import { formatModelMap, parseModelMap } from './failure'

/**
 * Where the Higress data is read from (its MySQL database and the query) and where it goes (the team the people
 * join, the group of their keys). The password is write-only: left empty it stays as stored. 测试连接 uses the form
 * as typed and saves nothing. A field the server refuses is marked with the server's own wording.
 */
const props = defineProps<{ config: HigressConfig }>()
const emit = defineEmits<{ (e: 'saved', config: HigressConfig): void }>()
const { t } = useI18n()
const toast = useToast()

const draft = reactive({ host: '', port: '3306', username: '', password: '', database: '', query: '', team_id: null as number | null, group_id: null as number | null, email_domain: '', model_map: '' })
const saving = ref(false)
const testing = ref(false)
const busy = computed(() => saving.value || testing.value)
const tried = ref<'' | 'test' | 'save'>('')
const serverErrors = reactive<Record<string, string>>({})

const teams = ref<Array<{ id: number; name: string }>>([])
const groups = ref<Array<{ id: number; name: string }>>([])
const teamOptions = computed(() => teams.value.map((x) => ({ value: x.id, label: x.name })))
const groupOptions = computed(() => groups.value.map((x) => ({ value: x.id, label: x.name })))

function fill(c: HigressConfig): void {
  Object.assign(draft, {
    host: c.host,
    port: String(c.port || 3306),
    username: c.username,
    password: '',
    database: c.database,
    query: c.query,
    team_id: c.team_id > 0 ? c.team_id : null,
    group_id: c.group_id > 0 ? c.group_id : null,
    email_domain: c.email_domain,
    model_map: formatModelMap(c.model_map)
  })
  tried.value = ''
  for (const k of Object.keys(serverErrors)) delete serverErrors[k]
}
watch(() => props.config, fill, { immediate: true })

onMounted(async () => {
  // The lists only feed the two selects: a failure leaves them empty and the save says what is missing.
  const [ts, gs] = await Promise.allSettled([listTeams(), listAllGroups()])
  if (ts.status === 'fulfilled') teams.value = ts.value
  if (gs.status === 'fulfilled') groups.value = gs.value
})

const errorsNow = computed(() => {
  const out: Record<string, string> = {}
  const need = t('higress.conn.required')
  if (!draft.host.trim()) out.host = need
  else if (/[\s/@]/.test(draft.host.trim())) out.host = t('higress.conn.hostInvalid', { at: '@' })
  const port = draft.port.trim()
  if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) out.port = t('higress.conn.portInvalid')
  if (!draft.database.trim()) out.database = need
  if (!draft.username.trim()) out.username = need
  if (!draft.password && !props.config.has_password) out.password = need
  const domain = draft.email_domain.trim()
  if (domain && !/^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/.test(domain)) out.email_domain = t('higress.conn.domainInvalid')
  const bad = parseModelMap(draft.model_map).badLine
  if (bad) out.model_map = t('higress.conn.modelMapInvalid', { line: bad })
  if (tried.value === 'save') {
    if (!draft.team_id) out.team_id = need
    if (!draft.group_id) out.group_id = need
  }
  return out
})
const errors = computed<Record<string, string>>(() => (tried.value ? { ...serverErrors, ...errorsNow.value } : {}))

function body(): HigressConfigInput {
  return {
    host: draft.host.trim(),
    port: Number(draft.port.trim()),
    username: draft.username.trim(),
    database: draft.database.trim(),
    query: draft.query.trim(),
    team_id: draft.team_id ?? 0,
    group_id: draft.group_id ?? 0,
    email_domain: draft.email_domain.trim(),
    model_map: parseModelMap(draft.model_map).map,
    ...(draft.password ? { password: draft.password } : {})
  }
}

/** A refused field is marked; anything else is said in a toast. */
function refused(e: unknown, key: 'saveFailed' | 'testFailed'): void {
  const field = ((e as { data?: { field?: string } } | null)?.data ?? {}).field
  if (errorKey(e) === 'GATEX_HIGRESS_IMPORT_INVALID' && field) serverErrors[field] = errorMessage(e).replace(new RegExp(`^${field}: `), '')
  toast.error(t(`higress.conn.${key}`, { message: errorMessage(e) }))
}

async function save(): Promise<void> {
  tried.value = 'save'
  for (const k of Object.keys(serverErrors)) delete serverErrors[k]
  if (busy.value || Object.keys(errorsNow.value).length > 0) return
  saving.value = true
  try {
    const saved = await setHigressConfig(body())
    toast.success(t('higress.conn.saved'))
    emit('saved', saved)
  } catch (e) {
    refused(e, 'saveFailed')
  } finally {
    saving.value = false
  }
}

async function runTest(): Promise<void> {
  tried.value = 'test'
  for (const k of Object.keys(serverErrors)) delete serverErrors[k]
  if (busy.value || Object.keys(errorsNow.value).length > 0) return
  testing.value = true
  try {
    await testHigressConnection(body())
    toast.success(t('higress.conn.testOk'))
  } catch (e) {
    refused(e, 'testFailed')
  } finally {
    testing.value = false
  }
}
</script>
