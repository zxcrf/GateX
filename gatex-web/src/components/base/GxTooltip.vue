<script setup lang="ts">
import { onBeforeUnmount, ref, useTemplateRef, nextTick, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  content?: string
  trigger?: 'hover' | 'click'
  widthClass?: string
}>(), {
  trigger: 'hover',
  widthClass: 'w-64',
})

const show = ref(false)
const triggerRef = useTemplateRef<HTMLElement>('trigger')
const tooltipRef = useTemplateRef<HTMLElement>('tooltip')
const tooltipStyle = ref({ top: '0px', left: '0px', below: false })

function openTooltip() {
  show.value = true
  nextTick(updatePosition)
}

function closeTooltip() {
  show.value = false
}

function onEnter() {
  if (props.trigger !== 'hover') return
  openTooltip()
}

function isInside(container: HTMLElement | null, target: EventTarget | null): boolean {
  return target instanceof Node && !!container?.contains(target)
}

// 悬停模式下指针在触发图标与提示框之间往返时保持打开，便于选中提示里的文字。
function onLeave(event: MouseEvent) {
  if (props.trigger !== 'hover') return
  if (isInside(tooltipRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onTooltipLeave(event: MouseEvent) {
  if (props.trigger !== 'hover') return
  if (isInside(triggerRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onClick(event: MouseEvent) {
  if (props.trigger !== 'click') return
  event.stopPropagation()
  if (show.value) {
    closeTooltip()
    return
  }
  openTooltip()
}

function onDocumentClick(event: MouseEvent) {
  if (props.trigger !== 'click' || !show.value) return
  const target = event.target as Node | null
  if (!target) return
  if (triggerRef.value?.contains(target) || tooltipRef.value?.contains(target)) return
  closeTooltip()
}

function onDocumentKeydown(event: KeyboardEvent) {
  if (props.trigger !== 'click') return
  if (event.key === 'Escape') {
    closeTooltip()
  }
}

function onViewportChange() {
  if (!show.value) return
  updatePosition()
}

function updatePosition() {
  const el = triggerRef.value
  const tip = tooltipRef.value
  if (!el || !tip) return
  const rect = el.getBoundingClientRect()
  const width = tip.offsetWidth
  const height = tip.offsetHeight
  const padding = 8
  const viewportWidth = document.documentElement.clientWidth
  const center = rect.left + rect.width / 2
  const minLeft = padding + width / 2
  const maxLeft = Math.max(minLeft, viewportWidth - padding - width / 2)
  const left = Math.min(Math.max(center, minLeft), maxLeft)
  const above = rect.top - 12
  const below = above - height < padding
  tooltipStyle.value = {
    top: `${below ? rect.bottom + 12 : above}px`,
    left: `${left}px`,
    below,
  }
}

// 全局监听只在提示框打开期间挂载
function attach() {
  document.addEventListener('click', onDocumentClick, true)
  document.addEventListener('keydown', onDocumentKeydown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
}

function detach() {
  document.removeEventListener('click', onDocumentClick, true)
  document.removeEventListener('keydown', onDocumentKeydown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
}

watch(show, (value) => (value ? attach() : detach()))

onBeforeUnmount(detach)
</script>

<template>
  <div
    ref="trigger"
    class="group relative ml-1 inline-flex items-center align-middle"
    @mouseenter="onEnter"
    @mouseleave="onLeave"
    @click="onClick"
  >
    <!-- Trigger Icon -->
    <slot name="trigger">
      <GxIcon name="information" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
    </slot>

    <!-- Teleport to body to escape modal overflow clipping -->
    <Teleport to="body">
      <!-- before: 伪元素向下延伸一段透明区域，盖住提示框与触发图标之间的空隙，让指针能连续移入提示框。 -->
      <div
        ref="tooltip"
        v-show="show"
        role="tooltip"
        :class="[
          'gx-tooltip fixed z-[99999] -translate-x-1/2 selection:bg-brand-200 selection:text-ink-900 before:absolute before:inset-x-0 before:top-full before:h-3',
          props.widthClass,
        ]"
        :data-placement="tooltipStyle.below ? 'bottom' : 'top'"
        :style="{
          top: tooltipStyle.top,
          left: tooltipStyle.left,
          transform: tooltipStyle.below
            ? 'translateX(-50%) translateY(12px)'
            : 'translateX(-50%) translateY(-100%)'
        }"
        @mouseleave="onTooltipLeave"
      >
        <button
          v-if="props.trigger === 'click'"
          type="button"
          class="absolute right-1 top-1 rounded p-0.5 text-ink-300 transition-colors hover:bg-white/10 hover:text-white"
          :aria-label="t('common.close')"
          @click.stop="closeTooltip"
        >
          <GxIcon name="close" size="14px" />
        </button>
        <slot>{{ content }}</slot>
        <div class="gx-tooltip-arrow"></div>
      </div>
    </Teleport>
  </div>
</template>
