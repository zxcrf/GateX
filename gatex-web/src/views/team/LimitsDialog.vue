<template>
  <GxModal :show="show" :title="t('limits.editTitle', { name: label })" size="lg" @close="emit('close')">
    <!-- 用户管理: one upstream account per membership, each with its own limits; the administrator picks which. -->
    <template v-if="picking">
      <GxAlert v-if="accounts.length === 0" type="warning" data-test="limits-no-account">{{ t('limits.noAccount') }}</GxAlert>
      <div v-else-if="accounts.length > 1" class="gx-form-item mb-5" data-test="limits-account-field">
        <label for="limits-account" class="gx-form-label">{{ t('limits.account') }}</label>
        <GxSelect
          id="limits-account"
          :model-value="picked"
          :options="accountOptions"
          :placeholder="t('limits.accountPlaceholder')"
          :aria-label="t('limits.account')"
          :searchable="false"
          :disabled="submitting"
          data-test="limits-account"
          @update:model-value="(v) => (picked = typeof v === 'number' ? v : null)"
        />
      </div>
    </template>

    <!-- The dialog starts from a fresh read of this member, never from the row of the list. -->
    <div v-if="loading" class="space-y-3" data-test="limits-loading">
      <GxSkeleton height="34px" />
      <GxSkeleton height="120px" />
    </div>
    <GxAlert v-else-if="loadError" type="error" data-test="limits-load-error">
      <span class="text-fg">{{ loadError }}</span>
      <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>

    <form v-else-if="base" id="limits-form" class="space-y-5" novalidate @submit.prevent="submit">
      <!-- Somebody else saved in between: nothing of ours was saved; their values are shown, ours stay below until the user decides. -->
      <GxAlert v-if="conflict" type="warning" :title="t('limits.conflictTitle')" data-test="limits-conflict">
        <div class="space-y-2">
          <p>{{ t('limits.conflictNote') }}</p>
          <ul class="space-y-0.5" data-test="limits-conflict-current">
            <li>{{ t('limits.concurrency') }}：{{ conflict.concurrency > 0 ? conflict.concurrency : t('limits.unlimited') }}</li>
            <li>{{ t('limits.rpm') }}：{{ conflict.rpm_limit > 0 ? conflict.rpm_limit : t('limits.unlimited') }}</li>
            <li v-for="q in conflict.platform_quotas" :key="q.platform">{{ platformLabel(q.platform) }}：{{ limitsText(q) }}</li>
            <li v-if="conflict.platform_quotas.length === 0">{{ t('limits.noQuota') }}</li>
          </ul>
          <GxButton size="sm" data-test="limits-reload" @click="takeCurrent">{{ t('limits.reload') }}</GxButton>
        </div>
      </GxAlert>

      <!-- Read only: the policy is bound on 限流策略 (platform administrator). -->
      <p class="flex flex-wrap items-center gap-2 text-body" data-test="limits-rate-policy">
        <span class="text-fg-muted">{{ t('limits.ratePolicy') }}</span>
        <template v-if="base.rate_policy">
          <span class="font-medium text-fg">{{ base.rate_policy.name }}</span>
          <GxTag v-if="base.rate_policy.source === 'default'" tone="neutral">{{ t('rate.defaultTag') }}</GxTag>
        </template>
        <span v-else class="text-fg-muted">{{ t('limits.unlimited') }}</span>
      </p>

      <div class="gx-form-item grid grid-cols-1 gap-x-4 gap-y-6 sm:grid-cols-2">
        <GxInput id="limits-concurrency" v-model="form.concurrency" inputmode="numeric" :label="t('limits.concurrency')" :placeholder="base.concurrency > 0 ? undefined : t('limits.unlimited')" :hint="concurrencyHint" :error="errors.concurrency" autocomplete="off" />
        <GxInput id="limits-rpm" v-model="form.rpm" inputmode="numeric" :label="t('limits.rpm')" :hint="t('limits.rpmHint')" :error="errors.rpm" autocomplete="off" />
      </div>

      <section class="space-y-3" data-test="limits-quotas">
        <h4 class="gx-card-title">{{ t('limits.quotas') }}</h4>
        <p v-if="rows.length === 0" class="text-body text-fg-muted" data-test="limits-no-quota">{{ t('limits.noQuota') }}</p>

        <div v-for="row in rows" :key="row.platform" class="rounded border border-border p-3" :class="row.removed && 'bg-canvas'" :data-test="`quota-${row.platform}`">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="font-medium text-fg">{{ platformLabel(row.platform) }}</span>
            <GxButton v-if="!row.removed" size="sm" danger data-test="quota-remove" @click="row.removed = true">{{ t('limits.removePlatform') }}</GxButton>
            <GxButton v-else-if="supported(row.platform)" size="sm" data-test="quota-restore" @click="row.removed = false">{{ t('limits.restorePlatform') }}</GxButton>
          </div>

          <!-- Removing a platform's quota also throws its usage counters away: said before it is saved. -->
          <GxAlert v-if="row.removed" type="warning" class="mt-2" data-test="quota-remove-warning">
            {{ row.loaded ? t('limits.removeWarning', { platform: platformLabel(row.platform), usage: usageText(row.loaded) }) : t('limits.removeNew', { platform: platformLabel(row.platform) }) }}
          </GxAlert>
          <!-- A platform the server no longer accepts in a quota: the save would be refused as a whole while it is in the set. -->
          <div v-else-if="!supported(row.platform)" class="mt-2 space-y-1" data-test="quota-unsupported">
            <p class="gx-form-error">{{ t('limits.unsupported') }}</p>
            <p v-if="row.loaded" class="text-body text-fg-muted tabular-nums">{{ limitsText(row.loaded) }}</p>
          </div>
          <div v-else class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div v-for="w in QUOTA_WINDOWS" :key="w">
              <GxInput :id="`quota-${row.platform}-${w}`" v-model="row.limits[w]" inputmode="decimal" :label="t(`limits.window.${w}`)" :placeholder="t('limits.unlimited')" :error="errors[`${row.platform}.${w}`]" autocomplete="off" />
              <!-- What the member has used in the running window, next to the limit it is measured against. -->
              <p v-if="row.loaded" class="mt-1 flex flex-wrap items-center gap-x-2 text-caption text-fg-muted" :data-test="`quota-usage-${row.platform}-${w}`">
                <span class="tabular-nums">{{ t('limits.used', { amount: formatMoney(row.loaded[`${w}_usage_usd`], 4) }) }}</span>
                <button type="button" class="gx-link disabled:cursor-not-allowed disabled:text-fg-muted" :disabled="resetting !== '' || dirty" :data-test="`quota-reset-${row.platform}-${w}`" @click="askReset = { platform: row.platform, window: w }">{{ t('limits.reset') }}</button>
              </p>
            </div>
          </div>
          <p v-if="!row.removed && errors[row.platform]" class="gx-form-error mt-2" data-test="quota-row-error">{{ errors[row.platform] }}</p>
        </div>

        <!-- A reset answers with the member's limits as they are now and the dialog is rebuilt from that, so it is only offered while nothing is typed that would be lost. -->
        <p v-if="dirty && rows.some((r) => r.loaded && !r.removed)" class="text-caption text-fg-muted" data-test="reset-blocked">{{ t('limits.resetBlocked') }}</p>

        <div v-if="addable.length > 0" class="flex flex-wrap items-end gap-2">
          <div class="w-56 max-w-full">
            <label for="limits-add-platform" class="gx-form-label">{{ t('limits.addPlatform') }}</label>
            <GxSelect id="limits-add-platform" v-model="adding" :options="addable" :placeholder="t('limits.pickPlatform')" :aria-label="t('limits.addPlatform')" />
          </div>
          <GxButton :disabled="!adding" data-test="quota-add" @click="addPlatform">{{ t('limits.add') }}</GxButton>
        </div>
      </section>

      <p v-if="errors.form" class="gx-form-error" data-test="limits-form-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <!-- Why saving is not possible right now, as text next to the button. -->
      <span v-if="saveBlocked" class="mr-auto text-caption text-danger-500" data-test="limits-save-blocked">{{ saveBlocked }}</span>
      <GxButton :disabled="submitting" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="limits-form" variant="primary" :loading="submitting" :disabled="!base || !!saveBlocked" data-test="limits-save">{{ t('common.save') }}</GxButton>
    </template>
  </GxModal>

  <GxConfirmDialog
    :show="!!askReset"
    :title="t('limits.resetTitle')"
    :message="askReset ? t('limits.resetMessage', { name: label, platform: platformLabel(askReset.platform), window: t(`limits.windowName.${askReset.window}`) }) : ''"
    :confirm-text="t('limits.reset')"
    :cancel-text="t('common.cancel')"
    @confirm="doReset"
    @cancel="askReset = null"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import {
  getMemberLimits,
  limitsConflict,
  patchMemberLimits,
  platformLabel,
  QUOTA_PLATFORMS,
  QUOTA_WINDOWS,
  resetMemberQuota,
  type LimitsPatch,
  type MemberLimits,
  type PlatformQuota,
  type PlatformQuotaInput,
  type QuotaWindow
} from '@/api/limits'
import type { MemberView } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxInput, GxModal, GxSelect, GxSkeleton, GxTag, useToast } from '@/components/base'
import { formatMoney } from '@/components/house'
import { useSessionStore } from '@/stores/session'

