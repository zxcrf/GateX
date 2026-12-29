<template>
  <GxModal :show="show" :title="t('team.batch.limits.title', { n: rows.length })" size="lg" @close="requestClose">
    <div class="space-y-4">
      <p class="text-caption text-fg-muted">{{ t('team.batch.limits.subtitle') }}</p>

      <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <!-- Concurrency Card -->
        <div :class="['space-y-3 rounded-lg border p-3.5 transition-colors', concMode !== 'keep' ? 'border-brand-300 bg-brand-50' : 'border-border bg-surface']">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="font-semibold text-fg">{{ t('team.batch.limits.concurrencyTitle') }}</span>
            <div class="inline-flex rounded-md border border-border bg-canvas p-0.5">
              <button
                type="button"
                :class="['rounded px-2 py-0.5 text-caption transition-colors', concMode === 'keep' ? 'bg-surface font-semibold text-brand-700' : 'text-fg-muted hover:text-fg']"
                data-test="limits-conc-keep"
                @click="concMode = 'keep'"
              >
                {{ t('team.batch.limits.modeKeep') }}
              </button>
              <button
                type="button"
                :class="['rounded px-2 py-0.5 text-caption transition-colors', concMode === 'set' ? 'bg-surface font-semibold text-brand-700' : 'text-fg-muted hover:text-fg']"
                data-test="limits-conc-set"
                @click="concMode = 'set'"
              >
                {{ t('team.batch.limits.modeSet') }}
              </button>
            </div>
          </div>

          <div v-if="concMode === 'keep'" class="rounded-md bg-canvas px-3 py-2.5 text-caption text-fg-muted">
            {{ t('team.batch.limits.concKeepHint') }}
          </div>
          <div v-else class="space-y-2">
            <GxInput
              v-model="concInput"
              type="text"
              inputmode="numeric"
              :placeholder="t('team.batch.limits.inputPlaceholder')"
              :error="concError"
              autocomplete="off"
              data-test="limits-conc-input"
            >
              <template #suffix><span class="text-caption text-fg-muted">{{ t('team.batch.limits.concUnit') }}</span></template>
            </GxInput>
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-caption text-fg-muted">{{ t('team.batch.limits.quick') }}</span>
              <button
                v-for="v in CONC_PRESETS"
                :key="v"
                type="button"
                :class="['gx-pill px-2 py-0.5', concInput.trim() === String(v) && 'is-active']"
                @click="concInput = String(v)"
              >
                {{ v }}
              </button>
            </div>
          </div>
        </div>

        <!-- RPM Card -->
        <div :class="['space-y-3 rounded-lg border p-3.5 transition-colors', rpmMode !== 'keep' ? 'border-brand-300 bg-brand-50' : 'border-border bg-surface']">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="font-semibold text-fg">{{ t('team.batch.limits.rpmTitle') }}</span>
            <div class="inline-flex rounded-md border border-border bg-canvas p-0.5">
              <button
                type="button"
                :class="['rounded px-2 py-0.5 text-caption transition-colors', rpmMode === 'keep' ? 'bg-surface font-semibold text-brand-700' : 'text-fg-muted hover:text-fg']"
                data-test="limits-rpm-keep"
                @click="rpmMode = 'keep'"
              >
                {{ t('team.batch.limits.modeKeep') }}
              </button>
              <button
                type="button"
                :class="['rounded px-2 py-0.5 text-caption transition-colors', rpmMode === 'set' ? 'bg-surface font-semibold text-brand-700' : 'text-fg-muted hover:text-fg']"
                data-test="limits-rpm-set"
                @click="rpmMode = 'set'"
              >
                {{ t('team.batch.limits.modeSet') }}
              </button>
              <button
                type="button"
                :class="['rounded px-2 py-0.5 text-caption transition-colors', rpmMode === 'unlimited' ? 'bg-surface font-semibold text-brand-700' : 'text-fg-muted hover:text-fg']"
                data-test="limits-rpm-unlimited"
                @click="rpmMode = 'unlimited'"
              >
                {{ t('team.batch.limits.modeUnlimited') }}
              </button>
            </div>
          </div>

          <div v-if="rpmMode === 'keep'" class="rounded-md bg-canvas px-3 py-2.5 text-caption text-fg-muted">
            {{ t('team.batch.limits.rpmKeepHint') }}
          </div>
          <div v-else-if="rpmMode === 'unlimited'" class="rounded-md border border-brand-200 bg-surface px-3 py-2.5 text-caption font-medium text-brand-700">
            {{ t('team.batch.limits.rpmUnlimitedHint') }}
          </div>
          <div v-else class="space-y-2">
            <GxInput
              v-model="rpmInput"
              type="text"
              inputmode="numeric"
              :placeholder="t('team.batch.limits.inputPlaceholder')"
              :error="rpmError"
              autocomplete="off"
              data-test="limits-rpm-input"
            >
              <template #suffix><span class="text-caption text-fg-muted">{{ t('team.batch.limits.rpmUnit') }}</span></template>
            </GxInput>
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-caption text-fg-muted">{{ t('team.batch.limits.quick') }}</span>
              <button
                v-for="v in RPM_PRESETS"
                :key="v"
                type="button"
                :class="['gx-pill px-2 py-0.5', rpmInput.trim() === String(v) && 'is-active']"
                @click="rpmInput = String(v)"
              >
                {{ v }}
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- Diff preview table -->
      <div class="space-y-2">
        <div class="flex items-center justify-between gap-2">
          <span class="gx-form-label">{{ previewHeading }}</span>
          <span class="text-caption text-fg-muted">{{ t('team.batch.move.removeHint') }}</span>
        </div>
        <div class="gx-table-frame max-h-56 overflow-auto">
          <table class="gx-table gx-table-compact gx-table-sticky">
            <thead>
              <tr>
                <th>{{ t('team.batch.move.colMember') }}</th>
                <th>{{ t('team.batch.status.colStatus') }}</th>
                <th>{{ t('team.batch.limits.colConc') }}</th>
                <th>{{ t('team.batch.limits.colRpm') }}</th>
                <th class="w-10"></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="m in rows" :key="m.id">
                <td>
                  <div class="font-medium text-fg">{{ m.person.email }}</div>
                  <div v-if="m.person.display_name" class="text-caption text-fg-muted">{{ m.person.display_name }}</div>
                </td>
                <td>
                  <GxStatusBadge :status="m.status === 'active' ? 'active' : 'inactive'" :label="t(`team.memberStatus.${m.status}`)" />
                </td>
                <td class="tabular-nums">
                  <template v-if="concMode === 'set' && concValue !== null">
                    <template v-if="(m.concurrency ?? 0) === concValue">
                      <span>{{ fmtLimit(m.concurrency ?? 0) }}</span>
                      <GxTag class="ml-1.5" tone="neutral">{{ t('team.batch.limits.noChangeTag') }}</GxTag>
                    </template>
                    <template v-else>
                      <span class="text-fg-muted">{{ fmtLimit(m.concurrency ?? 0) }}</span> → <span class="font-semibold text-brand-700">{{ fmtLimit(concValue) }}</span>
                    </template>
                  </template>
                  <span v-else class="text-fg-muted">{{ fmtLimit(m.concurrency ?? 0) }} · {{ t('team.batch.limits.keepSuffix') }}</span>
                </td>
                <td class="tabular-nums">
                  <template v-if="rpmTarget !== null">
                    <template v-if="(m.rpm_limit ?? 0) === rpmTarget">
                      <span>{{ fmtLimit(m.rpm_limit ?? 0) }}</span>
                      <GxTag class="ml-1.5" tone="neutral">{{ t('team.batch.limits.noChangeTag') }}</GxTag>
                    </template>
                    <template v-else>
                      <span class="text-fg-muted">{{ fmtLimit(m.rpm_limit ?? 0) }}</span> → <span class="font-semibold text-brand-700">{{ fmtLimit(rpmTarget) }}</span>
                    </template>
                  </template>
                  <span v-else class="text-fg-muted">{{ fmtLimit(m.rpm_limit ?? 0) }} · {{ t('team.batch.limits.keepSuffix') }}</span>
                </td>
                <td class="text-center">
                  <GxButton variant="text" size="sm" :aria-label="t('team.batch.removeRowTip')" :title="t('team.batch.removeRowTip')" @click="removeRow(m.id)">
                    <template #icon><GxIcon name="close" /></template>
                  </GxButton>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted">{{ footerHint }}</span>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" :disabled="!canSubmit" data-test="limits-confirm" @click="submit">
        {{ canSubmit ? t('team.batch.limits.confirmCount', { n: rows.length }) : t('team.batch.limits.confirm') }}
      </GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { batchSetMemberLimits } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { BatchResult, MemberView } from '@/api/types'
