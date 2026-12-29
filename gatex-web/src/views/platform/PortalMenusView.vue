<template>
  <Page fill>
    <section class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-2" data-test="portal-filters">
        <GxInput id="portal-filter" v-model="filterText" :placeholder="t('portalMenus.filterPlaceholder')" data-test="portal-filter" class="w-full sm:w-72">
          <template #prefix><GxIcon name="magnifier" /></template>
        </GxInput>
        <GxSelect id="portal-filter-app" v-model="filterApp" :options="appFilterOptions" :searchable="false" :aria-label="t('portalMenus.appFilter')" data-test="portal-filter-app" />
        <GxSelect id="portal-filter-role" v-model="filterRole" :options="roleFilterOptions" :searchable="false" :aria-label="t('portalMenus.roleFilter')" data-test="portal-filter-role" />
        <GxSelect id="portal-filter-status" v-model="filterEnabled" :options="enabledFilterOptions" :searchable="false" :aria-label="t('portalMenus.statusFilter')" data-test="portal-filter-status" />
      </div>
      <div class="flex shrink-0 items-center gap-2">
        <GxButton data-test="portal-create-group" @click="openCreate('group')">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('portalMenus.createGroup') }}
        </GxButton>
        <GxButton variant="primary" data-test="portal-create-page" @click="openCreate('page')">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('portalMenus.createPage') }}
        </GxButton>
      </div>
    </section>

    <GxAlert v-if="rows.length > 0 && loadError" type="error" data-test="portal-load-error">
      {{ loadError }}
      <template #action><GxButton size="sm" data-test="portal-retry" @click="load">{{ t('common.retry') }}</GxButton></template>
    </GxAlert>

    <div class="min-h-0 flex-1 overflow-hidden rounded-lg border border-border bg-surface" :class="loading && rows.length > 0 && 'opacity-60'" data-test="portal-menu-table">
      <RowActionsProvider>
      <TreeTable :columns="columns" :rows="filteredRows" :loading="loading">
        <template #cell-name="{ row }">
          <div class="flex min-w-0 items-center gap-2">
            <GxIcon v-if="row.app" :name="iconOf(row)" class="shrink-0 text-secondary" />
            <span class="truncate font-medium text-heading">{{ nameOf(row) }}</span>
          </div>
        </template>
        <template #cell-key="{ row }">
          <code class="truncate font-mono text-caption text-fg-muted">{{ row.key }}</code>
        </template>
        <template #cell-description="{ row }">
          <span class="block max-w-[200px] truncate text-fg-muted" :title="row.description || undefined">{{ row.description || '—' }}</span>
        </template>
        <template #cell-app="{ row }">
          <GxTag v-if="row.app" tone="neutral">{{ row.app === 'gatex' ? 'GateX' : 'AIStack' }}</GxTag>
          <span v-else class="text-fg-muted">{{ t('portalMenus.group') }}</span>
        </template>
        <template #cell-path="{ row }"><code class="text-caption text-fg-muted">{{ row.path ?? '—' }}</code></template>
        <template #cell-roles="{ row }">
          <div v-if="row.roles.length" class="flex items-center gap-1 whitespace-nowrap">
            <GxTag v-for="role in row.roles" :key="role" tone="neutral">{{ t(`role.${role}`) }}</GxTag>
          </div>
          <span v-else class="text-fg-muted">{{ t('portalMenus.noRoles') }}</span>
        </template>
        <template #cell-sort_order="{ row }"><span class="tabular-nums">{{ row.sort_order }}</span></template>
        <template #cell-enabled="{ row }">
          <GxToggle
            :model-value="row.enabled"
            :disabled="busy.has(row.id)"
            :aria-label="t(row.enabled ? 'portalMenus.disable' : 'portalMenus.enable')"
            :data-test="`portal-enabled-${row.id}`"
            @update:model-value="toggleEnabled(row, $event)"
          />
        </template>
        <template #cell-actions="{ row }">
          <RowActions
            :inline="{ key: 'edit', label: t('portalMenus.edit'), icon: 'pencil' }"
            :items="menuItems(row as AdminPortalMenu)"
            single-inline
            :handler="(k) => onAction(k, row as AdminPortalMenu)"
          />
        </template>
        <template #empty>
          <TableEmpty
            :error="rows.length === 0 ? loadError : ''"
            :filtered="hasFilters"
            :title="t('portalMenus.empty')"
            @retry="load"
            @reset="resetFilters"
          />
        </template>
      </TreeTable>
      </RowActionsProvider>
    </div>

    <GxDrawer :show="drawerOpen" :title="drawerTitle" size="lg" @close="closeDrawer">
      <form id="portal-menu-form" novalidate @submit.prevent="submit">
        <div :data-test="formKind === 'group' ? 'portal-group-form' : 'portal-page-form'" class="space-y-5">
          <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
            <div v-if="formKind === 'page'">
              <label for="portal-parent" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('portalMenus.parent') }}</label>
              <GxSelect id="portal-parent" v-model="form.parent_id" :options="groupOptions" :searchable="false" :aria-label="t('portalMenus.parent')" />
              <p v-if="errors.parent_id" class="gx-form-error">{{ errors.parent_id }}</p>
            </div>
            <GxInput id="portal-key" v-model="form.key" :label="t('portalMenus.key')" :error="errors.key" required autocomplete="off" />
            <GxInput id="portal-label-zh" v-model="form.labelZh" :label="t('portalMenus.labelZh')" :error="errors.labelZh" required autocomplete="off" />
            <GxInput id="portal-label-en" v-model="form.labelEn" :label="t('portalMenus.labelEn')" autocomplete="off" />
            <div>
              <label for="portal-icon" class="gx-form-label">{{ t('portalMenus.icon') }}</label>
              <GxSelect id="portal-icon" v-model="form.icon" :options="iconOptions" :aria-label="t('portalMenus.icon')" data-test="portal-icon">
                <template #selected="{ option }">
                  <span class="inline-flex min-w-0 items-center gap-2"><GxIcon :name="iconName(String(option?.value ?? ''))" class="shrink-0" /><span class="truncate">{{ option?.label }}</span></span>
                </template>
                <template #option="{ option }">
                  <span class="inline-flex items-center gap-2"><GxIcon :name="iconName(String(option?.value ?? ''))" /><span>{{ option?.label }}</span></span>
                </template>
              </GxSelect>
            </div>
            <GxInput id="portal-sort-order" v-model="form.sortOrder" type="number" step="1" :label="t('portalMenus.sort')" :error="errors.sortOrder" required />
          </div>

          <GxTextArea id="portal-description" v-model="form.description" :label="t('portalMenus.descLabel')" :hint="t('portalMenus.descHint')" :rows="2" data-test="portal-description" />

          <template v-if="formKind === 'page'">
            <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <div>
                <label for="portal-app" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('portalMenus.app') }}</label>
                <GxSelect id="portal-app" v-model="form.app" :options="appOptions" :searchable="false" :aria-label="t('portalMenus.app')" :error="!!errors.app" />
                <p v-if="errors.app" class="gx-form-error" data-test="portal-app-error">{{ errors.app }}</p>
              </div>
              <GxInput id="portal-path" v-model="form.path" :label="t('portalMenus.path')" :error="errors.path" placeholder="/platform/example" required autocomplete="off" />
            </div>
          </template>

          <section class="rounded-lg border border-border bg-canvas p-3">
            <h4 class="mb-3 text-label font-medium text-heading">{{ t('portalMenus.roles') }}</h4>
            <div class="space-y-2">
              <div v-for="role in ROLE_ORDER" :key="role" class="rounded-md bg-surface px-3 py-2">
                <div class="flex items-center justify-between gap-3">
                  <span class="text-body text-fg">{{ t(`role.${role}`) }}</span>
                  <GxToggle
                    :model-value="form.roles.includes(role)"
                    :aria-label="t(`role.${role}`)"
                    :data-test="`portal-role-${role}`"
                    @update:model-value="setRole(role, $event)"
                  />
                </div>
                <GxInput
                  v-if="formKind === 'page' && form.roles.includes(role)"
                  :id="`portal-path-for-${role}`"
                  v-model="form.pathFor[role]"
                  class="mt-3"
                  :label="t('portalMenus.pathForRole', { role: t(`role.${role}`) })"
                  :error="errors[`pathFor.${role}`]"
                  :placeholder="form.path || t('portalMenus.pathForPlaceholder')"
                  autocomplete="off"
                />
              </div>
            </div>
          </section>

          <div v-if="formKind === 'page'" class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
            <GxInput id="portal-active-for" v-model="form.activeFor" :label="t('portalMenus.activeFor')" :hint="t('portalMenus.activeForHint')" autocomplete="off" />
            <GxInput id="portal-capability" v-model="form.capability" :label="t('portalMenus.capability')" :hint="t('portalMenus.capabilityHint')" autocomplete="off" />
          </div>

          <div class="flex items-center justify-between rounded-lg border border-border px-3 py-2.5">
            <div>
              <p class="text-label font-medium text-heading">{{ t('portalMenus.enabledField') }}</p>
              <p class="text-caption text-fg-muted">{{ t('portalMenus.enabledHint') }}</p>
            </div>
            <GxToggle v-model="form.enabled" :aria-label="t('portalMenus.enabledField')" data-test="portal-form-enabled" />
          </div>
          <p v-if="errors.form" class="gx-form-error" role="alert" data-test="portal-form-error">{{ errors.form }}</p>
        </div>
      </form>
      <template #footer>
        <GxButton data-test="portal-cancel" :disabled="submitting" @click="closeDrawer">{{ t('common.cancel') }}</GxButton>
        <GxButton type="submit" form="portal-menu-form" variant="primary" :loading="submitting" data-test="portal-save">{{ t('common.save') }}</GxButton>
      </template>
    </GxDrawer>
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  createAdminPortalMenu,
  deleteAdminPortalMenu,
  listAdminPortalMenus,
  updateAdminPortalMenu,
  type AdminPortalMenu,
  type AdminPortalMenuInput,
  type PortalMenuApp,
  type PortalMenuPathFor
} from '@/api/portalMenu'
import { errorMessage } from '@/api/errors'
import type { Role } from '@/api/types'
import { GxAlert, GxButton, GxDrawer, GxInput, GxSelect, GxTag, GxTextArea, GxToggle, useToast, type Column } from '@/components/base'
import { Page, RowActions, RowActionsProvider, TableEmpty, TreeTable, type RowMenuItem } from '@/components/house'
import { GxIcon, gxIconNames, type GxIconName } from '@/components/icons'
import { usePortalMenuStore } from '@/portal/menuStore'

