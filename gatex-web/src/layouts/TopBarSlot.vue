<template>
  <!-- In the top bar once it is laid out; until then, and outside the app layout, where the page puts it. -->
  <Teleport :to="target ?? 'body'" :disabled="!target">
    <slot />
  </Teleport>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useTopBarSlot } from './topBarSlot'

/** A page's own control at the right of the top bar (topBarSlot.ts). */
const slot = useTopBarSlot()
const target = computed(() => slot?.value ?? null)
</script>