/**
 * Edit one member's limits: concurrency, requests per minute, and the cost quota per platform.
 *
 * WHAT IS SENT. The server REPLACES the member's whole quota set with what a save sends, and a platform that
 * is not in it loses its quota together with its usage counters. So:
 *  - the dialog is filled from a read of this member made when it opens (GET /team/members/:id/limits), not
 *    from the list row, and every save carries that read's `limits_version`. If the limits changed in
 *    between, the server saves nothing and answers 409 GATEX_LIMITS_CHANGED with the current item: the
 *    dialog shows those values above the user's own, blocks the save, and offers to load them. Nothing is
 *    merged by the page;
 *  - a save always sends every platform the dialog holds; a platform leaves the set only through 移除,
 *    which says what is discarded before anything is saved; a platform with no limit in any window would
 *    not be stored either, so that is refused here instead of silently becoming a removal;
 *  - concurrency and RPM are sent only when the user changed them. A row whose stored concurrency is 0
 *    (upstream's "no limit", e.g. made in the console) can therefore be edited without touching it;
 *  - a stored platform the server no longer accepts cannot be sent at all: it is marked and the save is
 *    blocked until it is removed.
 *
 * RESET. Resetting a window answers with the member's limits as they are now (with their version). The rows
 * are rebuilt from that answer, platforms the dialog did not hold included. It is offered only while the
 * form has no unsaved change, so that rebuilding never throws typed values away.
 */