const { t } = useI18n()
const toast = useToast()
const portalMenu = usePortalMenuStore()
const ROLE_ORDER: Role[] = ['platform_admin', 'team_admin', 'team_member']
const rows = ref<AdminPortalMenu[]>([])
const filterText = ref('')
const filterApp = ref('')
const filterRole = ref('')
const filterEnabled = ref('')
const loading = ref(false)
const loadError = ref('')
const busy = reactive(new Set<number>())
const drawerOpen = ref(false)
const formKind = ref<'group' | 'page'>('group')
const editing = ref<AdminPortalMenu | null>(null)
const submitting = ref(false)
const errors = reactive<Record<string, string>>({})
const form = reactive({
  parent_id: null as number | null,
  key: '',
  labelZh: '',
  labelEn: '',
  description: '',
  icon: 'grid',
  app: '' as PortalMenuApp,
  path: '',
  roles: ['platform_admin'] as Role[],
  pathFor: {} as Record<Role, string | undefined>,
  activeFor: '',
  capability: '',
  sortOrder: '0',
  enabled: true
})

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('portalMenus.name'), class: 'min-w-[200px]' },
  { key: 'key', label: t('portalMenus.key'), class: 'min-w-[120px]' },
  { key: 'app', label: t('portalMenus.app') },
  { key: 'path', label: t('portalMenus.path'), class: 'min-w-[220px]' },
  { key: 'roles', label: t('portalMenus.roles'), class: 'min-w-[220px]' },
  { key: 'sort_order', label: t('portalMenus.sort') },
  { key: 'enabled', label: t('portalMenus.status'), class: 'min-w-[80px]' },
  { key: 'description', label: t('portalMenus.descLabel'), class: 'min-w-[200px]' },
  { key: 'actions', label: t('common.actions'), width: 80 }
])
const appOptions = computed(() => [{ value: 'gatex', label: 'GateX' }, { value: 'aistack', label: 'AIStack' }])
const appFilterOptions = computed(() => [{ value: '', label: t('portalMenus.allApp') }, ...appOptions.value])
const roleFilterOptions = computed(() => [
  { value: '', label: t('portalMenus.allRole') },
  ...ROLE_ORDER.map((role) => ({ value: role, label: t(`role.${role}`) }))
])
const enabledFilterOptions = computed(() => [
  { value: '', label: t('portalMenus.allStatus') },
  { value: 'true', label: t('portalMenus.enabled') },
  { value: 'false', label: t('portalMenus.disabled') }
])
const iconOptions = computed(() => gxIconNames.map((name) => ({ value: name, label: name })))
const groupOptions = computed(() => rows.value.map((row) => ({ value: row.id, label: nameOf(row) })))
const drawerTitle = computed(() => t(editing.value ? `portalMenus.edit${formKind.value === 'group' ? 'Group' : 'Page'}` : `portalMenus.create${formKind.value === 'group' ? 'Group' : 'Page'}`))

