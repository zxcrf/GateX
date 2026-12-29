<template>
  <GxModal :show="show" :title="modalTitle" size="lg" @close="requestClose">
    <div class="space-y-4">
      <p class="text-caption text-fg-muted">
        {{ isMint ? t('team.batch.balance.mintSubtitle') : t('team.batch.balance.transferSubtitle') }}
      </p>

      <!-- Mint formula strip -->
      <div v-if="isMint" class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-brand-200 bg-brand-50 px-5 py-3.5" data-test="batch-mint-formula">
        <div>
          <div class="gx-kpi-label">{{ t('team.batch.balance.formulaUnit') }}</div>
          <div class="gx-kpi-value tabular-nums text-fg">{{ parsedAmount !== null ? formatMoney(parsedAmount, 4) : '-' }}</div>
        </div>
        <span class="text-emphasis font-semibold text-fg-muted">×</span>
        <div>
          <div class="gx-kpi-label">{{ t('team.batch.balance.formulaCount', { n: skippedRows.length }) }}</div>
          <div class="gx-kpi-value tabular-nums text-fg">{{ t('team.batch.balance.peopleCount', { n: activeRows.length }) }}</div>
        </div>
        <span class="text-emphasis font-semibold text-fg-muted">=</span>
        <div class="text-right">
          <div class="gx-kpi-label">{{ t('team.batch.balance.formulaTotal') }}</div>
          <div class="gx-kpi-value gx-kpi-value-lg tabular-nums text-brand-600" data-test="batch-balance-total">
            {{ parsedAmount !== null && activeRows.length > 0 ? formatMoney(totalAmount, 4) : '-' }}
          </div>
        </div>
      </div>

      <!-- Transfer balance meter -->
      <div v-else class="space-y-3 rounded-lg border border-border bg-canvas px-4 py-3.5" data-test="batch-transfer-meter">
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.balance.ownAvailable') }}</div>
            <div v-if="ownError" class="text-body text-danger-600">{{ ownError }}</div>
            <div v-else-if="own === null" class="text-body text-fg-muted">…</div>
            <div v-else class="gx-kpi-value tabular-nums text-fg">{{ formatMoney(own, 4) }}</div>
          </div>
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.balance.expectedOut') }}</div>
            <div :class="['gx-kpi-value tabular-nums', insufficient ? 'text-danger-600' : 'text-brand-600']">
              {{ parsedAmount !== null && activeRows.length > 0 ? formatMoney(totalAmount, 4) : '-' }}
            </div>
          </div>
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.balance.remainAfter') }}</div>
            <div :class="['gx-kpi-value tabular-nums', insufficient ? 'text-danger-600' : 'text-fg']">
              {{ own === null ? '-' : formatMoney(remainingAmount, 4) }}
            </div>
          </div>
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.balance.activeCountLabel') }}</div>
            <div class="gx-kpi-value tabular-nums text-fg">{{ activeRows.length }} / {{ rows.length }}</div>
          </div>
        </div>
        <div class="gx-meter-track">
          <div :class="['gx-meter-fill', insufficient && 'gx-meter-fill-over']" :style="{ width: `${meterPercent}%` }"></div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
          <span>{{ t('team.batch.balance.meterTitle') }}</span>
          <GxTag v-if="insufficient" tone="danger">{{ t('team.batch.balance.meterOverflow', { amount: formatMoney(overflowAmount, 4) }) }}</GxTag>
          <span v-else-if="own !== null && parsedAmount !== null && activeRows.length > 0" class="tabular-nums">
            {{ t('team.batch.balance.meterCaption', { pct: Math.round(meterPercent), remain: formatMoney(remainingAmount, 4) }) }}
          </span>
          <span v-else>{{ t('team.batch.balance.meterEmpty') }}</span>
        </div>
      </div>

      <!-- Amount & Notes inputs -->
      <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <div class="gx-form-item space-y-1.5">
          <label for="batch-balance-amount" class="gx-form-label">
            <span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ isMint ? t('team.batch.balance.mintAmountLabel') : t('team.batch.balance.transferAmountLabel') }}
          </label>
          <GxInput
            id="batch-balance-amount"
            v-model="amount"
            type="text"
            inputmode="decimal"
            :placeholder="t('team.batch.balance.amountPlaceholder')"
            :error="amountError"
            autocomplete="off"
            data-test="batch-balance-amount"
          >
            <template #prefix><span class="font-medium text-fg-muted">¥</span></template>
          </GxInput>
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-caption text-fg-muted">{{ t('team.batch.balance.quickAmount') }}</span>
            <button
              v-for="preset in AMOUNT_PRESETS"
              :key="preset"
              type="button"
              :class="['gx-pill px-2 py-0.5', amount.trim() === String(preset) && 'is-active']"
              :data-test="`batch-amt-${preset}`"
              @click="pickAmount(preset)"
            >
              ¥{{ preset }}
            </button>
          </div>
        </div>

        <div class="gx-form-item space-y-1.5">
          <label for="batch-balance-notes" class="gx-form-label">
            <span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('team.batch.balance.notesLabel') }}
          </label>
          <GxInput
            id="batch-balance-notes"
            v-model="notes"
            type="text"
            maxlength="500"
            :placeholder="t('team.batch.balance.notesPlaceholder')"
            :error="notesError"
            autocomplete="off"
            data-test="batch-balance-notes"
          />
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-caption text-fg-muted">{{ t('team.batch.balance.quickNotes') }}</span>
            <button
              v-for="preset in notePresets"
              :key="preset"
              type="button"
              :class="['gx-pill px-2 py-0.5', notes.trim() === preset && 'is-active']"
              @click="pickNote(preset)"
            >
              {{ preset }}
            </button>
          </div>
        </div>
      </div>

      <!-- Validation alerts -->
      <GxAlert v-if="activeRows.length === 0" type="error" data-test="batch-balance-no-active">
        {{ t('team.batch.balance.noActiveAlert') }}
      </GxAlert>
      <GxAlert v-else-if="insufficient" type="error" data-test="batch-balance-insufficient">
        <div class="font-semibold">{{ t('team.batch.balance.insufficientTitle') }}</div>
        <div>{{ t('team.batch.balance.insufficientDesc') }}</div>
      </GxAlert>
      <GxAlert v-if="skippedRows.length > 0 && activeRows.length > 0" type="warning" data-test="batch-balance-skipped-warn">
        <span>{{ t('team.batch.balance.skippedWarn', { n: skippedRows.length }) }}</span>
        <template #action>
          <GxButton size="sm" @click="dropSkipped">{{ t('team.batch.balance.dropSkipped', { n: skippedRows.length }) }}</GxButton>
        </template>
      </GxAlert>

      <!-- Preview table -->
      <div class="space-y-2">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div v-if="skippedRows.length > 0" class="flex flex-wrap items-center gap-1.5">
            <button
              v-for="tab in filterTabs"
              :key="tab.key"
              type="button"
              :class="['gx-pill px-2.5 py-0.5', filter === tab.key && 'is-active']"
              @click="filter = tab.key"
            >
              {{ tab.label }}
            </button>
          </div>
          <span v-else class="gx-form-label">{{ t('team.batch.balance.previewHeading', { n: rows.length }) }}</span>
          <span class="text-caption text-fg-muted">{{ t('team.batch.move.removeHint') }}</span>
        </div>

        <div>
          <div class="gx-table-frame max-h-56 overflow-auto rounded-b-none">
            <table class="gx-table gx-table-compact gx-table-sticky">
              <thead>
                <tr>
                  <th>{{ t('team.batch.move.colMember') }}</th>
                  <th>{{ t('team.batch.status.colStatus') }}</th>
                  <th class="text-right">{{ t('team.batch.balance.colCurrent') }}</th>
                  <th class="text-right">{{ t('team.batch.balance.colAfter') }}</th>
                  <th>{{ t('team.batch.balance.colDelta') }}</th>
                  <th class="w-10"></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="m in visibleRows" :key="m.id" :class="m.status !== 'active' && 'bg-canvas text-fg-muted'">
                  <td>
                    <div class="font-medium text-fg">{{ m.person.email }}</div>
                    <div v-if="m.person.display_name" class="text-caption text-fg-muted">{{ m.person.display_name }}</div>
                  </td>
                  <td>
                    <GxStatusBadge :status="m.status === 'active' ? 'active' : 'inactive'" :label="t(`team.memberStatus.${m.status}`)" />
                  </td>
                  <td class="text-right tabular-nums">{{ formatMoney(m.balance, 4) }}</td>
                  <td class="text-right tabular-nums">
                    <span v-if="m.status === 'active' && parsedAmount !== null" class="font-semibold text-brand-700">{{ formatMoney(round8(m.balance + parsedAmount), 4) }}</span>
                    <span v-else class="text-fg-muted">-</span>
                  </td>
                  <td>
                    <GxTag v-if="m.status !== 'active'" tone="warning">{{ t('team.batch.balance.disabledSkipTag') }}</GxTag>
                    <GxTag v-else-if="parsedAmount !== null" tone="success">+{{ formatMoney(parsedAmount, 4) }}</GxTag>
                    <span v-else class="text-caption text-fg-muted">{{ t('team.batch.balance.pendingAmount') }}</span>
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
          <div class="flex items-center justify-between rounded-b-lg border border-t-0 border-border bg-canvas px-3 py-1.5 text-caption text-fg-muted">
            <span>
              {{ t('team.batch.balance.footSummary', { active: activeRows.length }) }}{{ skippedRows.length > 0 ? t('team.batch.balance.footSkipped', { skip: skippedRows.length }) : '' }}
            </span>
            <span :class="['font-semibold tabular-nums', insufficient ? 'text-danger-600' : 'text-brand-700']">
              {{ parsedAmount !== null && activeRows.length > 0 ? t('team.batch.balance.footTotal', { amount: formatMoney(totalAmount, 4) }) : t('team.batch.balance.footTotalEmpty') }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted">{{ footerHint }}</span>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" :disabled="!canSubmit" data-test="batch-balance-confirm" @click="submit">
        {{ confirmLabel }}
      </GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { batchMintMembers, batchTransferMembers, ownBalance } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { BatchResult, MemberView } from '@/api/types'
import { GxAlert, GxButton, GxInput, GxModal, GxStatusBadge, GxTag, useToast } from '@/components/base'
import { formatMoney } from '@/components/house'
import { GxIcon } from '@/components/icons'

const AMOUNT_PRESETS = [100, 300, 500, 1000]
const AMOUNT_RE = /^\d+(\.\d{1,8})?$/
const round8 = (n: number): number => Math.round(n * 1e8) / 1e8
const newKey = (): string => (typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `b-${Date.now()}-${Math.random().toString(36).slice(2)}`)

const props = defineProps<{
  show: boolean
  mode: 'mint' | 'transfer'
  members: MemberView[]
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'done', title: string, result: BatchResult): void
}>()

