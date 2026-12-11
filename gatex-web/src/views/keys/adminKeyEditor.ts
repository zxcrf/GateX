import { reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { adminDeleteMemberKey, type AdminCreatedKey } from '@/api/teamKeys'
import { useToast } from '@/components/base'
import { decodeEntities, type KeyValueItem } from '@/components/house'
import type { EditingKey, KeyGroup } from './keyPayload'
import { memberKeyGroups } from './memberKeyGroups'

/** A member's key as the administrator lists it (TeamKey, or the per-member listing's MemberKey). */
export interface AdminKeyRow {
  id: number
  name: string
  group_id: number | null
  group_name?: string
  quota: number
  expires_at: string | null
  ip_whitelist?: string[] | null
  ip_blacklist?: string[] | null
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
}

/** The form's view of a listed key (fields the per-member listing may leave out read as empty). */
export function editingFromRow(k: AdminKeyRow): EditingKey {
  return {
    id: k.id,
    name: k.name,
    group_id: k.group_id,
    group_name: k.group_name,
    quota: k.quota,
    expires_at: k.expires_at,
    ip_whitelist: k.ip_whitelist ?? [],
    ip_blacklist: k.ip_blacklist ?? [],
    rate_limit_5h: k.rate_limit_5h ?? 0,
    rate_limit_1d: k.rate_limit_1d ?? 0,
    rate_limit_7d: k.rate_limit_7d ?? 0
  }
}

/**
 * The platform administrator's writes to members' keys, shared by 团队管理 → 成员 → 密钥 and API 密钥 → 团队:
 * the key form (create for a member, edit a member's key), the one-time display of a generated value, and the
 * delete confirmation. `changed` runs after every applied write (the caller reloads its list).
 */
export function useAdminKeyEditor(changed: () => unknown) {
  const { t } = useI18n()
  const toast = useToast()

  const form = reactive<{ open: boolean; editing: EditingKey | null; memberId: number | null; groups: KeyGroup[] }>({
    open: false,
    editing: null,
    memberId: null,
    groups: []
  })
  /** The generated value of a key just created; it lives only here until the administrator confirms. */
  const secret = ref<{ value: string; items: KeyValueItem[] } | null>(null)
  const removing = ref<{ id: number; name: string; member: string } | null>(null)
  const busy = ref(false)

  async function withGroups(teamId: number): Promise<boolean> {
    busy.value = true
    try {
      form.groups = await memberKeyGroups(teamId)
      return true
    } catch (e) {
      toast.error(t('keys.groupsFailed', { message: errorMessage(e) }))
      return false
    } finally {
      busy.value = false
    }
  }

  async function openCreate(memberId: number, teamId: number): Promise<void> {
    if (busy.value || !(await withGroups(teamId))) return
    form.editing = null
    form.memberId = memberId
    form.open = true
  }

  async function openEdit(row: AdminKeyRow, teamId: number): Promise<void> {
    if (busy.value || !(await withGroups(teamId))) return
    form.editing = editingFromRow(row)
    form.memberId = null
    form.open = true
  }

  function onSaved(key: AdminCreatedKey, created: boolean): void {
    form.open = false
    if (created && key.key) {
      secret.value = {
        value: key.key,
        items: [
          { key: 'member', label: t('usage.col.member'), value: key.member_display_name || key.member_email },
          { key: 'name', label: t('keys.col.name'), value: decodeEntities(key.name) }
        ]
      }
    } else if (created) {
      toast.success(t('adminKeys.createdCarried'))
    }
    void changed()
  }

  function askDelete(row: AdminKeyRow, member: string): void {
    removing.value = { id: row.id, name: decodeEntities(row.name), member }
  }

  async function confirmDelete(): Promise<void> {
    const r = removing.value
    removing.value = null
    if (!r) return
    try {
      await adminDeleteMemberKey(r.id)
      toast.success(t('keys.toast.deleted'))
    } catch (e) {
      toast.error(errorMessage(e, t('keys.toast.actionFailed')))
    }
    await changed()
  }

  return { form, secret, removing, busy, openCreate, openEdit, onSaved, askDelete, confirmDelete }
}
