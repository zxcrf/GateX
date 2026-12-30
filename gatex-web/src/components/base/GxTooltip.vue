<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  PopoverArrow,
  PopoverContent,
  PopoverPortal,
  PopoverRoot,
  PopoverTrigger,
  TooltipArrow,
  TooltipContent,
  TooltipPortal,
  TooltipProvider,
  TooltipRoot,
  TooltipTrigger,
} from 'reka-ui'
import { GxIcon } from '@/components/icons'
import { useOverlayLayer } from './internal/overlayStack'

defineOptions({ inheritAttrs: false })

const { t } = useI18n()

const props = withDefaults(defineProps<{
  content?: string
  trigger?: 'hover' | 'click'
  widthClass?: string
}>(), {
  trigger: 'hover',
  widthClass: 'w-64',
})

const open = ref(false)
const { zIndex } = useOverlayLayer(open, { close: () => (open.value = false) })
const contentClass = computed(() => [
  // 点击型气泡走 antd Popover zoom-big(0.2s),hover 提示走 Tooltip zoom-big-fast(0.1s)
  props.trigger === 'click' ? 'gx-popover' : 'gx-tooltip',
  'relative selection:bg-brand-200 selection:text-ink-900 before:absolute before:inset-x-0 before:top-full before:h-3',
  props.widthClass,
])

// The shared stack decides which layer Escape closes; Reka's own dismiss must not close a second layer.
function onEscapeKeyDown(event: KeyboardEvent) {
  event.preventDefault()
}
</script>

<template>
  <TooltipProvider
    v-if="props.trigger === 'hover'"
    :delay-duration="0"
    :skip-delay-duration="0"
    :disable-hoverable-content="false"
    :ignore-non-keyboard-focus="true"
  >
    <TooltipRoot v-model:open="open">
      <div v-bind="$attrs" class="group relative ml-1 inline-flex items-center align-middle">
        <TooltipTrigger as-child tabindex="0">
          <slot name="trigger">
            <button type="button" :aria-label="props.content" class="cursor-help text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500">
              <GxIcon name="information" size="14px" />
            </button>
          </slot>
        </TooltipTrigger>
      </div>
      <TooltipPortal to="body">
        <TooltipContent
          role="tooltip"
          :class="contentClass"
          :style="{ zIndex }"
          side="top"
          align="center"
          :side-offset="12"
          :collision-padding="8"
          @escape-key-down="onEscapeKeyDown"
        >
          <slot>{{ content }}</slot>
          <TooltipArrow as-child><div class="gx-tooltip-arrow"></div></TooltipArrow>
        </TooltipContent>
      </TooltipPortal>
    </TooltipRoot>
  </TooltipProvider>

  <PopoverRoot v-else v-model:open="open">
    <div v-bind="$attrs" class="group relative ml-1 inline-flex items-center align-middle">
      <PopoverTrigger as-child tabindex="0">
        <slot name="trigger">
          <button type="button" :aria-label="props.content" class="cursor-help text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500">
            <GxIcon name="information" size="14px" />
          </button>
        </slot>
      </PopoverTrigger>
    </div>
    <PopoverPortal to="body">
      <PopoverContent
        :class="contentClass"
        :style="{ zIndex }"
        side="top"
        align="center"
        :side-offset="12"
        :collision-padding="8"
        @escape-key-down="onEscapeKeyDown"
      >
        <button
          type="button"
          class="absolute right-1 top-1 rounded p-0.5 text-ink-300 transition-colors hover:bg-white/10 hover:text-white"
          :aria-label="t('common.close')"
          @click.stop="open = false"
        >
          <GxIcon name="close" size="14px" />
        </button>
        <slot>{{ content }}</slot>
        <PopoverArrow as-child><div class="gx-tooltip-arrow"></div></PopoverArrow>
      </PopoverContent>
    </PopoverPortal>
  </PopoverRoot>
</template>
