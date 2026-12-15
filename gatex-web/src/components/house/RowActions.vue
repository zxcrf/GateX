<template>
  <div ref="root" class="flex items-center justify-start gap-1" data-test="row-actions" v-bind="$attrs">
    <!--
      AIStack DataTableActions: up to two actions are all inline, from three on the first stays inline and the rest
      go behind a ⋮ text button. An action with an icon is an icon-only small text button whose label is the tooltip;
      one without is a small default button with its label.
    -->
    <template v-for="(entry, index) in inlineEntries" :key="entry.key">
      <GxButton
        v-if="entry.icon"
        variant="text"
        size="sm"
        :danger="entry.danger"
        :disabled="entry.disabled"
        :title="iconLabel(entry)"
        :aria-label="iconLabel(entry)"
        :data-test="index === 0 ? 'row-inline' : `row-inline-${entry.key}`"
        :data-action="entry.key"
        @click="onInline(entry)"
      >
        <template #icon><GxIcon :name="entry.icon" /></template>
      </GxButton>
      <GxButton
        v-else
        size="sm"
        :danger="entry.danger"
        :disabled="entry.disabled"
        :title="entry.title"
        :aria-label="entry.disabled && entry.title ? `${entry.label}（${entry.title}）` : undefined"
        :data-test="index === 0 ? 'row-inline' : `row-inline-${entry.key}`"
        :data-action="entry.key"
        @click="onInline(entry)"
      >
        {{ entry.label }}
      </GxButton>
    </template>
    <GxDropdown v-if="menuEntries.length" align="right" :min-width="0">
      <template #trigger="{ triggerAttrs }">
        <GxButton variant="text" size="sm" :aria-label="t('common.more')" :title="t('common.more')" data-test="row-more" v-bind="triggerAttrs">
          <template #icon><GxIcon name="moreVertical" /></template>
        </GxButton>
      </template>
      <template v-for="item in menuEntries" :key="item.key">
        <div v-if="item.divider" class="my-1 h-px bg-border" role="separator"></div>
        <!-- antd Dropdown menu item: the icon (12px in a 13px slot, 8px before the label), danger items red -->
        <GxDropdownItem v-else :danger="item.danger" :disabled="item.disabled" :title="item.title" @click="onSelect(item.key)">
          <template v-if="item.icon" #icon>
            <span class="inline-flex w-[13px] justify-center"><GxIcon :name="item.icon" size="12px" /></span>
          </template>
          {{ item.label }}
          <!-- A disabled item shows its reason as visible text (a tooltip alone does not reach keyboard or touch users). -->
          <template v-if="item.disabled && item.title" #hint>{{ item.title }}</template>
        </GxDropdownItem>
      </template>
    </GxDropdown>
  </div>
  <RowActionsProvider v-if="!shared" ref="local" />
</template>

<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxDropdown, GxDropdownItem } from '@/components/base'
import { GxIcon, type GxIconName } from '@/components/icons'
import RowActionsProvider from './RowActionsProvider.vue'
import { rowActionsKey } from './rowActionsContext'

defineOptions({ inheritAttrs: false })

export interface RowAction {
  key: string
  label: string
  /** AIStack DataTableAction icon: inline, the action becomes an icon-only text button (label = tooltip); in the menu, the icon precedes the label. */
  icon?: GxIconName
  /** Inline: the antd danger button (red); in the menu: the red item. */
  danger?: boolean
  disabled?: boolean
  /** Tooltip; use it to say why the action is disabled. */
  title?: string
}

export interface ConfirmText {
  title?: string
  message?: string
  confirmText?: string
}

export interface RowMenuItem extends RowAction {
  /** `danger` items ask for confirmation unless `confirm: false`. */
  divider?: boolean
  /** Ask before running (default: true for `danger`). An object customises the dialog text. */
  confirm?: boolean | ConfirmText
}

