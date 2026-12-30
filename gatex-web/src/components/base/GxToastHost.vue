<template>
  <Teleport to="body">
    <!-- AIStack feedback: an antd message pill (top centre) for successes and infos; no close button, it goes by itself -->
    <div class="pointer-events-none fixed inset-x-0 top-2 z-[100000] flex flex-col items-center gap-2 px-3">
      <TransitionGroup
        enter-active-class="transition duration-300 [transition-timing-function:cubic-bezier(0.78,0.14,0.15,0.86)]"
        enter-from-class="opacity-0 -translate-y-full"
        enter-to-class="opacity-100 translate-y-0"
        leave-active-class="transition duration-300 [transition-timing-function:cubic-bezier(0.78,0.14,0.15,0.86)]"
        leave-from-class="opacity-100 translate-y-0"
        leave-to-class="opacity-0 -translate-y-2"
      >
        <div
          v-for="toast in messages"
          :key="toast.id"
          :role="toast.type === 'error' ? 'alert' : 'status'"
          :aria-live="toast.type === 'error' ? 'assertive' : 'polite'"
          aria-atomic="true"
          class="gx-toast-message gx-popover pointer-events-auto inline-flex max-w-[min(560px,92vw)] items-start gap-2 rounded bg-surface px-3 py-[9px]"
          @mouseenter="pause(toast.id)"
          @mouseleave="resume(toast.id)"
        >
          <span :class="['flex h-5 shrink-0 items-center', accentText[toast.type]]"><GxIcon :name="iconName[toast.type]" size="16px" /></span>
          <p class="min-w-0 text-body text-fg">{{ toast.message }}</p>
        </div>
      </TransitionGroup>
    </div>
    <!-- antd notification (placement topRight): 384px cards 24px from the corner, 16px apart -->
    <div class="gx-notification-stack pointer-events-none">
      <TransitionGroup
        enter-active-class="transition duration-200 [transition-timing-function:cubic-bezier(0.645,0.045,0.355,1)]"
        enter-from-class="opacity-0 translate-x-full"
        enter-to-class="opacity-100 translate-x-0"
        leave-active-class="transition duration-200 [transition-timing-function:cubic-bezier(0.645,0.045,0.355,1)]"
        leave-from-class="opacity-100 translate-x-0"
        leave-to-class="opacity-0 translate-x-full"
      >
        <div
          v-for="toast in notices"
          :key="toast.id"
          :role="toast.type === 'error' ? 'alert' : 'status'"
          :aria-live="toast.type === 'error' ? 'assertive' : 'polite'"
          aria-atomic="true"
          :class="['gx-notification pointer-events-auto', `gx-notification-${toast.type}`]"
          :data-type="toast.type"
          @mouseenter="pause(toast.id)"
          @mouseleave="resume(toast.id)"
        >
          <AntdIcon :name="filledIcon[toast.type]" size="24px" class="gx-notification-icon" />
          <div class="min-w-0 flex-1">
            <p class="gx-notification-title">{{ toast.title || t(defaultTitle[toast.type]) }}</p>
            <p class="gx-notification-desc">{{ toast.message }}</p>
          </div>
          <button type="button" class="gx-notification-close" :aria-label="t('common.closeNotification')" @click="remove(toast.id)">
            <AntdIcon name="close" size="14px" />
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'
import type { GxIconName } from '@/components/icons'
import AntdIcon from './internal/AntdIcon.vue'
import { useToast } from './useToast'
import type { Toast, ToastType } from './useToast'

const { t } = useI18n()
const { toasts, remove, pause, resume } = useToast()

// AIStack Feedback: errors and warnings (notify / notifyError) are antd notification cards at the top right, short
// successes and infos the antd message pill at the top centre; a titled notice is always a card.
const asCard = (x: Toast) => !!x.title || x.type === 'error' || x.type === 'warning'
const messages = computed(() => toasts.value.filter((x) => !asCard(x)))
const notices = computed(() => toasts.value.filter(asCard))

const defaultTitle: Record<ToastType, string> = {
  success: 'common.noticeSuccess',
  error: 'common.noticeError',
  warning: 'common.noticeWarning',
  info: 'common.noticeInfo'
}

const filledIcon = {
  success: 'checkCircleFilled',
  error: 'closeCircleFilled',
  warning: 'exclamationCircleFilled',
  info: 'infoCircleFilled'
} as const satisfies Record<ToastType, string>

const iconName: Record<ToastType, GxIconName> = {
  success: 'checkCircle',
  error: 'xCircle',
  warning: 'exclamationTriangle',
  info: 'infoCircle'
}

const accentText: Record<ToastType, string> = {
  success: 'text-success-500',
  error: 'text-danger-500',
  warning: 'text-warning-500',
  info: 'text-brand-500'
}
</script>

