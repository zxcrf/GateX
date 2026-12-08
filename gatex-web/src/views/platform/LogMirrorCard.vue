<template>
  <!--
    AIStack 现场日志镜像 (admin/settings LogMirrorSettings): where the setting comes from and how the answering
    instance is doing, the switch, the addresses, the three format fields, the read-only deployment facts, the
    result of the connectivity test, and the buttons.
  -->
  <section class="gx-card space-y-3 p-4" data-test="mirror-card">
    <CardHeader :title="t('platform.system.logMirror.title')" class="!mb-0" />
    <GxAlert v-if="!current && loadError" type="warning" data-test="mirror-load-error">
      <span>{{ t('platform.system.logMirror.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="refresh">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!current" height="96px" />
    <form v-else class="space-y-4" novalidate data-test="mirror-form" @submit.prevent="save">
      <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-body text-fg" data-test="mirror-status">
        <span data-test="mirror-source">{{ t('platform.system.logMirror.sourceLine', { source: t(`platform.system.logMirror.source.${current.source}`) }) }}</span>
        <span :class="current.status.active ? 'text-success-600' : 'text-fg-muted'" data-test="mirror-active">{{ t(current.status.active ? 'platform.system.logMirror.active' : 'platform.system.logMirror.inactive') }}</span>
        <span data-test="mirror-failures">{{ t('platform.system.logMirror.failures', { n: formatNumber(current.status.failures) }) }}</span>
        <span data-test="mirror-dropped">{{ t('platform.system.logMirror.dropped', { n: formatNumber(current.status.dropped) }) }}</span>
      </div>

      <div>
        <label for="mirror-enabled" class="gx-form-label">{{ t('platform.system.logMirror.enabled') }}</label>
        <div class="flex min-h-ctl items-center">
          <GxToggle id="mirror-enabled" :model-value="draft.enabled" :disabled="busy" :aria-label="t('platform.system.logMirror.enabled')" data-test="mirror-enabled" @update:model-value="onToggle" />
        </div>
      </div>

      <GxTextArea
        id="mirror-urls"
        v-model="draft.urls"
        :rows="3"
        :label="t('platform.system.logMirror.urls')"
        :placeholder="t('platform.system.logMirror.urlsPlaceholder')"
        :hint="locked ? t('platform.system.logMirror.urlsLocked') : t('platform.system.logMirror.urlsHint')"
        :error="urlsError"
        :disabled="locked || busy"
        :readonly="locked"
      />

      <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
        <GxInput id="mirror-prefix" v-model="draft.index_prefix" required :label="t('platform.system.logMirror.indexPrefix')" :error="prefixError" :disabled="busy" placeholder="ai_model_log_" data-test="mirror-prefix" />
        <GxInput id="mirror-timezone" v-model="draft.timezone" required :label="t('platform.system.logMirror.timezone')" :error="timezoneError" :disabled="busy" placeholder="Asia/Shanghai" data-test="mirror-timezone" />
        <GxInput id="mirror-route" v-model="draft.route_name_template" :label="t('platform.system.logMirror.routeName')" :hint="t('platform.system.logMirror.routeNameHint', { group: '{group}', model: '{model}' })" :disabled="busy" placeholder="{group}" data-test="mirror-route" />
      </div>

      <div class="grid gap-3 rounded-lg border border-border p-3 text-body text-fg md:grid-cols-3" data-test="mirror-deployment">
        <span data-test="mirror-auth">{{ t('platform.system.logMirror.authMode', { mode: t(`platform.system.logMirror.auth.${current.deployment.auth_mode}`) }) }}</span>
        <span class="flex flex-wrap items-center gap-2" data-test="mirror-raw">
          {{ t('platform.system.logMirror.rawCredentials', { state: onOff(current.deployment.raw_credentials) }) }}
          <GxTag v-if="current.deployment.raw_credentials" tone="warning" data-test="mirror-raw-warning">{{ t('platform.system.logMirror.rawCredentialsWarn') }}</GxTag>
        </span>
        <span data-test="mirror-tls">{{ t('platform.system.logMirror.skipVerify', { state: onOff(current.deployment.insecure_skip_verify) }) }}</span>
      </div>

      <ul v-if="results" class="space-y-1 text-body" data-test="mirror-results">
        <li v-for="r in results" :key="r.url" class="flex flex-wrap gap-2">
          <span class="break-all">{{ r.url }}</span>
          <span v-if="r.ok" class="text-success-600" data-test="mirror-result-ok">{{ r.version ? t('platform.system.logMirror.testOkVersion', { version: r.version }) : t('platform.system.logMirror.testOk') }}</span>
          <span v-else class="text-danger-600" data-test="mirror-result-error">{{ testError(r.error) }}</span>
        </li>
      </ul>

      <div class="flex flex-wrap justify-end gap-2">
        <GxButton v-if="current.source === 'runtime_setting'" :loading="resetting" :disabled="busy" data-test="mirror-reset" @click="askReset = true">{{ t('platform.system.logMirror.reset') }}</GxButton>
        <GxButton :loading="testing" :disabled="busy || !!testBlocked" data-test="mirror-test" @click="runTest">{{ t('platform.system.logMirror.test') }}</GxButton>
        <GxButton type="submit" variant="primary" :loading="saving" :disabled="busy || !!formError" data-test="mirror-save">{{ t('platform.system.logMirror.save') }}</GxButton>
      </div>
    </form>

    <GxConfirmDialog
      :show="askEnable"
      :title="t('platform.system.logMirror.confirmEnableTitle')"
      :message="t('platform.system.logMirror.confirmEnableMessage')"
      :confirm-text="t('platform.system.logMirror.confirmEnable')"
      @confirm="enable"
      @cancel="askEnable = false"
    />
    <GxConfirmDialog
      :show="askReset"
      :title="t('platform.system.logMirror.reset')"
      :message="t('platform.system.logMirror.resetMessage')"
      :confirm-text="t('platform.system.logMirror.reset')"
      @confirm="reset"
      @cancel="askReset = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getLogMirror, LOG_MIRROR_MAX_URLS, resetLogMirror, setLogMirror, testLogMirror, type LogMirrorTestResult, type LogMirrorView } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxConfirmDialog, GxInput, GxSkeleton, GxTag, GxTextArea, GxToggle, useToast } from '@/components/base'
import { CardHeader, formatNumber } from '@/components/house'

/**
 * The mirror of every gateway request to the customer's Elasticsearch (GET / PUT / DELETE /gatex/admin/log-mirror,
 * POST .../test), platform administrator only. The form is a draft filled from the first read and from every save
 * and reset answer; a change reaches every instance within about 15 s, and `status` is that of the
 * instance that answered. Turning the switch on asks first (the bodies leave for an external cluster); like in
 * AIStack the answer is only put in the form, saving makes it real.
 */
/** How often the status of the answering instance is read again (a change reaches every instance within ~15 s). */
const LOG_MIRROR_REFRESH_MS = 15000

const { t, te } = useI18n()
const toast = useToast()

const current = ref<LogMirrorView | null>(null)
const loadError = ref('')
const draft = reactive({ enabled: false, urls: '', index_prefix: '', timezone: '', route_name_template: '' })
const saving = ref(false)
const resetting = ref(false)
const testing = ref(false)
const busy = computed(() => saving.value || resetting.value)
let testSeq = 0
let statusController: AbortController | null = null
let timer: ReturnType<typeof setInterval> | null = null
const results = ref<LogMirrorTestResult[] | null>(null)
const askEnable = ref(false)
const askReset = ref(false)
let controller: AbortController | null = null

const locked = computed(() => current.value?.deployment.urls_locked === true)
const splitURLs = (text: string): string[] => [...new Set(text.split(/[\n,]/).map((s) => s.trim()).filter(Boolean))]
const onOff = (v: boolean): string => t(v ? 'platform.system.logMirror.on' : 'platform.system.logMirror.off')

const urlsError = computed(() => {
  if (locked.value) return ''
  const urls = splitURLs(draft.urls)
  if (urls.length > LOG_MIRROR_MAX_URLS) return t('platform.system.logMirror.urlsTooMany')
  if (urls.some((u) => !/^https?:\/\/[^/\s]+(\/\S*)?$/.test(u))) return t('platform.system.logMirror.urlsScheme')
  if (draft.enabled && urls.length === 0) return t('platform.system.logMirror.urlsRequired')
  return ''
})
// Mirrors the server (logmirror/settings.go validateIndexPrefix): lowercase, none of \ / * ? " < > | space , # :, not
// starting with - _ + ., at most 200 bytes.
const prefixError = computed(() => {
  const p = draft.index_prefix.trim()
  if (!p) return t('platform.system.logMirror.indexPrefixRequired')
  const bad = p !== p.toLowerCase() || /[\\/*?"<>| ,#:]/.test(p) || /^[-_+.]/.test(p) || new TextEncoder().encode(p).length > 200
  return bad ? t('platform.system.logMirror.indexPrefixInvalid', { chars: '\\ / * ? " < > | , # :' }) : ''
})
const timezoneError = computed(() => {
  const z = draft.timezone.trim()
  if (!z) return t('platform.system.logMirror.timezoneRequired')
  try {
    new Intl.DateTimeFormat('en', { timeZone: z })
    return ''
  } catch {
    return t('platform.system.logMirror.timezoneInvalid')
  }
})
const formError = computed(() => urlsError.value || prefixError.value || timezoneError.value)
// An unlocked form tests what is typed; only a locked one sends none.
const testBlocked = computed(() => !locked.value && (!!urlsError.value || splitURLs(draft.urls).length === 0))

const testError = (code: string): string => (code ? (te(`platform.system.logMirror.testError.${code}`) ? t(`platform.system.logMirror.testError.${code}`) : code) : t('platform.system.logMirror.testFailedGeneric'))

function fill(v: LogMirrorView): void {
  draft.enabled = v.enabled === true
  draft.urls = v.urls.join('\n')
  draft.index_prefix = v.index_prefix
  draft.timezone = v.timezone
  draft.route_name_template = v.route_name_template
}

async function refresh(): Promise<void> {
  if (controller) return
  const mine = (controller = new AbortController())
  try {
    const v = await getLogMirror(mine.signal)
    if (mine.signal.aborted) return
    current.value = v
    fill(v)
    loadError.value = ''
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    loadError.value = errorMessage(e)
  } finally {
    if (controller === mine) controller = null
  }
}

function onToggle(on: boolean): void {
  if (on) askEnable.value = true
  else draft.enabled = false
}
function enable(): void {
  askEnable.value = false
  draft.enabled = true
}

async function save(): Promise<void> {
  if (busy.value || formError.value) return
  saving.value = true
  dropTest()
  try {
    const v = await setLogMirror({
      enabled: draft.enabled,
      urls: locked.value ? current.value?.urls ?? [] : splitURLs(draft.urls),
      index_prefix: draft.index_prefix.trim(),
      timezone: draft.timezone.trim(),
      route_name_template: draft.route_name_template.trim()
    })
    current.value = v
    fill(v)
    toast.success(t('platform.system.logMirror.saved'))
  } catch (e) {
    toast.error(t('platform.system.logMirror.saveFailed', { message: errorMessage(e) }))
  } finally {
    saving.value = false
  }
}

async function reset(): Promise<void> {
  askReset.value = false
  if (busy.value) return
  resetting.value = true
  dropTest()
  try {
    const v = await resetLogMirror()
    current.value = v
    fill(v)
    toast.success(t('platform.system.logMirror.resetDone'))
  } catch (e) {
    toast.error(t('platform.system.logMirror.resetFailed', { message: errorMessage(e) }))
  } finally {
    resetting.value = false
  }
}

/** A test answer that arrives after a newer test, a save or a reset is dropped. */
function dropTest(): void {
  testSeq++
  testing.value = false
  results.value = null
}

async function runTest(): Promise<void> {
  if (busy.value || testBlocked.value) return
  const mine = ++testSeq
  testing.value = true
  results.value = null
  try {
    const r = (await testLogMirror(locked.value ? [] : splitURLs(draft.urls))).results
    if (mine === testSeq) results.value = r
  } catch (e) {
    if (mine === testSeq) toast.error(t('platform.system.logMirror.testFailed', { message: errorMessage(e) }))
  } finally {
    if (mine === testSeq) testing.value = false
  }
}

/** The status of the answering instance, read again while the page is open; the draft is never touched. */
async function refreshStatus(): Promise<void> {
  if (statusController || busy.value || !current.value) return
  const mine = (statusController = new AbortController())
  try {
    const v = await getLogMirror(mine.signal)
    if (mine.signal.aborted || busy.value || !current.value) return
    current.value = { ...current.value, status: v.status }
  } catch {
    // a failed refresh keeps what was shown
  } finally {
    if (statusController === mine) statusController = null
  }
}

onMounted(() => {
  void refresh()
  timer = setInterval(() => {
    if (current.value && !document.hidden) void refreshStatus()
  }, LOG_MIRROR_REFRESH_MS)
})
onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
  timer = null
  controller?.abort()
  controller = null
  statusController?.abort()
  statusController = null
})
</script>
