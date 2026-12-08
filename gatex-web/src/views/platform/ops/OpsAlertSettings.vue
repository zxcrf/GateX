<template>
  <GxDrawer :show="show" :title="t('ops.rules.title')" size="xl" @close="emit('close')">
    <div class="space-y-6" data-test="ops-alert-settings">
      <!-- 邮件通知: whether alert e-mails go out, to whom, from which level, how many an hour; and whether a mail server is set. -->
      <section class="space-y-3" data-test="ops-alert-email">
        <CardHeader :title="t('ops.rules.email.title')" :subtitle="t('ops.rules.email.subtitle')" class="!mb-0" />
        <GxAlert v-if="smtpMissing" type="warning" data-test="ops-smtp-missing">
          <span>{{ t('ops.rules.email.smtpMissing') }}</span>
          <template #action>
            <RouterLink to="/platform/settings" class="gx-btn gx-btn-sm gx-btn-default" data-test="ops-smtp-link">{{ t('ops.rules.email.smtpSettings') }}</RouterLink>
          </template>
        </GxAlert>
        <p v-else-if="smtp" class="text-caption text-fg-muted" data-test="ops-smtp-ready">{{ t('ops.rules.email.smtpReady', { host: smtp.host }) }}</p>

        <PanelError v-if="emailLoadError && !email" :message="emailLoadError" data-test="ops-email-error" @retry="loadEmail" />
        <GxSkeleton v-else-if="!email" height="96px" />
        <form v-else class="space-y-4" novalidate data-test="ops-email-form" @submit.prevent="saveEmail">
          <label class="flex items-center gap-2 text-body text-fg">
            <GxToggle v-model="emailDraft.enabled" :aria-label="t('ops.rules.email.enabled')" data-test="ops-email-enabled" />
            {{ t('ops.rules.email.enabled') }}
          </label>
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 md:grid-cols-3">
            <GxTextArea id="ops-email-recipients" v-model="emailDraft.recipients" class="md:col-span-2" :rows="3" :label="t('ops.rules.email.recipients')" :hint="t('ops.rules.email.recipientsHint')" :error="emailTried ? recipientsError : undefined" data-test="ops-email-recipients" />
            <div class="space-y-4">
              <div>
                <label for="ops-email-severity" class="gx-form-label">{{ t('ops.rules.email.minSeverity') }}</label>
                <GxSelect id="ops-email-severity" v-model="emailDraft.min_severity" :options="minSeverityOptions" :searchable="false" :aria-label="t('ops.rules.email.minSeverity')" data-test="ops-email-severity" />
              </div>
              <GxInput id="ops-email-rate" v-model="emailDraft.rate" :label="t('ops.rules.email.rateLimit')" :hint="t('ops.rules.email.rateLimitHint')" :error="emailTried ? rateError : undefined" inputmode="numeric" autocomplete="off" data-test="ops-email-rate" />
            </div>
          </div>
          <div class="flex justify-end">
            <GxButton type="submit" variant="primary" :loading="emailSaving" data-test="ops-email-save">{{ t('ops.rules.email.save') }}</GxButton>
          </div>
        </form>
      </section>

      <!-- 告警规则 -->
      <section class="space-y-3" data-test="ops-rules">
        <CardHeader :title="t('ops.rules.rulesTitle')" :subtitle="t('ops.rules.rulesSubtitle')" class="!mb-0">
          <template #action>
            <GxButton size="sm" variant="primary" data-test="ops-rule-create" @click="openEditor(null)">{{ t('ops.rules.create') }}</GxButton>
          </template>
        </CardHeader>
        <PanelError v-if="rulesError && !rules" :message="rulesError" data-test="ops-rules-error" @retry="loadRules" />
        <GxSkeleton v-else-if="!rules" height="120px" />
        <GxEmpty v-else-if="rules.length === 0" class="py-8" data-test="ops-rules-empty">{{ t('ops.rules.empty') }}</GxEmpty>
        <ul v-else class="divide-y divide-border rounded-lg border border-border">
          <li v-for="r in rules" :key="r.id" class="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3" :data-id="r.id" data-test="ops-rule">
            <div class="min-w-0 flex-1 basis-60">
              <div class="flex flex-wrap items-center gap-2">
                <GxTag :tone="severityTone(r.severity)">{{ severityText(r.severity) }}</GxTag>
                <span class="truncate font-medium text-fg" :title="r.description || undefined" data-test="ops-rule-name">{{ r.name }}</span>
              </div>
              <p class="mt-1 text-body text-fg" data-test="ops-rule-condition">{{ conditionText(r) }}</p>
              <p class="text-caption text-fg-muted" data-test="ops-rule-detail">{{ detailText(r) }}</p>
            </div>
            <div class="flex items-center gap-3">
              <!-- The switch is named by its aria-label (启用规则 …); the word beside it is only seen. -->
              <span class="flex items-center gap-1.5 text-caption text-fg-muted">
                <GxToggle :model-value="r.enabled" :disabled="toggling.has(r.id)" :aria-label="t('ops.rules.toggle', { name: r.name })" data-test="ops-rule-enabled" @update:model-value="(v) => toggle(r, v)" />
                <span aria-hidden="true">{{ t('ops.rules.col.enabled') }}</span>
              </span>
              <GxButton size="sm" variant="link" data-test="ops-rule-edit" @click="openEditor(r)">{{ t('ops.rules.edit') }}</GxButton>
              <GxButton size="sm" variant="link" danger data-test="ops-rule-delete" @click="pendingDelete = r">{{ t('ops.rules.delete') }}</GxButton>
            </div>
          </li>
        </ul>
      </section>
    </div>

    <OpsAlertRuleDialog :show="editor.open" :target="editor.target" :groups="groups" @close="editor.open = false" @saved="onSaved" />
    <GxConfirmDialog
      :show="!!pendingDelete"
      :title="t('ops.rules.deleteTitle')"
      :message="t('ops.rules.deleteMessage', { name: pendingDelete?.name ?? '' })"
      :confirm-text="t('ops.rules.delete')"
      danger
      @confirm="removeRule"
      @cancel="pendingDelete = null"
    />
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { deleteOpsAlertRule, getOpsEmailAlertConfig, listOpsAlertRuleDetails, setOpsEmailAlertConfig, updateOpsAlertRule, type OpsAlertRuleDetail, type OpsEmailAlertConfig } from '@/api/ops'
import { getSmtpSettings, type SmtpSettings } from '@/api/settings'
import type { GroupOption } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxEmpty, GxInput, GxSelect, GxSkeleton, GxTag, GxTextArea, GxToggle, useToast } from '@/components/base'
import { CardHeader } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { metricDef, toggled } from './alertRules'
import { severityText, severityTone } from './alerts'
import OpsAlertRuleDialog from './OpsAlertRuleDialog.vue'

