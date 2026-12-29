<template>
  <Teleport to="body">
    <Transition name="drawer">
      <div
        v-if="show"
        class="drawer-mask fixed inset-0 flex justify-end"
        :style="{ zIndex }"
        @mousedown="onOverlayDown"
        @mouseup="onOverlayUp"
      >
        <div
          ref="panelRef"
          role="dialog"
          aria-modal="true"
          :aria-labelledby="titleId"
          tabindex="-1"
          class="drawer-panel flex h-full flex-col text-fg outline-none"
          :style="{ width: `min(${widthCss}, 92vw)` }"
          @keydown="(e) => trapTab(e, panelRef)"
        >
          <!-- AIStack .app-drawer: 48px header (border included), the close mark at its end (closable placement "end") -->
          <div v-if="$slots.header" class="drawer-header-rich">
            <div class="min-w-0 flex-1">
              <slot name="header" :title-id="titleId"></slot>
            </div>
            <div class="flex shrink-0 items-center gap-1">
              <slot name="header-actions"></slot>
              <button
                v-if="showCloseButton"
                type="button"
                class="overlay-close"
                :aria-label="t('common.closeDrawer')"
                @click="emit('close')"
              >
                <AntdIcon name="close" size="14px" />
              </button>
            </div>
          </div>
          <div v-else class="drawer-header">
            <h3 :id="titleId" class="drawer-title min-w-0 flex-1 truncate">{{ title }}</h3>
            <button
              v-if="showCloseButton"
              type="button"
              class="overlay-close"
              :aria-label="t('common.closeDrawer')"
              @click="emit('close')"
            >
              <AntdIcon name="close" size="14px" />
            </button>
          </div>

          <div v-if="$slots.subheader" class="shrink-0 border-b border-border px-6">
            <slot name="subheader"></slot>
          </div>

          <div class="drawer-body min-h-0 flex-1 overflow-y-auto" :class="[canvas && 'bg-bg', bodyFlush && 'drawer-body-flush']">
            <slot></slot>
          </div>

          <div v-if="$slots.footer" class="drawer-footer">
            <slot name="footer"></slot>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script lang="ts">
let drawerIdCounter = 0
</script>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AntdIcon from './internal/AntdIcon.vue'
import { useOverlayLayer } from './internal/overlayStack'
import { restoreFocus, trapTab } from './internal/focusTrap'

const { t } = useI18n()

type DrawerSize = 'sm' | 'md' | 'lg' | 'xl'

/** AIStack components/ui/Modal.tsx DRAWER_WIDTH */
const DRAWER_WIDTH: Record<DrawerSize, number> = { sm: 384, md: 448, lg: 672, xl: 1152 }

const props = withDefaults(
  defineProps<{
    show: boolean
    title: string
    /** sm=384px, md=448px 表单, lg=672px 详情, xl=1152px */
    size?: DrawerSize
    /** 显式宽度（数字为像素，字符串如 "50%"），优先于 size；放宽表格的抽屉用 */
    width?: number | string
    closeOnEscape?: boolean
    closeOnClickOutside?: boolean
    /** 抽屉正文使用浅灰画布背景，衬托白色分组卡片（DrawerSection） */
    canvas?: boolean
    /** 去掉正文顶部内边距，便于分段边框与设计稿一致贴齐 */
    bodyFlush?: boolean
    showCloseButton?: boolean
  }>(),
  { size: 'md', width: undefined, closeOnEscape: true, closeOnClickOutside: true, bodyFlush: false, showCloseButton: true }
)

const emit = defineEmits<{ (e: 'close'): void }>()

const titleId = `drawer-title-${++drawerIdCounter}`
const panelRef = ref<HTMLElement | null>(null)
const widthCss = computed(() => {
  const w = props.width ?? DRAWER_WIDTH[props.size]
  return typeof w === 'number' ? `${w}px` : w
})
let previousActive: HTMLElement | null = null
let downOnOverlay = false

const { zIndex, isTop } = useOverlayLayer(() => props.show, {
  close: () => emit('close'),
  closeOnEscape: () => props.closeOnEscape,
  lockScroll: true
})

// 仅当按下与抬起都发生在遮罩上才关闭（从面板拖选文字到遮罩不应关闭）
function onOverlayDown(event: MouseEvent) {
  downOnOverlay = event.target === event.currentTarget && isTop()
}

function onOverlayUp(event: MouseEvent) {
  const shouldClose = downOnOverlay && event.target === event.currentTarget && props.closeOnClickOutside
  downOnOverlay = false
  if (shouldClose) emit('close')
}

watch(
  () => props.show,
  async (open) => {
    if (open) {
      previousActive = document.activeElement as HTMLElement | null
      await nextTick()
      panelRef.value?.focus()
    } else {
      restoreFocus(previousActive)
      previousActive = null
    }
  },
  { immediate: true }
)
</script>