const hasFilters = computed(() => !!filterText.value.trim() || filterApp.value !== '' || filterRole.value !== '' || filterEnabled.value !== '')

function resetFilters(): void {
  filterText.value = ''
  filterApp.value = ''
  filterRole.value = ''
  filterEnabled.value = ''
}

/** Client-side tree filter: a group shows when it matches, or when one of its descendants does. */
const filteredRows = computed<AdminPortalMenu[]>(() => {
  const q = filterText.value.trim().toLowerCase()
  const app = filterApp.value
  const role = filterRole.value
  const enabled = filterEnabled.value
  // Text search may show a matching group with all its children; app/role/status must prune
  // children too, otherwise a matching group drags along pages the filter should hide.
  const pruneChildren = app !== '' || role !== '' || enabled !== ''
  const walk = (list: AdminPortalMenu[]): AdminPortalMenu[] => {
    const out: AdminPortalMenu[] = []
    for (const item of list) {
      const children = item.children?.length ? walk(item.children) : []
      const haystack = [item.key, item.labels['zh-CN'], item.labels.en, item.description, item.path ?? '', item.app].filter(Boolean).join(' ').toLowerCase()
      const self = (!q || haystack.includes(q)) && (!app || item.app === app) && (!role || item.roles.includes(role as Role)) && (!enabled || String(item.enabled) === enabled)
      const hasLeaf = self && !(item.children?.length)
      const kept = pruneChildren ? children.length > 0 || hasLeaf : self || children.length
      if (kept) out.push({ ...item, children: pruneChildren ? children : self ? (item.children ?? []) : children })
    }
    return out
  }
  return walk(rows.value)
})