/**
 * 告警设置 (platform administrator): who gets the alert e-mails (the alert part of
 * /admin/ops/email-notification/config) and the alert rules (/admin/ops/alert-rules). Upstream evaluates the
 * enabled rules every minute while ops monitoring is on; a firing rule is an event in 告警事件, and an e-mail when
 * the rule says so, e-mail is on, its level is at least the minimum and a mail server is set (系统设置 → SMTP).
 * Everything is read again each time the drawer opens.
 */
const props = defineProps<{ show: boolean; groups: GroupOption[] }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const toast = useToast()

/* ---- the mail server: only whether one is set ---- */
const smtp = ref<SmtpSettings | null>(null)
const smtpMissing = computed(() => smtp.value !== null && !smtp.value.host)
async function loadSmtp(): Promise<void> {
  try {
    smtp.value = await getSmtpSettings()
  } catch {
    smtp.value = null // not said either way
  }
}

/* ---- 邮件通知 ---- */
const email = ref<OpsEmailAlertConfig | null>(null)
const emailLoadError = ref('')
const emailDraft = reactive({ enabled: true, recipients: '', min_severity: '' as OpsEmailAlertConfig['min_severity'], rate: '0' })
const emailTried = ref(false)
const emailSaving = ref(false)
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/
const RATE_MAX = 10000

function fillEmail(c: OpsEmailAlertConfig): void {
  email.value = c
  // `info` reaches P0-P3 like no minimum: the form offers the three that differ.
  Object.assign(emailDraft, { enabled: c.enabled, recipients: (c.recipients ?? []).join('\n'), min_severity: c.min_severity === 'info' ? '' : c.min_severity, rate: String(c.rate_limit_per_hour ?? 0) })
  emailTried.value = false
}
async function loadEmail(): Promise<void> {
  emailLoadError.value = ''
  try {
    fillEmail(await getOpsEmailAlertConfig())
  } catch (e) {
    emailLoadError.value = t('ops.rules.email.loadFailed', { message: errorMessage(e) })
  }
}
const recipientList = computed(() => [...new Set(emailDraft.recipients.split(/[\s,;，；]+/).map((x) => x.trim()).filter(Boolean))])
const recipientsError = computed(() => {
  const bad = recipientList.value.find((x) => !EMAIL.test(x))
  if (bad) return t('ops.rules.email.recipientsInvalid', { email: bad })
  return emailDraft.enabled && recipientList.value.length === 0 ? t('ops.rules.email.recipientsRequired') : undefined
})
const rateError = computed(() => (/^\d+$/.test(emailDraft.rate.trim()) && Number(emailDraft.rate) <= RATE_MAX ? undefined : t('ops.rules.email.rateLimitInvalid', { max: RATE_MAX })))
const minSeverityOptions = computed(() => (['', 'warning', 'critical'] as const).map((v) => ({ value: v, label: t(`ops.rules.email.severity.${v || 'all'}`) })))