const { t } = useI18n()
const toast = useToast()

const rows = ref<MemberView[]>([])
const amount = ref('')
const notes = ref('')
const amountTouched = ref(false)
const notesTouched = ref(false)
const own = ref<number | null>(null)
const ownError = ref('')
const filter = ref<'all' | 'active' | 'skip'>('all')
const submitting = ref(false)

let idemKey = newKey()
let lastSig = ''

const isMint = computed(() => props.mode === 'mint')
const notePresets = computed(() => [
  t('team.batch.balance.notePresets.quarterly'),
  t('team.batch.balance.notePresets.onboarding'),
  t('team.batch.balance.notePresets.project')
])

const activeRows = computed(() => rows.value.filter((m) => m.status === 'active'))
const skippedRows = computed(() => rows.value.filter((m) => m.status !== 'active'))

const parsedAmount = computed<number | null>(() => {
  const s = amount.value.trim()
  if (!s || !AMOUNT_RE.test(s)) return null
  const n = Number(s)
  return Number.isFinite(n) && n > 0 && n <= 1e9 ? n : null
})

const amountError = computed(() => {
  const s = amount.value.trim()
  if (!s) return amountTouched.value ? t('team.batch.balance.amountRequired') : ''
  if (!AMOUNT_RE.test(s)) return t('team.batch.balance.amountInvalid')
  const n = Number(s)
  if (!(n > 0)) return t('team.batch.balance.amountRequired')
  if (n > 1e9) return t('team.batch.balance.amountMax')
  return ''
})