function iconName(name: string): GxIconName {
  return name as GxIconName
}
function iconOf(row: AdminPortalMenu): GxIconName {
  return iconName(row.icon)
}
function nameOf(row: AdminPortalMenu): string {
  return row.labels['zh-CN'] ?? row.key
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    rows.value = await listAdminPortalMenus()
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}
async function refresh(): Promise<void> {
  await Promise.all([load(), portalMenu.load()])
}

function clearErrors(): void {
  for (const key of Object.keys(errors)) delete errors[key]
}
function openCreate(kind: 'group' | 'page', parentId?: number | null): void {
  clearErrors()
  formKind.value = kind
  editing.value = null
  Object.assign(form, {
    parent_id: kind === 'page' ? (parentId ?? rows.value[0]?.id ?? null) : null,
    key: '', labelZh: '', labelEn: '', description: '', icon: 'grid', app: '', path: '',
    roles: ['platform_admin'] as Role[], pathFor: {}, activeFor: '', capability: '', sortOrder: '0', enabled: true
  })
  drawerOpen.value = true
}
function openCreateIn(row: AdminPortalMenu): void {
  openCreate('page', row.id)
}

function openEdit(row: AdminPortalMenu): void {
  clearErrors()
  formKind.value = row.app === '' ? 'group' : 'page'
  editing.value = row
  Object.assign(form, {
    parent_id: row.parent_id,
    key: row.key,
    labelZh: row.labels['zh-CN'] ?? '',
    labelEn: row.labels['en'] ?? '',
    description: row.description,
    icon: row.icon,
    app: row.app,
    path: row.path ?? '',
    roles: [...row.roles],
    pathFor: Object.fromEntries(ROLE_ORDER.map((role) => [role, row.path_for[role] ?? ''])),
    activeFor: row.active_for.join(', '),
    capability: row.capability,
    sortOrder: String(row.sort_order),
    enabled: row.enabled
  })
  drawerOpen.value = true
}
function closeDrawer(): void {
  if (!submitting.value) drawerOpen.value = false
}
function setRole(role: Role, visible: boolean): void {
  form.roles = ROLE_ORDER.filter((r) => r === role ? visible : form.roles.includes(r))
}

function inputOf(row: AdminPortalMenu): AdminPortalMenuInput {
  return {
    parent_id: row.parent_id,
    key: row.key,
    labels: row.labels,
    icon: row.icon,
    description: row.description,
    app: row.app,
    path: row.path,
    roles: row.roles,
    path_for: row.path_for,
    active_for: row.active_for,
    capability: row.capability,
    sort_order: row.sort_order,
    enabled: row.enabled
  }
}

