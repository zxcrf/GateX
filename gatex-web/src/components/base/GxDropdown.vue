<template>
  <div ref="rootRef" class="inline-block">
    <div
      ref="triggerRef"
      class="inline-flex"
      @click="toggle"
      @keydown.down.prevent="open"
      @keydown.up.prevent="open"
    >
      <slot name="trigger" :open="isOpen" :trigger-attrs="triggerAttrs" />
    </div>

    <!-- Into the open modal that holds the trigger, else body (useModalPortal). -->
    <Teleport :to="portalTarget">
      <Transition name="gx-dropdown">
        <div
          v-if="isOpen"
          ref="menuRef"
          role="menu"
          tabindex="-1"
          :data-placement="placeAbove ? 'top' : 'bottom'"
          :class="['gx-dropdown-menu', instanceId]"
          :style="menuStyle"
          @keydown="onMenuKeydown"
          @click.stop
        >
          <slot>
            <template v-for="item in items" :key="item.key">
              <div v-if="item.divider" class="my-1 h-px bg-border" role="separator"></div>
              <GxDropdownItem v-else :danger="item.danger" :disabled="item.disabled" :title="item.title" @click="emit('select', item.key)">
                {{ item.label }}
                <template v-if="item.hint" #hint>{{ item.hint }}</template>
              </GxDropdownItem>
            </template>
          </slot>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, onUpdated, provide, ref, watch } from 'vue'
import GxDropdownItem from './GxDropdownItem.vue'
import { dropdownCloseKey } from './dropdownContext'
import { useOverlayLayer } from './internal/overlayStack'
import { useModalPortal } from './internal/modalPortal'
import { FOCUSABLE } from './internal/focusTrap'

export interface DropdownItem {
  key: string
  label?: string
  danger?: boolean
  disabled?: boolean
  /** Native tooltip, e.g. why an item is disabled. */
  title?: string
  /** Visible second line under the label (reachable by keyboard and touch), e.g. why an item is disabled. */
  hint?: string
  divider?: boolean
}

const props = withDefaults(
  defineProps<{
    items?: DropdownItem[]
    align?: 'left' | 'right'
    minWidth?: number
  }>(),
  { items: () => [], align: 'left', minWidth: 140 }
)

const emit = defineEmits<{
  (e: 'select', key: string): void
  (e: 'open'): void
  (e: 'close'): void
}>()

const instanceId = `gx-dropdown-${Math.random().toString(36).slice(2, 9)}`
const isOpen = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)
const rect = ref<DOMRect | null>(null)
const placeAbove = ref(false)
const portalTarget = useModalPortal(rootRef, isOpen)

const ITEM_SELECTOR = '[role="menuitem"]:not([disabled])'

// 供自定义触发器通过 v-bind 使用；默认实现会把同样的属性写到触发元素上
const triggerAttrs = computed(() => ({ 'aria-haspopup': 'menu' as const, 'aria-expanded': isOpen.value }))

const { zIndex } = useOverlayLayer(isOpen, {
  close: () => close(),
  closeOnOutside: true,
  contains: (target) => !!(rootRef.value?.contains(target) || menuRef.value?.contains(target))
})

const menuStyle = computed(() => {
  const r = rect.value
  if (!r) return {}
  const style: Record<string, string> = {
    position: 'fixed',
    minWidth: `${Math.max(props.minWidth, r.width)}px`,
    zIndex: String(zIndex.value),
    transformOrigin: placeAbove.value ? 'center bottom' : 'center top'
  }
  if (props.align === 'right') style.right = `${Math.max(8, window.innerWidth - r.right)}px`
  else style.left = `${Math.max(8, r.left)}px`
  if (placeAbove.value) style.bottom = `${window.innerHeight - r.top + 4}px`
  else style.top = `${r.bottom + 4}px`
  return style
})

function getTriggerEl(): HTMLElement | null {
  const wrap = triggerRef.value
  if (!wrap) return null
  return wrap.querySelector<HTMLElement>(FOCUSABLE) ?? (wrap.firstElementChild as HTMLElement | null)
}