const notesError = computed(() => (notesTouched.value && !notes.value.trim() ? t('team.batch.balance.notesRequired') : ''))

const totalAmount = computed(() => (parsedAmount.value !== null ? round8(parsedAmount.value * activeRows.value.length) : 0))
const remainingAmount = computed(() => (own.value === null ? 0 : round8(own.value - totalAmount.value)))
const insufficient = computed(() => !isMint.value && own.value !== null && parsedAmount.value !== null && activeRows.value.length > 0 && totalAmount.value > own.value)
const overflowAmount = computed(() => (own.value === null ? 0 : round8(totalAmount.value - own.value)))
const meterPercent = computed(() => {
  if (insufficient.value) return 100
  if (own.value === null || own.value <= 0 || parsedAmount.value === null || activeRows.value.length === 0) return 0
  return Math.min(100, (totalAmount.value / own.value) * 100)
})

const modalTitle = computed(() =>
  isMint.value ? t('team.batch.balance.mintTitle', { n: rows.value.length }) : t('team.batch.balance.transferTitle', { n: rows.value.length })
)

const filterTabs = computed(() => [
  { key: 'all' as const, label: t('team.batch.filter.all', { n: rows.value.length }) },
  { key: 'active' as const, label: t('team.batch.filter.active', { n: activeRows.value.length }) },
  { key: 'skip' as const, label: t('team.batch.filter.skip', { n: skippedRows.value.length }) }
])
const visibleRows = computed(() => {
  if (filter.value === 'active') return activeRows.value
  if (filter.value === 'skip') return skippedRows.value
  return rows.value
})