import { GxButton, GxInput, GxModal, GxStatusBadge, GxTag, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'

const CONC_PRESETS = [10, 20, 50, 100]
const RPM_PRESETS = [60, 120, 300, 600]
const INT_RE = /^\d+$/
const MAX_LIMIT = 1_000_000

const props = defineProps<{
  show: boolean
  members: MemberView[]
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'done', title: string, result: BatchResult): void
}>()

const { t } = useI18n()
const toast = useToast()

const rows = ref<MemberView[]>([])
const concMode = ref<'keep' | 'set'>('keep')
const concInput = ref('')
const rpmMode = ref<'keep' | 'set' | 'unlimited'>('keep')
const rpmInput = ref('')
const submitting = ref(false)

const fmtLimit = (v: number): string => (v > 0 ? v.toLocaleString() : t('team.members.unlimited'))

function parsePositive(raw: string): number | null {
  const s = raw.trim()
  if (!s || !INT_RE.test(s)) return null
  const n = Number(s)
  return n >= 1 && n <= MAX_LIMIT ? n : null
}

const concValue = computed(() => (concMode.value === 'set' ? parsePositive(concInput.value) : null))
const concError = computed(() => (concMode.value === 'set' && concInput.value.trim() !== '' && concValue.value === null ? t('team.batch.limits.valueInvalid') : ''))

