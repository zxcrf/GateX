import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { createPlan, deletePlan, listPlans, MAX_PLAN_NAME, reorderPlans, updatePlan, type PlanLimits, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { useToast } from '@/components/base'
import { sharePlanNames } from '@/composables/planNames'
import { parseLimit } from './subscriptionHelpers'

export const PLAN_WINDOWS = ['daily', 'weekly', 'monthly'] as const
export type PlanWindow = (typeof PLAN_WINDOWS)[number]
const FIELD: Record<PlanWindow, keyof PlanLimits> = { daily: 'daily_limit', weekly: 'weekly_limit', monthly: 'monthly_limit' }

/** The plan being created (`id` null) or edited: the limits as typed (yuan; empty is no limit). */
export interface PlanForm extends Record<PlanWindow, string> {
  id: number | null
  name: string
}
export type PlanFormErrors = Partial<Record<PlanWindow | 'name' | 'form', string>>

/**
 * 套餐 maintenance, for the 套餐 dialog of 账单 & 充值 and the 套餐管理 tab of 套餐订购: the plans lowest tier first,
 * one plan's form (create or edit), reorder, disable / enable and delete (only a plan never served). Every write
 * reads the plans again (also after a failure: the server may have applied it), and `onChanged` hears the new list.
 */
export function usePlanEditor(onChanged?: (plans: SubscriptionPlan[]) => void) {
  const { t } = useI18n()
  const toast = useToast()

  const plans = ref<SubscriptionPlan[]>([])
  const loading = ref(false)
  const loadError = ref('')
  /** A reorder, disable or delete is being answered. */
  const busy = ref(false)
  const form = ref<PlanForm | null>(null)
  const saving = ref(false)
  const errors = reactive<PlanFormErrors>({})
  const confirm = ref<{ kind: 'disable' | 'delete'; plan: SubscriptionPlan } | null>(null)

  const editing = computed(() => (form.value?.id ? (plans.value.find((p) => p.id === form.value!.id) ?? null) : null))
  const formTitle = computed(() => (editing.value ? t('billing.plans.formEdit', { name: editing.value.name }) : t('billing.plans.formNew')))

  function took(list: SubscriptionPlan[]): void {
    plans.value = [...list].sort((a, b) => a.tier - b.tier)
    sharePlanNames(plans.value)
  }

  async function load(): Promise<void> {
    loading.value = true
    loadError.value = ''
    try {
      took(await listPlans())
    } catch (e) {
      loadError.value = errorMessage(e)
    } finally {
      loading.value = false
    }
  }

  /** Back to the list, nothing being asked, and the plans read again. */
  function restart(): void {
    form.value = null
    confirm.value = null
    void load()
  }

  /** A write is done: the list (with its counts) is read again and the page told. */
  async function changed(): Promise<void> {
    await load()
    if (!loadError.value) onChanged?.(plans.value)
  }

  const shown = (v: number | null): string => (v === null ? '' : String(v))

  function clearErrors(): void {
    for (const k of Object.keys(errors)) delete errors[k as keyof PlanFormErrors]
  }

  function add(): void {
    clearErrors()
    form.value = { id: null, name: '', daily: '', weekly: '', monthly: '' }
  }

  function edit(p: SubscriptionPlan): void {
    clearErrors()
    form.value = { id: p.id, name: p.name, daily: shown(p.daily_limit), weekly: shown(p.weekly_limit), monthly: shown(p.monthly_limit) }
  }

  async function save(): Promise<void> {
    const f = form.value
    if (!f || saving.value) return
    clearErrors()
    const name = f.name.trim()
    if (!name) errors.name = t('billing.plans.nameRequired')
    else if ([...name].length > MAX_PLAN_NAME) errors.name = t('billing.plans.nameTooLong')
    const limits = { daily_limit: null, weekly_limit: null, monthly_limit: null } as PlanLimits
    for (const w of PLAN_WINDOWS) {
      const v = parseLimit(f[w])
      if (v === undefined) errors[w] = t('billing.plans.limitInvalid')
      else limits[FIELD[w]] = v
    }
    if (Object.keys(errors).length) return
    saving.value = true
    try {
      if (f.id === null) {
        const res = await createPlan({ name, ...limits })
        if (res.group_error) toast.warning(t('billing.plans.groupPending', { error: res.group_error }))
        else toast.success(t('billing.plans.created', { name }))
      } else {
        const was = editing.value
        const patch: { name?: string; limits?: PlanLimits } = {}
        if (!was || was.name !== name) patch.name = name
        if (!was || PLAN_WINDOWS.some((w) => was[FIELD[w]] !== limits[FIELD[w]])) patch.limits = limits
        if (!patch.name && !patch.limits) {
          toast.info(t('billing.plans.unchanged'))
          form.value = null
          return
        }
        await updatePlan(f.id, patch)
        toast.success(t('billing.plans.saved', { name }))
      }
      form.value = null
      await changed()
    } catch (e) {
      errors.form = errorMessage(e)
    } finally {
      saving.value = false
    }
  }

  /** Runs one write of the list, then reads it again (also after a failure: the server may have applied it). */
  async function write(run: () => Promise<string>): Promise<void> {
    if (busy.value) return
    busy.value = true
    try {
      toast.success(await run())
    } catch (e) {
      toast.error(errorMessage(e))
    } finally {
      await changed()
      busy.value = false
    }
  }

  function move(i: number, by: -1 | 1): void {
    const ids = plans.value.map((p) => p.id)
    const j = i + by
    if (j < 0 || j >= ids.length) return
    ;[ids[i], ids[j]] = [ids[j], ids[i]]
    void write(async () => {
      await reorderPlans(ids)
      return t('billing.plans.reordered')
    })
  }

  function setDisabled(p: SubscriptionPlan, disabled: boolean): void {
    void write(async () => {
      await updatePlan(p.id, { disabled })
      return t(disabled ? 'billing.plans.disabledDone' : 'billing.plans.enabledDone', { name: p.name })
    })
  }

  /** The confirmation of a disable or a delete was answered yes. */
  function confirmed(): void {
    const c = confirm.value
    confirm.value = null
    if (!c) return
    if (c.kind === 'disable') setDisabled(c.plan, true)
    else
      void write(async () => {
        await deletePlan(c.plan.id)
        return t('billing.plans.deleted', { name: c.plan.name })
      })
  }

  return { plans, loading, loadError, busy, form, saving, errors, confirm, editing, formTitle, load, restart, add, edit, save, move, setDisabled, confirmed }
}
