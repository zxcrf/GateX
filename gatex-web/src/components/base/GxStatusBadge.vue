<template>
  <!-- AIStack Badge (globals.css .pill): a rounded-full tag, tone/15 fill, 1px tone/20 ring, 12px normal text.
       Warning / danger text is one step darker than AIStack's (-700) to reach WCAG AA (4.5:1) at 12px. -->
  <span :class="['inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-normal ring-1', toneClass]">{{ label }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  status: string
  label: string
}>()

const toneClass = computed(() => {
  switch (props.status) {
    case 'active':
    case 'success':
      return 'bg-success-500/15 text-success-600 ring-success-500/20'
    case 'disabled':
    case 'inactive':
    case 'warning':
      return 'bg-warning-500/15 text-warning-700 ring-warning-500/20'
    case 'error':
    case 'danger':
      return 'bg-danger-500/15 text-danger-700 ring-danger-500/20'
    case 'brand':
    case 'info':
      return 'bg-brand-500/15 text-brand-700 ring-brand-500/20'
    default:
      return 'bg-ink-100 text-ink-700 ring-ink-200'
  }
})
</script>