const rpmTarget = computed<number | null>(() => {
  if (rpmMode.value === 'unlimited') return 0
  if (rpmMode.value === 'set') return parsePositive(rpmInput.value)
  return null
})
const rpmError = computed(() => (rpmMode.value === 'set' && rpmInput.value.trim() !== '' && rpmTarget.value === null ? t('team.batch.limits.valueInvalid') : ''))

const hasAnyMode = computed(() => concMode.value !== 'keep' || rpmMode.value !== 'keep')
const concReady = computed(() => concMode.value === 'keep' || concValue.value !== null)
const rpmReady = computed(() => rpmMode.value === 'keep' || rpmMode.value === 'unlimited' || rpmTarget.value !== null)

const diffCount = computed(() =>
  rows.value.filter((m) => {
    const cDiff = concMode.value === 'set' && concValue.value !== null && (m.concurrency ?? 0) !== concValue.value
    const rDiff = rpmTarget.value !== null && (m.rpm_limit ?? 0) !== rpmTarget.value
    return cDiff || rDiff
  }).length
)

const previewHeading = computed(() =>
  hasAnyMode.value ? t('team.batch.limits.previewHeadingDiff', { diff: diffCount.value, total: rows.value.length }) : t('team.batch.limits.previewHeading', { n: rows.value.length })
)

const canSubmit = computed(() => rows.value.length > 0 && hasAnyMode.value && concReady.value && rpmReady.value)
const footerHint = computed(() => {
  if (!hasAnyMode.value) return t('team.batch.limits.footerPick')
  if (!concReady.value || !rpmReady.value) return t('team.batch.limits.footerInvalid')
  return t('team.batch.limits.footerOk')
})

watch(
  () => [props.show, props.members] as const,
  ([open]) => {
    if (!open) return
    rows.value = [...props.members]
    concMode.value = 'keep'
    concInput.value = ''
    rpmMode.value = 'keep'
    rpmInput.value = ''
  }
)

function removeRow(id: number): void {
  rows.value = rows.value.filter((m) => m.id !== id)
  if (rows.value.length === 0) emit('close')
}

function requestClose(): void {
  if (!submitting.value) emit('close')
}

async function submit(): Promise<void> {
  if (submitting.value || !canSubmit.value) return
  submitting.value = true
  try {
    const res = await batchSetMemberLimits({
      member_ids: rows.value.map((m) => m.id),
      ...(concMode.value === 'set' && concValue.value !== null ? { concurrency: concValue.value } : {}),
      ...(rpmTarget.value !== null ? { rpm_limit: rpmTarget.value } : {})
    })
    emit('done', t('team.batch.limits.resultTitle'), res)
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    submitting.value = false
  }
}
</script>
