<template>
  <GxModal :show="show" :title="modalTitle" size="lg" @close="requestClose">
    <div class="space-y-4">
      <p class="text-caption text-fg-muted">
        {{ isSingle ? t('team.batch.move.singleSubtitle') : t('team.batch.move.batchSubtitle') }}
      </p>

      <!-- Single member identity card -->
      <div v-if="isSingle && singleItem" class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-canvas px-4 py-3">
        <div class="flex min-w-0 items-center gap-3">
          <span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-brand-100 font-semibold text-brand-700">
            {{ initialChar(singleItem.display_name || singleItem.email) }}
          </span>
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="truncate font-semibold text-fg">{{ singleItem.display_name || singleItem.email }}</span>
              <GxStatusBadge :status="singleItem.current_role === 'team_admin' ? 'error' : 'default'" :label="t(`role.${singleItem.current_role}`)" />
              <GxStatusBadge :status="singleItem.status === 'active' ? 'active' : 'inactive'" :label="t(`team.memberStatus.${singleItem.status}`)" />
            </div>
            <p class="truncate text-caption text-fg-muted">{{ singleItem.email }}</p>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-4">
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.move.currentBalance') }}</div>
            <div class="font-semibold tabular-nums text-fg">{{ formatMoney(singleItem.balance, 4) }}</div>
          </div>
          <div>
            <div class="gx-kpi-label">{{ t('team.batch.move.activeKeysCount', { n: singleItem.active_keys.length }) }}</div>
            <div v-if="singleItem.active_keys.length > 0" class="mt-0.5 flex flex-wrap gap-1">
              <GxTag v-for="k in singleItem.active_keys" :key="k.id" tone="brand">{{ k.name }} · {{ k.group_name || '-' }}</GxTag>
            </div>
            <span v-else class="text-caption text-fg-muted">{{ t('team.batch.move.noActiveKeys') }}</span>
          </div>
        </div>
      </div>

      <!-- Visual source -> target flow card -->
      <div class="grid grid-cols-1 items-start gap-3 rounded-lg border border-border bg-surface p-4 md:grid-cols-[minmax(0,1fr)_40px_minmax(0,1.35fr)]">
        <div>
          <div class="mb-1.5 text-caption font-medium text-fg-muted">{{ t('team.batch.move.currentOwner') }}</div>
          <div class="rounded-md border border-border bg-canvas px-3 py-2">
            <div class="font-semibold text-fg">{{ sourceTitle }}</div>
            <div class="text-caption text-fg-muted">{{ sourceSubtitle }}</div>
          </div>
        </div>
        <div class="flex items-center justify-center md:pt-7">
          <span class="flex h-7 w-7 items-center justify-center rounded-full border border-brand-200 bg-brand-50 text-brand-600">
            <GxIcon name="right" />
          </span>
        </div>
        <div class="gx-form-item">
          <label for="move-target-team" class="gx-form-label">
            <span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('team.batch.move.targetTeam') }}
          </label>
          <GxSelect
            id="move-target-team"
            :model-value="targetTeamId"
            :options="targetOptions"
            :placeholder="t('team.batch.move.targetPlaceholder')"
            :aria-label="t('team.batch.move.targetTeam')"
            data-test="move-target-team"
            @update:model-value="onTargetChange"
          />
          <div v-if="targetTeamId" class="mt-2 flex flex-wrap items-center gap-1.5">
            <span class="text-caption text-fg-muted">{{ t('team.batch.move.availableGroups') }}</span>
            <GxTag v-for="g in targetGroups" :key="g.id" tone="brand">{{ g.name }}</GxTag>
            <span v-if="!loading && targetGroups.length === 0" class="text-caption text-fg-muted">{{ t('team.batch.move.noGroups') }}</span>
          </div>
        </div>
      </div>

      <!-- Horizontal 3-column role policy -->
      <fieldset class="space-y-2">
        <legend class="gx-form-label">{{ t('team.batch.move.rolePolicy') }}</legend>
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <label
            v-for="opt in roleOptions"
            :key="opt.value"
            :class="['gx-choice-card flex cursor-pointer items-start gap-2 px-3 py-2.5', rolePolicy === opt.value && 'is-selected']"
            :data-test="`move-role-${opt.value}`"
          >
            <input v-model="rolePolicy" type="radio" name="move-role-policy" :value="opt.value" class="gx-radio mt-0.5" />
            <span class="min-w-0">
              <span class="block text-body font-semibold text-fg">{{ opt.title }}</span>
              <span class="block text-caption text-fg-muted">{{ opt.desc }}</span>
            </span>
          </label>
        </div>
      </fieldset>

      <!-- Two-column impact comparison -->
      <div class="grid grid-cols-1 gap-3 rounded-lg border border-border bg-canvas px-4 py-2.5 sm:grid-cols-2">
        <div class="space-y-0.5">
          <div class="flex items-center gap-1.5 text-body font-semibold text-fg">
            <span class="h-2 w-2 rounded-full bg-success-500" aria-hidden="true"></span>
            {{ t('team.batch.move.impactKeepTitle') }}
          </div>
          <p class="text-caption text-fg-muted">{{ t('team.batch.move.impactKeepDesc') }}</p>
        </div>
        <div class="space-y-0.5 border-t border-border pt-2 sm:border-l sm:border-t-0 sm:pl-4 sm:pt-0">
          <div class="flex items-center gap-1.5 text-body font-semibold text-fg">
            <span class="h-2 w-2 rounded-full bg-brand-500" aria-hidden="true"></span>
            {{ t('team.batch.move.impactChangeTitle') }}
          </div>
          <p class="text-caption text-fg-muted">{{ t('team.batch.move.impactChangeDesc') }}</p>
        </div>
      </div>

      <GxAlert v-if="!isSingle && rolePolicy === 'team_admin'" type="warning">
        {{ t('team.batch.move.promoteWarn', { n: rows.length }) }}
      </GxAlert>

      <!-- Precheck status banner -->
      <div v-if="loading" class="space-y-2" data-test="move-loading">
        <GxSkeleton height="38px" />
        <GxSkeleton v-if="!isSingle" height="100px" />
      </div>
      <GxAlert v-else-if="loadError" type="error">
        <span>{{ loadError }}</span>
        <template #action><GxButton size="sm" @click="runPrecheck">{{ t('house.list.retry') }}</GxButton></template>
      </GxAlert>
      <template v-else-if="precheck">
        <GxAlert v-if="precheck.block_count === 0" type="success" data-test="move-precheck-pass">
          <div class="font-semibold">{{ t('team.batch.move.precheckPassTitle', { pass: precheck.pass_count, total: precheck.items.length }) }}</div>
          <div>{{ t('team.batch.move.precheckPassDesc', { team: precheck.target_team.name }) }}</div>
        </GxAlert>
        <GxAlert v-else type="error" data-test="move-precheck-block">
          <div class="font-semibold">{{ t('team.batch.move.precheckBlockTitle', { pass: precheck.pass_count, block: precheck.block_count }) }}</div>
          <div>{{ t('team.batch.move.precheckBlockDesc') }}</div>
          <template v-if="!isSingle && precheck.pass_count > 0" #action>
            <GxButton size="sm" danger data-test="move-drop-blocked" @click="dropBlocked">
              {{ t('team.batch.move.dropBlocked', { n: precheck.block_count }) }}
            </GxButton>
          </template>
        </GxAlert>

        <!-- Batch precheck detail table -->
        <div v-if="!isSingle" class="space-y-2">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-1.5">
              <button
                v-for="tab in filterTabs"
                :key="tab.key"
                type="button"
                :class="['gx-pill px-2.5 py-0.5', filter === tab.key && 'is-active']"
                :data-test="`move-filter-${tab.key}`"
                @click="filter = tab.key"
              >
                {{ tab.label }}
              </button>
            </div>
            <span class="text-caption text-fg-muted">{{ t('team.batch.move.removeHint') }}</span>
          </div>

          <div class="gx-table-frame max-h-56 overflow-auto">
            <table class="gx-table gx-table-compact gx-table-sticky">
              <thead>
                <tr>
                  <th>{{ t('team.batch.move.colMember') }}</th>
                  <th>{{ t('team.batch.move.colRole') }}</th>
                  <th class="text-right">{{ t('team.batch.move.colBalance') }}</th>
                  <th>{{ t('team.batch.move.colResult') }}</th>
                  <th class="w-10"></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in visiblePrecheckItems" :key="item.member_id" :class="!item.ok && 'bg-danger-50'">
                  <td>
                    <div class="font-medium text-fg">{{ item.email || `#${item.member_id}` }}</div>
                    <div class="text-caption text-fg-muted">{{ item.display_name || '-' }} · {{ item.current_team_name }}</div>
                  </td>
                  <td>
                    <span v-if="item.current_role === item.next_role" class="text-fg-muted">{{ t(`role.${item.current_role}`) }}（{{ t('team.batch.move.unchanged') }}）</span>
                    <span v-else>{{ t(`role.${item.current_role}`) }} → <span class="font-medium text-brand-700">{{ t(`role.${item.next_role}`) }}</span></span>
                  </td>
                  <td class="text-right tabular-nums">{{ formatMoney(item.balance, 4) }}</td>
                  <td>
                    <GxStatusBadge v-if="item.ok" status="active" :label="t('team.batch.move.passTag')" />
                    <div v-else class="space-y-1">
                      <div class="flex flex-wrap items-center gap-1">
                        <GxStatusBadge status="error" :label="t('team.batch.move.blockTag')" />
                        <template v-for="mg in item.missing_groups" :key="mg.group_id">
                          <GxTag tone="danger">{{ t('team.batch.move.missingGroupTag', { name: mg.group_name }) }}</GxTag>
                          <GxTag v-for="kn in mg.key_names" :key="kn" tone="warning">{{ t('team.batch.move.affectedKeyTag', { name: kn }) }}</GxTag>
                        </template>
                      </div>
                      <p class="text-caption text-danger-600">{{ blockReason(item.block_code) }}</p>
                    </div>
                  </td>
                  <td class="text-center">
                    <GxButton variant="text" size="sm" :aria-label="t('team.batch.move.removeTip')" :title="t('team.batch.move.removeTip')" @click="removeRow(item.member_id)">
                      <template #icon><GxIcon name="close" /></template>
                    </GxButton>
                  </td>
                </tr>
                <tr v-if="visiblePrecheckItems.length === 0">
                  <td colspan="5" class="py-5 text-center text-fg-muted">{{ t('team.batch.move.emptyFilter') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </template>
    </div>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted">{{ footerHint }}</span>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="primary" :loading="submitting" :disabled="!canSubmit" data-test="move-confirm" @click="submit">
        {{ isSingle ? t('team.batch.move.confirm') : t('team.batch.move.confirmCount', { n: rows.length }) }}
      </GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { batchMoveMembers, moveMember, precheckMoveMembers } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { BatchResult, MemberView, MovePrecheckResult, RolePolicy, TeamListItem } from '@/api/types'
import { GxAlert, GxButton, GxModal, GxSelect, GxSkeleton, GxStatusBadge, GxTag, useToast } from '@/components/base'
import { formatMoney } from '@/components/house'
import { GxIcon } from '@/components/icons'

const props = defineProps<{
  show: boolean
  members: MemberView[]
  teams: TeamListItem[]
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'singleDone', message: string, pending: boolean): void
  (e: 'batchDone', title: string, result: BatchResult): void
}>()

const { t, te } = useI18n()
const toast = useToast()

const rows = ref<MemberView[]>([])
const targetTeamId = ref<number | null>(null)
const rolePolicy = ref<RolePolicy>('keep')
const precheck = ref<MovePrecheckResult | null>(null)
const loading = ref(false)
const loadError = ref('')
const submitting = ref(false)
const filter = ref<'all' | 'pass' | 'block'>('all')

const isSingle = computed(() => rows.value.length === 1)
const singleItem = computed(() => precheck.value?.items.find((it) => it.member_id === rows.value[0]?.id) ?? null)
const targetGroups = computed(() => precheck.value?.target_groups ?? [])

const modalTitle = computed(() =>
  isSingle.value
    ? t('team.batch.move.singleTitle', { name: rows.value[0]?.person.display_name || rows.value[0]?.person.email || '' })
    : t('team.batch.move.batchTitle', { n: rows.value.length })
)

const sourceTeams = computed(() => {
  const seen = new Map<number, { name: string; code: string }>()
  for (const m of rows.value) seen.set(m.team.id, { name: m.team.name, code: m.team.code })
  return Array.from(seen.values())
})
const sourceTitle = computed(() =>
  sourceTeams.value.length === 1 ? sourceTeams.value[0].name : t('team.batch.move.sourceMulti', { n: sourceTeams.value.length })
)
const sourceSubtitle = computed(() =>
  isSingle.value && sourceTeams.value[0]
    ? t('team.batch.move.teamCode', { code: sourceTeams.value[0].code })
    : t('team.batch.move.sourceCount', { n: rows.value.length })
)

const targetOptions = computed(() => {
  const singleSrcId = isSingle.value ? rows.value[0]?.team_id : null
  return props.teams
    .filter((tm) => tm.kind !== 'root')
    .map((tm) => {
      const disabled = tm.status !== 'active' || (singleSrcId !== null && tm.id === singleSrcId)
      const suffix = tm.status !== 'active' ? t('team.batch.move.disabledSuffix') : singleSrcId !== null && tm.id === singleSrcId ? t('team.batch.move.currentSuffix') : `（${tm.code}）`
      return { value: tm.id, label: `${tm.name}${suffix}`, disabled }
    })
})

const roleOptions = computed(() => [
  { value: 'keep' as RolePolicy, title: isSingle.value ? t('team.batch.move.roleKeepSingle') : t('team.batch.move.roleKeepBatch'), desc: t('team.batch.move.roleKeepDesc') },
  { value: 'team_member' as RolePolicy, title: isSingle.value ? t('team.batch.move.roleMemberSingle') : t('team.batch.move.roleMemberBatch'), desc: t('team.batch.move.roleMemberDesc') },
  { value: 'team_admin' as RolePolicy, title: isSingle.value ? t('team.batch.move.roleAdminSingle') : t('team.batch.move.roleAdminBatch'), desc: t('team.batch.move.roleAdminDesc') }
])

const filterTabs = computed(() => [
  { key: 'all' as const, label: t('team.batch.filter.all', { n: precheck.value?.items.length ?? 0 }) },
  { key: 'pass' as const, label: t('team.batch.filter.pass', { n: precheck.value?.pass_count ?? 0 }) },
  { key: 'block' as const, label: t('team.batch.filter.block', { n: precheck.value?.block_count ?? 0 }) }
])

const visiblePrecheckItems = computed(() => {
  const list = precheck.value?.items ?? []
  if (filter.value === 'pass') return list.filter((x) => x.ok)
  if (filter.value === 'block') return list.filter((x) => !x.ok)
  return list
})

const canSubmit = computed(() => !!targetTeamId.value && !loading.value && !!precheck.value && precheck.value.block_count === 0 && precheck.value.pass_count > 0)
const footerHint = computed(() => {
  if (precheck.value && precheck.value.block_count > 0) return t('team.batch.move.footerBlocked')
  return isSingle.value ? t('team.batch.move.footerSingle') : t('team.batch.move.footerBatch')
})

const initialChar = (s: string) => (s.trim().slice(0, 1) || '?').toUpperCase()
const blockReason = (code?: string) => {
  if (!code) return ''
  const key = `team.batch.move.block.${code}`
  if (te(key)) return t(key)
  return code === 'missing_groups' ? t('team.batch.move.missingGroupHint') : t('team.batch.result.code.error')
}

let reqSeq = 0
async function runPrecheck(): Promise<void> {
  if (!props.show || rows.value.length === 0 || !targetTeamId.value) {
    precheck.value = null
    return
  }
  const mine = ++reqSeq
  loading.value = true
  loadError.value = ''
  try {
    const res = await precheckMoveMembers({
      member_ids: rows.value.map((m) => m.id),
      target_team_id: targetTeamId.value,
      role_policy: rolePolicy.value
    })
    if (mine === reqSeq) precheck.value = res
  } catch (e) {
    if (mine === reqSeq) {
      precheck.value = null
      loadError.value = errorMessage(e)
    }
  } finally {
    if (mine === reqSeq) loading.value = false
  }
}

watch(
  () => [props.show, props.members] as const,
  ([open]) => {
    if (!open) {
      reqSeq++
      return
    }
    rows.value = [...props.members]
    rolePolicy.value = 'keep'
    filter.value = 'all'
    precheck.value = null
    const srcId = rows.value.length === 1 ? rows.value[0].team_id : null
    const firstValid = props.teams.find((tm) => tm.kind !== 'root' && tm.status === 'active' && tm.id !== srcId)
    targetTeamId.value = firstValid?.id ?? null
    void runPrecheck()
  }
)

watch(rolePolicy, () => {
  if (props.show && targetTeamId.value && rows.value.length > 0) void runPrecheck()
})

function onTargetChange(val: unknown): void {
  targetTeamId.value = typeof val === 'number' ? val : null
  filter.value = 'all'
  void runPrecheck()
}

function removeRow(id: number): void {
  rows.value = rows.value.filter((m) => m.id !== id)
  if (rows.value.length === 0) {
    emit('close')
    return
  }
  void runPrecheck()
}

function dropBlocked(): void {
  if (!precheck.value) return
  const passIds = new Set(precheck.value.items.filter((x) => x.ok).map((x) => x.member_id))
  const dropped = precheck.value.block_count
  rows.value = rows.value.filter((m) => passIds.has(m.id))
  filter.value = 'all'
  toast.info(t('team.batch.move.droppedToast', { n: dropped }))
  void runPrecheck()
}

function requestClose(): void {
  if (!submitting.value) emit('close')
}

async function submit(): Promise<void> {
  if (submitting.value || !canSubmit.value || !targetTeamId.value) return
  const targetName = precheck.value?.target_team.name ?? ''
  submitting.value = true
  try {
    if (isSingle.value) {
      const m = rows.value[0]
      const res = await moveMember(m.id, { target_team_id: targetTeamId.value, role_policy: rolePolicy.value })
      const pending = res.warning?.reason === 'GATEX_PROJECTION_PENDING'
      const msg = pending
        ? t('team.batch.move.singlePending', { name: m.person.email, team: targetName })
        : t('team.batch.move.singleSuccess', { name: m.person.email, team: targetName })
      emit('singleDone', msg, pending)
    } else {
      const res = await batchMoveMembers({
        member_ids: rows.value.map((m) => m.id),
        target_team_id: targetTeamId.value,
        role_policy: rolePolicy.value
      })
      emit('batchDone', t('team.batch.move.resultTitle', { team: targetName }), res)
    }
  } catch (e) {
    toast.error(errorMessage(e))
    void runPrecheck()
  } finally {
    submitting.value = false
  }
}
</script>