const props = defineProps<{
  /** The main action (e.g. 编辑); it runs without confirmation. Omit it and the first item leads. */
  inline?: RowAction
  /** The other actions: inline when there are at most two actions in all, otherwise behind ⋮. */
  items: RowMenuItem[]
  /** Force exactly one inline action: the rest always live behind ⋮ (a two-action row would otherwise show both). */
  singleInline?: boolean
  /**
   * Awaited action handler. Confirmed items keep the dialog open with a spinner until it settles.
   * `action` is emitted as well.
   */
  handler?: (key: string) => void | Promise<void>
}>()

const emit = defineEmits<{ (e: 'action', key: string): void }>()
const { t } = useI18n()

type Entry = RowMenuItem & { fromMenu: boolean }

/** AIStack: one action inline; when only one would be left for ⋮, it is inline as well (a one-item menu is pointless). */
const VISIBLE_ACTION_COUNT = 1
const actions = computed<Entry[]>(() => [
  ...(props.inline ? [{ ...props.inline, fromMenu: false }] : []),
  ...props.items.filter((i) => !i.divider).map((i) => ({ ...i, fromMenu: true }))
])
const inlineCount = computed(() =>
  props.singleInline || actions.value.length !== VISIBLE_ACTION_COUNT + 1 ? VISIBLE_ACTION_COUNT : actions.value.length
)
const inlineEntries = computed(() => actions.value.slice(0, inlineCount.value))

/** The items left for ⋮, their dividers kept between groups (none leading, trailing or doubled). */
const menuEntries = computed(() => {
  const inlineKeys = new Set(inlineEntries.value.map((e) => e.key))
  const out: RowMenuItem[] = []
  for (const item of props.items) {
    if (!item.divider && inlineKeys.has(item.key)) continue
    if (item.divider && (out.length === 0 || out[out.length - 1].divider)) continue
    out.push(item)
  }
  while (out.length && out[out.length - 1].divider) out.pop()
  return out
})

/** An icon-only button names itself by its label (plus why it cannot run). */
const iconLabel = (entry: RowAction) => (entry.disabled && entry.title ? `${entry.label}（${entry.title}）` : entry.label)

const root = ref<HTMLElement | null>(null)
const local = ref<InstanceType<typeof RowActionsProvider> | null>(null)
/** The table-level provider (RowActionsProvider) if there is one; otherwise a private dialog is rendered. */
const shared = inject(rowActionsKey, null)

/** The control that opened the dialog if it still exists (the row's ⋮, or the inline button), else the table container (made focusable). */
function restoreFocus(selector: string, fallback: HTMLElement | null) {
  const trigger = root.value?.isConnected ? root.value.querySelector<HTMLElement>(selector) : null
  if (trigger) return trigger.focus()
  if (!fallback?.isConnected) return
  if (!fallback.hasAttribute('tabindex')) fallback.setAttribute('tabindex', '-1')
  fallback.focus()
}

function run(key: string): void | Promise<void> {
  emit('action', key)
  return props.handler?.(key)
}

function onInline(entry: Entry) {
  if (entry.fromMenu) request(entry, `[data-action="${entry.key}"]`)
  else void run(entry.key)
}

function onSelect(key: string) {
  const item = props.items.find((i) => i.key === key)
  if (item) request(item, '[data-test=row-more]')
}

function request(item: RowMenuItem, triggerSelector: string) {
  const key = item.key
  const confirm = item.confirm ?? !!item.danger
  if (!confirm) {
    void run(key)
    return
  }
  const text: ConfirmText = typeof confirm === 'object' ? confirm : {}
  // The row may be gone once the action ran (delete): remember a stable ancestor to fall back to.
  const fallback = root.value?.closest<HTMLElement>('[data-focus-fallback]') ?? root.value?.closest<HTMLElement>('table') ?? null
  const req = {
    title: text.title ?? t('house.rowActions.confirmTitle'),
    message: text.message ?? t('house.rowActions.confirmMessage'),
    confirmText: text.confirmText ?? item.label,
    danger: !!item.danger,
    run: () => run(key),
    returnFocus: () => restoreFocus(triggerSelector, fallback)
  }
  if (shared) shared.request(req)
  else local.value?.request(req)
}
</script>
