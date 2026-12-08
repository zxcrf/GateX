<template>
  <!-- 邮件服务器 (SMTP): what upstream sends its e-mails through, the ops alert e-mails among them. -->
  <section class="gx-card space-y-3 p-4" data-test="smtp-card">
    <CardHeader :title="t('platform.system.smtp.title')" :subtitle="t('platform.system.smtp.subtitle')" class="!mb-0" />
    <GxAlert v-if="!current && loadError" type="warning" data-test="smtp-load-error">
      <span>{{ t('platform.system.smtp.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!current" height="96px" />
    <form v-else class="space-y-4" novalidate data-test="smtp-form" @submit.prevent="save">
      <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
        <GxInput id="smtp-host" v-model="draft.host" class="md:col-span-2" :label="t('platform.system.smtp.host')" :error="errors.host" placeholder="smtp.example.com" autocomplete="off" data-test="smtp-host" />
        <GxInput id="smtp-port" v-model="draft.port" :label="t('platform.system.smtp.port')" :error="errors.port" inputmode="numeric" autocomplete="off" data-test="smtp-port" />
        <GxInput id="smtp-username" v-model="draft.username" :label="t('platform.system.smtp.username')" autocomplete="off" data-test="smtp-username" />
        <GxInput
          id="smtp-password"
          v-model="draft.password"
          type="password"
          :label="t('platform.system.smtp.password')"
          :placeholder="current.password_set ? t('platform.system.smtp.passwordKeep') : ''"
          :hint="current.password_set ? t('platform.system.smtp.passwordSet') : undefined"
          autocomplete="new-password"
          data-test="smtp-password"
        />
        <div>
          <span class="gx-form-label">{{ t('platform.system.smtp.useTls') }}</span>
          <div class="flex min-h-ctl items-center">
            <GxToggle v-model="draft.use_tls" :aria-label="t('platform.system.smtp.useTls')" data-test="smtp-tls" />
          </div>
        </div>
        <GxInput id="smtp-from" v-model="draft.from" :label="t('platform.system.smtp.from')" :error="errors.from" placeholder="noreply@example.com" autocomplete="off" data-test="smtp-from" />
        <GxInput id="smtp-from-name" v-model="draft.from_name" :label="t('platform.system.smtp.fromName')" :maxlength="100" autocomplete="off" data-test="smtp-from-name" />
        <GxInput id="smtp-test-to" v-model="testTo" :label="t('platform.system.smtp.testTo')" :error="testToError" placeholder="ops@example.com" autocomplete="off" data-test="smtp-test-to" />
      </div>
      <div class="flex flex-wrap justify-end gap-2">
        <GxButton :loading="testing" :disabled="busy || !!errors.host || !draft.host.trim()" data-test="smtp-test" @click="runTest">{{ t('platform.system.smtp.test') }}</GxButton>
        <GxButton :loading="sending" :disabled="busy || !draft.host.trim()" data-test="smtp-send" @click="sendTest">{{ t('platform.system.smtp.send') }}</GxButton>
        <GxButton type="submit" variant="primary" :loading="saving" :disabled="busy" data-test="smtp-save">{{ t('platform.system.smtp.save') }}</GxButton>
      </div>
    </form>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { getSmtpSettings, sendTestEmail, setSmtpSettings, testSmtp, type SmtpProbe, type SmtpSettings } from '@/api/settings'
import { GxAlert, GxButton, GxInput, GxSkeleton, GxToggle, useToast } from '@/components/base'
import { CardHeader } from '@/components/house'

/**
 * The mail server (GET / PUT /gatex/admin/smtp): host, port, sign-in, sender and TLS. The password is write-only:
 * left empty it stays as stored. 测试连接 and 发送测试邮件 use the form as typed (upstream's test endpoints take a
 * field left empty, the password, from what is stored), so a server can be tried before it is saved.
 */
const { t } = useI18n()
const toast = useToast()

const current = ref<SmtpSettings | null>(null)
const loadError = ref('')
const draft = reactive({ host: '', port: '587', username: '', password: '', from: '', from_name: '', use_tls: false })
const testTo = ref('')
const saving = ref(false)
const testing = ref(false)
const sending = ref(false)
const busy = computed(() => saving.value || testing.value || sending.value)
const tried = ref(false)
const testTried = ref(false)

const EMAIL = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/
const errorsNow = computed(() => {
  const out: { host?: string; port?: string; from?: string } = {}
  if (/[\s/@]/.test(draft.host.trim())) out.host = t('platform.system.smtp.hostInvalid')
  const port = draft.port.trim()
  if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) out.port = t('platform.system.smtp.portInvalid')
  if (draft.from.trim() && !EMAIL.test(draft.from.trim())) out.from = t('platform.system.smtp.fromInvalid')
  return out
})
const errors = computed(() => (tried.value ? errorsNow.value : {}))
const testToError = computed(() => (testTried.value && !EMAIL.test(testTo.value.trim()) ? t('platform.system.smtp.testToInvalid') : undefined))

function fill(v: SmtpSettings): void {
  current.value = v
  Object.assign(draft, { host: v.host, port: String(v.port || 587), username: v.username, password: '', from: v.from, from_name: v.from_name, use_tls: v.use_tls })
  tried.value = false
}

async function load(): Promise<void> {
  loadError.value = ''
  try {
    fill(await getSmtpSettings())
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(load)

function probe(): SmtpProbe {
  return { smtp_host: draft.host.trim(), smtp_port: Number(draft.port.trim()), smtp_username: draft.username.trim(), smtp_password: draft.password, smtp_use_tls: draft.use_tls }
}

async function save(): Promise<void> {
  tried.value = true
  if (busy.value || Object.keys(errorsNow.value).length > 0) return
  saving.value = true
  try {
    fill(
      await setSmtpSettings({
        host: draft.host.trim(),
        port: Number(draft.port.trim()),
        username: draft.username.trim(),
        from: draft.from.trim(),
        from_name: draft.from_name.trim(),
        use_tls: draft.use_tls,
        ...(draft.password ? { password: draft.password } : {})
      })
    )
    toast.success(t('platform.system.smtp.saved'))
  } catch (e) {
    toast.error(t('platform.system.smtp.saveFailed', { message: errorMessage(e) }))
  } finally {
    saving.value = false
  }
}

async function runTest(): Promise<void> {
  tried.value = true
  if (busy.value || errorsNow.value.host || errorsNow.value.port) return
  testing.value = true
  try {
    await testSmtp(probe())
    toast.success(t('platform.system.smtp.testOk'))
  } catch (e) {
    toast.error(t('platform.system.smtp.testFailed', { message: errorMessage(e) }))
  } finally {
    testing.value = false
  }
}

async function sendTest(): Promise<void> {
  tried.value = true
  testTried.value = true
  if (busy.value || Object.keys(errorsNow.value).length > 0 || testToError.value) return
  sending.value = true
  try {
    const to = testTo.value.trim()
    await sendTestEmail(to, { ...probe(), smtp_from_email: draft.from.trim(), smtp_from_name: draft.from_name.trim() })
    toast.success(t('platform.system.smtp.sent', { email: to }))
  } catch (e) {
    toast.error(t('platform.system.smtp.sendFailed', { message: errorMessage(e) }))
  } finally {
    sending.value = false
  }
}
</script>