const props = defineProps<{
  show: boolean
  memberId: number | null
  label: string
  /**
   * A person's memberships (用户管理): the administrator picks the account whose limits are edited. Removed
   * memberships are not offered; a single one is taken without asking. When given, `memberId` is not used.
   */
  memberships?: MemberView[] | null
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', m: MemberLimits): void; (e: 'changed', m: MemberLimits): void }>()
const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()
const concurrencyHint = computed(() => {
  if (!base.value) return undefined
  if (session.isPlatformAdmin) {
    return base.value.concurrency > 0 ? t('limits.concurrencyQosHint') : `${t('limits.concurrencyUnlimitedHint')}；${t('limits.concurrencyQosHint')}`
  }
  return base.value.concurrency > 0 ? undefined : t('limits.concurrencyUnlimitedHint')
})

const picking = computed(() => !!props.memberships)
const accounts = computed(() => (props.memberships ?? []).filter((m) => m.status !== 'removed'))
const accountOptions = computed(() => accounts.value.map((m) => ({ value: m.id, label: `${m.team.name}（${m.team.code}）` })))
/** The membership picked in the account field (person mode). */
const picked = ref<number | null>(null)
/** The member whose limits the dialog reads and writes. */
const targetId = computed(() => (picking.value ? picked.value : props.memberId))

/** Largest concurrency / RPM the server accepts (teamsvc.MaxLimitValue). */
const MAX_LIMIT = 1_000_000

interface Row {
  platform: string
  /** As typed; '' = no limit for that window. */
  limits: Record<QuotaWindow, string>
  /** The quota as loaded (its limits and usage); null for a platform added in this dialog. */
  loaded: PlatformQuota | null
  removed: boolean
}

/** The member's limits the form was built from; its `limits_version` goes out with the save. */
const base = ref<MemberLimits | null>(null)
const loading = ref(false)
const loadError = ref('')
const conflict = ref<MemberLimits | null>(null)
const form = reactive({ concurrency: '', rpm: '' })
const rows = ref<Row[]>([])
const errors = reactive<Record<string, string>>({})
const submitting = ref(false)
const adding = ref<string | null>(null)

const text = (v: number | null | undefined): string => (v === null || v === undefined ? '' : String(v))
const rowOf = (q: PlatformQuota): Row => ({ platform: q.platform, limits: { daily: text(q.daily_limit_usd), weekly: text(q.weekly_limit_usd), monthly: text(q.monthly_limit_usd) }, loaded: q, removed: false })
const supported = (platform: string): boolean => QUOTA_PLATFORMS.some((p) => p.id === platform)
/** Stored 0 (upstream's "no limit") is an empty field: GateX only sets values from 1. */
const concurrencyText = (m: MemberLimits): string => (m.concurrency > 0 ? String(m.concurrency) : '')

function fill(m: MemberLimits): void {
  for (const k of Object.keys(errors)) delete errors[k]
  base.value = m
  conflict.value = null
  form.concurrency = concurrencyText(m)
  form.rpm = String(m.rpm_limit)
  rows.value = m.platform_quotas.map(rowOf)
  adding.value = null
}

let seq = 0
async function load(): Promise<void> {
  const id = targetId.value
  const mine = ++seq
  base.value = null
  loadError.value = ''
  if (id === null) {
    loading.value = false
    return
  }
  loading.value = true
  try {
    const m = await getMemberLimits(id)
    if (mine === seq) fill(m)
  } catch (e) {
    if (mine === seq) loadError.value = errorMessage(e, t('house.list.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}
// Person mode: on opening, a single account is taken; with several the administrator picks one.
watch(
  () => [props.show, props.memberships] as const,
  ([open]) => {
    if (open && picking.value) picked.value = accounts.value.length === 1 ? accounts.value[0].id : null
  },
  { immediate: true }
)
watch(
  () => [props.show, targetId.value] as const,
  ([open]) => {
    if (open) void load()
    else seq++
  },
  { immediate: true }
)

/** Something on the form differs from what was loaded (a reset would throw it away). */
const dirty = computed(() => {
  const m = base.value
  if (!m) return false
  if (form.concurrency.trim() !== concurrencyText(m) || form.rpm.trim() !== String(m.rpm_limit)) return true
  return rows.value.some((r) => r.removed || !r.loaded || QUOTA_WINDOWS.some((w) => r.limits[w].trim() !== text(r.loaded![`${w}_limit_usd`])))
})

const addable = computed(() => QUOTA_PLATFORMS.filter((p) => !rows.value.some((r) => r.platform === p.id)).map((p) => ({ value: p.id, label: p.label })))
function addPlatform(): void {
  if (!adding.value) return
  rows.value.push({ platform: adding.value, limits: { daily: '', weekly: '', monthly: '' }, loaded: null, removed: false })
  adding.value = null
}

const usageText = (q: PlatformQuota): string => QUOTA_WINDOWS.map((w) => `${t(`limits.windowShort.${w}`)} ${formatMoney(q[`${w}_usage_usd`], 4)}`).join('，')
/** `日 $10.00，月 $100.00`; `不限` when no window has a limit. */
function limitsText(q: PlatformQuota): string {
  const parts = QUOTA_WINDOWS.filter((w) => q[`${w}_limit_usd`] !== null).map((w) => `${t(`limits.windowShort.${w}`)} ${formatMoney(q[`${w}_limit_usd`] as number)}`)
  return parts.length ? parts.join('，') : t('limits.unlimited')
}

/** Why the save button is off (shown next to it). */
const saveBlocked = computed(() => {
  if (conflict.value) return t('limits.conflictBlocked')
  if (rows.value.some((r) => !r.removed && !supported(r.platform))) return t('limits.unsupportedBlocked')
  return ''
})

const wholeNumber = (s: string): number | null => (/^\d+$/.test(s.trim()) ? Number(s.trim()) : null)
/** '' -> null (no limit); a non-negative finite number; undefined = not a valid amount. */
function amount(s: string): number | null | undefined {
  const v = s.trim()
  if (v === '') return null
  if (!/^\d+(\.\d+)?$/.test(v)) return undefined
  const n = Number(v)
  return Number.isFinite(n) ? n : undefined
}

/** The body of the save, or null when something on the form is wrong (said next to it). */
function build(): LimitsPatch | null {
  for (const k of Object.keys(errors)) delete errors[k]
  const m = base.value
  if (!m) return null
  const body: LimitsPatch = { limits_version: m.limits_version }
  // Concurrency and RPM: only when changed, and checked only then.
  if (form.concurrency.trim() !== concurrencyText(m)) {
    const concurrency = wholeNumber(form.concurrency)
    if (concurrency === null || concurrency < 1 || concurrency > MAX_LIMIT) errors.concurrency = t('limits.concurrencyInvalid', { max: MAX_LIMIT })
    else body.concurrency = concurrency
  }
  if (form.rpm.trim() !== String(m.rpm_limit)) {
    const rpm = wholeNumber(form.rpm)
    if (rpm === null || rpm > MAX_LIMIT) errors.rpm = t('limits.rpmInvalid', { max: MAX_LIMIT })
    else body.rpm_limit = rpm
  }
  const quotas: PlatformQuotaInput[] = []
  for (const row of rows.value) {
    if (row.removed) continue
    const parsed = Object.fromEntries(QUOTA_WINDOWS.map((w) => [w, amount(row.limits[w])])) as Record<QuotaWindow, number | null | undefined>
    for (const w of QUOTA_WINDOWS) if (parsed[w] === undefined) errors[`${row.platform}.${w}`] = t('limits.amountInvalid')
    if (QUOTA_WINDOWS.every((w) => parsed[w] === null)) errors[row.platform] = t('limits.emptyQuota')
    quotas.push({ platform: row.platform, daily_limit_usd: parsed.daily ?? null, weekly_limit_usd: parsed.weekly ?? null, monthly_limit_usd: parsed.monthly ?? null })
  }
  if (Object.keys(errors).length > 0) return null
  body.platform_quotas = quotas
  return body
}

async function submit(): Promise<void> {
  const id = targetId.value
  if (submitting.value || id === null || saveBlocked.value) return
  const body = build()
  if (!body) return
  submitting.value = true
  try {
    const saved = await patchMemberLimits(id, body)
    toast.success(t('limits.saved'))
    emit('saved', saved)
  } catch (e) {
    const current = limitsConflict(e)
    // Nothing was saved. The current values are shown; the form keeps what the user typed.
    if (current) conflict.value = current
    else errors.form = errorMessage(e)
  } finally {
    submitting.value = false
  }
}

/** 载入最新限额: the form becomes the current server values (the user's own edits are given up, by their choice). */
function takeCurrent(): void {
  if (!conflict.value) return
  const current = conflict.value
  fill(current)
  emit('changed', current)
}

/* ---- reset one window's usage (takes effect at once, independent of 保存) ---- */
const askReset = ref<{ platform: string; window: QuotaWindow } | null>(null)
const resetting = ref('')
async function doReset(): Promise<void> {
  const target = askReset.value
  askReset.value = null
  const id = targetId.value
  if (!target || id === null || dirty.value) return
  resetting.value = `${target.platform}.${target.window}`
  try {
    const updated = await resetMemberQuota(id, target.platform, target.window)
    // The answer is the truth now, version included: the form is rebuilt from it (nothing was typed, see `dirty`).
    fill(updated)
    toast.success(t('limits.resetDone'))
    emit('changed', updated)
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    resetting.value = ''
  }
}
</script>