const canSubmit = computed(() =>
  activeRows.value.length > 0 &&
  parsedAmount.value !== null &&
  !!notes.value.trim() &&
  !insufficient.value &&
  (isMint.value || own.value !== null)
)

const confirmLabel = computed(() => {
  if (parsedAmount.value !== null && activeRows.value.length > 0) {
    return isMint.value
      ? t('team.batch.balance.confirmMintTotal', { amount: formatMoney(totalAmount.value, 4) })
      : t('team.batch.balance.confirmTransferTotal', { amount: formatMoney(totalAmount.value, 4) })
  }
  return isMint.value ? t('team.batch.balance.confirmMint') : t('team.batch.balance.confirmTransfer')
})

const footerHint = computed(() => {
  if (insufficient.value) return t('team.batch.balance.footerInsufficient')
  if (parsedAmount.value === null || !notes.value.trim()) return t('team.batch.balance.footerFill')
  return t('team.batch.balance.footerSafe')
})

watch(
  () => [props.show, props.mode, props.members] as const,
  async ([open]) => {
    if (!open) return
    rows.value = [...props.members]
    amount.value = ''
    notes.value = ''
    amountTouched.value = false
    notesTouched.value = false
    filter.value = 'all'
    own.value = null
    ownError.value = ''
    idemKey = newKey()
    lastSig = ''
    if (!isMint.value) {
      try {
        own.value = await ownBalance()
      } catch (e) {
        ownError.value = errorMessage(e)
      }
    }
  }
)

function pickAmount(val: number): void {
  amount.value = String(val)
  amountTouched.value = true
}
function pickNote(val: string): void {
  notes.value = val
  notesTouched.value = true
}
function removeRow(id: number): void {
  rows.value = rows.value.filter((m) => m.id !== id)
  if (rows.value.length === 0) emit('close')
}
function dropSkipped(): void {
  const count = skippedRows.value.length
  rows.value = rows.value.filter((m) => m.status === 'active')
  filter.value = 'all'
  toast.info(t('team.batch.balance.droppedSkippedToast', { n: count }))
}
function requestClose(): void {
  if (!submitting.value) emit('close')
}

async function submit(): Promise<void> {
  amountTouched.value = true
  notesTouched.value = true
  if (submitting.value || !canSubmit.value || parsedAmount.value === null) return
  const payload = {
    member_ids: rows.value.map((m) => m.id),
    amount: parsedAmount.value,
    notes: notes.value.trim()
  }
  const sig = JSON.stringify([props.mode, payload])
  if (lastSig && lastSig !== sig) idemKey = newKey()
  lastSig = sig
  submitting.value = true
  try {
    const res = isMint.value
      ? await batchMintMembers(payload, idemKey)
      : await batchTransferMembers(payload, idemKey)
    emit('done', isMint.value ? t('team.batch.balance.mintResultTitle') : t('team.batch.balance.transferResultTitle'), res)
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    submitting.value = false
  }
}
</script>