function validate(): boolean {
  clearErrors()
  if (!form.key.trim()) errors.key = t('portalMenus.keyRequired')
  if (!form.labelZh.trim()) errors.labelZh = t('portalMenus.labelRequired')
  const sort = Number(form.sortOrder)
  if (!form.sortOrder.trim() || !Number.isInteger(sort)) errors.sortOrder = t('portalMenus.sortRequired')
  if (formKind.value === 'page') {
    if (form.parent_id === null) errors.parent_id = t('portalMenus.parentRequired')
    if (form.app === '') errors.app = t('portalMenus.appRequired')
    if (!/^\/(?!\/)/.test(form.path.trim())) errors.path = t('portalMenus.pathRequired')
    for (const role of form.roles) {
      const path = form.pathFor[role]?.trim()
      if (path && !/^\/(?!\/)/.test(path)) errors[`pathFor.${role}`] = t('portalMenus.pathRequired')
    }
  }
  if (form.enabled && form.roles.length === 0) errors.form = t('portalMenus.roleRequired')
  return Object.keys(errors).length === 0
}

function bodyFromForm(): AdminPortalMenuInput {
  const labels: Record<string, string> = { 'zh-CN': form.labelZh.trim() }
  if (form.labelEn.trim()) labels['en'] = form.labelEn.trim()
  if (formKind.value === 'group') {
    return {
      parent_id: null,
      key: form.key.trim(),
      labels,
      description: form.description.trim(),
      icon: form.icon.trim(),
      app: '',
      path: null,
      roles: [...form.roles],
      path_for: {},
      active_for: [],
      capability: '',
      sort_order: Number(form.sortOrder),
      enabled: form.enabled
    }
  }
  const pathFor: PortalMenuPathFor = {}
  for (const role of ROLE_ORDER) {
    const path = form.pathFor[role]?.trim()
    if (form.roles.includes(role) && path) pathFor[role] = path
  }
  return {
    parent_id: form.parent_id,
    key: form.key.trim(),
    labels,
    description: form.description.trim(),
    icon: form.icon.trim(),
    app: form.app,
    path: form.path.trim(),
    roles: [...form.roles],
    path_for: pathFor,
    active_for: form.activeFor.split(/[,，\n]/).map((path) => path.trim()).filter(Boolean),
    capability: form.capability.trim(),
    sort_order: Number(form.sortOrder),
    enabled: form.enabled
  }
}

async function submit(): Promise<void> {
  if (submitting.value || !validate()) return
  submitting.value = true
  try {
    if (editing.value) await updateAdminPortalMenu(editing.value.id, bodyFromForm())
    else await createAdminPortalMenu(bodyFromForm())
    toast.success(t(editing.value ? 'portalMenus.updated' : 'portalMenus.created'))
    drawerOpen.value = false
    await refresh()
  } catch (e) {
    errors.form = errorMessage(e)
  } finally {
    submitting.value = false
  }
}

async function toggleEnabled(row: AdminPortalMenu, enabled: boolean): Promise<void> {
  if (busy.has(row.id)) return
  busy.add(row.id)
  try {
    await updateAdminPortalMenu(row.id, { ...inputOf(row), enabled })
    toast.success(t('portalMenus.statusUpdated'))
    await refresh()
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    busy.delete(row.id)
  }
}

function menuItems(row: AdminPortalMenu): RowMenuItem[] {
  return [
    ...(row.app === '' ? [{ key: 'add-child', label: t('portalMenus.addChild'), icon: 'addCircle' as const }] : []),
    {
      key: 'delete',
      label: t('portalMenus.delete'),
      icon: 'trash',
      danger: true,
      confirm: { title: t('portalMenus.deleteTitle'), message: t('portalMenus.deleteMessage', { name: nameOf(row) }) }
    }
  ]
}

async function onAction(key: string, row: AdminPortalMenu): Promise<void> {
  if (key === 'edit') {
    openEdit(row)
    return
  }
  if (key === 'add-child') {
    openCreateIn(row)
    return
  }
  if (key !== 'delete') return
  await removeRow(row)
}

async function removeRow(row: AdminPortalMenu): Promise<void> {
  try {
    await deleteAdminPortalMenu(row.id)
    toast.success(t('portalMenus.deleted'))
    await refresh()
  } catch (e) {
    toast.error(errorMessage(e))
  }
}

onMounted(() => void load())
</script>