function syncTriggerAria() {
  const el = getTriggerEl()
  if (!el) return
  el.setAttribute('aria-haspopup', 'menu')
  el.setAttribute('aria-expanded', String(isOpen.value))
}

function focusTrigger() {
  getTriggerEl()?.focus()
}

function measure() {
  if (triggerRef.value) rect.value = triggerRef.value.getBoundingClientRect()
  const menu = menuRef.value
  const r = rect.value
  if (menu && r) {
    const height = menu.offsetHeight
    placeAbove.value = window.innerHeight - r.bottom < height + 4 && r.top > height + 4
  }
}

function menuItems(): HTMLElement[] {
  return menuRef.value ? Array.from(menuRef.value.querySelectorAll<HTMLElement>(ITEM_SELECTOR)) : []
}

function focusItem(index: number) {
  const list = menuItems()
  if (list.length === 0) return
  list[(index + list.length) % list.length]?.focus()
}

function open() {
  if (isOpen.value) return
  isOpen.value = true
}

function close() {
  if (!isOpen.value) return
  isOpen.value = false
}

function toggle() {
  if (isOpen.value) close()
  else open()
}

function onMenuKeydown(event: KeyboardEvent) {
  const list = menuItems()
  const current = list.indexOf(document.activeElement as HTMLElement)
  switch (event.key) {
    case 'ArrowDown':
      event.preventDefault()
      focusItem(current + 1)
      break
    case 'ArrowUp':
      event.preventDefault()
      focusItem(current < 0 ? -1 : current - 1)
      break
    case 'Home':
      event.preventDefault()
      focusItem(0)
      break
    case 'End':
      event.preventDefault()
      focusItem(-1)
      break
    case 'Escape':
      // 只关闭自己，不让父级浮层收到同一次 Esc
      event.preventDefault()
      event.stopPropagation()
      close()
      focusTrigger()
      break
    case 'Tab':
      event.preventDefault()
      close()
      focusTrigger()
      break
  }
}

watch(isOpen, async (value) => {
  syncTriggerAria()
  if (value) {
    measure()
    emit('open')
    window.addEventListener('scroll', measure, { capture: true, passive: true })
    window.addEventListener('resize', measure)
    await nextTick()
    measure()
    menuRef.value?.focus()
  } else {
    emit('close')
    window.removeEventListener('scroll', measure, { capture: true })
    window.removeEventListener('resize', measure)
  }
})

provide(dropdownCloseKey, close)

onMounted(syncTriggerAria)
onUpdated(syncTriggerAria)

onBeforeUnmount(() => {
  window.removeEventListener('scroll', measure, { capture: true })
  window.removeEventListener('resize', measure)
})

defineExpose({ open, close, toggle })
</script>

<style>
/* antd Dropdown: slide-up(down) scaleY(0.8→1) origin top,enter 0.2s motionEaseOutQuint / leave motionEaseInQuint */
.gx-dropdown-enter-active {
  animation: gx-dropdown-in 0.2s cubic-bezier(0.23, 1, 0.32, 1) both;
  transform-origin: 0% 0%;
}

.gx-dropdown-leave-active {
  animation: gx-dropdown-out 0.2s cubic-bezier(0.755, 0.05, 0.855, 0.06) both;
  transform-origin: 0% 0%;
}

@keyframes gx-dropdown-in {
  from {
    opacity: 0;
    transform: scaleY(0.8);
  }
  to {
    opacity: 1;
    transform: scaleY(1);
  }
}

@keyframes gx-dropdown-out {
  from {
    opacity: 1;
    transform: scaleY(1);
  }
  to {
    opacity: 0;
    transform: scaleY(0.8);
  }
}

@media (prefers-reduced-motion: reduce) {
  .gx-dropdown-enter-active,
  .gx-dropdown-leave-active {
    animation: none;
  }
}

.gx-dropdown-enter-from[data-placement='top'],
.gx-dropdown-leave-to[data-placement='top'] {
  transform: translateY(4px) scale(0.98);
}

@media (prefers-reduced-motion: reduce) {
  .gx-dropdown-enter-active,
  .gx-dropdown-leave-active {
    transition: none;
  }
}
</style>