async function saveEmail(): Promise<void> {
  emailTried.value = true
  if (emailSaving.value || !email.value || recipientsError.value || rateError.value) return
  emailSaving.value = true
  try {
    fillEmail(await setOpsEmailAlertConfig({ ...email.value, enabled: emailDraft.enabled, recipients: recipientList.value, min_severity: emailDraft.min_severity, rate_limit_per_hour: Number(emailDraft.rate.trim()) }))
    toast.success(t('ops.rules.email.saved'))
  } catch (e) {
    toast.error(t('ops.rules.email.saveFailed', { message: errorMessage(e) }))
  } finally {
    emailSaving.value = false
  }
}

/* ---- 告警规则 ---- */
const rules = ref<OpsAlertRuleDetail[] | null>(null)
const rulesError = ref('')
const toggling = reactive(new Set<number>())
const editor = reactive<{ open: boolean; target: OpsAlertRuleDetail | null }>({ open: false, target: null })
const pendingDelete = ref<OpsAlertRuleDetail | null>(null)

/** Newest first, as upstream's console lists them. */
const sorted = (list: OpsAlertRuleDetail[]) => [...list].sort((a, b) => b.id - a.id)
async function loadRules(): Promise<void> {
  rulesError.value = ''
  try {
    rules.value = sorted(await listOpsAlertRuleDetails())
  } catch (e) {
    rulesError.value = t('ops.rules.loadFailed', { message: errorMessage(e) })
  }
}
function replace(r: OpsAlertRuleDetail): void {
  const list = (rules.value ?? []).filter((x) => x.id !== r.id)
  rules.value = sorted([...list, r])
}

function openEditor(r: OpsAlertRuleDetail | null): void {
  editor.target = r
  editor.open = true
}
function onSaved(r: OpsAlertRuleDetail): void {
  editor.open = false
  replace(r)
}

async function toggle(r: OpsAlertRuleDetail, enabled: boolean): Promise<void> {
  if (toggling.has(r.id)) return
  toggling.add(r.id)
  try {
    replace(await updateOpsAlertRule(r.id, toggled(r, enabled)))
  } catch (e) {
    toast.error(t('ops.rules.toggleFailed', { message: errorMessage(e) }))
  } finally {
    toggling.delete(r.id)
  }
}

async function removeRule(): Promise<void> {
  const r = pendingDelete.value
  pendingDelete.value = null
  if (!r) return
  try {
    await deleteOpsAlertRule(r.id)
    rules.value = (rules.value ?? []).filter((x) => x.id !== r.id)
    toast.success(t('ops.rules.deleted'))
  } catch (e) {
    toast.error(t('ops.rules.deleteFailed', { message: errorMessage(e) }))
  }
}

/* ---- how a rule reads ---- */
const groupName = (id: number) => props.groups.find((g) => g.id === id)?.name ?? t('ops.rules.groupMissing', { id })
function conditionText(r: OpsAlertRuleDetail): string {
  const def = metricDef(r.metric_type)
  const metric = def ? t(`ops.rules.metric.${def.key}`) : t('ops.rules.unknownMetric', { key: r.metric_type })
  return t('ops.rules.condition', { metric, operator: r.operator, threshold: `${r.threshold}${def?.percent ? '%' : ''}` })
}
function detailText(r: OpsAlertRuleDetail): string {
  const g = Number(r.filters?.group_id)
  const parts = [
    t('ops.rules.conditionDetail', { window: r.window_minutes, sustained: r.sustained_minutes, cooldown: r.cooldown_minutes }),
    Number.isInteger(g) && g > 0 ? groupName(g) : metricDef(r.metric_type)?.group === 'none' ? '' : t('ops.rules.allGroups'),
    r.notify_email ? t('ops.rules.emailOn') : t('ops.rules.emailOff')
  ]
  return parts.filter(Boolean).join(' · ')
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    void loadSmtp()
    void loadEmail()
    void loadRules()
  },
  { immediate: true }
)
</script>
